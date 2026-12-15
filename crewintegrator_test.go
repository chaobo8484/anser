package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestIntegratorMergesBranches 验证整合节点把上游分支合到一起。
//
// 端到端覆盖三件事：节点真的提交了、分支真的被合并、合并结果
// 真的出现在主仓库里。只测前两步会漏掉「合并到了一个不存在
// 的分支上」这类问题。
func TestIntegratorMergesBranches(t *testing.T) {
	if os.Getenv("ANSER_E2E") != "1" {
		t.Skip("需要 ANSER_E2E=1")
	}

	root := t.TempDir()
	setupRepo(t, root) // 含 commit，才能用 worktree

	svc := NewCrewService()
	svc.repoRoot = root

	runID, err := svc.Start(StartRequest{
		Goal:        "两个节点各写一个文件，然后合并",
		Model:       testModel(),
		MaxParallel: 2,
		Tasks: []StartTask{
			{
				Name:     "写甲",
				Role:     "implementer",
				Prompt:   "创建 alpha.txt，内容写一行 alpha。只做这一件事。",
				Produces: []string{"alpha.txt"},
				Writes:   []string{"alpha.txt"},
				NoVerify: true,
			},
			{
				Name:     "写乙",
				Role:     "implementer",
				Prompt:   "创建 beta.txt，内容写一行 beta。只做这一件事。",
				Produces: []string{"beta.txt"},
				Writes:   []string{"beta.txt"},
				NoVerify: true,
			},
			{
				Name:      "整合",
				Role:      "integrator",
				DependsOn: []string{"写甲", "写乙"},
			},
		},
	})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}

	tree := waitForRun(t, svc, runID, 10*time.Minute)

	for _, c := range tree.Children {
		t.Logf("节点 %s: status=%s branch=%s commit=%s err=%s",
			c.Name, c.Status, c.Branch, truncate(c.Commit, 8), truncate(c.Error, 160))
		if c.Status != "done" {
			t.Errorf("节点 %s 应该是 done，实际 %s", c.Name, c.Status)
		}
	}

	// 上游节点应该有分支和提交号
	for _, c := range tree.Children {
		if c.Name == "整合" {
			continue
		}
		if c.Branch == "" {
			t.Errorf("节点 %s 没有记录分支 —— 提交可能没发生", c.Name)
		}
		if c.Commit == "" {
			t.Errorf("节点 %s 没有提交号", c.Name)
		}
	}

	// 合并结果必须在合并分支上，但**不该**在用户的工作区里 ——
	// 那是「接受」之后的事。这个区分是 M2.5 的核心。
	target := "anser/" + runID + "/merged"
	for _, f := range []string{"alpha.txt", "beta.txt"} {
		if _, err := gitOutput(root, "cat-file", "-e", target+":"+f); err != nil {
			t.Errorf("合并分支上缺少 %s: %v", f, err)
		}
		if _, err := os.Stat(filepath.Join(root, f)); err == nil {
			t.Errorf("%s 出现在用户工作区里 —— 合并不该动用户的分支", f)
		}
	}

	// 目标分支存在
	if out, err := gitOutput(root, "branch", "--list", target); err != nil || !strings.Contains(out, "merged") {
		t.Errorf("目标分支不存在: %v %s", err, out)
	}
}

// TestIntegratorConflictNeedsReview 验证冲突时整合节点是 needs_review。
//
// 这是 M2.4 最关键的一条：两个节点改同一个文件，合并必然冲突。
// 状态必须是 needs_review 而不是 failed —— 改动都在，只差一个决定。
func TestIntegratorConflictNeedsReview(t *testing.T) {
	if os.Getenv("ANSER_E2E") != "1" {
		t.Skip("需要 ANSER_E2E=1")
	}

	root := t.TempDir()
	setupRepo(t, root)

	svc := NewCrewService()
	svc.repoRoot = root

	// 两个节点都写 shared.txt，内容不同。
	//
	// 注意 Writes 相同会让调度器串行化它们（写集冲突），
	// 但那是执行期的事；合并期的冲突仍然会发生，
	// 因为两条分支各自基于同一个基线。
	runID, err := svc.Start(StartRequest{
		Goal:  "两个节点改同一个文件",
		Model: testModel(),
		Tasks: []StartTask{
			{
				Name:     "甲",
				Role:     "implementer",
				Prompt:   "创建 shared.txt，内容只写一行：AAA。不要写别的。",
				Produces: []string{"shared.txt"},
				Writes:   []string{"shared.txt"},
				NoVerify: true,
			},
			{
				Name:     "乙",
				Role:     "implementer",
				Prompt:   "创建 shared.txt，内容只写一行：BBB。不要写别的。",
				Produces: []string{"shared.txt"},
				Writes:   []string{"shared.txt"},
				NoVerify: true,
			},
			{
				Name:      "整合",
				Role:      "integrator",
				DependsOn: []string{"甲", "乙"},
			},
		},
	})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}

	tree := waitForRun(t, svc, runID, 12*time.Minute)

	for _, c := range tree.Children {
		t.Logf("节点 %s: status=%s err=%s", c.Name, c.Status, truncate(c.Error, 200))
	}

	// 找到整合节点
	var integ *CrewAgent
	for i := range tree.Children {
		if tree.Children[i].Name == "整合" {
			integ = &tree.Children[i]
			break
		}
	}
	if integ == nil {
		t.Fatal("找不到整合节点")
	}

	if integ.Status != "needs_review" {
		t.Errorf("冲突时整合节点应该是 needs_review，实际 %s（错误: %s）",
			integ.Status, truncate(integ.Error, 300))
	}
	if integ.Error == "" {
		t.Error("needs_review 应该说明冲突在哪些文件")
	}

	// 主控应该是 waiting（需要人处理），不是 failed
	if tree.Status != "waiting" {
		t.Errorf("冲突时主控应该是 waiting，实际 %s", tree.Status)
	}

	// 不需要清理：合并工作区会被自动删掉，主仓库从未进入冲突态。
}

// TestIntegratorSkipsWhenUpstreamFailed 验证上游失败时整合节点跳过。
//
// 上游没有分支可合，整合节点不该「成功」—— 那会让人以为
// 合并做过了，而实际上什么都没有。
func TestIntegratorSkipsWhenUpstreamFailed(t *testing.T) {
	if os.Getenv("ANSER_E2E") != "1" {
		t.Skip("需要 ANSER_E2E=1")
	}

	root := t.TempDir()
	setupRepo(t, root)

	svc := NewCrewService()
	svc.repoRoot = root

	runID, err := svc.Start(StartRequest{
		Goal:  "上游失败，整合应该跳过",
		Model: testModel(),
		Tasks: []StartTask{
			{
				Name: "会失败",
				Role: "implementer",
				Prompt: "写一句话。",
				Produces: []string{"never.md"},
				Writes:   []string{"never.md"},
				Verify: Verify{
					Commands: []string{"exit 1"},
				},
			},
			{
				Name:      "整合",
				Role:      "integrator",
				DependsOn: []string{"会失败"},
			},
		},
	})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}

	tree := waitForRun(t, svc, runID, 10*time.Minute)

	for _, c := range tree.Children {
		t.Logf("节点 %s: status=%s", c.Name, c.Status)
		switch c.Name {
		case "会失败":
			if c.Status != "failed" {
				t.Errorf("上游应该 failed，实际 %s", c.Status)
			}
		case "整合":
			if c.Status != "skipped" {
				t.Errorf("整合应该被跳过（没有分支可合），实际 %s", c.Status)
			}
		}
	}
}
