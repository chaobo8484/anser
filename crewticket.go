package main

import (
	"encoding/json"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"
)

/*
 * P1: business wiring for resumable Crew runs.
 *
 * Ticket = one work order (same as the run id), Assignment = one execution
 * attempt, Report = structured progress / result. When a run ends, write the
 * final Report and Ticket status; on restart, mark Assignments still in
 * running/pending as interrupted, then automatically start the next Assignment
 * with the original input.
 */

const crewRecoveryDelay = 3 * time.Second

const crewRestartRecoveryNote = "上次运行在主机重启时被中断。开始前请先检查项目当前状态（git status/log、已有文件、.anser/runs 下的报告与事件），确认哪些工作已经完成，避免重复执行外部操作或重复提交。"

const crewRetryNote = "上一次执行失败或需要处理后重试。开始前请先检查项目当前状态和已有报告，确认哪些工作已完成，避免重复操作。"

// crewRecoveryNoteFor returns the recovery note to prepend to the Agent prompt.
func crewRecoveryNoteFor(run *crewRun) string {
	if run == nil {
		return ""
	}
	run.mu.RLock()
	note := strings.TrimSpace(run.recoveryNote)
	run.mu.RUnlock()
	return note
}

// crewThreadContextFor returns the thread's existing context (P2) to inject into
// the prompt.
func crewThreadContextFor(run *crewRun) string {
	if run == nil {
		return ""
	}
	run.mu.RLock()
	ctx := strings.TrimSpace(run.threadContext)
	run.mu.RUnlock()
	return ctx
}

func crewStoreJSON(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(data)
}

// beginRunTicket creates a Ticket + first Assignment for a new run.
func (c *CrewService) beginRunTicket(run *crewRun, kind string, payload any) error {
	return c.beginRunTicketWithExisting(run, kind, payload, nil)
}

// beginRunTicketWithExisting opens a new Assignment for an existing Ticket when
// existing is non-nil (recovery/retry).
func (c *CrewService) beginRunTicketWithExisting(run *crewRun, kind string, payload any, existing *crewTicket) error {
	if c == nil || run == nil {
		return nil
	}
	now := c.now().UnixMilli()
	run.mu.Lock()
	run.ticketID = run.id
	if run.started == 0 {
		run.started = now
	}
	run.mu.Unlock()
	if c.store == nil {
		return nil
	}
	var assignment crewAssignment
	var err error
	if existing != nil {
		assignment, err = c.store.NewAssignment(run.id, "running", now)
	} else {
		ticket := crewTicket{
			ID:             run.id,
			CrewID:         run.crewID,
			Goal:           run.goal,
			Root:           run.root,
			Kind:           kind,
			Payload:        crewStoreJSON(payload),
			Status:         "open",
			Stage:          "running",
			ThreadID:       strings.TrimSpace(run.threadID),
			SourceID:       strings.TrimSpace(run.sourceID),
			SubscriptionID: strings.TrimSpace(run.subscriptionID),
			MandateID:      strings.TrimSpace(run.mandateID),
			CreatedAt:      now,
			UpdatedAt:      now,
		}
		assignment, err = c.store.StartTicket(ticket, "running", now)
	}
	if err != nil {
		log.Printf("记录 Crew Ticket/Assignment 失败（运行继续）: %v", err)
		return err
	}
	run.mu.Lock()
	run.assignmentID = assignment.ID
	run.assignmentAttempt = assignment.Attempt
	run.mu.Unlock()
	return nil
}

func crewStoreSummary(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return truncateReportRunes(line, 300)
		}
	}
	return truncateReportRunes(text, 300)
}

func crewStoreDetail(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	return truncateReportRunes(text, 8000)
}

func (c *CrewService) addCrewReport(run *crewRun, kind string, node *crewNode, summary, detail, artifact string) {
	if c == nil || c.store == nil || run == nil {
		return
	}
	run.mu.RLock()
	ticketID := strings.TrimSpace(run.ticketID)
	if ticketID == "" {
		ticketID = run.id
	}
	assignmentID := run.assignmentID
	run.mu.RUnlock()
	if ticketID == "" {
		return
	}
	nodeID, nodeName := "", ""
	if node != nil {
		nodeID, nodeName = node.id, node.name
	}
	report := crewReport{
		TicketID:     ticketID,
		AssignmentID: assignmentID,
		Kind:         strings.TrimSpace(kind),
		NodeID:       nodeID,
		NodeName:     nodeName,
		Summary:      crewStoreSummary(summary),
		Detail:       crewStoreDetail(detail),
		Artifact:     strings.TrimSpace(artifact),
		CreatedAt:    c.now().UnixMilli(),
	}
	if err := c.store.AddReport(report); err != nil {
		log.Printf("记录 Crew Report 失败（忽略）: %v", err)
	}
}

// finalizeCrewTicket writes the final state back to SQLite when a run ends
// (idempotent, runs only once).
func (c *CrewService) finalizeCrewTicket(run *crewRun) {
	if c == nil || c.store == nil || run == nil {
		return
	}
	run.mu.Lock()
	if run.ticketFinalized {
		run.mu.Unlock()
		return
	}
	run.ticketFinalized = true
	ticketID := strings.TrimSpace(run.ticketID)
	if ticketID == "" {
		ticketID = run.id
	}
	assignmentID := strings.TrimSpace(run.assignmentID)
	lead := run.lead
	finalAnswer := strings.TrimSpace(run.finalAnswer)
	mergeStatus := strings.TrimSpace(run.mergeStatus)
	mergeMessage := strings.TrimSpace(run.mergeMessage)
	run.mu.Unlock()
	if ticketID == "" {
		return
	}

	status, errorText, report := "idle", "", finalAnswer
	if lead != nil {
		lead.mu.Lock()
		status = strings.TrimSpace(lead.state.Status)
		errorText = strings.TrimSpace(lead.state.Error)
		if r := strings.TrimSpace(lead.report); r != "" {
			report = r
		}
		lead.mu.Unlock()
	}
	if report == "" {
		report = finalAnswer
	}

	ticketStatus := "open"
	ticketStage := "failed"
	assignmentStatus := "failed"
	reportKind := "failed"
	endedAt := int64(0)
	now := c.now().UnixMilli()
	summary := ""
	detail := report
	switch status {
	case "done":
		ticketStatus, ticketStage = "ended", "done"
		assignmentStatus, reportKind = "completed", "ready"
		endedAt = now
		summary = report
		if summary == "" {
			summary = "任务已完成"
		}
	case "stopped":
		ticketStatus, ticketStage = "ended", "stopped"
		assignmentStatus, reportKind = "stopped", "stopped"
		endedAt = now
		summary = report
		if summary == "" {
			summary = "已停止"
		}
	case "needs_review", "waiting":
		ticketStage = "needs_review"
		assignmentStatus, reportKind = "needs_review", "blocked"
		summary = firstNonEmpty(errorText, mergeMessage, report, "需要人工处理")
	case "failed":
		ticketStage = "failed"
		assignmentStatus, reportKind = "failed", "failed"
		summary = firstNonEmpty(errorText, report, "执行失败")
	case "idle":
		// The old sequential executor fell into idle when no runnable nodes
		// existed; for a work order treat that as failed and awaiting action.
		ticketStage = "failed"
		assignmentStatus, reportKind = "failed", "failed"
		summary = firstNonEmpty(errorText, "没有可执行的节点")
	case "":
		ticketStage = "failed"
		assignmentStatus, reportKind = "failed", "failed"
		summary = firstNonEmpty(errorText, report, "执行失败")
	default:
		// Unknown states (such as externally written pending/active) are kept as
		// failed so Tokens are not lost.
		ticketStage = "failed"
		assignmentStatus, reportKind = "failed", "failed"
		summary = firstNonEmpty(errorText, report, status)
	}
	if detail == "" {
		detail = summary
	}
	if mergeStatus == "needs_review" && status == "done" {
		ticketStatus, ticketStage = "open", "needs_review"
		assignmentStatus, reportKind, endedAt = "needs_review", "blocked", 0
		summary = firstNonEmpty(mergeMessage, summary)
	}

	if assignmentID != "" {
		if err := c.store.UpdateAssignment(assignmentID, assignmentStatus, errorText, endedAt, now); err != nil {
			log.Printf("更新 Crew Assignment 状态失败（忽略）: %v", err)
		}
	}
	if err := c.store.UpdateTicket(ticketID, ticketStatus, ticketStage, endedAt, now); err != nil {
		log.Printf("更新 Crew Ticket 状态失败（忽略）: %v", err)
	}
	c.addCrewReport(run, reportKind, lead, summary, detail, "")
	c.appendThreadFinalMessage(run, reportKind, summary, detail)
	c.recordCrewRunMetrics(run, ticketStage, reportKind, errorText, now)
}

// updateCrewTicketStage updates the Ticket's current stage (keeping open/ended
// status unchanged).
func (c *CrewService) updateCrewTicketStage(run *crewRun, stage string) {
	if c == nil || c.store == nil || run == nil {
		return
	}
	ticketID := strings.TrimSpace(run.ticketID)
	if ticketID == "" {
		ticketID = run.id
	}
	if ticketID == "" {
		return
	}
	now := c.now().UnixMilli()
	if err := c.store.UpdateTicketStage(ticketID, stage, now); err != nil {
		log.Printf("更新 Crew Ticket 阶段失败（忽略）: %v", err)
	}
}

// markCrewTicketResolved closes the Ticket as ended after Accept / Discard and
// appends a report.
func (c *CrewService) markCrewTicketResolved(run *crewRun, stage, summary string) {
	if c == nil || c.store == nil || run == nil {
		return
	}
	ticketID := strings.TrimSpace(run.ticketID)
	if ticketID == "" {
		ticketID = run.id
	}
	if ticketID == "" {
		return
	}
	now := c.now().UnixMilli()
	if err := c.store.UpdateTicket(ticketID, "ended", stage, now, now); err != nil {
		log.Printf("更新 Crew Ticket 结果失败（忽略）: %v", err)
	}
	run.mu.RLock()
	assignmentID := strings.TrimSpace(run.assignmentID)
	run.mu.RUnlock()
	_ = c.store.AddReport(crewReport{
		TicketID:     ticketID,
		AssignmentID: assignmentID,
		Kind:         "progress",
		Summary:      summary,
		Detail:       summary,
		CreatedAt:    now,
	})
	c.appendThreadFinalMessage(run, "progress", summary, summary)
}

func (c *CrewService) liveRunActive(ticketID string) bool {
	c.mu.RLock()
	run := c.runs[ticketID]
	c.mu.RUnlock()
	if run == nil {
		return false
	}
	switch runLeadStatus(run) {
	case "active", "pending", "waiting", "paused":
		return true
	}
	return false
}

// resumeTicket restarts a run from a persisted Ticket snapshot (reusing the
// ticket id).
func (c *CrewService) resumeTicket(ticket crewTicket, note string) error {
	ticket.ID = strings.TrimSpace(ticket.ID)
	if ticket.ID == "" {
		return fmt.Errorf("Crew Ticket id 为空")
	}
	switch strings.TrimSpace(ticket.Kind) {
	case "crew":
		var def CrewDef
		if err := json.Unmarshal([]byte(ticket.Payload), &def); err != nil {
			return fmt.Errorf("读取 Crew 快照失败: %w", err)
		}
		if strings.TrimSpace(def.ID) == "" {
			def.ID = ticket.CrewID
		}
		if len(def.Members) == 0 {
			return fmt.Errorf("Crew 快照没有成员")
		}
		if t := strings.TrimSpace(ticket.Root); t != "" && isDir(t) {
			// The run directory is fixed to the original project; it does not
			// depend on the currently selected workspace (same when retrying a
			// historical ticket).
		} else {
			return fmt.Errorf("Crew 项目目录不存在: %s", ticket.Root)
		}
		meta := crewRunMeta{
			ThreadID:       ticket.ThreadID,
			SourceID:       ticket.SourceID,
			SubscriptionID: ticket.SubscriptionID,
			MandateID:      ticket.MandateID,
			ThreadContext:  c.threadContextFor(ticket.ThreadID),
		}
		_, err := c.launchCrewRunMeta(def, ticket.Goal, &ticket, note, meta)
		return err
	case "sequential":
		var req StartRequest
		if err := json.Unmarshal([]byte(ticket.Payload), &req); err != nil {
			return fmt.Errorf("读取运行请求快照失败: %w", err)
		}
		if strings.TrimSpace(ticket.Root) != "" && isDir(ticket.Root) {
			// root comes from the ticket to avoid recovering into another
			// currently selected workspace.
		} else {
			return fmt.Errorf("Crew 项目目录不存在: %s", ticket.Root)
		}
		meta := crewRunMeta{
			ThreadID:       ticket.ThreadID,
			SourceID:       ticket.SourceID,
			SubscriptionID: ticket.SubscriptionID,
			MandateID:      ticket.MandateID,
			ThreadContext:  c.threadContextFor(ticket.ThreadID),
		}
		_, err := c.launchSequentialRunMeta(req, &ticket, note, meta)
		return err
	default:
		return fmt.Errorf("未知的 Crew Ticket 类型: %q", ticket.Kind)
	}
}

func (c *CrewService) failTicketRecovery(ticket crewTicket, err error) {
	if c == nil || c.store == nil || err == nil {
		return
	}
	now := c.now().UnixMilli()
	_ = c.store.UpdateTicket(ticket.ID, "open", "failed", 0, now)
	_ = c.store.AddReport(crewReport{
		TicketID:  ticket.ID,
		Kind:      "failed",
		Summary:   "恢复或重试失败: " + err.Error(),
		Detail:    err.Error(),
		CreatedAt: now,
	})
}

func (c *CrewService) recoverInterruptedTickets() {
	if c == nil || c.store == nil {
		return
	}
	c.recoverInterruptedTicketsForRoot(c.crewRoot())
}

// recoverInterruptedTicketsForRoot scans open Tickets left by the previous
// process in a project: it recovers only those whose latest Assignment is still
// running/pending (i.e. interrupted by a host restart); failed / needs_review /
// stopped Tickets stay as-is until the user retries or handles them.
func (c *CrewService) recoverInterruptedTicketsForRoot(root string) {
	root = strings.TrimSpace(root)
	if c == nil || c.store == nil || root == "" {
		return
	}
	c.recoveryMu.Lock()
	defer c.recoveryMu.Unlock()
	tickets, err := c.store.ListOpenTickets(root)
	if err != nil {
		log.Printf("读取 Crew 未完成 Ticket 失败: %v", err)
		return
	}
	sort.SliceStable(tickets, func(i, j int) bool {
		if tickets[i].CreatedAt != tickets[j].CreatedAt {
			return tickets[i].CreatedAt < tickets[j].CreatedAt
		}
		return tickets[i].ID < tickets[j].ID
	})
	for _, ticket := range tickets {
		if c.liveRunActive(ticket.ID) {
			continue
		}
		latest, err := c.store.LatestAssignment(ticket.ID)
		if err != nil || latest == nil {
			continue
		}
		if latest.Status != "running" && latest.Status != "pending" {
			continue
		}
		now := c.now().UnixMilli()
		_ = c.store.UpdateAssignment(latest.ID, "interrupted", "host restarted", now, now)
		_ = c.store.AddReport(crewReport{
			TicketID:     ticket.ID,
			AssignmentID: latest.ID,
			Kind:         "progress",
			Summary:      "上次运行在主机重启时被中断，准备恢复",
			Detail:       "旧 Assignment 标记为 interrupted，将创建新的 Assignment。",
			CreatedAt:    now,
		})
		if err := c.resumeTicket(ticket, crewRestartRecoveryNote); err != nil {
			log.Printf("恢复 Crew Ticket %s 失败: %v", ticket.ID, err)
			c.failTicketRecovery(ticket, err)
		}
	}
}

// RetryCrewRun opens a new Assignment for a failed / needs_review /
// interrupted Ticket. runID stays the same as the existing run id (i.e. ticket
// id); retried results still belong to the same work order.
func (c *CrewService) RetryCrewRun(ticketID string) (string, error) {
	ticketID = strings.TrimSpace(ticketID)
	if ticketID == "" {
		return "", fmt.Errorf("运行 id 不能为空")
	}
	if c.store == nil {
		return "", fmt.Errorf("Crew 状态库未打开")
	}
	ticket, err := c.store.GetTicket(ticketID)
	if err != nil {
		return "", err
	}
	if ticket == nil {
		return "", fmt.Errorf("运行不存在: %s", ticketID)
	}
	if c.liveRunActive(ticketID) {
		return "", fmt.Errorf("这次运行仍在进行")
	}
	latest, err := c.store.LatestAssignment(ticketID)
	if err != nil {
		return "", err
	}
	status := ""
	if latest != nil {
		status = latest.Status
	}
	retryable := ticket.Stage == "failed" || ticket.Stage == "needs_review" ||
		ticket.Stage == "interrupted" || status == "failed" ||
		status == "interrupted" || status == "needs_review"
	if !retryable {
		return "", fmt.Errorf("这次运行不需要重试（当前状态 %s）", firstNonEmpty(ticket.Stage, status))
	}
	if err := c.resumeTicket(*ticket, crewRetryNote); err != nil {
		return "", err
	}
	return ticketID, nil
}

// CrewTicketInfo is a ticket summary for the frontend/debugging.
type CrewTicketInfo struct {
	ID               string           `json:"id"`
	CrewID           string           `json:"crewID,omitempty"`
	Goal             string           `json:"goal"`
	Root             string           `json:"root,omitempty"`
	Kind             string           `json:"kind,omitempty"`
	Status           string           `json:"status"`
	Stage            string           `json:"stage"`
	ThreadID         string           `json:"threadId,omitempty"`
	SourceID         string           `json:"sourceId,omitempty"`
	SubscriptionID   string           `json:"subscriptionId,omitempty"`
	CreatedAt        int64            `json:"createdAt,omitempty"`
	UpdatedAt        int64            `json:"updatedAt,omitempty"`
	EndedAt          int64            `json:"endedAt,omitempty"`
	Attempts         int              `json:"attempts,omitempty"`
	ActiveAssignment string           `json:"activeAssignment,omitempty"`
	LatestAssignment string           `json:"latestAssignment,omitempty"`
	LatestStatus     string           `json:"latestStatus,omitempty"`
	Reports          []CrewReportInfo `json:"reports,omitempty"`
}

type CrewReportInfo struct {
	AssignmentID string `json:"assignmentId,omitempty"`
	Kind         string `json:"kind"`
	NodeID       string `json:"nodeId,omitempty"`
	NodeName     string `json:"nodeName,omitempty"`
	Summary      string `json:"summary,omitempty"`
	Detail       string `json:"detail,omitempty"`
	Artifact     string `json:"artifact,omitempty"`
	CreatedAt    int64  `json:"createdAt,omitempty"`
}

// CrewTicket returns a work order with its Assignment and Report for the UI or
// debugging.
func (c *CrewService) CrewTicket(ticketID string) (CrewTicketInfo, error) {
	ticketID = strings.TrimSpace(ticketID)
	if ticketID == "" {
		return CrewTicketInfo{}, fmt.Errorf("运行 id 不能为空")
	}
	if c.store == nil {
		return CrewTicketInfo{}, fmt.Errorf("Crew 状态库未打开")
	}
	ticket, err := c.store.GetTicket(ticketID)
	if err != nil {
		return CrewTicketInfo{}, err
	}
	if ticket == nil {
		return CrewTicketInfo{}, fmt.Errorf("运行不存在: %s", ticketID)
	}
	assignments, _ := c.store.ListAssignments(ticketID)
	reports, _ := c.store.ListReports(ticketID)
	info := CrewTicketInfo{
		ID:             ticket.ID,
		CrewID:         ticket.CrewID,
		Goal:           ticket.Goal,
		Root:           ticket.Root,
		Kind:           ticket.Kind,
		Status:         ticket.Status,
		Stage:          ticket.Stage,
		ThreadID:       ticket.ThreadID,
		SourceID:       ticket.SourceID,
		SubscriptionID: ticket.SubscriptionID,
		CreatedAt:      ticket.CreatedAt,
		UpdatedAt:      ticket.UpdatedAt,
		EndedAt:        ticket.EndedAt,
		Attempts:       len(assignments),
	}
	if len(assignments) > 0 {
		info.LatestAssignment = assignments[len(assignments)-1].ID
		info.LatestStatus = assignments[len(assignments)-1].Status
		for _, a := range assignments {
			if a.Status == "running" || a.Status == "pending" {
				info.ActiveAssignment = a.ID
			}
		}
	}
	for _, r := range reports {
		info.Reports = append(info.Reports, CrewReportInfo{
			AssignmentID: r.AssignmentID,
			Kind:         r.Kind,
			NodeID:       r.NodeID,
			NodeName:     r.NodeName,
			Summary:      r.Summary,
			Detail:       r.Detail,
			Artifact:     r.Artifact,
			CreatedAt:    r.CreatedAt,
		})
	}
	return info, nil
}
