package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestAcceptAfterRun 验证完整链路：跑 crew → 合并 → 接受。
//
// 单独测 AcceptRun 只能证明「给定一个合并分支，接受能工作」。
// 这里要证明的是：crew 真的产出了那个分支，而且接受之后
// 用户的分支上真的有 agent 写的文件。
func TestAcceptAfterRun(t *testing.T) {
	if os.Getenv("ANSER_E2E") != "1" {
		t.Skip("需要 ANSER_E2E=1")
	}

	root := t.TempDir()
	setupRepo(t, root)

	svc := NewCrewService()
	svc.repoRoot = root

	runID, err := svc.Start(StartRequest{
		Goal:  "写一个文件然后合并",
		Model: testModel(),
		Tasks: []StartTask{
			{
				Name:     "写文件",
				Role:     "implementer",
				Prompt:   "创建 result.txt，内容只写一行：done。只做这一件事。",
				Produces: []string{"result.txt"},
				Writes:   []string{"result.txt"},
				NoVerify: true,
			},
			{
				Name:      "整合",
				Role:      "integrator",
				DependsOn: []string{"写文件"},
			},
		},
	})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}

	tree := waitForRun(t, svc, runID, 10*time.Minute)
	for _, c := range tree.Children {
		t.Logf("节点 %s: status=%s branch=%s", c.Name, c.Status, c.Branch)
	}

	if tree.Status != "done" {
		t.Fatalf("运行应该成功，实际 %s", tree.Status)
	}
	if !tree.Acceptable {
		t.Fatal("合并完成后应该可接受")
	}

	// 接受之前，用户分支上不该有 result.txt
	if _, err := os.Stat(filepath.Join(root, "result.txt")); err == nil {
		t.Fatal("接受之前不该有 result.txt —— 那说明合并动了用户分支")
	}

	msg, err := svc.Accept(runID)
	if err != nil {
		t.Fatalf("接受失败: %v", err)
	}
	t.Logf("接受结果: %s", msg)

	// 接受之后必须有
	body, err := os.ReadFile(filepath.Join(root, "result.txt"))
	if err != nil {
		t.Fatalf("接受后缺少 result.txt: %v", err)
	}
	if !strings.Contains(strings.ToLower(string(body)), "done") {
		t.Errorf("result.txt 内容不对: %q", string(body))
	}

	// 快照上应该标为已接受
	after := svc.Snapshot(runID)
	if !after.Accepted {
		t.Error("接受后快照应该标记 Accepted")
	}
	if after.Acceptable {
		t.Error("接受后不该还是 Acceptable")
	}

	// 重复接受要报错，而不是再做一次空合并
	if _, err := svc.Accept(runID); err == nil {
		t.Error("重复接受应该报错")
	}
}

// TestAcceptRejectsDirtyAfterRun 验证跑完后工作区脏则拒绝接受。
//
// 这是真实场景：用户看完 crew 的结果，一边审查一边改了别的东西，
// 然后点接受。这时必须拒绝，否则他的改动会和 crew 的混在一起。
func TestAcceptRejectsDirtyAfterRun(t *testing.T) {
	if os.Getenv("ANSER_E2E") != "1" {
		t.Skip("需要 ANSER_E2E=1")
	}

	root := t.TempDir()
	setupRepo(t, root)

	svc := NewCrewService()
	svc.repoRoot = root

	runID, err := svc.Start(StartRequest{
		Goal:  "写文件然后被拒绝接受",
		Model: testModel(),
		Tasks: []StartTask{
			{
				Name:     "写文件",
				Role:     "implementer",
				Prompt:   "创建 result2.txt，内容写一行 done。只做这一件事。",
				Produces: []string{"result2.txt"},
				Writes:   []string{"result2.txt"},
				NoVerify: true,
			},
			{
				Name:      "整合",
				Role:      "integrator",
				DependsOn: []string{"写文件"},
			},
		},
	})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}

	tree := waitForRun(t, svc, runID, 10*time.Minute)
	if !tree.Acceptable {
		t.Fatalf("应该可接受，实际 status=%s", tree.Status)
	}

	// 用户改了已跟踪文件
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# 我改的\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	before := headSHA(t, root)

	if _, err := svc.Accept(runID); err == nil {
		t.Fatal("工作区脏时应该拒绝接受")
	}

	// 什么都没变
	if after := headSHA(t, root); after != before {
		t.Error("拒绝时不该改动 HEAD")
	}
	if _, err := os.Stat(filepath.Join(root, "result2.txt")); err == nil {
		t.Error("拒绝时不该把 result2.txt 加进来")
	}
	body, _ := os.ReadFile(filepath.Join(root, "README.md"))
	if string(body) != "# 我改的\n" {
		t.Error("拒绝时不该碰用户的改动")
	}

	// 快照仍然可接受（用户处理完工作区后还能接受）
	if !svc.Snapshot(runID).Acceptable {
		t.Error("被拒绝之后应该仍然可接受")
	}
}
