package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Runner: completes a node's lifecycle and continuously pushes status to the frontend.
//
// It only cares about one node and knows nothing about the graph. This is deliberate -- the graph (who depends on whom,
// how many run in parallel) belongs to the executor; node internals (starting processes, receiving events, computing cost) belong here.
// With the two separated, a single node can be tested independently and the graph can be tuned separately.

// RunState is a node's runtime state. Field names align with the frontend CrewAgent.
type RunState struct {
	Status   string
	Activity string
	Tools    []CrewTool
	// Subagents are subagents spawned by the model in this turn (including native ACP sub-sessions and
	// tool calls like task/Agent/spawn_agent), in order of appearance.
	Subagents []SubagentState
	Error     string
	Cost      float64
	// Tokens is the cumulative model token total, used for run budget accounting.
	Tokens int
	// Timeline is the tool call log for this turn.
	Timeline []CrewTimelineStep
	// Context is the input token count of the latest model turn, used to draw the context usage bar.
	// The denominator uses ContextLimit (the model's window size).
	Context float64
	// ContextUsed is the token count used in the current context window (raw value):
	// the exact value comes from usage_update.used; before it arrives, it is a local real-time estimate.
	// Even when the window size is unknown (ContextLimit is 0), used tokens can still be shown alone.
	ContextUsed  int
	ContextLimit int
	// Model is the model actually used in this turn. The agent may fall back to the
	// default model when the requested model is unavailable; trust what the agent reports, avoiding a stale model/window size on the card.
	Model string
	// ContextEstimated means the current Context is estimated live from received content during the run;
	// it switches back to false once the agent's exact usage_update arrives.
	ContextEstimated bool
	Started          int64
	Ended            int64
}

// NodeRunner runs a node.
type NodeRunner struct {
	Adapter Adapter
	// OnUpdate is called when state changes. Serial calls are guaranteed by the caller (the runner locks internally).
	OnUpdate func(RunState)
	// ContextLimit is the context window size, used to compute usage ratio.
	ContextLimit int
	// InitialContext is the usage ratio carried over from the previous turn: used right after a new turn starts
	// and before any usage event arrives, to avoid the context bar flashing back to 0% during the run.
	InitialContext float64
}

// Run executes a node until it finishes.
//
// The returned error means this turn failed; failure caused by ctx cancellation returns ctx.Err(),
// so callers can distinguish "stopped by the user" from "it broke by itself".
func (r *NodeRunner) Run(ctx context.Context, spec Spec) error {
	started := time.Now().UnixMilli()
	initialLimit := r.ContextLimit
	limit := initialLimit
	if limit == 0 {
		// Internally use 200k as a fallback denominator for the ratio (the Context field in old data keeps this meaning);
		// it is not written to ContextLimit reported to the frontend; the frontend draws no progress bar when the window
		// is unknown and uses ContextUsed to show the real/estimated used token count.
		limit = 200_000
	}

	st := RunState{
		Status:       "active",
		Activity:     "启动中",
		Context:      r.InitialContext,
		ContextLimit: initialLimit,
		Started:      started,
	}
	var mu sync.Mutex
	sawContext := false
	// Real-time context usage estimate during the run: the agent often reports exact
	// usage_update only at the end of the turn; meanwhile count prompt, streaming text/thinking, tool input and results
	// into the estimate, then replace it when the exact value arrives.
	estimatedUsed := estimateTokens(spec.Prompt)
	if r.InitialContext > 0 && initialLimit > 0 {
		if prev := int(r.InitialContext * float64(initialLimit)); prev > estimatedUsed {
			estimatedUsed = prev
		}
	}
	if estimatedUsed > 0 {
		st.ContextUsed = estimatedUsed
		st.ContextEstimated = true
		if initialLimit > 0 && r.InitialContext == 0 {
			st.Context = contextFraction(estimatedUsed, limit)
		}
	}
	toolTokens := map[string]int{}
	addEstimate := func(tokens int) {
		if tokens <= 0 {
			return
		}
		mu.Lock()
		estimatedUsed += tokens
		st.ContextUsed = estimatedUsed
		st.Context = contextFraction(estimatedUsed, limit)
		st.ContextEstimated = true
		mu.Unlock()
	}
	addToolEstimate := func(tc *ToolCall) {
		if tc == nil || tc.ContextText == "" {
			return
		}
		tokens := estimateTokens(tc.ContextText)
		if tokens <= 0 {
			return
		}
		key := tc.ID
		if key == "" {
			key = tc.Name + "|" + tc.Title
		}
		if tc.Done {
			key += ":out"
		} else {
			key += ":in"
		}
		mu.Lock()
		prev := toolTokens[key]
		if tokens > prev {
			toolTokens[key] = tokens
			estimatedUsed += tokens - prev
			st.ContextUsed = estimatedUsed
			st.Context = contextFraction(estimatedUsed, limit)
			st.ContextEstimated = true
		}
		mu.Unlock()
	}
	// When multiple nodes run in parallel, each node keeps receiving streaming text/tool events; pushing
	// the full state upstream for every event makes the whole Crew tree snapshot, serialize, and redraw repeatedly;
	// the more nodes, the slower it gets. So pushes for a single node are throttled (~10/second), with a trailing
	// flush: when there have been no new events for a while, the last change is still pushed after the window ends.
	const updateInterval = 100 * time.Millisecond
	lastPush := time.Time{}
	timer := time.NewTimer(updateInterval)
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	var timerC <-chan time.Time
	pendingPush := false
	flushNow := func() {
		pendingPush = false
		if timerC != nil {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timerC = nil
		}
		lastPush = time.Now()
		mu.Lock()
		snapshot := st
		// Tools is a slice; copy it for the snapshot so callers do not read the underlying array while it is being modified.
		snapshot.Tools = append([]CrewTool(nil), st.Tools...)
		snapshot.Subagents = append([]SubagentState(nil), st.Subagents...)
		snapshot.Timeline = append([]CrewTimelineStep(nil), st.Timeline...)
		mu.Unlock()
		if r.OnUpdate != nil {
			r.OnUpdate(snapshot)
		}
	}
	requestPush := func() {
		if pendingPush {
			return
		}
		elapsed := time.Since(lastPush)
		if lastPush.IsZero() || elapsed >= updateInterval {
			flushNow()
			return
		}
		pendingPush = true
		timer.Reset(updateInterval - elapsed)
		timerC = timer.C
	}
	requestPush()

	events := make(chan Event, 64)
	// The adapter runs in its own goroutine while the main goroutine consumes events.
	// This way event buildup does not block reading the child process's stdout.
	errCh := make(chan error, 1)
	go func() {
		defer close(events)
		errCh <- r.Adapter.Run(ctx, spec, events)
	}()

loop:
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				break loop
			}
			switch ev.Kind {
			case EventText:
				// Assistant text is only used to estimate context usage; it is no longer written to the activity description.
				// The activity line shows only tool actions and run status, to avoid rendering model output or prompt snippets on the card.
				addEstimate(estimateTokens(ev.Text))
				requestPush()

			case EventThinking:
				// Reasoning text also counts toward context; only update usage, not the activity description.
				addEstimate(estimateTokens(ev.Text))
				requestPush()

			case EventTool:
				if ev.Tool == nil {
					break
				}
				if ev.Tool.IsSubagent {
					// For agents without native sub-sessions (like OpenCode): map task/Agent tool
					// calls to a subagent card instead of treating them as regular tools.
					now := time.Now().UnixMilli()
					name := subagentToolDisplayName(ev.Tool)
					activity := "委派子代理：" + name
					if ev.Tool.Done {
						if ev.Tool.OK {
							activity = "子代理已完成：" + name
						} else {
							activity = "子代理失败：" + name
						}
					}
					mu.Lock()
					st.Subagents = upsertToolSubagent(st.Subagents, ev.Tool, now)
					st.Timeline = appendCrewTimeline(st.Timeline, ev.Tool, activity, now)
					st.Activity = activity
					mu.Unlock()
					requestPush()
					break
				}
				addToolEstimate(ev.Tool)
				activity := crewToolActivity(ev.Tool, spec.Workdir)
				now := time.Now().UnixMilli()
				mu.Lock()
				// Activity follows the tool: the user should see "writing cart.ts",
				// not the model's narration.
				st.Activity = activity
				st.Timeline = appendCrewTimeline(st.Timeline, ev.Tool, activity, now)
				// The tool list is maintained as "tools used in this turn", deduplicated.
				// active marks the most recent unfinished call.
				st.Tools = upsertTool(st.Tools, ev.Tool)
				// MCP / plugin calls are recorded separately on the same line, so the card footer can show their own icons.
				st.Tools = upsertPluginTools(st.Tools, ev.Tool.Plugins, !ev.Tool.Done)
				mu.Unlock()
				requestPush()

			case EventSubagent:
				if ev.Subagent == nil {
					break
				}
				now := time.Now().UnixMilli()
				mu.Lock()
				st.Subagents = applyNativeSubagent(st.Subagents, ev.Subagent, now)
				mu.Unlock()
				requestPush()

			case EventStep:
				if ev.Usage == nil {
					break
				}
				mu.Lock()
				st.Cost += ev.Usage.Cost
				if !ev.Usage.HasContext {
					// Only whole-turn/single-step usage accumulates into total tokens; usage_update is a window snapshot,
					// accumulating it repeatedly would double-count.
					total := ev.Usage.Total
					if total <= 0 {
						total = ev.Usage.Input + ev.Usage.Output + ev.Usage.Reasoning
					}
					if total > 0 {
						st.Tokens += total
					}
				}
				if ev.Usage.Model != "" {
					st.Model = ev.Usage.Model
				}
				// If the agent reports the window size for the current model, use the real value instead of the fixed
				// 200k fallback -- different models differ greatly in context size.
				if ev.Usage.ContextLimit > 0 {
					limit = ev.Usage.ContextLimit
					st.ContextLimit = limit
				}
				if ev.Usage.HasContext {
					// usage_update's used is the current window usage; use it directly as the context ratio.
					sawContext = true
					estimatedUsed = ev.Usage.ContextUsed
					st.ContextUsed = estimatedUsed
					st.Context = contextFraction(ev.Usage.ContextUsed, limit)
					st.ContextEstimated = false
				} else if !sawContext {
					// Only adapters without usage_update fall back to accumulated input estimation; for
					// ACP, the usage returned by the final session/prompt is whole-turn cumulative (multiple
					// tool calls add up) and must not overwrite the real window usage just reported.
					used := ev.Usage.Input + ev.Usage.CacheRead
					if used > 0 {
						estimatedUsed = used
						st.ContextUsed = used
						st.Context = contextFraction(used, limit)
						st.ContextEstimated = false
					}
				}
				mu.Unlock()
				requestPush()
			}

		case <-timerC:
			timerC = nil
			if pendingPush {
				flushNow()
			}
		}
	}
	if timerC != nil {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timerC = nil
	}

	// Wait for the adapter to return and get the real error (if any).
	runErr := <-errCh
	ended := time.Now().UnixMilli()

	mu.Lock()
	st.Ended = ended
	// Subagents that never reached a terminal state when the parent turn ends must not stay "running" forever:
	// normal completion marks them done; cancellation/failure marks them stopped or interrupted.
	for i := range st.Subagents {
		sa := &st.Subagents[i]
		if isTerminalSubagentStatus(sa.Status) {
			continue
		}
		switch {
		case ctx.Err() != nil:
			sa.Status = "stopped"
			sa.Activity = "已停止"
		case runErr != nil:
			sa.Status = "failed"
			sa.Activity = "已中断"
		default:
			sa.Status = "done"
			sa.Activity = "已完成"
		}
		if sa.Ended == 0 {
			sa.Ended = ended
		}
	}
	if runErr != nil {
		st.Status = "failed"
		st.Error = runErr.Error()
		st.Activity = "失败"
	} else {
		st.Status = "done"
		st.Activity = "已完成"
	}
	mu.Unlock()
	flushNow()

	return runErr
}

// estimateTokens roughly estimates how many tokens a text uses: CJK characters ~1 token/char,
// ASCII ~4 chars/token. Used only for live display before the agent reports exact usage.
func estimateTokens(text string) int {
	if text == "" {
		return 0
	}
	wide, ascii := 0, 0
	for _, r := range text {
		if r >= 0x2e80 {
			wide++
		} else {
			ascii++
		}
	}
	tokens := wide + (ascii+3)/4
	if tokens == 0 {
		return 1
	}
	return tokens
}

// contextFraction converts used tokens into a 0..1 ratio.
func contextFraction(used, limit int) float64 {
	if used <= 0 || limit <= 0 {
		return 0
	}
	frac := float64(used) / float64(limit)
	if frac > 1 {
		frac = 1
	}
	return frac
}

// firstLine takes the first non-empty line and truncates to the card width.
func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	const max = 60
	runes := []rune(s)
	if len(runes) > max {
		return string(runes[:max]) + "…"
	}
	return s
}

// toolActivity turns a tool call into a human-readable phrase.
//
// Only take basename for tools whose argument is a path. shell's detail is the command line,
// taking basename would reduce it to a dot -- `go test ./...` becomes `...`,
// losing all information. So decide whether to shorten based on the tool name.
// displayToolPath converts a tool target path to a path relative to the workspace; paths outside
// the workspace are kept as-is (the activity line has a title tooltip for the full text), no longer truncating to just a filename and hiding what was read.
func displayToolPath(path, workdir string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	clean := filepath.Clean(path)
	if workdir != "" && filepath.IsAbs(clean) {
		wd := filepath.Clean(workdir)
		if rel, err := filepath.Rel(wd, clean); err == nil {
			if rel == "." {
				return ""
			}
			if rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
				return filepath.ToSlash(rel)
			}
		}
	}
	return filepath.ToSlash(clean)
}

// crewToolActivity is the tool action copy dedicated to the Crew card activity line.
//
// The activity line must clearly state "what was done, to which file/dir, what was searched, what command was run,
// which MCP/plugin capability was called", rather than leaving a vague verb. Paths are shown relative to the workspace
// so it is clear which project file is meant; long text is elided by the card while the full text is kept in title.
func crewToolActivity(t *ToolCall, workdir string) string {
	if t == nil {
		return "调用工具"
	}
	name := strings.ToLower(strings.TrimSpace(t.Name))
	if name == "" || name == "tool" {
		name = strings.ToLower(strings.TrimSpace(t.Title))
	}
	path := displayToolPath(t.Path, workdir)
	if path == "" {
		path = displayToolPath(t.Detail, workdir)
	}
	pattern := strings.TrimSpace(t.Pattern)
	command := strings.Join(strings.Fields(t.Command), " ")
	url := strings.TrimSpace(t.URL)

	switch name {
	case "read":
		if path != "" {
			return "读取 " + path
		}
		return "读取文件"
	case "write":
		if path != "" {
			return "写入 " + path
		}
		return "写入文件"
	case "edit", "patch", "multiedit", "apply_patch":
		if path != "" {
			return "修改 " + path
		}
		return "修改文件"
	case "grep", "search":
		target := path
		if target == "" {
			target = "工作区"
		}
		if pattern != "" {
			return truncateRunes(fmt.Sprintf("在 %s 搜索 %q", target, pattern), 140)
		}
		return "搜索 " + target
	case "glob":
		target := path
		if target == "" {
			target = "工作区"
		}
		if pattern != "" {
			return truncateRunes(fmt.Sprintf("在 %s 查找 %s", target, pattern), 140)
		}
		return "查找 " + target
	case "shell", "bash":
		if command != "" {
			return truncateRunes("执行命令 "+command, 140)
		}
		return "执行命令"
	case "webfetch", "fetch":
		if url != "" {
			return truncateRunes("抓取 "+url, 140)
		}
		return "抓取网页"
	case "websearch":
		if pattern != "" {
			return truncateRunes(fmt.Sprintf("搜索 %q", pattern), 140)
		}
		return "搜索网页"
	case "execute":
		if len(t.Actions) > 0 {
			return truncateRunes("调用 "+strings.Join(t.Actions, "、"), 140)
		}
		if len(t.Plugins) > 0 {
			return truncateRunes("调用 "+strings.Join(t.Plugins, "、"), 140)
		}
		if t.Title != "" && !strings.EqualFold(t.Title, "execute") {
			return truncateRunes("调用 "+t.Title, 140)
		}
		return "执行代码"
	}

	if len(t.Actions) > 0 {
		return truncateRunes("调用 "+strings.Join(t.Actions, "、"), 140)
	}
	if len(t.Plugins) > 0 {
		return truncateRunes("调用 "+strings.Join(t.Plugins, "、"), 140)
	}
	label := strings.TrimSpace(t.Title)
	if label == "" || strings.EqualFold(label, strings.TrimSpace(t.Name)) {
		label = strings.TrimSpace(t.Name)
	}
	if label == "" || strings.EqualFold(label, "other") {
		label = "工具"
	}
	if path != "" {
		return truncateRunes("调用 "+label+" "+path, 140)
	}
	if pattern != "" {
		return truncateRunes(fmt.Sprintf("调用 %s %q", label, pattern), 140)
	}
	return truncateRunes("调用 "+label, 140)
}

func toolActivity(t *ToolCall) string {
	verb := map[string]string{
		"read": "读取", "write": "写入", "edit": "修改", "patch": "修改",
		"multiedit": "修改", "apply_patch": "修改",
		"shell": "执行", "bash": "执行", "execute": "执行",
		"grep": "搜索", "search": "搜索", "glob": "查找",
		"webfetch": "抓取", "fetch": "抓取", "websearch": "搜索",
	}[strings.ToLower(strings.TrimSpace(t.Name))]
	if verb == "" {
		verb = "调用 " + t.Name
	}

	// For these tools the first argument is a path; shortening to the filename is enough:
	// a full path (D:\AAA_Dev\anser\frontend\src\Chat.tsx) would squeeze out the verb on one line,
	// while the user at this moment only cares "which file is being touched".
	pathish := map[string]bool{
		"read": true, "write": true, "edit": true, "patch": true,
	}
	detail := t.Detail
	if detail != "" && pathish[t.Name] {
		detail = filepath.Base(detail)
	}

	// The command line may be long (quotes, pipes, multiple args). Truncate rather than drop --
	// the first 60 characters are enough to see what it is doing.
	if detail != "" {
		detail = truncateRunes(detail, 60)
		return verb + " " + detail
	}
	if t.Title != "" {
		return verb + " " + truncateRunes(t.Title, 60)
	}
	return verb
}

// upsertTool merges a call into the tool list: keep only one entry per tool name,
// active marks whether it is currently executing.
func upsertTool(list []CrewTool, t *ToolCall) []CrewTool {
	// First clear active on all tools -- only one tool runs at a time.
	for i := range list {
		list[i].Active = false
	}
	for i := range list {
		if list[i].Name == t.Name {
			list[i].Active = !t.Done
			return list
		}
	}
	return append(list, CrewTool{Name: t.Name, Active: !t.Done})
}

// upsertPluginTools merges MCP / plugin names used in this tool call into the tool list.
// They are only used for the brand/capability icons in the card footer, not for activity text or context estimation.
func upsertPluginTools(list []CrewTool, plugins []string, active bool) []CrewTool {
	for _, raw := range plugins {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		found := -1
		for i := range list {
			if list[i].Name == name {
				found = i
				break
			}
		}
		if found >= 0 {
			if list[found].Source == "" {
				list[found].Source = "plugin"
			}
			if active {
				list[found].Active = true
			}
			continue
		}
		source := "plugin"
		if strings.HasPrefix(strings.ToLower(name), "mcp") {
			source = "mcp"
		}
		list = append(list, CrewTool{Name: name, Active: active, Source: source})
	}
	return list
}

/* ------------------------------------------------------------------ */
/* Workspace                                                          */
/* ------------------------------------------------------------------ */

// Workspace is a working directory exclusive to one node.
//
// Each node gets its own git worktree because of parallelism: two agents modifying the same
// checkout at once step on each other, and it is impossible to tell who changed what. A worktree gives each node
// an independent directory that can be diffed and discarded separately.
type Workspace struct {
	// Dir is this node's working directory.
	Dir string
	// Branch is the temporary branch it lives on.
	Branch string
	// root is the main repo, used for cleanup.
	root string
	// Base is the commit hash of the main repo's HEAD when the worktree was created; used to compute files changed on this branch.
	Base string
}

// NewWorkspace prepares an independent workspace for a node.
//
// Prefer git worktree (parallel-safe, discardable); when the repo is not git, fall back to
// plain directory copying -- so crew can run in non-git directories, just without isolation.
//
// After creation it copies gitignored local files in. This step is essential:
// worktrees are created from tracked files, so `.env.local`, local certificates, and generated configs
// are not carried over. Parallel runs then fail from missing config, and the error message
// does not point at the real cause (it looks like "command not found" or "connection refused").
func NewWorkspace(repoRoot, runID, nodeID string) (*Workspace, error) {
	base := filepath.Join(repoRoot, ".anser", "runs", runID, "ws", nodeID)
	if err := os.MkdirAll(filepath.Dir(base), 0o755); err != nil {
		return nil, fmt.Errorf("workspace: %w", err)
	}

	// Can use worktree only when it is a git repo and already has a commit.
	if canUseWorktree(repoRoot) {
		branch := "anser/" + runID + "/" + nodeID
		// If the directory exists, this is a rerun (retry after timeout or crash).
		// Clear it first: `git worktree add` fails outright when the directory exists,
		// and that failure would make retries never succeed -- the node appears to "die on every run".
		//
		// Use worktree remove instead of os.RemoveAll: the former also clears
		// the registration entry in .git/worktrees; otherwise the main repo accumulates
		// zombie worktrees pointing at deleted directories.
		if _, err := os.Stat(base); err == nil {
			rm := exec.Command("git", "worktree", "remove", "--force", base)
			rm.Dir = repoRoot
			hideWindow(rm)
			if out, rmErr := rm.CombinedOutput(); rmErr != nil {
				// It may not even be a worktree (a leftover plain directory),
				// then just delete it. Only failure of this step is a real error.
				if err := os.RemoveAll(base); err != nil {
					return nil, fmt.Errorf("workspace: 清理旧工作区 %s: %s: %w",
						base, strings.TrimSpace(string(out)), err)
				}
			}
			// The registration may still exist (worktree remove succeeded but the directory was deleted externally);
			// prune is idempotent, so calling it once more is free.
			prune := exec.Command("git", "worktree", "prune")
			prune.Dir = repoRoot
			hideWindow(prune)
			_ = prune.Run()
		}

		// -B overwrites a same-named branch: rerunning the same node should not fail because the branch already exists.
		baseSHA, _ := gitIn(repoRoot, "rev-parse", "HEAD")
		cmd := exec.Command("git", "worktree", "add", "-B", branch, base, "HEAD")
		cmd.Dir = repoRoot
		hideWindow(cmd)
		if out, err := cmd.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("workspace: git worktree: %s: %w", strings.TrimSpace(string(out)), err)
		}
		w := &Workspace{Dir: base, Branch: branch, root: repoRoot, Base: strings.TrimSpace(baseSHA)}
		// Copy local files. Failure is non-fatal -- some projects do not need this at all,
		// and treating it as fatal would turn "no .worktreeinclude configured" into a startup failure.
		if err := w.copyIgnoredFiles(); err != nil {
			return nil, fmt.Errorf("workspace: 复制本地文件: %w", err)
		}
		return w, nil
	}

	// Not git: plain directory.
	//
	// Also clear old contents. Stale files cause subtler errors:
	// artifacts written in the previous turn are still there, the HasAll check passes, so the node "succeeds"
	// without producing anything -- this kind of false success is much harder to debug than a plain failure.
	if err := os.RemoveAll(base); err != nil {
		return nil, fmt.Errorf("workspace: 清理旧目录: %w", err)
	}
	if err := os.MkdirAll(base, 0o755); err != nil {
		return nil, fmt.Errorf("workspace: %w", err)
	}

	// Project files must be copied in.
	//
	// This was once missed and the consequence was worse than expected: the workspace is an empty directory,
	// the agent sees no go.mod, package.json, or existing source -- it can only write code from the prompt out of thin air.
	// So "implement a feature" becomes "create an isolated file in an
	// empty directory", neither compilable nor integrable.
	//
	// And this problem is invisible in git repos (worktrees carry tracked
	// files), so it only appears in non-git projects and is easily missed in testing.
	w := &Workspace{Dir: base, root: repoRoot}
	if err := w.copyProjectFiles(); err != nil {
		return nil, fmt.Errorf("workspace: 复制项目文件: %w", err)
	}
	return w, nil
}

// copyProjectFiles copies the main directory's project files into the workspace (non-git path only).
//
// Skips three kinds:
//   - `.git`: unnecessary and huge
//   - `.anser`: run artifacts themselves; copying recursively bloats
//   - dependency dirs like `node_modules`, `vendor`: hundreds of thousands of files,
//     copying costs far more than it gains. Let the agent install them itself.
//
// This is "good enough", not "complete": for precise control, the project should use git
// (worktrees naturally carry only tracked files).
func (w *Workspace) copyProjectFiles() error {
	if w == nil || w.root == "" || w.Dir == "" {
		return nil
	}

	skipDirs := map[string]bool{
		".git":         true,
		".anser":       true,
		"node_modules": true,
		"vendor":       true,
		".venv":        true,
		"venv":         true,
		"__pycache__":  true,
		"target":       true, // Rust / Maven
		"dist":         true,
		"build":        true,
	}

	return filepath.Walk(w.root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			// Failing to read a single file is non-fatal: permissions or being deleted concurrently.
			return nil
		}
		rel, relErr := filepath.Rel(w.root, p)
		if relErr != nil || rel == "." {
			return nil
		}
		if info.IsDir() {
			if skipDirs[info.Name()] {
				return filepath.SkipDir
			}
			return nil
		}

		// Copy regular files only. Skip symlinks -- copying them may
		// point outside the workspace, or form cycles.
		if !info.Mode().IsRegular() {
			return nil
		}

		dst := filepath.Join(w.Dir, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		body, readErr := os.ReadFile(p)
		if readErr != nil {
			return nil
		}
		// Write permissions as 0644. Unlike copyIgnoredFiles, this does not distinguish
		// secret files: this is the whole project, and secret files are already inside it.
		if err := os.WriteFile(dst, body, 0o644); err != nil {
			return err
		}
		return nil
	})
}

// defaultIgnoredPatterns are the local files copied by default.
//
// This list comes from real pitfalls: missing `.env` files make the app fail to start,
// and the error usually only says "config value is empty", not revealing the file was not copied.
// Users can override or append with .worktreeinclude.
var defaultIgnoredPatterns = []string{
	".env",
	".env.*",
	".env.local",
	"*.pem",
	"*.key",
	"*.crt",
	".npmrc",
	".yarnrc",
	".tool-versions",
}

// copyIgnoredFiles copies gitignored local files from the main repo into the worktree.
//
// Why needed: worktrees only carry tracked files. Conductor and Claude Code
// both hit this problem; the solution is to "explicitly declare what to bring".
//
// Two sources:
//   - .worktreeinclude at repo root: one pattern per line, glob supported
//   - built-in default list (.env etc.)
//
// Only copy files actually ignored by git -- this is both a safety boundary (won't bring over
// half-modified source) and avoids conflicts with tracked files already in the worktree.
func (w *Workspace) copyIgnoredFiles() error {
	if w == nil || w.root == "" || w.Dir == "" {
		return nil
	}

	patterns := append([]string(nil), defaultIgnoredPatterns...)
	if body, err := os.ReadFile(filepath.Join(w.root, ".worktreeinclude")); err == nil {
		for _, line := range strings.Split(string(body), "\n") {
			line = strings.TrimSpace(line)
			// Skip blank lines and comments
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			patterns = append(patterns, line)
		}
	}

	// Only handle paths truly ignored by git: this is a safety boundary.
	// In non-git environments the ignore query fails, so copy nothing --
	// better to bring nothing than to bring half-modified source into the worktree.
	ignored := w.ignoredSet()
	if len(ignored) == 0 {
		return nil
	}

	for _, pat := range patterns {
		for _, rel := range matchIgnored(ignored, pat) {
			if err := copyOne(w.root, w.Dir, rel); err != nil {
				return err
			}
		}
	}
	return nil
}

// ignoredSet returns the set of gitignored relative paths in the main repo.
//
// Uses `git ls-files --others --ignored --exclude-standard`:
// it lists exactly the files that "exist, are untracked, and are ignored" -- exactly what to bring.
func (w *Workspace) ignoredSet() map[string]bool {
	cmd := exec.Command("git", "ls-files", "--others", "--ignored", "--exclude-standard", "-z")
	cmd.Dir = w.root
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	set := make(map[string]bool)
	for _, rel := range strings.Split(string(out), "\x00") {
		if rel == "" {
			continue
		}
		set[filepath.ToSlash(rel)] = true
	}
	return set
}

// matchIgnored finds files in the ignored set matching a pattern.
//
// Supports only two pattern forms, covering all real cases:
//   - exact path (".env")
//   - single-level wildcard (".env.*", "*.pem")
//
// No recursive glob: files like `.env` live at the repo root, while complex patterns
// in .worktreeinclude are often meant to cover a whole directory --
// that is a "bring a whole local directory" need, different from this scenario.
func matchIgnored(ignored map[string]bool, pattern string) []string {
	pattern = filepath.ToSlash(pattern)
	var out []string

	if !strings.ContainsAny(pattern, "*?[") {
		if ignored[pattern] {
			out = append(out, pattern)
		}
		return out
	}

	// Wildcards apply only to the filename (last segment); the directory part must match exactly.
	// Thus ".env.*" matches .env.local at the root, not
	// "some/deep/dir/.env.local" -- the latter is "bring a whole subtree",
	// not the intent of this pattern.
	dir, filePat := "", pattern
	if i := strings.LastIndex(pattern, "/"); i >= 0 {
		dir, filePat = pattern[:i], pattern[i+1:]
	}
	for rel := range ignored {
		if dir != "" {
			if !strings.HasPrefix(rel, dir+"/") {
				continue
			}
			// Match only the first level under that directory
			rest := rel[len(dir)+1:]
			if strings.Contains(rest, "/") {
				continue
			}
			if ok, _ := filepath.Match(filePat, rest); ok {
				out = append(out, rel)
			}
			continue
		}
		// Root: filename has no path separator
		if strings.Contains(rel, "/") {
			continue
		}
		if ok, _ := filepath.Match(filePat, rel); ok {
			out = append(out, rel)
		}
	}
	return out
}

// copyOne copies a single file, preserving permission bits.
func copyOne(srcRoot, dstRoot, rel string) error {
	src := filepath.Join(srcRoot, filepath.FromSlash(rel))
	dst := filepath.Join(dstRoot, filepath.FromSlash(rel))

	info, err := os.Stat(src)
	if err != nil {
		// The file may have been deleted between calls; not an error.
		return nil
	}
	if info.IsDir() {
		return nil
	}

	body, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}

	// Permissions: on Windows, Stat's Mode().Perm() is unreliable (commonly
	// 0666 even when the source file is 0600), so infer from the filename rather than copy it.
	// Private keys and .env files default to tightened 0600 -- they usually contain credentials,
	// and 0644 would let other users on the same machine read them.
	perm := os.FileMode(0o644)
	if isSecretFile(rel) {
		perm = 0o600
	}
	if err := os.WriteFile(dst, body, perm); err != nil {
		return err
	}
	// WriteFile's perm only applies at creation; if the target already exists,
	// explicit Chmod is required to ensure correct permissions (rerunning the same node hits this).
	return os.Chmod(dst, perm)
}

// isSecretFile reports whether a file contains credentials.
//
// Such files should be owner-readable only after copying into the worktree. Judge by name,
// because content is unreliable (.env may only contain a port), and a false positive costs
// only "permissions smaller than needed", which causes no problem.
func isSecretFile(rel string) bool {
	base := strings.ToLower(filepath.Base(rel))
	switch {
	case base == ".env" || strings.HasPrefix(base, ".env."):
		return true
	case strings.HasSuffix(base, ".pem"),
		strings.HasSuffix(base, ".key"),
		strings.HasSuffix(base, ".p12"),
		strings.HasSuffix(base, ".pfx"):
		return true
	case base == ".npmrc" || base == ".yarnrc":
		// These two files often contain registry tokens
		return true
	case base == "id_rsa" || base == "id_ed25519":
		return true
	}
	return false
}

// Cleanup removes the workspace.
//
// Keep the branch: the node's patch is still on that branch; deleting it would lose it.
// The caller (executor) decides when to merge and when to truly discard.
func (w *Workspace) Cleanup(keep bool) {
	if w == nil || w.root == "" || w.Dir == "" {
		return
	}
	if keep {
		return
	}
	if w.Branch == "" {
		// Non-git projects fall back to a plain directory copy; no branch/worktree registration,
		// so just delete the directory (otherwise every dispatch leaves a project copy behind).
		_ = os.RemoveAll(w.Dir)
		return
	}
	cmd := exec.Command("git", "worktree", "remove", "--force", w.Dir)
	cmd.Dir = w.root
	hideWindow(cmd)
	if err := cmd.Run(); err != nil {
		_ = os.RemoveAll(w.Dir)
	}
}

// isGitRepo reports whether dir is inside a git repo.
func isGitRepo(dir string) bool {
	cmd := exec.Command("git", "rev-parse", "--git-dir")
	cmd.Dir = dir
	hideWindow(cmd)
	return cmd.Run() == nil
}

// canUseWorktree reports whether a git worktree can be created for this directory.
//
// One condition more than isGitRepo: the repo must have at least one commit.
//
// Why this extra check: a freshly `git init`'ed repo has no HEAD,
// and `git worktree add ... HEAD` fails with `invalid reference: HEAD`.
// This is not rare -- the first step when users create a project is init,
// then they immediately want crew to write initial code, hitting exactly this window.
//
// Falling back to a plain directory copy is correct in that case: no commits means no
// "tracked baseline", and a worktree cannot provide anything either.
func canUseWorktree(dir string) bool {
	if !isGitRepo(dir) {
		return false
	}
	// rev-parse --verify returns non-zero when HEAD does not exist.
	cmd := exec.Command("git", "rev-parse", "--verify", "HEAD")
	cmd.Dir = dir
	hideWindow(cmd)
	return cmd.Run() == nil
}

// listFiles lists files in the workspace (relative paths, skipping .git and artifacts).
//
// Only called on failure, to include "what it actually wrote" in the error message --
// when debugging missing artifacts, that is exactly what is most needed.
func listFiles(dir string) []string {
	var out []string
	_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil || info == nil {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil || rel == "." {
			return nil
		}
		// Skip git internals and the artifacts directory; they are not "files the node wrote".
		base := filepath.Base(rel)
		if base == ".git" || base == "artifacts" {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if info.IsDir() {
			return nil
		}
		out = append(out, filepath.ToSlash(rel))
		return nil
	})
	return out
}
