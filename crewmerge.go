package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Merging: collect changes from each node's branch onto a single main line.
//
// An often-overlooked premise: **files written by an agent are not on the
// branch by default**. `git worktree add -B` only creates a branch; agent writes
// remain uncommitted in the workspace. Without the Commit step, "merge branch"
// merges nothing — and reports no error, because an empty merge is valid. That
// kind of silent failure is the hardest to debug.
//
// On "no automatic merging": conflict resolution is not automatic; conflicts go
// to an agent, review goes to a human. This follows the same principle — the
// executor only does the mechanical part (commit, attempt merge), stops and
// hands over on conflict, and never guesses "whose line to keep".

// CommitResult is the result of one node commit.
type CommitResult struct {
	// Committed is false when there are no changes to commit.
	//
	// This is not an error: a read-only node (such as a reviewer) does not
	// modify files in the first place. But if it declared Writes and changed
	// nothing, callers may want to know.
	Committed bool
	// SHA is the commit hash, valid when Committed is true.
	SHA string
	// Files is the number of files involved in this commit.
	Files int
}

// CommitWorkspace commits changes in the node's workspace to its own branch.
//
// It commits exactly what `git add -A` would stage. The workspace is the node's
// private copy, so "commit everything" is safe here — no one else's changes can
// mix in.
//
// Empty commits must be skipped rather than fabricated: a node that changed no
// files would leave empty commits that fill later merge history with noise and
// make "what did this node actually do" require opening every commit.
func CommitWorkspace(ws *Workspace, nodeName string) (CommitResult, error) {
	if ws == nil || ws.root == "" || ws.Branch == "" {
		return CommitResult{}, nil
	}

	// First check whether there are changes. Empty `git status --porcelain`
	// means clean.
	status, err := gitIn(ws.Dir, "status", "--porcelain")
	if err != nil {
		return CommitResult{}, fmt.Errorf("提交: 检查状态: %w", err)
	}
	if strings.TrimSpace(status) == "" {
		return CommitResult{Committed: false}, nil
	}

	if _, err := gitIn(ws.Dir, "add", "-A"); err != nil {
		return CommitResult{}, fmt.Errorf("提交: git add: %w", err)
	}

	// Use a fixed commit message format so the node and run are obvious at a
	// glance.
	msg := "anser: " + nodeName
	if _, err := gitIn(ws.Dir, "commit", "-m", msg, "--no-verify"); err != nil {
		// --no-verify skips pre-commit hooks: user hooks may run lint or tests,
		// which would fail the commit and mask the real problem (hook failure
		// reasons get mixed with the node's output and cannot be told apart).
		// Verification is the gate's job, not the commit's.
		return CommitResult{}, fmt.Errorf("提交: git commit: %w", err)
	}

	sha, err := gitIn(ws.Dir, "rev-parse", "HEAD")
	if err != nil {
		return CommitResult{}, fmt.Errorf("提交: 取 SHA: %w", err)
	}

	// Count how many files this commit changed, for the run record.
	files, _ := gitIn(ws.Dir, "show", "--stat", "--oneline", "HEAD")

	return CommitResult{
		Committed: true,
		SHA:       strings.TrimSpace(sha),
		Files:     countChangedFiles(files),
	}, nil
}

// countChangedFiles counts files from the output of `git show --stat`.
//
// Takes N from the final "N files changed" line; returns 0 if unavailable —
// this is just a number in the run record and not worth failing over.
func countChangedFiles(stat string) int {
	lines := strings.Split(strings.TrimSpace(stat), "\n")
	if len(lines) == 0 {
		return 0
	}
	last := lines[len(lines)-1]
	var n int
	if _, err := fmt.Sscanf(strings.TrimSpace(last), "%d file", &n); err == nil {
		return n
	}
	return 0
}

// gitIn runs a git command in a directory and returns the combined output.
func gitIn(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	// Do not pop up a console window. Anser is a GUI app with no console to
	// inherit, so Windows would allocate and show a new one for git.exe.
	hideWindow(cmd)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

/* ------------------------------------------------------------------ */
/* Merge                                                               */
/* ------------------------------------------------------------------ */

// MergeOptions holds optional merge behavior.
type MergeOptions struct {
	// Resolver resolves conflicts. nil means do not try and report
	// needs_review directly.
	Resolver ConflictResolver
	// Verify is the check to run after resolution. Empty means no check.
	Verify []string
}

// ConflictResolver resolves merge conflicts.
//
// Extracted as an interface rather than depending on Adapter directly:
// resolving conflicts and "running a node" are two different things (the
// former happens in the merge workspace, has no artifact contract, and has
// extra survival checks), and tests need a fake that spawns no real process.
type ConflictResolver interface {
	// Resolve resolves conflicts among these files in dir. Returns the agent's
	// explanatory text, or an error on failure.
	Resolve(dir string, conflicts []string, prompt string) (string, error)
}

// MergeOutcome is the result of a merge.
type MergeOutcome struct {
	// Status is one of done / needs_review / failed.
	//
	// needs_review is the most important one: it means "the merge hit a
	// situation that needs human judgment", usually a conflict. This is not a
	// failure — the code itself may be correct, the two changes just touched the
	// same place. Marking it failed would make it look like the node is broken,
	// when all that is needed is to pick a side.
	Status string
	// Merged lists the branches merged successfully.
	Merged []string
	// Conflicts lists conflicting files (relative paths).
	Conflicts []string
	// Resolved indicates the conflict was resolved by an agent (not a human).
	Resolved bool
	// ResolveNote is the agent's explanation of its resolution.
	ResolveNote string
	// Warnings lists "resolved but suspicious" spots.
	Warnings []string
	// Message is a human-readable one-liner.
	Message string
}

// MergeBranches merges several node branches into a target branch.
//
// **Must be done in a separate worktree.** This was a hard-learned lesson:
// originally `git checkout -B` created the target branch in the main repo,
// which switched away the user's working tree — merged files appeared directly
// in the user's directory before they clicked Accept. That made the decision for
// them, with no way back.
//
// Current approach: create a temp worktree, checkout + merge inside it, then keep
// only the target branch and delete the worktree. The user's workspace stays
// untouched.
//
// Branches merge in the given order and stop immediately on conflict — merging
// later branches would make the conflict state harder to read.
func MergeBranches(repoRoot, runID string, branches []string, opts MergeOptions) (MergeOutcome, error) {
	if len(branches) == 0 {
		return MergeOutcome{Status: "done", Message: "没有需要合并的分支"}, nil
	}

	target := "anser/" + runID + "/merged"
	mergeDir := filepath.Join(repoRoot, ".anser", "runs", runID, "merge")

	// Clean up any leftover merge workspace (from rerunning the same run).
	if _, err := os.Stat(mergeDir); err == nil {
		rm := exec.Command("git", "worktree", "remove", "--force", mergeDir)
		rm.Dir = repoRoot
		hideWindow(rm)
		if _, rmErr := rm.CombinedOutput(); rmErr != nil {
			if err := os.RemoveAll(mergeDir); err != nil {
				return MergeOutcome{}, fmt.Errorf("合并: 清理旧合并目录: %w", err)
			}
		}
	}
	prune := exec.Command("git", "worktree", "prune")
	prune.Dir = repoRoot
	hideWindow(prune)
	_ = prune.Run()

	if err := os.MkdirAll(filepath.Dir(mergeDir), 0o755); err != nil {
		return MergeOutcome{}, fmt.Errorf("合并: %w", err)
	}

	// --detach rather than -b: we want a temporary working directory, not a new
	// branch. The branch is created explicitly below.
	add := exec.Command("git", "worktree", "add", "--detach", mergeDir, "HEAD")
	add.Dir = repoRoot
	hideWindow(add)
	if out, err := add.CombinedOutput(); err != nil {
		return MergeOutcome{}, fmt.Errorf("合并: 创建合并工作区: %s: %w",
			strings.TrimSpace(string(out)), err)
	}
	// Always clean up this temp directory: it is only the merge stage, and
	// leaving it behind piles up stale checkouts in .anser.
	defer func() {
		rm := exec.Command("git", "worktree", "remove", "--force", mergeDir)
		rm.Dir = repoRoot
		hideWindow(rm)
		_ = rm.Run()
	}()

	// Create the target branch in the temp workspace.
	if _, err := gitIn(mergeDir, "checkout", "-B", target, "HEAD"); err != nil {
		return MergeOutcome{}, fmt.Errorf("合并: 创建目标分支: %w", err)
	}

	out := MergeOutcome{Status: "done"}
	for _, br := range branches {
		// --no-ff preserves the shape of "this is a merge": history shows which
		// branch each node's changes came from. fast-forward would flatten it
		// into linear history and lose that distinction.
		if _, err := gitIn(mergeDir, "merge", "--no-ff", "--no-edit", "-m",
			"anser: 合并 "+br, br); err != nil {
			// On merge failure, first check whether it is a conflict, then
			// decide the status.
			conflicts := conflictFiles(mergeDir)
			if len(conflicts) == 0 {
				// A non-conflict failure (such as missing branch) is a real error.
				return MergeOutcome{
					Status:  "failed",
					Merged:  out.Merged,
					Message: fmt.Sprintf("合并 %s 失败: %v", br, err),
				}, nil
			}

			// Conflict: let an agent try once first.
			//
			// Why try: most conflicts are mechanical (both sides changed
			// adjacent lines, both added an import), so making a human do it
			// wastes their time.
			//
			// But the agent's resolution must be checked — see CheckResolution's
			// comments.
			if opts.Resolver != nil {
				res := resolveConflict(mergeDir, conflicts, opts)
				if res.Resolved {
					// Resolution succeeded: stage + commit the result, then keep
					// merging later branches.
					//
					// `git add` is required: in a conflicted state git does not
					// automatically stage working-tree changes into the index —
					// it still considers the conflict unresolved. Committing
					// without add fails with exit 128 (nothing to commit or
					// unmerged paths).
					//
					// **Only add the conflicted files, not -A.** This was a
					// hard-learned lesson: the merge workspace itself lives under
					// `.anser/runs/<id>/merge`, and `.anser` is usually not in
					// .gitignore — `add -A` would add this directory along with
					// itself into the index, failing the commit. Adding only the
					// conflicted files avoids that and also ensures other files
					// the agent touched are not silently committed.
					addArgs := append([]string{"add", "--"}, conflicts...)
					if _, aerr := gitIn(mergeDir, addArgs...); aerr != nil {
						return MergeOutcome{
							Status:      "needs_review",
							Merged:      out.Merged,
							Conflicts:   conflicts,
							ResolveNote: res.Note,
							Message: fmt.Sprintf("agent 解开了 %s 的冲突，但暂存失败: %v",
								strings.Join(conflicts, ", "), aerr),
						}, nil
					}
					if _, cerr := gitIn(mergeDir, "commit", "--no-edit"); cerr != nil {
						return MergeOutcome{
							Status:    "needs_review",
							Merged:    out.Merged,
							Conflicts: conflicts,
							ResolveNote: res.Reason,
							Message: fmt.Sprintf("agent 解开了 %s 的冲突，但提交失败: %v",
								strings.Join(conflicts, ", "), cerr),
						}, nil
					}
					out.Resolved = true
					out.ResolveNote = res.Note
					out.Warnings = append(out.Warnings, res.Warnings...)
					out.Merged = append(out.Merged, br)
					continue
				}

				// Resolution is untrustworthy: fall back to a human, carrying the
				// reason along.
				//
				// Do not abort: keeping the worktree as-is is pointless (defer
				// deletes it), but explain why the agent's attempt failed;
				// otherwise the user thinks "the agent couldn't handle it" when
				// in reality "it deleted half the implementation".
				return MergeOutcome{
					Status:      "needs_review",
					Merged:      out.Merged,
					Conflicts:   conflicts,
					ResolveNote: res.Note,
					Message: fmt.Sprintf("合并 %s 时冲突，agent 尝试后未通过检查: %s",
						br, res.Reason),
				}, nil
			}

			// No resolver configured: hand over to a human directly.
			return MergeOutcome{
				Status:    "needs_review",
				Merged:    out.Merged,
				Conflicts: conflicts,
				Message: fmt.Sprintf("合并 %s 时冲突，需要人工处理: %s",
					br, strings.Join(conflicts, ", ")),
			}, nil
		}
		out.Merged = append(out.Merged, br)
	}

	out.Message = fmt.Sprintf("已合并 %d 个分支到 %s", len(out.Merged), target)
	return out, nil
}

// resolveConflict lets an agent try to resolve a conflict once and checks
// whether the result is trustworthy.
//
// Order matters: **capture the original content of both sides before the agent
// touches anything**. After resolution git's stage 2/3 are gone, and comparing
// "what both sides originally were" is no longer possible — yet the survival
// check relies on exactly that comparison to detect "a whole side was deleted".
func resolveConflict(mergeDir string, conflicts []string, opts MergeOptions) ResolveOutcome {
	out := ResolveOutcome{Attempted: true, Files: conflicts}

	sides := conflictSides(mergeDir, conflicts)
	if len(sides) == 0 {
		out.Reason = "抓不到冲突的两侧内容，无法验证解决结果是否可信"
		return out
	}

	out.Resolved = false

	prompt := BuildConflictPrompt(conflicts, opts.Verify)
	note, err := opts.Resolver.Resolve(mergeDir, conflicts, prompt)
	if err != nil {
		out.Reason = "agent 执行失败: " + err.Error()
		return out
	}
	// Record the agent's explanation first, then run checks.
	//
	// Order matters: when a check fails, Reason is overwritten with the failure
	// reason, but what the agent intended is still worth showing the user —
	// "it planned to delete betaFeature" and "it deleted betaFeature so it was
	// rejected" are two complementary pieces of information.
	out.Note = strings.TrimSpace(note)
	out.Reason = out.Note

	// Gates one + two: no leftover conflict markers, and both sides' content is
	// still present.
	warnings, err := CheckResolution(mergeDir, sides)
	if err != nil {
		out.Reason = err.Error()
		return out
	}
	out.Warnings = warnings

	// Gate three: verification commands must pass.
	//
	// Placed after the survival check: first confirm nothing was deleted, then
	// confirm nothing was broken. In reverse, a "resolution" that deleted both
	// sides might pass verification for having "no syntax errors" — an empty
	// file compiles (in some languages).
	if len(opts.Verify) > 0 {
		res := RunVerify(context.Background(), mergeDir, Verify{Commands: opts.Verify})
		if !res.Passed && !res.Skipped {
			out.Reason = "解决后验证未通过: " + res.Error().Error()
			return out
		}
	}

	out.Resolved = true
	return out
}

// conflictSides captures the original content of both sides of conflicted
// files.
//
// Must be captured before the agent acts: after resolution git's stage 2/3
// are gone, and comparing "what both sides originally were" is no longer
// possible.
//
// stage 2 = ours (current branch), stage 3 = theirs (the merged-in branch).
// Fetched with `git show :2:<path>` / `:3:<path>`.
func conflictSides(mergeDir string, files []string) map[string][2]string {
	out := make(map[string][2]string, len(files))
	for _, rel := range files {
		ours, err := gitIn(mergeDir, "show", ":2:"+rel)
		if err != nil {
			continue
		}
		theirs, err := gitIn(mergeDir, "show", ":3:"+rel)
		if err != nil {
			continue
		}
		out[rel] = [2]string{ours, theirs}
	}
	return out
}

// conflictFiles returns the list of currently conflicted files in the merge.
//
// `git diff --name-only --diff-filter=U` lists only "unmerged" paths, exactly
// the conflicted files. ls-files -u would also work, but diff's output is more
// direct.
func conflictFiles(mergeDir string) []string {
	out, err := gitIn(mergeDir, "diff", "--name-only", "--diff-filter=U")
	if err != nil {
		return nil
	}
	var files []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			files = append(files, line)
		}
	}
	return files
}
