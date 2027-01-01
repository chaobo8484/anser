package main

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

/* "Ask the user" support in chat.
 *
 * Some agents ask follow-up questions to confirm scope or direction (opencode's question tool).
 * It sends questions via ACP's elicitation/create; the client must render the form
 * to the user, then return the answer via JSON-RPC to the agent so it can continue the turn.
 *
 * This only handles protocol forwarding and question structure normalization; the UI is in the Build page's ChatRuntime.
 */

// ChatQuestionOption is an option for a single-choice question.
type ChatQuestionOption struct {
	// Label is the text shown to the user; Value is the value submitted back to the agent (usually a const).
	Label       string `json:"label"`
	Value       string `json:"value,omitempty"`
	Description string `json:"description,omitempty"`
}

// ChatQuestion is a question for the user to confirm.
type ChatQuestion struct {
	// ID is the field name in the answer content (opencode usually uses q0, q1...).
	ID string `json:"id"`
	// CustomID is the field name for the "other" free-text input (e.g. q0_custom); empty means none.
	CustomID          string               `json:"customId,omitempty"`
	Header            string               `json:"header,omitempty"`
	Question          string               `json:"question"`
	Options           []ChatQuestionOption `json:"options,omitempty"`
	Multiple          bool                 `json:"multiple,omitempty"`
	CustomTitle       string               `json:"customTitle,omitempty"`
	CustomDescription string               `json:"customDescription,omitempty"`
}

// ChatQuestionPayload is the payload sent to the frontend anser:chat:question event.
type ChatQuestionPayload struct {
	ID             string         `json:"id"`
	ConversationID string         `json:"conversationId,omitempty"`
	ToolCallID     string         `json:"toolCallId,omitempty"`
	Message        string         `json:"message,omitempty"`
	Questions      []ChatQuestion `json:"questions"`
}

// acpElicitationRequest / Response correspond to ACP elicitation/create.
type acpElicitationRequest struct {
	Mode            string          `json:"mode"`
	SessionID       string          `json:"sessionId"`
	ToolCallID      string          `json:"toolCallId"`
	Message         string          `json:"message"`
	RequestedSchema json.RawMessage `json:"requestedSchema"`
	URL             string          `json:"url,omitempty"`
	ElicitationID   string          `json:"elicitationId,omitempty"`
}

type acpElicitationResponse struct {
	Action  string         `json:"action"`
	Content map[string]any `json:"content,omitempty"`
}

// acpElicitationHandler is an optional ACP capability: handlers that support asking the user
// implement it; when not implemented (e.g. the Crew auto-approval handler), the client falls back
// to "unsupported" and the agent continues per its fallback strategy.
type acpElicitationHandler interface {
	RequestElicitation(ctx context.Context, req acpElicitationRequest) (acpElicitationResponse, error)
}

// chatQuestionBroker suspends ACP elicitation requests, waiting for a frontend answer.
type chatPendingQuestion struct {
	ch             chan acpElicitationResponse
	conversationID string
	questionID     string
	history        ChatHistoryQuestion
}

type chatQuestionBroker struct {
	mu      sync.Mutex
	seq     int64
	pending map[string]*chatPendingQuestion
	// onAsk / onAnswer sync live questions and answers into Anser's own message store,
	// so history doesn't depend on whether the provider still retains question tool records.
	onAsk    func(conversationID string, q ChatHistoryQuestion)
	onAnswer func(conversationID string, q ChatHistoryQuestion)
}

func newChatQuestionBroker() *chatQuestionBroker {
	return &chatQuestionBroker{pending: make(map[string]*chatPendingQuestion)}
}

func (b *chatQuestionBroker) ask(ctx context.Context, req acpElicitationRequest, conversationID string) (acpElicitationResponse, error) {
	if !strings.EqualFold(strings.TrimSpace(req.Mode), "form") && req.Mode != "" {
		// URL mode is not supported yet: return cancel and let the agent take its fallback path.
		return acpElicitationResponse{Action: "cancel"}, nil
	}
	questions := parseElicitationQuestions(req)

	b.mu.Lock()
	b.seq++
	id := fmt.Sprintf("question-%d-%d", time.Now().UnixMilli(), b.seq)
	ch := make(chan acpElicitationResponse, 1)
	questionID := strings.TrimSpace(req.ToolCallID)
	if questionID == "" {
		questionID = id
	}
	hist := ChatHistoryQuestion{ID: questionID, Questions: questions}
	b.pending[id] = &chatPendingQuestion{
		ch:             ch,
		conversationID: conversationID,
		questionID:     questionID,
		history:        hist,
	}
	onAsk := b.onAsk
	b.mu.Unlock()

	if onAsk != nil {
		onAsk(conversationID, hist)
	}
	emitChatEvent("anser:chat:question", ChatQuestionPayload{
		ID:             id,
		ConversationID: conversationID,
		ToolCallID:     req.ToolCallID,
		Message:        strings.TrimSpace(req.Message),
		Questions:      questions,
	})

	select {
	case resp := <-ch:
		return resp, nil
	case <-ctx.Done():
		b.remove(id)
		return acpElicitationResponse{Action: "cancel"}, ctx.Err()
	}
}

func (b *chatQuestionBroker) remove(id string) {
	b.mu.Lock()
	delete(b.pending, id)
	b.mu.Unlock()
}

func (b *chatQuestionBroker) answer(id, action, contentJSON string) error {
	action = strings.ToLower(strings.TrimSpace(action))
	switch action {
	case "accept", "decline", "cancel":
	default:
		return fmt.Errorf("未知的回答动作: %q", action)
	}
	var content map[string]any
	if action == "accept" && strings.TrimSpace(contentJSON) != "" {
		if err := json.Unmarshal([]byte(contentJSON), &content); err != nil {
			return fmt.Errorf("回答内容不是合法 JSON: %w", err)
		}
	}
	b.mu.Lock()
	entry, ok := b.pending[id]
	if ok {
		delete(b.pending, id)
	}
	onAnswer := b.onAnswer
	b.mu.Unlock()
	if !ok || entry == nil {
		return fmt.Errorf("问题已处理或不存在")
	}
	if action == "accept" && len(content) > 0 {
		answers := map[string][]string{}
		for key, value := range content {
			target := matchHistoryQuestion(key, entry.history.Questions)
			if target == "" {
				target = strings.TrimSpace(key)
			}
			if target == "" {
				continue
			}
			if vals := normalizeHistoryAnswerValues(value); len(vals) > 0 {
				answers[target] = vals
			}
		}
		if len(answers) > 0 {
			entry.history.Answers = answers
			if onAnswer != nil {
				onAnswer(entry.conversationID, entry.history)
			}
		}
	}
	entry.ch <- acpElicitationResponse{Action: action, Content: content}
	return nil
}

func (b *chatQuestionBroker) cancelAll() {
	if b == nil {
		return
	}
	b.mu.Lock()
	pending := b.pending
	b.pending = make(map[string]*chatPendingQuestion)
	b.mu.Unlock()
	for _, entry := range pending {
		if entry == nil {
			continue
		}
		select {
		case entry.ch <- acpElicitationResponse{Action: "cancel"}:
		default:
		}
	}
}

// cancelConversation cancels only pending questions belonging to one conversation, leaving others unaffected.
func (b *chatQuestionBroker) cancelConversation(conversationID string) {
	if b == nil {
		return
	}
	conversationID = normalizeConversationID(conversationID)
	if conversationID == "" {
		return
	}
	b.mu.Lock()
	var pending []*chatPendingQuestion
	for id, entry := range b.pending {
		if entry == nil {
			continue
		}
		if normalizeConversationID(entry.conversationID) == conversationID {
			delete(b.pending, id)
			pending = append(pending, entry)
		}
	}
	b.mu.Unlock()
	for _, entry := range pending {
		select {
		case entry.ch <- acpElicitationResponse{Action: "cancel"}:
		default:
		}
	}
}

// parseElicitationQuestions turns ACP's JSON Schema form into a question list.
//
// opencode's question tool generates q0, q1... and matching qN_custom
// ("other" free input). Normal options take oneOf const/title/description;
// fields without options are treated as free text input.
func parseElicitationQuestions(req acpElicitationRequest) []ChatQuestion {
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if len(req.RequestedSchema) > 0 {
		_ = json.Unmarshal(req.RequestedSchema, &schema)
	}

	type optionDef struct {
		Const       any    `json:"const"`
		Title       string `json:"title"`
		Description string `json:"description"`
	}
	type prop struct {
		Type        string      `json:"type"`
		Title       string      `json:"title"`
		Description string      `json:"description"`
		Enum        []string    `json:"enum"`
		OneOf       []optionDef `json:"oneOf"`
		Items       struct {
			AnyOf []optionDef `json:"anyOf"`
			OneOf []optionDef `json:"oneOf"`
		} `json:"items"`
	}
	parseProp := func(raw json.RawMessage) prop {
		var p prop
		_ = json.Unmarshal(raw, &p)
		return p
	}
	textOf := func(v any) string {
		if v == nil {
			return ""
		}
		if s, ok := v.(string); ok {
			return strings.TrimSpace(s)
		}
		return strings.TrimSpace(fmt.Sprint(v))
	}

	customProps := map[string]prop{}
	mainKeys := make([]string, 0, len(schema.Properties))
	for key, raw := range schema.Properties {
		if strings.HasSuffix(key, "_custom") {
			customProps[strings.TrimSuffix(key, "_custom")] = parseProp(raw)
			continue
		}
		mainKeys = append(mainKeys, key)
	}
	sort.Slice(mainKeys, func(i, j int) bool {
		// q0, q1, ..., q9, q10: shorter keys first to preserve UI order.
		if len(mainKeys[i]) != len(mainKeys[j]) {
			return len(mainKeys[i]) < len(mainKeys[j])
		}
		return mainKeys[i] < mainKeys[j]
	})

	questions := make([]ChatQuestion, 0, len(mainKeys))
	for _, key := range mainKeys {
		p := parseProp(schema.Properties[key])
		optionDefs := p.OneOf
		if len(optionDefs) == 0 {
			optionDefs = p.Items.AnyOf
		}
		if len(optionDefs) == 0 {
			optionDefs = p.Items.OneOf
		}
		var options []ChatQuestionOption
		for _, o := range optionDefs {
			value := textOf(o.Const)
			label := strings.TrimSpace(o.Title)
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
				Description: strings.TrimSpace(o.Description),
			})
		}
		if len(options) == 0 && len(p.Enum) > 0 {
			for _, v := range p.Enum {
				if label := strings.TrimSpace(v); label != "" {
					options = append(options, ChatQuestionOption{Label: label, Value: label})
				}
			}
		}
		header := strings.TrimSpace(p.Title)
		questionText := strings.TrimSpace(p.Description)
		// Claude's AskUserQuestion puts the question text in the elicitation
		// message for a single question; the schema property only has header (title), no description.
		if questionText == "" && len(mainKeys) == 1 {
			questionText = strings.TrimSpace(req.Message)
		}
		if questionText == "" {
			questionText = header
		}
		if questionText == "" {
			questionText = "请确认"
		}
		question := ChatQuestion{
			ID:       key,
			Header:   header,
			Question: questionText,
			Options:  options,
			Multiple: strings.EqualFold(strings.TrimSpace(p.Type), "array") ||
				len(p.Items.AnyOf) > 0 || len(p.Items.OneOf) > 0,
		}
		if cus, ok := customProps[key]; ok {
			question.CustomID = key + "_custom"
			question.CustomTitle = strings.TrimSpace(cus.Title)
			question.CustomDescription = strings.TrimSpace(cus.Description)
		}
		questions = append(questions, question)
	}
	if len(questions) == 0 {
		questions = append(questions, ChatQuestion{
			ID:       "answer",
			Question: firstNonEmpty(strings.TrimSpace(req.Message), "请回答"),
		})
	}
	return questions
}

// questionBroker returns ChatService's question registry (lazy init for compatibility with manually constructed test services).
func (c *ChatService) questionBroker() *chatQuestionBroker {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.questions == nil {
		c.questions = newChatQuestionBroker()
	}
	return c.questions
}

func (c *ChatService) cancelPendingQuestions() {
	c.mu.Lock()
	broker := c.questions
	c.mu.Unlock()
	if broker != nil {
		broker.cancelAll()
	}
}

func (c *ChatService) cancelQuestionsForConversation(conversationID string) {
	c.mu.Lock()
	broker := c.questions
	c.mu.Unlock()
	if broker != nil {
		broker.cancelConversation(conversationID)
	}
}

// AnswerChatQuestion is the entry point for the frontend to submit a question answer.
// action: accept / decline / cancel; contentJSON is the answer object when accepting.
func (c *ChatService) AnswerChatQuestion(id string, action string, contentJSON string) error {
	c.mu.Lock()
	broker := c.questions
	c.mu.Unlock()
	if broker == nil {
		return fmt.Errorf("没有问题等待回答")
	}
	return broker.answer(id, action, contentJSON)
}
