package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestEmptyGitRepoFallsBack 验证刚 git init、还没有提交的仓库
// 会退化成普通目录，而不是在 worktree 创建时炸掉。
//
// 这个场景很常见：用户新建项目，git init，然后立刻让 crew
// 帮忙写初始代码。此时 HEAD 不存在，`git worktree add ... HEAD`
// 会以 `invalid reference: HEAD` 失败 —— 每个节点都失败，
// 而错误信息说的是 git 内部状态，跟「还没提交」联系不起来。
func TestEmptyGitRepoFallsBack(t *testing.T) {
	root := t.TempDir()
	// 只 init，不 commit
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init 失败: %v: %s", err, out)
	}

	if !isGitRepo(root) {
		t.Fatal("isGitRepo 应该认出这是 git 仓库")
	}
	if canUseWorktree(root) {
		t.Fatal("没有提交的仓库不该被判定为可以建 worktree")
	}

	// 放一个项目文件，验证退化路径也会复制
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ws, err := NewWorkspace(root, "run-empty", "node-a")
	if err != nil {
		t.Fatalf("空仓库应该退化成普通目录而不是失败: %v", err)
	}

	// 退化成普通目录：Branch 应为空
	if ws.Branch != "" {
		t.Errorf("退化路径不该有分支，实际 %q", ws.Branch)
	}

	// 项目文件必须在工作区里
	if _, err := os.Stat(filepath.Join(ws.Dir, "go.mod")); err != nil {
		t.Errorf("退化路径没有复制项目文件: %v", err)
	}

	// 清理不该出错（没有 worktree 可删）
	ws.Cleanup(false)
}

// TestGitRepoWithCommitUsesWorktree 验证有提交的仓库走 worktree。
//
// 对照组：如果 canUseWorktree 总是返回 false，上面的测试
// 也会通过，但 worktree 隔离就完全失效了。
func TestGitRepoWithCommitUsesWorktree(t *testing.T) {
	root := t.TempDir()
	setupRepo(t, root) // 含 commit

	if !canUseWorktree(root) {
		t.Fatal("有提交的仓库应该能用 worktree")
	}

	ws, err := NewWorkspace(root, "run-wt", "node-a")
	if err != nil {
		t.Fatalf("创建 worktree 失败: %v", err)
	}
	defer ws.Cleanup(false)

	if ws.Branch == "" {
		t.Error("worktree 路径应该有分支名")
	}
	if _, err := os.Stat(filepath.Join(ws.Dir, "README.md")); err != nil {
		t.Errorf("worktree 里缺少 tracked 文件: %v", err)
	}
}

// TestCopyProjectFilesSkipsHeavyDirs 验证依赖目录不被复制。
//
// node_modules 动辄几十万文件，复制它会让「创建工作区」
// 从毫秒级变成分钟级，而且 agent 需要的是源码不是依赖。
func TestCopyProjectFilesSkipsHeavyDirs(t *testing.T) {
	root := t.TempDir() // 非 git

	// 正常项目文件
	writeFile(t, filepath.Join(root, "package.json"), "{}")
	writeFile(t, filepath.Join(root, "src", "index.ts"), "export {}\n")
	// 不该被复制的
	writeFile(t, filepath.Join(root, "node_modules", "react", "index.js"), "module.exports={}")
	writeFile(t, filepath.Join(root, ".git", "config"), "[core]")
	writeFile(t, filepath.Join(root, ".anser", "runs", "x", "junk.txt"), "junk")

	ws, err := NewWorkspace(root, "run-skip", "node-a")
	if err != nil {
		t.Fatal(err)
	}

	// 该有的
	for _, rel := range []string{"package.json", "src/index.ts"} {
		if _, err := os.Stat(filepath.Join(ws.Dir, rel)); err != nil {
			t.Errorf("应该复制 %s: %v", rel, err)
		}
	}
	// 不该有的
	for _, rel := range []string{
		"node_modules/react/index.js",
		".git/config",
		".anser/runs/x/junk.txt",
	} {
		if _, err := os.Stat(filepath.Join(ws.Dir, rel)); err == nil {
			t.Errorf("不该复制 %s", rel)
		}
	}
}

// TestNonGitWorkspaceHasProjectFiles 验证非 git 项目的工作区
// 不是空目录。
//
// 这一点曾经漏掉，后果严重：agent 看不到 go.mod、现有源码，
// 只能凭 prompt 凭空写孤立文件。而这个 bug 在 git 项目里
// 完全看不到（worktree 自带 tracked 文件）。
func TestNonGitWorkspaceHasProjectFiles(t *testing.T) {
	root := t.TempDir()

	writeFile(t, filepath.Join(root, "go.mod"), "module demo\n")
	writeFile(t, filepath.Join(root, "main.go"), "package main\n\nfunc main() {}\n")
	writeFile(t, filepath.Join(root, "internal", "svc", "svc.go"), "package svc\n")

	ws, err := NewWorkspace(root, "run-proj", "node-a")
	if err != nil {
		t.Fatal(err)
	}

	for _, rel := range []string{"go.mod", "main.go", "internal/svc/svc.go"} {
		if _, err := os.Stat(filepath.Join(ws.Dir, rel)); err != nil {
			t.Errorf("工作区缺少项目文件 %s —— agent 看不到项目结构: %v", rel, err)
		}
	}
}
