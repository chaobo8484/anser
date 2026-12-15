package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestCommitWorkspace 验证节点改动被提交到它自己的分支。
//
// 这是合并的前提，也是最容易静默失败的一步：没有提交时
// `git merge` 会「成功」但什么也没合进来（空合并是合法的）。
func TestCommitWorkspace(t *testing.T) {
	root := t.TempDir()
	setupRepo(t, root)

	ws, err := NewWorkspace(root, "run-commit", "node-a")
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Cleanup(false)

	// agent 写一个文件（未提交）
	if err := os.WriteFile(filepath.Join(ws.Dir, "feature.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cr, err := CommitWorkspace(ws, "实现员")
	if err != nil {
		t.Fatalf("提交失败: %v", err)
	}
	if !cr.Committed {
		t.Fatal("有改动时应该提交")
	}
	if cr.SHA == "" {
		t.Error("应该返回提交号")
	}

	// 分支上应该有这个文件
	out, err := gitOutput(ws.Dir, "show", "--name-only", "--pretty=format:", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "feature.go") {
		t.Errorf("提交里没有 feature.go: %q", out)
	}

	// 工作区应该干净了
	status, err := gitOutput(ws.Dir, "status", "--porcelain")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(status) != "" {
		t.Errorf("提交后工作区应该干净，实际: %q", status)
	}
}

// TestCommitWorkspaceNoChanges 验证无改动时不造空提交。
//
// 空提交会让合并历史充满噪声，也让「这个节点到底做了什么」
// 需要点开每个提交才能回答。
func TestCommitWorkspaceNoChanges(t *testing.T) {
	root := t.TempDir()
	setupRepo(t, root)

	ws, err := NewWorkspace(root, "run-nochange", "node-a")
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Cleanup(false)

	// 什么都不写
	cr, err := CommitWorkspace(ws, "审查员")
	if err != nil {
		t.Fatalf("无改动不该报错: %v", err)
	}
	if cr.Committed {
		t.Error("无改动时不该提交")
	}
	if cr.SHA != "" {
		t.Errorf("无改动时不该有提交号，实际 %q", cr.SHA)
	}
}

// TestCommitWorkspaceNonGit 验证非 git 工作区不报错。
func TestCommitWorkspaceNonGit(t *testing.T) {
	root := t.TempDir()

	ws, err := NewWorkspace(root, "run-ng", "node-a")
	if err != nil {
		t.Fatal(err)
	}

	cr, err := CommitWorkspace(ws, "节点")
	if err != nil {
		t.Errorf("非 git 工作区不该报错: %v", err)
	}
	if cr.Committed {
		t.Error("非 git 工作区不该提交")
	}
}

// TestMergeBranches 验证两个节点的分支能合到一起。
//
// 关键断言是「文件在合并分支上，但不在用户的工作区里」。
// 后者曾经是错的：最初合并用 `git checkout -B` 在主仓库里做，
// 结果把用户的工作区切走了，文件直接出现在他的目录里 ——
// 而那时他还没点接受。
func TestMergeBranches(t *testing.T) {
	root := t.TempDir()
	setupRepo(t, root)

	before := headSHA(t, root)

	// 两个节点各写一个不冲突的文件
	var branches []string
	for _, name := range []string{"a.go", "b.go"} {
		ws, err := NewWorkspace(root, "run-merge", "node-"+name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(ws.Dir, name), []byte("package main\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := CommitWorkspace(ws, "节点"+name); err != nil {
			t.Fatal(err)
		}
		branches = append(branches, ws.Branch)
		ws.Cleanup(false)
	}

	out, err := MergeBranches(root, "run-merge", branches, MergeOptions{})
	if err != nil {
		t.Fatalf("合并报错: %v", err)
	}
	if out.Status != "done" {
		t.Fatalf("应该合并成功，实际 %s: %s", out.Status, out.Message)
	}
	if len(out.Merged) != 2 {
		t.Errorf("应该合并 2 个分支，实际 %d", len(out.Merged))
	}

	// 文件必须在合并分支上
	target := "anser/run-merge/merged"
	for _, f := range []string{"a.go", "b.go"} {
		if _, err := gitOutput(root, "cat-file", "-e", target+":"+f); err != nil {
			t.Errorf("合并分支上缺少 %s: %v", f, err)
		}
	}

	// 但用户的工作区不该有它们 —— 那是接受之后的事
	for _, f := range []string{"a.go", "b.go"} {
		if _, err := os.Stat(filepath.Join(root, f)); err == nil {
			t.Errorf("%s 出现在用户工作区里 —— 合并动了用户的分支", f)
		}
	}

	// 用户的分支没被切走，HEAD 也没动
	if after := headSHA(t, root); after != before {
		t.Errorf("合并不该改动用户分支的 HEAD: %s -> %s", before, after)
	}
	branch, _ := gitOutput(root, "symbolic-ref", "--short", "HEAD")
	if strings.Contains(branch, "merged") {
		t.Errorf("合并后用户应该还在自己的分支上，实际 %s", strings.TrimSpace(branch))
	}

	// 工作区干净
	status, _ := gitOutput(root, "status", "--porcelain")
	if strings.TrimSpace(status) != "" {
		t.Errorf("合并后用户工作区应该干净，实际:\n%s", status)
	}
}

// TestMergeConflictNeedsReview 验证冲突时状态是 needs_review 而不是 failed。
//
// 这是 M2.4 的核心设计：冲突不是失败。代码可能是对的，
// 只是两条改动碰到了同一处。标成 failed 会让人以为节点坏了。
func TestMergeConflictNeedsReview(t *testing.T) {
	root := t.TempDir()
	setupRepo(t, root)

	// 两个节点改同一个文件的不同内容
	var branches []string
	for _, content := range []string{"package main // A\n", "package main // B\n"} {
		ws, err := NewWorkspace(root, "run-conflict", "node-"+strings.TrimSpace(content[len(content)-2:]))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(ws.Dir, "shared.go"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := CommitWorkspace(ws, "节点"); err != nil {
			t.Fatal(err)
		}
		branches = append(branches, ws.Branch)
		ws.Cleanup(false)
	}

	out, err := MergeBranches(root, "run-conflict", branches, MergeOptions{})
	if err != nil {
		t.Fatalf("冲突不该返回 error（那是正常结局）: %v", err)
	}
	if out.Status != "needs_review" {
		t.Errorf("冲突时状态应该是 needs_review，实际 %s", out.Status)
	}
	if len(out.Conflicts) == 0 {
		t.Error("应该报告冲突文件")
	}
	if !strings.Contains(strings.Join(out.Conflicts, ","), "shared.go") {
		t.Errorf("冲突文件里应该有 shared.go，实际 %v", out.Conflicts)
	}

	// 不需要清理：合并工作区会被自动删掉，主仓库从未进入冲突态。
	//
	// 这条本身也值得断言：用户的工作区不该被合并过程碰到。
	status, _ := gitOutput(root, "status", "--porcelain")
	if strings.TrimSpace(status) != "" {
		t.Errorf("合并冲突后主仓库工作区应该干净，实际:\n%s", status)
	}
}

// TestMergeBranchesEmpty 验证没有分支时直接成功。
func TestMergeBranchesEmpty(t *testing.T) {
	root := t.TempDir()
	setupRepo(t, root)

	out, err := MergeBranches(root, "run-empty", nil, MergeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != "done" {
		t.Errorf("没有分支时应该 done，实际 %s", out.Status)
	}
}

// TestNeedsReviewIsSettled 验证 needs_review 算「已了结」。
//
// 如果它算未了结，调度循环会一直等它自己变好 —— 而它不会，
// 于是每次运行都要等到死锁兜底才结束。
func TestNeedsReviewIsSettled(t *testing.T) {
	g, err := NewTaskGraph([]StartTask{
		{Name: "甲"},
		{Name: "乙", DependsOn: []string{"甲"}},
	}, []string{"n1", "n2"})
	if err != nil {
		t.Fatal(err)
	}

	status := map[string]string{"n1": "needs_review", "n2": "pending"}

	// n1 已了结，n2 应该被传播成跳过
	if got := g.Remaining(status); got != 1 {
		t.Errorf("只剩 n2 未了结，实际 %d", got)
	}
	blocked := g.Blocked(status)
	if len(blocked) != 1 || blocked[0] != "n2" {
		t.Errorf("n2 应该因上游 needs_review 被跳过，实际 %v", blocked)
	}
}

// TestNeedsReviewNotReady 验证 needs_review 的上游不会让下游就绪。
//
// 上游的改动还没合进来，下游基于它继续做只会在错误的基线上叠加。
func TestNeedsReviewNotReady(t *testing.T) {
	g, err := NewTaskGraph([]StartTask{
		{Name: "甲"},
		{Name: "乙", DependsOn: []string{"甲"}},
	}, []string{"n1", "n2"})
	if err != nil {
		t.Fatal(err)
	}

	status := map[string]string{"n1": "needs_review", "n2": "pending"}
	if ready := g.Ready(status); len(ready) != 0 {
		t.Errorf("needs_review 的上游不该让下游就绪，实际 %v", ready)
	}
}
