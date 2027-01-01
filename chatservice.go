package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Chat service: provides model invocation for the frontend's assistant-ui.
//
// Uses ACP (Agent Client Protocol) instead of `opencode run --format json`:
//
//	The NDJSON approach is a one-shot process; every turn must resend the full
//	history stitched into the prompt, and `--auto` grants all permissions. ACP is
//	a long-lived JSON-RPC session:
//	  - the session is held server-side, so context isn't resent every turn (verified multi-turn memory)
//	  - permission requests can be approved one at a time (session/request_permission)
//	  - cancellation is protocol-level session/cancel, no process kill needed
//
// The session lifecycle follows a "conversation turn": Send creates a session if none
// exists, and later turns reuse it. Cancel only cancels the current turn without
// destroying the session — the user may just be interrupting and will continue asking.
//
// Event protocol (minimal contract between frontend and backend):
//
//	anser:chat:delta      { "id": "...", "text": "..." }    a chunk of incremental body text
//	anser:chat:thinking   { "id": "...", "text": "..." }    a chunk of incremental reasoning
//	anser:chat:tool       { "id": "...", "tool": {...} }    a tool call
//	anser:chat:done       { "id": "..." }                   turn finished
//	anser:chat:error      { "id": "...", "message": "..." } error occurred
//
// id identifies each conversation turn; the frontend uses it to filter out cancelled turns.
//
// Why thinking and tool in addition to delta: in a single answer, the model first thinks
// (possibly for over ten seconds), then calls tools (reading files, running
// commands), and only then emits body text. Measured on a "read file then summarize"
// request, the first body character arrived at 17.2 seconds — if the UI were completely
// static meanwhile, the user would think the app froze. These two events make "what is
// happening" visible during the wait.

// chatLiveSession is the ACP session a conversation is currently using, plus its creation parameters.
// Each Anser conversation holds its own: switching conversations must not kill another conversation's running process.
type chatLiveSession struct {
	sess           *acpSession
	workdir        string
	model          string
	agent          string
	conversationID string
	lastUsed       int64
}

// ChatService handles a conversation turn.
type ChatService struct {
	mu sync.Mutex
	// cancel records the in-progress turns, for interruption.
	cancel map[string]context.CancelFunc
	// runConversation records which Anser conversation a turn id belongs to,
	// so Cancel finds the right ACP session instead of touching other conversations.
	runConversation map[string]string
	// liveSessions stores independent long-lived ACP sessions keyed by conversationID.
	// Older versions had only one global sess, so switching conversations killed the
	// previous one's process; with multiple conversations each is independent and can
	// keep generating in the background.
	liveSessions map[string]*chatLiveSession
	// lastConversationID is the conversation of the most recent turn, used for legacy
	// calls with an empty conversationID to continue context (compatible with old callers and tests).
	lastConversationID string
	// runLogs stores each conversation's most recent turn event log (with seq), for frontend refresh/reconnect replay.
	runLogs map[string]*chatRunLog

	/* queryClient is a dedicated long-lived connection for "read-only queries".
	 *
	 * Why not reuse sess: sess is the turn the user is chatting in; it has the
	 * Prompt update listener and session state attached. Running session/load on it
	 * would mix thousands of history-replay updates into the current conversation's
	 * stream and scramble the UI.
	 *
	 * Why not create a new one each time (the old approach): measured newACPClient
	 * takes 820–930ms — process startup + initialize handshake — while the actual
	 * session/list query only takes 79ms. That is, listing sessions spends 90% of
	 * its time starting a throwaway process.
	 *
	 * This connection is only rebuilt when workdir changes, see ensureQueryClient. */
	queryClient *acpClient
	queryDir    string
	// queryAgent is the agent id this connection serves — a session store belongs to
	// one agent, so changing agents requires rebuilding (see ensureQueryClient).
	queryAgent string
	// queryMu serializes queries.
	//
	// Must be serialized: two concurrent queries would each create a connection,
	// then overwrite queryClient and close each other's connection — the active user
	// would immediately get "connection closed". Concurrent queries make no sense
	// anyway (the user clicks one session at a time).
	queryMu sync.Mutex

	// workdir is the agent's working directory.
	workdir string
	// model is the default model; empty lets the agent decide.
	model string
	// effort is the reasoning effort; empty means the agent's default level.
	// configId is not stored here: the agent determines it (effort / reasoning_effort),
	// looked up in the agent catalog on session creation (see applyEffort).
	effort string
	// agent is the currently used coding agent id (see agentregistry.go).
	// Empty means default (opencode).
	agent string
	// agentSelections records each agent's last used model / effort, restored when
	// switching agents (see chatselection.go).
	agentSelections map[string]AgentSelection
	// agentOrder is the agent order arranged by drag-and-drop in settings; the first item
	// is the initially used agent at startup; ListAgents returns them in this order.
	agentOrder []string
	// When designMode is true, each message appends the Crew design instruction.
	// See crewdesign.go.
	designMode bool
	// When intelligentUI is true, each message appends the Intelligent UI protocol instruction.
	// Controlled by the "General / Intelligent UI" toggle in settings, see generalsettings.go.
	intelligentUI bool

	// permission decides how permission requests are handled.
	//
	// Default is "approve once", not silently allow all — the chat page is where the
	// user interacts directly; the agent should not modify files when nobody is watching.
	permission acpPermissionPolicy

	// sessions records provider session ids created by Anser itself, for history cleanup.
	// Sessions themselves and cross-agent segment mapping are in chatconversations.go.
	sessions *chatSessionStore
	// conversations is Anser's conversation layer: one conversation can hold child sessions of multiple agents.
	conversations *chatConversationStore
	// db is Anser's own SQLite state store: conversation index, message history, run events.
	// Nil when opening fails; the system falls back to the original JSON + provider history path.
	db *chatDB
	// liveQuestions temporarily stores live questions answered during the current turn of a
	// conversation; written to SQLite with the assistant message when the turn ends.
	liveQuestions map[string][]ChatHistoryQuestion
	// questions holds agent questions (ACP elicitation/create) waiting for frontend answers.
	questions *chatQuestionBroker
}

// acpPermissionPolicy is the strategy for handling permission requests.
type acpPermissionPolicy func(req acpPermissionRequest) string

func NewChatService() *ChatService {
	root := defaultInitialWorkspace()
	if root == "" {
		root, _ = os.Getwd()
	}
	saved := loadChatSelection()
	// An agent in the old config may no longer exist: restore only known ones, leaving
	// unknown ones to startup ListAgents fallback so the backend doesn't stay stuck on an invalid id.
	if agentByID(saved.Agent) == nil {
		saved.Agent = ""
	}
	// With no model selected effort is meaningless: older versions may have saved the
	// agent's default level too; first use should just show "select a model".
	if strings.TrimSpace(saved.Model) == "" {
		saved.Effort = ""
	}
	agentSelections := cloneAgentSelections(saved.Agents)
	if agentSelections == nil {
		agentSelections = make(map[string]AgentSelection)
	}
	currentAgent := saved.Agent
	if currentAgent == "" {
		currentAgent = defaultAgentID
	}
	agentSelections[currentAgent] = AgentSelection{
		Model:  saved.Model,
		Effort: saved.Effort,
	}
	conversations := newChatConversationStore()
	broker := newChatQuestionBroker()
	var db *chatDB
	if !runningUnderTest() {
		if store, err := openChatDB(filepath.Join(configDir(), "anser.db")); err == nil {
			db = store
		} else {
			log.Printf("打开本地对话数据库失败（退回 JSON + provider 历史）: %v", err)
		}
	}
	svc := &ChatService{
		cancel:          make(map[string]context.CancelFunc),
		runConversation: make(map[string]string),
		liveSessions:    make(map[string]*chatLiveSession),
		runLogs:         make(map[string]*chatRunLog),
		workdir:         root,
		agent:           saved.Agent,
		model:           saved.Model,
		effort:          saved.Effort,
		agentSelections: agentSelections,
		agentOrder:      normalizeAgentOrder(saved.AgentOrder),
		intelligentUI:   loadGeneralSettings().intelligentUIEnabled(),
		sessions:        newChatSessionStore(),
		conversations:   conversations,
		db:              db,
		liveQuestions:   make(map[string][]ChatHistoryQuestion),
		questions:       broker,
		// Default policy: prefer minimal grant such as "allow once".
		// If none exists, fall back to the first option — usually the one the agent recommends.
		permission: func(req acpPermissionRequest) string {
			for _, o := range req.Options {
				if o.Kind == "allow_once" {
					return o.OptionID
				}
			}
			if len(req.Options) > 0 {
				return req.Options[0].OptionID
			}
			return ""
		},
	}
	if db != nil {
		broker.onAsk = svc.noteLiveQuestion
		broker.onAnswer = svc.noteLiveQuestion
	}
	if db != nil {
		imported := true
		if !db.hasMeta("conversations_json_migrated") {
			if err := db.ImportLegacyConversations(conversations.list()); err != nil {
				imported = false
				log.Printf("迁移 chat-conversations.json 到 SQLite 失败: %v", err)
			}
		}
		// On migration failure keep the JSON + provider path so a half-migrated state
		// doesn't lose the conversation table.
		if imported {
			if err := conversations.attachDB(db); err != nil {
				log.Printf("从 SQLite 加载会话索引失败（继续使用 JSON）: %v", err)
			}
		} else {
			svc.db = nil
			_ = db.Close()
		}
	}
	return svc
}

// WarmUp pre-establishes the query connection, moving the cold-start cost from the
// user's click to app startup.
//
// Why this is needed: measured session/list itself only takes 20ms (700 sessions,
// 121KB), but the first call takes 699ms — the difference is all newACPClient
// (starting the opencode process + initialize handshake). The 700ms users wait when
// opening the Build page is really waiting for "a process to start".
//
// Runs in the background at app startup, so the connection is ready when the user
// actually opens it, bringing ListChatSessions down to the 20ms range.
//
// Failures are silently ignored: warm-up is an optimization, not a feature. The normal
// path rebuilds on its own when actually needed, and a warm-up failure shouldn't bother
// the user with an error (e.g., opencode isn't installed yet).
func (c *ChatService) WarmUp() {
	c.mu.Lock()
	workdir := c.workdir
	agent := c.agent
	c.mu.Unlock()
	if agent == "" {
		agent = defaultAgentID
	}
	if workdir == "" {
		return
	}

	go func() {
		// Dedicated timeout: warm-up shouldn't share a deadline with any user operation.
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		c.queryMu.Lock()
		defer c.queryMu.Unlock()

		if _, err := c.ensureQueryClient(ctx, workdir, agent); err != nil {
			// Warm-up failures don't bother the user: the real use will retry and report the actual error.
			log.Printf("预热查询连接失败（不影响使用）: %v", err)
		}
	}()

	// Warm up the model catalog as well.
	c.warmAgentCatalogs()
}

// warmAgentCatalogs queries and caches all agents' model catalogs in the background.
//
// Why worth warming up: probing starts a full process, measured at 16.4 seconds for Codex.
// Those ten-plus seconds the user waits when switching to Codex are really "start a process +
// fetch remote catalog". Running concurrently at startup means the cache is ready when the
// user switches.
//
// Every startup uses refresh=true to actually ask the adapter: the disk cache only lets
// the UI have a list right away, and must not hide a model the user just added; after
// probing, any change emits an agent-models updated event and refreshes the on-disk cache.
//
// The three agents are queried concurrently: they are independent, serial would make the
// total the sum of all three (3.7 + 2.3 + 16.4 ≈ 22 seconds). Concurrent is bounded by the slowest.
func (c *ChatService) warmAgentCatalogs() {
	go func() {
		var wg sync.WaitGroup
		for i := range agentSpecs {
			id := agentSpecs[i].id
			// Only warm up agents actually startable on this machine: uninstalled ones just error on start.
			if _, _, ok := resolveAgentCommand(&agentSpecs[i]); !ok {
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				// refresh=true: re-read from the adapter at startup so the 12-hour cache
				// doesn't hide newly added models.
				if _, err := c.agentCatalogFor(id, true); err != nil {
					log.Printf("预热 %s 的模型目录失败（不影响使用）: %v", id, err)
				}
			}()
		}
		wg.Wait()
	}()
}

// ChatDelta is a chunk of incremental text.
type ChatDelta struct {
	ID             string `json:"id"`
	ConversationID string `json:"conversationId,omitempty"`
	Seq            int64  `json:"seq,omitempty"`
	Text           string `json:"text"`
}

// ChatError is the failure info for a conversation turn.
type ChatError struct {
	ID             string `json:"id"`
	ConversationID string `json:"conversationId,omitempty"`
	Seq            int64  `json:"seq,omitempty"`
	Message        string `json:"message"`
}

// ChatStatus notifies the frontend of a conversation's run status change: running / done / failed / stopped.
type ChatStatus struct {
	ID             string `json:"id,omitempty"`
	ConversationID string `json:"conversationId"`
	Status         string `json:"status"`
}

// ChatUsage is the usage/context snapshot for one model step in a turn.
// Sent as a separate event instead of stuffed into done, so the frontend can show context usage and cost in real time.
type ChatUsage struct {
	ID             string  `json:"id"`
	ConversationID string  `json:"conversationId,omitempty"`
	Seq            int64   `json:"seq,omitempty"`
	Input          int     `json:"input"`
	Output         int     `json:"output"`
	Reasoning      int     `json:"reasoning"`
	CacheRead      int     `json:"cacheRead"`
	Total          int     `json:"total,omitempty"`
	Cost           float64 `json:"cost"`
	ContextLimit   int     `json:"contextLimit,omitempty"`
	ContextUsed    int     `json:"contextUsed,omitempty"`
	HasContext     bool    `json:"hasContext,omitempty"`
	Model          string  `json:"model,omitempty"`
}

// ChatTool is one tool call, sent to the frontend to render as an activity line.
//
// Fields are deliberately flat and all strings: the frontend only needs the "what is it doing"
// line, not the full argument tree. Raw arguments can be several KB; pushing them to the
// frontend piece by piece is pure waste.
type ChatTool struct {
	ID             string `json:"id"`
	ConversationID string `json:"conversationId,omitempty"`
	Seq            int64  `json:"seq,omitempty"`
	// Activity is a human-readable one-liner, e.g. "Read main.go".
	//
	// Built on the Go side rather than handing name/detail to the frontend: crew
	// cards also need the same wording (see toolActivity), and maintaining two
	// verb tables separately would drift apart sooner or later.
	Activity string `json:"activity"`
	Name     string `json:"name"`
	Title    string `json:"title"`
	Detail   string `json:"detail"`
	// Done indicates this call has finished. When false the frontend shows a spinner.
	Done bool `json:"done"`
	// OK indicates the call succeeded (valid when Done is true).
	OK bool `json:"ok"`
	// LinesAdded / LinesRemoved are how many lines of code this tool call added / removed.
	LinesAdded   int `json:"linesAdded,omitempty"`
	LinesRemoved int `json:"linesRemoved,omitempty"`
	// Diff is the line-level diff produced by this tool, shown in the chat page's CodeDiff card.
	Diff *ToolDiff `json:"diff,omitempty"`
	// Output is terminal output for shell-like tools, shown by TerminalBlock.
	Output string `json:"output,omitempty"`
}

// ChatReplayEvent is one event in the most recent turn's replay log.
type ChatReplayEvent struct {
	Seq            int64      `json:"seq"`
	Kind           string     `json:"kind"`
	ID             string     `json:"id"`
	ConversationID string     `json:"conversationId,omitempty"`
	Text           string     `json:"text,omitempty"`
	Tool           *ChatTool  `json:"tool,omitempty"`
	Message        string     `json:"message,omitempty"`
	Usage          *ChatUsage `json:"usage,omitempty"`
}

// ChatRunSnapshot is the most recent turn's event snapshot for a conversation, replayed on refresh/reconnect.
type ChatRunSnapshot struct {
	ID             string            `json:"id"`
	ConversationID string            `json:"conversationId"`
	Running        bool              `json:"running"`
	Seq            int64             `json:"seq"`
	Events         []ChatReplayEvent `json:"events"`
}

type chatRunLog struct {
	id             string
	conversationID string
	running        bool
	status         string
	seq            int64
	events         []ChatReplayEvent
}

// startRunLog creates a replay log for a new conversation turn (only the most recent turn is kept per conversation).
func (c *ChatService) startRunLog(conversationID, runID string) {
	c.mu.Lock()
	c.runLogs[conversationID] = &chatRunLog{
		id:             runID,
		conversationID: conversationID,
		running:        true,
		status:         "running",
	}
	c.mu.Unlock()
	if c.db != nil {
		_ = c.db.SetConversationStatus(conversationID, "running")
	}
	emitChatEvent("anser:chat:status", ChatStatus{
		ID:             runID,
		ConversationID: conversationID,
		Status:         "running",
	})
}

// setRunStatus updates and broadcasts the final status of a turn.
func (c *ChatService) setRunStatus(conversationID, runID, status string) {
	c.mu.Lock()
	log := c.runLogs[conversationID]
	if log == nil || log.id != runID || log.status == status {
		c.mu.Unlock()
		return
	}
	log.status = status
	log.running = status == "running"
	c.mu.Unlock()
	if c.db != nil {
		_ = c.db.SetConversationStatus(conversationID, status)
	}
	emitChatEvent("anser:chat:status", ChatStatus{
		ID:             runID,
		ConversationID: conversationID,
		Status:         status,
	})
}

// chatStatusFor returns a conversation's most recent run status; conversations with no run
// record or already opened and acknowledged show no status (empty string).
func (c *ChatService) chatStatusFor(conversationID string) string {
	conversationID = normalizeConversationID(conversationID)
	c.mu.Lock()
	log := c.runLogs[conversationID]
	c.mu.Unlock()
	if log != nil {
		return log.status
	}
	// In-memory log is gone after process restart; recover the last retained run status from SQLite.
	if c.db != nil {
		return c.db.ConversationStatus(conversationID)
	}
	return ""
}

// DismissChatStatus means the user has opened and viewed this conversation, hiding its status marker;
// it reappears only after the conversation's next run finishes.
func (c *ChatService) DismissChatStatus(conversationID string) {
	conversationID = normalizeConversationID(conversationID)
	if conversationID == "" {
		return
	}
	c.mu.Lock()
	log := c.runLogs[conversationID]
	changed := false
	if log != nil && log.status != "" {
		log.status = ""
		changed = true
	}
	c.mu.Unlock()
	if c.db != nil {
		stored := c.db.ConversationStatus(conversationID)
		if stored != "" {
			_ = c.db.SetConversationStatus(conversationID, "")
			changed = true
		}
	}
	if changed {
		emitChatEvent("anser:chat:status", ChatStatus{
			ConversationID: conversationID,
			Status:         "idle",
		})
	}
}

// recordRunEvent records one event; consecutive text/thinking deltas are merged into one
// log entry to keep long answers from bloating the replay log while keeping seq monotonic.
func (c *ChatService) recordRunEvent(conversationID, runID string, ev ChatReplayEvent) {
	c.mu.Lock()
	log := c.runLogs[conversationID]
	if log == nil || log.id != runID {
		log = &chatRunLog{id: runID, conversationID: conversationID, running: true}
		c.runLogs[conversationID] = log
	}
	log.seq = ev.Seq
	if (ev.Kind == "delta" || ev.Kind == "thinking") && len(log.events) > 0 {
		last := &log.events[len(log.events)-1]
		if last.Kind == ev.Kind && last.ID == ev.ID {
			last.Text += ev.Text
			last.Seq = ev.Seq
			c.mu.Unlock()
			return
		}
	}
	log.events = append(log.events, ev)
	c.mu.Unlock()
	if c.db == nil {
		return
	}
	switch ev.Kind {
	case "tool":
		if ev.Tool != nil {
			c.db.AppendRunEvent(conversationID, runID, ev.Seq, "tool", ev.Tool)
		}
	case "usage":
		if ev.Usage != nil {
			c.db.AppendRunEvent(conversationID, runID, ev.Seq, "usage", ev.Usage)
		}
	case "error":
		c.db.AppendRunEvent(conversationID, runID, ev.Seq, "error", ChatError{Message: ev.Message})
	case "done":
		c.db.AppendRunEvent(conversationID, runID, ev.Seq, "done", struct{}{})
	}
}

func (c *ChatService) finishRunLog(conversationID, runID string) {
	c.mu.Lock()
	if log := c.runLogs[conversationID]; log != nil && log.id == runID {
		log.running = false
	}
	c.mu.Unlock()
}

// noteLiveQuestion records/updates a live question in this turn (including user answers);
// written to SQLite with the assistant message when the turn ends.
func (c *ChatService) noteLiveQuestion(conversationID string, q ChatHistoryQuestion) {
	convID := normalizeConversationID(conversationID)
	if convID == "" || strings.TrimSpace(q.ID) == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.liveQuestions == nil {
		c.liveQuestions = make(map[string][]ChatHistoryQuestion)
	}
	list := c.liveQuestions[convID]
	for i := range list {
		if list[i].ID == q.ID {
			list[i] = q
			return
		}
	}
	c.liveQuestions[convID] = append(list, q)
}

// takeLiveQuestions takes and clears the temporarily stored questions for a conversation.
func (c *ChatService) takeLiveQuestions(conversationID string) []ChatHistoryQuestion {
	convID := normalizeConversationID(conversationID)
	if convID == "" {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	list := c.liveQuestions[convID]
	if len(list) == 0 {
		return nil
	}
	delete(c.liveQuestions, convID)
	out := make([]ChatHistoryQuestion, len(list))
	copy(out, list)
	return out
}

// upsertHistoryTool merges pending/completed updates for the same tool by toolCallId.
func upsertHistoryTool(tools []ChatHistoryTool, tool ChatHistoryTool) []ChatHistoryTool {
	if strings.TrimSpace(tool.ID) == "" {
		return append(tools, tool)
	}
	for i := range tools {
		if tools[i].ID == tool.ID {
			tools[i] = tool
			return tools
		}
	}
	return append(tools, tool)
}

// ActiveChatRun returns a snapshot of the most recent turn's streaming events for a conversation,
// replayed when the page refreshes or the user switches back to the conversation.
func (c *ChatService) ActiveChatRun(conversationID string) ChatRunSnapshot {
	conversationID = normalizeConversationID(conversationID)
	c.mu.Lock()
	if conversationID == "" {
		conversationID = c.lastConversationID
	}
	log := c.runLogs[conversationID]
	if log == nil {
		c.mu.Unlock()
		// In-memory log is empty after restart: replay the most recent turn's key events from SQLite.
		if c.db != nil {
			if runID, events, err := c.db.LoadRunEvents(conversationID); err == nil && len(events) > 0 {
				snapshot := ChatRunSnapshot{ID: runID, ConversationID: conversationID, Events: events}
				for _, ev := range events {
					if ev.Seq > snapshot.Seq {
						snapshot.Seq = ev.Seq
					}
				}
				return snapshot
			}
		}
		return ChatRunSnapshot{ConversationID: conversationID}
	}
	snapshot := ChatRunSnapshot{
		ID:             log.id,
		ConversationID: log.conversationID,
		Running:        log.running,
		Seq:            log.seq,
		Events:         make([]ChatReplayEvent, len(log.events)),
	}
	for i, ev := range log.events {
		cp := ev
		if ev.Tool != nil {
			t := *ev.Tool
			cp.Tool = &t
		}
		if ev.Usage != nil {
			u := *ev.Usage
			cp.Usage = &u
		}
		snapshot.Events[i] = cp
	}
	c.mu.Unlock()
	return snapshot
}

// Send starts a conversation turn.
//
// Parameters are simple types rather than a struct because Wails binding generation is
// less reliable with struct parameters than primitives; three strings express what's needed.
//
// Return value is empty: actual data is sent back via events, so the frontend can update
// chunk by chunk during streaming instead of waiting for the whole answer.
func (c *ChatService) Send(id string, text string, history string, conversationID string) {
	ctx, cancel := context.WithCancel(context.Background())

	c.mu.Lock()
	// If the same turn id is sent again, cancel the old one first so two goroutines don't
	// push events onto the same id — the frontend would see interleaved text.
	oldCancel := c.cancel[id]
	if oldCancel != nil {
		delete(c.cancel, id)
		delete(c.runConversation, id)
	}
	convID := normalizeConversationID(conversationID)
	if convID == "" {
		// Compatible with legacy 3-argument calls / tests: continue the current conversation, or create a new one.
		if c.lastConversationID != "" {
			convID = c.lastConversationID
		} else {
			convID = newConversationID()
		}
	}
	c.lastConversationID = convID
	c.cancel[id] = cancel
	c.runConversation[id] = convID
	workdir := c.workdir
	model := c.model
	agent := c.agent
	if agent == "" {
		agent = defaultAgentID
	}
	policy := c.permission
	designMode := c.designMode
	intelligentUI := c.intelligentUI

	now := time.Now().UnixMilli()
	legacySession := ""
	createdConv := false
	if c.conversations != nil {
		// Older versions used the provider session id directly as the conversation id; such values have no conv- prefix.
		if !isAnserConversationID(convID) {
			legacySession = convID
		}
		title := conversationTitle(text, history)
		_, createdConv = c.conversations.ensure(convID, workdir, title, now, "", legacySession)
	}
	c.mu.Unlock()

	if c.db != nil {
		// A new Anser conversation has no earlier provider history, so mark it initialized directly;
		// legacy provider sessions / sessions migrated from older versions backfill from the provider on first open.
		if createdConv && legacySession == "" {
			_ = c.db.MarkHistoryImported(convID)
		}
		_ = c.db.InsertUserMessage(id, convID, text, agent, model, now)
	}
	if oldCancel != nil {
		oldCancel()
	}
	// Only wind up pending questions left over from the previous turn of the current conversation;
	// questions in other conversations keep waiting for the user's answer.
	c.cancelQuestionsForConversation(convID)
	c.startRunLog(convID, id)

	go func() {
		var assistantText, assistantThinking strings.Builder
		var assistantError string
		var assistantTools []ChatHistoryTool
		defer func() {
			cancel()
			fallback := ""
			c.mu.Lock()
			if log := c.runLogs[convID]; log != nil && log.id == id && log.status == "running" {
				if ctx.Err() != nil {
					fallback = "stopped"
				} else {
					fallback = "failed"
				}
			}
			c.mu.Unlock()
			if fallback != "" {
				c.setRunStatus(convID, id, fallback)
			}
			c.finishRunLog(convID, id)
			if c.db != nil {
				questions := c.takeLiveQuestions(convID)
				_ = c.db.SaveAssistantMessage(
					id, convID,
					assistantText.String(), assistantThinking.String(), assistantError,
					assistantTools, questions,
					agent, model, time.Now().UnixMilli(),
				)
			}
			c.mu.Lock()
			delete(c.cancel, id)
			delete(c.runConversation, id)
			c.mu.Unlock()
		}()

		var seq int64
		emitError := func(message string) {
			message = cleanUserFacingError(message)
			if message == "" {
				message = "调用失败"
			}
			if strings.TrimSpace(assistantError) == "" {
				assistantError = message
			}
			seq++
			c.recordRunEvent(convID, id, ChatReplayEvent{
				Seq:            seq,
				Kind:           "error",
				ID:             id,
				ConversationID: convID,
				Message:        message,
			})
			emitChatEvent("anser:chat:error", ChatError{
				ID:             id,
				ConversationID: convID,
				Seq:            seq,
				Message:        message,
			})
			c.setRunStatus(convID, id, "failed")
		}
		emitText := func(kind, delta string) {
			if delta == "" {
				return
			}
			if kind == "delta" {
				assistantText.WriteString(delta)
			} else if kind == "thinking" {
				assistantThinking.WriteString(delta)
			}
			seq++
			c.recordRunEvent(convID, id, ChatReplayEvent{
				Seq:            seq,
				Kind:           kind,
				ID:             id,
				ConversationID: convID,
				Text:           delta,
			})
			emitChatEvent("anser:chat:"+kind, ChatDelta{
				ID:             id,
				ConversationID: convID,
				Seq:            seq,
				Text:           delta,
			})
		}

		sess, created, err := c.ensureSession(ctx, workdir, agent, model, policy, convID)
		if err != nil {
			emitError(err.Error())
			return
		}

		events := make(chan Event, 64)
		errCh := make(chan error, 1)

		go func() {
			// Do not close(events): the session is long-lived and Prompt only ends this turn.
			// The goroutine below closes it after the turn ends so range can exit.
			defer close(events)

			/* Inject instructions in design mode.
			 *
			 * Why not parse the JSON here: this turn may just be discussion while the user
			 * is still clarifying goals. Let the model speak first; the frontend decides
			 * whether there is a plan after the reply arrives — that way "discussed until
			 * design done" and "still discussing" share the same handling logic. */
			baseText := text
			/* When a new ACP session is created (switching agent, changing model, restarting the app,
			 * opening a history conversation), the new process has no context from earlier turns.
			 * Existing conversation history sent by the frontend is prepended to the user's new
			 * message as a context seed — so switching from OpenCode to Claude and back within the
			 * same Anser conversation still lets the model remember everything. */
			if created && strings.TrimSpace(history) != "" {
				baseText = buildSeededUserText(history, text)
			}
			prompt := composeChatPromptWithWorkspace(baseText, designMode, intelligentUI, workdir)

			errCh <- sess.Prompt(ctx, prompt, events)
		}()

		reported := false
		for ev := range events {
			switch ev.Kind {
			case EventText:
				emitText("delta", ev.Text)
			case EventThinking:
				// Reasoning chunks. The frontend shows "thinking" with them, not merged into the body.
				emitText("thinking", ev.Text)
			case EventTool:
				// Tool calls. This is the only thing explaining progress during the "gap before body text" —
				// seeing "Read main.go" tells the user it isn't stuck.
				if ev.Tool != nil {
					seq++
					tool := ChatTool{
						ID:             id,
						ConversationID: convID,
						Seq:            seq,
						Activity:       toolActivity(ev.Tool),
						Name:           ev.Tool.Name,
						Title:          ev.Tool.Title,
						Detail:         ev.Tool.Detail,
						Done:           ev.Tool.Done,
						OK:             ev.Tool.OK,
						LinesAdded:     ev.Tool.LinesAdded,
						LinesRemoved:   ev.Tool.LinesRemoved,
						Diff:           ev.Tool.Diff,
						Output:         ev.Tool.Output,
					}
					toolCopy := tool
					assistantTools = upsertHistoryTool(assistantTools, ChatHistoryTool{
						ID:           ev.Tool.ID,
						Activity:     tool.Activity,
						Name:         tool.Name,
						Title:        tool.Title,
						Detail:       tool.Detail,
						OK:           tool.OK,
						LinesAdded:   tool.LinesAdded,
						LinesRemoved: tool.LinesRemoved,
						Diff:         tool.Diff,
						Output:       tool.Output,
					})
					c.recordRunEvent(convID, id, ChatReplayEvent{
						Seq:            seq,
						Kind:           "tool",
						ID:             id,
						ConversationID: convID,
						Tool:           &toolCopy,
					})
					emitChatEvent("anser:chat:tool", tool)
				}
			case EventStep:
				if ev.Usage == nil {
					break
				}
				seq++
				usage := ChatUsage{
					ID:             id,
					ConversationID: convID,
					Seq:            seq,
					Input:          ev.Usage.Input,
					Output:         ev.Usage.Output,
					Reasoning:      ev.Usage.Reasoning,
					CacheRead:      ev.Usage.CacheRead,
					Total:          ev.Usage.Total,
					Cost:           ev.Usage.Cost,
					ContextLimit:   ev.Usage.ContextLimit,
					ContextUsed:    ev.Usage.ContextUsed,
					HasContext:     ev.Usage.HasContext,
					Model:          ev.Usage.Model,
				}
				usageCopy := usage
				c.recordRunEvent(convID, id, ChatReplayEvent{
					Seq:            seq,
					Kind:           "usage",
					ID:             id,
					ConversationID: convID,
					Usage:          &usageCopy,
				})
				emitChatEvent("anser:chat:usage", usage)
			case EventError:
				if ev.Err != nil && !reported {
					reported = true
					emitError(ev.Err.Error())
				}
			}
		}

		if err := <-errCh; err != nil {
			// Don't report an error when cancelled: the frontend has already marked this turn as aborted;
			// receiving an error would make it look like something went wrong.
			if ctx.Err() != nil {
				return
			}
			if !reported {
				emitError(err.Error())
			}
			return
		}

		seq++
		c.recordRunEvent(convID, id, ChatReplayEvent{
			Seq:            seq,
			Kind:           "done",
			ID:             id,
			ConversationID: convID,
		})
		emitChatEvent("anser:chat:done", ChatDelta{
			ID:             id,
			ConversationID: convID,
			Seq:            seq,
		})
		c.setRunStatus(convID, id, "done")
	}()
}

// ensureSession returns a usable session, creating one if needed.
//
// Rebuilds when workdir, model, or agent changes — an ACP session's cwd / model / bridge
// process are fixed at creation and cannot be changed on an existing session.
//
// Reasoning effort doesn't trigger a rebuild: it can be changed on an existing session
// (set_config_option), so switching level needn't lose context. See SetEffort.
func (c *ChatService) ensureSession(ctx context.Context, workdir, agent, model string, policy acpPermissionPolicy, conversationID string) (*acpSession, bool, error) {
	conversationID = normalizeConversationID(conversationID)
	c.mu.Lock()
	entry := c.liveSessions[conversationID]
	if entry != nil && entry.workdir == workdir && entry.model == model && entry.agent == agent {
		entry.lastUsed = time.Now().UnixMilli()
		sess := entry.sess
		c.mu.Unlock()
		return sess, false, nil
	}
	// Only this conversation's parameters changed: invalidate only its own old session; others keep running.
	var old *acpSession
	if entry != nil {
		old = entry.sess
		delete(c.liveSessions, conversationID)
	}
	c.mu.Unlock()
	if entry != nil {
		c.cancelQuestionsForConversation(conversationID)
		if old != nil {
			_ = old.Close()
		}
	}

	handler := &chatPermissionHandler{
		policy:         policy,
		questions:      c.questionBroker(),
		conversationID: conversationID,
	}
	sess, err := acpNewSession(ctx, workdir, agent, model, handler)
	if err != nil {
		return nil, false, err
	}

	/* Register ownership as soon as the session is created.
	 *
	 * This is the sole criterion for the history list: only ids registered here appear
	 * on the Build page. OpenCode's session store is shared machine-wide — the user's
	 * own terminal chats, e2e tests in temp dirs, crew nodes in worktrees all live in
	 * it — and cwd / title / agent fields cannot distinguish them.
	 * Write failures are ignored: losing one own conversation from the history list is
	 * better than failing the conversation itself. */
	if c.sessions != nil {
		c.sessions.add(sess.sessionID)
	}
	if c.conversations != nil && conversationID != "" {
		c.conversations.addSegment(conversationID, chatConversationSegment{
			Agent:     agent,
			Model:     model,
			SessionID: sess.sessionID,
			CreatedAt: time.Now().UnixMilli(),
		})
	}

	// A new session must carry the user-selected effort, otherwise every rebuilt turn falls back to the agent's default level.
	c.mu.Lock()
	effort := c.effort
	c.mu.Unlock()
	if effort != "" {
		if eff, _ := c.ListAgentEfforts(agent); eff != nil {
			if err := sess.setEffort(ctx, eff.ConfigID, effort); err != nil {
				// Failure to set it shouldn't fail the turn: the model is usable, effort just stays at default.
				log.Printf("设置推理强度失败（不影响使用）: %v", err)
			}
		}
	}

	var stale *acpSession
	c.mu.Lock()
	// Same conversation may have been rebuilt by another call meanwhile: overwrite with the new one and close the old.
	if existing := c.liveSessions[conversationID]; existing != nil && existing.sess != sess {
		stale = existing.sess
	}
	c.liveSessions[conversationID] = &chatLiveSession{
		sess:           sess,
		workdir:        workdir,
		model:          model,
		agent:          agent,
		conversationID: conversationID,
		lastUsed:       time.Now().UnixMilli(),
	}
	c.mu.Unlock()
	if stale != nil {
		_ = stale.Close()
	}

	return sess, true, nil
}

// sessionFor returns a conversation's currently long-lived ACP session (nil if none).
func (c *ChatService) sessionFor(conversationID string) *acpSession {
	conversationID = normalizeConversationID(conversationID)
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry := c.liveSessions[conversationID]; entry != nil {
		return entry.sess
	}
	return nil
}

// closeSessionFor closes and removes a conversation's long-lived session.
func (c *ChatService) closeSessionFor(conversationID string) {
	conversationID = normalizeConversationID(conversationID)
	c.mu.Lock()
	entry := c.liveSessions[conversationID]
	delete(c.liveSessions, conversationID)
	c.mu.Unlock()
	if entry != nil && entry.sess != nil {
		_ = entry.sess.Close()
	}
}

// dropConversationLiveState clears all runtime state of a conversation: pending questions,
// in-progress turns, replay log, and long-lived ACP session. Called when deleting a conversation.
func (c *ChatService) dropConversationLiveState(conversationID string) {
	conversationID = normalizeConversationID(conversationID)
	if conversationID == "" {
		return
	}
	c.cancelQuestionsForConversation(conversationID)
	c.mu.Lock()
	var cancels []context.CancelFunc
	for runID, convID := range c.runConversation {
		if normalizeConversationID(convID) != conversationID {
			continue
		}
		if cancel := c.cancel[runID]; cancel != nil {
			cancels = append(cancels, cancel)
		}
		delete(c.cancel, runID)
		delete(c.runConversation, runID)
	}
	delete(c.runLogs, conversationID)
	c.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	c.closeSessionFor(conversationID)
}

// closeAllSessions closes the long-lived sessions of all conversations.
func (c *ChatService) closeAllSessions() {
	c.mu.Lock()
	entries := c.liveSessions
	c.liveSessions = make(map[string]*chatLiveSession)
	c.mu.Unlock()
	for _, entry := range entries {
		if entry != nil && entry.sess != nil {
			_ = entry.sess.Close()
		}
	}
}

// chatPermissionHandler passes ACP permission requests to the policy function, and forwards
// elicitation questions to the current ChatService's question registry (waiting for the user's
// answer on the Build page).
type chatPermissionHandler struct {
	policy         acpPermissionPolicy
	questions      *chatQuestionBroker
	conversationID string
}

func (h *chatPermissionHandler) RequestPermission(ctx context.Context, req acpPermissionRequest) (string, error) {
	if h.policy == nil {
		return "", nil
	}
	return h.policy(req), nil
}

func (h *chatPermissionHandler) RequestElicitation(ctx context.Context, req acpElicitationRequest) (acpElicitationResponse, error) {
	if h.questions == nil {
		return acpElicitationResponse{Action: "cancel"}, nil
	}
	return h.questions.ask(ctx, req, h.conversationID)
}

// ensureQueryClient returns a reusable read-only query connection, creating one if needed.
//
// This connection only serves session/list and session/load — pure read operations that need
// no session context and produce no permission requests, so no handler is required.
//
// Rebuilds when workdir or agent changes: ACP's cwd is fixed at process level and cannot be
// changed; and the session store itself belongs to one agent — opencode's history is in its
// own store, Claude / Codex each have theirs, and using the wrong process lists someone else's sessions.
func (c *ChatService) ensureQueryClient(ctx context.Context, workdir, agent string) (*acpClient, error) {
	c.mu.Lock()
	if c.queryClient != nil && c.queryDir == workdir && c.queryAgent == agent {
		client := c.queryClient
		c.mu.Unlock()
		return client, nil
	}
	// Parameters changed: invalidate the old connection.
	old := c.queryClient
	c.queryClient = nil
	c.queryDir = ""
	c.queryAgent = ""
	c.mu.Unlock()

	if old != nil {
		_ = old.Close()
	}

	client, err := newACPClient(ctx, workdir, agent, nil)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	// Another query may have created a connection meanwhile. Overwrite with the new one and close the old.
	if c.queryClient != nil && c.queryClient != client {
		_ = c.queryClient.Close()
	}
	c.queryClient = client
	c.queryDir = workdir
	c.queryAgent = agent
	c.mu.Unlock()

	return client, nil
}

// dropQueryClient closes the query connection (connection broken, or parameters changed).
func (c *ChatService) dropQueryClient() {
	c.mu.Lock()
	old := c.queryClient
	c.queryClient = nil
	c.queryDir = ""
	c.queryAgent = ""
	c.mu.Unlock()

	if old != nil {
		_ = old.Close()
	}
}

// Cancel interrupts the current turn.
//
// Uses protocol-level session/cancel instead of killing the process — killing it would lose
// the session, requiring a rebuild next turn and losing context too.
func (c *ChatService) Cancel(id string) {
	c.mu.Lock()
	cancel, ok := c.cancel[id]
	convID := c.runConversation[id]
	c.mu.Unlock()

	if convID != "" {
		c.cancelQuestionsForConversation(convID)
	}
	if sess := c.sessionFor(convID); sess != nil {
		// Cancel via protocol first, giving the agent a chance to wind down this turn.
		_ = sess.Cancel(context.Background())
	}
	if ok && cancel != nil {
		// Then cancel the local ctx so Prompt's wait returns immediately.
		cancel()
	}
}

// SetWorkDir switches the conversation's working directory.
//
// Switching invalidates existing sessions (ACP's cwd is fixed at creation);
// the next turn creates a new one.
func (c *ChatService) SetWorkDir(dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("工作目录无效: %w", err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return fmt.Errorf("工作目录不存在: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("不是目录: %s", abs)
	}

	c.cancelPendingQuestions()
	c.mu.Lock()
	c.workdir = abs
	// Invalidate the query connection too: its cwd is fixed at process level and points to the old dir.
	oldQuery := c.queryClient
	c.queryClient = nil
	c.queryDir = ""
	c.mu.Unlock()

	c.closeAllSessions()
	if oldQuery != nil {
		_ = oldQuery.Close()
	}
	return nil
}

// SetModel sets the model used for conversations. Empty means the agent's default.
//
// No longer closes all sessions immediately: each conversation's own ACP session stays;
// the next message in a conversation causes ensureSession to rebuild only that conversation.
func (c *ChatService) SetModel(model string) {
	c.mu.Lock()
	c.model = model
	agent := c.agent
	c.persistSelectionLocked()
	c.mu.Unlock()
	// After switching models, fetch that model's total context size for Crew cards etc.
	warmModelContextLimits(agent)
}

// SetEffort sets the reasoning effort. Empty means the agent's default level.
//
// Unlike SetModel, it does **not rebuild sessions**. Effort is an ACP config option that
// can be changed on an existing session (session/set_config_option), so switching level
// needn't lose context — users adjust effort to change thinking depth within the same conversation.
//
// When there is no session currently, just remember it and apply when creating the next session (see ensureSession).
func (c *ChatService) SetEffort(value string) error {
	value = strings.TrimSpace(value)

	c.mu.Lock()
	c.effort = value
	c.persistSelectionLocked()
	agent := c.agent
	var sessions []*acpSession
	for _, entry := range c.liveSessions {
		if entry == nil || entry.sess == nil {
			continue
		}
		if agent != "" && entry.agent != agent {
			continue
		}
		sessions = append(sessions, entry.sess)
	}
	c.mu.Unlock()

	if len(sessions) == 0 || value == "" {
		return nil
	}

	eff, err := c.ListAgentEfforts(agent)
	if err != nil {
		return err
	}
	if eff == nil {
		// This agent has no concept of effort. Remember the value without error — it stays valid
		// when switching to an agent that does support effort.
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var firstErr error
	for _, sess := range sessions {
		if err := sess.setEffort(ctx, eff.ConfigID, value); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// Effort returns the current reasoning effort.
func (c *ChatService) Effort() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.effort
}

// Close closes sessions.
//
// Called on app exit to avoid leaving orphan processes.
func (c *ChatService) Close() {
	c.cancelPendingQuestions()
	c.mu.Lock()
	c.persistSelectionLocked()
	query := c.queryClient
	c.queryClient = nil
	c.queryDir = ""
	c.mu.Unlock()

	c.closeAllSessions()
	if query != nil {
		_ = query.Close()
	}
	if c.db != nil {
		_ = c.db.Close()
		c.db = nil
	}
}
