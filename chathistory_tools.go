package main

import "strings"

// ChatHistoryTool is one tool call retained in history records.
//
// Its fields align with ChatTool in live events; the frontend restores it into a tool-call part
// in history messages and continues rendering it with the same Tool Timeline as live output.
type ChatHistoryTool struct {
	ID           string    `json:"id"`
	Activity     string    `json:"activity"`
	Name         string    `json:"name"`
	Title        string    `json:"title,omitempty"`
	Detail       string    `json:"detail,omitempty"`
	OK           bool      `json:"ok"`
	LinesAdded   int       `json:"linesAdded,omitempty"`
	LinesRemoved int       `json:"linesRemoved,omitempty"`
	Diff         *ToolDiff `json:"diff,omitempty"`
	Output       string    `json:"output,omitempty"`
}

func pickToolDetailFromMap(input map[string]any) string {
	if len(input) == 0 {
		return ""
	}
	for _, key := range []string{
		"command", "path", "filePath", "file_path",
		"pattern", "query", "url", "name",
	} {
		value, ok := input[key]
		if !ok {
			continue
		}
		if text, ok := value.(string); ok {
			if text = strings.TrimSpace(text); text != "" {
				return text
			}
		}
	}
	return ""
}

func makeHistoryTool(id, name, title, detail, status string) ChatHistoryTool {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		name = "tool"
	}
	title = strings.TrimSpace(title)
	detail = strings.TrimSpace(detail)
	activity := toolActivity(&ToolCall{Name: name, Title: title, Detail: detail})
	ok := !strings.EqualFold(strings.TrimSpace(status), "failed") &&
		!strings.EqualFold(strings.TrimSpace(status), "error")
	return ChatHistoryTool{
		ID:       strings.TrimSpace(id),
		Activity: activity,
		Name:     name,
		Title:    title,
		Detail:   detail,
		OK:       ok,
	}
}

// mergeConsecutiveAssistantMessages merges consecutive assistant messages in the same turn into one.
//
// OpenCode splits one answer into multiple assistant messages: one per tool call, plus one for
// the final text; Claude transcripts may also contain multiple assistant records in the same turn.
// Rendering them one by one would show a screen of repeated "2 steps" headers and intermediate
// message footers (copy / more). To the user this is one answer, so merge the text and tool steps
// and keep a single assistant message with one complete Tool Timeline.
func mergeConsecutiveAssistantMessages(msgs []ChatHistoryMessage) []ChatHistoryMessage {
	out := make([]ChatHistoryMessage, 0, len(msgs))
	for _, m := range msgs {
		if m.Role == "user" {
			m.Text = stripInjectedPromptInstructions(unwrapSeededUserText(m.Text))
			out = append(out, m)
			continue
		}
		if m.Role == "assistant" && len(out) > 0 && out[len(out)-1].Role == "assistant" {
			prev := &out[len(out)-1]
			if prev.Agent == "" {
				prev.Agent = m.Agent
			}
			if prev.Model == "" {
				prev.Model = m.Model
			}
			if prev.Time == 0 && m.Time > 0 {
				prev.Time = m.Time
			}
			if m.Thinking != "" {
				if prev.Thinking != "" {
					prev.Thinking += "\n\n" + m.Thinking
				} else {
					prev.Thinking = m.Thinking
				}
			}
			if m.Text != "" {
				if prev.Text != "" {
					prev.Text += "\n\n" + m.Text
				} else {
					prev.Text = m.Text
				}
			}
			if len(m.Tools) > 0 {
				prev.Tools = append(prev.Tools, m.Tools...)
			}
			if len(m.Questions) > 0 {
				prev.Questions = append(prev.Questions, m.Questions...)
			}
			if m.Error != "" {
				prev.Error = m.Error
			}
			continue
		}
		out = append(out, m)
	}
	return out
}
