package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// 合并：把各节点分支上的改动收拢到一条主线上。
//
// 这里有一个前提经常被忽略：**agent 写出的文件默认不在分支上**。
// `git worktree add -B` 只创建分支，agent 的写入留在工作区里，
// 是未提交改动。没有 Commit 这一步，「合并分支」什么也合不到 ——
// 而且不会报错，因为空合并是合法的。那种静默失败最难查。
//
// 关于「不做自动合并」：Conductor 的结论是不自动解决冲突，
// 冲突交给 agent、审查交给人。这里遵循同样的原则 —— 执行器
// 只做机械的部分（提交、尝试合并），冲突就停下并交出来，
// 绝不猜「保留谁的那一行」。

// CommitResult 是一次节点提交的结果。
type CommitResult struct {
	// Committed 为 false 表示没有可提交的改动。
	//
	// 这不是错误：一个只读节点（比如审查员）本来就不改文件。
	// 但如果它声明了 Writes 却什么都没改，调用方值得知道。
	Committed bool
	// SHA 是提交号，Committed 为 true 时有效。
	SHA string
	// Files 是这次提交涉及的文件数。
	Files int
}

// CommitWorkspace 把节点工作区里的改动提交到它自己的分支。
//
// 只提交 `git add -A` 会带上的东西。工作区是节点的私有副本，
// 所以「全部提交」在这里是安全的 —— 没有别人的改动会混进来。
//
// 空提交要跳过而不是硬造一个：一个没改任何文件的节点留下空提交，
// 会让后续的合并历史里充满噪声，也让「这个节点到底做了什么」
// 变得需要点开每个提交才能回答。
func CommitWorkspace(ws *Workspace, nodeName string) (CommitResult, error) {
	if ws == nil || ws.root == "" || ws.Branch == "" {
		return CommitResult{}, nil
	}

	// 先看有没有改动。`git status --porcelain` 为空表示干净。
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

	// 用固定格式的提交信息：一眼能看出是哪个节点、哪次运行。
	msg := "anser: " + nodeName
	if _, err := gitIn(ws.Dir, "commit", "-m", msg, "--no-verify"); err != nil {
		// --no-verify 跳过 pre-commit 钩子：用户的钩子可能跑
		// lint 或测试，那会让提交失败并掩盖真正的问题
		// （钩子的失败原因和节点的产出混在一起，无法区分）。
		// 验证是闸门的职责，不是提交的。
		return CommitResult{}, fmt.Errorf("提交: git commit: %w", err)
	}

	sha, err := gitIn(ws.Dir, "rev-parse", "HEAD")
	if err != nil {
		return CommitResult{}, fmt.Errorf("提交: 取 SHA: %w", err)
	}

	// 数一下这次提交改了几个文件，用于运行记录。
	files, _ := gitIn(ws.Dir, "show", "--stat", "--oneline", "HEAD")

	return CommitResult{
		Committed: true,
		SHA:       strings.TrimSpace(sha),
		Files:     countChangedFiles(files),
	}, nil
}

// countChangedFiles 从 `git show --stat` 的输出里数文件数。
//
// 取最后一行「N files changed」里的 N。取不到就返回 0 ——
// 这只是运行记录里的一个数字，不值得为它报错。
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

// gitIn 在目录里跑一条 git 命令，返回合并后的输出。
func gitIn(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return string(out), err
}

/* ------------------------------------------------------------------ */
/* 合并                                                                */
/* ------------------------------------------------------------------ */

// MergeOptions 是合并的可选行为。
type MergeOptions struct {
	// Resolver 用来解决冲突。nil 表示不试，直接报 needs_review。
	Resolver ConflictResolver
	// Verify 是解决后要跑的检查。空表示不检查。
	Verify []string
}

// ConflictResolver 是解冲突的执行者。
//
// 抽成接口而不是直接依赖 Adapter：解冲突和「跑一个节点」是两件事
// （前者在合并工作区里、没有产物契约、有额外的存活检查），
// 而且测试需要一个不启动真实进程的假实现。
type ConflictResolver interface {
	// Resolve 在 dir 里解决 conflicts 这些文件的冲突。
	// 返回 agent 的说明文字，出错时返回 error。
	Resolve(dir string, conflicts []string, prompt string) (string, error)
}

// MergeOutcome 是一次合并的结局。
type MergeOutcome struct {
	// Status 是 done / needs_review / failed 之一。
	//
	// needs_review 是这里最重要的一个：它表示「合并遇到了需要人
	// 判断的情况」，通常是冲突。这不是失败 —— 代码本身可能是对的，
	// 只是两条改动碰到了同一处。把它标成 failed 会让人以为节点坏了，
	// 而实际上要做的只是选一边。
	Status string
	// Merged 是成功合进来的分支。
	Merged []string
	// Conflicts 是冲突的文件（相对路径）。
	Conflicts []string
	// Resolved 表示冲突是 agent 解决的（不是人工）。
	Resolved bool
	// ResolveNote 是 agent 对解决方式的说明。
	ResolveNote string
	// Warnings 是「解开了但可疑」的地方。
	Warnings []string
	// Message 是给人看的一句话。
	Message string
}

// MergeBranches 把若干节点分支合并进一个目标分支。
//
// **必须在独立的 worktree 里做。** 这是踩过的坑：最初用
// `git checkout -B` 在主仓库里创建目标分支，结果把用户的工作区
// 切走了 —— 合并出来的文件直接出现在用户的目录里，而那时
// 他还没点「接受」。这等于替他做了决定，而且没有回退点。
//
// 现在的做法：建一个临时 worktree，在里面 checkout + merge，
// 完成后只留下目标分支，worktree 删掉。用户的工作区一动不动。
//
// 合并顺序按传入顺序，遇到冲突立即停下 —— 继续合后面的分支会
// 让冲突状态变得更难读。
func MergeBranches(repoRoot, runID string, branches []string, opts MergeOptions) (MergeOutcome, error) {
	if len(branches) == 0 {
		return MergeOutcome{Status: "done", Message: "没有需要合并的分支"}, nil
	}

	target := "anser/" + runID + "/merged"
	mergeDir := filepath.Join(repoRoot, ".anser", "runs", runID, "merge")

	// 清掉可能残留的合并工作区（重跑同一次运行）。
	if _, err := os.Stat(mergeDir); err == nil {
		rm := exec.Command("git", "worktree", "remove", "--force", mergeDir)
		rm.Dir = repoRoot
		if _, rmErr := rm.CombinedOutput(); rmErr != nil {
			if err := os.RemoveAll(mergeDir); err != nil {
				return MergeOutcome{}, fmt.Errorf("合并: 清理旧合并目录: %w", err)
			}
		}
	}
	prune := exec.Command("git", "worktree", "prune")
	prune.Dir = repoRoot
	_ = prune.Run()

	if err := os.MkdirAll(filepath.Dir(mergeDir), 0o755); err != nil {
		return MergeOutcome{}, fmt.Errorf("合并: %w", err)
	}

	// --detach 而不是 -b：我们要的是一个临时工作目录，
	// 不是一条新分支。分支在下面显式创建。
	add := exec.Command("git", "worktree", "add", "--detach", mergeDir, "HEAD")
	add.Dir = repoRoot
	if out, err := add.CombinedOutput(); err != nil {
		return MergeOutcome{}, fmt.Errorf("合并: 创建合并工作区: %s: %w",
			strings.TrimSpace(string(out)), err)
	}
	// 无论如何都要清掉这个临时目录：它只是合并的舞台，
	// 留着会让 .anser 里堆一堆过期 checkout。
	defer func() {
		rm := exec.Command("git", "worktree", "remove", "--force", mergeDir)
		rm.Dir = repoRoot
		_ = rm.Run()
	}()

	// 在临时工作区里建目标分支。
	if _, err := gitIn(mergeDir, "checkout", "-B", target, "HEAD"); err != nil {
		return MergeOutcome{}, fmt.Errorf("合并: 创建目标分支: %w", err)
	}

	out := MergeOutcome{Status: "done"}
	for _, br := range branches {
		// --no-ff 保留「这是一次合并」的形状：让历史里能看出
		// 哪个节点的改动是从哪条分支来的。fast-forward 会把它
		// 抹平成线性历史，事后无法区分。
		if _, err := gitIn(mergeDir, "merge", "--no-ff", "--no-edit", "-m",
			"anser: 合并 "+br, br); err != nil {
			// 合并失败先看是不是冲突，再决定状态。
			conflicts := conflictFiles(mergeDir)
			if len(conflicts) == 0 {
				// 不是冲突的失败（比如分支不存在）：这是真错误。
				return MergeOutcome{
					Status:  "failed",
					Merged:  out.Merged,
					Message: fmt.Sprintf("合并 %s 失败: %v", br, err),
				}, nil
			}

			// 有冲突：先让 agent 试一次。
			//
			// 为什么值得试：多数冲突是机械的（两边改了相邻的行、
			// 都加了一个 import），让人来做是在浪费他的时间。
			//
			// 但 agent 的解决必须被检查 —— 见 CheckResolution 的注释。
			if opts.Resolver != nil {
				res := resolveConflict(mergeDir, conflicts, opts)
				if res.Resolved {
					// 解决成功：把结果 stage + 提交，继续合后面的分支。
					//
					// 必须先 `git add`：在冲突状态下，git 不会自动把
					// 工作区的改动收进 index —— 它认为冲突还没被
					// 「解决」。不 add 直接 commit 会以 exit 128 失败
					// （nothing to commit 或 unmerged paths）。
					//
					// **只 add 冲突文件，不用 -A。** 这是踩过的坑：
					// 合并工作区本身位于 `.anser/runs/<id>/merge`，
					// 而 `.anser` 通常不在 .gitignore 里 —— `add -A`
					// 会把这个目录连同它自己一起加进 index，于是
					// commit 失败。只加冲突文件既避开了这个问题，
					// 也保证了 agent 顺手改的其他文件不会被悄悄提交。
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

				// 解决不可信：退回人工，但把原因带上。
				//
				// 不 abort：让 worktree 保持原样没意义（它会被 defer 删掉），
				// 但要把 agent 为什么不行的原因说清楚，否则用户会以为
				// 「agent 没能处理」，而实际可能是「它删掉了半个实现」。
				return MergeOutcome{
					Status:      "needs_review",
					Merged:      out.Merged,
					Conflicts:   conflicts,
					ResolveNote: res.Note,
					Message: fmt.Sprintf("合并 %s 时冲突，agent 尝试后未通过检查: %s",
						br, res.Reason),
				}, nil
			}

			// 没配 resolver：直接交给人。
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

// resolveConflict 让 agent 试解一次冲突，并检查结果是否可信。
//
// 顺序很重要：**先抓两侧原始内容，再让 agent 动手**。解决之后
// git 的 stage 2/3 就没了，那时再想对比「原来两边是什么」已经
// 不可能 —— 而存活检查正是靠这个对比来发现「整侧被删掉」。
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
	// 先记下 agent 的说法，再跑检查。
	//
	// 顺序重要：检查失败时 Reason 会被覆盖成失败原因，但 agent
	// 想做什么仍然值得让用户看到 —— 「它打算删掉 betaFeature」
	// 和「它删掉了 betaFeature 所以被拒」是两条互补的信息。
	out.Note = strings.TrimSpace(note)
	out.Reason = out.Note

	// 闸门一 + 二：没有残留标记，且两侧内容都还活着。
	warnings, err := CheckResolution(mergeDir, sides)
	if err != nil {
		out.Reason = err.Error()
		return out
	}
	out.Warnings = warnings

	// 闸门三：验证命令必须通过。
	//
	// 放在存活检查之后：先确认它没删东西，再确认它没写坏。
	// 反过来的话，一个把两侧都删掉的「解决」可能因为「没有语法
	// 错误」而通过验证 —— 空文件是能编译的（在某些语言里）。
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

// conflictSides 抓取冲突文件的两侧原始内容。
//
// 必须在 agent 动手之前抓：解决之后 git 的 stage 2/3 就没了，
// 那时再想对比「原来两边是什么」已经不可能。
//
// stage 2 = ours（当前分支），stage 3 = theirs（被合进来的分支）。
// 用 `git show :2:<path>` / `:3:<path>` 取。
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

// conflictFiles 返回当前合并冲突的文件列表。
//
// `git diff --name-only --diff-filter=U` 只列「未合并」的路径，
// 正是冲突文件。用 ls-files -u 也可以，但 diff 的输出更直接。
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
