package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 接受操作会改用户正在用的分支，所以这里测的重点不是「成功路径」，
// 而是「拒绝执行时什么都没变」。中途失败把用户留在半完成状态，
// 比直接拒绝糟得多。

// TestAcceptRun 验证正常接受把改动接到当前分支。
func TestAcceptRun(t *testing.T) {
	root := t.TempDir()
	setupRepo(t, root)

	// 造一个合并分支：模拟 crew 已经跑完并合并
	runID := "run-accept"
	if err := buildMergedBranch(t, root, runID, "feature.go", "package main\n"); err != nil {
		t.Fatal(err)
	}

	res, err := AcceptRun(root, runID)
	if err != nil {
		t.Fatalf("接受失败: %v", err)
	}
	if !res.Accepted {
		t.Fatal("应该接受成功")
	}
	if res.SHA == "" {
		t.Error("应该返回提交号")
	}

	// 文件必须真的在当前分支上
	if _, err := os.Stat(filepath.Join(root, "feature.go")); err != nil {
		t.Errorf("接受后当前分支缺少 feature.go: %v", err)
	}

	// 分支名应该是原来的分支（不是 merged）
	if strings.Contains(res.Branch, "merged") {
		t.Errorf("接受后不该停在合并分支上，实际 %s", res.Branch)
	}
}

// TestAcceptRunDirtyWorktree 验证工作区脏时拒绝，且不做任何改动。
//
// 这是最重要的一条：如果允许在有未提交改动时接受，冲突后
// 无法区分「哪部分是我没提交的」和「哪部分是 crew 改的」。
func TestAcceptRunDirtyWorktree(t *testing.T) {
	root := t.TempDir()
	setupRepo(t, root)

	runID := "run-dirty"
	if err := buildMergedBranch(t, root, runID, "feature.go", "package main\n"); err != nil {
		t.Fatal(err)
	}

	// 用户有未提交改动（已跟踪文件被改）
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	before := headSHA(t, root)

	_, err := AcceptRun(root, runID)
	if err == nil {
		t.Fatal("工作区脏时应该拒绝")
	}
	if !strings.Contains(err.Error(), "未提交") {
		t.Errorf("错误信息应该说明是未提交改动: %v", err)
	}

	// 什么都没变：HEAD 没动，改动还在，feature.go 没被加进来
	if after := headSHA(t, root); after != before {
		t.Errorf("拒绝时不该改动 HEAD: %s -> %s", before, after)
	}
	if _, err := os.Stat(filepath.Join(root, "feature.go")); err == nil {
		t.Error("拒绝时不该把 feature.go 加进来")
	}
	body, _ := os.ReadFile(filepath.Join(root, "README.md"))
	if string(body) != "# changed\n" {
		t.Error("拒绝时不该碰用户的改动")
	}
}

// TestAcceptRunUntrackedDoesNotBlock 验证未跟踪文件不阻止接受。
//
// 用户新建的草稿和这次合并无关，不该成为障碍。
func TestAcceptRunUntrackedDoesNotBlock(t *testing.T) {
	root := t.TempDir()
	setupRepo(t, root)

	runID := "run-untracked"
	if err := buildMergedBranch(t, root, runID, "feature.go", "package main\n"); err != nil {
		t.Fatal(err)
	}

	// 未跟踪的草稿文件
	if err := os.WriteFile(filepath.Join(root, "draft.txt"), []byte("notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := AcceptRun(root, runID); err != nil {
		t.Fatalf("未跟踪文件不该阻止接受: %v", err)
	}

	// 草稿还在
	if _, err := os.Stat(filepath.Join(root, "draft.txt")); err != nil {
		t.Error("接受不该碰未跟踪文件")
	}
}

// TestAcceptRunMissingBranch 验证分支不存在时明确报错。
func TestAcceptRunMissingBranch(t *testing.T) {
	root := t.TempDir()
	setupRepo(t, root)

	_, err := AcceptRun(root, "run-nope")
	if err == nil {
		t.Fatal("分支不存在时应该报错")
	}
	if !strings.Contains(err.Error(), "找不到") {
		t.Errorf("错误信息应该说明找不到分支: %v", err)
	}
}

// TestAcceptRunDetachedHead 验证 detached HEAD 时拒绝。
//
// 「接到当前分支」在 detached 状态下没有意义，应该拒绝而不是猜。
func TestAcceptRunDetachedHead(t *testing.T) {
	root := t.TempDir()
	setupRepo(t, root)

	runID := "run-detached"
	if err := buildMergedBranch(t, root, runID, "feature.go", "package main\n"); err != nil {
		t.Fatal(err)
	}

	// 切到 detached HEAD
	if _, err := gitOutput(root, "checkout", "--detach", "HEAD"); err != nil {
		t.Fatal(err)
	}

	_, err := AcceptRun(root, runID)
	if err == nil {
		t.Fatal("detached HEAD 时应该拒绝")
	}
	if !strings.Contains(err.Error(), "detached") && !strings.Contains(err.Error(), "分支") {
		t.Errorf("错误信息应该说明不在分支上: %v", err)
	}
}

// TestDiscardRun 验证丢弃只删合并分支。
func TestDiscardRun(t *testing.T) {
	root := t.TempDir()
	setupRepo(t, root)

	runID := "run-discard"
	if err := buildMergedBranch(t, root, runID, "feature.go", "package main\n"); err != nil {
		t.Fatal(err)
	}

	before := headSHA(t, root)

	if err := DiscardRun(root, runID); err != nil {
		t.Fatalf("丢弃失败: %v", err)
	}

	// 分支没了
	if out, _ := gitOutput(root, "branch", "--list", "anser/"+runID+"/merged"); strings.TrimSpace(out) != "" {
		t.Errorf("合并分支应该被删掉: %q", out)
	}

	// 当前分支没动，文件也没进来
	if after := headSHA(t, root); after != before {
		t.Error("丢弃不该改动当前分支")
	}
	if _, err := os.Stat(filepath.Join(root, "feature.go")); err == nil {
		t.Error("丢弃后不该有 feature.go")
	}
}

// TestDiscardRunMissingBranch 验证丢弃不存在的分支不报错。
func TestDiscardRunMissingBranch(t *testing.T) {
	root := t.TempDir()
	setupRepo(t, root)

	if err := DiscardRun(root, "run-none"); err != nil {
		t.Errorf("丢弃不存在的分支不该报错: %v", err)
	}
}

/* ------------------------------------------------------------------ */
/* 辅助                                                                */
/* ------------------------------------------------------------------ */

// buildMergedBranch 造一个 anser/<runID>/merged 分支，含指定文件。
//
// 用真实的 git 操作而不是伪造引用：接受逻辑依赖分支可达性、
// 合并基准这些 git 语义，伪造的引用测不出问题。
func buildMergedBranch(t *testing.T, root, runID, filename, content string) error {
	t.Helper()

	// 从当前 HEAD 拉一个工作分支
	work := "anser/" + runID + "/work"
	if _, err := gitOutput(root, "checkout", "-b", work, "HEAD"); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(root, filename), []byte(content), 0o644); err != nil {
		return err
	}
	if _, err := gitOutput(root, "add", "-A"); err != nil {
		return err
	}
	if _, err := gitOutput(root, "commit", "-m", "anser: 造一个改动"); err != nil {
		return err
	}

	// 回到主分支，再合出一个 merged 分支（模拟整合节点的产物）
	main := "main"
	if _, err := gitOutput(root, "checkout", main); err != nil {
		// 有些环境默认分支叫 master
		main = "master"
		if _, err2 := gitOutput(root, "checkout", main); err2 != nil {
			return err
		}
	}
	if _, err := gitOutput(root, "checkout", "-B", "anser/"+runID+"/merged", main); err != nil {
		return err
	}
	if _, err := gitOutput(root, "merge", "--no-ff", "--no-edit", "-m", "anser: 合并", work); err != nil {
		return err
	}
	// 回到主分支，模拟「用户在自己的分支上，等接受」
	_, err := gitOutput(root, "checkout", main)
	return err
}

// headSHA 返回当前 HEAD 提交号。
func headSHA(t *testing.T, root string) string {
	t.Helper()
	out, err := gitOutput(root, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(out)
}
