package main

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

/*
 * P1: Persistent Crew run state (SQLite).
 *
 * Shares a local DB with chat history (%APPDATA%/Anser/anser.db) but uses
 * dedicated tables:
 *   - crew_tickets: a work ticket storing the original request snapshot for
 *     recovery after restart;
 *   - crew_assignments: one execution attempt; the same Ticket may have
 *     multiple attempts;
 *   - crew_reports: structured reports recording progress, waiting for a
 *     human, results, failures, etc.
 *
 * .anser/runs still holds run artifacts (reports, artifacts, events.jsonl) and
 * archive snapshots; this store owns the recoverable run state machine. When
 * SQLite cannot be opened, it falls back to the original in-memory path.
 */

const crewStoreSchemaVersion = 6

type crewTicket struct {
	ID             string
	CrewID         string
	Goal           string
	Root           string
	Kind           string // "crew" (a Crew designed in Build) or "sequential" (StartRequest)
	Payload        string // JSON snapshot of the input for Kind
	Status         string // "open" | "ended"
	Stage          string // queued/running/done/failed/stopped/needs_review/accepted/discarded
	ThreadID       string
	SourceID       string
	SubscriptionID string
	MandateID      string
	CreatedAt      int64
	UpdatedAt      int64
	EndedAt        int64
}

type crewAssignment struct {
	ID        string
	TicketID  string
	Attempt   int
	Status    string // pending/running/completed/failed/stopped/interrupted/needs_review
	Reason    string
	StartedAt int64
	EndedAt   int64
	UpdatedAt int64
}

type crewReport struct {
	ID           int64
	TicketID     string
	AssignmentID string
	Kind         string // progress/waiting/ready/blocked/failed/stopped
	NodeID       string
	NodeName     string
	Summary      string
	Detail       string
	Artifact     string
	CreatedAt    int64
}

type crewStore struct {
	db   *sql.DB
	path string
}

// crewStorePath returns the production Crew state DB path; in tests it returns
// an empty string and callers use the original path.
func crewStorePath() string {
	if runningUnderTest() {
		return ""
	}
	return filepath.Join(configDir(), "anser.db")
}

func openCrewStore(path string) (*crewStore, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, fmt.Errorf("crew sqlite 路径为空")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; PRAGMA busy_timeout=5000; PRAGMA foreign_keys=ON;`); err != nil {
		_ = db.Close()
		return nil, err
	}
	s := &crewStore{db: db, path: path}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *crewStore) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *crewStore) migrate() error {
	const schema = `
CREATE TABLE IF NOT EXISTS crew_meta (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS crew_tickets (
  id TEXT PRIMARY KEY,
  crew_id TEXT NOT NULL DEFAULT '',
  goal TEXT NOT NULL DEFAULT '',
  root TEXT NOT NULL DEFAULT '',
  kind TEXT NOT NULL DEFAULT '',
  payload_json TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'open',
  stage TEXT NOT NULL DEFAULT '',
  thread_id TEXT NOT NULL DEFAULT '',
  source_id TEXT NOT NULL DEFAULT '',
  subscription_id TEXT NOT NULL DEFAULT '',
  mandate_id TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL DEFAULT 0,
  ended_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_crew_tickets_root_status
  ON crew_tickets(root, status, created_at);
CREATE TABLE IF NOT EXISTS crew_assignments (
  id TEXT PRIMARY KEY,
  ticket_id TEXT NOT NULL,
  attempt INTEGER NOT NULL DEFAULT 1,
  status TEXT NOT NULL DEFAULT 'pending',
  reason TEXT NOT NULL DEFAULT '',
  started_at INTEGER NOT NULL DEFAULT 0,
  ended_at INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_crew_assignments_ticket
  ON crew_assignments(ticket_id, attempt);
CREATE TABLE IF NOT EXISTS crew_reports (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  ticket_id TEXT NOT NULL,
  assignment_id TEXT NOT NULL DEFAULT '',
  kind TEXT NOT NULL DEFAULT '',
  node_id TEXT NOT NULL DEFAULT '',
  node_name TEXT NOT NULL DEFAULT '',
  summary TEXT NOT NULL DEFAULT '',
  detail TEXT NOT NULL DEFAULT '',
  artifact TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_crew_reports_ticket
  ON crew_reports(ticket_id, id);
CREATE TABLE IF NOT EXISTS crew_sources (
  id TEXT PRIMARY KEY,
  kind TEXT NOT NULL DEFAULT 'webhook',
  name TEXT NOT NULL DEFAULT '',
  secret TEXT NOT NULL DEFAULT '',
  enabled INTEGER NOT NULL DEFAULT 1,
  created_at INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS crew_threads (
  id TEXT PRIMARY KEY,
  title TEXT NOT NULL DEFAULT '',
  crew_id TEXT NOT NULL DEFAULT '',
  root TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'open',
  summary TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_crew_threads_crew
  ON crew_threads(crew_id, updated_at);
CREATE TABLE IF NOT EXISTS crew_thread_messages (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  thread_id TEXT NOT NULL,
  role TEXT NOT NULL DEFAULT '',
  text TEXT NOT NULL DEFAULT '',
  meta_json TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_crew_thread_messages_thread
  ON crew_thread_messages(thread_id, id);
CREATE TABLE IF NOT EXISTS crew_subscriptions (
  id TEXT PRIMARY KEY,
  source_id TEXT NOT NULL DEFAULT '',
  event_type TEXT NOT NULL DEFAULT '',
  crew_id TEXT NOT NULL DEFAULT '',
  thread_id TEXT NOT NULL DEFAULT '',
  goal_template TEXT NOT NULL DEFAULT '',
  root TEXT NOT NULL DEFAULT '',
  enabled INTEGER NOT NULL DEFAULT 1,
  dedupe_window_ms INTEGER NOT NULL DEFAULT 0,
  last_triggered_at INTEGER NOT NULL DEFAULT 0,
  mandate_id TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_crew_subscriptions_source
  ON crew_subscriptions(source_id, enabled);
CREATE TABLE IF NOT EXISTS crew_source_events (
  id TEXT PRIMARY KEY,
  source_id TEXT NOT NULL DEFAULT '',
  subscription_id TEXT NOT NULL DEFAULT '',
  thread_id TEXT NOT NULL DEFAULT '',
  ticket_id TEXT NOT NULL DEFAULT '',
  event_type TEXT NOT NULL DEFAULT '',
  dedupe_key TEXT NOT NULL DEFAULT '',
  payload_json TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT '',
  error TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_crew_source_events_dedupe
  ON crew_source_events(subscription_id, dedupe_key);
CREATE TABLE IF NOT EXISTS crew_board_posts (
  id TEXT PRIMARY KEY,
  run_id TEXT NOT NULL,
  node_id TEXT NOT NULL DEFAULT '',
  node_name TEXT NOT NULL DEFAULT '',
  kind TEXT NOT NULL DEFAULT 'update',
  text TEXT NOT NULL DEFAULT '',
  to_node_id TEXT NOT NULL DEFAULT '',
  to_node_name TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_crew_board_posts_run
  ON crew_board_posts(run_id, created_at, id);
CREATE TABLE IF NOT EXISTS crew_run_metrics (
  run_id TEXT PRIMARY KEY,
  crew_id TEXT NOT NULL DEFAULT '',
  root TEXT NOT NULL DEFAULT '',
  goal TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT '',
  report_kind TEXT NOT NULL DEFAULT '',
  board_enabled INTEGER NOT NULL DEFAULT 1,
  mandate_id TEXT NOT NULL DEFAULT '',
  policy_id TEXT NOT NULL DEFAULT '',
  started_at INTEGER NOT NULL DEFAULT 0,
  ended_at INTEGER NOT NULL DEFAULT 0,
  duration_ms INTEGER NOT NULL DEFAULT 0,
  attempts INTEGER NOT NULL DEFAULT 0,
  cost REAL NOT NULL DEFAULT 0,
  tokens INTEGER NOT NULL DEFAULT 0,
  board_posts INTEGER NOT NULL DEFAULT 0,
  progress_posts INTEGER NOT NULL DEFAULT 0,
  findings INTEGER NOT NULL DEFAULT 0,
  failed_hypotheses INTEGER NOT NULL DEFAULT 0,
  blockers INTEGER NOT NULL DEFAULT 0,
  requests INTEGER NOT NULL DEFAULT 0,
  handoffs INTEGER NOT NULL DEFAULT 0,
  reports INTEGER NOT NULL DEFAULT 0,
  error TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_crew_run_metrics_crew
  ON crew_run_metrics(crew_id, ended_at);
CREATE TABLE IF NOT EXISTS crew_policies (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL DEFAULT '',
  description TEXT NOT NULL DEFAULT '',
  allowed_agents_json TEXT NOT NULL DEFAULT '[]',
  allow_shell INTEGER NOT NULL DEFAULT 1,
  allow_writes INTEGER NOT NULL DEFAULT 1,
  max_cost_usd REAL NOT NULL DEFAULT 0,
  max_tokens INTEGER NOT NULL DEFAULT 0,
  max_minutes INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS crew_mandates (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL DEFAULT '',
  policy_id TEXT NOT NULL DEFAULT '',
  root TEXT NOT NULL DEFAULT '',
  max_cost_usd REAL NOT NULL DEFAULT 0,
  max_tokens INTEGER NOT NULL DEFAULT 0,
  max_minutes INTEGER NOT NULL DEFAULT 0,
  expires_at INTEGER NOT NULL DEFAULT 0,
  enabled INTEGER NOT NULL DEFAULT 1,
  created_at INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL DEFAULT 0
);
`
	if _, err := s.db.Exec(schema); err != nil {
		return err
	}
	for _, col := range []struct {
		name string
		ddl  string
	}{
		{"thread_id", "TEXT NOT NULL DEFAULT ''"},
		{"source_id", "TEXT NOT NULL DEFAULT ''"},
		{"subscription_id", "TEXT NOT NULL DEFAULT ''"},
		{"mandate_id", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := s.ensureColumn("crew_tickets", col.name, col.ddl); err != nil {
			return err
		}
	}
	for _, col := range []struct{ name, ddl string }{
		{"mandate_id", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := s.ensureColumn("crew_subscriptions", col.name, col.ddl); err != nil {
			return err
		}
	}
	for _, col := range []struct{ name, ddl string }{
		{"board_enabled", "INTEGER NOT NULL DEFAULT 1"},
		{"mandate_id", "TEXT NOT NULL DEFAULT ''"},
		{"policy_id", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := s.ensureColumn("crew_run_metrics", col.name, col.ddl); err != nil {
			return err
		}
	}
	_, _ = s.db.Exec(
		`INSERT INTO crew_meta(key,value) VALUES('schema_version',?)
		 ON CONFLICT(key) DO UPDATE SET value=excluded.value`,
		fmt.Sprintf("%d", crewStoreSchemaVersion),
	)
	return nil
}

// TicketExists reports whether a run/ticket id is already taken by persisted state.
func (s *crewStore) TicketExists(id string) bool {
	if s == nil || s.db == nil {
		return false
	}
	var count int
	err := s.db.QueryRow(`SELECT COUNT(1) FROM crew_tickets WHERE id=?`, strings.TrimSpace(id)).Scan(&count)
	return err == nil && count > 0
}

// IsTicketOpen reports whether a run still has an unfinished Ticket (protecting its archive during cleanup).
func (s *crewStore) IsTicketOpen(id string) bool {
	if s == nil || s.db == nil {
		return false
	}
	var count int
	err := s.db.QueryRow(`SELECT COUNT(1) FROM crew_tickets WHERE id=? AND status='open'`, strings.TrimSpace(id)).Scan(&count)
	return err == nil && count > 0
}

// StartTicket creates a Ticket and its first Assignment in one transaction.
func (s *crewStore) StartTicket(t crewTicket, assignmentStatus string, now int64) (crewAssignment, error) {
	if s == nil || s.db == nil {
		return crewAssignment{}, fmt.Errorf("crew store 未打开")
	}
	if now == 0 {
		now = time.Now().UnixMilli()
	}
	if t.Status == "" {
		t.Status = "open"
	}
	if t.Stage == "" {
		t.Stage = "running"
	}
	if t.CreatedAt == 0 {
		t.CreatedAt = now
	}
	if t.UpdatedAt == 0 {
		t.UpdatedAt = now
	}
	tx, err := s.db.Begin()
	if err != nil {
		return crewAssignment{}, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(
		`INSERT INTO crew_tickets(id,crew_id,goal,root,kind,payload_json,status,stage,thread_id,source_id,subscription_id,mandate_id,created_at,updated_at,ended_at)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		t.ID, t.CrewID, t.Goal, t.Root, t.Kind, t.Payload, t.Status, t.Stage,
		t.ThreadID, t.SourceID, t.SubscriptionID, t.MandateID, t.CreatedAt, t.UpdatedAt, t.EndedAt,
	); err != nil {
		return crewAssignment{}, err
	}
	a := crewAssignment{
		ID:        fmt.Sprintf("%s-a%d", t.ID, 1),
		TicketID:  t.ID,
		Attempt:   1,
		Status:    assignmentStatus,
		StartedAt: now,
		UpdatedAt: now,
	}
	if _, err := tx.Exec(
		`INSERT INTO crew_assignments(id,ticket_id,attempt,status,started_at,updated_at)
		 VALUES(?,?,?,?,?,?)`,
		a.ID, a.TicketID, a.Attempt, a.Status, a.StartedAt, a.UpdatedAt,
	); err != nil {
		return crewAssignment{}, err
	}
	if err := tx.Commit(); err != nil {
		return crewAssignment{}, err
	}
	return a, nil
}

// NewAssignment creates the next execution attempt for an existing Ticket
// (retry or restart recovery) and reopens the Ticket.
func (s *crewStore) NewAssignment(ticketID, status string, now int64) (crewAssignment, error) {
	if s == nil || s.db == nil {
		return crewAssignment{}, fmt.Errorf("crew store 未打开")
	}
	if now == 0 {
		now = time.Now().UnixMilli()
	}
	tx, err := s.db.Begin()
	if err != nil {
		return crewAssignment{}, err
	}
	defer tx.Rollback()
	var count int
	if err := tx.QueryRow(`SELECT COUNT(1) FROM crew_tickets WHERE id=?`, ticketID).Scan(&count); err != nil {
		return crewAssignment{}, err
	}
	if count == 0 {
		return crewAssignment{}, fmt.Errorf("crew ticket 不存在: %s", ticketID)
	}
	var attempt int
	if err := tx.QueryRow(
		`SELECT COALESCE(MAX(attempt),0)+1 FROM crew_assignments WHERE ticket_id=?`,
		ticketID,
	).Scan(&attempt); err != nil {
		return crewAssignment{}, err
	}
	a := crewAssignment{
		ID:        fmt.Sprintf("%s-a%d", ticketID, attempt),
		TicketID:  ticketID,
		Attempt:   attempt,
		Status:    status,
		StartedAt: now,
		UpdatedAt: now,
	}
	if _, err := tx.Exec(
		`INSERT INTO crew_assignments(id,ticket_id,attempt,status,started_at,updated_at)
		 VALUES(?,?,?,?,?,?)`,
		a.ID, a.TicketID, a.Attempt, a.Status, a.StartedAt, a.UpdatedAt,
	); err != nil {
		return crewAssignment{}, err
	}
	if _, err := tx.Exec(
		`UPDATE crew_tickets SET status='open', stage='running', ended_at=0, updated_at=? WHERE id=?`,
		now, ticketID,
	); err != nil {
		return crewAssignment{}, err
	}
	if err := tx.Commit(); err != nil {
		return crewAssignment{}, err
	}
	return a, nil
}

func (s *crewStore) GetTicket(id string) (*crewTicket, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	var t crewTicket
	err := s.db.QueryRow(
		`SELECT id,crew_id,goal,root,kind,payload_json,status,stage,thread_id,source_id,subscription_id,mandate_id,created_at,updated_at,ended_at
		 FROM crew_tickets WHERE id=?`,
		strings.TrimSpace(id),
	).Scan(&t.ID, &t.CrewID, &t.Goal, &t.Root, &t.Kind, &t.Payload, &t.Status, &t.Stage,
		&t.ThreadID, &t.SourceID, &t.SubscriptionID, &t.MandateID, &t.CreatedAt, &t.UpdatedAt, &t.EndedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func (s *crewStore) ListOpenTickets(root string) ([]crewTicket, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	rows, err := s.db.Query(
		`SELECT id,crew_id,goal,root,kind,payload_json,status,stage,thread_id,source_id,subscription_id,mandate_id,created_at,updated_at,ended_at
		 FROM crew_tickets WHERE status='open' AND root=? ORDER BY created_at ASC, id ASC`,
		strings.TrimSpace(root),
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []crewTicket
	for rows.Next() {
		var t crewTicket
		if err := rows.Scan(&t.ID, &t.CrewID, &t.Goal, &t.Root, &t.Kind, &t.Payload, &t.Status, &t.Stage,
			&t.ThreadID, &t.SourceID, &t.SubscriptionID, &t.MandateID, &t.CreatedAt, &t.UpdatedAt, &t.EndedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *crewStore) UpdateTicket(id, status, stage string, endedAt, now int64) error {
	if s == nil || s.db == nil || strings.TrimSpace(id) == "" {
		return nil
	}
	if now == 0 {
		now = time.Now().UnixMilli()
	}
	_, err := s.db.Exec(
		`UPDATE crew_tickets SET status=?, stage=?, ended_at=CASE WHEN ?>0 THEN ? ELSE ended_at END, updated_at=? WHERE id=?`,
		status, stage, endedAt, endedAt, now, id,
	)
	return err
}

// UpdateTicketStage updates only the Ticket's stage description, without
// changing open/ended or ended_at.
func (s *crewStore) UpdateTicketStage(id, stage string, now int64) error {
	if s == nil || s.db == nil || strings.TrimSpace(id) == "" {
		return nil
	}
	if now == 0 {
		now = time.Now().UnixMilli()
	}
	_, err := s.db.Exec(
		`UPDATE crew_tickets SET stage=?, updated_at=? WHERE id=?`,
		stage, now, id,
	)
	return err
}

func (s *crewStore) UpdateAssignment(id, status, reason string, endedAt, now int64) error {
	if s == nil || s.db == nil || strings.TrimSpace(id) == "" {
		return nil
	}
	if now == 0 {
		now = time.Now().UnixMilli()
	}
	_, err := s.db.Exec(
		`UPDATE crew_assignments SET status=?, reason=?, ended_at=CASE WHEN ?>0 THEN ? ELSE ended_at END, updated_at=? WHERE id=?`,
		status, reason, endedAt, endedAt, now, id,
	)
	return err
}

func (s *crewStore) LatestAssignment(ticketID string) (*crewAssignment, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	var a crewAssignment
	err := s.db.QueryRow(
		`SELECT id,ticket_id,attempt,status,reason,started_at,ended_at,updated_at
		 FROM crew_assignments WHERE ticket_id=? ORDER BY attempt DESC LIMIT 1`,
		strings.TrimSpace(ticketID),
	).Scan(&a.ID, &a.TicketID, &a.Attempt, &a.Status, &a.Reason, &a.StartedAt, &a.EndedAt, &a.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

func (s *crewStore) ListAssignments(ticketID string) ([]crewAssignment, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	rows, err := s.db.Query(
		`SELECT id,ticket_id,attempt,status,reason,started_at,ended_at,updated_at
		 FROM crew_assignments WHERE ticket_id=? ORDER BY attempt ASC`,
		strings.TrimSpace(ticketID),
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []crewAssignment
	for rows.Next() {
		var a crewAssignment
		if err := rows.Scan(&a.ID, &a.TicketID, &a.Attempt, &a.Status, &a.Reason, &a.StartedAt, &a.EndedAt, &a.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *crewStore) AddReport(r crewReport) error {
	if s == nil || s.db == nil {
		return nil
	}
	if r.CreatedAt == 0 {
		r.CreatedAt = time.Now().UnixMilli()
	}
	_, err := s.db.Exec(
		`INSERT INTO crew_reports(ticket_id,assignment_id,kind,node_id,node_name,summary,detail,artifact,created_at)
		 VALUES(?,?,?,?,?,?,?,?,?)`,
		r.TicketID, r.AssignmentID, r.Kind, r.NodeID, r.NodeName, r.Summary, r.Detail, r.Artifact, r.CreatedAt,
	)
	return err
}

func (s *crewStore) ListReports(ticketID string) ([]crewReport, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	rows, err := s.db.Query(
		`SELECT id,ticket_id,assignment_id,kind,node_id,node_name,summary,detail,artifact,created_at
		 FROM crew_reports WHERE ticket_id=? ORDER BY id ASC`,
		strings.TrimSpace(ticketID),
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []crewReport
	for rows.Next() {
		var r crewReport
		if err := rows.Scan(&r.ID, &r.TicketID, &r.AssignmentID, &r.Kind, &r.NodeID, &r.NodeName, &r.Summary, &r.Detail, &r.Artifact, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *crewStore) ensureColumn(table, column, ddl string) error {
	rows, err := s.db.Query(fmt.Sprintf(`PRAGMA table_info(%s)`, table))
	if err != nil {
		return err
	}
	exists := false
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt any
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			_ = rows.Close()
			return err
		}
		if strings.EqualFold(name, column) {
			exists = true
		}
	}
	_ = rows.Close()
	if exists {
		return nil
	}
	_, err = s.db.Exec(fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s`, table, column, ddl))
	return err
}
