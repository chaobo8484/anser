package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 这一组测试的核心不是「agent 能解冲突」，而是**「agent 删掉一侧
// 实现时会被拦住」**。后者才是让这个功能可以开着的理由。
//
// 用一个假 resolver 而不是真模型：真模型的行为不可预测，
// 而这里要验证的是检查逻辑本身。真模型留给端到端测试。

// fakeResolver 按预设的「解决结果」改写文件。
type fakeResolver struct {
	// write 是解决后的文件内容，键是相对路径。
	write map[string]string
	// err 非空时让 Resolve 直接失败。
	err error
	// note 是它「说」自己怎么解的。
	note string
	// called 记录它被调用了几次。
	called int
}

func (f *fakeResolver) Resolve(dir string, conflicts []string, prompt string) (string, error) {
	f.called++
	if f.err != nil {
		return "", f.err
	}
	for rel, body := range f.write {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			return "", err
		}
	}
	return f.note, nil
}

// setupConflictRepo 造一个必然冲突的合并现场。
//
// 两个分支都改 shared.go 的同一行，且各自带一段独有的实现，
// 这样「删掉一侧」是可检测的。
func setupConflictRepo(t *testing.T, runID string) (root string, branches []string) {
	t.Helper()
	root = t.TempDir()
	setupRepo(t, root)

	base := "package main\n\nfunc main() {\n\tplaceholder()\n}\n\nfunc placeholder() {}\n"
	if err := os.WriteFile(filepath.Join(root, "shared.go"), []byte(base), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := gitOutput(root, "add", "-A"); err != nil {
		t.Fatal(err)
	}
	if _, err := gitOutput(root, "commit", "-m", "base"); err != nil {
		t.Fatal(err)
	}

	// 两侧各加一段独有实现，并改同一行触发冲突。
	sides := []struct {
		name string
		body string
	}{
		{
			name: "ours",
			body: "package main\n\nfunc main() {\n\tplaceholder()\n}\n\nfunc placeholder() {}\n\n" +
				"func alphaFeature() {\n\tprintln(\"alpha step one\")\n\tprintln(\"alpha step two\")\n\tprintln(\"alpha step three\")\n}\n",
		},
		{
			name: "theirs",
			body: "package main\n\nfunc main() {\n\tplaceholder()\n}\n\nfunc placeholder() {}\n\n" +
				"func betaFeature() {\n\tprintln(\"beta step one\")\n\tprintln(\"beta step two\")\n\tprintln(\"beta step three\")\n}\n",
		},
	}

	for _, s := range sides {
		ws, err := NewWorkspace(root, runID, "node-"+s.name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(ws.Dir, "shared.go"), []byte(s.body), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := CommitWorkspace(ws, s.name); err != nil {
			t.Fatal(err)
		}
		branches = append(branches, ws.Branch)
		ws.Cleanup(false)
	}
	return root, branches
}

// TestAgentDeletionCaught 验证 agent 删掉一侧实现时被拦住。
//
// 这是这个功能能开着的理由。没有这道检查，agent 最省事的
// 「解决」就是留一边、删一边 —— 代码能编译、测试能过，
// 而功能悄悄少了一半。
func TestAgentDeletionCaught(t *testing.T) {
	root, branches := setupConflictRepo(t, "run-del")

	// 假 resolver 只保留 ours，把 theirs 整段删掉。
	deleting := &fakeResolver{
		write: map[string]string{
			"shared.go": "package main\n\nfunc main() {\n\tplaceholder()\n}\n\nfunc placeholder() {}\n\n" +
				"func alphaFeature() {\n\tprintln(\"alpha step one\")\n\tprintln(\"alpha step two\")\n\tprintln(\"alpha step three\")\n}\n",
		},
		note: "我保留了 alphaFeature，删掉了 betaFeature 因为它和 alpha 重复。",
	}

	out, err := MergeBranches(root, "run-del", branches, MergeOptions{Resolver: deleting})
	if err != nil {
		t.Fatalf("不该返回 error（冲突是正常结局）: %v", err)
	}
	if deleting.called == 0 {
		t.Fatal("resolver 应该被调用过")
	}
	if out.Status != "needs_review" {
		t.Errorf("整侧删除应该退回 needs_review，实际 %s", out.Status)
	}
	if out.Resolved {
		t.Error("不该标记为已解决")
	}
	if !strings.Contains(out.Message, "删掉") && !strings.Contains(out.Message, "独有内容") {
		t.Errorf("错误信息应该说明是「删掉了一侧」，实际: %s", out.Message)
	}
	// agent 自己的说明也要带上，让用户知道它想干什么
	if !strings.Contains(out.ResolveNote, "betaFeature") {
		t.Errorf("应该带上 agent 的说明，实际 %q", out.ResolveNote)
	}
}

// TestAgentMergeAccepted 验证正确合并两侧的实现会被接受。
func TestAgentMergeAccepted(t *testing.T) {
	root, branches := setupConflictRepo(t, "run-ok")

	// 两侧的独有实现都保留。
	merging := &fakeResolver{
		write: map[string]string{
			"shared.go": "package main\n\nfunc main() {\n\tplaceholder()\n}\n\nfunc placeholder() {}\n\n" +
				"func alphaFeature() {\n\tprintln(\"alpha step one\")\n\tprintln(\"alpha step two\")\n\tprintln(\"alpha step three\")\n}\n\n" +
				"func betaFeature() {\n\tprintln(\"beta step one\")\n\tprintln(\"beta step two\")\n\tprintln(\"beta step three\")\n}\n",
		},
		note: "两个功能都保留，各自独立。",
	}

	out, err := MergeBranches(root, "run-ok", branches, MergeOptions{Resolver: merging})
	if err != nil {
		t.Fatalf("合并报错: %v", err)
	}
	if out.Status != "done" {
		t.Fatalf("两侧都保留应该成功，实际 %s: %s", out.Status, out.Message)
	}
	if !out.Resolved {
		t.Error("应该标记为 agent 已解决")
	}
	if len(out.Warnings) > 0 {
		t.Logf("警告: %v", out.Warnings)
	}

	// 结果分支上两侧的实现都要在
	body, err := gitOutput(root, "show", "anser/run-ok/merged:shared.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, "alphaFeature") {
		t.Error("合并结果缺少 alphaFeature")
	}
	if !strings.Contains(body, "betaFeature") {
		t.Error("合并结果缺少 betaFeature")
	}
}

// TestAgentLeftMarkersCaught 验证残留冲突标记被拦住。
func TestAgentLeftMarkersCaught(t *testing.T) {
	root, branches := setupConflictRepo(t, "run-mark")

	// 假装 agent 只删了一半标记，没真正解决。
	leaving := &fakeResolver{
		write: map[string]string{
			"shared.go": "package main\n\n<<<<<<< HEAD\nfunc alphaFeature() {}\n=======\nfunc betaFeature() {}\n>>>>>>> branch\n",
		},
		note: "改了一点。",
	}

	out, err := MergeBranches(root, "run-mark", branches, MergeOptions{Resolver: leaving})
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != "needs_review" {
		t.Errorf("残留标记应该退回 needs_review，实际 %s", out.Status)
	}
	if !strings.Contains(out.Message, "冲突标记") {
		t.Errorf("错误信息应该提到冲突标记，实际: %s", out.Message)
	}
}

// TestAgentVerifyFailureCaught 验证解决后验证不通过被拦住。
func TestAgentVerifyFailureCaught(t *testing.T) {
	root, branches := setupConflictRepo(t, "run-verify")

	// 两侧都保留了，但代码有语法错误。
	broken := &fakeResolver{
		write: map[string]string{
			"shared.go": "package main\n\nfunc main() { this is not valid }\n\n" +
				"func alphaFeature() {\n\tprintln(\"alpha step one\")\n\tprintln(\"alpha step two\")\n\tprintln(\"alpha step three\")\n}\n\n" +
				"func betaFeature() {\n\tprintln(\"beta step one\")\n\tprintln(\"beta step two\")\n\tprintln(\"beta step three\")\n}\n",
		},
		note: "合到一起了。",
	}

	out, err := MergeBranches(root, "run-verify", branches, MergeOptions{
		Resolver: broken,
		Verify:   []string{"go build ./..."},
	})
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != "needs_review" {
		t.Errorf("验证不通过应该退回 needs_review，实际 %s", out.Status)
	}
	if !strings.Contains(out.Message, "验证") {
		t.Errorf("错误信息应该提到验证，实际: %s", out.Message)
	}
}

// TestNoResolverNeedsReview 验证没配 resolver 时直接交给人。
func TestNoResolverNeedsReview(t *testing.T) {
	root, branches := setupConflictRepo(t, "run-nores")

	out, err := MergeBranches(root, "run-nores", branches, MergeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != "needs_review" {
		t.Errorf("没有 resolver 时应该 needs_review，实际 %s", out.Status)
	}
	if out.Resolved {
		t.Error("不该标记为已解决")
	}
}

// TestAnalyzeSurvival 单元测试存活分析。
func TestAnalyzeSurvival(t *testing.T) {
	ours := "func alpha() {\n\tprintln(\"alpha one\")\n\tprintln(\"alpha two\")\n}\n"
	theirs := "func beta() {\n\tprintln(\"beta one\")\n\tprintln(\"beta two\")\n}\n"

	t.Run("两侧都保留", func(t *testing.T) {
		resolved := ours + "\n" + theirs
		so, st := AnalyzeSurvival(ours, theirs, resolved)
		if so.Deleted() || st.Deleted() {
			t.Errorf("不该判为删除: ours=%+v theirs=%+v", so, st)
		}
	})

	t.Run("删掉对方", func(t *testing.T) {
		so, st := AnalyzeSurvival(ours, theirs, ours)
		if so.Deleted() {
			t.Error("我方没被删，不该判删除")
		}
		if !st.Deleted() {
			t.Errorf("对方整段消失应该判删除: %+v", st)
		}
	})

	t.Run("两侧都删", func(t *testing.T) {
		so, st := AnalyzeSurvival(ours, theirs, "package main\n")
		if !so.Deleted() || !st.Deleted() {
			t.Errorf("两侧都该判删除: ours=%+v theirs=%+v", so, st)
		}
	})

	t.Run("样本太小不报警", func(t *testing.T) {
		// 各只有一行独有内容：这是两侧都加了一个 import 的场景，
		// 解完只留一个可能是正常的。
		o := "import \"fmt\"\n"
		th := "import \"os\"\n"
		so, st := AnalyzeSurvival(o, th, "import \"fmt\"\n")
		if so.Deleted() || st.Deleted() {
			t.Errorf("样本太小时不该判删除: ours=%+v theirs=%+v", so, st)
		}
	})
}

// TestHasConflictMarkers 单元测试标记检测。
func TestHasConflictMarkers(t *testing.T) {
	dir := t.TempDir()

	clean := "package main\n\nfunc main() {}\n"
	if err := os.WriteFile(filepath.Join(dir, "clean.go"), []byte(clean), 0o644); err != nil {
		t.Fatal(err)
	}

	dirty := "package main\n\n<<<<<<< HEAD\na\n=======\nb\n>>>>>>> x\n"
	if err := os.WriteFile(filepath.Join(dir, "dirty.go"), []byte(dirty), 0o644); err != nil {
		t.Fatal(err)
	}

	// Markdown 的下划线标题不该被误判
	md := "# Title\n\n=======\n\nbody\n"
	if err := os.WriteFile(filepath.Join(dir, "doc.md"), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}

	got := HasConflictMarkers(dir, []string{"clean.go", "dirty.go", "doc.md"})
	if len(got) != 1 || got[0] != "dirty.go" {
		t.Errorf("应该只报 dirty.go，实际 %v", got)
	}
}

// TestBuildConflictPrompt 验证 prompt 里带了关键约束。
func TestBuildConflictPrompt(t *testing.T) {
	p := BuildConflictPrompt([]string{"a.go", "b.go"}, []string{"go build ./..."})

	for _, want := range []string{"a.go", "b.go", "不要删掉任何一方的功能", "go build"} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt 里应该有 %q", want)
		}
	}
}

// TestResolveConflictContext 验证验证命令在合并工作区里跑。
func TestResolveConflictContext(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "marker.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 用 RunVerify 直接验证目录参数生效
	res := RunVerify(context.Background(), dir, Verify{Commands: []string{"test -f marker.txt"}})
	if !res.Passed {
		t.Errorf("命令应该在指定目录里执行: %+v", res)
	}
}

// 避免未使用告警
var _ = fmt.Sprintf
