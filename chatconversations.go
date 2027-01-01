package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// chat-conversations.json maps Anser conversations to one or more provider sessions.
//
// ACP sessions belong to one agent process: an OpenCode session cannot be handed
// to Claude Code, and a Claude session cannot be handed to Codex. From the user's
// perspective, however, one conversation should have one timeline: they can chat
// with OpenCode, switch to Claude, and still see the full history when switching back.
//
// An Anser conversation is therefore the stable identity, with provider segments below it:
//
//	conv-xxx
//	  ├─ opencode / ses_a  (early turns)
//	  ├─ claudecode / uuid-b (middle turns)
//	  └─ opencode / ses_c  (after switching back)
//
// Messages from each segment are concatenated in creation order to form the full
// history. When a new segment receives its first message, the frontend sends the
// existing history as a context seed along with the new message.
const chatConversationsFile = "chat-conversations.json"

type chatConversationSegment struct {
	// Agent is the agent ID that created this segment. Empty means a legacy
	// single-session conversation; history loading tries direct OpenCode/Claude
	// readers first and falls back to ACP.
	Agent     string `json:"agent,omitempty"`
	Model     string `json:"model,omitempty"`
	SessionID string `json:"sessionId"`
	CreatedAt int64  `json:"createdAt"`
}

type chatConversation struct {
	ID        string                    `json:"id"`
	Workdir   string                    `json:"workdir"`
	Title     string                    `json:"title"`
	CreatedAt int64                     `json:"createdAt"`
	UpdatedAt int64                     `json:"updatedAt"`
	Segments  []chatConversationSegment `json:"segments"`
}

type chatConversationsState struct {
	SchemaVersion int                `json:"schemaVersion,omitempty"`
	Conversations []chatConversation `json:"conversations"`
}

type chatConversationStore struct {
	mu     sync.Mutex
	path   string
	loaded bool
	items  []chatConversation
	// When db is set, the conversation index is also mirrored into Anser's SQLite
	// (anser.db). JSON is kept as a compatibility/backup copy and is used as the
	// full fallback if SQLite fails to open.
	db *chatDB
}

func newChatConversationStore() *chatConversationStore {
	path := ""
	if !runningUnderTest() {
		path = filepath.Join(configDir(), chatConversationsFile)
	}
	return newChatConversationStoreAt(path)
}

func newChatConversationStoreAt(path string) *chatConversationStore {
	return &chatConversationStore{path: path}
}

func cloneConversation(c chatConversation) chatConversation {
	out := c
	if len(c.Segments) > 0 {
		out.Segments = append([]chatConversationSegment(nil), c.Segments...)
	} else {
		out.Segments = nil
	}
	return out
}

func sanitizeConversation(c chatConversation) (chatConversation, bool) {
	c.ID = strings.TrimSpace(c.ID)
	if c.ID == "" {
		return chatConversation{}, false
	}
	c.Workdir = strings.TrimSpace(c.Workdir)
	c.Title = strings.TrimSpace(c.Title)
	segments := make([]chatConversationSegment, 0, len(c.Segments))
	for _, seg := range c.Segments {
		seg.SessionID = strings.TrimSpace(seg.SessionID)
		if seg.SessionID == "" {
			continue
		}
		segments = append(segments, seg)
	}
	c.Segments = segments
	return c, true
}

func (s *chatConversationStore) loadLocked() {
	if s.loaded {
		return
	}
	s.loaded = true
	if s.path == "" {
		return
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	var st chatConversationsState
	if err := json.Unmarshal(data, &st); err != nil {
		quarantineCorruptFile(s.path)
		return
	}
	for _, c := range st.Conversations {
		c, ok := sanitizeConversation(c)
		if !ok {
			continue
		}
		s.items = append(s.items, c)
	}
}

// attachDB promotes SQLite to the authoritative source for the conversation index.
//
// Callers should import legacy chat-conversations.json into SQLite first (see
// NewChatService). The database list replaces the in-memory and JSON copies, so
// the index can be recovered from SQLite even if the JSON file is missing or corrupt.
func (s *chatConversationStore) attachDB(db *chatDB) error {
	if db == nil {
		return nil
	}
	convs, err := db.ListConversations()
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loaded = true
	s.db = db
	items := make([]chatConversation, 0, len(convs))
	for _, c := range convs {
		if cleaned, ok := sanitizeConversation(c); ok {
			items = append(items, cleaned)
		}
	}
	s.items = items
	if len(items) > 0 {
		// Restore a corrupt JSON mirror from SQLite for fallback/debugging.
		s.saveLocked()
	}
	return nil
}

// mirrorConversationLocked mirrors a conversation and its segments into SQLite.
func (s *chatConversationStore) mirrorConversationLocked(c chatConversation) {
	if s.db == nil {
		return
	}
	_ = s.db.EnsureConversation(c.ID, c.Workdir, c.Title, c.UpdatedAt)
	for _, seg := range c.Segments {
		_ = s.db.AddSegment(c.ID, seg)
	}
}

func (s *chatConversationStore) saveLocked() {
	if s.path == "" {
		return
	}
	_ = atomicWriteJSON(s.path, chatConversationsState{
		SchemaVersion: storageSchemaVersion,
		Conversations: s.items,
	}, 0o644)
}

// list returns copies of all conversations. Callers filter by workdir as needed.
func (s *chatConversationStore) list() []chatConversation {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	out := make([]chatConversation, 0, len(s.items))
	for _, c := range s.items {
		out = append(out, cloneConversation(c))
	}
	return out
}

// get returns a copy of the specified conversation.
func (s *chatConversationStore) get(id string) (chatConversation, bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return chatConversation{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	for _, c := range s.items {
		if c.ID == id {
			return cloneConversation(c), true
		}
	}
	return chatConversation{}, false
}

// ensure makes sure a conversation record exists and updates its last-active time.
//
// When legacySessionID is non-empty, the supplied ID is treated as a legacy
// provider session ID and a segment is added so continuing an old conversation
// does not lose its history. The boolean result reports whether it was created.
func (s *chatConversationStore) ensure(
	id, workdir, title string,
	now int64,
	legacyAgent, legacySessionID string,
) (chatConversation, bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return chatConversation{}, false
	}
	workdir = strings.TrimSpace(workdir)
	title = strings.TrimSpace(title)
	legacySessionID = strings.TrimSpace(legacySessionID)

	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()

	for i := range s.items {
		if s.items[i].ID != id {
			continue
		}
		c := &s.items[i]
		// changed tracks structural changes (title/workdir/segments); touched also
		// includes timestamp-only continuity updates. With SQLite attached, timestamp
		// updates no longer rewrite the whole JSON file: SQLite is authoritative and
		// JSON is only synchronized on structural changes and the next startup.
		changed := false
		touched := false
		if c.Workdir == "" && workdir != "" {
			c.Workdir = workdir
			changed = true
			touched = true
		}
		if c.Title == "" && title != "" {
			c.Title = title
			changed = true
			touched = true
		}
		if now > c.UpdatedAt {
			c.UpdatedAt = now
			touched = true
		}
		if legacySessionID != "" && !hasSegmentSession(c.Segments, legacySessionID) {
			c.Segments = append(c.Segments, chatConversationSegment{
				Agent:     legacyAgent,
				SessionID: legacySessionID,
				CreatedAt: now,
			})
			changed = true
			touched = true
		}
		if touched {
			if changed || s.db == nil {
				s.saveLocked()
			}
			s.mirrorConversationLocked(*c)
		}
		return cloneConversation(*c), false
	}

	c := chatConversation{
		ID:        id,
		Workdir:   workdir,
		Title:     title,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if legacySessionID != "" {
		c.Segments = []chatConversationSegment{{
			Agent:     legacyAgent,
			SessionID: legacySessionID,
			CreatedAt: now,
		}}
	}
	s.items = append(s.items, c)
	s.saveLocked()
	s.mirrorConversationLocked(c)
	return cloneConversation(c), true
}

// remove deletes a conversation from the store and returns the removed record.
func (s *chatConversationStore) remove(id string) (chatConversation, bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return chatConversation{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	for i := range s.items {
		if s.items[i].ID != id {
			continue
		}
		removed := cloneConversation(s.items[i])
		s.items = append(s.items[:i], s.items[i+1:]...)
		s.saveLocked()
		if s.db != nil {
			_ = s.db.RemoveConversation(id)
		}
		return removed, true
	}
	return chatConversation{}, false
}

func hasSegmentSession(segments []chatConversationSegment, sessionID string) bool {
	for _, seg := range segments {
		if seg.SessionID == sessionID {
			return true
		}
	}
	return false
}

// addSegment appends a provider sub-session to a conversation. A sessionId is recorded once.
func (s *chatConversationStore) addSegment(id string, seg chatConversationSegment) bool {
	id = strings.TrimSpace(id)
	seg.SessionID = strings.TrimSpace(seg.SessionID)
	if id == "" || seg.SessionID == "" {
		return false
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()

	for i := range s.items {
		if s.items[i].ID != id {
			continue
		}
		if hasSegmentSession(s.items[i].Segments, seg.SessionID) {
			return false
		}
		s.items[i].Segments = append(s.items[i].Segments, seg)
		if seg.CreatedAt > s.items[i].UpdatedAt {
			s.items[i].UpdatedAt = seg.CreatedAt
		}
		s.saveLocked()
		if s.db != nil {
			_ = s.db.AddSegment(id, seg)
		}
		return true
	}
	return false
}

// sessionIDSet returns all provider session IDs referenced by conversations.
// Used by pruneForeignSessions to protect registered segments.
func (s *chatConversationStore) sessionIDSet() map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	out := make(map[string]bool)
	for _, c := range s.items {
		for _, seg := range c.Segments {
			if seg.SessionID != "" {
				out[seg.SessionID] = true
			}
		}
	}
	return out
}

var conversationIDSeq atomic.Uint64

func newConversationID() string {
	return fmt.Sprintf("conv-%d-%d", time.Now().UnixMilli(), conversationIDSeq.Add(1))
}

func normalizeConversationID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" || len(id) > 128 {
		return ""
	}
	for _, r := range id {
		if r < 0x20 || r == 0x7f {
			return ""
		}
	}
	return id
}

// isAnserConversationID reports whether id is a modern Anser conversation ID.
// Legacy versions used provider session IDs directly (values such as ses_ or UUID).
func isAnserConversationID(id string) bool {
	return strings.HasPrefix(id, "conv-")
}

func conversationTitle(text, history string) string {
	// Prefer the first user message in history when continuing an old conversation,
	// preserving the original title semantics.
	for _, line := range strings.Split(history, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(strings.ToLower(trimmed), "user:") {
			if title := shortenConversationTitle(trimmed[len("user:"):]); title != "" {
				return title
			}
		}
	}
	return shortenConversationTitle(text)
}

func shortenConversationTitle(text string) string {
	clean := strings.Join(strings.Fields(strings.TrimSpace(text)), " ")
	if clean == "" {
		return "未命名会话"
	}
	runes := []rune(clean)
	if len(runes) > 40 {
		return string(runes[:40]) + "…"
	}
	return clean
}

const maxSeedHistoryRunes = 60_000

const seededConversationHeader = "以下是本会话此前的内容（可能由其他模型或 agent 产生），仅作为上下文参考；请在此基础上继续回答用户的新消息："

const seededNewMessageMarker = "\n\n---\n用户的新消息：\n"

// buildSeededUserText wraps existing conversation history into the current user message.
//
// It is only used when creating a new ACP session (agent/model switch, app restart,
// or opening an old conversation). ACP has no generic way to inject another session's
// history into a new process, and each agent's context lives only inside its own process.
// Prefixing the history to the first prompt is the minimal portable way to keep context
// across agents.
func buildSeededUserText(history, text string) string {
	history = strings.TrimSpace(history)
	if history == "" {
		return text
	}
	runes := []rune(history)
	if len(runes) > maxSeedHistoryRunes {
		history = "（更早的对话已省略）\n" + string(runes[len(runes)-maxSeedHistoryRunes:])
	}
	return seededConversationHeader + "\n\n" +
		history + seededNewMessageMarker + text
}

// stripInjectedPromptInstructions removes protocol instructions appended to the end
// of a user message.
//
// Anser injects Crew design mode / Intelligent UI formatting requirements into the
// user prompt. Providers store that whole prompt as the user message, so without
// cleanup a reopened conversation would display the injected instruction block.
// Truncate at known markers and keep only what the user actually typed.
func stripInjectedPromptInstructions(text string) string {
	out := text
	for _, marker := range []string{
		"【Intelligent UI 交互界面】",
		"【Crew 设计模式】",
	} {
		idx := strings.Index(out, marker)
		if idx < 0 {
			continue
		}
		prefix := strings.TrimRight(out[:idx], "\r\n \t")
		if strings.HasSuffix(prefix, "---") {
			prefix = strings.TrimRight(strings.TrimSuffix(prefix, "---"), "\r\n \t")
		}
		out = prefix
	}
	return strings.TrimRight(out, "\r\n \t")
}

// unwrapSeededUserText turns a seeded prompt from provider history back into the
// user's actual message.
//
// The seed is concatenated into the user message, so Claude / Codex store the whole
// block in their session record. Displaying it verbatim when reopening a conversation
// would show the "following is earlier conversation content..." wrapper; when reading
// history, strip the wrapper and keep only the new user message.
func unwrapSeededUserText(text string) string {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, seededConversationHeader) {
		return text
	}
	idx := strings.Index(trimmed, seededNewMessageMarker)
	if idx < 0 {
		// Fallback: some providers rewrite newlines or whitespace; match only the tail marker.
		const shortMarker = "用户的新消息：\n"
		idx = strings.Index(trimmed, shortMarker)
		if idx < 0 {
			return text
		}
		return strings.TrimSpace(trimmed[idx+len(shortMarker):])
	}
	return strings.TrimSpace(trimmed[idx+len(seededNewMessageMarker):])
}
