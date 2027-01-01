package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// normalizeWriteDecls normalizes write paths (globs) declared by the lead,
// deduplicating and dropping empty entries.
func normalizeWriteDecls(paths []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, raw := range paths {
		p := strings.TrimSpace(filepath.ToSlash(raw))
		p = strings.TrimPrefix(p, "./")
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

// collectRunBranches collects all committed member branches for this run,
// deduplicated in assignment order.
func collectRunBranches(run *crewRun) []string {
	if run == nil {
		return nil
	}
	run.mu.RLock()
	assignments := append([]CrewAssignment(nil), run.assignments...)
	run.mu.RUnlock()
	seen := map[string]bool{}
	var branches []string
	for _, a := range assignments {
		b := strings.TrimSpace(a.Branch)
		if b == "" || seen[b] {
			continue
		}
		seen[b] = true
		branches = append(branches, b)
	}
	return branches
}

// detectConcurrentWriteConflicts checks whether files actually changed by
// concurrently running member branches overlap. Even if the lead did not
// declare complete writes, the real post-commit diff can still catch
// concurrent write conflicts as a fallback.
func detectConcurrentWriteConflicts(run *crewRun) []string {
	if run == nil {
		return nil
	}
	run.mu.RLock()
	assignments := append([]CrewAssignment(nil), run.assignments...)
	run.mu.RUnlock()
	var out []string
	for i := 0; i < len(assignments); i++ {
		a := assignments[i]
		if a.Branch == "" || len(a.ChangedFiles) == 0 || a.Started == 0 || a.Ended == 0 {
			continue
		}
		for j := i + 1; j < len(assignments); j++ {
			b := assignments[j]
			if b.Branch == "" || len(b.ChangedFiles) == 0 || b.Started == 0 || b.Ended == 0 {
				continue
			}
			// Only two dispatches whose actual execution intervals overlap count as concurrent writes.
			if !(a.Started < b.Ended && b.Started < a.Ended) {
				continue
			}
			files := intersectFiles(a.ChangedFiles, b.ChangedFiles)
			if len(files) == 0 {
				continue
			}
			out = append(out, fmt.Sprintf("%s 与 %s 同时修改了 %s",
				a.WorkerName, b.WorkerName, strings.Join(files, "、")))
		}
	}
	return out
}

func intersectFiles(a, b []string) []string {
	set := make(map[string]bool, len(a))
	for _, f := range a {
		set[f] = true
	}
	var out []string
	for _, f := range b {
		if set[f] {
			out = append(out, f)
		}
	}
	return out
}

// integrateLeadCrew merges all member branches committed during the lead-driven
// run into anser/<run-id>/merged and writes the run-level merge status for
// Accept / Discard.
func (c *CrewService) integrateLeadCrew(run *crewRun) (status, message string) {
	if run == nil {
		return "failed", "没有运行"
	}
	// The lead's final summary has already been produced, so temporary
	// workspaces are no longer needed; merging only relies on branches.
	defer removeRunWorktrees(run.root, run.id)
	branches := collectRunBranches(run)
	if len(branches) == 0 {
		run.mu.Lock()
		run.mergeStatus = "done"
		run.mergeBranch = ""
		run.mergeMessage = "没有需要合并的成员分支"
		run.mergedBranches = nil
		run.mu.Unlock()
		return "done", ""
	}

	if conflicts := detectConcurrentWriteConflicts(run); len(conflicts) > 0 {
		msg := "检测到并行成员实际写集冲突：" + strings.Join(conflicts, "；")
		run.mu.Lock()
		run.mergeStatus = "needs_review"
		run.mergeBranch = ""
		run.mergeMessage = msg
		run.mergedBranches = nil
		run.mu.Unlock()
		c.appendRunEvent(run, CrewEvent{Kind: "merge_result", Status: "needs_review", Error: msg})
		return "needs_review", msg
	}

	lead := run.lead
	if lead != nil {
		lead.mu.Lock()
		lead.state.Status = "active"
		lead.state.Activity = "合并成员分支"
		lead.mu.Unlock()
		c.emitUpdate(run.id)
	}

	opts := MergeOptions{}
	if c.resolveConflicts {
		opts.Resolver = &AdapterResolver{
			Adapter: c.crewAdapter(),
			Model:   c.modelForRole("integrator"),
			OnActivity: func(msg string) {
				if lead == nil {
					return
				}
				lead.mu.Lock()
				lead.state.Activity = msg
				lead.mu.Unlock()
				c.emitUpdate(run.id)
			},
		}
	}

	outcome, err := MergeBranches(run.root, run.id, branches, opts)

	status = "done"
	message = outcome.Message
	if err != nil {
		status = "failed"
		message = err.Error()
	} else {
		status = outcome.Status
		if strings.TrimSpace(message) == "" {
			message = outcome.Message
		}
	}

	run.mu.Lock()
	run.mergeStatus = status
	run.mergeMessage = message
	run.mergedBranches = append([]string(nil), outcome.Merged...)
	if status == "done" && len(outcome.Merged) > 0 {
		run.mergeBranch = "anser/" + run.id + "/merged"
	} else {
		run.mergeBranch = ""
	}
	mergedBranch := run.mergeBranch
	run.mu.Unlock()

	// After a successful merge, member branches and the lead branch are no
	// longer needed; only keep merged for the user to accept/discard.
	if status == "done" && mergedBranch != "" {
		deleteRunBranchesExcept(run.root, run.id, mergedBranch)
	}
	c.appendRunEvent(run, CrewEvent{
		Kind:   "merge_result",
		Status: status,
		Error:  message,
		Detail: strings.Join(outcome.Merged, ","),
	})
	return status, message
}

// finishLeadCrewRun wraps up after the lead gives its final summary: first
// integrate member branches; on success finish normally; on conflict/failure
// keep the summary and write the reason onto the lead card.
func (c *CrewService) finishLeadCrewRun(run *crewRun, answer string) {
	status, message := c.integrateLeadCrew(run)
	if status == "done" {
		c.finishCrewRun(run, answer, nil)
		return
	}
	answer = strings.TrimSpace(answer)
	if answer == "" {
		answer = "任务未完成：" + message
	}
	run.mu.Lock()
	run.finalAnswer = answer
	lead := run.lead
	run.mu.Unlock()
	if lead != nil {
		ended := c.now().UnixMilli()
		lead.mu.Lock()
		lead.report = answer
		lead.state.Ended = ended
		if status == "needs_review" {
			lead.state.Status = "needs_review"
			lead.state.Activity = "合并冲突，需要处理"
		} else {
			lead.state.Status = "failed"
			lead.state.Activity = "合并失败"
		}
		lead.state.Error = message
		lead.mu.Unlock()
	}
	c.logRunEnded(run)
	c.emitUpdate(run.id)
}

// syncLeadReports syncs full member reports from the main run directory into
// the lead's isolated workspace, so the lead can read the latest files at the
// relative path .anser/runs/<run-id>/reports/...
func (c *CrewService) syncLeadReports(run *crewRun) {
	if run == nil {
		return
	}
	run.mu.RLock()
	root := run.root
	runID := run.id
	leadWS := run.leadWorkspace
	run.mu.RUnlock()
	if leadWS == nil || strings.TrimSpace(leadWS.Dir) == "" {
		return
	}
	src := filepath.Join(root, ".anser", "runs", runID, "reports")
	entries, err := os.ReadDir(src)
	if err != nil {
		return
	}
	dst := filepath.Join(leadWS.Dir, ".anser", "runs", runID, "reports")
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(src, e.Name()))
		if err != nil {
			continue
		}
		_ = os.WriteFile(filepath.Join(dst, e.Name()), data, 0o644)
	}
}
