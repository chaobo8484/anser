package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
)

// SubagentController lets callers send a cancel request for a running ACP
// session by subagent id. Only native ACP subagents support cancellation;
// tool-call-form subagents have no separate session.
type SubagentController struct {
	mu     sync.Mutex
	cancel func(string) error
}

func (c *SubagentController) set(fn func(string) error) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.cancel = fn
	c.mu.Unlock()
}

func (c *SubagentController) Cancel(id string) error {
	if c == nil {
		return fmt.Errorf("当前没有可停止的子代理")
	}
	c.mu.Lock()
	fn := c.cancel
	c.mu.Unlock()
	if fn == nil {
		return fmt.Errorf("当前没有可停止的子代理")
	}
	return fn(strings.TrimSpace(id))
}

// Subagent-related helpers.
//
// Two sources are unified into CrewAgent.children:
//   1. Native ACP child sessions (Claude Code / Codex, etc.): the parent
//      session emits subagent_update, and the child session's own tool_call
//      updates then show activity;
//   2. Tool-call-form subagents (OpenCode's task, older adapters'
//      Task/Agent, Codex's spawn_agent, etc.): when there is no native child
//      session, map the tool call to a subagent card.
//
// The frontend does not distinguish sources and renders children uniformly as
// .crew-slot cards.

// subagentToolInfo is the subagent information detected from a tool call.
type subagentToolInfo struct {
	IsSubagent bool
	Name       string
	Task       string
}

// Common subagent tool names (compared after lowercasing and normalizing
// spaces/hyphens to underscores).
var subagentToolNames = map[string]bool{
	"task":           true,
	"agent":          true,
	"subagent":       true,
	"sub_agent":      true,
	"spawn_agent":    true,
	"spawnagent":     true,
	"delegate":       true,
	"delegate_task":  true,
	"subagent_task":  true,
	"launch_agent":   true,
	"run_subagent":   true,
	"dispatch_agent": true,
}

// normalizeToolKey normalizes a tool name/title into a comparable key.
func normalizeToolKey(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	return strings.NewReplacer(" ", "_", "-", "_", ":", "_").Replace(s)
}

// looksLikeSubagentTitle reports whether a title means "start a subagent".
// Only explicit action words match, to avoid false positives on ordinary tool titles.
func looksLikeSubagentTitle(title string) bool {
	t := normalizeToolKey(title)
	if subagentToolNames[t] {
		return true
	}
	for _, prefix := range []string{
		"spawn_agent", "launch_agent", "run_subagent", "dispatch_agent",
		"delegate_task", "subagent", "sub_agent",
	} {
		if strings.HasPrefix(t, prefix) {
			return true
		}
	}
	return false
}

// subagentInputValue returns the first non-empty string field from rawInput in order.
func subagentInputValue(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok {
				if t := strings.TrimSpace(s); t != "" {
					return t
				}
			}
		}
	}
	return ""
}

// hasSubagentTypeInput reports whether rawInput explicitly has a subagent type field.
func hasSubagentTypeInput(m map[string]any) bool {
	if len(m) == 0 {
		return false
	}
	for _, k := range []string{
		"subagent_type", "subagentType", "agent_type", "agentType",
	} {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				return true
			}
		}
	}
	return false
}

// detectSubagentTool detects whether a tool call spawns a subagent and
// extracts its name and task.
func detectSubagentTool(name, title string, raw json.RawMessage) subagentToolInfo {
	var input map[string]any
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &input)
	}

	key := normalizeToolKey(name)
	titleKey := normalizeToolKey(title)
	// subagent_type / agent_type are strong signals: adapters sometimes put
	// only a description in title and the tool name is not task; it should
	// still be recognized as a subagent.
	hit := subagentToolNames[key] || looksLikeSubagentTitle(title) || hasSubagentTypeInput(input)
	if !hit {
		return subagentToolInfo{}
	}

	subName := subagentInputValue(input,
		"subagent_type", "subagentType", "agent_type", "agentType",
		"subagent", "agent", "role", "agent_name", "agentName",
	)
	if subName == "" {
		subName = subagentInputValue(input, "description", "title", "summary", "name")
	}
	// Do not use the title as the subagent name when it is just the tool name.
	if subName == "" && title != "" && titleKey != key && !subagentToolNames[titleKey] {
		subName = title
	}
	if subName == "" {
		subName = "子代理"
	}

	task := subagentInputValue(input,
		"prompt", "task", "message", "instructions", "instruction",
		"input", "query", "description", "text",
	)
	if task == "" && title != "" && titleKey != key && !subagentToolNames[titleKey] {
		task = title
	}

	return subagentToolInfo{
		IsSubagent: true,
		Name:       subName,
		Task:       task,
	}
}

// subagentToolDisplayName returns the display name for a tool-call-form subagent.
func subagentToolDisplayName(t *ToolCall) string {
	if t == nil {
		return "子代理"
	}
	if s := strings.TrimSpace(t.SubagentName); s != "" {
		return s
	}
	if s := strings.TrimSpace(t.Title); s != "" && normalizeToolKey(s) != normalizeToolKey(t.Name) {
		return s
	}
	if s := strings.TrimSpace(t.Detail); s != "" {
		return s
	}
	return "子代理"
}

// subagentToolKey generates a stable id for a tool-call-form subagent.
func subagentToolKey(t *ToolCall) string {
	if t == nil {
		return "tool:unknown"
	}
	if id := strings.TrimSpace(t.ID); id != "" {
		return "tool:" + id
	}
	return "tool:" + normalizeToolKey(t.Name) + "|" + subagentToolDisplayName(t)
}

// nativeSubagentName returns the display name of a native ACP child session.
func nativeSubagentName(u *SubagentUpdate) string {
	if u == nil {
		return "子代理"
	}
	if s := strings.TrimSpace(u.Title); s != "" {
		return s
	}
	if s := strings.TrimSpace(u.Description); s != "" {
		return s
	}
	return "子代理"
}

// isTerminalSubagentStatus reports whether a subagent card has reached a terminal state.
func isTerminalSubagentStatus(status string) bool {
	switch status {
	case "done", "failed", "stopped":
		return true
	}
	return false
}

const crewTimelineMaxSteps = 200

func crewTimelineDetail(t *ToolCall) string {
	if t == nil {
		return ""
	}
	if t.IsSubagent {
		return truncateReportRunes(firstNonEmpty(t.SubagentTask, t.Title, t.Detail), 2000)
	}
	return truncateReportRunes(firstNonEmpty(t.Command, t.Detail, t.Title), 2000)
}

// appendCrewTimeline merges a tool call's start/update into the node timeline.
func appendCrewTimeline(list []CrewTimelineStep, t *ToolCall, activity string, now int64) []CrewTimelineStep {
	if t == nil {
		return list
	}
	id := strings.TrimSpace(t.ID)
	if id == "" {
		id = normalizeToolKey(t.Name) + "|" + firstNonEmpty(t.Title, t.Detail)
	}
	if id == "|" {
		id = fmt.Sprintf("step-%d", now)
	}
	detail := crewTimelineDetail(t)
	idx := -1
	for i := range list {
		if list[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		list = append(list, CrewTimelineStep{
			ID:   id,
			Tool: t.Name,
			Time: now,
		})
		idx = len(list) - 1
	}
	step := &list[idx]
	if activity != "" {
		step.Activity = activity
	}
	if detail != "" {
		step.Detail = detail
	}
	if t.Name != "" {
		step.Tool = t.Name
	}
	step.Done = t.Done
	step.OK = t.OK
	if t.Output != "" {
		step.Output = t.Output
	}
	if t.Diff != nil {
		step.Diff = t.Diff
	}
	if len(list) > crewTimelineMaxSteps {
		list = append([]CrewTimelineStep(nil), list[len(list)-crewTimelineMaxSteps:]...)
	}
	return list
}

// mergeCrewTimeline appends this run's timeline after previous rounds.
func mergeCrewTimeline(prev, cur []CrewTimelineStep) []CrewTimelineStep {
	out := make([]CrewTimelineStep, 0, len(prev)+len(cur))
	out = append(out, prev...)
	out = append(out, cur...)
	if len(out) > crewTimelineMaxSteps {
		out = append([]CrewTimelineStep(nil), out[len(out)-crewTimelineMaxSteps:]...)
	}
	return out
}

// SubagentState is the runtime state of a single subagent node.
// Maintained by NodeRunner and eventually converted into CrewAgent.children
// in crewNode.snapshot.
type SubagentState struct {
	ID       string
	Name     string
	Task     string
	Status   string // active | waiting | paused | done | failed | stopped
	Activity string
	Error    string
	Started  int64
	Ended    int64
}

// upsertToolSubagent merges the start/end of a subagent tool call into the subagent list.
func upsertToolSubagent(list []SubagentState, t *ToolCall, now int64) []SubagentState {
	if t == nil {
		return list
	}
	id := subagentToolKey(t)
	name := subagentToolDisplayName(t)
	idx := -1
	for i := range list {
		if list[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		list = append(list, SubagentState{
			ID:      id,
			Started: now,
		})
		idx = len(list) - 1
	}
	s := &list[idx]
	if name != "" {
		s.Name = name
	}
	if task := strings.TrimSpace(t.SubagentTask); task != "" {
		s.Task = task
	}
	if s.Started == 0 {
		s.Started = now
	}
	if t.Done {
		if t.OK {
			s.Status = "done"
			s.Activity = "已完成"
		} else {
			s.Status = "failed"
			s.Activity = "失败"
		}
		s.Ended = now
	} else {
		s.Status = "active"
		s.Activity = "运行中"
		s.Ended = 0
	}
	return list
}

// applyNativeSubagent merges a native ACP child session update into the subagent list.
func applyNativeSubagent(list []SubagentState, u *SubagentUpdate, now int64) []SubagentState {
	if u == nil || strings.TrimSpace(u.ID) == "" {
		return list
	}
	id := strings.TrimSpace(u.ID)
	idx := -1
	for i := range list {
		if list[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		list = append(list, SubagentState{
			ID:      id,
			Started: now,
		})
		idx = len(list) - 1
	}
	s := &list[idx]
	if name := nativeSubagentName(u); name != "" {
		// Keep the default name until a title/description arrives; replace it on later updates.
		if s.Name == "" || s.Name == "子代理" || strings.TrimSpace(u.Title) != "" {
			s.Name = name
		}
	}
	if task := strings.TrimSpace(u.Description); task != "" {
		s.Task = task
	}
	if s.Started == 0 {
		s.Started = now
	}

	state := strings.ToLower(strings.TrimSpace(u.State))
	switch state {
	case "running":
		prevStatus := s.Status
		wasTerminal := isTerminalSubagentStatus(prevStatus)
		s.Status = "active"
		s.Error = ""
		s.Ended = 0
		if activity := strings.TrimSpace(u.Activity); activity != "" {
			s.Activity = activity
		} else if s.Activity == "" || wasTerminal || prevStatus == "waiting" || prevStatus == "paused" {
			s.Activity = "运行中"
		}
	case "requires_action":
		s.Status = "waiting"
		s.Activity = "等待批准"
	case "unknown":
		s.Status = "paused"
		s.Activity = "状态未知"
	case "idle":
		if activity := strings.TrimSpace(u.Activity); activity != "" {
			s.Activity = activity
		}
		stop := strings.ToLower(strings.TrimSpace(u.StopReason))
		switch stop {
		case "error":
			s.Status = "failed"
			s.Activity = "失败"
			s.Error = strings.TrimSpace(u.Error)
		case "cancelled":
			s.Status = "stopped"
			s.Activity = "已停止"
			s.Error = ""
		default:
			s.Status = "done"
			s.Activity = "已完成"
			s.Error = ""
		}
		s.Ended = now
	case "":
		// Only metadata/activity was updated; keep the status unchanged (default to active on creation).
		if s.Status == "" {
			s.Status = "active"
		}
		if activity := strings.TrimSpace(u.Activity); activity != "" {
			s.Activity = activity
		}
		if s.Activity == "" {
			s.Activity = "运行中"
		}
	default:
		// Unknown state: keep the last confirmed status, but avoid an empty activity line.
		if s.Status == "" {
			s.Status = "active"
		}
		if activity := strings.TrimSpace(u.Activity); activity != "" {
			s.Activity = activity
		}
		if s.Activity == "" {
			s.Activity = "运行中"
		}
	}
	return list
}
