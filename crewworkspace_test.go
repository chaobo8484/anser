package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestCrewInRealRepo 在真实 git 仓库里验证 worktree 的创建、隔离与清理。
//
// 前面的端到端测试用的是临时目录（非 git），走的是普通目录分支。
// 这个测试建一个小的临时 git 仓库，验证 worktree 那条路径。
func TestCrewInRealRepo(t *testing.T) {
	root := t.TempDir()
	mustGit(t, root, "init")
	mustGit(t, root, "config", "user.email", "test@example.com")
	mustGit(t, root, "config", "user.name", "Test")
	if err := os.WriteFile(root+"/README.md", []byte("# test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, root, "add", ".")
	mustGit(t, root, "commit", "-m", "init")

	ws, err := NewWorkspace(root, "run-git", "node-a")
	if err != nil {
		t.Fatalf("worktree 创建失败: %v", err)
	}
	t.Logf("worktree: %s", ws.Dir)
	t.Logf("branch: %s", ws.Branch)

	if ws.Branch == "" {
		t.Error("git 仓库里应该分配一个分支")
	}

	// worktree 里应该有主分支的文件
	if _, err := os.Stat(ws.Dir + "/README.md"); err != nil {
		t.Errorf("worktree 里缺少 README.md: %v", err)
	}

	// 在 worktree 里写一个文件，主仓库不该看到
	if err := os.WriteFile(ws.Dir+"/node-output.txt", []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(root + "/node-output.txt"); err == nil {
		t.Error("节点写入了主仓库 —— worktree 隔离失效")
	}

	// 清理
	ws.Cleanup(false)
	time.Sleep(300 * time.Millisecond)
	if _, err := os.Stat(ws.Dir); err == nil {
		t.Error("清理之后目录仍然存在")
	}
}

// mustGit 跑一条 git 命令，失败就让测试停下。
func mustGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %s: %v", args, strings.TrimSpace(string(out)), err)
	}
}
