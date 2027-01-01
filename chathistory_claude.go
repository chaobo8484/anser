package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

/* Fast reading of Claude Code session history.
 *
 * Claude's ACP session/load also replays the entire session: locally measured, opening a
 * history with just two messages takes 1.6-3.5 seconds (it spawns a new ACP query process
 * and replays every time). Claude Code stores the full transcript of each session at
 *   ~/.claude/projects/<encoded cwd>/<sessionId>.jsonl
 * Each JSONL line is a record: type=user / assistant / attachment / ...
 *
 * Reading this file directly takes only milliseconds. Kept consistent with the ACP path:
 * only user and assistant body text blocks are kept; sidechain (subagent) records, thinking,
 * tool_use/tool_result, attachment, queue, etc. are all dropped. If the file is missing or
 * unreadable, fall back to ACP. */

const claudeHistoryFileExt = ".jsonl"

// loadClaudeCodeHistory tries to read the session body from Claude Code's projects directory.
// ok=false means the session was not found or is unreadable; callers should fall back to ACP.
func loadClaudeCodeHistory(sessionID string) ([]ChatHistoryMessage, bool) {
	return loadClaudeCodeHistoryFromDir(claudeProjectsDir(), sessionID)
}

func claudeProjectsDir() string {
	base := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR"))
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return ""
		}
		base = filepath.Join(home, ".claude")
	}
	return filepath.Join(base, "projects")
}

func loadClaudeCodeHistoryFromDir(projectsDir, sessionID string) ([]ChatHistoryMessage, bool) {
	sessionID = strings.TrimSpace(sessionID)
	if projectsDir == "" || !safeSessionFileID(sessionID) {
		return nil, false
	}
	// The project directory name encodes the cwd (non-alphanumerics become '-'); sessions
	// created by OpenCode or on different drive letters may land in different project
	// directories. Searching all project directories by sessionId is safest; there are
	// very few directories, so the cost is negligible.
	matches, err := filepath.Glob(filepath.Join(projectsDir, "*", sessionID+claudeHistoryFileExt))
	if err != nil {
		return nil, false
	}
	for _, p := range matches {
		msgs, err := readClaudeTranscript(p)
		if err != nil {
			continue
		}
		return msgs, true
	}
	return nil, false
}

func safeSessionFileID(id string) bool {
	if id == "" || id == "." || id == ".." {
		return false
	}
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '-' || r == '_' {
			continue
		}
		return false
	}
	return true
}

type claudeTranscriptRecord struct {
	Type        string `json:"type"`
	IsSidechain bool   `json:"isSidechain"`
	Timestamp   string `json:"timestamp"`
	Message     struct {
		ID      string          `json:"id"`
		Role    string          `json:"role"`
		Model   string          `json:"model"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

type claudeHistoryEntry struct {
	id       string
	role     string
	model    string
	time     int64
	text     strings.Builder
	thinking strings.Builder
	tools    []ChatHistoryTool
}

func parseClaudeTimestamp(raw string) int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return 0
	}
	return t.UnixMilli()
}

type claudeContentBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     map[string]any  `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
}

func claudeToolResultContentText(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return ""
	}
	switch raw[0] {
	case '"':
		var text string
		if json.Unmarshal(raw, &text) == nil {
			return text
		}
	case '[':
		var blocks []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(raw, &blocks) == nil {
			parts := make([]string, 0, len(blocks))
			for _, block := range blocks {
				if block.Type == "text" && block.Text != "" {
					parts = append(parts, block.Text)
				}
			}
			return strings.Join(parts, "\n")
		}
	case '{':
		var block struct {
			Type string          `json:"type"`
			Text string          `json:"text"`
			Body json.RawMessage `json:"content"`
		}
		if json.Unmarshal(raw, &block) == nil {
			if block.Text != "" {
				return block.Text
			}
			if len(block.Body) > 0 {
				return claudeToolResultContentText(block.Body)
			}
		}
	}
	return ""
}

// claudeToolResults maps tool_use ids to terminal output from tool_result blocks.
func claudeToolResults(raw json.RawMessage) map[string]string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '[' {
		return nil
	}
	var blocks []claudeContentBlock
	if json.Unmarshal(raw, &blocks) != nil {
		return nil
	}
	out := map[string]string{}
	for _, block := range blocks {
		if block.Type != "tool_result" {
			continue
		}
		id := strings.TrimSpace(block.ToolUseID)
		text := normalizeToolOutput(claudeToolResultContentText(block.Content))
		if id != "" && text != "" {
			out[id] = text
		}
	}
	return out
}

// claudeContentParts extracts body text, thinking, and tool calls from message.content.
//
// content may be a string or an array of content blocks; in arrays only type=="text",
// "thinking", and "tool_use" are recognized, and tool_result is always skipped. Thinking and
// tools are kept in history messages so reopening a session still shows the reasoning process
// and Tool Timeline.
func claudeContentParts(
	raw json.RawMessage,
	fallbackPrefix string,
) (string, string, []ChatHistoryTool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return "", "", nil
	}

	var blocks []claudeContentBlock
	switch raw[0] {
	case '"':
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return s, "", nil
		}
		return "", "", nil
	case '[':
		if json.Unmarshal(raw, &blocks) != nil {
			return "", "", nil
		}
	case '{':
		var block claudeContentBlock
		if json.Unmarshal(raw, &block) != nil {
			return "", "", nil
		}
		blocks = []claudeContentBlock{block}
	default:
		return "", "", nil
	}

	prefix := strings.TrimSpace(fallbackPrefix)
	if prefix == "" {
		prefix = "claude"
	}
	var textBuilder strings.Builder
	var thinkingBuilder strings.Builder
	var tools []ChatHistoryTool
	for i, block := range blocks {
		switch block.Type {
		case "text":
			if block.Text != "" {
				textBuilder.WriteString(block.Text)
			}
		case "thinking":
			if block.Thinking != "" {
				if thinkingBuilder.Len() > 0 {
					thinkingBuilder.WriteString("\n\n")
				}
				thinkingBuilder.WriteString(block.Thinking)
			}
		case "tool_use":
			if strings.TrimSpace(block.Name) == "" {
				continue
			}
			id := strings.TrimSpace(block.ID)
			if id == "" {
				id = fmt.Sprintf("claude-tool-%s-%d", prefix, i)
			}
			detail := pickToolDetailFromMap(block.Input)
			tool := makeHistoryTool(id, block.Name, "", detail, "")
			if a, r, ok := diffStatsFromToolInputMap(block.Name, block.Input); ok {
				tool.LinesAdded = a
				tool.LinesRemoved = r
			}
			if d := toolDiffFromInputMap(block.Name, block.Input); d != nil {
				tool.Diff = d
			}
			tools = append(tools, tool)
		}
	}
	return textBuilder.String(), thinkingBuilder.String(), tools
}

func readClaudeTranscript(path string) ([]ChatHistoryMessage, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	reader := bufio.NewReaderSize(f, 64*1024)
	// Pointer slice: strings.Builder must not be copied by value (append growth copying
	// would panic), the same pitfall as in historyCollector.
	var entries []*claudeHistoryEntry
	toolOutputs := map[string]string{}
	lastAssistant := -1
	lastAssistantID := ""

	for {
		line, err := reader.ReadString('\n')
		if len(line) > 0 {
			line = strings.TrimSpace(line)
			if line != "" {
				var rec claudeTranscriptRecord
				if json.Unmarshal([]byte(line), &rec) == nil && !rec.IsSidechain &&
					(rec.Type == "user" || rec.Type == "assistant") {
					if rec.Type == "user" {
						for id, output := range claudeToolResults(rec.Message.Content) {
							toolOutputs[id] = output
						}
					}
					text, thinking, tools := claudeContentParts(rec.Message.Content, rec.Message.ID)
					timestamp := parseClaudeTimestamp(rec.Timestamp)
					if strings.TrimSpace(text) != "" || strings.TrimSpace(thinking) != "" || len(tools) > 0 {
						if rec.Type == "assistant" && rec.Message.ID != "" &&
							lastAssistant >= 0 && lastAssistantID == rec.Message.ID &&
							entries[lastAssistant].role == "assistant" {
							// The same assistant message may be split across thinking / tool / text records.
							if strings.TrimSpace(thinking) != "" {
								if entries[lastAssistant].thinking.Len() > 0 {
									entries[lastAssistant].thinking.WriteString("\n\n")
								}
								entries[lastAssistant].thinking.WriteString(thinking)
							}
							if strings.TrimSpace(text) != "" {
								entries[lastAssistant].text.WriteString(text)
							}
							if entries[lastAssistant].model == "" {
								entries[lastAssistant].model = strings.TrimSpace(rec.Message.Model)
							}
							if entries[lastAssistant].time == 0 && timestamp > 0 {
								entries[lastAssistant].time = timestamp
							}
							entries[lastAssistant].tools = append(entries[lastAssistant].tools, tools...)
						} else {
							e := &claudeHistoryEntry{id: rec.Message.ID, role: rec.Type, time: timestamp}
							if rec.Type == "assistant" {
								e.model = strings.TrimSpace(rec.Message.Model)
							}
							if strings.TrimSpace(thinking) != "" {
								e.thinking.WriteString(thinking)
							}
							if strings.TrimSpace(text) != "" {
								e.text.WriteString(text)
							}
							e.tools = append(e.tools, tools...)
							entries = append(entries, e)
							lastAssistant = -1
							if rec.Type == "assistant" && rec.Message.ID != "" {
								lastAssistant = len(entries) - 1
								lastAssistantID = rec.Message.ID
							}
						}
					}
				}
			}
		}
		if err != nil {
			if err == io.EOF {
				break
			}
			return nil, err
		}
	}

	out := make([]ChatHistoryMessage, 0, len(entries))
	for _, e := range entries {
		text := strings.TrimSpace(e.text.String())
		thinking := strings.TrimSpace(e.thinking.String())
		if text == "" && thinking == "" && len(e.tools) == 0 {
			continue
		}
		msg := ChatHistoryMessage{Role: e.role, Text: text, Thinking: thinking, Model: e.model, Time: e.time}
		if len(e.tools) > 0 {
			msg.Tools = append([]ChatHistoryTool(nil), e.tools...)
			for i := range msg.Tools {
				if msg.Tools[i].Output == "" && toolOutputEligible(msg.Tools[i].Name) {
					msg.Tools[i].Output = toolOutputs[msg.Tools[i].ID]
				}
			}
		}
		out = append(out, msg)
	}
	return mergeConsecutiveAssistantMessages(out), nil
}
