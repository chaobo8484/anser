package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// gitOutput 在 dir 里跑 git 并返回输出。
func gitOutput(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// TestConcurrentWorktreeCreate 验证多个节点并发创建 worktree 不会互相踩。
//
// 为什么单独测这个：真实的并行执行里，一批节点会同时调
// `git worktree add`。git 内部有锁（index.lock、packed-refs 之类），
// 并发调用可能报「cannot lock ref」或者「worktree already registered」。
// 这类失败只在并发下出现，串行测试完全看不到。
//
// 之前的并行端到端测试跑在 t.TempDir() 上，那不是 git 仓库，
// 走的是普通目录降级路径 —— 也就是说 worktree 并发创建一次都没被覆盖。
func TestConcurrentWorktreeCreate(t *testing.T) {
	root := t.TempDir()
	setupRepo(t, root)

	const n = 4
	var wg sync.WaitGroup
	errs := make([]error, n)
	dirs := make([]string, n)

	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ws, err := NewWorkspace(root, "run-conc", fmt.Sprintf("node-%d", i))
			if err != nil {
				errs[i] = err
				return
			}
			dirs[i] = ws.Dir
			// 每个节点在自己的 worktree 里写一个文件，
			// 验证彼此隔离（不会写进同一个目录）。
			if err := os.WriteFile(filepath.Join(ws.Dir, fmt.Sprintf("n%d.txt", i)), []byte("x"), 0o644); err != nil {
				errs[i] = err
			}
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Errorf("节点 %d 创建 worktree 失败: %v", i, err)
		}
	}
	if t.Failed() {
		return
	}

	// 目录必须互不相同
	seen := map[string]bool{}
	for i, d := range dirs {
		if seen[d] {
			t.Errorf("节点 %d 和其他节点共用目录: %s", i, d)
		}
		seen[d] = true
	}

	// 每个目录里只该有自己写的那个文件，不该看到别人的
	for i, d := range dirs {
		entries, err := os.ReadDir(d)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			name := e.Name()
			if name == "n"+fmt.Sprint(i)+".txt" {
				continue
			}
			if len(name) > 2 && name[0] == 'n' && name[len(name)-4:] == ".txt" {
				t.Errorf("节点 %d 的目录里出现了别人的文件 %s", i, name)
			}
		}
	}

	// 清理
	for _, d := range dirs {
		ws := &Workspace{Dir: d, root: root}
		ws.Cleanup(false)
	}
}

// TestRerunSameNode 验证同一节点重跑时能建出干净的工作区。
//
// 这是超时重试的必经路径：第一次跑挂了，工作区还在，
// 第二次必须能重新建出来。如果不清理，`git worktree add`
// 会因为目录已存在而失败，节点看起来「一跑就挂」，
// 而错误信息完全不指向真正原因。
func TestRerunSameNode(t *testing.T) {
	root := t.TempDir()
	setupRepo(t, root)

	// 第一次：建工作区，写一个脏文件
	ws1, err := NewWorkspace(root, "run-rerun", "node-x")
	if err != nil {
		t.Fatalf("第一次创建失败: %v", err)
	}
	if err := os.WriteFile(filepath.Join(ws1.Dir, "dirty.txt"), []byte("leftover"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 第二次：同一 run + 同一节点，应该成功且目录是干净的
	ws2, err := NewWorkspace(root, "run-rerun", "node-x")
	if err != nil {
		t.Fatalf("重跑时创建失败（残留目录没被清理）: %v", err)
	}
	defer ws2.Cleanup(false)

	if _, err := os.Stat(filepath.Join(ws2.Dir, "dirty.txt")); err == nil {
		t.Error("重跑后的工作区里还有上次的残留文件，会造成假成功")
	}

	// tracked 文件应该在
	if _, err := os.Stat(filepath.Join(ws2.Dir, "README.md")); err != nil {
		t.Errorf("重跑后缺少 tracked 文件: %v", err)
	}

	// 主仓库不该留下僵尸 worktree 注册项
	out, err := gitOutput(root, "worktree", "list", "--porcelain")
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "worktree ") {
			count++
		}
	}
	// 主仓库 + 当前工作区 = 2
	if count > 2 {
		t.Errorf("主仓库有 %d 个 worktree 注册项，应该只有 2 个（残留没被 prune）:\n%s", count, out)
	}
}

// TestRerunNonGit 验证非 git 目录重跑时也清理残留。
//
// 这条路径更危险：残留的产物文件会让 HasAll 检查通过，
// 节点「成功」却什么也没做。
func TestRerunNonGit(t *testing.T) {
	root := t.TempDir() // 不是 git 仓库

	ws1, err := NewWorkspace(root, "run-ng", "node-x")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws1.Dir, "stale.md"), []byte("old artifact"), 0o644); err != nil {
		t.Fatal(err)
	}

	ws2, err := NewWorkspace(root, "run-ng", "node-x")
	if err != nil {
		t.Fatalf("非 git 重跑失败: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ws2.Dir, "stale.md")); err == nil {
		t.Error("非 git 重跑后残留了旧产物，会被误判为「已产出」")
	}
}
