package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// ChatHistoryQuestion is a snapshot of an agent question in history (opencode
// question tool / AskUserQuestion, etc.). Questions reuse the ChatQuestion
// structure; Answers records the user's choice at the time by question id. The
// frontend replays it with the same QuestionFlow component.
type ChatHistoryQuestion struct {
	ID        string              `json:"id,omitempty"`
	Questions []ChatQuestion      `json:"questions"`
	Answers   map[string][]string `json:"answers,omitempty"`
}

type historyQuestionInputItem struct {
	Question    string `json:"question"`
	Header      string `json:"header"`
	Multiple    bool   `json:"multiple"`
	MultiSelect bool   `json:"multiSelect"`
	Options     []struct {
		Label       string `json:"label"`
		Value       string `json:"value"`
		Description string `json:"description"`
	} `json:"options"`
}

// questionsFromHistoryInput restores the question list from a question tool
// input. The input may be {"questions":[...]} or a bare question array.
func questionsFromHistoryInput(raw any) []ChatQuestion {
	if raw == nil {
		return nil
	}
	if m, ok := raw.(map[string]any); ok {
		q, ok := m["questions"]
		if !ok {
			return nil
		}
		raw = q
	}
	if s, ok := raw.(string); ok {
		s = strings.TrimSpace(s)
		if s == "" {
			return nil
		}
		var parsed any
		if json.Unmarshal([]byte(s), &parsed) == nil {
			raw = parsed
		}
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var items []historyQuestionInputItem
	if err := json.Unmarshal(b, &items); err != nil || len(items) == 0 {
		return nil
	}
	out := make([]ChatQuestion, 0, len(items))
	for i, item := range items {
		header := strings.TrimSpace(item.Header)
		text := strings.TrimSpace(item.Question)
		if text == "" {
			text = header
		}
		if text == "" {
			text = "请确认"
		}
		id := fmt.Sprintf("q%d", i)
		q := ChatQuestion{
			ID:       id,
			Header:   header,
			Question: text,
			Multiple: item.Multiple || item.MultiSelect,
		}
		options := make([]ChatQuestionOption, 0, len(item.Options))
		for _, opt := range item.Options {
			label := strings.TrimSpace(opt.Label)
			value := strings.TrimSpace(opt.Value)
			if label == "" {
				label = value
			}
			if label == "" {
				continue
			}
			if value == "" {
				value = label
			}
			options = append(options, ChatQuestionOption{
				Label:       label,
				Value:       value,
				Description: strings.TrimSpace(opt.Description),
			})
		}
		q.Options = options
		q.CustomID = id + "_custom"
		out = append(out, q)
	}
	return out
}

func historyQuestionsFromRawJSON(raw json.RawMessage) []ChatQuestion {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil
	}
	return questionsFromHistoryInput(parsed)
}

func normalizeHistoryAnswerValues(v any) []string {
	switch x := v.(type) {
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return nil
		}
		return []string{s}
	case []any:
		var out []string
		for _, item := range x {
			out = append(out, normalizeHistoryAnswerValues(item)...)
		}
		return out
	case map[string]any:
		for _, key := range []string{"label", "value", "answer", "text"} {
			if s, ok := x[key].(string); ok {
				if s = strings.TrimSpace(s); s != "" {
					return []string{s}
				}
			}
		}
	}
	return nil
}

func matchHistoryQuestion(key string, questions []ChatQuestion) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	for i, q := range questions {
		if key == q.ID || key == strings.TrimSpace(q.Question) || key == strings.TrimSpace(q.Header) {
			return q.ID
		}
		if key == strconv.Itoa(i) {
			return q.ID
		}
	}
	return ""
}

var historyQuestionPairRe = regexp.MustCompile(`"((?:\\.|[^"\\])*)"\s*=\s*"((?:\\.|[^"\\])*)"`)

func unquoteHistoryPair(s string) string {
	if decoded, err := strconv.Unquote(`"` + s + `"`); err == nil {
		return decoded
	}
	return s
}

// parseHistoryAnswerOutput parses the question tool's plain-text output as a
// fallback: User has answered your questions: "question"="answer".
func parseHistoryAnswerOutput(text string, questions []ChatQuestion) map[string][]string {
	out := map[string][]string{}
	if !strings.Contains(text, "=") {
		return out
	}
	for _, m := range historyQuestionPairRe.FindAllStringSubmatch(text, -1) {
		if len(m) < 3 {
			continue
		}
		id := matchHistoryQuestion(unquoteHistoryPair(m[1]), questions)
		if id == "" {
			continue
		}
		if answer := strings.TrimSpace(unquoteHistoryPair(m[2])); answer != "" {
			out[id] = []string{answer}
		}
	}
	return out
}

func extractHistoryOutputText(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []any:
		parts := make([]string, 0, len(x))
		for _, item := range x {
			if text := extractHistoryOutputText(item); text != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, "\n")
	case map[string]any:
		if text, ok := x["text"].(string); ok {
			return text
		}
		if content, ok := x["content"]; ok {
			return extractHistoryOutputText(content)
		}
		if output, ok := x["output"].(string); ok {
			return output
		}
	}
	return ""
}

// historyAnswersFromValue accepts several common answer record shapes:
//   - metadata.answers: [["Option A"], ["Option B"]]
//   - metadata.answers: {"q0": ["Option A"]} / {"question text": "answer"}
//   - {answers: ...}, {metadata: ...}, {output: "..."} wrapper layers
func historyAnswersFromValue(v any, questions []ChatQuestion) map[string][]string {
	out := map[string][]string{}
	if v == nil {
		return out
	}
	switch x := v.(type) {
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return out
		}
		if strings.HasPrefix(s, "{") || strings.HasPrefix(s, "[") {
			var parsed any
			if json.Unmarshal([]byte(s), &parsed) == nil {
				if got := historyAnswersFromValue(parsed, questions); len(got) > 0 {
					return got
				}
			}
		}
		return parseHistoryAnswerOutput(s, questions)
	case []any:
		matched := false
		for i, row := range x {
			if i >= len(questions) {
				break
			}
			if m, ok := row.(map[string]any); ok {
				if t, _ := m["type"].(string); t != "" {
					continue
				}
			}
			vals := normalizeHistoryAnswerValues(row)
			if len(vals) > 0 {
				out[questions[i].ID] = vals
				matched = true
			}
		}
		if matched {
			return out
		}
		return parseHistoryAnswerOutput(extractHistoryOutputText(x), questions)
	case map[string]any:
		if a, ok := x["answers"]; ok {
			if got := historyAnswersFromValue(a, questions); len(got) > 0 {
				return got
			}
		}
		if meta, ok := x["metadata"]; ok {
			if got := historyAnswersFromValue(meta, questions); len(got) > 0 {
				return got
			}
		}
		if output, ok := x["output"]; ok {
			if got := historyAnswersFromValue(output, questions); len(got) > 0 {
				return got
			}
		}
		if content, ok := x["content"]; ok {
			if got := parseHistoryAnswerOutput(extractHistoryOutputText(content), questions); len(got) > 0 {
				return got
			}
		}
		// Answer map keyed directly by question id / question text / header.
		for key, val := range x {
			id := matchHistoryQuestion(key, questions)
			if id == "" {
				continue
			}
			if vals := normalizeHistoryAnswerValues(val); len(vals) > 0 {
				out[id] = vals
			}
		}
		return out
	}
	return out
}

func historyAnswersFromRawJSON(raw json.RawMessage, questions []ChatQuestion) map[string][]string {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil
	}
	return historyAnswersFromValue(parsed, questions)
}

func mergeHistoryAnswers(dst map[string][]string, src map[string][]string) map[string][]string {
	if len(src) == 0 {
		return dst
	}
	if dst == nil {
		dst = map[string][]string{}
	}
	for k, v := range src {
		if len(v) > 0 {
			dst[k] = append([]string(nil), v...)
		}
	}
	return dst
}
