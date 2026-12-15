package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestVerifyPasses 验证通过的命令不改状态。
func TestVerifyPasses(t *testing.T) {
	dir := t.TempDir()

	res := RunVerify(context.Background(), dir, Verify{
		Commands: []string{"echo ok"},
	})
	if !res.Passed {
		t.Fatalf("简单命令应该通过: %+v", res)
	}
	if res.Skipped {
		t.Error("有命令时不该标为跳过")
	}
	if err := res.Error(); err != nil {
		t.Errorf("通过时 Error() 应该返回 nil，实际: %v", err)
	}
}

// TestVerifyFails 验证失败的退出码和输出被抓到。
func TestVerifyFails(t *testing.T) {
	dir := t.TempDir()

	res := RunVerify(context.Background(), dir, Verify{
		Commands: []string{"exit 3"},
	})
	if res.Passed {
		t.Fatal("exit 3 应该判为失败")
	}
	if res.ExitCode != 3 {
		t.Errorf("退出码应该是 3，实际 %d", res.ExitCode)
	}
	err := res.Error()
	if err == nil {
		t.Fatal("失败时 Error() 不该返回 nil")
	}
	if !strings.Contains(err.Error(), "exit 3") {
		t.Errorf("错误信息里应该带命令本身: %v", err)
	}
	if !strings.Contains(err.Error(), "3") {
		t.Errorf("错误信息里应该带退出码: %v", err)
	}
}

// TestVerifyOutputCaptured 验证失败时输出被带进错误。
//
// 这是可归因的关键：只说「失败」而不给输出，排查者
// 无法判断是代码错了还是环境坏了。
func TestVerifyOutputCaptured(t *testing.T) {
	dir := t.TempDir()

	res := RunVerify(context.Background(), dir, Verify{
		Commands: []string{"echo 'undefined: Foo' && exit 1"},
	})
	if res.Passed {
		t.Fatal("应该失败")
	}
	if !strings.Contains(res.Output, "undefined: Foo") {
		t.Errorf("输出没被捕获: %q", res.Output)
	}
	if !strings.Contains(res.Error().Error(), "undefined: Foo") {
		t.Errorf("错误信息里应该带输出: %v", res.Error())
	}
}

// TestVerifyStopsAtFirstFailure 验证第一条失败后不再跑后面的。
//
// 为什么重要：`go build && go vet` 里 build 失败后跑 vet
// 只会产生一堆噪声错误，掩盖真正的第一个错误。
func TestVerifyStopsAtFirstFailure(t *testing.T) {
	dir := t.TempDir()

	res := RunVerify(context.Background(), dir, Verify{
		Commands: []string{
			"echo first-failed && exit 1",
			"echo second-should-not-run > marker.txt",
		},
	})
	if res.Passed {
		t.Fatal("应该失败")
	}
	if _, err := os.Stat(filepath.Join(dir, "marker.txt")); err == nil {
		t.Error("第一条失败后第二条不该被执行")
	}
	if !strings.Contains(res.Command, "first-failed") {
		t.Errorf("失败命令应该是第一条，实际 %q", res.Command)
	}
}

// TestVerifyTimeout 验证超时被正确识别。
//
// 超时和普通失败必须区分：前者说明「验证没结论」，
// 后者说明「验证说不行」。混在一起会让人去查代码，
// 而实际问题是一个挂住的进程。
func TestVerifyTimeout(t *testing.T) {
	dir := t.TempDir()

	start := time.Now()
	res := RunVerify(context.Background(), dir, Verify{
		Commands: []string{"sleep 10"},
		Timeout:  500 * time.Millisecond,
	})
	elapsed := time.Since(start)

	if res.Passed {
		t.Fatal("超时应该判为失败")
	}
	if elapsed > 5*time.Second {
		t.Errorf("超时没生效，等了 %v", elapsed)
	}
	if res.ExitCode != -1 {
		t.Errorf("超时的退出码应该是 -1，实际 %d", res.ExitCode)
	}
	if !strings.Contains(res.Output, "超时") {
		t.Errorf("输出里应该说明是超时: %q", res.Output)
	}
}

// TestVerifySkippedWhenNoCommands 验证没命令时跳过而不是失败。
func TestVerifySkippedWhenNoCommands(t *testing.T) {
	res := RunVerify(context.Background(), t.TempDir(), Verify{})
	if !res.Skipped {
		t.Error("没有命令时应该标为跳过")
	}
	if !res.Passed {
		t.Error("跳过不该算失败")
	}
	if res.Error() != nil {
		t.Errorf("跳过时 Error() 应该返回 nil，实际: %v", res.Error())
	}
}

// TestGuessVerifyGo 验证 Go 项目被推断出 build + vet。
func TestGuessVerifyGo(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	v := guessVerify(dir, []string{"main.go"})
	if len(v.Commands) != 2 {
		t.Fatalf("Go 项目应该推断出 2 条命令，实际 %v", v.Commands)
	}
	if !strings.Contains(v.Commands[0], "go build") {
		t.Errorf("第一条应该是 go build，实际 %q", v.Commands[0])
	}
	if !strings.Contains(v.Commands[1], "go vet") {
		t.Errorf("第二条应该是 go vet，实际 %q", v.Commands[1])
	}
}

// TestGuessVerifyNoCode 验证纯文档节点不被推断出验证。
//
// 改文档的节点没有测试可跑，硬塞一个 build 会
// 因为「没有源码」而失败 —— 那是假失败。
func TestGuessVerifyNoCode(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	v := guessVerify(dir, []string{"plan.md", "notes.txt"})
	if len(v.Commands) != 0 {
		t.Errorf("纯文档不该推断出验证命令，实际 %v", v.Commands)
	}
}

// TestGuessVerifyUnknownProject 验证无法识别时返回空。
func TestGuessVerifyUnknownProject(t *testing.T) {
	v := guessVerify(t.TempDir(), []string{"main.go"})
	if len(v.Commands) != 0 {
		t.Errorf("没有识别信号时不该猜，实际 %v", v.Commands)
	}
}

// TestExplainFailure 验证常见编译错误被提炼出线索。
func TestExplainFailure(t *testing.T) {
	cases := []struct {
		output string
		want   string
	}{
		{"go: missing go.sum entry for module", "go mod tidy"},
		{"Error: Cannot find module 'react'", "install"},
		{"permission denied: ./bin", "权限"},
		{"no such file or directory: config.yaml", "缺少文件"},
		{"some unrelated error", ""},
	}
	for _, c := range cases {
		got := ExplainFailure(c.output)
		if c.want == "" {
			if got != "" {
				t.Errorf("输出 %q 不该提炼出线索，实际 %q", c.output, got)
			}
			continue
		}
		if !strings.Contains(got, c.want) {
			t.Errorf("输出 %q 的线索应该含 %q，实际 %q", c.output, c.want, got)
		}
	}
}

// TestTailOutput 验证输出截断取尾部。
func TestTailOutput(t *testing.T) {
	// 短输出不截断
	if got := tailOutput("short", 100); got != "short" {
		t.Errorf("短输出不该被改: %q", got)
	}

	// 长输出保留尾部
	long := strings.Repeat("a", 100) + "\nLAST LINE HERE"
	got := tailOutput(long, 30)
	if !strings.Contains(got, "LAST") {
		t.Errorf("截断应该保留尾部，实际 %q", got)
	}
	if len(got) > 40 {
		t.Errorf("截断后仍然太长: %d", len(got))
	}
}

// TestVerifyInNodeWorktree 验证命令在指定目录里跑。
//
// 这是核心正确性：在主仓库跑等于验证了一份没有这次改动的
// 代码，通过与否都没有意义。
func TestVerifyInNodeWorktree(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "worktree")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	// 只在 worktree 里放文件
	if err := os.WriteFile(filepath.Join(sub, "here.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	res := RunVerify(context.Background(), sub, Verify{
		Commands: []string{"test -f here.txt"},
	})
	if !res.Passed {
		t.Errorf("命令应该在工作区里执行（能找到 here.txt）: %+v", res)
	}

	// 在主仓库跑应该找不到
	res2 := RunVerify(context.Background(), root, Verify{
		Commands: []string{"test -f here.txt"},
	})
	if res2.Passed {
		t.Error("主仓库里不该找到 worktree 的文件，说明目录参数没生效")
	}
}
