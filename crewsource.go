package main

import (
	"fmt"
	"strings"
	"sync/atomic"
	"time"
)

/*
 * P2: Source / Thread / Subscription.
 *
 *   - Source: where events come from (currently a local HTTP webhook, also callable directly from the UI/scripts);
 *   - Thread: persistent context around a workflow, recording source events, past Ticket results, and user notes;
 *   - Subscription: binds "a certain event type of a Source" to "which Crew / Thread / goal template",
 *     automatically creating a Ticket when an event arrives and running it via P1's resumable run.
 */

type CrewSource struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Secret    string `json:"secret,omitempty"`
	Enabled   bool   `json:"enabled"`
	CreatedAt int64  `json:"createdAt,omitempty"`
	UpdatedAt int64  `json:"updatedAt,omitempty"`
}

type CrewThreadMessage struct {
	ID        int64  `json:"id,omitempty"`
	ThreadID  string `json:"threadId,omitempty"`
	Role      string `json:"role"`
	Text      string `json:"text"`
	Meta      string `json:"meta,omitempty"`
	CreatedAt int64  `json:"createdAt,omitempty"`
}

type CrewThread struct {
	ID        string              `json:"id"`
	Title     string              `json:"title"`
	CrewID    string              `json:"crewId,omitempty"`
	Root      string              `json:"root,omitempty"`
	Status    string              `json:"status"`
	Summary   string              `json:"summary,omitempty"`
	CreatedAt int64               `json:"createdAt,omitempty"`
	UpdatedAt int64               `json:"updatedAt,omitempty"`
	Messages  []CrewThreadMessage `json:"messages,omitempty"`
	TicketIDs []string            `json:"ticketIds,omitempty"`
}

type CrewSubscription struct {
	ID              string `json:"id"`
	SourceID        string `json:"sourceId"`
	EventType       string `json:"eventType,omitempty"`
	CrewID          string `json:"crewId"`
	ThreadID        string `json:"threadId,omitempty"`
	GoalTemplate    string `json:"goalTemplate,omitempty"`
	Root            string `json:"root,omitempty"`
	MandateID       string `json:"mandateId,omitempty"`
	Enabled         bool   `json:"enabled"`
	DedupeWindowMs  int64  `json:"dedupeWindowMs,omitempty"`
	LastTriggeredAt int64  `json:"lastTriggeredAt,omitempty"`
	CreatedAt       int64  `json:"createdAt,omitempty"`
	UpdatedAt       int64  `json:"updatedAt,omitempty"`
}

type CrewSourceEvent struct {
	ID        string `json:"id,omitempty"`
	SourceID  string `json:"sourceId,omitempty"`
	EventType string `json:"eventType,omitempty"`
	DedupeKey string `json:"dedupeKey,omitempty"`
	Payload   string `json:"payload,omitempty"`
	Secret    string `json:"secret,omitempty"`
}

type CrewSourceEventResult struct {
	EventID    string   `json:"eventId,omitempty"`
	Status     string   `json:"status"`
	TicketIDs  []string `json:"ticketIds,omitempty"`
	ThreadIDs  []string `json:"threadIds,omitempty"`
	Duplicates int      `json:"duplicates,omitempty"`
	Errors     []string `json:"errors,omitempty"`
}

type CrewSourceEventRecord struct {
	ID             string `json:"id"`
	SourceID       string `json:"sourceId"`
	SubscriptionID string `json:"subscriptionId,omitempty"`
	ThreadID       string `json:"threadId,omitempty"`
	TicketID       string `json:"ticketId,omitempty"`
	EventType      string `json:"eventType,omitempty"`
	DedupeKey      string `json:"dedupeKey,omitempty"`
	PayloadJSON    string `json:"payloadJson,omitempty"`
	Status         string `json:"status"`
	Error          string `json:"error,omitempty"`
	CreatedAt      int64  `json:"createdAt,omitempty"`
}

var crewIDSeq atomic.Uint64

func crewNewID(prefix string) string {
	return fmt.Sprintf("%s-%d-%d", prefix, time.Now().UnixMilli(), crewIDSeq.Add(1))
}

func (c *CrewService) requireStore() error {
	if c == nil || c.store == nil {
		return fmt.Errorf("Crew 状态库未打开")
	}
	return nil
}

// SaveCrewSource creates or updates a source. New sources are enabled by default.
func (c *CrewService) SaveCrewSource(src CrewSource) (CrewSource, error) {
	if err := c.requireStore(); err != nil {
		return src, err
	}
	src.ID = strings.TrimSpace(src.ID)
	src.Kind = strings.TrimSpace(src.Kind)
	src.Name = strings.TrimSpace(src.Name)
	src.Secret = strings.TrimSpace(src.Secret)
	if src.Kind == "" {
		src.Kind = "webhook"
	}
	now := c.now().UnixMilli()
	var existing *CrewSource
	if src.ID != "" {
		existing, _ = c.store.GetSource(src.ID)
	}
	if existing == nil {
		if !src.Enabled {
			src.Enabled = true
		}
	} else {
		src.CreatedAt = existing.CreatedAt
		if src.Name == "" {
			src.Name = existing.Name
		}
		if src.Secret == "" && existing.Secret != "" {
			src.Secret = existing.Secret
		}
	}
	if src.Name == "" {
		src.Name = src.ID
	}
	return c.store.SaveSource(src, now)
}

func (c *CrewService) ListCrewSources() []CrewSource {
	if c == nil || c.store == nil {
		return nil
	}
	list, err := c.store.ListSources()
	if err != nil {
		return nil
	}
	return list
}

func (c *CrewService) DeleteCrewSource(id string) error {
	if err := c.requireStore(); err != nil {
		return err
	}
	return c.store.DeleteSource(id)
}

// SaveCrewThread creates or updates a thread.
func (c *CrewService) SaveCrewThread(thread CrewThread) (CrewThread, error) {
	if err := c.requireStore(); err != nil {
		return thread, err
	}
	thread.ID = strings.TrimSpace(thread.ID)
	thread.Title = strings.TrimSpace(thread.Title)
	thread.CrewID = strings.TrimSpace(thread.CrewID)
	thread.Root = strings.TrimSpace(thread.Root)
	thread.Status = strings.TrimSpace(thread.Status)
	if thread.Root == "" {
		thread.Root = c.crewRoot()
	}
	if thread.Status == "" {
		thread.Status = "open"
	}
	if thread.Title == "" {
		thread.Title = "工作线程"
	}
	now := c.now().UnixMilli()
	if thread.ID != "" {
		if existing, _ := c.store.GetThread(thread.ID); existing != nil {
			thread.CreatedAt = existing.CreatedAt
			if thread.CrewID == "" {
				thread.CrewID = existing.CrewID
			}
			if thread.Root == "" {
				thread.Root = existing.Root
			}
		}
	}
	return c.store.SaveThread(thread, now)
}

func (c *CrewService) ListCrewThreads(crewID string) []CrewThread {
	if c == nil || c.store == nil {
		return nil
	}
	list, err := c.store.ListThreads(crewID)
	if err != nil {
		return nil
	}
	return list
}

// CrewThreadDetail returns a thread along with its messages and associated Tickets.
func (c *CrewService) CrewThreadDetail(threadID string) (CrewThread, error) {
	threadID = strings.TrimSpace(threadID)
	if err := c.requireStore(); err != nil {
		return CrewThread{}, err
	}
	if threadID == "" {
		return CrewThread{}, fmt.Errorf("线程 id 不能为空")
	}
	thread, err := c.store.GetThread(threadID)
	if err != nil {
		return CrewThread{}, err
	}
	if thread == nil {
		return CrewThread{}, fmt.Errorf("线程不存在: %s", threadID)
	}
	out := *thread
	out.Messages, _ = c.store.ListThreadMessages(threadID, 200)
	out.TicketIDs, _ = c.store.ListTicketIDsByThread(threadID)
	return out, nil
}

func (c *CrewService) DeleteCrewThread(threadID string) error {
	if err := c.requireStore(); err != nil {
		return err
	}
	return c.store.DeleteThread(threadID)
}

func (c *CrewService) AppendCrewThreadMessage(threadID, role, text string) (CrewThreadMessage, error) {
	if err := c.requireStore(); err != nil {
		return CrewThreadMessage{}, err
	}
	threadID = strings.TrimSpace(threadID)
	if threadID == "" {
		return CrewThreadMessage{}, fmt.Errorf("线程 id 不能为空")
	}
	if thread, _ := c.store.GetThread(threadID); thread == nil {
		return CrewThreadMessage{}, fmt.Errorf("线程不存在: %s", threadID)
	}
	role = strings.TrimSpace(role)
	if role == "" {
		role = "user"
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return CrewThreadMessage{}, fmt.Errorf("消息内容不能为空")
	}
	return c.store.AddThreadMessage(CrewThreadMessage{
		ThreadID: threadID,
		Role:     role,
		Text:     text,
	}, c.now().UnixMilli())
}

// SaveCrewSubscription creates or updates a subscription rule.
func (c *CrewService) SaveCrewSubscription(sub CrewSubscription) (CrewSubscription, error) {
	if err := c.requireStore(); err != nil {
		return sub, err
	}
	sub.ID = strings.TrimSpace(sub.ID)
	sub.SourceID = strings.TrimSpace(sub.SourceID)
	sub.EventType = strings.TrimSpace(sub.EventType)
	sub.CrewID = strings.TrimSpace(sub.CrewID)
	sub.ThreadID = strings.TrimSpace(sub.ThreadID)
	sub.Root = strings.TrimSpace(sub.Root)
	sub.MandateID = strings.TrimSpace(sub.MandateID)
	if sub.SourceID == "" {
		return sub, fmt.Errorf("订阅缺少来源 id")
	}
	if sub.CrewID == "" {
		return sub, fmt.Errorf("订阅缺少 Crew id")
	}
	src, _ := c.store.GetSource(sub.SourceID)
	if src == nil {
		return sub, fmt.Errorf("来源不存在: %s", sub.SourceID)
	}
	if sub.MandateID != "" {
		if m, _ := c.store.GetMandate(sub.MandateID); m == nil {
			return sub, fmt.Errorf("Mandate 不存在: %s", sub.MandateID)
		}
	}
	if sub.Root == "" {
		sub.Root = c.crewRoot()
	}
	if sub.DedupeWindowMs < 0 {
		sub.DedupeWindowMs = 0
	}
	now := c.now().UnixMilli()
	var existing *CrewSubscription
	if sub.ID != "" {
		existing, _ = c.store.GetSubscription(sub.ID)
	}
	if existing != nil {
		sub.CreatedAt = existing.CreatedAt
		sub.LastTriggeredAt = existing.LastTriggeredAt
		if sub.Root == "" {
			sub.Root = existing.Root
		}
	} else if !sub.Enabled {
		sub.Enabled = true
	}
	return c.store.SaveSubscription(sub, now)
}

func (c *CrewService) ListCrewSubscriptions(sourceID string) []CrewSubscription {
	if c == nil || c.store == nil {
		return nil
	}
	list, err := c.store.ListSubscriptions(sourceID)
	if err != nil {
		return nil
	}
	return list
}

func (c *CrewService) DeleteCrewSubscription(id string) error {
	if err := c.requireStore(); err != nil {
		return err
	}
	return c.store.DeleteSubscription(id)
}

func (c *CrewService) ListCrewSourceEvents(sourceID string, limit int) []CrewSourceEventRecord {
	if c == nil || c.store == nil {
		return nil
	}
	list, err := c.store.ListSourceEvents(sourceID, limit)
	if err != nil {
		return nil
	}
	return list
}

// threadContextFor compiles the thread's recent messages into context material for the Agent.
func (c *CrewService) threadContextFor(threadID string) string {
	threadID = strings.TrimSpace(threadID)
	if c == nil || c.store == nil || threadID == "" {
		return ""
	}
	thread, err := c.store.GetThread(threadID)
	if err != nil || thread == nil {
		return ""
	}
	msgs, err := c.store.ListThreadMessages(threadID, 30)
	if err != nil || len(msgs) == 0 {
		return ""
	}
	var b strings.Builder
	if strings.TrimSpace(thread.Title) != "" {
		b.WriteString("线程：" + thread.Title + "\n")
	}
	if strings.TrimSpace(thread.Summary) != "" {
		b.WriteString("最近摘要：" + truncateReportRunes(thread.Summary, 500) + "\n")
	}
	roleLabel := func(role string) string {
		switch strings.ToLower(strings.TrimSpace(role)) {
		case "user":
			return "用户"
		case "assistant":
			return "助手/报告"
		case "event":
			return "来源事件"
		case "system":
			return "系统"
		default:
			return role
		}
	}
	for _, m := range msgs {
		text := strings.TrimSpace(m.Text)
		if text == "" {
			continue
		}
		b.WriteString("- [" + roleLabel(m.Role) + "] " + truncateReportRunes(text, 800) + "\n")
	}
	return truncateReportRunes(strings.TrimSpace(b.String()), 6000)
}

func crewCompactPayload(payload string, limit int) string {
	payload = strings.TrimSpace(payload)
	if payload == "" {
		return ""
	}
	if limit <= 0 {
		limit = 1200
	}
	return truncateReportRunes(payload, limit)
}

func formatCrewSourceEventText(source CrewSource, ev CrewSourceEvent) string {
	payload := crewCompactPayload(ev.Payload, 1500)
	line := fmt.Sprintf("来源事件 [%s] %s", firstNonEmpty(source.Name, source.ID), firstNonEmpty(ev.EventType, "event"))
	if strings.TrimSpace(ev.DedupeKey) != "" {
		line += "（key=" + ev.DedupeKey + "）"
	}
	if payload != "" {
		line += "\n" + payload
	}
	return line
}

func renderCrewGoalTemplate(tpl string, source CrewSource, ev CrewSourceEvent) string {
	payload := crewCompactPayload(ev.Payload, 2000)
	repl := strings.NewReplacer(
		"{{source}}", source.ID,
		"{{sourceName}}", firstNonEmpty(source.Name, source.ID),
		"{{eventType}}", firstNonEmpty(ev.EventType, "event"),
		"{{payload}}", payload,
		"{{dedupeKey}}", ev.DedupeKey,
		"{{eventId}}", ev.ID,
	)
	goal := strings.TrimSpace(repl.Replace(tpl))
	if goal != "" {
		return goal
	}
	goal = fmt.Sprintf("[%s] %s", firstNonEmpty(source.Name, source.ID), firstNonEmpty(ev.EventType, "event"))
	if payload != "" {
		goal += "\n" + crewCompactPayload(payload, 1500)
	}
	return goal
}

func crewEventThreadTitle(source CrewSource, ev CrewSourceEvent) string {
	title := strings.TrimSpace(ev.EventType)
	if title == "" {
		title = firstNonEmpty(source.Name, source.ID, "工作线程")
	}
	if payload := crewCompactPayload(ev.Payload, 60); payload != "" {
		title += " · " + strings.ReplaceAll(payload, "\n", " ")
	}
	return truncateReportRunes(title, 80)
}

// IngestCrewSourceEvent accepts a source event, creates a thread/ticket per subscription rules, and starts a run.
func (c *CrewService) IngestCrewSourceEvent(ev CrewSourceEvent) (CrewSourceEventResult, error) {
	if err := c.requireStore(); err != nil {
		return CrewSourceEventResult{}, err
	}
	ev.SourceID = strings.TrimSpace(ev.SourceID)
	ev.EventType = strings.TrimSpace(ev.EventType)
	ev.DedupeKey = strings.TrimSpace(ev.DedupeKey)
	ev.ID = strings.TrimSpace(ev.ID)
	if ev.SourceID == "" {
		return CrewSourceEventResult{}, fmt.Errorf("来源 id 不能为空")
	}
	source, err := c.store.GetSource(ev.SourceID)
	if err != nil {
		return CrewSourceEventResult{}, err
	}
	if source == nil {
		return CrewSourceEventResult{}, fmt.Errorf("来源不存在: %s", ev.SourceID)
	}
	if strings.TrimSpace(source.Secret) != "" && strings.TrimSpace(ev.Secret) != strings.TrimSpace(source.Secret) {
		return CrewSourceEventResult{}, fmt.Errorf("来源密钥不匹配")
	}
	result := CrewSourceEventResult{EventID: ev.ID, Status: "ignored"}
	if ev.ID == "" {
		ev.ID = crewNewID("evt")
		result.EventID = ev.ID
	}
	if ev.EventType == "" {
		ev.EventType = "event"
	}
	if !source.Enabled {
		return result, nil
	}
	subs, err := c.store.ListSubscriptions(ev.SourceID)
	if err != nil {
		return result, err
	}
	if len(subs) == 0 {
		return result, nil
	}
	dedupeKey := firstNonEmpty(ev.DedupeKey, ev.ID)
	now := c.now().UnixMilli()
	seenThreads := map[string]bool{}
	for _, sub := range subs {
		if !sub.Enabled {
			continue
		}
		if sub.EventType != "" && sub.EventType != "*" && !strings.EqualFold(sub.EventType, ev.EventType) {
			continue
		}
		if c.store.HasSourceEventDedupe(sub.ID, dedupeKey) {
			result.Duplicates++
			continue
		}
		if sub.DedupeWindowMs > 0 && sub.LastTriggeredAt > 0 && now-sub.LastTriggeredAt < sub.DedupeWindowMs {
			result.Duplicates++
			continue
		}

		root := strings.TrimSpace(sub.Root)
		if root == "" {
			root = c.crewRoot()
		}
		def, err := readCrewFile(crewFilePath(root, sub.CrewID))
		if err != nil || strings.TrimSpace(def.ID) == "" {
			msg := fmt.Sprintf("读取 Crew 失败（%s）: %v", sub.CrewID, err)
			_ = c.store.AddSourceEvent(CrewSourceEventRecord{
				SourceID:       ev.SourceID,
				SubscriptionID: sub.ID,
				EventType:      ev.EventType,
				DedupeKey:      dedupeKey,
				PayloadJSON:    crewCompactPayload(ev.Payload, 4000),
				Status:         "failed",
				Error:          msg,
				CreatedAt:      now,
			})
			result.Errors = append(result.Errors, msg)
			continue
		}

		threadID := strings.TrimSpace(sub.ThreadID)
		if threadID != "" {
			if existing, _ := c.store.GetThread(threadID); existing == nil {
				_, _ = c.store.SaveThread(CrewThread{
					ID:     threadID,
					Title:  crewEventThreadTitle(*source, ev),
					CrewID: sub.CrewID,
					Root:   root,
					Status: "open",
				}, now)
			}
		} else {
			threadID = crewNewID("thread")
			_, _ = c.store.SaveThread(CrewThread{
				ID:     threadID,
				Title:  crewEventThreadTitle(*source, ev),
				CrewID: sub.CrewID,
				Root:   root,
				Status: "open",
			}, now)
		}

		priorContext := c.threadContextFor(threadID)
		metaJSON := crewStoreJSON(map[string]any{
			"sourceId":       ev.SourceID,
			"eventId":        ev.ID,
			"eventType":      ev.EventType,
			"dedupeKey":      dedupeKey,
			"subscriptionId": sub.ID,
		})
		_, _ = c.store.AddThreadMessage(CrewThreadMessage{
			ThreadID: threadID,
			Role:     "event",
			Text:     formatCrewSourceEventText(*source, ev),
			Meta:     metaJSON,
		}, now)

		goal := renderCrewGoalTemplate(sub.GoalTemplate, *source, ev)
		runID, err := c.launchCrewRunMeta(def, goal, nil, "", crewRunMeta{
			ThreadID:       threadID,
			SourceID:       ev.SourceID,
			SubscriptionID: sub.ID,
			ThreadContext:  priorContext,
			Root:           root,
			MandateID:      sub.MandateID,
		})
		if err != nil {
			msg := fmt.Sprintf("启动 Crew 运行失败: %v", err)
			_ = c.store.AddSourceEvent(CrewSourceEventRecord{
				SourceID:       ev.SourceID,
				SubscriptionID: sub.ID,
				ThreadID:       threadID,
				EventType:      ev.EventType,
				DedupeKey:      dedupeKey,
				PayloadJSON:    crewCompactPayload(ev.Payload, 4000),
				Status:         "failed",
				Error:          msg,
				CreatedAt:      now,
			})
			result.Errors = append(result.Errors, msg)
			continue
		}
		_ = c.store.AddSourceEvent(CrewSourceEventRecord{
			SourceID:       ev.SourceID,
			SubscriptionID: sub.ID,
			ThreadID:       threadID,
			TicketID:       runID,
			EventType:      ev.EventType,
			DedupeKey:      dedupeKey,
			PayloadJSON:    crewCompactPayload(ev.Payload, 4000),
			Status:         "triggered",
			CreatedAt:      now,
		})
		c.store.TouchSubscriptionTriggered(sub.ID, now)
		result.TicketIDs = append(result.TicketIDs, runID)
		if !seenThreads[threadID] {
			seenThreads[threadID] = true
			result.ThreadIDs = append(result.ThreadIDs, threadID)
		}
		result.Status = "triggered"
	}
	if result.Status != "triggered" && result.Duplicates > 0 {
		result.Status = "duplicate"
	}
	return result, nil
}

// appendThreadFinalMessage writes the run's final result into the associated thread for later runs and the user to view.
func (c *CrewService) appendThreadFinalMessage(run *crewRun, kind, summary, detail string) {
	if c == nil || c.store == nil || run == nil {
		return
	}
	run.mu.RLock()
	threadID := strings.TrimSpace(run.threadID)
	ticketID := strings.TrimSpace(run.ticketID)
	if ticketID == "" {
		ticketID = run.id
	}
	run.mu.RUnlock()
	if threadID == "" {
		return
	}
	text := strings.TrimSpace(summary)
	if text == "" {
		text = strings.TrimSpace(detail)
	}
	if text == "" {
		text = "运行已结束"
	}
	now := c.now().UnixMilli()
	meta := crewStoreJSON(map[string]any{"ticketId": ticketID, "kind": strings.TrimSpace(kind)})
	_, _ = c.store.AddThreadMessage(CrewThreadMessage{
		ThreadID: threadID,
		Role:     "assistant",
		Text:     truncateReportRunes(text, 4000),
		Meta:     meta,
	}, now)
	if thread, _ := c.store.GetThread(threadID); thread != nil {
		thread.Summary = crewStoreSummary(summary)
		if thread.Summary == "" {
			thread.Summary = crewStoreSummary(detail)
		}
		_, _ = c.store.SaveThread(*thread, now)
	}
}
