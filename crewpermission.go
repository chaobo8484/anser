package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

/* Crew permission approval.
 *
 * Before sensitive operations (reading .env, running commands, writing files,
 * etc.) an ACP agent sends session/request_permission. Previously
 * crewPermissionHandler auto-approved everything; this file now suspends the
 * request as the node's waiting + Approval state until the user clicks
 * approve/deny in the card, then returns the corresponding optionId to the
 * agent.
 */

func cloneCrewApproval(a *CrewApproval) *CrewApproval {
	if a == nil {
		return nil
	}
	out := *a
	if a.Detail != nil {
		out.Detail = append([]string(nil), a.Detail...)
	}
	return &out
}

// pickPermissionOption selects optionId by operation type: approval prefers
// allow-once (allow_once), denial prefers reject-once (reject_once), avoiding
// silently escalating to always.
func pickPermissionOption(options []acpPermOption, approve bool) string {
	want := []string{"reject_once", "reject_always"}
	sub := "reject"
	if approve {
		want = []string{"allow_once", "allow_always"}
		sub = "allow"
	}
	for _, kind := range want {
		for _, o := range options {
			if o.Kind == kind && o.OptionID != "" {
				return o.OptionID
			}
		}
	}
	for _, o := range options {
		if strings.Contains(strings.ToLower(o.Kind), sub) && o.OptionID != "" {
			return o.OptionID
		}
	}
	if approve {
		// With no explicit allow kind, fall back to the first non-reject option
		// to keep old behavior working.
		for _, o := range options {
			if o.OptionID != "" && !strings.Contains(strings.ToLower(o.Kind), "reject") {
				return o.OptionID
			}
		}
	}
	for _, o := range options {
		if o.OptionID != "" {
			return o.OptionID
		}
	}
	return ""
}

// pickAllowAlwaysOption only looks for an allow_always option; returns an empty
// string if none exists.
func pickAllowAlwaysOption(options []acpPermOption) string {
	for _, o := range options {
		kind := strings.ToLower(strings.TrimSpace(o.Kind))
		if o.OptionID == "" {
			continue
		}
		if kind == "allow_always" || (strings.Contains(kind, "allow") && strings.Contains(kind, "always")) {
			return o.OptionID
		}
	}
	return ""
}

// crewApprovalFromRequest turns an ACP permission request into the summary and
// detail shown in the Crew panel.
func crewApprovalFromRequest(req acpPermissionRequest, workdir string) *CrewApproval {
	var tc struct {
		Name     string          `json:"name"`
		Title    string          `json:"title"`
		Kind     string          `json:"kind"`
		RawInput json.RawMessage `json:"rawInput"`
	}
	_ = json.Unmarshal(req.ToolCall, &tc)

	var raw map[string]any
	if len(tc.RawInput) > 0 {
		_ = json.Unmarshal(tc.RawInput, &raw)
	}
	get := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := raw[k].(string); ok && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
		return ""
	}
	path := get("path", "filePath", "file_path", "file", "target")
	command := get("command")
	pattern := get("pattern", "query", "regex")
	url := get("url")

	toolName := strings.TrimSpace(tc.Name)
	if toolName == "" {
		toolName = strings.TrimSpace(tc.Kind)
	}
	kind := strings.ToLower(firstNonEmpty(toolName, tc.Kind))
	displayPath := displayToolPath(path, workdir)
	if displayPath == "" && path != "" {
		displayPath = filepathToSlash(path)
	}

	summary := ""
	switch kind {
	case "read":
		if displayPath != "" {
			summary = "读取 " + displayPath
		}
	case "write":
		if displayPath != "" {
			summary = "写入 " + displayPath
		}
	case "edit", "patch", "multiedit", "apply_patch":
		if displayPath != "" {
			summary = "修改 " + displayPath
		}
	case "shell", "bash", "execute":
		if command != "" {
			summary = "执行命令 " + truncateRunes(command, 100)
		} else {
			summary = "执行命令"
		}
	case "webfetch", "fetch":
		if url != "" {
			summary = "抓取 " + truncateRunes(url, 100)
		} else {
			summary = "抓取网页"
		}
	case "grep", "search":
		summary = "搜索"
		if pattern != "" {
			summary += " " + truncateRunes(pattern, 60)
		}
		if displayPath != "" {
			summary += "（" + displayPath + "）"
		}
	case "glob":
		summary = "查找文件"
		if pattern != "" {
			summary += " " + truncateRunes(pattern, 60)
		}
	}
	if summary == "" {
		title := strings.TrimSpace(tc.Title)
		if title != "" && !strings.EqualFold(title, kind) {
			summary = "调用工具 " + truncateRunes(title, 80)
		} else if toolName != "" {
			summary = "调用工具 " + toolName
		} else {
			summary = "需要你的批准"
		}
	}

	detail := make([]string, 0, 4)
	if toolName != "" {
		detail = append(detail, "工具："+toolName)
	}
	if displayPath != "" {
		detail = append(detail, "文件："+displayPath)
	} else if strings.TrimSpace(tc.Title) != "" && displayPath == "" &&
		tc.Title != tc.Name && tc.Title != summary {
		detail = append(detail, "目标："+truncateRunes(strings.TrimSpace(tc.Title), 160))
	}
	if command != "" {
		detail = append(detail, "命令："+truncateRunes(command, 200))
	}
	if pattern != "" {
		detail = append(detail, "匹配："+truncateRunes(pattern, 160))
	}
	if url != "" {
		detail = append(detail, "地址："+truncateRunes(url, 200))
	}
	if len(detail) == 0 {
		detail = append(detail, "此操作需要你确认后才会继续。")
	}
	return &CrewApproval{Summary: summary, Detail: detail}
}

func filepathToSlash(p string) string {
	return strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
}

// awaitCrewPermission suspends and waits for the user to approve or deny in the
// Crew card.
func (c *CrewService) awaitCrewPermission(
	ctx context.Context,
	run *crewRun,
	n *crewNode,
	req acpPermissionRequest,
	workdir string,
) (string, error) {
	approveOption := pickPermissionOption(req.Options, true)
	declineOption := pickPermissionOption(req.Options, false)
	alwaysOption := pickAllowAlwaysOption(req.Options)
	if approveOption == "" && declineOption == "" {
		return "", nil
	}
	if approveOption == "" {
		approveOption = declineOption
	}

	ch := make(chan string, 1)
	approval := crewApprovalFromRequest(req, workdir)
	approval.AllowAlways = alwaysOption != ""

	n.mu.Lock()
	if n.stopped || n.paused || ctx.Err() != nil {
		n.mu.Unlock()
		return declineOption, ctx.Err()
	}
	// Requests on the same node are serial in theory; if a previous one has not
	// been cleared yet, finish it with a deny first.
	if old := n.approvalCh; old != nil {
		select {
		case old <- declineOption:
		default:
		}
	}
	n.approval = approval
	n.approvalCh = ch
	n.approveOption = approveOption
	n.declineOption = declineOption
	n.alwaysOption = alwaysOption
	n.state.Status = "waiting"
	n.state.Activity = "等待批准"
	n.mu.Unlock()
	c.appendRunEvent(run, CrewEvent{
		Kind:     "approval_requested",
		Node:     n.id,
		NodeName: n.name,
		Reason:   approval.Summary,
		Detail:   strings.Join(approval.Detail, " | "),
	})
	c.addCrewReport(run, "waiting", n, "等待批准："+approval.Summary, strings.Join(approval.Detail, "\n"), "")
	c.emitUpdate(run.id)

	select {
	case chosen := <-ch:
		if chosen == "" {
			chosen = declineOption
		}
		return chosen, nil
	case <-ctx.Done():
		n.mu.Lock()
		if n.approvalCh == ch {
			n.approvalCh = nil
			n.approval = nil
			n.approveOption = ""
			n.declineOption = ""
			n.alwaysOption = ""
		}
		n.mu.Unlock()
		c.emitUpdate(run.id)
		return declineOption, ctx.Err()
	}
}

// abortNodeApproval clears any pending approval on stop/abnormal exit and
// releases the waiting agent with a deny option, so the goroutine never waits
// forever.
func abortNodeApproval(n *crewNode) {
	if n == nil {
		return
	}
	n.mu.Lock()
	ch := n.approvalCh
	chosen := n.declineOption
	n.approvalCh = nil
	n.approval = nil
	n.approveOption = ""
	n.declineOption = ""
	n.alwaysOption = ""
	n.mu.Unlock()
	if ch != nil {
		select {
		case ch <- chosen:
		default:
		}
	}
}

// takeNodeApproval takes and clears the pending approval, returning the optionId
// to send back to the agent. The second return value indicates there really was
// a pending permission request (as opposed to waiting on a merge conflict).
func takeNodeApproval(n *crewNode, approve bool) (string, bool) {
	if n == nil {
		return "", false
	}
	n.mu.Lock()
	ch := n.approvalCh
	if ch == nil {
		n.mu.Unlock()
		return "", false
	}
	chosen := n.declineOption
	if approve {
		chosen = n.approveOption
	}
	n.approvalCh = nil
	n.approval = nil
	n.approveOption = ""
	n.declineOption = ""
	n.alwaysOption = ""
	n.mu.Unlock()
	select {
	case ch <- chosen:
	default:
	}
	return chosen, true
}

// summarizePermissionOptions helps confirm the option mapping in debugging/tests.
func summarizePermissionOptions(options []acpPermOption) string {
	parts := make([]string, 0, len(options))
	for _, o := range options {
		parts = append(parts, fmt.Sprintf("%s:%s", o.Kind, o.OptionID))
	}
	return strings.Join(parts, ", ")
}
