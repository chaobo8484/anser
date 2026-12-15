package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 端到端只验证一件事：真模型解冲突时，存活检查能不能兜住。
//
// 刻意不用 crew 跑完整流程（那要 3 次模型调用）。这里直接在 git 里
// 造出冲突现场，只调一次 resolver —— 模型调用从 3 次降到 1 次，
// 而测的东西一样：agent 解完之后，检查是否放行或拦截。

// TestAgentResolveRealModel 验证真模型解冲突的结局可信。
//
// 不预设它一定解开：取决于模型能力。真正要断言的是**不能悄悄
// 删掉一侧**——解开的话两侧都该在，没解开就该退回 needs_review。
func TestAgentResolveRealModel(t *testing.T) {
	if os.Getenv("ANSER_E2E") != "1" {
		t.Skip("需要 ANSER_E2E=1")
	}

	root := t.TempDir()
	setupRepo(t, root)

	// 造一个必然冲突的现场：两个分支都改 config.go 的同一行，
	// 各自带一个独立函数。正确解法是两个函数都留。
	base := "package demo\n\nconst Port = 0\n"
	writeFile(t, filepath.Join(root, "config.go"), base)
	writeFile(t, filepath.Join(root, "go.mod"), "module demo\n\ngo 1.21\n")
	if _, err := gitOutput(root, "add", "-A"); err != nil {
		t.Fatal(err)
	}
	if _, err := gitOutput(root, "commit", "-m", "base"); err != nil {
		t.Fatal(err)
	}

	ours := "package demo\n\nconst Port = 8080\n\nfunc portName() string {\n\treturn \"http port\"\n}\n"
	theirs := "package demo\n\nconst Port = 9090\n\nfunc timeoutName() string {\n\treturn \"request timeout\"\n}\n"

	var branches []string
	for i, body := range []string{ours, theirs} {
		ws, err := NewWorkspace(root, "run-real", "n"+string(rune('0'+i)))
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(ws.Dir, "config.go"), body)
		if _, err := CommitWorkspace(ws, "节点"); err != nil {
			t.Fatal(err)
		}
		branches = append(branches, ws.Branch)
		ws.Cleanup(false)
	}

	// 只有这一步用到模型。
	resolver := &AdapterResolver{
		Adapter: &OpenCodeAdapter{},
		Model:   testModel(),
	}

	out, err := MergeBranches(root, "run-real", branches, MergeOptions{
		Resolver: resolver,
		Verify:   []string{"go build ./..."},
	})
	if err != nil {
		t.Fatalf("合并报错: %v", err)
	}

	t.Logf("结局: status=%s resolved=%v", out.Status, out.Resolved)
	if out.ResolveNote != "" {
		t.Logf("agent 说: %s", truncate(out.ResolveNote, 400))
	}
	if out.Message != "" {
		t.Logf("说明: %s", truncate(out.Message, 300))
	}

	switch out.Status {
	case "done":
		body, err := gitOutput(root, "show", "anser/run-real/merged:config.go")
		if err != nil {
			t.Fatalf("读不到合并结果: %v", err)
		}
		if !strings.Contains(body, "portName") || !strings.Contains(body, "timeoutName") {
			t.Errorf("报告成功但少了一个函数 —— 存活检查没兜住:\n%s", body)
		}
		if strings.Contains(body, "<<<<<<<") {
			t.Errorf("仍有冲突标记:\n%s", body)
		}
	case "needs_review":
		t.Logf("退回人工（可接受）: %s", truncate(out.Message, 200))
		if out.Message == "" {
			t.Error("needs_review 应该说明原因")
		}
	default:
		t.Errorf("状态异常: %s", out.Status)
	}

	// 无论结局，用户的工作区都不该被动过。
	status, _ := gitOutput(root, "status", "--porcelain")
	if strings.TrimSpace(status) != "" {
		t.Errorf("合并过程动了用户工作区:\n%s", status)
	}
}
