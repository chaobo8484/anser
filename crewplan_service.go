package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Entry point for decomposing a goal into a task graph.
//
// This logic originally lived only in the gateway's planTasks, inaccessible to the frontend --
// so the "user writes one sentence, crew decomposes it itself" capability could only be
// triggered from a terminal with curl. Extracted as a service method, the gateway and UI share
// one implementation:
//
//	gateway   handleRuns -> planTasks -> PlanAndStart
//	UI        button     -> PlanAndStart
//
// Why not reuse Start: Start accepts an already-decomposed task list and does not know the
// concept of a "goal". Decomposition calls a model, parses JSON, and validates the graph
// structure -- two different things from "start a run".

// PlanAndStart decomposes a one-sentence goal into a task graph and starts it immediately.
//
// Returns the run id. The frontend can switch to the Crew page to watch progress.
//
// This is the "minimal interaction" implementation: the user writes only a goal and does not
// care what the task graph looks like. Use Start (with full tasks) for manual orchestration.
//
// **When dir is empty it falls back safely, but must exclude Anser itself.**
//
// This was a past pitfall: an empty dir degenerates to "the service's current repoRoot", which
// may be Anser's own source directory. One click makes Anser create worktrees, branches, and
// .anser inside itself -- in testing this left two anser/run-* branches and an .anser directory
// in the repo under development, requiring manual cleanup.
//
// Better to error and send the user to the settings page to fill in a directory than to act
// on a path that "might be Anser itself" by default. Crews should run on **the user's project**.
func (c *CrewService) PlanAndStart(goal string, dir string) (string, error) {
	goal = strings.TrimSpace(goal)
	if goal == "" {
		return "", fmt.Errorf("目标不能为空")
	}

	dir = strings.TrimSpace(dir)
	if dir == "" {
		cur := c.crewRoot()
		if looksLikeAnserRepo(cur) {
			return "", fmt.Errorf(
				"当前目录是 Anser 自己的源码目录（%s），不能作为 crew 的目标。请先在「设置 → 代理 → 工作目录」里填一个用户项目路径",
				cur)
		}
		dir = cur
	}

	// Change directory first. Must happen before decomposition: the planner reads the project
	// structure to decompose accurately, and it reads repoRoot.
	if err := c.SetWorkDir(dir); err != nil {
		return "", err
	}

	c.mu.RLock()
	adapter := c.adapter
	c.mu.RUnlock()
	if adapter == nil {
		return "", fmt.Errorf("没有可用的 adapter，无法拆解任务")
	}

	model := c.modelForRole("planner")

	// Run the planner in a temp directory: it only produces JSON and must not touch the user's project.
	//
	// This matters -- the planner gets --auto (file writes need no approval); if the working
	// directory were the user's project, an opportunistic "quick file edit" would pollute the
	// workspace. Decomposition is supposed to be read-only.
	tmp, err := os.MkdirTemp("", "anser-plan-")
	if err != nil {
		return "", fmt.Errorf("创建规划目录失败: %w", err)
	}
	defer os.RemoveAll(tmp)

	resolver := &AdapterResolver{Adapter: adapter, Model: model}
	text, err := resolver.Resolve(tmp, nil, planPrompt(goal))
	if err != nil {
		return "", fmt.Errorf("规划失败: %w", err)
	}

	planned, err := ParsePlan(text)
	if err != nil {
		// Include part of the model's raw output: on parse failure the most useful information
		// is "what it actually wrote", not the parser's complaint.
		return "", fmt.Errorf("规划输出无法解析: %w（原始输出片段：%s）",
			err, truncateRunes(text, 600))
	}

	// RunTask -> StartTask.
	req := StartRequest{Goal: goal}
	for _, t := range planned {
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

	// Pre-start validation: the planner may produce cycles or dangling dependencies.
	// If not caught here, these errors surface later in harder-to-understand forms during graph creation.
	if problems := c.ValidateRun(req); len(problems) > 0 {
		return "", fmt.Errorf("planner 产出的任务图不合法：%s", strings.Join(problems, "；"))
	}

	return c.Start(req)
}

// PlanTasks only decomposes, without starting.
//
// For "let me first see how the planner decomposes it". The UI does not expose this yet,
// but the gateway and future preview UIs need it -- keeping it here beats duplicating it.
func (c *CrewService) PlanTasks(goal string) ([]RunTask, error) {
	goal = strings.TrimSpace(goal)
	if goal == "" {
		return nil, fmt.Errorf("目标不能为空")
	}

	c.mu.RLock()
	adapter := c.adapter
	c.mu.RUnlock()
	if adapter == nil {
		return nil, fmt.Errorf("没有可用的 adapter，无法拆解任务")
	}

	model := c.modelForRole("planner")

	tmp, err := os.MkdirTemp("", "anser-plan-")
	if err != nil {
		return nil, fmt.Errorf("创建规划目录失败: %w", err)
	}
	defer os.RemoveAll(tmp)

	resolver := &AdapterResolver{Adapter: adapter, Model: model}
	text, err := resolver.Resolve(tmp, nil, planPrompt(goal))
	if err != nil {
		return nil, fmt.Errorf("规划失败: %w", err)
	}

	return ParsePlan(text)
}

// truncateRunes truncates by rune so multibyte characters are not split into mojibake.
func truncateRunes(s string, max int) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "…"
}

// looksLikeAnserRepo reports whether a directory is Anser's own source directory.
//
// Why this check exists: crews create worktrees, branches, and .anser in the target directory.
// If the target is Anser itself, one run messes up the repo under development -- in testing it
// generated two anser/run-* branches and an .anser directory.
//
// The heuristic uses the combined signature "go.mod and frontend/wails.json both exist"
// rather than the directory name: the user may clone the project under another name, or have
// a same-named directory elsewhere. A file-name combination is far more reliable than a path name.
func looksLikeAnserRepo(dir string) bool {
	if dir == "" {
		return false
	}

	// Go side entry: the module name is fixed as anser (it determines the bindings path).
	modPath := filepath.Join(dir, "go.mod")
	if data, err := os.ReadFile(modPath); err != nil {
		return false
	} else if !strings.Contains(string(data), "module anser") {
		return false
	}

	// Frontend side: marker file of a Wails project.
	if _, err := os.Stat(filepath.Join(dir, "frontend", "wails.json")); err == nil {
		return true
	}
	// Fallback: index.html + package.json both present also counts.
	_, e1 := os.Stat(filepath.Join(dir, "frontend", "index.html"))
	_, e2 := os.Stat(filepath.Join(dir, "frontend", "package.json"))
	return e1 == nil && e2 == nil
}
