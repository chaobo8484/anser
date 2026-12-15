package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// testModel 是端到端测试用的模型。
//
// 首选免费模型（不花钱），但它有额度上限 —— 耗尽时所有端到端
// 测试都会以 provider.free-limit 失败，那是额度问题不是代码问题。
// 可以用 ANSER_TEST_MODEL 环境变量覆盖，走一个有额度的模型。
//
// 换模型时注意：crew 的断言不依赖模型的具体能力（只检查状态流转、
// 产物存在、上下文比值），所以换成更强的模型不会让测试变宽松。
const freeModel = "opencode/deepseek-v4.1-flash-free"

// testModel 返回这次该用哪个模型。
//
// 单独抽一个函数而不是直接读常量，是为了让「用哪个模型」成为
// 一次明确的决定，而不是散落在各测试里。
func testModel() string {
	if m := os.Getenv("ANSER_TEST_MODEL"); m != "" {
		return m
	}
	return freeModel
}

func TestHandoffContract(t *testing.T) {
	if os.Getenv("ANSER_E2E") != "1" {
		t.Skip("需要 ANSER_E2E=1")
	}

	root := t.TempDir()
	svc := NewCrewService()
	svc.repoRoot = root

	runID, err := svc.Start(StartRequest{
		Goal:  "验证交接契约",
		Model: testModel(),
		Tasks: []StartTask{
			{
				Name: "规划员",
				Role: "planner",
				Prompt: "分析这个需求并写一份实施计划：给一个 Go 项目添加 /health 健康检查端点。\n" +
					"计划要包含：需要改哪些文件、每一步做什么、如何验证。控制在 30 行以内。",
				Produces: []string{"artifacts/plan.md"},
			},
			{
				Name:  "实现员",
				Role:  "implementer",
				Needs: []string{"artifacts/plan.md"},
				Prompt: "根据计划实现它。写一个最小的、能通过 go build 的 Go 文件。\n" +
					"不要创建 go.mod，单文件能编译即可。",
				// 关键：产出真正的源码文件，而不是把代码贴进 markdown。
				// 早期版本只声明 impl.md，结果 agent 把整份代码写进了
				// 文档里，真正的 .go 文件反而不存在。
				//
				// 路径带 artifacts/ 前缀：源码也是这次运行的产物，
				// 和文档放在一起，不会散落在运行目录根部。
				Produces:  []string{"artifacts/main.go"},
				Notes:     []string{"artifacts/impl.md"},
				DependsOn: []string{"规划员"},
			},
		},
	})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	t.Logf("run id: %s", runID)

	// 等运行结束
	final := waitForRun(t, svc, runID, 6*time.Minute)

	for _, c := range final.Children {
		t.Logf("节点 %s: status=%s cost=%.6f ctx=%.3f input≈%d",
			c.Name, c.Status, c.Cost, c.Context, int(c.Context*float64(c.ContextLimit)))
		if c.Status != "done" {
			t.Errorf("节点 %s 失败: %s", c.Name, c.Error)
		}
	}

	if len(final.Children) != 2 {
		t.Fatalf("应该有 2 个节点，实际 %d", len(final.Children))
	}

	planner := final.Children[0]
	implementer := final.Children[1]

	// 核心断言：下游的上下文不该超过上游太多。
	//
	// 如果下游把上游的 transcript 全继承下来，它的 input token
	// 会明显大于上游。契约模式下两者应该接近 —— 都是「任务 + 一份计划」。
	plannerCtx := planner.Context * float64(planner.ContextLimit)
	implCtx := implementer.Context * float64(implementer.ContextLimit)
	t.Logf("规划员上下文 %.0f，实现员上下文 %.0f，比值 %.2f",
		plannerCtx, implCtx, implCtx/plannerCtx)

	if plannerCtx > 0 && implCtx > plannerCtx*2.5 {
		t.Errorf("实现员的上下文是规划员的 %.1f 倍，契约没有生效（应该接近 1 倍）",
			implCtx/plannerCtx)
	}

	// 产物必须存在
	planPath := filepath.Join(root, ".anser", "runs", runID, "artifacts", "plan.md")
	body, err := os.ReadFile(planPath)
	if err != nil {
		t.Fatalf("plan.md 没有产出: %v", err)
	}
	t.Logf("=== plan.md（%d 字节）===\n%s", len(body), string(body))

	if len(body) < 50 {
		t.Errorf("plan.md 太短，可能没真正写: %d 字节", len(body))
	}

	// 下游产物：真正的源码文件必须存在，而且是可编译的 Go 代码。
	//
	// 这是 M1 修掉的一个真实缺陷：早期只让节点产出 impl.md，
	// agent 就把整份代码贴进了 markdown，真正的 .go 文件反而不存在。
	// 现在 Produces 声明 main.go，产物必须是源码本身。
	mainPath := filepath.Join(root, ".anser", "runs", runID, "artifacts", "main.go")
	mainBody, err := os.ReadFile(mainPath)
	if err != nil {
		t.Fatalf("main.go 没有产出: %v", err)
	}
	t.Logf("=== main.go（%d 字节）===\n%s", len(mainBody), string(mainBody))

	if !strings.Contains(string(mainBody), "package ") {
		t.Error("main.go 里没有 package 声明，可能不是有效的 Go 源码")
	}
	// 源码不该被包在 markdown 代码块里 —— 那是「贴代码」的痕迹。
	if strings.Contains(string(mainBody), "```") {
		t.Error("main.go 里出现了 markdown 代码块标记，agent 把代码贴成了文档")
	}

	// 说明文档是附加的，不该包含完整代码。
	implPath := filepath.Join(root, ".anser", "runs", runID, "artifacts", "impl.md")
	if implBody, err := os.ReadFile(implPath); err == nil {
		t.Logf("=== impl.md（%d 字节）===\n%s", len(implBody), truncateStr(string(implBody), 600))
		// 说明文档不该比源码还长得多。
		if len(implBody) > len(mainBody)*3 {
			t.Errorf("impl.md（%d 字节）远大于 main.go（%d 字节），说明文档可能又贴了代码",
				len(implBody), len(mainBody))
		}
	}

	// 工作区里应该也有真实文件（代码或说明），而不只是 artifacts 目录。
	for _, ws := range listWorkspaces(root, runID) {
		t.Logf("=== 工作区 %s ===", filepath.Base(ws))
		_ = filepath.Walk(ws, func(p string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() {
				return nil
			}
			rel, _ := filepath.Rel(ws, p)
			t.Logf("  %s (%d 字节)", rel, info.Size())
			return nil
		})
	}

	// 索引里应该记着谁产出了什么
	store, err := NewArtifactStore(filepath.Join(root, ".anser", "runs", runID))
	if err != nil {
		t.Fatalf("读取产物索引失败: %v", err)
	}
	idx := store.Index()
	t.Logf("产物索引: %+v", idx)
	if len(idx) == 0 {
		t.Error("产物索引为空")
	}
	foundPlan := false
	for _, a := range idx {
		if a.Path == "artifacts/plan.md" && a.By != "" {
			foundPlan = true
		}
	}
	if !foundPlan {
		t.Error("plan.md 没有记录产出者")
	}
}

// TestHandoffMissingInput 验证缺输入时直接失败，而不是让下游猜。
func TestHandoffMissingInput(t *testing.T) {
	root := t.TempDir()
	store, err := NewArtifactStore(root)
	if err != nil {
		t.Fatal(err)
	}

	spec := NodeSpec{
		ID:     "n1",
		Prompt: "做点什么",
		Needs:  []string{"artifacts/nonexistent.md"},
	}
	_, err = BuildPrompt(spec, store)
	if err == nil {
		t.Fatal("缺输入时应该返回错误")
	}
	if !strings.Contains(err.Error(), "nonexistent.md") {
		t.Errorf("错误信息应该指出缺哪个文件，实际: %v", err)
	}
}

// TestBuildPromptStructure 验证 prompt 的三段结构。
func TestBuildPromptStructure(t *testing.T) {
	root := t.TempDir()
	store, err := NewArtifactStore(root)
	if err != nil {
		t.Fatal(err)
	}
	// 先放一份产物
	if err := os.WriteFile(filepath.Join(root, "artifacts", "plan.md"), []byte("# 计划\n\n第一步\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	spec := NodeSpec{
		ID:       "n1",
		Prompt:   "实现计划",
		Needs:    []string{"artifacts/plan.md"},
		Produces: []string{"artifacts/impl.md"},
	}
	got, err := BuildPrompt(spec, store)
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"# 任务", "# 输入", "# 交付", "artifacts/plan.md", "第一步", "artifacts/impl.md"} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt 里缺少 %q\n---\n%s", want, got)
		}
	}
	t.Logf("组装出的 prompt:\n%s", got)
}

// waitForRun 轮询到运行结束。
//
// 判据是「主控不再是 active」而不是「所有子节点都了结」：
// 主控的状态由执行器在 defer 里设置，它变成非 active 就说明
// 调度循环已经退出了。用子节点判断会漏掉「上游失败导致下游
// 永远 pending」的情况，那种时候要白等到超时。
func waitForRun(t *testing.T, svc *CrewService, runID string, timeout time.Duration) CrewAgent {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last CrewAgent
	for time.Now().Before(deadline) {
		last = svc.Snapshot(runID)
		// 主控进入终态即认为整轮结束。
		if last.Status != "active" {
			return last
		}
		time.Sleep(time.Second)
	}
	return last
}

func truncateStr(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// similarity 粗略估算两段文本的重复程度：用行集合的 Jaccard 相似度。
//
// 不用编辑距离：这里只需要判断「下游是不是把上游抄了一遍」，
// 行级别的重合度足够，而且对长度差异不敏感。
func similarity(a, b string) float64 {
	linesOf := func(s string) map[string]bool {
		m := map[string]bool{}
		for _, ln := range strings.Split(s, "\n") {
			ln = strings.TrimSpace(ln)
			// 太短的行（空行、单个符号）不参与比较，否则会把相似度抬高。
			if len([]rune(ln)) < 8 {
				continue
			}
			m[ln] = true
		}
		return m
	}
	A, B := linesOf(a), linesOf(b)
	if len(A) == 0 || len(B) == 0 {
		return 0
	}
	inter := 0
	for ln := range A {
		if B[ln] {
			inter++
		}
	}
	union := len(A) + len(B) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

// listWorkspaces 列出一次运行的所有节点工作区。
func listWorkspaces(root, runID string) []string {
	base := filepath.Join(root, ".anser", "runs", runID, "ws")
	entries, err := os.ReadDir(base)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, filepath.Join(base, e.Name()))
		}
	}
	return out
}
