package main

import (
	"fmt"
	"strings"
)

// 接受一次运行：把合并好的分支接到用户当前分支上。
//
// 这一步和前面所有步骤的性质不同。前面都是在一个隔离的 worktree
// 里折腾，失败了不影响用户的工作区；而这一步**会改用户正在用的
// 分支**。所以设计上有一条铁律：
//
//	要么完整成功，要么什么都没变。
//
// 具体做法是先检查所有前置条件，全部满足才动手。任何一个不满足
// 就拒绝执行并说明原因 —— 而不是「试一下，失败了再说」。因为
// 中途失败会把用户留在半完成的状态里，那比直接拒绝糟得多。

// AcceptResult 是接受一次运行的结果。
type AcceptResult struct {
	// Accepted 表示改动已经被接到当前分支上。
	Accepted bool
	// Branch 是接受之后当前分支的名字。
	Branch string
	// SHA 是接受之后的提交号。
	SHA string
	// Message 是给人看的一句话。
	Message string
}

// AcceptRun 把一次运行的合并结果接到当前分支。
//
// 前置条件（任一不满足就拒绝，不做任何改动）：
//   - 合并分支存在
//   - 工作区干净（没有未提交改动）
//   - 不在合并冲突的中间态
//
// 为什么要求工作区干净：如果用户有未提交的改动，合并会把它们
// 和 crew 的改动混在一起。冲突时无法区分「哪部分是我没提交的」
// 和「哪部分是 crew 改的」，而 git 的 --abort 会把两者一起丢掉。
func AcceptRun(repoRoot, runID string) (AcceptResult, error) {
	merged := "anser/" + runID + "/merged"

	// 分支必须存在。
	if _, err := gitIn(repoRoot, "rev-parse", "--verify", merged); err != nil {
		return AcceptResult{}, fmt.Errorf("接受: 找不到合并分支 %s（这次运行可能还没合并）", merged)
	}

	// 不能在冲突中间态。
	//
	// 有 MERGE_HEAD 说明上一次合并还没结束。在这种状态下再合并
	// 会把两个冲突混在一起，之后无法区分哪一行属于哪次合并。
	if _, err := gitIn(repoRoot, "rev-parse", "--verify", "--quiet", "MERGE_HEAD"); err == nil {
		return AcceptResult{}, fmt.Errorf("接受: 当前仓库有未完成的合并，先解决或放弃它")
	}

	// 工作区必须干净。
	//
	// --porcelain 会列出未跟踪文件，而它们不该阻止接受：
	// 用户新建的草稿文件和这次合并无关。所以用 --untracked-files=no。
	status, err := gitIn(repoRoot, "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return AcceptResult{}, fmt.Errorf("接受: 检查工作区: %w", err)
	}
	if strings.TrimSpace(status) != "" {
		return AcceptResult{}, fmt.Errorf(
			"接受: 工作区有未提交的改动，先提交或暂存它们（否则 crew 的改动会和你的混在一起）:\n%s",
			strings.TrimSpace(status))
	}

	// 当前分支名。用 symbolic-ref 而不是 rev-parse --abbrev-ref：
	// 后者在 detached HEAD 时返回 "HEAD"，而那种状态下「接到当前分支」
	// 没有意义 —— 应该明确拒绝而不是猜一个目标。
	branch, err := gitIn(repoRoot, "symbolic-ref", "--short", "HEAD")
	if err != nil {
		return AcceptResult{}, fmt.Errorf("接受: 当前不在任何分支上（detached HEAD），先切到一个分支")
	}
	branch = strings.TrimSpace(branch)

	// 记录接受前的提交号，用于失败时回退。
	before, err := gitIn(repoRoot, "rev-parse", "HEAD")
	if err != nil {
		return AcceptResult{}, fmt.Errorf("接受: 取当前提交号: %w", err)
	}
	before = strings.TrimSpace(before)

	// 合并。--no-ff 保留「这是一次合并」的形状。
	//
	// 这里理论上不会冲突：merged 分支是从当前 HEAD 拉出来的，
	// 而工作区干净意味着当前 HEAD 没变过。但如果用户在 crew 跑完
	// 之后又提交了东西，就可能冲突 —— 那种情况下回退。
	if _, err := gitIn(repoRoot, "merge", "--no-ff", "--no-edit", "-m",
		"anser: 接受运行 "+runID, merged); err != nil {
		// 回退到接受前。
		//
		// 用 reset --hard 而不是 merge --abort：abort 只在冲突时
		// 有效，而这里的失败可能是别的原因（比如 hook 拒绝）。
		// reset --hard 到 before 是通用的。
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

// DiscardRun 丢掉一次运行的合并结果。
//
// 只是删掉合并分支，不动当前分支 —— 所以它总是安全的。
// 这是「接受」的反面，但不需要任何前置检查：丢掉一个
// 没被接受过的分支不会影响用户的工作区。
func DiscardRun(repoRoot, runID string) error {
	merged := "anser/" + runID + "/merged"
	// -D 而不是 -d：这个分支可能没被任何东西合并过，
	// 而 -d 会以「未合并」为由拒绝。用户明确要丢，就该丢。
	if _, err := gitIn(repoRoot, "branch", "-D", merged); err != nil {
		// 分支不存在不算错误：可能本来就没合并过（没有改动）。
		return nil
	}
	return nil
}

// truncateSHA 截短提交号用于展示。
func truncateSHA(sha string) string {
	if len(sha) <= 8 {
		return sha
	}
	return sha[:8]
}
