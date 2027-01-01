package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Adapter layer: decouples "run an agent to complete a task" from the executor.
//
// Why this layer exists: crew's value is orchestrating multiple agent vendors
// rather than being tied to one. Upper layers (executor, graph, verification
// gates) only know the Spec / Event structs; swapping agent vendors only
// requires implementing a new Adapter.
//
// Events use a channel rather than callbacks: the executor must wait on agent
// events, cancellation signals, and timeouts simultaneously in a select, which
// callbacks cannot do.

// Spec is the complete input for one agent call.
//
// It deliberately contains no "conversation history". Crew hands off through
// artifact files, not transcripts — passing the upstream's full context to
// downstream is what subagents do, and why they are expensive.
type Spec struct {
	// Prompt is what the agent should do this time, already fully assembled.
	Prompt string
	// Agent is the coding agent id (opencode / claudecode / codex).
	// ACPAdapter uses it to choose which agent to start; one-shot CLI adapters
	// ignore it.
	Agent string
	// Workdir is this agent's working directory. Each node has its own
	// worktree, so this is not the project root.
	Workdir string
	// Model has the form "provider/model#variant"; empty uses the agent's own default.
	Model string
	// Title names the session so it is recognizable in opencode's session list.
	Title string
	// Permission is the callback handling ACP permission requests. When nil,
	// the legacy auto-approve policy is used; Crew runs wire it to the node's
	// approval-wait flow.
	Permission func(ctx context.Context, req acpPermissionRequest) (string, error)
	// Subagents allows the runtime to cancel native ACP subagents; nil ignores it.
	Subagents *SubagentController
	// MCPServers is the MCP server list passed to ACP session/new; Crew runs
	// inject the local anser-crew HTTP MCP (ask_agent tool) for direct
	// member-to-member questions.
	MCPServers []any
}

// EventKind is the event type.
type EventKind string

const (
	// EventText is a new chunk of assistant text.
	EventText EventKind = "text"
	// EventThinking is a new chunk of reasoning text (the model's "thinking").
	//
	// Kept separate from EventText rather than appended to the body: reasoning
	// is not part of the answer, and mixing it in would make the user read a
	// stream of "I need to check the file first" mutterings. But it cannot be
	// dropped either — in the chat page the model may think for a dozen seconds
	// before emitting its first character, and if the UI does nothing during
	// that time the user thinks it has frozen.
	EventThinking EventKind = "thinking"
	// EventTool is a tool call (start or end, see Tool.Done).
	EventTool EventKind = "tool"
	// EventSubagent is an announcement or activity update for a native ACP child session (subagent).
	EventSubagent EventKind = "subagent"
	// EventStep marks the end of one model "think-call-output" turn, with token usage and cost.
	EventStep EventKind = "step"
	// EventDone ends the whole turn.
	EventDone EventKind = "done"
	// EventError is a failure.
	EventError EventKind = "error"
)

// Event is one fact emitted upward by an adapter.
type Event struct {
	Kind EventKind
	Text string
	Tool *ToolCall
	// Subagent is only present on EventSubagent.
	Subagent *SubagentUpdate
	// Usage is only present on EventStep.
	Usage *Usage
	// Err is only present on EventError.
	Err error
}

// ToolCall is a single tool invocation.
type ToolCall struct {
	// ID is the ACP toolCallId.
	//
	// Required: the same call first arrives as tool_call (pending), then
	// tool_call_update (completed), matched by this id. Without it, "start"
	// and "end" cannot be joined, and the UI shows two half-finished calls.
	ID string
	// Name is the tool name (write / shell / read ...), used to pick an icon on the card.
	Name string
	// Title is a one-line human-readable description.
	Title string
	// Detail is the tool's key parameter, such as a file path or command.
	Detail string
	// The fields below are parsed from ACP rawInput so Crew activity lines can
	// state concrete actions (which file was read, what term was searched,
	// which command ran, which MCP/plugin capability was invoked) instead of
	// only a vague verb.
	Path    string
	Pattern string
	Command string
	URL     string
	Offset  int
	Limit   int
	// Actions are the concrete capability names actually invoked by the tool
	// (e.g. github.search_issues), from code mode code or toolCalls in the
	// completion result.
	Actions []string
	// Done indicates this call has finished.
	Done bool
	// OK indicates the call succeeded (valid when Done is true).
	OK bool
	// LinesAdded / LinesRemoved are how many lines of code this tool call added/removed.
	LinesAdded   int
	LinesRemoved int
	// Diff is the line-level diff produced by this tool, shown in the chat page's CodeDiff card.
	Diff *ToolDiff
	// Output is captured terminal output text for shell-like calls.
	Output string
	// ContextText is the content this tool call brought into context (input
	// args or returned result), used only for real-time context growth
	// estimation during a run, not shown on cards.
	ContextText string
	// Plugins are the MCP server / plugin names used by this tool call (names
	// only), used to show MCP/plugin icons in the card footer; scripts or
	// parameters are never passed to the UI.
	Plugins []string
	// IsSubagent means this tool call itself spawns a subagent (when there is
	// no native child session, e.g. OpenCode's task tool). SubagentName /
	// SubagentTask are the parsed subagent type and task description.
	IsSubagent   bool
	SubagentName string
	SubagentTask string
}

// SubagentUpdate is a state snapshot of a native ACP child session (subagent_update).
// Fields come from subagent_update announcements and the child session's tool-call activity.
type SubagentUpdate struct {
	ID          string
	Title       string
	Description string
	State       string // running | requires_action | idle | unknown
	StopReason  string
	Error       string
	Activity    string
}

// Usage is the usage of one model turn.
//
// CacheRead is tracked separately: prefix-cache hits are billed at a much
// lower rate, and mixing them into regular input hides where the savings
// actually come from.
type Usage struct {
	Input     int `json:"input"`
	Output    int `json:"output"`
	Reasoning int `json:"reasoning"`
	CacheRead int `json:"cacheRead"`
	// Total is the total token count for this model turn, used for run budget
	// accounting. 0 means unknown; callers estimate as Input + Output + Reasoning.
	Total int     `json:"total,omitempty"`
	Cost  float64 `json:"cost"`
	// ContextLimit is the current model's context window size reported by the
	// agent (ACP usage_update.size). 0 means this event did not include it;
	// keep the runner's default.
	ContextLimit int `json:"contextLimit,omitempty"`
	// ContextUsed is the token count currently occupying the context window,
	// from usage_update.used; it is "window occupancy right now", not the
	// cumulative usage of the whole turn.
	ContextUsed int `json:"contextUsed,omitempty"`
	// HasContext means this Usage carries current window occupancy (usage_update).
	// The usage returned when session/prompt ends is cumulative for the whole
	// turn (multi-step tool calls sum all steps) and must not be used as
	// context occupancy, or long tasks would push the context bar straight to 100%.
	HasContext bool `json:"-"`
	// Model is the actual model id that produced this usage (the model the ACP
	// session actually uses). Propagated internally only, to fix the model
	// label and context window after falling back to the default model.
	Model string `json:"-"`
}

// Adapter is an agent backend.
type Adapter interface {
	// Name is the display name, also used to pick an icon in the UI.
	Name() string
	// Run blocks until completion, failure, or cancellation.
	// Events are emitted via events; the caller is responsible for closing it.
	Run(ctx context.Context, spec Spec, events chan<- Event) error
}

/* ------------------------------------------------------------------ */
/* OpenCode adapter                                                   */
/* ------------------------------------------------------------------ */

// OpenCodeAdapter drives opencode via `opencode run --format json`.
//
// It was chosen as the first adapter because its headless output is
// line-delimited JSON, each event carries a type, and step_finish directly
// includes cost and tokens.cache — exactly what crew cost accounting needs.
type OpenCodeAdapter struct {
	// Bin is the executable path, defaulting to "opencode".
	Bin string
}

func (a *OpenCodeAdapter) Name() string { return "opencode" }

// opencodeEvent is one output line from `opencode run --format json`.
//
// Only the fields we need are decoded: the full structure also has messageID,
// part.id, etc., which are irrelevant to the crew UI.
type opencodeEvent struct {
	Type      string `json:"type"`
	Timestamp int64  `json:"timestamp"`
	SessionID string `json:"sessionID"`
	// Error only has a value when type == "error".
	//
	// This field was previously missing, with the consequence that all
	// provider-level failures were silently dropped: the process exit code was
	// 1 but stderr was empty (the error was in stdout JSON), so callers could
	// only report "exit status 1", leaving users with no idea whether quota
	// ran out, the model did not exist, or the network dropped.
	Error struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
	Part struct {
		Type string `json:"type"`
		Text string `json:"text"`
		Tool string `json:"tool"`
		// State is only meaningful for tool_use.
		State struct {
			Status string          `json:"status"`
			Input  json.RawMessage `json:"input"`
			Output string          `json:"output"`
			Title  string          `json:"title"`
		} `json:"state"`
		// Only present on step-finish.
		Reason string  `json:"reason"`
		Cost   float64 `json:"cost"`
		Tokens struct {
			Input     int `json:"input"`
			Output    int `json:"output"`
			Reasoning int `json:"reasoning"`
			Cache     struct {
				Read  int `json:"read"`
				Write int `json:"write"`
			} `json:"cache"`
		} `json:"tokens"`
	} `json:"part"`
}

// resolveOpenCodeBinary locates the real opencode executable.
//
// Why not exec "opencode" directly: on Windows that is the npm-installed
// opencode.ps1 / opencode.cmd wrapper. The wrapper spawns another shell to
// run the exe under node_modules, and Go's cmd.Dir is lost in that shell —
// observed in practice: the agent wrote files to the caller's directory
// instead of the passed worktree. Locating the exe directly bypasses this wrapper.
func resolveOpenCodeBinary() string {
	if p, err := exec.LookPath("opencode"); err == nil {
		// LookPath on Windows may return .cmd/.ps1 or an exe.
		// Accept only exe: the rest are wrappers.
		if strings.HasSuffix(strings.ToLower(p), ".exe") {
			return p
		}
		// The real exe is usually right next to the wrapper.
		dir := filepath.Dir(p)
		candidates := []string{
			filepath.Join(dir, "node_modules", "@opencode", "cli", "bin", "opencode.exe"),
			filepath.Join(dir, "node_modules", "opencode-ai", "bin", "opencode.exe"),
		}
		for _, c := range candidates {
			if _, err := os.Stat(c); err == nil {
				return c
			}
		}
	}
	return "opencode"
}

func (a *OpenCodeAdapter) Run(ctx context.Context, spec Spec, events chan<- Event) error {
	bin := a.Bin
	if bin == "" {
		bin = resolveOpenCodeBinary()
	}

	args := []string{"run", "--format", "json", "--auto"}
	// --standalone makes the CLI start its own private server instead of
	// connecting to the persistent background one. The persistent server has
	// its own working directory; without this flag the agent writes there
	// instead of the worktree we passed.
	args = append(args, "--standalone")
	if spec.Model != "" {
		args = append(args, "--model", spec.Model)
	}
	if spec.Title != "" {
		args = append(args, "--title", spec.Title)
	}
	// Archive: scripted runs should not appear in the user's session list,
	// otherwise a few crew runs would flood the list.
	args = append(args, "--archived")
	args = append(args, spec.Prompt)

	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = spec.Workdir
	// Do not pop up a console window. Anser is a GUI app, and Windows
	// allocates a new visible console when launching console programs like
	// opencode.exe.
	hideWindow(cmd)
	// PWD must be set as well, otherwise opencode writes to the caller's
	// directory.
	//
	// Reason: opencode determines the "working directory" from the PWD
	// environment variable, not the process's real CWD. In PowerShell,
	// Set-Location updates $env:PWD synchronously, so manual runs always work;
	// exec.Command's Dir only changes CWD and leaves PWD alone, so the agent
	// wrote files to Anser's own startup directory (observed: the project root).
	//
	// This pitfall is hard to see from symptoms — tool calls succeed, output
	// looks normal, only the files appear in the wrong place. So set both here.
	cmd.Env = append(os.Environ(), "PWD="+spec.Workdir, "OLDPWD="+spec.Workdir)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("opencode: stdout: %w", err)
	}
	// Collect stderr separately: the real cause of failures is almost always
	// here, while stdout only has a partial JSON event stream.
	var stderrBuf strings.Builder
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("opencode: start: %w", err)
	}

	// Read line by line. opencode's --format json is NDJSON:
	// one complete object per line, no streaming parser needed.
	scanner := bufio.NewScanner(stdout)
	// Tool output can be long (full stdout of a shell command); the default
	// 64KB limit would truncate it, so allow 8MB.
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var ev opencodeEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			// One bad line should not abort the whole turn: opencode
			// occasionally mixes non-JSON notice lines into stdout. Just skip it.
			continue
		}
		for _, out := range translateOpenCode(&ev) {
			select {
			case events <- out:
			case <-ctx.Done():
				_ = cmd.Wait()
				return ctx.Err()
			}
		}
	}

	// Wait must be called after reading finishes, otherwise the pipe may deadlock.
	waitErr := cmd.Wait()
	if waitErr != nil {
		msg := strings.TrimSpace(stderrBuf.String())
		if msg == "" {
			msg = waitErr.Error()
		}
		return fmt.Errorf("opencode: %s", msg)
	}
	if err := scanner.Err(); err != nil && err != io.EOF {
		return fmt.Errorf("opencode: read: %w", err)
	}
	return nil
}

// translateOpenCode translates one opencode event into 0..n crew events.
func translateOpenCode(ev *opencodeEvent) []Event {
	switch ev.Type {
	case "text":
		if ev.Part.Text == "" {
			return nil
		}
		return []Event{{Kind: EventText, Text: ev.Part.Text}}

	case "error":
		// Provider-level failure: quota exhausted, model not found, network dropped.
		//
		// Must be translated. Such errors appear only in stdout JSON while
		// stderr is empty — if skipped, upper layers can only report
		// "exit status 1", which is useless to the user.
		msg := ev.Error.Message
		if msg == "" {
			msg = ev.Error.Type
		}
		if msg == "" {
			msg = "agent 报了一个未说明的错误"
		}
		return []Event{{Kind: EventError, Err: fmt.Errorf("%s", msg)}}

	case "tool_use":
		sub := detectSubagentTool(ev.Part.Tool, firstNonEmpty(ev.Part.State.Title, ev.Part.Tool), ev.Part.State.Input)
		tc := &ToolCall{
			Name: ev.Part.Tool,
			// Title is opencode's own short description; fall back to the tool name if absent.
			Title:  firstNonEmpty(ev.Part.State.Title, ev.Part.Tool),
			Detail: toolDetail(ev.Part.Tool, ev.Part.State.Input),
			// status "completed" means this call has finished.
			Done: ev.Part.State.Status == "completed",
			OK:   ev.Part.State.Status == "completed",
		}
		if toolOutputEligible(tc.Name) {
			tc.Output = normalizeToolOutput(ev.Part.State.Output)
		}
		if sub.IsSubagent {
			tc.IsSubagent = true
			tc.SubagentName = sub.Name
			tc.SubagentTask = sub.Task
		}
		return []Event{{Kind: EventTool, Tool: tc}}

	case "step_finish":
		return []Event{{
			Kind: EventStep,
			Usage: &Usage{
				Input:     ev.Part.Tokens.Input,
				Output:    ev.Part.Tokens.Output,
				Reasoning: ev.Part.Tokens.Reasoning,
				CacheRead: ev.Part.Tokens.Cache.Read,
				Total:     ev.Part.Tokens.Input + ev.Part.Tokens.Output + ev.Part.Tokens.Reasoning,
				Cost:      ev.Part.Cost,
			},
		}}
	}
	return nil
}

// toolDetail extracts the most informative item from the tool parameters.
//
// The card only has room for one line, so pick one field by tool type:
// file tools give a path, shell gives a command. Picking the wrong field
// would show a blob of JSON on the card.
func toolDetail(tool string, raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return ""
	}
	pick := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := m[k].(string); ok && v != "" {
				return v
			}
		}
		return ""
	}
	switch tool {
	case "shell", "bash":
		return pick("command", "description")
	case "read", "write", "edit", "patch":
		return pick("path", "filePath", "file_path", "file")
	case "grep", "glob":
		return pick("pattern", "query")
	case "webfetch", "fetch":
		return pick("url")
	}
	// Unknown tool: fall back to common field names; better than showing nothing.
	return pick("path", "command", "pattern", "query", "url", "name")
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// Ensure the interface is implemented; catches signature drift at compile time.
var _ Adapter = (*OpenCodeAdapter)(nil)
