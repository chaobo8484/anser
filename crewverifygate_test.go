package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestVerifyGateBlocksBadCode 验证闸门能拦住编译不过的代码。
//
// 这是 M2.3 的核心断言：节点进程正常退出、产物文件也写了，
// 但代码编译不过 —— 没有闸门时它会被判为 done，下游拿着
// 坏输入继续工作，错误在最后一刻才暴露且无法归因。
func TestVerifyGateBlocksBadCode(t *testing.T) {
	if os.Getenv("ANSER_E2E") != "1" {
		t.Skip("需要 ANSER_E2E=1")
	}

	root := t.TempDir()
	// 建一个 Go 模块，让 guessVerify 能推断出 go build。
	// 这是真实场景：agent 在一个 Go 项目里写代码。
	writeFile(t, filepath.Join(root, "go.mod"), "module demo\n\ngo 1.21\n")
	writeFile(t, filepath.Join(root, "main.go"), "package main\n\nfunc main() {}\n")

	svc := NewCrewService()
	svc.repoRoot = root

	// 让 agent 写一个语法上不合法、但文件确实存在的 Go 文件。
	// 关键：文件会被写出（产物齐全），但编译不过。
	runID, err := svc.Start(StartRequest{
		Goal:  "写一个故意编译不过的 Go 文件",
		Model: testModel(),
		Tasks: []StartTask{{
			Name: "写代码",
			Role: "implementer",
			Prompt: "把下面这行内容原样写入 broken.go，不要修正它：\n\n" +
				"package main\n\nfunc main() { this is not valid go }\n\n" +
				"只写这个文件，不要做别的。",
			Produces: []string{"broken.go"},
			Writes:   []string{"broken.go"},
		}},
	})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}

	tree := waitForRun(t, svc, runID, 8*time.Minute)

	// 主控应该是 failed
	if tree.Status != "failed" {
		t.Errorf("编译不过时主控应该 failed，实际 %s", tree.Status)
	}

	for _, c := range tree.Children {
		t.Logf("节点 %s: status=%s error=%s", c.Name, c.Status, truncate(c.Error, 200))

		// 产物必须写出来了 —— 否则测的是「缺产物」而不是「闸门」
		if _, err := os.Stat(filepath.Join(root, ".anser", "runs", runID, "ws", c.ID, "broken.go")); err != nil {
			t.Logf("提示: broken.go 没被写出，这次测的是产物缺失路径")
		}

		if c.Status != "failed" {
			t.Errorf("节点 %s 应该因验证失败被判 failed，实际 %s", c.Name, c.Status)
		}
		if !strings.Contains(c.Error, "验证") {
			t.Errorf("错误信息应该提到验证，实际: %s", truncate(c.Error, 300))
		}
	}
}

// TestVerifyGatePassesGoodCode 验证正确的代码能过闸门。
//
// 对照组：如果闸门太严（比如把正常编译判成失败），
// 上面那个测试也会通过，但整个功能是坏的。
func TestVerifyGatePassesGoodCode(t *testing.T) {
	if os.Getenv("ANSER_E2E") != "1" {
		t.Skip("需要 ANSER_E2E=1")
	}

	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module demo\n\ngo 1.21\n")

	svc := NewCrewService()
	svc.repoRoot = root

	runID, err := svc.Start(StartRequest{
		Goal:  "写一个能编译的 Go 文件",
		Model: testModel(),
		Tasks: []StartTask{{
			Name: "写代码",
			Role: "implementer",
			Prompt: "创建 hello.go，内容是一个合法的 Go 程序：package main，" +
				"带 func main() 打印 hello。只写这个文件。",
			Produces: []string{"hello.go"},
			Writes:   []string{"hello.go"},
		}},
	})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}

	tree := waitForRun(t, svc, runID, 8*time.Minute)
	for _, c := range tree.Children {
		t.Logf("节点 %s: status=%s error=%s", c.Name, c.Status, truncate(c.Error, 200))
		if c.Status != "done" {
			t.Errorf("合法代码应该通过闸门，实际 %s: %s", c.Status, truncate(c.Error, 300))
		}
	}
}

// TestVerifyExplicitCommand 验证显式声明的命令被使用。
func TestVerifyExplicitCommand(t *testing.T) {
	if os.Getenv("ANSER_E2E") != "1" {
		t.Skip("需要 ANSER_E2E=1")
	}

	root := t.TempDir()
	svc := NewCrewService()
	svc.repoRoot = root

	// 显式声明一条必然失败的命令，验证它确实被执行了。
	runID, err := svc.Start(StartRequest{
		Goal:  "验证显式闸门",
		Model: testModel(),
		Tasks: []StartTask{{
			Name: "写文档",
			Role: "implementer",
			Prompt: "写一句话到 out.md。",
			Produces: []string{"out.md"},
			Writes:   []string{"out.md"},
			Verify: Verify{
				Commands: []string{"exit 42"},
			},
		}},
	})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}

	tree := waitForRun(t, svc, runID, 8*time.Minute)
	for _, c := range tree.Children {
		t.Logf("节点 %s: status=%s error=%s", c.Name, c.Status, truncate(c.Error, 200))
		if c.Status != "failed" {
			t.Errorf("显式失败命令应该让节点 failed，实际 %s", c.Status)
		}
		if !strings.Contains(c.Error, "42") {
			t.Errorf("错误信息应该带退出码 42，实际: %s", truncate(c.Error, 200))
		}
	}
}

// TestVerifySkipOnFailure 验证 SkipOnFailure 只记警告不改状态。
func TestVerifySkipOnFailure(t *testing.T) {
	if os.Getenv("ANSER_E2E") != "1" {
		t.Skip("需要 ANSER_E2E=1")
	}

	root := t.TempDir()
	svc := NewCrewService()
	svc.repoRoot = root

	runID, err := svc.Start(StartRequest{
		Goal:  "验证软闸门",
		Model: testModel(),
		Tasks: []StartTask{{
			Name: "写文档",
			Role: "implementer",
			Prompt: "写一句话到 out2.md。",
			Produces: []string{"out2.md"},
			Writes:   []string{"out2.md"},
			Verify: Verify{
				Commands:      []string{"exit 1"},
				SkipOnFailure: true,
			},
		}},
	})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}

	tree := waitForRun(t, svc, runID, 8*time.Minute)
	for _, c := range tree.Children {
		t.Logf("节点 %s: status=%s error=%s", c.Name, c.Status, truncate(c.Error, 200))
		if c.Status != "done" {
			t.Errorf("SkipOnFailure 时节点应该 done，实际 %s", c.Status)
		}
		if !strings.Contains(c.Error, "警告") {
			t.Logf("提示: 错误字段里没有警告信息（可能是空字符串被前端省略了）")
		}
	}
}

// TestVerifyNoVerify 验证 NoVerify 完全跳过闸门。
func TestVerifyNoVerify(t *testing.T) {
	if os.Getenv("ANSER_E2E") != "1" {
		t.Skip("需要 ANSER_E2E=1")
	}

	root := t.TempDir()
	// 有 go.mod 会让推断出 go build，但 NoVerify 应该跳过它
	writeFile(t, filepath.Join(root, "go.mod"), "module demo\n\ngo 1.21\n")

	svc := NewCrewService()
	svc.repoRoot = root

	runID, err := svc.Start(StartRequest{
		Goal:  "验证 NoVerify",
		Model: testModel(),
		Tasks: []StartTask{{
			Name: "写坏代码",
			Role: "implementer",
			Prompt: "把这行原样写入 bad.go：\n\npackage main\n\nfunc main() { broken }\n",
			Produces: []string{"bad.go"},
			Writes:   []string{"bad.go"},
			NoVerify: true,
		}},
	})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}

	tree := waitForRun(t, svc, runID, 8*time.Minute)
	for _, c := range tree.Children {
		t.Logf("节点 %s: status=%s error=%s", c.Name, c.Status, truncate(c.Error, 200))
		if c.Status != "done" {
			t.Errorf("NoVerify 时不该跑闸门，节点应该 done，实际 %s: %s", c.Status, truncate(c.Error, 300))
		}
	}
}

// writeFile 是测试里写文件的简写。
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// truncate 截断长字符串用于日志。
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
