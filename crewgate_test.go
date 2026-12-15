package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestProducesEnforcement 单独验证「声明的产物没产出时节点必须失败」。
//
// 这是 M1 的关键闸门：如果节点可以「成功但什么都不交」，
// 下游就会拿到空输入然后「成功地」做错事。
func TestProducesEnforcement(t *testing.T) {
	if os.Getenv("ANSER_E2E") != "1" {
		t.Skip("需要 ANSER_E2E=1")
	}

	root := t.TempDir()
	svc := NewCrewService()
	svc.repoRoot = root

	runID, err := svc.Start(StartRequest{
		Goal:  "验证产物闸门",
		Model: testModel(),
		Tasks: []StartTask{
			{
				Name: "懒汉",
				Role: "implementer",
				// 故意让它只回答、不写文件
				Prompt: "回答一句话：今天天气不错。不要创建任何文件。",
				// 但声明必须产出这个文件 —— 闸门应该判定失败
				Produces: []string{"must-exist.go"},
			},
		},
	})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	t.Logf("run id: %s", runID)

	tree := waitForRun(t, svc, runID, 4*time.Minute)
	if len(tree.Children) != 1 {
		t.Fatalf("应该 1 个节点")
	}
	node := tree.Children[0]
	t.Logf("节点状态: %s", node.Status)
	t.Logf("节点错误: %s", node.Error)
	t.Logf("活动: %s", node.Activity)

	if node.Status != "failed" {
		t.Errorf("声明了产物却没产出，状态应该是 failed，实际 %q", node.Status)
	}
	if node.Error == "" {
		t.Error("失败时应该有错误信息")
	}

	// 产物目录里不该有 must-exist.go
	p := filepath.Join(root, ".anser", "runs", runID, "artifacts", "must-exist.go")
	if _, err := os.Stat(p); err == nil {
		t.Error("不存在的产物被记录了")
	}
}
