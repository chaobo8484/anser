package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// Two sources for the task graph.
//
// Callers can provide a complete task list (controllable, reproducible), or just a
// goal and let the planner decompose it (nice experience, but depends on model output
// format). Both paths eventually produce the same []StartTask, so the executor doesn't
// need to know who drew the graph.

// RunRequest is the body accepted by the gateway.
//
// Kept separate from StartRequest instead of reused: StartRequest is an internal
// structure whose fields evolve with the executor; this is an external contract,
// so changes must be careful.
type RunRequest struct {
	// Goal is what this run should accomplish, in one sentence.
	Goal string `json:"goal"`
	// Tasks is an optional complete task list. If given, the planner is not called.
	Tasks []RunTask `json:"tasks,omitempty"`
	// Model is the default model; empty uses the agent default.
	Model string `json:"model,omitempty"`
	// MaxParallel is the parallelism; 0 means serial.
	MaxParallel int `json:"maxParallel,omitempty"`
	// Dir is the working directory; empty uses the service's current directory.
	Dir string `json:"dir,omitempty"`
	// Workflow, when non-empty, runs in deterministic workflow mode (ignores Tasks).
	Workflow *CrewWorkflow `json:"workflow,omitempty"`
}

// RunTask is one task in the request.
type RunTask struct {
	Name      string   `json:"name"`
	Role      string   `json:"role,omitempty"`
	Agent     string   `json:"agent,omitempty"`
	Model     string   `json:"model,omitempty"`
	Prompt    string   `json:"prompt"`
	Produces  []string `json:"produces,omitempty"`
	Notes     []string `json:"notes,omitempty"`
	Needs     []string `json:"needs,omitempty"`
	Writes    []string `json:"writes,omitempty"`
	DependsOn []string `json:"dependsOn,omitempty"`
	// NoVerify disables this node's verification gate.
	NoVerify bool `json:"noVerify,omitempty"`
	// Verify is an explicit verification command; empty infers from project type.
	Verify []string `json:"verify,omitempty"`
	// Retries is the automatic retry count after failure (max 5).
	Retries int `json:"retries,omitempty"`
}

// ToStartRequest converts the gateway request into the executor's request.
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
			Agent:     strings.TrimSpace(t.Agent),
			Model:     strings.TrimSpace(t.Model),
			Prompt:    t.Prompt,
			Produces:  t.Produces,
			Notes:     t.Notes,
			Needs:     t.Needs,
			Writes:    t.Writes,
			DependsOn: t.DependsOn,
			NoVerify:  t.NoVerify,
			Verify:    Verify{Commands: t.Verify},
			Retries:   t.Retries,
		})
	}
	return req
}

// Role allowlist. A typo in a role name would make a node use an unexpected model
// tier on the fly, which is hard to notice during a run — so normalize during parsing.
var validRoles = map[string]bool{
	"planner":     true,
	"implementer": true,
	"reviewer":    true,
	"integrator":  true,
}

// normalizeRole normalizes a role name into one from the allowlist.
//
// Unknown names fall back to implementer instead of erroring: callers naturally
// write synonyms like "coder" or "developer", and failing the whole run for that isn't worth it.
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

// planPrompt makes the planner output a machine-readable task graph.
//
// Require JSON rather than a Markdown table: tables need a parser, and a parser
// fails as soon as the model improvises. JSON at least has a clear grammar boundary,
// and ExtractJSON can dig it out of surrounding explanatory text.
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

// jsonObjectPattern finds a JSON object.
//
// Non-greedy match the outermost `{...}`: models often wrap JSON in ```json blocks
// and may add a sentence like "Sure, here's the plan" before or after. This regex
// digs out the object itself. It doesn't aim for strict correctness — parse failures
// surface in the next step, where error messages are clearer than regex ones, so
// being lenient here is fine.
var jsonObjectPattern = regexp.MustCompile(`(?s)\{.*\}`)

// ExtractJSON digs a JSON object out of a text.
func ExtractJSON(s string) (string, error) {
	// Try a ```json code block first.
	if i := strings.Index(s, "```json"); i >= 0 {
		rest := s[i+len("```json"):]
		if j := strings.Index(rest, "```"); j >= 0 {
			body := strings.TrimSpace(rest[:j])
			if strings.HasPrefix(body, "{") {
				return body, nil
			}
		}
	}
	// Then try a bare ``` block.
	if i := strings.Index(s, "```"); i >= 0 {
		rest := s[i+3:]
		if j := strings.Index(rest, "```"); j >= 0 {
			body := strings.TrimSpace(rest[:j])
			if strings.HasPrefix(body, "{") {
				return body, nil
			}
		}
	}
	// Finally search the whole text.
	if m := jsonObjectPattern.FindString(s); m != "" {
		return m, nil
	}
	return "", fmt.Errorf("找不到 JSON 对象")
}

// planResult is the planner output structure.
type planResult struct {
	Tasks []RunTask `json:"tasks"`
}

// ParsePlan parses the planner's output.
//
// Validation is stricter than ExtractJSON: names non-empty and unique, dependencies
// must exist, roles normalized. If these errors were left to execution, they'd surface
// while building the graph as "dangling dependency" etc., when it's too late to know
// who to blame.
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

	// Names unique and non-empty.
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

	// Dependencies must exist.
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

	// Cycle detection: reuse the executor's graph-building logic so both sides agree.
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
