package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

/* Fast reading of OpenCode session history.
 *
 * Why use SQLite instead of ACP's session/load: session/load replays the whole
 * session event stream. Measured on a session with 2036 messages and 3591
 * parts, the first load took 6.5 seconds, and even a reused query connection
 * took 1.8 seconds — clicking history still felt frozen to the user. But this
 * data already lives in the local OpenCode opencode.db, where querying directly
 * by session_id takes only milliseconds.
 *
 * So the strategy is "read the DB directly first, fall back to ACP if that
 * fails":
 *   - OpenCode sessions (v2's session_v2 / session_message / session_part,
 *     and the legacy session / message / part) read their content directly;
 *   - Claude / Codex sessions are not in this DB, or when the DB schema changes
 *     or is locked, keep using the original session/load, unchanged.
 *
 * Only user messages and assistant text are taken; reasoning / tool calls are
 * still discarded entirely, matching the ChatHistoryMessage semantics returned
 * by the ACP path. */

// loadOpenCodeHistory tries to read session history from OpenCode's SQLite store.
//
// ok=false means "this DB does not handle this session or reading failed" —
// callers should fall back to ACP. ok=true with empty msgs is valid: the
// session exists but has no text yet.
func loadOpenCodeHistory(sessionID string) ([]ChatHistoryMessage, bool) {
	dbPath := openCodeDBPath()
	if dbPath == "" {
		return nil, false
	}
	msgs, found, err := readOpenCodeHistory(dbPath, sessionID)
	if err != nil || !found {
		return nil, false
	}
	return msgs, true
}

/* openCodeDBPath finds the local OpenCode database.
 *
 * Prefers XDG_DATA_HOME, then checks OpenCode's default locations on Windows /
 * Unix. Matches the data/db output of opencode debug paths:
 *   %USERPROFILE%\.local\share\opencode\opencode.db
 * Different versions/platforms may also put it under LOCALAPPDATA or APPDATA,
 * so all are tried. */
func openCodeDBPath() string {
	var dirs []string
	if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" {
		dirs = append(dirs, filepath.Join(xdg, "opencode"))
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		dirs = append(dirs, filepath.Join(home, ".local", "share", "opencode"))
		if runtime.GOOS == "darwin" {
			dirs = append(dirs, filepath.Join(home, "Library", "Application Support", "opencode"))
		}
	}
	if local := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); local != "" {
		dirs = append(dirs, filepath.Join(local, "opencode"))
	}
	if app := strings.TrimSpace(os.Getenv("APPDATA")); app != "" {
		dirs = append(dirs, filepath.Join(app, "opencode"))
	}
	for _, dir := range dirs {
		p := filepath.Join(dir, "opencode.db")
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

type openCodeHistoryEntry struct {
	id        string
	order     int64
	rank      int
	role      string
	model     string
	time      int64
	text      strings.Builder
	thinking  strings.Builder
	tools     []ChatHistoryTool
	questions []ChatHistoryQuestion
}

type openCodeMessageRow struct {
	Text string `json:"text"`
	Time struct {
		Created int64 `json:"created"`
	} `json:"time"`
}

type openCodeV2MessageMeta struct {
	Model struct {
		ID         string `json:"id"`
		ProviderID string `json:"providerID"`
	} `json:"model"`
	Time struct {
		Created int64 `json:"created"`
	} `json:"time"`
}

func openCodeModelString(providerID, modelID string) string {
	modelID = strings.TrimSpace(modelID)
	providerID = strings.TrimSpace(providerID)
	if modelID == "" {
		return ""
	}
	if providerID == "" || strings.Contains(modelID, "/") {
		return modelID
	}
	return providerID + "/" + modelID
}

type openCodeTextPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type openCodeToolState struct {
	Status   string          `json:"status"`
	Title    string          `json:"title"`
	Input    map[string]any  `json:"input"`
	Output   string          `json:"output"`
	Metadata json.RawMessage `json:"metadata"`
}

type openCodeToolPart struct {
	Type   string            `json:"type"`
	ID     string            `json:"id"`
	CallID string            `json:"callID"`
	Tool   string            `json:"tool"`
	Name   string            `json:"name"`
	Title  string            `json:"title"`
	Input  map[string]any    `json:"input"`
	State  openCodeToolState `json:"state"`
}

func (p openCodeToolPart) toolName() string {
	if name := strings.TrimSpace(p.Name); name != "" {
		return name
	}
	return strings.TrimSpace(p.Tool)
}

func (p openCodeToolPart) toolCallID() string {
	if id := strings.TrimSpace(p.ID); id != "" {
		return id
	}
	return strings.TrimSpace(p.CallID)
}

func (p openCodeToolPart) toolInput() map[string]any {
	if len(p.State.Input) > 0 {
		return p.State.Input
	}
	return p.Input
}

type openCodeLegacyMessage struct {
	Role       string `json:"role"`
	ModelID    string `json:"modelID"`
	ProviderID string `json:"providerID"`
}

func openCodeHistoryTool(part openCodeToolPart, fallbackID string) (ChatHistoryTool, bool) {
	name := part.toolName()
	if name == "" {
		return ChatHistoryTool{}, false
	}
	id := part.toolCallID()
	if id == "" {
		id = fallbackID
	}
	title := strings.TrimSpace(part.Title)
	if title == "" {
		title = strings.TrimSpace(part.State.Title)
	}
	detail := pickToolDetailFromMap(part.toolInput())
	tool := makeHistoryTool(id, name, title, detail, part.State.Status)
	if a, r, ok := diffStatsFromMetadata(part.State.Metadata); ok {
		tool.LinesAdded = a
		tool.LinesRemoved = r
	} else if a, r, ok := diffStatsFromToolInputMap(name, part.toolInput()); ok {
		tool.LinesAdded = a
		tool.LinesRemoved = r
	}
	if d := diffFromMetadata(part.State.Metadata); d != nil {
		tool.Diff = d
	} else if d := toolDiffFromInputMap(name, part.toolInput()); d != nil {
		tool.Diff = d
	}
	if toolOutputEligible(tool.Name) {
		tool.Output = normalizeToolOutput(part.State.Output)
	}
	return tool, true
}

func openCodeHistoryQuestion(part openCodeToolPart, fallbackID string) (ChatHistoryQuestion, bool) {
	name := strings.ToLower(strings.TrimSpace(part.toolName()))
	switch name {
	case "question", "askuserquestion", "request_user_input":
	default:
		return ChatHistoryQuestion{}, false
	}
	questions := questionsFromHistoryInput(part.toolInput())
	if len(questions) == 0 {
		return ChatHistoryQuestion{}, false
	}
	id := part.toolCallID()
	if id == "" {
		id = fallbackID
	}
	answers := historyAnswersFromRawJSON(part.State.Metadata, questions)
	if len(answers) == 0 && strings.TrimSpace(part.State.Output) != "" {
		answers = historyAnswersFromValue(part.State.Output, questions)
	}
	return ChatHistoryQuestion{
		ID:        id,
		Questions: questions,
		Answers:   answers,
	}, true
}

func readOpenCodeHistory(dbPath, sessionID string) ([]ChatHistoryMessage, bool, error) {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, false, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	// Read-only: even if the database file is writable, viewing history must
	// not modify user data.
	_, _ = db.ExecContext(ctx, "PRAGMA query_only = ON")
	_, _ = db.ExecContext(ctx, "PRAGMA busy_timeout = 1500")

	var one int
	if err := db.QueryRowContext(ctx,
		`SELECT 1 FROM session_v2 WHERE id = ? LIMIT 1`, sessionID,
	).Scan(&one); err == nil {
		msgs, err := readOpenCodeHistoryV2(ctx, db, sessionID)
		return msgs, true, err
	}

	if err := db.QueryRowContext(ctx,
		`SELECT 1 FROM session WHERE id = ? LIMIT 1`, sessionID,
	).Scan(&one); err == nil {
		msgs, err := readOpenCodeHistoryV1(ctx, db, sessionID)
		return msgs, true, err
	}

	return nil, false, nil
}

func readOpenCodeHistoryV2(ctx context.Context, db *sql.DB, sessionID string) ([]ChatHistoryMessage, error) {
	var entries []*openCodeHistoryEntry

	rows, err := db.QueryContext(ctx, `
		SELECT id, seq, data
		FROM session_message
		WHERE session_id = ? AND type = 'user'
		ORDER BY seq`, sessionID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, data string
		var seq int64
		if err := rows.Scan(&id, &seq, &data); err != nil {
			continue
		}
		var m openCodeMessageRow
		if err := json.Unmarshal([]byte(data), &m); err != nil || m.Text == "" {
			continue
		}
		e := &openCodeHistoryEntry{id: id, order: seq, rank: 0, role: "user", time: m.Time.Created}
		e.text.WriteString(m.Text)
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()

	// Assistant messages come from text / reasoning / tool parts in
	// session_part: multiple text parts are concatenated by ordinal into the
	// body; reasoning is merged into the thinking process; tool parts are kept
	// as timeline steps.
	rows, err = db.QueryContext(ctx, `
		SELECT m.id, m.seq, m.data, p.ordinal, p.type, p.data
		FROM session_message m
		JOIN session_part p ON p.message_id = m.id
		WHERE m.session_id = ? AND m.type = 'assistant' AND p.type IN ('text', 'reasoning', 'tool')
		ORDER BY m.seq, p.ordinal`, sessionID)
	if err != nil {
		return nil, err
	}
	var last *openCodeHistoryEntry
	lastID := ""
	for rows.Next() {
		var id, messageData, partType, data string
		var seq int64
		var ordinal int
		if err := rows.Scan(&id, &seq, &messageData, &ordinal, &partType, &data); err != nil {
			continue
		}
		if last == nil || id != lastID {
			model := ""
			created := int64(0)
			var meta openCodeV2MessageMeta
			if json.Unmarshal([]byte(messageData), &meta) == nil {
				model = openCodeModelString(meta.Model.ProviderID, meta.Model.ID)
				created = meta.Time.Created
			}
			last = &openCodeHistoryEntry{id: id, order: seq, rank: 1, role: "assistant", model: model, time: created}
			entries = append(entries, last)
			lastID = id
		}
		switch partType {
		case "text":
			var p openCodeTextPart
			if err := json.Unmarshal([]byte(data), &p); err == nil && p.Text != "" {
				last.text.WriteString(p.Text)
			}
		case "reasoning":
			var p openCodeTextPart
			if err := json.Unmarshal([]byte(data), &p); err == nil && p.Text != "" {
				if last.thinking.Len() > 0 {
					last.thinking.WriteString("\n\n")
				}
				last.thinking.WriteString(p.Text)
			}
		case "tool":
			var p openCodeToolPart
			if err := json.Unmarshal([]byte(data), &p); err == nil {
				fallbackID := fmt.Sprintf("opencode-tool-%s-%d", id, ordinal)
				if question, ok := openCodeHistoryQuestion(p, fallbackID); ok {
					last.questions = append(last.questions, question)
				} else if tool, ok := openCodeHistoryTool(p, fallbackID); ok {
					last.tools = append(last.tools, tool)
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()

	// User and assistant messages are queried separately; merge them here back
	// into real chronological order by seq.
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].order != entries[j].order {
			return entries[i].order < entries[j].order
		}
		return entries[i].rank < entries[j].rank
	})
	return finishOpenCodeHistory(entries), nil
}

func readOpenCodeHistoryV1(ctx context.Context, db *sql.DB, sessionID string) ([]ChatHistoryMessage, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT m.id, m.time_created, m.data, p.id, p.data
		FROM part p
		JOIN message m ON m.id = p.message_id
		WHERE p.session_id = ?
		ORDER BY m.time_created, m.id, p.time_created, p.id`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var entries []*openCodeHistoryEntry
	lastMessageID := ""
	lastEntry := -1
	messageRole := ""
	messageModel := ""
	for rows.Next() {
		var messageID, messageData, partID, partData string
		var createdAt int64
		if err := rows.Scan(&messageID, &createdAt, &messageData, &partID, &partData); err != nil {
			continue
		}
		if messageID != lastMessageID {
			lastMessageID = messageID
			lastEntry = -1
			messageModel = ""
			var m openCodeLegacyMessage
			if err := json.Unmarshal([]byte(messageData), &m); err != nil {
				messageRole = ""
			} else {
				messageRole = m.Role
				if messageRole == "assistant" {
					messageModel = openCodeModelString(m.ProviderID, m.ModelID)
				}
			}
		}
		if messageRole != "user" && messageRole != "assistant" {
			continue
		}

		text := ""
		thinking := ""
		var tool *ChatHistoryTool
		var question *ChatHistoryQuestion
		var p openCodeTextPart
		if err := json.Unmarshal([]byte(partData), &p); err == nil && p.Text != "" {
			switch p.Type {
			case "text":
				text = p.Text
			case "reasoning":
				thinking = p.Text
			}
		}
		if text == "" && thinking == "" {
			var tp openCodeToolPart
			if err := json.Unmarshal([]byte(partData), &tp); err == nil && tp.Type == "tool" {
				fallbackID := strings.TrimSpace(partID)
				if fallbackID == "" {
					fallbackID = fmt.Sprintf("opencode-tool-%s-%d", messageID, len(entries))
				}
				if parsed, ok := openCodeHistoryQuestion(tp, fallbackID); ok {
					question = &parsed
				} else if parsed, ok := openCodeHistoryTool(tp, fallbackID); ok {
					tool = &parsed
				}
			}
		}
		if text == "" && thinking == "" && tool == nil && question == nil {
			continue
		}

		if lastEntry < 0 {
			rank := 1
			if messageRole == "user" {
				rank = 0
			}
			e := &openCodeHistoryEntry{id: messageID, order: createdAt, rank: rank, role: messageRole, model: messageModel, time: createdAt}
			entries = append(entries, e)
			lastEntry = len(entries) - 1
		}
		if text != "" {
			entries[lastEntry].text.WriteString(text)
		}
		if thinking != "" {
			if entries[lastEntry].thinking.Len() > 0 {
				entries[lastEntry].thinking.WriteString("\n\n")
			}
			entries[lastEntry].thinking.WriteString(thinking)
		}
		if tool != nil {
			entries[lastEntry].tools = append(entries[lastEntry].tools, *tool)
		}
		if question != nil {
			entries[lastEntry].questions = append(entries[lastEntry].questions, *question)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return finishOpenCodeHistory(entries), nil
}

func finishOpenCodeHistory(entries []*openCodeHistoryEntry) []ChatHistoryMessage {
	out := make([]ChatHistoryMessage, 0, len(entries))
	for _, e := range entries {
		text := strings.TrimSpace(e.text.String())
		thinking := strings.TrimSpace(e.thinking.String())
		if text == "" && thinking == "" && len(e.tools) == 0 && len(e.questions) == 0 {
			continue
		}
		msg := ChatHistoryMessage{Role: e.role, Text: text, Thinking: thinking, Model: e.model, Time: e.time}
		if len(e.tools) > 0 {
			msg.Tools = append([]ChatHistoryTool(nil), e.tools...)
		}
		if len(e.questions) > 0 {
			msg.Questions = append([]ChatHistoryQuestion(nil), e.questions...)
		}
		out = append(out, msg)
	}
	return mergeConsecutiveAssistantMessages(out)
}
