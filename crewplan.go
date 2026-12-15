package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// 任务图的两种来源。
//
// 调用方可以给出完整任务列表（可控、可复现），也可以只给目标让
// planner 拆解（体验好，但依赖模型输出格式）。两条路径最终都产出
// 同一个 []StartTask，执行器不需要知道图是谁画的。

// RunRequest 是网关接受的请求体。
//
// 和 StartRequest 分开而不是复用：StartRequest 是内部结构，
// 字段会随执行器演进；这是对外契约，改动要谨慎。
type RunRequest struct {
	// Goal 是这次要完成的事，一句话。
	Goal string `json:"goal"`
	// Tasks 是可选的完整任务列表。给了就不调 planner。
	Tasks []RunTask `json:"tasks,omitempty"`
	// Model 是默认模型，空则用 agent 默认值。
	Model string `json:"model,omitempty"`
	// MaxParallel 是并行度，0 表示串行。
	MaxParallel int `json:"maxParallel,omitempty"`
	// Dir 是工作目录，空则用服务当前目录。
	Dir string `json:"dir,omitempty"`
}

// RunTask 是请求里的一个任务。
type RunTask struct {
	Name      string   `json:"name"`
	Role      string   `json:"role,omitempty"`
	Prompt    string   `json:"prompt"`
	Produces  []string `json:"produces,omitempty"`
	Notes     []string `json:"notes,omitempty"`
	Needs     []string `json:"needs,omitempty"`
	Writes    []string `json:"writes,omitempty"`
	DependsOn []string `json:"dependsOn,omitempty"`
	// NoVerify 关掉这个节点的验证闸门。
	NoVerify bool `json:"noVerify,omitempty"`
	// Verify 是显式验证命令，空则按项目类型推断。
	Verify []string `json:"verify,omitempty"`
}

// ToStartRequest 把网关请求转成执行器的请求。
func (r RunRequest) ToStartRequest() StartRequest {
	req := StartRequest{
		Goal:        r.Goal,
		Model:       r.Model,
		MaxParallel: r.MaxParallel,
	}
	for _, t := range r.Tasks {
		role := t.Role
		if role == "" {
			role = "implementer"
		}
		req.Tasks = append(req.Tasks, StartTask{
			Name:      t.Name,
			Role:      role,
			Prompt:    t.Prompt,
			Produces:  t.Produces,
			Notes:     t.Notes,
			Needs:     t.Needs,
			Writes:    t.Writes,
			DependsOn: t.DependsOn,
			NoVerify:  t.NoVerify,
			Verify:    Verify{Commands: t.Verify},
		})
	}
	return req
}

// 角色白名单。写错角色名会让节点用一个意外的模型档位，
// 而那在运行中很难察觉 —— 所以在解析阶段就归一化。
var validRoles = map[string]bool{
	"planner":     true,
	"implementer": true,
	"reviewer":    true,
	"integrator":  true,
}

// normalizeRole 把角色名归一到白名单里的一个。
//
// 认不出时退化成 implementer 而不是报错：调用方写 "coder"、
// "developer" 这类近义词是很自然的事，为此让整次运行失败不值得。
func normalizeRole(role string) string {
	r := strings.ToLower(strings.TrimSpace(role))
	if validRoles[r] {
		return r
	}
	switch r {
	case "plan", "architect", "designer":
		return "planner"
	case "code", "coder", "dev", "developer", "engineer":
		return "implementer"
	case "review", "tester", "qa":
		return "reviewer"
	case "merge", "merger", "integrate":
		return "integrator"
	}
	return "implementer"
}

// planPrompt 让 planner 输出一份机器可读的任务图。
//
// 要求 JSON 而不是 Markdown 表格：表格需要解析器，而解析器一旦
// 遇到模型的自由发挥就会失败。JSON 至少有个明确的语法边界，
// 而且可以用 ExtractJSON 从包裹它的说明文字里挖出来。
func planPrompt(goal string) string {
	var b strings.Builder
	b.WriteString("把下面这个目标拆成若干可独立执行的子任务。\n\n")
	b.WriteString("## 目标\n\n")
	b.WriteString(goal)
	b.WriteString("\n\n## 输出格式\n\n")
	b.WriteString("只输出一个 JSON 对象，不要写别的说明文字：\n\n")
	b.WriteString("```json\n")
	b.WriteString(`{
  "tasks": [
    {
      "name": "任务名（短，唯一）",
      "role": "planner | implementer | reviewer | integrator",
      "prompt": "这个任务要做什么，自足、不依赖别的任务的对话",
      "produces": ["产出的文件路径"],
      "writes": ["会改动的路径"],
      "dependsOn": ["依赖的任务名"]
    }
  ]
}
`)
	b.WriteString("```\n\n")
	b.WriteString("## 规则\n\n")
	b.WriteString("1. 每个任务的 prompt 必须自足 —— 它看不到别的任务的对话。\n")
	b.WriteString("2. dependsOn 用任务名，只能引用列表里已有的任务。\n")
	b.WriteString("3. 能并行的任务不要互相依赖。\n")
	b.WriteString("4. produces 和 writes 用相对路径。\n")
	b.WriteString("5. 如果一个任务要合并别的任务的结果，把它的 role 写成 integrator，")
	b.WriteString("并把被合并的任务列进 dependsOn。\n")
	b.WriteString("6. 任务数量控制在 2-6 个。\n")
	return b.String()
}

// jsonObjectPattern 找一个 JSON 对象。
//
// 用非贪婪匹配最外层的 `{...}`：模型常把 JSON 包在 ```json 块里，
// 也可能前后加一句「好的，这是计划」。这个正则能挖出对象本身。
// 不追求严格正确 —— 解析失败会在下一步暴露，而那时错误信息
// 比正则更难懂，所以这里宁可宽松。
var jsonObjectPattern = regexp.MustCompile(`(?s)\{.*\}`)

// ExtractJSON 从一段文本里挖出 JSON 对象。
func ExtractJSON(s string) (string, error) {
	// 先试 ```json 代码块。
	if i := strings.Index(s, "```json"); i >= 0 {
		rest := s[i+len("```json"):]
		if j := strings.Index(rest, "```"); j >= 0 {
			body := strings.TrimSpace(rest[:j])
			if strings.HasPrefix(body, "{") {
				return body, nil
			}
		}
	}
	// 再试裸的 ``` 块。
	if i := strings.Index(s, "```"); i >= 0 {
		rest := s[i+3:]
		if j := strings.Index(rest, "```"); j >= 0 {
			body := strings.TrimSpace(rest[:j])
			if strings.HasPrefix(body, "{") {
				return body, nil
			}
		}
	}
	// 最后从整段文本里找。
	if m := jsonObjectPattern.FindString(s); m != "" {
		return m, nil
	}
	return "", fmt.Errorf("找不到 JSON 对象")
}

// planResult 是 planner 输出的结构。
type planResult struct {
	Tasks []RunTask `json:"tasks"`
}

// ParsePlan 解析 planner 的输出。
//
// 校验比 ExtractJSON 严格：名字非空且唯一、依赖必须存在、
// 角色归一化。这些错误如果留到执行阶段，会在建图时以
// 「悬空依赖」之类的形式出现，而那时已经不知道该怪谁。
func ParsePlan(text string) ([]RunTask, error) {
	raw, err := ExtractJSON(text)
	if err != nil {
		return nil, fmt.Errorf("planner 输出里没有 JSON: %w", err)
	}

	var res planResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		return nil, fmt.Errorf("planner 输出的 JSON 无法解析: %w", err)
	}
	if len(res.Tasks) == 0 {
		return nil, fmt.Errorf("planner 没有产出任何任务")
	}

	// 名字唯一且非空。
	names := map[string]bool{}
	for i := range res.Tasks {
		t := &res.Tasks[i]
		t.Name = strings.TrimSpace(t.Name)
		if t.Name == "" {
			t.Name = fmt.Sprintf("任务 %d", i+1)
		}
		if names[t.Name] {
			return nil, fmt.Errorf("planner 产出了重名任务: %q", t.Name)
		}
		names[t.Name] = true
		t.Role = normalizeRole(t.Role)
	}

	// 依赖必须存在。
	for _, t := range res.Tasks {
		for _, dep := range t.DependsOn {
			if dep == t.Name {
				return nil, fmt.Errorf("任务 %q 依赖了自己", t.Name)
			}
			if !names[dep] {
				return nil, fmt.Errorf("任务 %q 依赖了不存在的任务 %q", t.Name, dep)
			}
		}
	}

	// 环检测：复用执行器的建图逻辑，保证两边判断一致。
	ids := make([]string, len(res.Tasks))
	for i := range res.Tasks {
		ids[i] = fmt.Sprintf("t%d", i)
	}
	tasks := make([]StartTask, len(res.Tasks))
	for i, t := range res.Tasks {
		tasks[i] = StartTask{Name: t.Name, DependsOn: t.DependsOn}
	}
	if _, err := NewTaskGraph(tasks, ids); err != nil {
		return nil, fmt.Errorf("planner 产出的任务图不合法: %w", err)
	}

	return res.Tasks, nil
}
