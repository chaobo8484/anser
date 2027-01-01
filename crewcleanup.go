package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// branchChangedFiles returns the files changed in a member branch relative to the base line recorded when its worktree was created.
func branchChangedFiles(ws *Workspace, branch string) []string {
	if ws == nil || strings.TrimSpace(ws.Base) == "" || strings.TrimSpace(branch) == "" {
		return nil
	}
	out, err := gitIn(ws.Dir, "diff", "--name-only", ws.Base, branch)
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var files []string
	for _, line := range strings.Split(out, "\n") {
		f := strings.TrimSpace(filepath.ToSlash(line))
		if f == "" || seen[f] {
			continue
		}
		seen[f] = true
		files = append(files, f)
	}
	sort.Strings(files)
	return files
}

// removeRunWorktrees cleans up all temporary worktrees created by a run (including lead and members).
// It only deletes the working directories and git worktree registrations; branches, reports, and event logs are kept. For non-git
// directories it simply removes .anser/runs/<id>/ws.
func removeRunWorktrees(repoRoot, runID string) {
	if strings.TrimSpace(repoRoot) == "" || strings.TrimSpace(runID) == "" {
		return
	}
	wsRoot := filepath.Join(repoRoot, ".anser", "runs", runID, "ws")
	if _, err := os.Stat(wsRoot); err != nil {
		return
	}
	if isGitRepo(repoRoot) {
		entries, _ := os.ReadDir(wsRoot)
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			dir := filepath.Join(wsRoot, e.Name())
			cmd := exec.Command("git", "worktree", "remove", "--force", dir)
			cmd.Dir = repoRoot
			hideWindow(cmd)
			if err := cmd.Run(); err != nil {
				_ = os.RemoveAll(dir)
			}
		}
		prune := exec.Command("git", "worktree", "prune")
		prune.Dir = repoRoot
		hideWindow(prune)
		_ = prune.Run()
	}
	_ = os.RemoveAll(wsRoot)
}

// deleteRunBranches deletes all local branches created by a run (anser/<run-id>/*).
func deleteRunBranches(repoRoot, runID string) {
	deleteRunBranchesExcept(repoRoot, runID, "")
}

// deleteRunBranchesExcept deletes the branches created by a run, except the one specified by keep.
func deleteRunBranchesExcept(repoRoot, runID, keep string) {
	if strings.TrimSpace(repoRoot) == "" || strings.TrimSpace(runID) == "" || !isGitRepo(repoRoot) {
		return
	}
	out, err := gitIn(repoRoot, "for-each-ref", "--format=%(refname:short)", "refs/heads/anser/"+runID+"/")
	if err != nil {
		return
	}
	var branches []string
	for _, line := range strings.Split(out, "\n") {
		if b := strings.TrimSpace(line); b != "" {
			branches = append(branches, b)
		}
	}
	// The merged branch may not match the prefix if the run failed, so try it as well.
	merged := "anser/" + runID + "/merged"
	if !containsString(branches, merged) {
		branches = append(branches, merged)
	}
	for _, b := range branches {
		if keep != "" && b == keep {
			continue
		}
		_, _ = gitIn(repoRoot, "branch", "-D", b)
	}
}

func containsString(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// cleanupRunArtifacts cleans up temporary workspaces and branches after a run is accepted/discarded.
func cleanupRunArtifacts(repoRoot, runID string, deleteBranches bool) {
	removeRunWorktrees(repoRoot, runID)
	if deleteBranches {
		deleteRunBranches(repoRoot, runID)
	}
}

const (
	// crewRunArchiveRetention is the maximum number of run archives kept under .anser/runs.
	crewRunArchiveRetention = 50
	// crewRunRetentionMaxAge is the maximum age of a kept archive; it is deleted only when both the age and count limits are exceeded.
	crewRunRetentionMaxAge = 90 * 24 * time.Hour
)

// gcProjectStorage runs a lightweight cleanup on startup/workspace switch:
//   - cleans up ws worktrees left over from all inactive runs;
//   - deletes old run archive directories that exceed the count/age limits;
//   - ensures the project's .anser/.gitignore ignores local run artifacts.
func (c *CrewService) gcProjectStorage(root string) {
	root = strings.TrimSpace(root)
	if root == "" {
		return
	}
	ensureProjectAnserGitignore(root)
	runsDir := filepath.Join(root, ".anser", "runs")
	entries, err := os.ReadDir(runsDir)
	if err != nil {
		return
	}
	active := map[string]bool{}
	if c != nil {
		c.mu.RLock()
		for id := range c.runs {
			active[id] = true
		}
		c.mu.RUnlock()
		// Tickets still open in SQLite are either waiting to resume after restart or waiting to be retried/processed;
		// cleanup keeps their worktrees and archives so unfinished work is not deleted before recovery.
		if c.store != nil {
			if openTickets, err := c.store.ListOpenTickets(root); err == nil {
				for _, t := range openTickets {
					active[t.ID] = true
				}
			}
		}
	}
	type runEntry struct {
		id  string
		dir string
		mod time.Time
	}
	dirs := make([]runEntry, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		id := entry.Name()
		dir := filepath.Join(runsDir, id)
		if !active[id] {
			wsRoot := filepath.Join(dir, "ws")
			if _, err := os.Stat(wsRoot); err == nil {
				removeRunWorktrees(root, id)
			}
		}
		info, _ := entry.Info()
		mod := time.Now()
		if info != nil {
			mod = info.ModTime()
		}
		dirs = append(dirs, runEntry{id: id, dir: dir, mod: mod})
	}
	sort.Slice(dirs, func(i, j int) bool {
		if !dirs[i].mod.Equal(dirs[j].mod) {
			return dirs[i].mod.After(dirs[j].mod)
		}
		return dirs[i].id > dirs[j].id
	})
	cutoff := time.Now().Add(-crewRunRetentionMaxAge)
	for i, d := range dirs {
		if active[d.id] {
			continue
		}
		if i < crewRunArchiveRetention {
			continue
		}
		if d.mod.After(cutoff) {
			continue
		}
		_ = os.RemoveAll(d.dir)
	}
}
