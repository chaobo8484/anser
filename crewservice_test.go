package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestCrewRunEndToEnd 跑一次真实的 crew：两个节点，串行执行。
//
// 这个测试覆盖的是「服务层」而不是适配器：Start 之后树应该出现，
// 状态应该从 idle 走到 active 再到 done，花费应该被累加。
func TestCrewRunEndToEnd(t *testing.T) {
	if os.Getenv("ANSER_E2E") != "1" {
		t.Skip("需要 ANSER_E2E=1")
	}

	// 在临时目录里跑，避免污染项目根的 .anser。
	root := t.TempDir()
	svc := NewCrewService()
	svc.repoRoot = root

	runID, err := svc.Start(StartRequest{
		Goal: "测试 crew 的端到端链路",
		Tasks: []StartTask{
			{
				Name:   "第一步",
				Role:   "implementer",
				Prompt: "create step1.txt with content: one",
			},
			{
				Name:      "第二步",
				Role:      "implementer",
				Prompt:    "create step2.txt with content: two",
				DependsOn: []string{"第一步"},
			},
		},
	})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	t.Logf("run id: %s", runID)

	// 树应该立刻可读。
	tree := svc.Snapshot(runID)
	if tree.ID == "" {
		t.Fatal("快照为空")
	}
	if len(tree.Children) != 2 {
		t.Fatalf("应该有 2 个子节点，实际 %d", len(tree.Children))
	}
	t.Logf("初始树: lead=%s children=%d", tree.Name, len(tree.Children))

	// 等它跑完。两个节点各需要几十秒，给足时间。
	deadline := time.Now().Add(6 * time.Minute)
	var final CrewAgent
	for time.Now().Before(deadline) {
		final = svc.Snapshot(runID)
		done := 0
		failed := 0
		for _, c := range final.Children {
			switch c.Status {
			case "done":
				done++
			case "failed":
				failed++
			}
		}
		if done+failed == len(final.Children) {
			break
		}
		time.Sleep(2 * time.Second)
	}

	for _, c := range final.Children {
		t.Logf("节点 %s: status=%s activity=%q cost=%.6f ctx=%.2f",
			c.Name, c.Status, c.Activity, c.Cost, c.Context)
		if c.Status != "done" {
			t.Errorf("节点 %s 没有成功，状态 %q，错误 %q", c.Name, c.Status, c.Error)
		}
		if c.Cost <= 0 {
			t.Errorf("节点 %s 没有记录花费", c.Name)
		}
	}

	// 文件应该落在各自的工作区里。
	for _, name := range []string{"step1.txt", "step2.txt"} {
		pattern := filepath.Join(root, ".anser", "runs", runID, "ws", "*", name)
		matches, _ := filepath.Glob(pattern)
		if len(matches) == 0 {
			t.Errorf("%s 没有出现在任何工作区里（模式 %s）", name, pattern)
		} else {
			body, _ := os.ReadFile(matches[0])
			t.Logf("%s -> %q", name, strings.TrimSpace(string(body)))
		}
	}

	// 主控应该跟着结束。
	if final.Status != "done" {
		t.Errorf("主控状态应该是 done，实际 %q", final.Status)
	}
}
