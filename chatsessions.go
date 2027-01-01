package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Conversation sessions created by Anser itself.
//
// Why this record is needed: OpenCode's session store is shared machine-wide — sessions
// the user chatted in through the terminal or editor with opencode often have the current
// project as their cwd. cwd alone cannot distinguish them, so the Build page history would
// be mixed with many conversations that don't belong to it.
//
// Worse, there are test leftovers: e2e tests create sessions in temp dirs, crew nodes
// create sessions under `.anser/runs/<id>/ws/<node>`, and the planner creates sessions
// under `anser-plan-*`. All of these show up in session/list.
//
// So there is exactly one criterion: **was this id created by Anser's chat page**.
// Directory, title, and agent fields cannot be trusted — the user's own opencode sessions
// have those too. The id is the only reliable boundary.

// chatSessionsFile is the list of conversation session ids created by Anser itself.
const chatSessionsFile = "chat-sessions.json"

// chatSessionsState is the on-disk structure of chat-sessions.json.
//
// Use an object instead of a bare array to leave room for future fields
// (old files remain readable).
type chatSessionsState struct {
	SchemaVersion int      `json:"schemaVersion,omitempty"`
	IDs           []string `json:"ids"`
}

// chatSessionStore reads and writes Anser's own list of conversation session ids.
type chatSessionStore struct {
	mu   sync.Mutex
	path string
}

func newChatSessionStore() *chatSessionStore {
	return &chatSessionStore{path: filepath.Join(configDir(), chatSessionsFile)}
}

// snapshot returns the set of registered session ids.
//
// A missing or corrupt file counts as an empty set: better an empty history
// list than exposing the user's own OpenCode sessions.
func (s *chatSessionStore) snapshot() map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make(map[string]bool)
	for _, id := range s.readLocked() {
		out[id] = true
	}
	return out
}

// add registers a new session. Registering a duplicate has no effect.
func (s *chatSessionStore) add(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	ids := s.readLocked()
	for _, old := range ids {
		if old == id {
			return
		}
	}
	ids = append(ids, id)
	s.writeLocked(ids)
}

func (s *chatSessionStore) writeLocked(ids []string) {
	/* Atomic write: a crash midway won't leave truncated JSON
	 * that loses all previously registered ids. */
	_ = atomicWriteJSON(s.path, chatSessionsState{
		SchemaVersion: storageSchemaVersion,
		IDs:           ids,
	}, 0o644)
}

// readLocked reads the registered ids. Caller must hold s.mu.
func (s *chatSessionStore) readLocked() []string {
	data, err := os.ReadFile(s.path)
	if err != nil {
		return nil
	}
	var st chatSessionsState
	if err := json.Unmarshal(data, &st); err != nil {
		quarantineCorruptFile(s.path)
		return nil
	}
	ids := make([]string, 0, len(st.IDs))
	for _, id := range st.IDs {
		if id = strings.TrimSpace(id); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// forget removes a session (called when the session is deleted).
func (s *chatSessionStore) forget(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	ids := s.readLocked()
	kept := ids[:0]
	for _, old := range ids {
		if old != id {
			kept = append(kept, old)
		}
	}
	if len(kept) == len(ids) {
		return
	}
	s.writeLocked(kept)
}
