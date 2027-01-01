package main

import (
	"fmt"
	"strings"
)

// Accepting a run: applies the merged branch onto the user's current branch.
//
// This step differs in nature from all the preceding steps. Those all operate inside an isolated
// worktree, so failure does not affect the user's workspace; this step **modifies the branch the
// user is currently using**. So there is one iron rule by design:
//
//	either complete success, or nothing changed at all.
//
// Concretely, check all preconditions first and act only when all hold. If any fails, refuse and
// explain why — rather than "try it and see". A mid-way failure would leave the user in a
// half-finished state, which is much worse than a direct refusal.

// AcceptResult is the result of accepting a run.
type AcceptResult struct {
	// Accepted indicates the changes have been applied to the current branch.
	Accepted bool
	// Branch is the name of the current branch after accepting.
	Branch string
	// SHA is the commit hash after accepting.
	SHA string
	// Message is a one-line human-readable message.
	Message string
}

// AcceptRun applies a run's merge result to the current branch.
//
// Preconditions (any unmet condition means refusal, no changes made):
//   - The merged branch exists
//   - The working tree is clean (no uncommitted changes)
//   - Not in the middle of a merge conflict
//
// Why require a clean working tree: if the user has uncommitted changes, the merge would mix
// them with the crew's changes. On conflict it would be impossible to tell "the part I did not
// commit" from "the part crew changed", and git's --abort would discard both.
func AcceptRun(repoRoot, runID string) (AcceptResult, error) {
	merged := "anser/" + runID + "/merged"

	// The branch must exist.
	if _, err := gitIn(repoRoot, "rev-parse", "--verify", merged); err != nil {
		return AcceptResult{}, fmt.Errorf("接受: 找不到合并分支 %s（这次运行可能还没合并）", merged)
	}

	// Must not be mid-conflict.
	//
	// A MERGE_HEAD means the previous merge has not finished. Merging in this state would mix two
	// conflicts together, making it impossible afterwards to tell which line belongs to which merge.
	if _, err := gitIn(repoRoot, "rev-parse", "--verify", "--quiet", "MERGE_HEAD"); err == nil {
		return AcceptResult{}, fmt.Errorf("接受: 当前仓库有未完成的合并，先解决或放弃它")
	}

	// The working tree must be clean.
	//
	// --porcelain lists untracked files, which should not block accepting: user-created draft
	// files are unrelated to this merge. So use --untracked-files=no.
	status, err := gitIn(repoRoot, "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return AcceptResult{}, fmt.Errorf("接受: 检查工作区: %w", err)
	}
	if strings.TrimSpace(status) != "" {
		return AcceptResult{}, fmt.Errorf(
			"接受: 工作区有未提交的改动，先提交或暂存它们（否则 crew 的改动会和你的混在一起）:\n%s",
			strings.TrimSpace(status))
	}

	// Current branch name. Use symbolic-ref rather than rev-parse --abbrev-ref: the latter returns
	// "HEAD" on a detached HEAD, and "apply to the current branch" is meaningless there — we should
	// refuse explicitly rather than guessing a target.
	branch, err := gitIn(repoRoot, "symbolic-ref", "--short", "HEAD")
	if err != nil {
		return AcceptResult{}, fmt.Errorf("接受: 当前不在任何分支上（detached HEAD），先切到一个分支")
	}
	branch = strings.TrimSpace(branch)

	// Record the commit hash before accepting, for rollback on failure.
	before, err := gitIn(repoRoot, "rev-parse", "HEAD")
	if err != nil {
		return AcceptResult{}, fmt.Errorf("接受: 取当前提交号: %w", err)
	}
	before = strings.TrimSpace(before)

	// Merge. --no-ff preserves the shape "this is a merge".
	//
	// In theory this cannot conflict: the merged branch was created from the current HEAD, and a
	// clean working tree means HEAD has not changed. But if the user committed something after
	// crew finished, a conflict is possible — roll back in that case.
	if _, err := gitIn(repoRoot, "merge", "--no-ff", "--no-edit", "-m",
		"anser: 接受运行 "+runID, merged); err != nil {
		// Roll back to before accepting.
		//
		// Use reset --hard rather than merge --abort: abort only works on conflicts, while failure
		// here may have other causes (e.g. a hook rejecting it). reset --hard to before works generally.
		_, _ = gitIn(repoRoot, "reset", "--hard", before)
		return AcceptResult{}, fmt.Errorf(
			"接受: 合并失败，已回退到 %s: %v\n（如果当前分支在 crew 跑完后有新的提交，先 rebase 或合并它）",
			truncateSHA(before), err)
	}

	after, err := gitIn(repoRoot, "rev-parse", "HEAD")
	if err != nil {
		return AcceptResult{}, fmt.Errorf("接受: 取提交号: %w", err)
	}

	return AcceptResult{
		Accepted: true,
		Branch:   branch,
		SHA:      strings.TrimSpace(after),
		Message:  fmt.Sprintf("已接受运行 %s 到分支 %s", runID, branch),
	}, nil
}

// DiscardRun discards a run's merge result.
//
// It only deletes the merged branch and leaves the current branch untouched — so it is always
// safe. It is the opposite of "accept" but needs no precondition checks: discarding a branch that
// was never accepted does not affect the user's workspace.
func DiscardRun(repoRoot, runID string) error {
	merged := "anser/" + runID + "/merged"
	// -D rather than -d: this branch may not have been merged into anything, and -d would refuse
	// with "not fully merged". The user explicitly asked to discard it, so it should be deleted.
	if _, err := gitIn(repoRoot, "branch", "-D", merged); err != nil {
		// A nonexistent branch is not an error: there may never have been a merge (no changes).
		return nil
	}
	return nil
}

// truncateSHA shortens a commit hash for display.
func truncateSHA(sha string) string {
	if len(sha) <= 8 {
		return sha
	}
	return sha[:8]
}
