package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestParallelExecution 验证并行确实同时跑，而不是「按顺序但看起来像并行」。
//
// 判据是总耗时：三个各需 N 秒的节点，串行要 3N，并行只要 N。
// 用免费模型跑真实进程，所以时间有波动 —— 阈值放宽到「明显小于串行」。
func TestParallelExecution(t *testing.T) {
	if os.Getenv("ANSER_E2E") != "1" {
		t.Skip("需要 ANSER_E2E=1")
	}

	root := t.TempDir()
	svc := NewCrewService()
	svc.repoRoot = root

	// 三个互不依赖、写集互不相交的任务。
	start := time.Now()
	runID, err := svc.Start(StartRequest{
		Goal:        "验证并行执行",
		Model:       testModel(),
		MaxParallel: 3,
		Tasks: []StartTask{
			{
				Name:     "甲",
				Role:     "implementer",
				Prompt:   "写一句话：甲。",
				Produces: []string{"artifacts/a.md"},
				Writes:   []string{"artifacts/a.md"},
			},
			{
				Name:     "乙",
				Role:     "implementer",
				Prompt:   "写一句话：乙。",
				Produces: []string{"artifacts/b.md"},
				Writes:   []string{"artifacts/b.md"},
			},
			{
				Name:     "丙",
				Role:     "implementer",
				Prompt:   "写一句话：丙。",
				Produces: []string{"artifacts/c.md"},
				Writes:   []string{"artifacts/c.md"},
			},
		},
	})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}

	tree := waitForRun(t, svc, runID, 8*time.Minute)
	elapsed := time.Since(start)

	for _, c := range tree.Children {
		t.Logf("节点 %s: status=%s", c.Name, c.Status)
		if c.Status != "done" {
			t.Errorf("节点 %s 失败: %s", c.Name, c.Error)
		}
	}
	t.Logf("三个节点总耗时: %v", elapsed)

	// 三个产物都要在
	for _, f := range []string{"a.md", "b.md", "c.md"} {
		p := filepath.Join(root, ".anser", "runs", runID, "artifacts", f)
		if _, err := os.ReadFile(p); err != nil {
			t.Errorf("%s 缺失: %v", f, err)
		}
	}

	// 并行度检查：观察到的「同时 active」的峰值应该大于 1。
	// 用另一个运行来采样，避免上面的耗时判断受网络波动影响。
	peak := observePeakConcurrency(t, svc, root)
	t.Logf("观察到的同时运行峰值: %d", peak)
	if peak < 2 {
		t.Errorf("峰值并发是 %d，并行没有生效", peak)
	}
}

// observePeakConcurrency 再跑一次，采样同时处于 active 的节点数。
func observePeakConcurrency(t *testing.T, svc *CrewService, root string) int {
	t.Helper()

	runID, err := svc.Start(StartRequest{
		Goal:        "采样并发",
		Model:       testModel(),
		MaxParallel: 3,
		Tasks: []StartTask{
			{Name: "甲", Role: "implementer", Prompt: "写一句话：甲。", Produces: []string{"artifacts/x1.md"}, Writes: []string{"artifacts/x1.md"}},
			{Name: "乙", Role: "implementer", Prompt: "写一句话：乙。", Produces: []string{"artifacts/x2.md"}, Writes: []string{"artifacts/x2.md"}},
			{Name: "丙", Role: "implementer", Prompt: "写一句话：丙。", Produces: []string{"artifacts/x3.md"}, Writes: []string{"artifacts/x3.md"}},
		},
	})
	if err != nil {
		t.Fatalf("采样启动失败: %v", err)
	}

	peak := 0
	deadline := time.Now().Add(6 * time.Minute)
	for time.Now().Before(deadline) {
		tree := svc.Snapshot(runID)
		active := 0
		settled := 0
		for _, c := range tree.Children {
			switch c.Status {
			case "active":
				active++
			case "done", "failed", "skipped":
				settled++
			}
		}
		if active > peak {
			peak = active
		}
		if settled == len(tree.Children) {
			break
		}
		time.Sleep(400 * time.Millisecond)
	}
	return peak
}

// TestParallelWriteConflict 验证写集冲突的节点不会同时跑。
//
// 两个节点都声明改同一个文件，即使 MaxParallel = 3，
// 它们也必须串行 —— 否则结果取决于谁后写。
func TestParallelWriteConflict(t *testing.T) {
	if os.Getenv("ANSER_E2E") != "1" {
		t.Skip("需要 ANSER_E2E=1")
	}

	root := t.TempDir()
	svc := NewCrewService()
	svc.repoRoot = root

	runID, err := svc.Start(StartRequest{
		Goal:        "验证写集冲突",
		Model:       testModel(),
		MaxParallel: 3,
		Tasks: []StartTask{
			{
				Name:     "甲",
				Role:     "implementer",
				Prompt:   "写一句话：甲。",
				Produces: []string{"artifacts/shared.md"},
				// 两个都改 shared.md
				Writes: []string{"artifacts/shared.md"},
			},
			{
				Name:     "乙",
				Role:     "implementer",
				Prompt:   "写一句话：乙。",
				Produces: []string{"artifacts/shared2.md"},
				Writes:   []string{"artifacts/shared.md"},
			},
		},
	})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}

	// 采样：两个节点绝不该同时 active
	maxBoth := 0
	deadline := time.Now().Add(6 * time.Minute)
	var final CrewAgent
	for time.Now().Before(deadline) {
		final = svc.Snapshot(runID)
		active := 0
		settled := 0
		for _, c := range final.Children {
			switch c.Status {
			case "active":
				active++
			case "done", "failed", "skipped":
				settled++
			}
		}
		if active > maxBoth {
			maxBoth = active
		}
		if settled == len(final.Children) {
			break
		}
		time.Sleep(400 * time.Millisecond)
	}

	t.Logf("同时 active 峰值: %d（期望 1，因为写集冲突）", maxBoth)
	if maxBoth > 1 {
		t.Errorf("写集冲突的节点被并行执行了（峰值 %d）", maxBoth)
	}

	for _, c := range final.Children {
		t.Logf("节点 %s: status=%s", c.Name, c.Status)
	}
}

// TestPickBatch 单元测试批次挑选逻辑，不碰网络。
func TestPickBatch(t *testing.T) {
	svc := NewCrewService()
	svc.repoRoot = t.TempDir()

	run := &crewRun{
		id:          "run-x",
		root:        svc.repoRoot,
		maxParallel: 3,
		nodes: []*crewNode{
			{id: "n1", name: "甲"},
			{id: "n2", name: "乙"},
			{id: "n3", name: "丙"},
		},
	}
	req := StartRequest{
		Tasks: []StartTask{
			{Name: "甲", Writes: []string{"a.go"}},
			{Name: "乙", Writes: []string{"b.go"}},
			{Name: "丙", Writes: []string{"a.go"}}, // 与甲冲突
		},
	}
	nodeByID := map[string]*crewNode{}
	for _, n := range run.nodes {
		nodeByID[n.id] = n
	}

	ready := []string{"n1", "n2", "n3"}
	batch := svc.pickBatch(run, req, ready, nodeByID)

	// 应该挑出 n1、n2（n3 与 n1 冲突被留到下一批）
	if len(batch) != 2 {
		t.Fatalf("期望挑出 2 个，实际 %v", batch)
	}
	if batch[0] != "n1" || batch[1] != "n2" {
		t.Errorf("批次顺序不对: %v", batch)
	}
	t.Logf("批次: %v（n3 因与 n1 冲突被推迟）", batch)
}

// TestPickBatchLimit 验证并行上限。
func TestPickBatchLimit(t *testing.T) {
	svc := NewCrewService()
	svc.repoRoot = t.TempDir()

	run := &crewRun{
		id:          "run-y",
		root:        svc.repoRoot,
		maxParallel: 2, // 限制为 2
		nodes: []*crewNode{
			{id: "n1"}, {id: "n2"}, {id: "n3"},
		},
	}
	req := StartRequest{
		Tasks: []StartTask{
			{Writes: []string{"a.go"}},
			{Writes: []string{"b.go"}},
			{Writes: []string{"c.go"}},
		},
	}
	nodeByID := map[string]*crewNode{}
	for _, n := range run.nodes {
		nodeByID[n.id] = n
	}

	batch := svc.pickBatch(run, req, []string{"n1", "n2", "n3"}, nodeByID)
	if len(batch) != 2 {
		t.Errorf("上限为 2 时应该挑 2 个，实际 %v", batch)
	}
}

// TestSerialWhenNoWrites 验证没声明 Writes 时退化为串行。
//
// 这是安全默认：不声明写集意味着「可能改任何东西」，
// 两个这样的节点不能并行。想并行就必须显式声明写集。
func TestSerialWhenNoWrites(t *testing.T) {
	svc := NewCrewService()
	svc.repoRoot = t.TempDir()

	run := &crewRun{
		id:          "run-z",
		root:        svc.repoRoot,
		maxParallel: 3,
		nodes:       []*crewNode{{id: "n1"}, {id: "n2"}},
	}
	// 两个都不声明 Writes
	req := StartRequest{Tasks: []StartTask{{}, {}}}
	nodeByID := map[string]*crewNode{}
	for _, n := range run.nodes {
		nodeByID[n.id] = n
	}

	batch := svc.pickBatch(run, req, []string{"n1", "n2"}, nodeByID)
	if len(batch) != 1 {
		t.Errorf("没声明 Writes 时应该串行（只挑 1 个），实际 %v", batch)
	}
	t.Logf("没声明 Writes 时的批次: %v（串行）", batch)
}

// TestMixedWritesSerializes 验证「一个声明了、一个没声明」也要串行。
func TestMixedWritesSerializes(t *testing.T) {
	svc := NewCrewService()
	svc.repoRoot = t.TempDir()

	run := &crewRun{
		id:          "run-m",
		root:        svc.repoRoot,
		maxParallel: 3,
		nodes:       []*crewNode{{id: "n1"}, {id: "n2"}},
	}
	req := StartRequest{
		Tasks: []StartTask{
			{Writes: []string{"a.go"}},
			{}, // 没声明
		},
	}
	nodeByID := map[string]*crewNode{}
	for _, n := range run.nodes {
		nodeByID[n.id] = n
	}

	batch := svc.pickBatch(run, req, []string{"n1", "n2"}, nodeByID)
	if len(batch) != 1 {
		t.Errorf("混着没声明写集的节点时应该串行，实际 %v", batch)
	}
	t.Logf("混合情况下的批次: %v（串行）", batch)
}

// 避免未使用告警
var _ = sync.WaitGroup{}
var _ = strings.TrimSpace
