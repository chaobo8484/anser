package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// 验证 gitignored 本地文件被正确复制进 worktree。
//
// 这是并行执行的前置条件：worktree 只带 tracked 文件，
// 缺 .env 会让 agent 以「连接被拒」「配置为空」这类
// 完全不指向原因的方式失败。

// TestIgnoredFilesCopied 验证 .env 被带进 worktree。
func TestIgnoredFilesCopied(t *testing.T) {
	root := t.TempDir()
	setupRepo(t, root)

	// 写一个 gitignored 的 .env
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte(".env\n.env.*\n*.pem\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, root, "add", ".gitignore")
	mustGit(t, root, "commit", "-m", "add gitignore")

	envBody := "DATABASE_URL=postgres://localhost/dev\nSECRET=abc123\n"
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte(envBody), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".env.local"), []byte("LOCAL=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 一个不该被带过去的文件（不在忽略列表里，也不是 gitignored）
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("draft\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ws, err := NewWorkspace(root, "run-ign", "node-a")
	if err != nil {
		t.Fatalf("创建 worktree 失败: %v", err)
	}
	defer ws.Cleanup(false)

	// .env 应该被复制
	got, err := os.ReadFile(filepath.Join(ws.Dir, ".env"))
	if err != nil {
		t.Fatalf(".env 没有被复制: %v", err)
	}
	if string(got) != envBody {
		t.Errorf(".env 内容不对: %q", string(got))
	}

	// 权限要保留（私钥是 0600，复制成 0644 会让 ssh 拒绝加载）。
	//
	// Windows 上这条断言必须跳过：os.Chmod 在那里只能切换只读位，
	// 无法表达 0600 和 0644 的区别。代码里仍然显式设了权限 ——
	// 那是给 Linux/macOS 用的，而部署环境通常是那几个。
	info, err := os.Stat(filepath.Join(ws.Dir, ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if info.Mode().Perm() != 0o600 {
			t.Errorf("权限没有保留: %v", info.Mode().Perm())
		}
	} else {
		t.Logf("Windows 上跳过权限断言（Chmod 无法表达 0600）：%v", info.Mode().Perm())
	}

	// .env.local 也该被复制（.env.* 模式）
	if _, err := os.Stat(filepath.Join(ws.Dir, ".env.local")); err != nil {
		t.Errorf(".env.local 没有被复制: %v", err)
	}

	// notes.txt 是 untracked 但不 ignored，不该被带过去。
	// 这是安全边界：不把用户没提交的草稿带进 agent 的工作区。
	if _, err := os.Stat(filepath.Join(ws.Dir, "notes.txt")); err == nil {
		t.Error("notes.txt 不该被复制（它没有被 git 忽略）")
	}

	t.Logf("worktree 内容:")
	entries, _ := os.ReadDir(ws.Dir)
	for _, e := range entries {
		t.Logf("  %s", e.Name())
	}
}

// TestWorktreeInclude 验证 .worktreeinclude 能追加自定义模式。
func TestWorktreeInclude(t *testing.T) {
	root := t.TempDir()
	setupRepo(t, root)

	// 忽略整个 config 目录
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("config/\n.env\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, root, "add", ".gitignore")
	mustGit(t, root, "commit", "-m", "gitignore")

	if err := os.MkdirAll(filepath.Join(root, "config"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "config", "app.yaml"), []byte("port: 8080\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// .worktreeinclude 声明要带这个文件
	if err := os.WriteFile(filepath.Join(root, ".worktreeinclude"), []byte("# 本地配置\nconfig/app.yaml\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ws, err := NewWorkspace(root, "run-inc", "node-a")
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Cleanup(false)

	got, err := os.ReadFile(filepath.Join(ws.Dir, "config", "app.yaml"))
	if err != nil {
		t.Fatalf("config/app.yaml 没有被复制: %v", err)
	}
	if string(got) != "port: 8080\n" {
		t.Errorf("内容不对: %q", string(got))
	}
}

// TestNoIgnoredFiles 验证没有 gitignored 文件时不会出错。
func TestNoIgnoredFiles(t *testing.T) {
	root := t.TempDir()
	setupRepo(t, root)

	ws, err := NewWorkspace(root, "run-none", "node-a")
	if err != nil {
		t.Fatalf("没有忽略文件时不该失败: %v", err)
	}
	defer ws.Cleanup(false)

	// worktree 里应该有 tracked 的文件
	if _, err := os.Stat(filepath.Join(ws.Dir, "README.md")); err != nil {
		t.Errorf("worktree 缺少 tracked 文件: %v", err)
	}
}

// TestMatchIgnored 单元测试模式匹配。
func TestMatchIgnored(t *testing.T) {
	ignored := map[string]bool{
		".env":                  true,
		".env.local":            true,
		".env.production":       true,
		"secret.pem":            true,
		"deep/nested/.env":      true,
		"config/local.yaml":     true,
		"other/config/app.yaml": true,
	}

	cases := []struct {
		pattern string
		want    []string
	}{
		{".env", []string{".env"}},
		{".env.*", []string{".env.local", ".env.production"}},
		{"*.pem", []string{"secret.pem"}},
		// 只匹配根目录，不递归到深层
		{"config/local.yaml", []string{"config/local.yaml"}},
		// 不存在的模式返回空
		{"nope.txt", nil},
	}

	for _, c := range cases {
		t.Run(c.pattern, func(t *testing.T) {
			got := matchIgnored(ignored, c.pattern)
			if len(got) != len(c.want) {
				t.Fatalf("模式 %q 期望 %v，实际 %v", c.pattern, c.want, got)
			}
			set := map[string]bool{}
			for _, g := range got {
				set[g] = true
			}
			for _, w := range c.want {
				if !set[w] {
					t.Errorf("模式 %q 缺少 %q，实际 %v", c.pattern, w, got)
				}
			}
		})
	}
}

// setupRepo 建一个最小的 git 仓库。
func setupRepo(t *testing.T, root string) {
	t.Helper()
	mustGit(t, root, "init")
	mustGit(t, root, "config", "user.email", "test@example.com")
	mustGit(t, root, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, root, "add", ".")
	mustGit(t, root, "commit", "-m", "init")
}
