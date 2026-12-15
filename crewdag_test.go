package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestDAGExecution 跑一个菱形结构的真实任务图。
//
//	a → (b, c) → d
//
// 这个形状和「按声明顺序串行」的结果完全不同：
// 串行会跑 a→b→c→d 并在 b 失败时停住；
// DAG 会在 a 完成后同时就绪 b 和 c，而且 b 失败时 c 仍然要跑完
// （它不依赖 b），只有 d 被跳过。
func TestDAGExecution(t *testing.T) {
	if os.Getenv("ANSER_E2E") != "1" {
		t.Skip("需要 ANSER_E2E=1")
	}

	root := t.TempDir()
	svc := NewCrewService()
	svc.repoRoot = root

	runID, err := svc.Start(StartRequest{
		Goal:  "验证 DAG 调度",
		Model: testModel(),
		Tasks: []StartTask{
			{
				Name:     "甲",
				Role:     "planner",
				Prompt:   "写一句话：甲完成。",
				Produces: []string{"artifacts/a.md"},
			},
			{
				Name:      "乙",
				Role:      "implementer",
				Prompt:    "读 artifacts/a.md，写一句话：乙完成。",
				Needs:     []string{"artifacts/a.md"},
				Produces:  []string{"artifacts/b.md"},
				DependsOn: []string{"甲"},
			},
			{
				Name:      "丙",
				Role:      "implementer",
				Prompt:    "读 artifacts/a.md，写一句话：丙完成。",
				Needs:     []string{"artifacts/a.md"},
				Produces:  []string{"artifacts/c.md"},
				DependsOn: []string{"甲"},
			},
			{
				Name:      "丁",
				Role:      "implementer",
				Prompt:    "读 b.md 和 c.md，写一句话总结。",
				Needs:     []string{"artifacts/b.md", "artifacts/c.md"},
				Produces:  []string{"artifacts/d.md"},
				DependsOn: []string{"乙", "丙"},
			},
		},
	})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	t.Logf("run id: %s", runID)

	// 记录状态变化序列，用来验证执行顺序。
	seen := make([]string, 0, 16)
	deadline := time.Now().Add(8 * time.Minute)
	var final CrewAgent
	for time.Now().Before(deadline) {
		final = svc.Snapshot(runID)
		sig := ""
		for _, c := range final.Children {
			sig += c.Name + ":" + c.Status + " "
		}
		if len(seen) == 0 || seen[len(seen)-1] != sig {
			seen = append(seen, sig)
			t.Logf("状态: %s", sig)
		}
		settled := 0
		for _, c := range final.Children {
			if c.Status == "done" || c.Status == "failed" || c.Status == "skipped" {
				settled++
			}
		}
		if settled == len(final.Children) {
			break
		}
		time.Sleep(1500 * time.Millisecond)
	}

	for _, c := range final.Children {
		t.Logf("节点 %s: status=%s cost=%.6f", c.Name, c.Status, c.Cost)
	}

	// 全部应该成功
	for _, c := range final.Children {
		if c.Status != "done" {
			t.Errorf("节点 %s 状态 %q，错误 %q", c.Name, c.Status, c.Error)
		}
	}

	// 四个产物都要在
	for _, f := range []string{"a.md", "b.md", "c.md", "d.md"} {
		p := filepath.Join(root, ".anser", "runs", runID, "artifacts", f)
		body, err := os.ReadFile(p)
		if err != nil {
			t.Errorf("%s 缺失: %v", f, err)
			continue
		}
		t.Logf("%s -> %q", f, strings.TrimSpace(truncateStr(string(body), 80)))
	}
}

// TestDAGSkipOnFailure 验证上游失败时下游被跳过而不是失败。
//
// 这是 Dagu 那个洞察的验证：任务不需要「完成」，只需要「了结」。
func TestDAGSkipOnFailure(t *testing.T) {
	if os.Getenv("ANSER_E2E") != "1" {
		t.Skip("需要 ANSER_E2E=1")
	}

	root := t.TempDir()
	svc := NewCrewService()
	svc.repoRoot = root

	runID, err := svc.Start(StartRequest{
		Goal:  "验证失败传播",
		Model: testModel(),
		Tasks: []StartTask{
			{
				Name: "会失败的",
				Role: "implementer",
				// 声明了产物但不让写，必然失败
				Prompt:   "只回答一个字：好。不要创建任何文件。",
				Produces: []string{"artifacts/never.md"},
			},
			{
				Name:      "下游",
				Role:      "implementer",
				Prompt:    "读 never.md 然后写一句话。",
				Needs:     []string{"artifacts/never.md"},
				Produces:  []string{"artifacts/down.md"},
				DependsOn: []string{"会失败的"},
			},
		},
	})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}

	tree := waitForRun(t, svc, runID, 5*time.Minute)
	for _, c := range tree.Children {
		t.Logf("节点 %s: status=%s error=%q", c.Name, c.Status, c.Error)
	}

	if len(tree.Children) != 2 {
		t.Fatalf("应该 2 个节点")
	}
	if tree.Children[0].Status != "failed" {
		t.Errorf("第一个节点应该失败，实际 %q", tree.Children[0].Status)
	}
	// 关键：下游是 skipped 而不是 failed
	if tree.Children[1].Status != "skipped" {
		t.Errorf("下游应该是 skipped，实际 %q", tree.Children[1].Status)
	}

	// 主控的结论是 failed（有真失败），但下游不是。
	if tree.Status != "failed" {
		t.Errorf("主控应该报 failed，实际 %q", tree.Status)
	}
}
