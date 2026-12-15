package main

import (
	"strings"
	"testing"
)

// 任务图的单元测试。不碰网络、不碰进程 —— 调度逻辑本身
// 必须是纯函数，才能在这个层面被验证。

func mkTasks(names ...string) []StartTask {
	out := make([]StartTask, len(names))
	for i, n := range names {
		out[i] = StartTask{Name: n, Prompt: n}
	}
	return out
}

func mkIDs(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = "n" + string(rune('1'+i))
	}
	return out
}

// TestGraphChain 验证链式依赖的顺序。
func TestGraphChain(t *testing.T) {
	tasks := mkTasks("a", "b", "c")
	tasks[1].DependsOn = []string{"a"}
	tasks[2].DependsOn = []string{"b"}

	g, err := NewTaskGraph(tasks, mkIDs(3))
	if err != nil {
		t.Fatal(err)
	}

	status := map[string]string{"n1": "pending", "n2": "pending", "n3": "pending"}

	// 只有 a 就绪
	ready := g.Ready(status)
	if len(ready) != 1 || ready[0] != "n1" {
		t.Fatalf("初始应该只有 n1 就绪，实际 %v", ready)
	}

	status["n1"] = "done"
	ready = g.Ready(status)
	if len(ready) != 1 || ready[0] != "n2" {
		t.Fatalf("a 完成后应该只有 n2 就绪，实际 %v", ready)
	}

	status["n2"] = "done"
	ready = g.Ready(status)
	if len(ready) != 1 || ready[0] != "n3" {
		t.Fatalf("b 完成后应该只有 n3 就绪，实际 %v", ready)
	}
}

// TestGraphDiamond 验证菱形结构：a → (b, c) → d。
//
// 这是和「按声明顺序串行」最能区分开的形状：
// 串行会跑 a→b→c→d，而正确的调度在 a 完成后 b 和 c 都可以跑。
func TestGraphDiamond(t *testing.T) {
	tasks := mkTasks("a", "b", "c", "d")
	tasks[1].DependsOn = []string{"a"}
	tasks[2].DependsOn = []string{"a"}
	tasks[3].DependsOn = []string{"b", "c"}

	g, err := NewTaskGraph(tasks, mkIDs(4))
	if err != nil {
		t.Fatal(err)
	}

	status := map[string]string{"n1": "pending", "n2": "pending", "n3": "pending", "n4": "pending"}
	status["n1"] = "done"

	ready := g.Ready(status)
	if len(ready) != 2 {
		t.Fatalf("a 完成后 b 和 c 都应该就绪，实际 %v", ready)
	}

	// 只完成 b，d 还不该就绪
	status["n2"] = "done"
	ready = g.Ready(status)
	if len(ready) != 1 || ready[0] != "n3" {
		t.Fatalf("只完成 b 时应该只有 c 就绪，实际 %v", ready)
	}

	// 两个都完成，d 就绪
	status["n3"] = "done"
	ready = g.Ready(status)
	if len(ready) != 1 || ready[0] != "n4" {
		t.Fatalf("b、c 都完成后应该只有 d 就绪，实际 %v", ready)
	}
}

// TestGraphCycle 验证环检测。
func TestGraphCycle(t *testing.T) {
	tasks := mkTasks("a", "b", "c")
	tasks[0].DependsOn = []string{"c"}
	tasks[1].DependsOn = []string{"a"}
	tasks[2].DependsOn = []string{"b"}

	_, err := NewTaskGraph(tasks, mkIDs(3))
	if err == nil {
		t.Fatal("有环的图应该报错")
	}
	if !strings.Contains(err.Error(), "环") {
		t.Errorf("错误信息应该提到环，实际: %v", err)
	}
	t.Logf("环检测结果: %v", err)
}

// TestGraphSelfDependency 验证自依赖。
func TestGraphSelfDependency(t *testing.T) {
	tasks := mkTasks("a")
	tasks[0].DependsOn = []string{"a"}
	_, err := NewTaskGraph(tasks, mkIDs(1))
	if err == nil {
		t.Fatal("自依赖应该报错")
	}
}

// TestGraphUnknownDependency 验证依赖不存在的任务名。
func TestGraphUnknownDependency(t *testing.T) {
	tasks := mkTasks("a")
	tasks[0].DependsOn = []string{"nonexistent"}
	_, err := NewTaskGraph(tasks, mkIDs(1))
	if err == nil {
		t.Fatal("依赖不存在的任务应该报错")
	}
	if !strings.Contains(err.Error(), "nonexistent") {
		t.Errorf("错误信息应该指出缺哪个，实际: %v", err)
	}
}

// TestGraphDuplicateName 验证重名。
func TestGraphDuplicateName(t *testing.T) {
	tasks := mkTasks("a", "a")
	_, err := NewTaskGraph(tasks, mkIDs(2))
	if err == nil {
		t.Fatal("重名应该报错")
	}
}

// TestGraphBlocked 验证失败传播。
//
// 关键语义：上游失败 → 下游 skipped 而不是 failed。
// 否则一个节点的失败会让整条链看起来全是红的，
// 掩盖「真正出问题的只有一个」这个事实。
func TestGraphBlocked(t *testing.T) {
	tasks := mkTasks("a", "b", "c")
	tasks[1].DependsOn = []string{"a"}
	tasks[2].DependsOn = []string{"b"}

	g, err := NewTaskGraph(tasks, mkIDs(3))
	if err != nil {
		t.Fatal(err)
	}

	status := map[string]string{"n1": "failed", "n2": "pending", "n3": "pending"}

	// a 失败，b 应该被标记为跳过
	blocked := g.Blocked(status)
	if len(blocked) != 1 || blocked[0] != "n2" {
		t.Fatalf("a 失败后 b 应该被阻塞，实际 %v", blocked)
	}

	// 传播：b 跳过之后，c 也该被阻塞
	status["n2"] = "skipped"
	blocked = g.Blocked(status)
	if len(blocked) != 1 || blocked[0] != "n3" {
		t.Fatalf("b 跳过后 c 应该被阻塞，实际 %v", blocked)
	}

	// 全部了结
	status["n3"] = "skipped"
	if g.Remaining(status) != 0 {
		t.Errorf("全部了结后剩余应为 0，实际 %d", g.Remaining(status))
	}
}

// TestGraphRemaining 验证未了结计数。
func TestGraphRemaining(t *testing.T) {
	tasks := mkTasks("a", "b", "c", "d")
	g, err := NewTaskGraph(tasks, mkIDs(4))
	if err != nil {
		t.Fatal(err)
	}

	status := map[string]string{
		"n1": "done", "n2": "failed", "n3": "skipped", "n4": "pending",
	}
	// done / failed / skipped 都算了结，只剩 n4
	if got := g.Remaining(status); got != 1 {
		t.Errorf("剩余应为 1，实际 %d", got)
	}
}

// TestConflicts 验证写集冲突检测。
func TestConflicts(t *testing.T) {
	cases := []struct {
		name     string
		a, b     []string
		wantHits bool
	}{
		{"相同文件", []string{"main.go"}, []string{"main.go"}, true},
		// 同目录不同文件不该冲突：两个 agent 各改一个文件是可以并行的。
		// 这是前缀判断必须能区分的情况 —— 否则任何「同目录」的任务
		// 都会被串行化，并行度直接归零。
		{"同目录不同文件", []string{"internal/auth/a.go"}, []string{"internal/auth/b.go"}, false},
		{"不同目录", []string{"internal/auth/a.go"}, []string{"internal/api/b.go"}, false},
		{"glob 覆盖", []string{"internal/auth/*"}, []string{"internal/auth/login.go"}, true},
		{"通配符开头", []string{"*.go"}, []string{"internal/x.go"}, true},
		{"无交集", []string{"docs/a.md"}, []string{"src/b.ts"}, false},
		// 一个是另一个的父目录：改整个目录和改其中某个文件会撞。
		{"父目录 vs 文件", []string{"internal"}, []string{"internal/auth/a.go"}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			hits := Conflicts(c.a, c.b)
			if (len(hits) > 0) != c.wantHits {
				t.Errorf("期望冲突=%v，实际 %v", c.wantHits, hits)
			}
		})
	}
}

// TestSortByDeclaration 验证稳定顺序。
func TestSortByDeclaration(t *testing.T) {
	tasks := mkTasks("a", "b", "c")
	g, err := NewTaskGraph(tasks, mkIDs(3))
	if err != nil {
		t.Fatal(err)
	}
	got := g.SortByDeclaration([]string{"n3", "n1", "n2"})
	want := []string{"n1", "n2", "n3"}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("顺序不对: %v", got)
			break
		}
	}
}
