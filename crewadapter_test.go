package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 这些测试跑真实的 opencode 进程，所以默认跳过。
// 加 -run TestOpenCode 并设置 ANSER_E2E=1 才会执行：
//
//	$env:ANSER_E2E='1'; go test -run TestOpenCode -v
//
// 之所以不在默认路径里跑：CI 上没有 opencode，也没有 API key，
// 而这两个测试的价值恰恰在于验证真实进程的行为 —— 用假进程测不出来。

func requireE2E(t *testing.T) {
	t.Helper()
	if os.Getenv("ANSER_E2E") != "1" {
		t.Skip("需要 ANSER_E2E=1 且本机已安装 opencode")
	}
}

// TestOpenCodeStream 验证适配器能把一条真实事件流翻译成 crew 事件。
func TestOpenCodeStream(t *testing.T) {
	requireE2E(t)

	dir := t.TempDir()
	adapter := &OpenCodeAdapter{}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	events := make(chan Event, 128)
	errCh := make(chan error, 1)
	go func() {
		defer close(events)
		errCh <- adapter.Run(ctx, Spec{
			Prompt:  "reply with exactly: PONG",
			Workdir: dir,
			Title:   "anser-test",
		}, events)
	}()

	var gotText bool
	var steps []*Usage
	for ev := range events {
		switch ev.Kind {
		case EventText:
			if strings.Contains(ev.Text, "PONG") {
				gotText = true
			}
		case EventStep:
			steps = append(steps, ev.Usage)
		}
	}

	if err := <-errCh; err != nil {
		t.Fatalf("适配器返回错误: %v", err)
	}
	if !gotText {
		t.Error("没有收到包含 PONG 的文本事件")
	}
	if len(steps) == 0 {
		t.Fatal("没有收到 step 事件")
	}

	// 花费和 token 是成本核算的基础，必须真的有值。
	var total float64
	var input int
	for _, u := range steps {
		total += u.Cost
		input += u.Input
	}
	if total <= 0 {
		t.Errorf("cost 应该大于 0，实际 %v", total)
	}
	if input <= 0 {
		t.Errorf("input token 应该大于 0，实际 %d", input)
	}
	t.Logf("共 %d 个 step，花费 $%.6f，输入 %d tokens", len(steps), total, input)
}

// TestOpenCodeWritesFile 验证 agent 真的能在工作区里干活，
// 并且工具调用事件带上了路径。
func TestOpenCodeWritesFile(t *testing.T) {
	requireE2E(t)

	dir := t.TempDir()
	adapter := &OpenCodeAdapter{}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	events := make(chan Event, 128)
	errCh := make(chan error, 1)
	go func() {
		defer close(events)
		errCh <- adapter.Run(ctx, Spec{
			Prompt:  "create a file named out.txt containing exactly: crew-ok",
			Workdir: dir,
			Title:   "anser-test-write",
		}, events)
	}()

	var tools []*ToolCall
	for ev := range events {
		if ev.Kind == EventTool && ev.Tool != nil {
			tools = append(tools, ev.Tool)
		}
	}
	if err := <-errCh; err != nil {
		t.Fatalf("适配器返回错误: %v", err)
	}

	// 文件确实存在。
	body, err := os.ReadFile(filepath.Join(dir, "out.txt"))
	if err != nil {
		t.Fatalf("agent 没有创建文件: %v", err)
	}
	if !strings.Contains(string(body), "crew-ok") {
		t.Errorf("文件内容不对: %q", string(body))
	}

	// 工具事件里有 write，且 detail 是文件路径。
	var sawWrite bool
	for _, tc := range tools {
		if tc.Name == "write" && strings.Contains(tc.Detail, "out.txt") {
			sawWrite = true
		}
	}
	if !sawWrite {
		t.Errorf("没有收到带路径的 write 工具事件，收到的是: %+v", tools)
	}
	t.Logf("共 %d 次工具调用", len(tools))
}

// TestNodeRunnerState 不依赖 opencode：用假适配器验证运行器的状态机。
func TestNodeRunnerState(t *testing.T) {
	var updates []RunState
	runner := &NodeRunner{
		Adapter: &fakeAdapter{},
		OnUpdate: func(st RunState) {
			updates = append(updates, st)
		},
	}

	err := runner.Run(context.Background(), Spec{Prompt: "x", Workdir: t.TempDir()})
	if err != nil {
		t.Fatalf("运行失败: %v", err)
	}
	if len(updates) == 0 {
		t.Fatal("没有任何状态更新")
	}

	first := updates[0]
	if first.Status != "active" {
		t.Errorf("初始状态应该是 active，实际 %q", first.Status)
	}

	last := updates[len(updates)-1]
	if last.Status != "done" {
		t.Errorf("最终状态应该是 done，实际 %q", last.Status)
	}
	if last.Cost <= 0 {
		t.Errorf("花费应该被累加，实际 %v", last.Cost)
	}
	if last.Context <= 0 {
		t.Errorf("上下文占用应该被计算，实际 %v", last.Context)
	}
	if last.Ended <= 0 {
		t.Error("结束时间应该被写入")
	}
}

// TestNodeRunnerFailure 验证失败时状态与错误都被记录下来。
func TestNodeRunnerFailure(t *testing.T) {
	var last RunState
	runner := &NodeRunner{
		Adapter:  &fakeAdapter{fail: "boom"},
		OnUpdate: func(st RunState) { last = st },
	}
	err := runner.Run(context.Background(), Spec{Prompt: "x", Workdir: t.TempDir()})
	if err == nil {
		t.Fatal("应该返回错误")
	}
	if last.Status != "failed" {
		t.Errorf("状态应该是 failed，实际 %q", last.Status)
	}
	if !strings.Contains(last.Error, "boom") {
		t.Errorf("错误信息应该被记录，实际 %q", last.Error)
	}
}

// fakeAdapter 发一串预设事件，用于测运行器而不碰网络。
type fakeAdapter struct{ fail string }

func (f *fakeAdapter) Name() string { return "fake" }

func (f *fakeAdapter) Run(ctx context.Context, spec Spec, events chan<- Event) error {
	events <- Event{Kind: EventText, Text: "第一行\n第二行"}
	events <- Event{Kind: EventTool, Tool: &ToolCall{Name: "write", Detail: "/tmp/a.ts", Done: false}}
	events <- Event{Kind: EventTool, Tool: &ToolCall{Name: "write", Detail: "/tmp/a.ts", Done: true, OK: true}}
	events <- Event{Kind: EventStep, Usage: &Usage{Input: 1000, Output: 50, CacheRead: 4000, Cost: 0.002}}
	if f.fail != "" {
		return &testError{f.fail}
	}
	events <- Event{Kind: EventDone}
	return nil
}

type testError struct{ msg string }

func (e *testError) Error() string { return e.msg }
