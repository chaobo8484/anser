package main

import (
	"database/sql"
	"fmt"
	"strings"
	"time"
)

/* P2 persistence: Source / Thread / Subscription / SourceEvent. */

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func (s *crewStore) SaveSource(src CrewSource, now int64) (CrewSource, error) {
	if s == nil || s.db == nil {
		return CrewSource{}, fmt.Errorf("crew store 未打开")
	}
	if now == 0 {
		now = time.Now().UnixMilli()
	}
	if strings.TrimSpace(src.ID) == "" {
		src.ID = crewNewID("src")
	}
	if strings.TrimSpace(src.Kind) == "" {
		src.Kind = "webhook"
	}
	if src.CreatedAt == 0 {
		src.CreatedAt = now
	}
	src.UpdatedAt = now
	_, err := s.db.Exec(
		`INSERT INTO crew_sources(id,kind,name,secret,enabled,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?)
		 ON CONFLICT(id) DO UPDATE SET
		   kind=excluded.kind, name=excluded.name, secret=excluded.secret,
		   enabled=excluded.enabled, updated_at=excluded.updated_at`,
		src.ID, src.Kind, src.Name, src.Secret, boolToInt(src.Enabled), src.CreatedAt, src.UpdatedAt,
	)
	return src, err
}

func (s *crewStore) ListSources() ([]CrewSource, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	rows, err := s.db.Query(
		`SELECT id,kind,name,secret,enabled,created_at,updated_at FROM crew_sources ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CrewSource
	for rows.Next() {
		var src CrewSource
		var enabled int
		if err := rows.Scan(&src.ID, &src.Kind, &src.Name, &src.Secret, &enabled, &src.CreatedAt, &src.UpdatedAt); err != nil {
			return nil, err
		}
		src.Enabled = enabled != 0
		out = append(out, src)
	}
	return out, rows.Err()
}

func (s *crewStore) GetSource(id string) (*CrewSource, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	var src CrewSource
	var enabled int
	err := s.db.QueryRow(
		`SELECT id,kind,name,secret,enabled,created_at,updated_at FROM crew_sources WHERE id=?`,
		strings.TrimSpace(id),
	).Scan(&src.ID, &src.Kind, &src.Name, &src.Secret, &enabled, &src.CreatedAt, &src.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	src.Enabled = enabled != 0
	return &src, nil
}

func (s *crewStore) DeleteSource(id string) error {
	if s == nil || s.db == nil {
		return nil
	}
	_, err := s.db.Exec(`DELETE FROM crew_sources WHERE id=?`, strings.TrimSpace(id))
	return err
}

func (s *crewStore) SaveThread(t CrewThread, now int64) (CrewThread, error) {
	if s == nil || s.db == nil {
		return CrewThread{}, fmt.Errorf("crew store 未打开")
	}
	if now == 0 {
		now = time.Now().UnixMilli()
	}
	if strings.TrimSpace(t.ID) == "" {
		t.ID = crewNewID("thread")
	}
	if strings.TrimSpace(t.Status) == "" {
		t.Status = "open"
	}
	if t.CreatedAt == 0 {
		t.CreatedAt = now
	}
	t.UpdatedAt = now
	_, err := s.db.Exec(
		`INSERT INTO crew_threads(id,title,crew_id,root,status,summary,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?,?)
		 ON CONFLICT(id) DO UPDATE SET
		   title=excluded.title, crew_id=excluded.crew_id, root=excluded.root,
		   status=excluded.status, summary=excluded.summary, updated_at=excluded.updated_at`,
		t.ID, t.Title, t.CrewID, t.Root, t.Status, t.Summary, t.CreatedAt, t.UpdatedAt,
	)
	return t, err
}

func (s *crewStore) GetThread(id string) (*CrewThread, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	var t CrewThread
	err := s.db.QueryRow(
		`SELECT id,title,crew_id,root,status,summary,created_at,updated_at FROM crew_threads WHERE id=?`,
		strings.TrimSpace(id),
	).Scan(&t.ID, &t.Title, &t.CrewID, &t.Root, &t.Status, &t.Summary, &t.CreatedAt, &t.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func (s *crewStore) ListThreads(crewID string) ([]CrewThread, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	crewID = strings.TrimSpace(crewID)
	var rows *sql.Rows
	var err error
	if crewID == "" {
		rows, err = s.db.Query(
			`SELECT id,title,crew_id,root,status,summary,created_at,updated_at
			 FROM crew_threads ORDER BY updated_at DESC, created_at DESC`)
	} else {
		rows, err = s.db.Query(
			`SELECT id,title,crew_id,root,status,summary,created_at,updated_at
			 FROM crew_threads WHERE crew_id=? ORDER BY updated_at DESC, created_at DESC`, crewID)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CrewThread
	for rows.Next() {
		var t CrewThread
		if err := rows.Scan(&t.ID, &t.Title, &t.CrewID, &t.Root, &t.Status, &t.Summary, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *crewStore) DeleteThread(id string) error {
	if s == nil || s.db == nil {
		return nil
	}
	id = strings.TrimSpace(id)
	if _, err := s.db.Exec(`DELETE FROM crew_thread_messages WHERE thread_id=?`, id); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM crew_threads WHERE id=?`, id)
	return err
}

func (s *crewStore) AddThreadMessage(m CrewThreadMessage, now int64) (CrewThreadMessage, error) {
	if s == nil || s.db == nil {
		return CrewThreadMessage{}, fmt.Errorf("crew store 未打开")
	}
	if now == 0 {
		now = time.Now().UnixMilli()
	}
	if strings.TrimSpace(m.Role) == "" {
		m.Role = "system"
	}
	m.ThreadID = strings.TrimSpace(m.ThreadID)
	m.CreatedAt = now
	res, err := s.db.Exec(
		`INSERT INTO crew_thread_messages(thread_id,role,text,meta_json,created_at) VALUES(?,?,?,?,?)`,
		m.ThreadID, m.Role, m.Text, m.Meta, m.CreatedAt,
	)
	if err != nil {
		return CrewThreadMessage{}, err
	}
	m.ID, _ = res.LastInsertId()
	_, _ = s.db.Exec(`UPDATE crew_threads SET updated_at=? WHERE id=?`, now, m.ThreadID)
	return m, nil
}

func (s *crewStore) ListThreadMessages(threadID string, limit int) ([]CrewThreadMessage, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	threadID = strings.TrimSpace(threadID)
	var rows *sql.Rows
	var err error
	if limit > 0 {
		rows, err = s.db.Query(
			`SELECT id,thread_id,role,text,meta_json,created_at FROM crew_thread_messages
			 WHERE thread_id=? ORDER BY id DESC LIMIT ?`, threadID, limit)
	} else {
		rows, err = s.db.Query(
			`SELECT id,thread_id,role,text,meta_json,created_at FROM crew_thread_messages
			 WHERE thread_id=? ORDER BY id ASC`, threadID)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CrewThreadMessage
	for rows.Next() {
		var m CrewThreadMessage
		if err := rows.Scan(&m.ID, &m.ThreadID, &m.Role, &m.Text, &m.Meta, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if limit > 0 {
		for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
			out[i], out[j] = out[j], out[i]
		}
	}
	return out, nil
}

func (s *crewStore) SaveSubscription(sub CrewSubscription, now int64) (CrewSubscription, error) {
	if s == nil || s.db == nil {
		return CrewSubscription{}, fmt.Errorf("crew store 未打开")
	}
	if now == 0 {
		now = time.Now().UnixMilli()
	}
	if strings.TrimSpace(sub.ID) == "" {
		sub.ID = crewNewID("sub")
	}
	if sub.CreatedAt == 0 {
		sub.CreatedAt = now
	}
	sub.UpdatedAt = now
	_, err := s.db.Exec(
		`INSERT INTO crew_subscriptions(id,source_id,event_type,crew_id,thread_id,goal_template,root,mandate_id,enabled,dedupe_window_ms,last_triggered_at,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)
		 ON CONFLICT(id) DO UPDATE SET
		   source_id=excluded.source_id, event_type=excluded.event_type, crew_id=excluded.crew_id,
		   thread_id=excluded.thread_id, goal_template=excluded.goal_template, root=excluded.root,
		   mandate_id=excluded.mandate_id,
		   enabled=excluded.enabled, dedupe_window_ms=excluded.dedupe_window_ms, updated_at=excluded.updated_at`,
		sub.ID, sub.SourceID, sub.EventType, sub.CrewID, sub.ThreadID, sub.GoalTemplate, sub.Root,
		sub.MandateID, boolToInt(sub.Enabled), sub.DedupeWindowMs, sub.LastTriggeredAt, sub.CreatedAt, sub.UpdatedAt,
	)
	return sub, err
}

func (s *crewStore) ListSubscriptions(sourceID string) ([]CrewSubscription, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	sourceID = strings.TrimSpace(sourceID)
	var rows *sql.Rows
	var err error
	if sourceID == "" {
		rows, err = s.db.Query(
			`SELECT id,source_id,event_type,crew_id,thread_id,goal_template,root,mandate_id,enabled,dedupe_window_ms,last_triggered_at,created_at,updated_at
			 FROM crew_subscriptions ORDER BY created_at ASC, id ASC`)
	} else {
		rows, err = s.db.Query(
			`SELECT id,source_id,event_type,crew_id,thread_id,goal_template,root,mandate_id,enabled,dedupe_window_ms,last_triggered_at,created_at,updated_at
			 FROM crew_subscriptions WHERE source_id=? AND enabled=1 ORDER BY created_at ASC, id ASC`, sourceID)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CrewSubscription
	for rows.Next() {
		var sub CrewSubscription
		var enabled int
		if err := rows.Scan(
			&sub.ID, &sub.SourceID, &sub.EventType, &sub.CrewID, &sub.ThreadID,
			&sub.GoalTemplate, &sub.Root, &sub.MandateID, &enabled, &sub.DedupeWindowMs,
			&sub.LastTriggeredAt, &sub.CreatedAt, &sub.UpdatedAt,
		); err != nil {
			return nil, err
		}
		sub.Enabled = enabled != 0
		out = append(out, sub)
	}
	return out, rows.Err()
}

func (s *crewStore) GetSubscription(id string) (*CrewSubscription, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	var sub CrewSubscription
	var enabled int
	err := s.db.QueryRow(
		`SELECT id,source_id,event_type,crew_id,thread_id,goal_template,root,mandate_id,enabled,dedupe_window_ms,last_triggered_at,created_at,updated_at
		 FROM crew_subscriptions WHERE id=?`, strings.TrimSpace(id),
	).Scan(
		&sub.ID, &sub.SourceID, &sub.EventType, &sub.CrewID, &sub.ThreadID,
		&sub.GoalTemplate, &sub.Root, &sub.MandateID, &enabled, &sub.DedupeWindowMs,
		&sub.LastTriggeredAt, &sub.CreatedAt, &sub.UpdatedAt,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	sub.Enabled = enabled != 0
	return &sub, nil
}

func (s *crewStore) DeleteSubscription(id string) error {
	if s == nil || s.db == nil {
		return nil
	}
	_, err := s.db.Exec(`DELETE FROM crew_subscriptions WHERE id=?`, strings.TrimSpace(id))
	return err
}

func (s *crewStore) TouchSubscriptionTriggered(id string, now int64) {
	if s == nil || s.db == nil {
		return
	}
	_, _ = s.db.Exec(`UPDATE crew_subscriptions SET last_triggered_at=?, updated_at=? WHERE id=?`, now, now, id)
}

func (s *crewStore) HasSourceEventDedupe(subscriptionID, dedupeKey string) bool {
	if s == nil || s.db == nil || strings.TrimSpace(dedupeKey) == "" {
		return false
	}
	var count int
	err := s.db.QueryRow(
		`SELECT COUNT(1) FROM crew_source_events WHERE subscription_id=? AND dedupe_key=? AND status IN ('triggered','failed')`,
		strings.TrimSpace(subscriptionID), strings.TrimSpace(dedupeKey),
	).Scan(&count)
	return err == nil && count > 0
}

func (s *crewStore) AddSourceEvent(e CrewSourceEventRecord) error {
	if s == nil || s.db == nil {
		return nil
	}
	if strings.TrimSpace(e.ID) == "" {
		e.ID = crewNewID("evt")
	}
	if e.CreatedAt == 0 {
		e.CreatedAt = time.Now().UnixMilli()
	}
	_, err := s.db.Exec(
		`INSERT INTO crew_source_events(id,source_id,subscription_id,thread_id,ticket_id,event_type,dedupe_key,payload_json,status,error,created_at)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		e.ID, e.SourceID, e.SubscriptionID, e.ThreadID, e.TicketID, e.EventType,
		e.DedupeKey, e.PayloadJSON, e.Status, e.Error, e.CreatedAt,
	)
	return err
}

func (s *crewStore) ListSourceEvents(sourceID string, limit int) ([]CrewSourceEventRecord, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	if limit <= 0 {
		limit = 50
	}
	sourceID = strings.TrimSpace(sourceID)
	var rows *sql.Rows
	var err error
	if sourceID == "" {
		rows, err = s.db.Query(
			`SELECT id,source_id,subscription_id,thread_id,ticket_id,event_type,dedupe_key,payload_json,status,error,created_at
			 FROM crew_source_events ORDER BY created_at DESC, id DESC LIMIT ?`, limit)
	} else {
		rows, err = s.db.Query(
			`SELECT id,source_id,subscription_id,thread_id,ticket_id,event_type,dedupe_key,payload_json,status,error,created_at
			 FROM crew_source_events WHERE source_id=? ORDER BY created_at DESC, id DESC LIMIT ?`,
			sourceID, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CrewSourceEventRecord
	for rows.Next() {
		var e CrewSourceEventRecord
		if err := rows.Scan(&e.ID, &e.SourceID, &e.SubscriptionID, &e.ThreadID, &e.TicketID,
			&e.EventType, &e.DedupeKey, &e.PayloadJSON, &e.Status, &e.Error, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *crewStore) ListTicketIDsByThread(threadID string) ([]string, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	rows, err := s.db.Query(
		`SELECT id FROM crew_tickets WHERE thread_id=? ORDER BY created_at ASC, id ASC`,
		strings.TrimSpace(threadID),
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
