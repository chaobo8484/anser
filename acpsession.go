package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"regexp"
	"strings"
	"sync"
	"time"
)

// ACP session layer: translates ACP session/update notifications into crew Events.
//
// The point of this layer is "so upper layers do not need to know about ACP". Both the chat page
// and crew consume the Event stream; switching to ACP only replaced the lower layer, so upper-layer code need not change.

// acpPromptTimeout is the timeout for one turn.
//
// Much longer than ordinary requests: a full generation can take minutes. But it cannot be omitted —
// observed that when the default model is unavailable, session/prompt hangs forever, neither erroring nor returning.
const acpPromptTimeout = 10 * time.Minute

// acpSession is an ACP session.
//
// Kept separate from acpClient: the client handles the connection and JSON-RPC send/receive;
// the session handles one concrete conversation (which sessionId, which model, how events are translated).
type acpSession struct {
	client *acpClient
	// sessionID is returned by session/new.
	sessionID string
	// workdir is the session's working directory.
	workdir string
	// model is the current model. Empty means use the agent's default.
	model string
	// effort is the current reasoning effort. Empty means use the agent's default level.
	effort string
	// subagents indicates this session declared ACP native child-session support; before Prompt ends
	// it waits for still-running background subagents to finish pushing their state.
	subagents bool
}

// acpNewSession creates a session and sets the model.
//
// Why the model must be set explicitly: observed that opencode's default model (currentValue in
// configOptions) may be unavailable in the current environment, in which case session/prompt hangs
// forever — no error, no return, no timeout. This is a very subtle pitfall, so callers are required
// to provide a model or explicitly accept the default.
func acpNewSession(ctx context.Context, workdir, agent, model string, handler acpHandler, opts ...acpClientOptions) (*acpSession, error) {
	client, err := newACPClient(ctx, workdir, agent, handler, opts...)
	if err != nil {
		return nil, err
	}

	mcpServers := []any{}
	if len(opts) > 0 && len(opts[0].MCPServers) > 0 {
		mcpServers = opts[0].MCPServers
	}
	res, err := client.call(ctx, "session/new", map[string]any{
		"cwd":        workdir,
		"mcpServers": mcpServers,
	})
	if err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("创建会话失败: %w", err)
	}

	var newRes struct {
		SessionID     string `json:"sessionId"`
		ConfigOptions []struct {
			ID           string `json:"id"`
			CurrentValue string `json:"currentValue"`
			Options      []struct {
				Value string `json:"value"`
				Name  string `json:"name"`
			} `json:"options"`
		} `json:"configOptions"`
	}
	if err := json.Unmarshal(res, &newRes); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("解析会话响应失败: %w", err)
	}
	if newRes.SessionID == "" {
		_ = client.Close()
		return nil, fmt.Errorf("会话没有返回 id")
	}

	s := &acpSession{
		client:    client,
		sessionID: newRes.SessionID,
		workdir:   workdir,
		subagents: len(opts) > 0 && opts[0].Subagents,
	}

	// Let the client know its session id too — it needs it when dispatching updates
	// to decide which session a message belongs to.
	client.mu.Lock()
	client.sessionID = newRes.SessionID
	client.mu.Unlock()

	/* Model values this agent accepts, and the default it chose for itself.
	 *
	 * Crew definitions store "model names available at save time", while providers retire models
	 * (observed: hy4flash-free on magpie disappeared). Passing an old name straight to
	 * set_config_option makes the whole session fail with "model not found" — one delisted model
	 * would stop the entire Crew from running, too costly. So compare against the available list
	 * first: if the name is no longer listed, fall back to the agent's default model. */
	available := map[string]bool{}
	current := ""
	for _, opt := range newRes.ConfigOptions {
		if opt.ID != "model" {
			continue
		}
		current = strings.TrimSpace(opt.CurrentValue)
		for _, v := range opt.Options {
			if value := strings.TrimSpace(v.Value); value != "" {
				available[value] = true
			}
		}
		break
	}

	want := strings.TrimSpace(model)
	if want != "" && len(available) > 0 && !available[want] {
		log.Printf("acp: 模型 %q 已不可用，改用 agent 默认模型 %q", want, current)
		want = ""
	}
	if want != "" {
		if err := s.setModel(ctx, want); err != nil {
			if current == "" || current == want {
				_ = client.Close()
				return nil, err
			}
			log.Printf("acp: 设置模型 %q 失败（%v），改用 agent 默认模型 %q", want, err, current)
			want = ""
		}
	}
	if want == "" {
		// session/new already created the session using the agent's current value; no need to set it again.
		s.model = current
	}

	return s, nil
}

// setModel switches the model.
func (s *acpSession) setModel(ctx context.Context, model string) error {
	_, err := s.client.call(ctx, "session/set_config_option", map[string]any{
		"sessionId": s.sessionID,
		"configId":  "model",
		"value":     model,
	})
	if err != nil {
		return fmt.Errorf("设置模型 %q 失败: %w", model, err)
	}
	s.model = model
	return nil
}

// setEffort switches reasoning effort.
//
// configID is chosen by the agent (opencode / Claude use "effort", Codex uses
// "reasoning_effort"), so the caller passes it in — the session itself does not know
// which agent's naming applies.
//
// An empty value means "use the agent's default level": do not call ACP, just clear the record.
func (s *acpSession) setEffort(ctx context.Context, configID, value string) error {
	value = strings.TrimSpace(value)
	if configID == "" || value == "" {
		s.effort = ""
		return nil
	}
	_, err := s.client.call(ctx, "session/set_config_option", map[string]any{
		"sessionId": s.sessionID,
		"configId":  configID,
		"value":     value,
	})
	if err != nil {
		return fmt.Errorf("设置推理强度 %q 失败: %w", value, err)
	}
	s.effort = value
	return nil
}

// Prompt sends one turn of messages and pushes events to events.
//
// events is closed by the caller — not closed here, because a session can run multiple turns.
func (s *acpSession) Prompt(ctx context.Context, text string, events chan<- Event) error {
	// First register the listener that forwards session/update.
	//
	// Why register now instead of at construction: Prompt is the only operation that produces
	// updates, and keeping a listener attached early would cost overhead while idle.
	//
	// pendingTools accumulates tool info by toolCallId: ACP agents such as opencode often only
	// provide title/kind on tool_call, while the in_progress tool_call_update carries rawInput
	// (path/pattern/command/code), and on completion rawInput becomes empty again. Accumulating
	// lets us put "which file was read, which line, what was searched, which MCP/plugin was called"
	// into the activity description, and know the concrete capability inside execute.
	pendingTools := map[string]*acpToolMeta{}
	subagents := newACPSubagentTracker(s.sessionID, s.workdir)
	stop := s.client.onUpdate(func(update acpUpdate) {
		if subEvents, handled := subagents.handle(update); handled {
			for _, ev := range subEvents {
				select {
				case events <- ev:
				case <-ctx.Done():
					return
				}
			}
			return
		}
		id := strings.TrimSpace(update.ToolCallID)
		if id != "" {
			meta := acpToolMetaFromUpdate(update)
			if cur := pendingTools[id]; cur != nil {
				cur.merge(meta)
			} else {
				pendingTools[id] = &meta
			}
		}
		for _, ev := range translateACPUpdate(update) {
			if ev.Usage != nil {
				// The model actually in effect on this connection (may fall back to the default
				// because the requested model is unavailable). The upper layer uses this to correct the context window and model label.
				ev.Usage.Model = s.model
			}
			if ev.Tool != nil && ev.Tool.ID != "" {
				if meta := pendingTools[ev.Tool.ID]; meta != nil {
					meta.apply(ev.Tool)
				}
				if ev.Tool.Done {
					delete(pendingTools, ev.Tool.ID)
				}
			}
			select {
			case events <- ev:
			case <-ctx.Done():
				return
			}
		}
		// in_progress itself does not emit a terminal event (avoid two flickering cards in the UI),
		// but push the file/search term/command/MCP capability currently being worked on to the
		// activity row so the user sees the concrete action during execution.
		if update.SessionUpdate == "tool_call_update" &&
			strings.EqualFold(strings.TrimSpace(update.Status), "in_progress") && id != "" {
			if meta := pendingTools[id]; meta != nil &&
				(meta.hasActivity() || strings.TrimSpace(meta.Output) != "") {
				tc := &ToolCall{ID: id, Done: false}
				meta.apply(tc)
				select {
				case events <- Event{Kind: EventTool, Tool: tc}:
				case <-ctx.Done():
					return
				}
			}
		}
	})
	defer stop()

	// The session/prompt response only returns when the whole turn ends, so use a longer timeout.
	// Intermediate text is pushed via session/update.
	res, err := s.client.callWithTimeout(ctx, "session/prompt", map[string]any{
		"sessionId": s.sessionID,
		"prompt": []any{
			map[string]any{"type": "text", "text": text},
		},
	}, acpPromptTimeout)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("发送消息失败: %w", err)
	}

	var promptRes struct {
		StopReason string `json:"stopReason"`
		Usage      struct {
			InputTokens  int `json:"inputTokens"`
			OutputTokens int `json:"outputTokens"`
			TotalTokens  int `json:"totalTokens"`
			CachedRead   int `json:"cachedReadTokens"`
			Size         int `json:"size"`
		} `json:"usage"`
	}
	_ = json.Unmarshal(res, &promptRes)

	// Emit usage as the last event — the chat page does not display it yet,
	// but crew cost accounting and budget guardrails need it.
	if promptRes.Usage.TotalTokens > 0 || promptRes.Usage.InputTokens > 0 || promptRes.Usage.OutputTokens > 0 {
		total := promptRes.Usage.TotalTokens
		if total <= 0 {
			total = promptRes.Usage.InputTokens + promptRes.Usage.OutputTokens
		}
		select {
		case events <- Event{
			Kind: EventStep,
			Usage: &Usage{
				Input:        promptRes.Usage.InputTokens,
				Output:       promptRes.Usage.OutputTokens,
				CacheRead:    promptRes.Usage.CachedRead,
				Total:        total,
				ContextLimit: promptRes.Usage.Size,
				Model:        s.model,
			},
		}:
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	// Abnormal endings must be reported.
	switch promptRes.StopReason {
	case "end_turn", "cancelled", "":
		// Normal end, or cancelled (cancellation is not an error).
	case "max_tokens":
		return fmt.Errorf("达到 token 上限")
	case "refusal":
		return fmt.Errorf("agent 拒绝了这次请求")
	case "max_turn_requests":
		return fmt.Errorf("达到最大轮次")
	}

	// Under ACP v1 the parent turn's prompt response returns before background subagents finish,
	// but child-session updates keep arriving on the same connection. Keep listening here and end
	// the turn only after running subagents reach idle, so subagent cards receive later state.
	if s.subagents && promptRes.StopReason != "cancelled" && ctx.Err() == nil && subagents.activeCount() > 0 {
		drainTimer := time.NewTimer(5 * time.Minute)
		ticker := time.NewTicker(100 * time.Millisecond)
		defer drainTimer.Stop()
		defer ticker.Stop()
	drain:
		for subagents.activeCount() > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-drainTimer.C:
				break drain
			case <-ticker.C:
			}
		}
	}

	return nil
}

// Cancel cancels the current turn.
//
// Uses protocol-level session/cancel, not killing the process — killing the process loses the
// session; the next turn would have to rebuild it, and the context would be gone with it.
func (s *acpSession) Cancel(ctx context.Context) error {
	return s.client.notify("session/cancel", map[string]any{
		"sessionId": s.sessionID,
	})
}

// CancelSubagent cancels the in-progress turn of an ACP native subagent without affecting the parent session.
func (s *acpSession) CancelSubagent(childSessionID string) error {
	childSessionID = strings.TrimSpace(childSessionID)
	if childSessionID == "" || strings.HasPrefix(childSessionID, "tool:") {
		return fmt.Errorf("该子代理来自工具调用，暂不支持单独停止")
	}
	if s == nil || s.client == nil {
		return fmt.Errorf("当前没有可停止的子代理")
	}
	return s.client.notify("session/cancel", map[string]any{
		"sessionId": childSessionID,
	})
}

// Close closes the session.
//
// Waits for the process to actually exit. On Windows the agent may briefly hold handles to the
// working directory after closing, so wait a little longer here — otherwise caller directory cleanup fails.
func (s *acpSession) Close() error {
	if s == nil {
		return nil
	}
	if s.client == nil {
		return nil
	}
	err := s.client.Close()
	// Give the OS a moment to release directory handles. This wait happens once at close,
	// so it does not affect the user experience, but it makes "delete directory right after close" reliable.
	time.Sleep(150 * time.Millisecond)
	return err
}

/* ------------------------------------------------------------------ */
/* Native subagent child sessions                                      */
/* ------------------------------------------------------------------ */

// acpSubagentTracker maintains display state for native subagents (child sessions) in one ACP session.
//
// After the client declares clientCapabilities.subagents, Claude Code / Codex represent subagents as
// separate child sessions: the parent receives a subagent_update announcement, then that child
// session's updates are pushed with its own sessionId. This folds that info into EventSubagent;
// child text/usage is not merged into the parent, to avoid polluting member reports and context.
type acpSubagentTracker struct {
	mu            sync.Mutex
	rootSessionID string
	workdir       string
	agents        map[string]*acpSubagentState
	childTools    map[string]*acpToolMeta
}

// activeCount returns the number of subagents still running in the foreground (running / requires_action).
func (t *acpSubagentTracker) activeCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := 0
	for _, meta := range t.agents {
		switch strings.ToLower(strings.TrimSpace(meta.State)) {
		case "running", "requires_action":
			n++
		}
	}
	return n
}

type acpSubagentState struct {
	Title       string
	Description string
	State       string
	StopReason  string
	Error       string
	Activity    string
}

type acpSubagentStateUpdate struct {
	State      string          `json:"state"`
	StopReason string          `json:"stopReason"`
	Error      json.RawMessage `json:"error"`
}

func newACPSubagentTracker(rootSessionID, workdir string) *acpSubagentTracker {
	return &acpSubagentTracker{
		rootSessionID: rootSessionID,
		workdir:       workdir,
		agents:        map[string]*acpSubagentState{},
		childTools:    map[string]*acpToolMeta{},
	}
}

func (t *acpSubagentTracker) event(id string, meta *acpSubagentState) Event {
	u := &SubagentUpdate{ID: id}
	if meta != nil {
		u.Title = meta.Title
		u.Description = meta.Description
		u.State = meta.State
		u.StopReason = meta.StopReason
		u.Error = meta.Error
		u.Activity = meta.Activity
	}
	return Event{Kind: EventSubagent, Subagent: u}
}

func acpSubagentErrorText(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var obj struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(trimmed, &obj) == nil && strings.TrimSpace(obj.Message) != "" {
		return strings.TrimSpace(obj.Message)
	}
	var s string
	if json.Unmarshal(trimmed, &s) == nil {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(string(trimmed))
}

// handle processes subagent-related updates. handled=false means this update belongs to the main
// session and still goes through translateACPUpdate's ordinary translation logic.
func (t *acpSubagentTracker) handle(update acpUpdate) (events []Event, handled bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if update.SessionUpdate == "subagent_update" {
		id := strings.TrimSpace(update.ChildSessionID)
		if id == "" {
			return nil, true
		}
		meta := t.agents[id]
		if meta == nil {
			meta = &acpSubagentState{}
			t.agents[id] = meta
		}
		if title := strings.TrimSpace(update.Title); title != "" {
			meta.Title = title
		}
		if desc := strings.TrimSpace(update.Description); desc != "" {
			meta.Description = desc
		}
		if raw := bytes.TrimSpace(update.SubagentState); len(raw) > 0 {
			if bytes.Equal(raw, []byte("null")) {
				meta.State, meta.StopReason, meta.Error = "", "", ""
			} else {
				var st acpSubagentStateUpdate
				if json.Unmarshal(raw, &st) == nil {
					meta.State = strings.ToLower(strings.TrimSpace(st.State))
					meta.StopReason = strings.ToLower(strings.TrimSpace(st.StopReason))
					meta.Error = acpSubagentErrorText(st.Error)
					if meta.State == "idle" || meta.State == "requires_action" || meta.State == "unknown" {
						// Terminal/waiting activity rows are conveyed by the state itself; do not keep the previous tool name.
						meta.Activity = ""
					}
				}
			}
		}
		return []Event{t.event(id, meta)}, true
	}

	owner := strings.TrimSpace(update.OwnerSessionID)
	if owner == "" || owner == t.rootSessionID {
		return nil, false
	}

	// Child session text, reasoning, and usage are not merged into the parent; only tool calls
	// are folded into the subagent card's activity row.
	switch update.SessionUpdate {
	case "tool_call", "tool_call_update":
		toolID := strings.TrimSpace(update.ToolCallID)
		meta := t.agents[owner]
		if toolID == "" || meta == nil {
			return nil, true
		}
		key := owner + "|" + toolID
		part := acpToolMetaFromUpdate(update)
		cur := t.childTools[key]
		if cur == nil {
			cur = &part
			t.childTools[key] = cur
		} else {
			cur.merge(part)
		}
		tc := &ToolCall{ID: toolID}
		cur.apply(tc)
		if cur.hasActivity() {
			meta.Activity = crewToolActivity(tc, t.workdir)
		}
		if meta.State == "" {
			meta.State = "running"
		}
		if update.SessionUpdate == "tool_call_update" &&
			(strings.EqualFold(update.Status, "completed") || strings.EqualFold(update.Status, "failed")) {
			delete(t.childTools, key)
		}
		return []Event{t.event(owner, meta)}, true
	}
	return nil, true
}

/* ------------------------------------------------------------------ */
/* Translating session/update                                          */
/* ------------------------------------------------------------------ */

// acpContent is the content field in an update.
//
// Made a named type instead of an anonymous struct: tests must be able to construct it.
// Anonymous struct fields cannot be initialized outside the package, and the regression test
// "merging multiple chunks must not crash" needs to build multi-part content.
type acpContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
	// tool_call_update's content is an array (text/diff entries), unlike a message chunk's
	// object shape; UnmarshalJSON parses arrays into this field so the whole update is not
	// dropped on a type mismatch.
	Items []acpToolContent `json:"-"`
}

type acpToolContent struct {
	Type    string     `json:"type"`
	Content acpContent `json:"content"`
	Path    string     `json:"path"`
	OldText string     `json:"oldText"`
	NewText string     `json:"newText"`
}

type acpToolLocation struct {
	Path string `json:"path"`
}

func (c *acpContent) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	if trimmed[0] == '[' {
		var items []acpToolContent
		if err := json.Unmarshal([]byte(trimmed), &items); err != nil {
			return err
		}
		c.Items = items
		return nil
	}
	type plain acpContent
	var p plain
	if err := json.Unmarshal([]byte(trimmed), &p); err != nil {
		return err
	}
	*c = acpContent(p)
	return nil
}

// acpUpdate is the update field in a session/update notification.
//
// Field names follow ACP spec v1, with compatibility for several opencode extension fields:
// the spec's usage_update has only used/size/cost, while opencode additionally carries
// inputTokens/outputTokens/cacheTokens — use them when present, otherwise fall back to used.
type acpUpdate struct {
	SessionUpdate string `json:"sessionUpdate"`
	// MessageID identifies a message. The same message is split into many chunks
	// (user_message_chunk / agent_message_chunk); loading history must merge by it,
	// otherwise one sentence is split into dozens of entries.
	MessageID string `json:"messageId"`
	// Used by agent_message_chunk / agent_thought_chunk.
	Content acpContent `json:"content"`
	// Used by tool_call / tool_call_update.
	ToolCallID string `json:"toolCallId"`
	// Name is the canonical tool name carried by newer ACP tool calls (both Claude Code / Codex
	// provide it, e.g. Read / Bash / exec_command / apply_patch). Older opencode does not send
	// this field; keep inferring from title/kind.
	Name string `json:"name"`
	// Meta carries agent extension info; Claude Code keeps the original tool name in
	// _meta.claudeCode.toolName (especially important for incremental tool_call_update).
	Meta json.RawMessage `json:"_meta"`
	// Locations are file locations declared by an ACP tool call; Codex file-modification tools
	// have no rawInput, so paths and diffs are in locations / content.
	Locations []acpToolLocation `json:"locations"`
	Title     string            `json:"title"`
	Kind      string            `json:"kind"`
	Status    string            `json:"status"`
	RawInput  json.RawMessage   `json:"rawInput"`
	RawOutput json.RawMessage   `json:"rawOutput"`
	// OwnerSessionID is the session id this session/update notification belongs to (from the
	// envelope's params.sessionId, not inside the update object). Used to distinguish main vs child sessions.
	OwnerSessionID string `json:"-"`
	// For subagent_update: the announced child session id and role description.
	ChildSessionID string          `json:"sessionId"`
	Description    string          `json:"description"`
	SubagentState  json.RawMessage `json:"state"`
	// For usage_update (spec fields).
	Used int `json:"used"`
	Size int `json:"size"`
	Cost *struct {
		Amount   float64 `json:"amount"`
		Currency string  `json:"currency"`
	} `json:"cost"`
	// opencode extension fields on usage_update.
	InputTokens  *int    `json:"inputTokens"`
	OutputTokens *int    `json:"outputTokens"`
	CacheTokens  *int    `json:"cacheTokens"`
	CostUSD      float64 `json:"costUsd"`
	Model        string  `json:"model"`
	// For notice.
	Notice string `json:"notice"`
}

// translateACPUpdate translates one update into 0..n Events.
//
// Mapping follows ACP spec v1 and was verified against real opencode.
func translateACPUpdate(u acpUpdate) []Event {
	switch u.SessionUpdate {
	case "agent_message_chunk":
		// This is the only type that needs to reach the chat page.
		// Drop empty text: a valid envelope with no displayable content.
		if u.Content.Text == "" {
			return nil
		}
		return []Event{{Kind: EventText, Text: u.Content.Text}}

	case "agent_thought_chunk":
		// Reasoning process. It is not part of the body text (see EventThinking's comment),
		// but must be sent to upper layers — the chat page uses it to show "thinking",
		// and crew uses it to update the activity description.
		if u.Content.Text == "" {
			return nil
		}
		return []Event{{Kind: EventThinking, Text: u.Content.Text}}

	case "tool_call":
		tc := &ToolCall{
			ID:          u.ToolCallID,
			Done:        false,
			ContextText: string(u.RawInput),
		}
		meta := acpToolMetaFromUpdate(u)
		meta.apply(tc)
		if tc.Name == "" {
			tc.Name = "tool"
		}
		return []Event{{Kind: EventTool, Tool: tc}}

	case "tool_call_update":
		// Only terminal states produce events. Intermediate states like in_progress are dropped —
		// emitting every one would make the UI flicker.
		if u.Status != "completed" && u.Status != "failed" {
			return nil
		}
		var contextText strings.Builder
		for _, item := range u.Content.Items {
			if text := item.Content.Text; text != "" {
				contextText.WriteString(text)
				contextText.WriteByte('\n')
			}
			if text := item.OldText; text != "" {
				contextText.WriteString(text)
				contextText.WriteByte('\n')
			}
			if text := item.NewText; text != "" {
				contextText.WriteString(text)
				contextText.WriteByte('\n')
			}
		}
		if contextText.Len() == 0 && len(u.RawOutput) > 0 {
			contextText.Write(u.RawOutput)
		}
		tc := &ToolCall{
			ID:          u.ToolCallID,
			Done:        true,
			OK:          u.Status == "completed",
			ContextText: contextText.String(),
		}
		meta := acpToolMetaFromUpdate(u)
		meta.apply(tc)
		if tc.Name == "" {
			tc.Name = "tool"
		}
		return []Event{{Kind: EventTool, Tool: tc}}

	case "usage_update":
		// The spec only has used/size/cost; opencode also sends inputTokens etc.
		// Use exact values when extension fields exist, otherwise fall back to used.
		usage := &Usage{}
		if u.InputTokens != nil {
			usage.Input = *u.InputTokens
		} else {
			usage.Input = u.Used
		}
		if u.OutputTokens != nil {
			usage.Output = *u.OutputTokens
		}
		if u.CacheTokens != nil {
			usage.CacheRead = *u.CacheTokens
		}
		if u.Cost != nil {
			usage.Cost = u.Cost.Amount
		} else if u.CostUSD != 0 {
			usage.Cost = u.CostUSD
		}
		if u.Size > 0 {
			usage.ContextLimit = u.Size
		}
		usage.HasContext = true
		usage.ContextUsed = u.Used
		if usage.ContextUsed == 0 && usage.Input+usage.CacheRead > 0 {
			usage.ContextUsed = usage.Input + usage.CacheRead
		}
		return []Event{{Kind: EventStep, Usage: usage}}

	case "notice":
		// Agent notices (e.g. "context compacted").
		// Send as ordinary text to the chat page — the user should see this kind of info.
		if u.Notice == "" {
			return nil
		}
		return []Event{{Kind: EventText, Text: "\n\n> " + u.Notice + "\n\n"}}
	}

	// Everything else (plan, available_commands, session_info, compaction, etc.) is unused by the chat page; ignore.
	return nil
}

/* ------------------------------------------------------------------ */
/* Recognizing MCP / plugin calls                                      */
/* ------------------------------------------------------------------ */

// builtinACPToolNames are opencode (and common ACP agents') built-in tool names.
// They do not appear in the MCP/plugin icon row at the card footer; only external capabilities do.
var builtinACPToolNames = map[string]bool{
	"search": true, "read": true, "write": true, "edit": true,
	"bash": true, "glob": true, "grep": true, "webfetch": true,
	"fetch": true, "web_fetch": true, "websearch": true, "web_search": true,
	"shell": true, "execute": true, "opencode": true, "patch": true,
	"multiedit": true, "apply_patch": true, "task": true,
	"todowrite": true, "todoread": true, "question": true,
	"askuserquestion": true, "request_user_input": true,
	"skill": true, "invalid": true, "lsp": true, "list": true,
	"other": true, "tool": true, "code": true,
	// Claude Code / Codex tool names (lowercased).
	"read_file": true, "readfile": true, "write_file": true, "writefile": true,
	"edit_file": true, "editfile": true, "multi_edit": true,
	"notebookedit": true, "notebook_edit": true,
	"exec_command": true, "write_stdin": true, "run_command": true,
	"list_files": true, "listfiles": true, "todo_write": true,
	"merge_file": true,
}

// acpToolAliases normalizes each agent's raw tool names to the standard names understood by
// the UI / activity row. opencode already uses standard names; this mainly fills in Claude Code and Codex.
var acpToolAliases = map[string]string{
	"read": "read", "readfile": "read", "read_file": "read", "view": "read",
	"write": "write", "writefile": "write", "write_file": "write",
	"create_file": "write", "createfile": "write", "save_file": "write",
	"edit": "edit", "editfile": "edit", "edit_file": "edit",
	"str_replace": "edit", "replace": "edit",
	"notebookedit": "edit", "notebook_edit": "edit",
	"multiedit": "multiedit", "multi_edit": "multiedit",
	"bash": "bash", "shell": "shell", "execute": "execute",
	"terminal": "shell", "exec": "shell",
	"exec_command": "shell", "execcommand": "shell",
	"write_stdin": "shell", "writestdin": "shell",
	"run_command": "shell", "runcommand": "shell",
	"grep": "grep", "search": "search",
	"glob": "glob", "find": "glob",
	"list": "list", "list_files": "list", "listfiles": "list", "ls": "list",
	"webfetch": "webfetch", "web_fetch": "webfetch", "fetch": "webfetch",
	"websearch": "websearch", "web_search": "websearch",
	"task": "task", "agent": "task", "subagent": "task",
	"question": "question", "askuserquestion": "askuserquestion",
	"request_user_input": "request_user_input",
	"todowrite":          "todowrite", "todo_write": "todowrite",
	"todoread": "todoread", "todo_read": "todoread",
	"apply_patch": "apply_patch", "applypatch": "apply_patch",
	"patch": "patch", "skill": "skill",
	"merge_file": "edit", "mergefile": "edit",
}

func normalizeACPToolName(raw string) string {
	name := strings.TrimSpace(raw)
	if name == "" {
		return ""
	}
	low := strings.ToLower(name)
	if strings.HasPrefix(low, "mcp__") {
		return name
	}
	if canon, ok := acpToolAliases[low]; ok {
		return canon
	}
	key := strings.NewReplacer(" ", "_", "-", "_", ".", "_").Replace(low)
	if canon, ok := acpToolAliases[key]; ok {
		return canon
	}
	return name
}

// effectiveToolName gets the raw tool name the agent provided in name or _meta.claudeCode.toolName;
// returns empty when neither is present, letting callers fall back to title / kind inference.
func (u acpUpdate) effectiveToolName() string {
	if name := strings.TrimSpace(u.Name); name != "" {
		return name
	}
	if len(u.Meta) > 0 {
		var meta struct {
			ClaudeCode struct {
				ToolName string `json:"toolName"`
			} `json:"claudeCode"`
		}
		if json.Unmarshal(u.Meta, &meta) == nil {
			if name := strings.TrimSpace(meta.ClaudeCode.ToolName); name != "" {
				return name
			}
		}
	}
	return ""
}

var (
	acpPluginToolsDotRe = regexp.MustCompile(`tools\s*\.\s*([A-Za-z0-9_-]+)`)
	acpPluginToolsIdxRe = regexp.MustCompile(`tools\s*\[\s*["']([A-Za-z0-9_-]+)["']\s*\]`)
	acpPluginMCPServer  = regexp.MustCompile(`server\s*:\s*["']([A-Za-z0-9_-]+)["']`)
	acpPluginMCPPrefix  = regexp.MustCompile(`(?i)\bmcp__([A-Za-z0-9_-]+)__`)
)

// mergePluginNames merges two capability name lists, preserving first-seen order and deduplicating.
func mergePluginNames(dst, src []string) []string {
	if len(src) == 0 {
		return dst
	}
	seen := make(map[string]bool, len(dst)+len(src))
	out := make([]string, 0, len(dst)+len(src))
	for _, name := range dst {
		key := strings.ToLower(strings.TrimSpace(name))
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, strings.TrimSpace(name))
	}
	for _, name := range src {
		name = strings.TrimSpace(name)
		key := strings.ToLower(name)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, name)
	}
	return out
}

var acpCodeToolCallRe = regexp.MustCompile(`tools\s*\.\s*([A-Za-z0-9_-]+)\s*\.\s*([A-Za-z0-9_$]+)`)

// acpToolMeta is tool info accumulated across tool_call / tool_call_update.
// opencode hands out the name, parameters, and actually invoked capability across pending/in_progress/completed
// stages; only after accumulation can a full activity description be written.
type acpToolMeta struct {
	Name    string
	Title   string
	Detail  string
	Path    string
	Pattern string
	Command string
	URL     string
	Offset  int
	Limit   int
	Plugins []string
	Actions []string
	// Subagent tool calls (task / Task / Agent / spawn_agent, etc.).
	IsSubagent   bool
	SubagentName string
	SubagentTask string
	// Number of changed code lines; HasLineStats distinguishes "no stats" from "stats are 0".
	LinesAdded   int
	LinesRemoved int
	HasLineStats bool
	// Diff is the line-level change content, used by the chat page's CodeDiff card.
	Diff *ToolDiff
	// Output is captured terminal output text for shell-like calls.
	Output string
}

// acpToolName normalizes the tool name.
//
// Priority: ACP name (or _meta.claudeCode.toolName) → title exactly matching a known tool name
// → kind category → raw title. opencode usually omits name and its completed title is the full
// command; Claude Code / Codex send name/toolName, and even when incremental updates omit name
// the _meta still carries the original tool name, so finished titles are no longer mistaken for tool names.
func acpToolName(u acpUpdate) string {
	if raw := strings.TrimSpace(u.effectiveToolName()); raw != "" {
		name := normalizeACPToolName(raw)
		// Codex's command execution tool names are generic (exec_command / shell); if
		// commandActions has already refined it into read or search, use the more specific category.
		switch strings.ToLower(name) {
		case "shell", "execute", "exec_command", "write_stdin", "run_command":
			switch strings.ToLower(strings.TrimSpace(u.Kind)) {
			case "read":
				return "read"
			case "search":
				return "search"
			}
		}
		return name
	}
	title := strings.TrimSpace(u.Title)
	kind := strings.TrimSpace(u.Kind)
	if title != "" && builtinACPToolNames[strings.ToLower(title)] {
		return normalizeACPToolName(title)
	}
	if mapped := normalizeACPToolName(title); mapped != "" && mapped != title {
		return mapped
	}
	if kind != "" && !strings.EqualFold(kind, "other") {
		if mapped := normalizeACPToolName(kind); mapped != "" && mapped != kind {
			return mapped
		}
		return kind
	}
	if title != "" {
		return normalizeACPToolName(title)
	}
	return ""
}

// acpToolTitlePathPattern extracts paths and search terms from tool calls that have no rawInput
// and only a readable title (like Codex), so the timeline does not show just a vague tool name.
var (
	acpTitleReadFileRe   = regexp.MustCompile(`(?i)^Read file '(.+)'$`)
	acpTitleListFilesRe  = regexp.MustCompile(`(?i)^List files in '(.+)'$`)
	acpTitleSearchInRe   = regexp.MustCompile(`(?i)^Search(?: for '([^']*)')? in (.+)$`)
	acpTitleSearchOnlyRe = regexp.MustCompile(`(?i)^Search for '(.+)'$`)
)

func acpToolPathPatternFromTitle(title string) (path, pattern string) {
	title = strings.TrimSpace(title)
	if title == "" {
		return "", ""
	}
	if m := acpTitleReadFileRe.FindStringSubmatch(title); len(m) == 2 {
		return m[1], ""
	}
	if m := acpTitleListFilesRe.FindStringSubmatch(title); len(m) == 2 {
		return m[1], ""
	}
	if m := acpTitleSearchInRe.FindStringSubmatch(title); len(m) == 3 {
		return strings.TrimSpace(strings.Trim(m[2], "'\"")), m[1]
	}
	if m := acpTitleSearchOnlyRe.FindStringSubmatch(title); len(m) == 2 {
		return "", m[1]
	}
	return "", ""
}

func acpJSONString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func acpJSONInt(m map[string]any, key string) int {
	switch v := m[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return 0
}

func (m *acpToolMeta) merge(other acpToolMeta) {
	if other.Name != "" {
		m.Name = other.Name
	}
	if other.Title != "" {
		m.Title = other.Title
	}
	if other.Detail != "" {
		m.Detail = other.Detail
	}
	if other.Path != "" {
		m.Path = other.Path
	}
	if other.Pattern != "" {
		m.Pattern = other.Pattern
	}
	if other.Command != "" {
		m.Command = other.Command
	}
	if other.URL != "" {
		m.URL = other.URL
	}
	if other.Offset != 0 {
		m.Offset = other.Offset
	}
	if other.Limit != 0 {
		m.Limit = other.Limit
	}
	m.Plugins = mergePluginNames(m.Plugins, other.Plugins)
	m.Actions = mergePluginNames(m.Actions, other.Actions)
	if other.IsSubagent {
		m.IsSubagent = true
	}
	if other.SubagentName != "" {
		m.SubagentName = other.SubagentName
	}
	if other.SubagentTask != "" {
		m.SubagentTask = other.SubagentTask
	}
	if other.HasLineStats {
		m.LinesAdded = other.LinesAdded
		m.LinesRemoved = other.LinesRemoved
		m.HasLineStats = true
	}
	if other.Diff != nil {
		m.Diff = other.Diff
	}
	if strings.TrimSpace(other.Output) != "" {
		m.Output = other.Output
	}
}

func (m *acpToolMeta) hasActivity() bool {
	if m == nil {
		return false
	}
	if m.Path != "" || m.Pattern != "" || m.Command != "" || m.URL != "" ||
		len(m.Actions) > 0 || len(m.Plugins) > 0 {
		return true
	}
	name := strings.ToLower(strings.TrimSpace(m.Name))
	return name != "" && name != "tool" && name != "other"
}

func (m *acpToolMeta) apply(t *ToolCall) {
	if m == nil || t == nil {
		return
	}
	if m.Name != "" {
		t.Name = m.Name
	}
	if m.Title != "" {
		t.Title = m.Title
	}
	if m.Detail != "" {
		t.Detail = m.Detail
	}
	if m.Path != "" {
		t.Path = m.Path
	}
	if m.Pattern != "" {
		t.Pattern = m.Pattern
	}
	if m.Command != "" {
		t.Command = m.Command
	}
	if m.URL != "" {
		t.URL = m.URL
	}
	if m.Offset != 0 {
		t.Offset = m.Offset
	}
	if m.Limit != 0 {
		t.Limit = m.Limit
	}
	t.Plugins = mergePluginNames(t.Plugins, m.Plugins)
	t.Actions = mergePluginNames(t.Actions, m.Actions)
	if m.HasLineStats {
		t.LinesAdded = m.LinesAdded
		t.LinesRemoved = m.LinesRemoved
	}
	if m.Diff != nil {
		t.Diff = m.Diff
	}
	if m.Output != "" {
		t.Output = m.Output
	}
	if m.IsSubagent {
		t.IsSubagent = true
	}
	if m.SubagentName != "" {
		t.SubagentName = m.SubagentName
	}
	if m.SubagentTask != "" {
		t.SubagentTask = m.SubagentTask
	}
}

func acpToolMetaFromUpdate(u acpUpdate) acpToolMeta {
	var meta acpToolMeta
	if name := acpToolName(u); name != "" {
		meta.Name = name
	}
	if title := strings.TrimSpace(u.Title); title != "" {
		meta.Title = title
	}
	meta.Detail = acpToolDetail(u.RawInput)
	if len(u.RawInput) > 0 {
		var raw map[string]any
		if json.Unmarshal(u.RawInput, &raw) == nil {
			// Codex's DynamicTool wraps arguments in {"arguments": "..."};
			// parse it to show key info like paths/commands.
			if argsText, ok := raw["arguments"].(string); ok && strings.HasPrefix(strings.TrimSpace(argsText), "{") {
				var nested map[string]any
				if json.Unmarshal([]byte(argsText), &nested) == nil {
					for k, v := range nested {
						if _, exists := raw[k]; !exists {
							raw[k] = v
						}
					}
				}
			}
			meta.Path = acpJSONString(raw, "path", "filePath", "file_path", "filepath", "file", "target", "notebook_path")
			meta.Pattern = acpJSONString(raw, "pattern", "query", "regex")
			meta.Command = acpJSONString(raw, "command", "cmd")
			meta.URL = acpJSONString(raw, "url", "uri")
			meta.Offset = acpJSONInt(raw, "offset")
			meta.Limit = acpJSONInt(raw, "limit")
		}
		if sub := detectSubagentTool(meta.Name, meta.Title, u.RawInput); sub.IsSubagent {
			meta.IsSubagent = true
			meta.SubagentName = sub.Name
			meta.SubagentTask = sub.Task
		}
	}
	// Codex file-modification tools and some permission updates only give paths in locations / content.
	if meta.Path == "" {
		for _, loc := range u.Locations {
			if path := strings.TrimSpace(loc.Path); path != "" {
				meta.Path = path
				break
			}
		}
	}
	if meta.Path == "" {
		for _, item := range u.Content.Items {
			if path := strings.TrimSpace(item.Path); path != "" {
				meta.Path = path
				break
			}
		}
	}
	if path, pattern := acpToolPathPatternFromTitle(u.Title); path != "" || pattern != "" {
		if meta.Path == "" {
			meta.Path = path
		}
		if meta.Pattern == "" {
			meta.Pattern = pattern
		}
	}
	if meta.Detail == "" {
		meta.Detail = firstNonEmpty(meta.Path, meta.Pattern, meta.URL)
	}
	meta.Plugins = collectACPToolPlugins(u)
	meta.Actions = collectACPToolActions(u)
	if a, r, ok := diffStatsFromMetadata(u.RawOutput); ok {
		meta.LinesAdded, meta.LinesRemoved, meta.HasLineStats = a, r, true
	} else if a, r, ok := diffStatsFromContentItems(u.Content.Items); ok {
		meta.LinesAdded, meta.LinesRemoved, meta.HasLineStats = a, r, true
	} else if a, r, ok := diffStatsFromToolInput(meta.Name, u.RawInput); ok {
		meta.LinesAdded, meta.LinesRemoved, meta.HasLineStats = a, r, true
	}
	meta.Diff = diffFromACPUpdate(u, meta.Name)
	if toolOutputEligible(meta.Name) {
		meta.Output = acpToolOutputText(u)
	}
	return meta
}

const maxToolOutputRunes = 24000

// toolOutputEligible limits captured terminal output to shell-like tools so file/search
// results do not bloat event payloads and history storage.
func toolOutputEligible(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "shell", "bash", "execute":
		return true
	default:
		return false
	}
}

func normalizeToolOutput(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.ReplaceAll(s, "\x00", "")
	s = strings.TrimRight(s, "\n")
	if strings.TrimSpace(s) == "" {
		return ""
	}
	return truncateReportRunes(s, maxToolOutputRunes)
}

func acpToolOutputText(u acpUpdate) string {
	var parts []string
	for _, item := range u.Content.Items {
		if text := acpToolContentText(item.Content); text != "" {
			parts = append(parts, text)
		}
	}
	if len(parts) > 0 {
		return normalizeToolOutput(strings.Join(parts, "\n"))
	}
	return normalizeToolOutput(acpRawOutputText(u.RawOutput))
}

func acpToolContentText(c acpContent) string {
	if c.Text != "" {
		return c.Text
	}
	if len(c.Items) == 0 {
		return ""
	}
	parts := make([]string, 0, len(c.Items))
	for _, item := range c.Items {
		if text := acpToolContentText(item.Content); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n")
}

func acpRawOutputTextAny(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []any:
		parts := make([]string, 0, len(x))
		for _, item := range x {
			if text := acpRawOutputTextAny(item); strings.TrimSpace(text) != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, "\n")
	case map[string]any:
		for _, key := range []string{
			"formatted_output", "aggregated_output", "stdout", "stderr",
			"output", "content", "text", "result",
		} {
			if raw, ok := x[key]; ok {
				if text := acpRawOutputTextAny(raw); strings.TrimSpace(text) != "" {
					return text
				}
			}
		}
	}
	return ""
}

func acpRawOutputText(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	if m, ok := value.(map[string]any); ok {
		for _, key := range []string{"formatted_output", "aggregated_output"} {
			if text := acpRawOutputTextAny(m[key]); strings.TrimSpace(text) != "" {
				return text
			}
		}
		var combined []string
		for _, key := range []string{"stdout", "stderr"} {
			if text := acpRawOutputTextAny(m[key]); strings.TrimSpace(text) != "" {
				combined = append(combined, text)
			}
		}
		if len(combined) > 0 {
			return strings.Join(combined, "\n")
		}
	}
	return acpRawOutputTextAny(value)
}

// collectACPToolActions extracts the concrete capability names a tool actually invoked (e.g.
// github.search_issues, firecrawl.firecrawl_search), for showing "which tool was called" in the activity row.
func collectACPToolActions(u acpUpdate) []string {
	var out []string
	seen := map[string]bool{}
	add := func(raw string) {
		name := strings.TrimSpace(raw)
		if name == "" {
			return
		}
		if i := strings.Index(name, ":"); i > 0 {
			name = strings.TrimSpace(name[i+1:])
		}
		name = strings.Trim(name, "\"'[](){}`,;")
		low := strings.ToLower(name)
		if name == "" || builtinACPToolNames[low] {
			return
		}
		if i := strings.IndexAny(name, "/"); i > 0 {
			name = name[:i]
			low = strings.ToLower(name)
		}
		if seen[low] {
			return
		}
		seen[low] = true
		out = append(out, name)
	}
	addFull := func(raw string) {
		name := strings.TrimSpace(raw)
		if name == "" {
			return
		}
		if strings.HasPrefix(strings.ToLower(name), "mcp__") {
			parts := strings.Split(name, "__")
			if len(parts) > 2 {
				add(parts[1] + "." + parts[2])
			}
			return
		}
		dot := strings.Index(name, ".")
		if dot <= 0 {
			if !builtinACPToolNames[strings.ToLower(name)] {
				add(name)
			}
			return
		}
		server := strings.TrimSpace(name[:dot])
		if builtinACPToolNames[strings.ToLower(server)] {
			return
		}
		add(name)
	}
	scanCode := func(code string) {
		if code == "" {
			return
		}
		for _, m := range acpCodeToolCallRe.FindAllStringSubmatch(code, -1) {
			if len(m) < 3 {
				continue
			}
			server, method := m[1], m[2]
			if builtinACPToolNames[strings.ToLower(server)] {
				continue
			}
			add(server + "." + method)
		}
	}
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, vv := range x {
				if s, ok := vv.(string); ok {
					switch strings.ToLower(k) {
					case "code":
						scanCode(s)
					case "tool":
						addFull(s)
					}
				}
				walk(vv)
			}
		case []any:
			for _, vv := range x {
				walk(vv)
			}
		}
	}
	if rawName := strings.TrimSpace(u.effectiveToolName()); rawName != "" {
		low := strings.ToLower(rawName)
		canonical := strings.ToLower(normalizeACPToolName(rawName))
		if strings.HasPrefix(low, "mcp__") {
			addFull(rawName)
		} else if !builtinACPToolNames[low] && !builtinACPToolNames[canonical] {
			addFull(rawName)
		}
	}
	for _, raw := range []json.RawMessage{u.RawInput, u.RawOutput} {
		if len(raw) == 0 {
			continue
		}
		var parsed any
		if json.Unmarshal(raw, &parsed) == nil {
			walk(parsed)
		}
	}
	return out
}

// collectACPToolPlugins finds the MCP server or plugin names actually invoked by one
// tool_call / tool_call_update.
//
// opencode's MCP calls go through code mode: the tool name is execute, the actual call is in
// rawInput.code (tools.github.get_me, tools.firecrawl.xxx, or
// list_mcp_resources({server:"github"})), and completed rawOutput.metadata also contains tool
// names like github.search_issues. Only capability names are extracted here; code, queries, or
// arguments are not sent back to the frontend.
func collectACPToolPlugins(u acpUpdate) []string {
	var out []string
	seen := map[string]bool{}
	add := func(raw string) {
		name := strings.TrimSpace(raw)
		name = strings.Trim(name, "\"'[](){}`,;")
		if name == "" {
			return
		}
		low := strings.ToLower(name)
		if strings.HasPrefix(low, "mcp__") {
			parts := strings.Split(name, "__")
			if len(parts) > 1 {
				name = parts[1]
				low = strings.ToLower(name)
			}
		}
		if i := strings.IndexAny(name, "./:"); i > 0 {
			name = name[:i]
			low = strings.ToLower(name)
		}
		if name == "" || builtinACPToolNames[low] {
			return
		}
		if seen[low] {
			return
		}
		seen[low] = true
		out = append(out, name)
	}

	scanString := func(s string) {
		if s == "" {
			return
		}
		for _, m := range acpPluginToolsDotRe.FindAllStringSubmatch(s, -1) {
			if len(m) > 1 {
				add(m[1])
			}
		}
		for _, m := range acpPluginToolsIdxRe.FindAllStringSubmatch(s, -1) {
			if len(m) > 1 {
				add(m[1])
			}
		}
		for _, m := range acpPluginMCPPrefix.FindAllStringSubmatch(s, -1) {
			if len(m) > 1 {
				add(m[1])
			}
		}
		low := strings.ToLower(s)
		if strings.Contains(low, "mcp") || strings.Contains(low, "tools") {
			for _, m := range acpPluginMCPServer.FindAllStringSubmatch(s, -1) {
				if len(m) > 1 {
					add(m[1])
				}
			}
		}
	}

	var walk func(v any, key string)
	walk = func(v any, key string) {
		switch x := v.(type) {
		case map[string]any:
			for k, vv := range x {
				if s, ok := vv.(string); ok {
					switch strings.ToLower(k) {
					case "code":
						scanString(s)
					case "tool", "server", "servername", "mcpserver":
						add(s)
					}
				}
				walk(vv, k)
			}
		case []any:
			for _, vv := range x {
				walk(vv, key)
			}
		}
	}

	if rawName := strings.TrimSpace(u.effectiveToolName()); strings.HasPrefix(strings.ToLower(rawName), "mcp__") {
		add(rawName)
	}
	for _, raw := range []json.RawMessage{u.RawInput, u.RawOutput} {
		if len(raw) == 0 {
			continue
		}
		var parsed any
		if err := json.Unmarshal(raw, &parsed); err == nil {
			walk(parsed, "")
		}
	}
	return out
}

// acpToolDetail extracts a one-line description from the tool call arguments.
func acpToolDetail(raw json.RawMessage) string {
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
	return pick("command", "path", "filePath", "file_path", "pattern", "query", "url", "name")
}

/* ------------------------------------------------------------------ */
/* Registering update listeners                                        */
/* ------------------------------------------------------------------ */

// updateListener is an update callback registered on the client.
type updateListener func(acpUpdate)

// onUpdate registers an update listener and returns an unsubscribe function.
//
// Listeners live on the client rather than globally: one client corresponds to one ACP connection;
// when the connection dies the listeners naturally expire, so messages can never leak across connections.
func (c *acpClient) onUpdate(fn updateListener) func() {
	id := c.listeners.Add(1)

	c.mu.Lock()
	if c.updates == nil {
		c.updates = make(map[int64]updateListener)
	}
	c.updates[id] = fn
	c.mu.Unlock()

	return func() {
		c.mu.Lock()
		delete(c.updates, id)
		c.mu.Unlock()
	}
}

// dispatchUpdate fans an update out to all listeners.
func (c *acpClient) dispatchUpdate(u acpUpdate) {
	c.mu.Lock()
	handlers := make([]updateListener, 0, len(c.updates))
	for _, fn := range c.updates {
		handlers = append(handlers, fn)
	}
	c.mu.Unlock()

	for _, fn := range handlers {
		fn(u)
	}
}
