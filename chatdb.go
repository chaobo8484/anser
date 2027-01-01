package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

/*
 * P1: Anser's own SQLite state database.
 *
 * File-based JSON stays for settings, Crew definitions, etc., but conversation index, message history,
 * tool calls/usage/run events move here:
 *   - conversations / conversation_segments: Anser conversation-layer mapping;
 *   - messages: message body (including thinking / tools / questions metadata);
 *   - run_events: log of run events such as tool calls, usage, errors, completion.
 *
 * LoadChatHistory reads from here first; when an old conversation is opened for the first time it
 * is read from the provider and backfilled into the database, so Crew's Build history no longer
 * depends on the provider keeping it long term.
 */

const chatDBSchemaVersion = 2

type chatDB struct {
	db   *sql.DB
	path string
}

func openChatDB(path string) (*chatDB, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, fmt.Errorf("sqlite 路径为空")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	// This app's concurrency against the local DB is low; a single connection avoids SQLite write-lock contention.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; PRAGMA busy_timeout=5000; PRAGMA foreign_keys=ON;`); err != nil {
		_ = db.Close()
		return nil, err
	}
	store := &chatDB{db: db, path: path}
	if err := store.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	// If the previous process was force-killed mid-run, status stays at running; it cannot still be running in a new process.
	_, _ = db.Exec(`UPDATE conversations SET status='stopped' WHERE status='running'`)
	return store, nil
}

func (d *chatDB) Close() error {
	if d == nil || d.db == nil {
		return nil
	}
	return d.db.Close()
}

func (d *chatDB) migrate() error {
	const schema = `
CREATE TABLE IF NOT EXISTS meta (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS conversations (
  id TEXT PRIMARY KEY,
  workdir TEXT NOT NULL DEFAULT '',
  title TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS conversation_segments (
  conversation_id TEXT NOT NULL,
  ord INTEGER NOT NULL,
  agent TEXT NOT NULL DEFAULT '',
  model TEXT NOT NULL DEFAULT '',
  session_id TEXT NOT NULL,
  created_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (conversation_id, ord)
);
CREATE INDEX IF NOT EXISTS idx_conversation_segments_session
  ON conversation_segments(session_id);
CREATE TABLE IF NOT EXISTS messages (
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  id TEXT NOT NULL UNIQUE,
  conversation_id TEXT NOT NULL,
  role TEXT NOT NULL,
  text TEXT NOT NULL DEFAULT '',
  thinking TEXT NOT NULL DEFAULT '',
  tools_json TEXT NOT NULL DEFAULT '',
  questions_json TEXT NOT NULL DEFAULT '',
  error TEXT NOT NULL DEFAULT '',
  agent TEXT NOT NULL DEFAULT '',
  model TEXT NOT NULL DEFAULT '',
  time_ms INTEGER NOT NULL DEFAULT 0,
  run_id TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_messages_conversation
  ON messages(conversation_id, seq);
CREATE TABLE IF NOT EXISTS run_events (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  conversation_id TEXT NOT NULL,
  run_id TEXT NOT NULL,
  seq INTEGER NOT NULL,
  kind TEXT NOT NULL,
  payload_json TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL DEFAULT 0,
  UNIQUE(conversation_id, run_id, seq, kind)
);
CREATE INDEX IF NOT EXISTS idx_run_events_conversation
  ON run_events(conversation_id, id);
`
	if _, err := d.db.Exec(schema); err != nil {
		return err
	}
	// Early versions created the table without the status column: add it when upgrading old databases.
	if err := d.ensureColumn("conversations", "status", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := d.ensureColumn("messages", "error", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	_, _ = d.db.Exec(
		`INSERT INTO meta(key,value) VALUES('schema_version',?)
		 ON CONFLICT(key) DO UPDATE SET value=excluded.value`,
		fmt.Sprintf("%d", chatDBSchemaVersion),
	)
	return nil
}

func (d *chatDB) ensureColumn(table, column, ddl string) error {
	rows, err := d.db.Query(fmt.Sprintf(`PRAGMA table_info(%s)`, table))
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
	_, err = d.db.Exec(fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s`, table, column, ddl))
	return err
}

func (d *chatDB) SetConversationStatus(id, status string) error {
	if d == nil || d.db == nil {
		return nil
	}
	id = normalizeConversationID(id)
	if id == "" {
		return nil
	}
	_, err := d.db.Exec(`UPDATE conversations SET status=? WHERE id=?`, strings.TrimSpace(status), id)
	return err
}

func (d *chatDB) ConversationStatus(id string) string {
	if d == nil || d.db == nil {
		return ""
	}
	id = normalizeConversationID(id)
	if id == "" {
		return ""
	}
	var status string
	if err := d.db.QueryRow(`SELECT status FROM conversations WHERE id=?`, id).Scan(&status); err != nil {
		return ""
	}
	return status
}

func historyImportedKey(id string) string {
	return "history_imported:" + normalizeConversationID(id)
}

func (d *chatDB) IsHistoryImported(id string) bool {
	if d == nil || d.db == nil {
		return false
	}
	if normalizeConversationID(id) == "" {
		return false
	}
	return d.hasMeta(historyImportedKey(id))
}

func (d *chatDB) MarkHistoryImported(id string) error {
	if d == nil || d.db == nil {
		return nil
	}
	if normalizeConversationID(id) == "" {
		return nil
	}
	return d.setMeta(historyImportedKey(id), "1")
}

func (d *chatDB) hasMeta(key string) bool {
	if d == nil || d.db == nil {
		return false
	}
	var value string
	err := d.db.QueryRow(`SELECT value FROM meta WHERE key=?`, key).Scan(&value)
	return err == nil && value != ""
}

func (d *chatDB) setMeta(key, value string) error {
	if d == nil || d.db == nil {
		return nil
	}
	_, err := d.db.Exec(
		`INSERT INTO meta(key,value) VALUES(?,?)
		 ON CONFLICT(key) DO UPDATE SET value=excluded.value`,
		key, value,
	)
	return err
}

// ImportLegacyConversations migrates conversation mappings from chat-conversations.json into the database.
func (d *chatDB) ImportLegacyConversations(items []chatConversation) error {
	if d == nil || d.db == nil {
		return nil
	}
	tx, err := d.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, conv := range items {
		id := normalizeConversationID(conv.ID)
		if id == "" {
			continue
		}
		if _, err := tx.Exec(
			`INSERT INTO conversations(id,workdir,title,created_at,updated_at)
			 VALUES(?,?,?,?,?)
			 ON CONFLICT(id) DO UPDATE SET
			   workdir=CASE WHEN conversations.workdir='' THEN excluded.workdir ELSE conversations.workdir END,
			   title=CASE WHEN conversations.title='' THEN excluded.title ELSE conversations.title END,
			   updated_at=MAX(conversations.updated_at, excluded.updated_at)`,
			id, conv.Workdir, conv.Title, conv.CreatedAt, conv.UpdatedAt,
		); err != nil {
			return err
		}
		for i, seg := range conv.Segments {
			if strings.TrimSpace(seg.SessionID) == "" {
				continue
			}
			if _, err := tx.Exec(
				`INSERT OR IGNORE INTO conversation_segments(conversation_id,ord,agent,model,session_id,created_at)
				 VALUES(?,?,?,?,?,?)`,
				id, i, seg.Agent, seg.Model, seg.SessionID, seg.CreatedAt,
			); err != nil {
				return err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return d.setMeta("conversations_json_migrated", "1")
}

func (d *chatDB) EnsureConversation(id, workdir, title string, now int64) error {
	if d == nil || d.db == nil {
		return nil
	}
	id = normalizeConversationID(id)
	if id == "" {
		return nil
	}
	_, err := d.db.Exec(
		`INSERT INTO conversations(id,workdir,title,created_at,updated_at)
		 VALUES(?,?,?,?,?)
		 ON CONFLICT(id) DO UPDATE SET
		   workdir=CASE WHEN conversations.workdir='' THEN excluded.workdir ELSE conversations.workdir END,
		   title=CASE WHEN conversations.title='' THEN excluded.title ELSE conversations.title END,
		   updated_at=MAX(conversations.updated_at, excluded.updated_at)`,
		id, strings.TrimSpace(workdir), strings.TrimSpace(title), now, now,
	)
	return err
}

func (d *chatDB) AddSegment(conversationID string, seg chatConversationSegment) error {
	if d == nil || d.db == nil {
		return nil
	}
	id := normalizeConversationID(conversationID)
	sessionID := strings.TrimSpace(seg.SessionID)
	if id == "" || sessionID == "" {
		return nil
	}
	// Adding the same provider session again to the same conversation does not write a new segment.
	var existing int
	_ = d.db.QueryRow(
		`SELECT COUNT(1) FROM conversation_segments WHERE conversation_id=? AND session_id=?`,
		id, sessionID,
	).Scan(&existing)
	if existing > 0 {
		return nil
	}
	var next int
	_ = d.db.QueryRow(
		`SELECT COALESCE(MAX(ord)+1,0) FROM conversation_segments WHERE conversation_id=?`,
		id,
	).Scan(&next)
	_, err := d.db.Exec(
		`INSERT INTO conversation_segments(conversation_id,ord,agent,model,session_id,created_at)
		 VALUES(?,?,?,?,?,?)`,
		id, next, seg.Agent, seg.Model, sessionID, seg.CreatedAt,
	)
	return err
}

func (d *chatDB) RemoveConversation(id string) error {
	if d == nil || d.db == nil {
		return nil
	}
	id = normalizeConversationID(id)
	if id == "" {
		return nil
	}
	tx, err := d.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{
		`DELETE FROM messages WHERE conversation_id=?`,
		`DELETE FROM run_events WHERE conversation_id=?`,
		`DELETE FROM conversation_segments WHERE conversation_id=?`,
		`DELETE FROM conversations WHERE id=?`,
	} {
		if _, err := tx.Exec(q, id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM meta WHERE key=?`, historyImportedKey(id)); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *chatDB) getConversation(id string) (chatConversation, bool) {
	if d == nil || d.db == nil {
		return chatConversation{}, false
	}
	id = normalizeConversationID(id)
	if id == "" {
		return chatConversation{}, false
	}
	var conv chatConversation
	err := d.db.QueryRow(
		`SELECT id,workdir,title,created_at,updated_at FROM conversations WHERE id=?`,
		id,
	).Scan(&conv.ID, &conv.Workdir, &conv.Title, &conv.CreatedAt, &conv.UpdatedAt)
	if err != nil {
		return chatConversation{}, false
	}
	rows, err := d.db.Query(
		`SELECT agent,model,session_id,created_at FROM conversation_segments
		 WHERE conversation_id=? ORDER BY ord ASC`,
		id,
	)
	if err == nil {
		for rows.Next() {
			var seg chatConversationSegment
			if err := rows.Scan(&seg.Agent, &seg.Model, &seg.SessionID, &seg.CreatedAt); err == nil {
				conv.Segments = append(conv.Segments, seg)
			}
		}
		_ = rows.Close()
	}
	return conv, true
}

func (d *chatDB) ListConversations() ([]chatConversation, error) {
	if d == nil || d.db == nil {
		return nil, nil
	}
	rows, err := d.db.Query(
		`SELECT id,workdir,title,created_at,updated_at FROM conversations ORDER BY updated_at DESC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []chatConversation
	for rows.Next() {
		var conv chatConversation
		if err := rows.Scan(&conv.ID, &conv.Workdir, &conv.Title, &conv.CreatedAt, &conv.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, conv)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		segRows, err := d.db.Query(
			`SELECT agent,model,session_id,created_at FROM conversation_segments
			 WHERE conversation_id=? ORDER BY ord ASC`,
			out[i].ID,
		)
		if err != nil {
			continue
		}
		for segRows.Next() {
			var seg chatConversationSegment
			if err := segRows.Scan(&seg.Agent, &seg.Model, &seg.SessionID, &seg.CreatedAt); err == nil {
				out[i].Segments = append(out[i].Segments, seg)
			}
		}
		_ = segRows.Close()
	}
	return out, nil
}

func (d *chatDB) SessionIDSet() map[string]bool {
	out := map[string]bool{}
	if d == nil || d.db == nil {
		return out
	}
	rows, err := d.db.Query(`SELECT session_id FROM conversation_segments`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil && strings.TrimSpace(id) != "" {
			out[strings.TrimSpace(id)] = true
		}
	}
	return out
}

func (d *chatDB) latestTitle(id string) string {
	if d == nil || d.db == nil {
		return ""
	}
	var title string
	_ = d.db.QueryRow(`SELECT title FROM conversations WHERE id=?`, normalizeConversationID(id)).Scan(&title)
	return title
}

func (d *chatDB) InsertUserMessage(runID, conversationID, text, agent, model string, ts int64) error {
	if d == nil || d.db == nil {
		return nil
	}
	id := strings.TrimSpace(runID) + ":user"
	if strings.TrimSpace(runID) == "" {
		return nil
	}
	_, err := d.db.Exec(
		`INSERT INTO messages(id,conversation_id,role,text,agent,model,time_ms,run_id,created_at)
		 VALUES(?,?,?,?,?,?,?,?,?)
		 ON CONFLICT(id) DO UPDATE SET text=excluded.text, time_ms=excluded.time_ms`,
		id, normalizeConversationID(conversationID), "user", text, agent, model, ts, runID, ts,
	)
	return err
}

func (d *chatDB) SaveAssistantMessage(runID, conversationID, text, thinking, errorText string, tools []ChatHistoryTool, questions []ChatHistoryQuestion, agent, model string, ts int64) error {
	if d == nil || d.db == nil {
		return nil
	}
	if strings.TrimSpace(text) == "" && strings.TrimSpace(thinking) == "" && strings.TrimSpace(errorText) == "" && len(tools) == 0 && len(questions) == 0 {
		return nil
	}
	id := strings.TrimSpace(runID) + ":assistant"
	if strings.TrimSpace(runID) == "" {
		return nil
	}
	toolsJSON := ""
	if len(tools) > 0 {
		if data, err := json.Marshal(tools); err == nil {
			toolsJSON = string(data)
		}
	}
	questionsJSON := ""
	if len(questions) > 0 {
		if data, err := json.Marshal(questions); err == nil {
			questionsJSON = string(data)
		}
	}
	_, err := d.db.Exec(
		`INSERT INTO messages(id,conversation_id,role,text,thinking,tools_json,questions_json,error,agent,model,time_ms,run_id,created_at)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)
		 ON CONFLICT(id) DO UPDATE SET
		   text=excluded.text, thinking=excluded.thinking,
		   tools_json=excluded.tools_json, questions_json=excluded.questions_json,
		   error=excluded.error, time_ms=excluded.time_ms`,
		id, normalizeConversationID(conversationID), "assistant", text, thinking,
		toolsJSON, questionsJSON, errorText, agent, model, ts, runID, ts,
	)
	return err
}

// ReplaceMessages overwrites a conversation's messages with the full history read from the provider.
// Called when backfilling history from the provider for the first time: old real-time records may
// cover only part of it; replace with the full history and reorder to avoid duplicate messages in the same turn.
func (d *chatDB) ReplaceMessages(conversationID string, msgs []ChatHistoryMessage) error {
	if d == nil || d.db == nil || len(msgs) == 0 {
		return nil
	}
	conversationID = normalizeConversationID(conversationID)
	if conversationID == "" {
		return nil
	}
	tx, err := d.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM messages WHERE conversation_id=?`, conversationID); err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	for i, msg := range msgs {
		toolsJSON := ""
		if len(msg.Tools) > 0 {
			if data, err := json.Marshal(msg.Tools); err == nil {
				toolsJSON = string(data)
			}
		}
		questionsJSON := ""
		if len(msg.Questions) > 0 {
			if data, err := json.Marshal(msg.Questions); err == nil {
				questionsJSON = string(data)
			}
		}
		id := fmt.Sprintf("import:%s:%d", conversationID, i)
		timeMs := msg.Time
		if timeMs == 0 {
			timeMs = now + int64(i)
		}
		if _, err := tx.Exec(
			`INSERT INTO messages(id,conversation_id,role,text,thinking,tools_json,questions_json,error,agent,model,time_ms,run_id,created_at)
			 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			id, conversationID, msg.Role, msg.Text, msg.Thinking,
			toolsJSON, questionsJSON, msg.Error, msg.Agent, msg.Model, timeMs, msg.runID, now,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (d *chatDB) ImportMessages(conversationID string, msgs []ChatHistoryMessage) error {
	if d == nil || d.db == nil || len(msgs) == 0 {
		return nil
	}
	conversationID = normalizeConversationID(conversationID)
	if conversationID == "" {
		return nil
	}
	var existing int
	if err := d.db.QueryRow(
		`SELECT COUNT(1) FROM messages WHERE conversation_id=?`,
		conversationID,
	).Scan(&existing); err != nil {
		return err
	}
	if existing > 0 {
		return nil
	}
	tx, err := d.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i, msg := range msgs {
		toolsJSON := ""
		if len(msg.Tools) > 0 {
			if data, err := json.Marshal(msg.Tools); err == nil {
				toolsJSON = string(data)
			}
		}
		questionsJSON := ""
		if len(msg.Questions) > 0 {
			if data, err := json.Marshal(msg.Questions); err == nil {
				questionsJSON = string(data)
			}
		}
		id := fmt.Sprintf("import:%s:%d", conversationID, i)
		timeMs := msg.Time
		if timeMs == 0 {
			timeMs = time.Now().UnixMilli() + int64(i)
		}
		if _, err := tx.Exec(
			`INSERT OR IGNORE INTO messages(id,conversation_id,role,text,thinking,tools_json,questions_json,error,agent,model,time_ms,run_id,created_at)
			 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			id, conversationID, msg.Role, msg.Text, msg.Thinking,
			toolsJSON, questionsJSON, msg.Error, msg.Agent, msg.Model, timeMs, msg.runID, time.Now().UnixMilli(),
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (d *chatDB) LoadMessages(conversationID string) ([]ChatHistoryMessage, error) {
	if d == nil || d.db == nil {
		return nil, nil
	}
	conversationID = normalizeConversationID(conversationID)
	if conversationID == "" {
		return nil, nil
	}
	rows, err := d.db.Query(
		`SELECT role,text,thinking,tools_json,questions_json,error,agent,model,time_ms,run_id
		 FROM messages WHERE conversation_id=? ORDER BY seq ASC`,
		conversationID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type storedMessage struct {
		msg   ChatHistoryMessage
		runID string
	}
	var stored []storedMessage
	for rows.Next() {
		var item storedMessage
		var toolsJSON, questionsJSON string
		if err := rows.Scan(
			&item.msg.Role, &item.msg.Text, &item.msg.Thinking,
			&toolsJSON, &questionsJSON, &item.msg.Error,
			&item.msg.Agent, &item.msg.Model, &item.msg.Time, &item.runID,
		); err != nil {
			return nil, err
		}
		if strings.TrimSpace(toolsJSON) != "" {
			_ = json.Unmarshal([]byte(toolsJSON), &item.msg.Tools)
		}
		if strings.TrimSpace(questionsJSON) != "" {
			_ = json.Unmarshal([]byte(questionsJSON), &item.msg.Questions)
		}
		item.msg.Error = cleanUserFacingError(item.msg.Error)
		item.msg.runID = strings.TrimSpace(item.runID)
		stored = append(stored, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Older versions wrote failed turns only into run_events.error, with no matching error row in messages.
	// Fill it in from the event log when loading so historical conversations can still show ErrorState; when
	// a new turn already has an assistant error row, only fill an empty error field without creating a duplicate bubble.
	errEvents := d.runErrorMessages(conversationID)
	if len(errEvents) == 0 {
		out := make([]ChatHistoryMessage, 0, len(stored))
		for _, item := range stored {
			out = append(out, item.msg)
		}
		return out, nil
	}
	assistantRuns := map[string]bool{}
	for _, item := range stored {
		if item.msg.Role == "assistant" && strings.TrimSpace(item.runID) != "" {
			assistantRuns[item.runID] = true
		}
	}
	inserted := map[string]bool{}
	out := make([]ChatHistoryMessage, 0, len(stored)+len(errEvents))
	for _, item := range stored {
		msg := item.msg
		runID := strings.TrimSpace(item.runID)
		if runID != "" {
			if event, ok := errEvents[runID]; ok {
				if msg.Role == "assistant" && strings.TrimSpace(msg.Error) == "" {
					msg.Error = event.message
				}
			}
		}
		out = append(out, msg)
		if msg.Role == "user" && runID != "" && !assistantRuns[runID] && !inserted[runID] {
			if event, ok := errEvents[runID]; ok && strings.TrimSpace(event.message) != "" {
				synthetic := ChatHistoryMessage{
					Role:  "assistant",
					Error: event.message,
					runID: runID,
				}
				if event.createdAt > 0 {
					synthetic.Time = event.createdAt
				}
				out = append(out, synthetic)
				inserted[runID] = true
			}
		}
	}
	return out, nil
}

type chatDBRunError struct {
	message   string
	createdAt int64
}

// runErrorMessages returns the last error event per run in a conversation, for restoring history messages.
func (d *chatDB) runErrorMessages(conversationID string) map[string]chatDBRunError {
	out := map[string]chatDBRunError{}
	if d == nil || d.db == nil {
		return out
	}
	rows, err := d.db.Query(
		`SELECT run_id,payload_json,created_at FROM run_events
		 WHERE conversation_id=? AND kind='error' ORDER BY id ASC`,
		conversationID,
	)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var runID, payload string
		var createdAt int64
		if err := rows.Scan(&runID, &payload, &createdAt); err != nil {
			continue
		}
		runID = strings.TrimSpace(runID)
		if runID == "" {
			continue
		}
		message := ""
		var ce ChatError
		if json.Unmarshal([]byte(payload), &ce) == nil {
			message = strings.TrimSpace(ce.Message)
		}
		if message == "" {
			var raw string
			if json.Unmarshal([]byte(payload), &raw) == nil {
				message = strings.TrimSpace(raw)
			}
		}
		message = cleanUserFacingError(message)
		if message == "" {
			continue
		}
		out[runID] = chatDBRunError{message: message, createdAt: createdAt}
	}
	return out
}

func (d *chatDB) AppendRunEvent(conversationID, runID string, seq int64, kind string, payload any) {
	if d == nil || d.db == nil {
		return
	}
	if kind == "delta" || kind == "thinking" {
		// Text delta volume is too high; the final message body is stored separately, so only record key events here.
		return
	}
	conversationID = normalizeConversationID(conversationID)
	if conversationID == "" || strings.TrimSpace(runID) == "" {
		return
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_, _ = d.db.Exec(
		`INSERT OR REPLACE INTO run_events(conversation_id,run_id,seq,kind,payload_json,created_at)
		 VALUES(?,?,?,?,?,?)`,
		conversationID, runID, seq, kind, string(data), time.Now().UnixMilli(),
	)
}

// LoadRunEvents reads the most recent persisted key run events of a conversation.
func (d *chatDB) LoadRunEvents(conversationID string) (string, []ChatReplayEvent, error) {
	if d == nil || d.db == nil {
		return "", nil, nil
	}
	conversationID = normalizeConversationID(conversationID)
	if conversationID == "" {
		return "", nil, nil
	}
	var runID string
	err := d.db.QueryRow(
		`SELECT run_id FROM run_events WHERE conversation_id=? ORDER BY id DESC LIMIT 1`,
		conversationID,
	).Scan(&runID)
	if err == sql.ErrNoRows {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	rows, err := d.db.Query(
		`SELECT seq,kind,payload_json FROM run_events
		 WHERE conversation_id=? AND run_id=? ORDER BY seq ASC, id ASC`,
		conversationID, runID,
	)
	if err != nil {
		return "", nil, err
	}
	defer rows.Close()
	var events []ChatReplayEvent
	for rows.Next() {
		var seq int64
		var kind, payload string
		if err := rows.Scan(&seq, &kind, &payload); err != nil {
			return "", nil, err
		}
		ev := ChatReplayEvent{Seq: seq, Kind: kind, ID: runID, ConversationID: conversationID}
		switch kind {
		case "tool":
			var tool ChatTool
			if json.Unmarshal([]byte(payload), &tool) == nil {
				ev.Tool = &tool
			}
		case "usage":
			var usage ChatUsage
			if json.Unmarshal([]byte(payload), &usage) == nil {
				ev.Usage = &usage
			}
		case "error":
			var ce ChatError
			if json.Unmarshal([]byte(payload), &ce) == nil {
				ev.Message = ce.Message
			}
		}
		events = append(events, ev)
	}
	return runID, events, rows.Err()
}
