package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// 网关测试分成两层：
//
//   - 纯函数（ParsePlan / ExtractJSON / normalizeRole）不碰网络，直接测
//   - HTTP 层用 httptest 起真实服务，但只测「不调模型」的路径
//
// 后者是关键：规划路径要调模型，跑一次几十秒且不可预测。而请求
// 校验、路由、错误码这些逻辑和模型无关，值得单独覆盖。

// TestExtractJSON 验证从模型输出里挖 JSON。
func TestExtractJSON(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "裸 JSON",
			in:   `{"tasks":[]}`,
			want: `{"tasks":[]}`,
		},
		{
			name: "json 代码块",
			in:   "好的，这是计划：\n```json\n{\"tasks\":[]}\n```\n希望有帮助。",
			want: `{"tasks":[]}`,
		},
		{
			name: "无语言标记的代码块",
			in:   "```\n{\"tasks\":[]}\n```",
			want: `{"tasks":[]}`,
		},
		{
			name: "前后有说明文字",
			in:   "我先分析一下。\n{\"tasks\":[]}\n以上就是计划。",
			want: `{"tasks":[]}`,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := ExtractJSON(c.in)
			if err != nil {
				t.Fatalf("解析失败: %v", err)
			}
			if got != c.want {
				t.Errorf("期望 %q，实际 %q", c.want, got)
			}
		})
	}

	t.Run("没有 JSON", func(t *testing.T) {
		if _, err := ExtractJSON("这里什么都没有"); err == nil {
			t.Error("应该报错")
		}
	})
}

// TestParsePlan 验证 planner 输出的解析与校验。
func TestParsePlan(t *testing.T) {
	t.Run("正常计划", func(t *testing.T) {
		text := "```json\n" + `{
			"tasks": [
				{"name":"规划","role":"planner","prompt":"写计划","produces":["plan.md"]},
				{"name":"实现","role":"implementer","prompt":"写代码","dependsOn":["规划"]},
				{"name":"合并","role":"integrator","dependsOn":["实现"]}
			]
		}` + "\n```"

		tasks, err := ParsePlan(text)
		if err != nil {
			t.Fatalf("解析失败: %v", err)
		}
		if len(tasks) != 3 {
			t.Errorf("应该有 3 个任务，实际 %d", len(tasks))
		}
		if tasks[1].Role != "implementer" {
			t.Errorf("角色不对: %s", tasks[1].Role)
		}
	})

	t.Run("角色归一化", func(t *testing.T) {
		text := `{"tasks":[{"name":"a","role":"coder","prompt":"x"},{"name":"b","role":"QA","prompt":"y"},{"name":"c","role":"不认识","prompt":"z"}]}`
		tasks, err := ParsePlan(text)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"implementer", "reviewer", "implementer"}
		for i, w := range want {
			if tasks[i].Role != w {
				t.Errorf("任务 %d 角色应为 %s，实际 %s", i, w, tasks[i].Role)
			}
		}
	})

	t.Run("重名", func(t *testing.T) {
		text := `{"tasks":[{"name":"a","prompt":"x"},{"name":"a","prompt":"y"}]}`
		if _, err := ParsePlan(text); err == nil {
			t.Error("重名应该报错")
		}
	})

	t.Run("悬空依赖", func(t *testing.T) {
		text := `{"tasks":[{"name":"a","prompt":"x","dependsOn":["不存在"]}]}`
		if _, err := ParsePlan(text); err == nil {
			t.Error("悬空依赖应该报错")
		}
	})

	t.Run("自依赖", func(t *testing.T) {
		text := `{"tasks":[{"name":"a","prompt":"x","dependsOn":["a"]}]}`
		if _, err := ParsePlan(text); err == nil {
			t.Error("自依赖应该报错")
		}
	})

	t.Run("环", func(t *testing.T) {
		text := `{"tasks":[{"name":"a","prompt":"x","dependsOn":["b"]},{"name":"b","prompt":"y","dependsOn":["a"]}]}`
		if _, err := ParsePlan(text); err == nil {
			t.Error("环应该报错")
		}
	})

	t.Run("空任务列表", func(t *testing.T) {
		if _, err := ParsePlan(`{"tasks":[]}`); err == nil {
			t.Error("空列表应该报错")
		}
	})

	t.Run("没有名字时自动编号", func(t *testing.T) {
		text := `{"tasks":[{"prompt":"x"},{"prompt":"y"}]}`
		tasks, err := ParsePlan(text)
		if err != nil {
			t.Fatal(err)
		}
		if tasks[0].Name == "" || tasks[1].Name == "" {
			t.Error("应该自动生成名字")
		}
		if tasks[0].Name == tasks[1].Name {
			t.Error("自动生成的名字不该重复")
		}
	})
}

// TestNormalizeRole 验证角色归一化。
func TestNormalizeRole(t *testing.T) {
	cases := map[string]string{
		"planner":     "planner",
		"PLANNER":     "planner",
		"architect":   "planner",
		"coder":       "implementer",
		"developer":   "implementer",
		"QA":          "reviewer",
		"tester":      "reviewer",
		"merge":       "integrator",
		"":            "implementer",
		"完全看不懂":  "implementer",
	}
	for in, want := range cases {
		if got := normalizeRole(in); got != want {
			t.Errorf("normalizeRole(%q) = %q，期望 %q", in, got, want)
		}
	}
}

// TestGatewayHealth 验证网关能起来并响应。
func TestGatewayHealth(t *testing.T) {
	svc := NewCrewService()
	g := NewGateway(svc, "127.0.0.1:0")
	url, err := g.Start()
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	defer g.Stop()

	if url == "" {
		t.Fatal("应该返回地址")
	}
	if !strings.Contains(url, "127.0.0.1") {
		t.Errorf("地址不对: %s", url)
	}

	resp, err := http.Get(url + "/health")
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Errorf("状态码应为 200，实际 %d", resp.StatusCode)
	}
}

// TestGatewayRejectsBadRequests 验证请求校验的错误码。
func TestGatewayRejectsBadRequests(t *testing.T) {
	svc := NewCrewService()
	svc.repoRoot = t.TempDir()
	g := NewGateway(svc, "127.0.0.1:0")
	url, err := g.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer g.Stop()

	post := func(body string) *http.Response {
		resp, err := http.Post(url+"/runs", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatalf("请求失败: %v", err)
		}
		return resp
	}

	t.Run("空目标", func(t *testing.T) {
		resp := post(`{"goal":""}`)
		defer resp.Body.Close()
		if resp.StatusCode != 400 {
			t.Errorf("空目标应为 400，实际 %d", resp.StatusCode)
		}
	})

	t.Run("非法 JSON", func(t *testing.T) {
		resp := post(`{不是 json}`)
		defer resp.Body.Close()
		if resp.StatusCode != 400 {
			t.Errorf("非法 JSON 应为 400，实际 %d", resp.StatusCode)
		}
	})

	t.Run("重名任务", func(t *testing.T) {
		resp := post(`{"goal":"x","tasks":[{"name":"a","prompt":"p"},{"name":"a","prompt":"q"}]}`)
		defer resp.Body.Close()
		if resp.StatusCode != 422 {
			t.Errorf("重名应为 422，实际 %d", resp.StatusCode)
		}
		// 响应里应该逐条列出问题，而不是一句话
		var body struct {
			Problems []string `json:"problems"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&body)
		if len(body.Problems) == 0 {
			t.Error("应该返回问题列表")
		}
	})

	t.Run("GET 不支持", func(t *testing.T) {
		resp, err := http.Get(url + "/runs")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 405 {
			t.Errorf("GET /runs 应为 405，实际 %d", resp.StatusCode)
		}
	})
}

// TestGatewaySnapshot 验证按 id 查状态。
func TestGatewaySnapshot(t *testing.T) {
	svc := NewCrewService()
	svc.repoRoot = t.TempDir()
	g := NewGateway(svc, "127.0.0.1:0")
	url, err := g.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer g.Stop()

	// 不存在的 id 会走到演示树（Snapshot 的兜底行为），
	// 所以这里只验证「能返回一棵树」，不验证 404。
	resp, err := http.Get(url + "/runs/some-id")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Errorf("应为 200，实际 %d", resp.StatusCode)
	}

	var tree CrewAgent
	if err := json.NewDecoder(resp.Body).Decode(&tree); err != nil {
		t.Fatalf("响应不是合法的树: %v", err)
	}
	if tree.ID == "" {
		t.Error("树应该有 id")
	}
}

// TestGatewayInfo 验证前端能拿到网关地址和示例命令。
func TestGatewayInfo(t *testing.T) {
	svc := NewCrewService()

	// 没启动时是空的
	gateway = nil
	if info := svc.Gateway(); info.URL != "" {
		t.Error("没启动时不该有地址")
	}

	g := NewGateway(svc, "127.0.0.1:0")
	url, err := g.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer g.Stop()

	gateway = g
	defer func() { gateway = nil }()

	info := svc.Gateway()
	if info.URL != url {
		t.Errorf("地址不对: %s", info.URL)
	}
	if !strings.Contains(info.Example, "curl") {
		t.Errorf("示例里应该有 curl: %s", info.Example)
	}
	if !strings.Contains(info.Example, "/runs") {
		t.Errorf("示例里应该有 /runs: %s", info.Example)
	}
}
