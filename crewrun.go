package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// This layer is for the "new run" UI.
//
// Difference from crewservice.go: that file covers "how to run"; here is "what you need
// to know before running". Split because the former is execution semantics (DAG, worktree, verification)
// while the latter is facts the UI needs (is the current dir git, which models are available, is this request valid).
// Mixing them would make both harder to read.

// RunEnv holds environment facts the new-run UI needs.
type RunEnv struct {
	// Dir is the current working directory.
	Dir string
	// IsGit reports whether worktree isolation can be used.
	IsGit bool
	// HasCommit reports whether the repo has commits. A freshly git init'ed repo does not;
	// it then falls back to copying a plain directory (see canUseWorktree).
	HasCommit bool
	// Branch is the current branch name; empty for non-git or detached HEAD.
	Branch string
	// Dirty indicates uncommitted changes.
	//
	// Does not affect whether it can run (each node has its own worktree), but worth warning:
	// "Accept" at the end requires a clean worktree.
	Dirty bool
}

// Env returns environment facts for the current working directory.
func (c *CrewService) Env() RunEnv {
	root := c.repoRoot
	env := RunEnv{Dir: root}

	env.IsGit = isGitRepo(root)
	if !env.IsGit {
		return env
	}
	env.HasCommit = canUseWorktree(root)

	if out, err := gitIn(root, "symbolic-ref", "--short", "HEAD"); err == nil {
		env.Branch = strings.TrimSpace(out)
	}
	if out, err := gitIn(root, "status", "--porcelain", "--untracked-files=no"); err == nil {
		env.Dirty = strings.TrimSpace(out) != ""
	}
	return env
}

// SetWorkDir switches the crew's working directory.
//
// Why allow switching: the crew must run in the user's **project**, not Anser's
// install directory. Using the launch directory by default is only suitable for development/debugging.
func (c *CrewService) SetWorkDir(dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("工作目录无效: %w", err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return fmt.Errorf("工作目录不存在: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("不是目录: %s", abs)
	}

	c.mu.Lock()
	c.repoRoot = abs
	c.mu.Unlock()

	// After switching workspaces, wait briefly for the UI to settle, then recover the project's last interrupted Tickets.
	if c.store != nil {
		time.AfterFunc(crewRecoveryDelay, func() {
			c.recoverInterruptedTicketsForRoot(abs)
		})
	}

	/* Remember this choice.
	 *
	 * Only write after the setting succeeds: a missing directory returns above, so an
	 * invalid path is never stored.
	 *
	 * Why not check "is it Anser itself": any directory is allowed here
	 * (the user may simply want to try elsewhere); the real block is in PlanAndStart --
	 * that is the moment of "acting inside it", and the only moment a block is needed. */
	crewSettingsMu.Lock()
	st := loadCrewSettings()
	st.WorkDir = abs
	saveCrewSettings(st)
	crewSettingsMu.Unlock()
	c.gcProjectStorage(abs)
	return nil
}

// ModelOption is one selectable model record.
type ModelOption struct {
	// ID is the full identifier passed to the adapter, e.g. "opencode/deepseek-v4.1-flash-free".
	ID string `json:"id"`
	// Label is the display name.
	Label string `json:"label"`
	// Free means it costs nothing.
	Free bool `json:"free"`
}

// Models returns the locally available model list.
//
// Queried via `opencode models` instead of hardcoded: installed providers differ per machine,
// and a hardcoded list errors on other machines (which is why modelForRole does not hardcode
// model names).
func (c *CrewService) Models() []ModelOption {
	bin := resolveOpenCodeBinary()
	cmd := exec.Command(bin, "models")
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil
	}

	var opts []ModelOption
	seen := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		id := strings.TrimSpace(line)
		if id == "" || strings.Contains(id, " ") || seen[id] {
			continue
		}
		// Only accept ones with a provider prefix (like provider/model).
		if !strings.Contains(id, "/") {
			continue
		}
		seen[id] = true
		opts = append(opts, ModelOption{
			ID:    id,
			Label: modelLabel(id),
			Free:  strings.HasSuffix(id, "-free"),
		})
	}

	// Free first: the default should be a no-cost choice.
	sort.SliceStable(opts, func(i, j int) bool {
		if opts[i].Free != opts[j].Free {
			return opts[i].Free
		}
		return opts[i].ID < opts[j].ID
	})
	return opts
}

// modelLabel extracts a short label from a model ID.
//
// Full ID looks like "magpie/trae-cn/deepseek-v4.1-flash-max";
// take the last segment as the label and put the provider in the tooltip.
func modelLabel(id string) string {
	parts := strings.Split(id, "/")
	if len(parts) == 0 {
		return id
	}
	return parts[len(parts)-1]
}

// ValidateRun checks the request before starting.
//
// Why not inside Start: Start already returns error, but those errors are
// "discovered after running" (e.g. a cycle in the task graph). The UI needs to tell
// the user what is wrong **before the click**, otherwise they must wait for a failure to find out.
//
// These checks are a prerequisite subset of Start, not a replacement: Start still checks
// itself because it is a public API and cannot rely on callers having called ValidateRun first.
func (c *CrewService) ValidateRun(req StartRequest) []string {
	var problems []string

	if strings.TrimSpace(req.Goal) == "" {
		problems = append(problems, "目标不能为空")
	}
	if len(req.Tasks) == 0 {
		// An empty task list is valid: Start falls back to a single node.
		return problems
	}

	// Task names must be unique and non-empty -- dependencies are declared by name, and duplicates would break the graph.
	names := map[string]int{}
	for i, t := range req.Tasks {
		if strings.TrimSpace(t.Name) == "" {
			problems = append(problems, fmt.Sprintf("第 %d 个任务没有名字", i+1))
			continue
		}
		names[t.Name]++
	}
	for name, n := range names {
		if n > 1 {
			problems = append(problems, fmt.Sprintf("任务名重复: %q", name))
		}
	}

	// Dependencies must exist and cannot depend on themselves.
	for _, t := range req.Tasks {
		for _, dep := range t.DependsOn {
			if dep == t.Name {
				problems = append(problems, fmt.Sprintf("%q 依赖了自己", t.Name))
				continue
			}
			if names[dep] == 0 {
				problems = append(problems, fmt.Sprintf("%q 依赖了不存在的任务 %q", t.Name, dep))
			}
		}
	}

	// Cycle detection: reuse the same logic as Start so both sides agree.
	if len(problems) == 0 {
		ids := make([]string, len(req.Tasks))
		for i := range req.Tasks {
			ids[i] = fmt.Sprintf("t%d", i)
		}
		if _, err := NewTaskGraph(req.Tasks, ids); err != nil {
			problems = append(problems, err.Error())
		}
	}

	return problems
}
