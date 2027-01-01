package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// HTTP gateway: lets a crew be started from a terminal, editor, or script.
//
// Why it exists: the UI is only an observer. In real use, the trigger usually
// lives elsewhere — a CI step, an editor hotkey, or a shell command. Turning all
// of those into buttons would clutter the UI with entry points.
//
// Three endpoints are enough:
//
//	POST /runs          start a run (runs provided tasks directly, otherwise the planner splits the goal)
//	GET  /runs/{id}     query status
//	GET  /runs/{id}/events   real-time SSE stream
//
// No authentication: it only listens on 127.0.0.1. Cross-machine access requires
// explicit configuration, at which point authentication becomes a real concern.

// Gateway is a local HTTP service.
type Gateway struct {
	svc  *CrewService
	addr string
	srv  *http.Server

	mu   sync.Mutex
	ln   net.Listener
	port int
}

// NewGateway creates a gateway. addr looks like "127.0.0.1:0"; port 0 means a
// random port.
//
// Why a random port instead of a fixed one: a fixed port may collide with
// another service on the user's machine, and the resulting error ("address
// already in use") means nothing to the user.
func NewGateway(svc *CrewService, addr string) *Gateway {
	return &Gateway{svc: svc, addr: addr}
}

// Start starts listening and returns the actual address.
func (g *Gateway) Start() (string, error) {
	mux := http.NewServeMux()
	mux.HandleFunc("/runs", g.handleRuns)
	mux.HandleFunc("/runs/", g.handleRunByID)
	mux.HandleFunc("/sources", g.handleSources)
	mux.HandleFunc("/sources/", g.handleSourceEvents)
	mux.HandleFunc("/crew-mcp/", g.handleCrewMCP)
	mux.HandleFunc("/health", g.handleHealth)

	ln, err := net.Listen("tcp", g.addr)
	if err != nil {
		return "", fmt.Errorf("网关: 监听 %s 失败: %w", g.addr, err)
	}

	g.mu.Lock()
	g.ln = ln
	if tcp, ok := ln.Addr().(*net.TCPAddr); ok {
		g.port = tcp.Port
	}
	g.mu.Unlock()

	g.srv = &http.Server{
		Handler: mux,
		// Timeouts are needed, but SSE connections stay open for a long time —
		// so ReadHeader is short and Write has no limit (the connection itself
		// closes it).
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		_ = g.srv.Serve(ln)
	}()

	return g.URL(), nil
}

// URL returns the gateway's base address.
func (g *Gateway) URL() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.port == 0 {
		return ""
	}
	return fmt.Sprintf("http://127.0.0.1:%d", g.port)
}

// Stop shuts down the gateway.
func (g *Gateway) Stop() error {
	if g.srv == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return g.srv.Shutdown(ctx)
}

// activeGatewayURL returns the currently running gateway URL; empty when not
// started or in test environments.
func activeGatewayURL() string {
	if gateway == nil {
		return ""
	}
	return gateway.URL()
}

// handleHealth lets callers confirm the gateway is alive.
func (g *Gateway) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleSources handles GET (list) / POST (create or update) for sources.
func (g *Gateway) handleSources(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"sources": g.svc.ListCrewSources()})
	case http.MethodPost:
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		var src CrewSource
		if err := json.NewDecoder(r.Body).Decode(&src); err != nil {
			writeError(w, http.StatusBadRequest, "请求体不是合法 JSON: "+err.Error())
			return
		}
		saved, err := g.svc.SaveCrewSource(src)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, saved)
	default:
		writeError(w, http.StatusMethodNotAllowed, "只支持 GET / POST")
	}
}

// handleSourceEvents handles webhook delivery and event queries for
// /sources/{id}/events.
func (g *Gateway) handleSourceEvents(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/sources/"))
	if rest == "" {
		writeError(w, http.StatusNotFound, "缺少来源 id")
		return
	}
	parts := strings.SplitN(rest, "/", 2)
	sourceID := strings.TrimSpace(parts[0])
	if sourceID == "" {
		writeError(w, http.StatusNotFound, "缺少来源 id")
		return
	}
	isEvents := len(parts) == 2 && parts[1] == "events"
	if !isEvents {
		writeError(w, http.StatusNotFound, "未知路径")
		return
	}
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, map[string]any{"events": g.svc.ListCrewSourceEvents(sourceID, 100)})
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "只支持 POST / GET")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "读取请求体失败: "+err.Error())
		return
	}
	ev := CrewSourceEvent{
		SourceID: sourceID,
		Secret:   firstNonEmpty(r.Header.Get("X-Anser-Secret"), r.URL.Query().Get("secret")),
	}
	ev.EventType = firstNonEmpty(
		r.Header.Get("X-Anser-Event"),
		r.URL.Query().Get("eventType"),
	)
	ev.DedupeKey = firstNonEmpty(
		r.Header.Get("X-Anser-Dedupe-Key"),
		r.Header.Get("X-Anser-Event-Id"),
		r.URL.Query().Get("dedupeKey"),
	)
	trimmed := strings.TrimSpace(string(raw))
	if trimmed != "" && strings.HasPrefix(trimmed, "{") {
		var obj map[string]json.RawMessage
		if json.Unmarshal(raw, &obj) == nil {
			pick := func(keys ...string) string {
				for _, key := range keys {
					if rv, ok := obj[key]; ok {
						var s string
						if json.Unmarshal(rv, &s) == nil && strings.TrimSpace(s) != "" {
							return strings.TrimSpace(s)
						}
					}
				}
				return ""
			}
			if ev.EventType == "" {
				ev.EventType = pick("eventType", "event_type", "type")
			}
			if ev.DedupeKey == "" {
				ev.DedupeKey = pick("dedupeKey", "dedupe_key", "eventId", "event_id", "id")
			}
			if ev.Secret == "" {
				ev.Secret = pick("secret")
			}
			if payloadRaw, ok := obj["payload"]; ok && len(payloadRaw) > 0 {
				ev.Payload = string(payloadRaw)
			} else {
				ev.Payload = trimmed
			}
		} else {
			ev.Payload = trimmed
		}
	} else if trimmed != "" {
		ev.Payload = trimmed
	}
	if ev.EventType == "" {
		ev.EventType = "webhook"
	}
	res, err := g.svc.IngestCrewSourceEvent(ev)
	if err != nil {
		code := http.StatusBadRequest
		if strings.Contains(err.Error(), "不存在") {
			code = http.StatusNotFound
		} else if strings.Contains(err.Error(), "密钥") {
			code = http.StatusForbidden
		}
		writeError(w, code, err.Error())
		return
	}
	code := http.StatusOK
	if res.Status == "triggered" {
		code = http.StatusAccepted
	}
	writeJSON(w, code, res)
}

// handleRuns handles POST /runs.
func (g *Gateway) handleRuns(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "只支持 POST")
		return
	}

	var req RunRequest
	// Limit the request body size: a task list should not be tens of megabytes.
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "请求体不是合法 JSON: "+err.Error())
		return
	}

	if req.Workflow != nil {
		if strings.TrimSpace(req.Workflow.Goal) == "" {
			req.Workflow.Goal = req.Goal
		}
		if strings.TrimSpace(req.Workflow.Dir) == "" {
			req.Workflow.Dir = req.Dir
		}
		id, err := g.svc.StartCrewWorkflow(*req.Workflow)
		if err != nil {
			writeError(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{
			"id":       id,
			"workflow": true,
			"steps":    len(req.Workflow.Steps),
			"url":      "/runs/" + id,
		})
		return
	}

	if strings.TrimSpace(req.Goal) == "" {
		writeError(w, http.StatusBadRequest, "goal 不能为空")
		return
	}

	// Use the provided tasks if any; otherwise let the planner split the goal.
	//
	// The two paths differ only in where the graph comes from; everything after
	// that is identical — so planning lives here rather than teaching the
	// executor about two kinds of input.
	if len(req.Tasks) == 0 {
		tasks, err := g.planTasks(r.Context(), req)
		if err != nil {
			writeError(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		req.Tasks = tasks
	}

	// Normalize roles: callers naturally write synonyms such as "coder"; that
	// should not fail the whole run.
	for i := range req.Tasks {
		req.Tasks[i].Role = normalizeRole(req.Tasks[i].Role)
	}

	// Change directory (if specified by the request).
	if req.Dir != "" {
		if err := g.svc.SetWorkDir(req.Dir); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	start := req.ToStartRequest()
	if problems := g.svc.ValidateRun(start); len(problems) > 0 {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"error":    "请求不合法",
			"problems": problems,
		})
		return
	}

	id, err := g.svc.Start(start)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, http.StatusAccepted, map[string]any{
		"id":    id,
		"tasks": len(req.Tasks),
		"url":   "/runs/" + id,
	})
}

// planTasks lets the planner break down the goal.
//
// Delegates to CrewService.PlanTasks — the breakdown logic is maintained in
// one place, shared by the gateway and the UI (and future preview features).
func (g *Gateway) planTasks(ctx context.Context, req RunRequest) ([]RunTask, error) {
	return g.svc.PlanTasks(req.Goal)
}

// handleRunByID handles GET /runs/{id} and /runs/{id}/events.
func (g *Gateway) handleRunByID(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/runs/")
	if path == "" {
		writeError(w, http.StatusNotFound, "缺少运行 id")
		return
	}

	// /runs/{id}/events
	if strings.HasSuffix(path, "/events") {
		id := strings.TrimSuffix(path, "/events")
		g.streamEvents(w, r, id)
		return
	}

	// /runs/{id}/accept and /runs/{id}/discard
	if strings.HasSuffix(path, "/accept") {
		id := strings.TrimSuffix(path, "/accept")
		msg, err := g.svc.Accept(id)
		if err != nil {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": msg})
		return
	}
	if strings.HasSuffix(path, "/discard") {
		id := strings.TrimSuffix(path, "/discard")
		msg, err := g.svc.Discard(id)
		if err != nil {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": msg})
		return
	}

	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "只支持 GET")
		return
	}

	g.mu.Lock()
	svc := g.svc
	g.mu.Unlock()

	tree := svc.Snapshot(path)
	writeJSON(w, http.StatusOK, tree)
}

// handleCrewMCP is the local HTTP MCP service (Streamable HTTP) used by Crew
// sessions.
//
// Path: /crew-mcp/<run-id>/<node-id>
// Currently exposes ask_agent, post_board, and read_board so members can ask
// each other questions and share updates via the team board while executing
// tasks. The service only listens on 127.0.0.1 and shares the gateway's
// lifecycle.
func (g *Gateway) handleCrewMCP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "只支持 POST")
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/crew-mcp/")
	parts := strings.SplitN(rest, "/", 2)
	if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
		writeError(w, http.StatusNotFound, "缺少运行或节点 id")
		return
	}
	runID, nodeID := parts[0], parts[1]

	var req struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"jsonrpc": "2.0",
			"id":      nil,
			"error":   map[string]any{"code": -32700, "message": "invalid JSON: " + err.Error()},
		})
		return
	}
	// Notifications (no id) need no response body; notifications/initialized
	// takes this path.
	if len(req.ID) == 0 || string(req.ID) == "null" {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	writeResult := func(result any) {
		writeJSON(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result":  result,
		})
	}
	writeRPCError := func(code int, msg string) {
		writeJSON(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"error":   map[string]any{"code": code, "message": msg},
		})
	}

	switch req.Method {
	case "initialize":
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &params)
		version := strings.TrimSpace(params.ProtocolVersion)
		if version == "" {
			version = "2025-03-26"
		}
		writeResult(map[string]any{
			"protocolVersion": version,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "anser-crew", "version": "0.1.0"},
			"instructions":    "anser-crew 提供 ask_agent（向另一位成员提问）、post_board（把进展/发现/失败假设/阻塞/求助发到团队共享黑板，可选 to 指定接收成员）和 read_board（读取团队黑板最近消息）。跨成员协作优先用黑板共享信息，避免重复尝试。",
		})
	case "ping":
		writeResult(map[string]any{})
	case "tools/list":
		writeResult(map[string]any{
			"tools": []any{
				map[string]any{
					"name":        "ask_agent",
					"description": "Ask another member of this Crew a question and wait for their reply. Only use when you genuinely need information from that member.",
					"inputSchema": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"to": map[string]any{
								"type":        "string",
								"description": "Target member name or id",
							},
							"question": map[string]any{
								"type":        "string",
								"description": "The question to ask",
							},
						},
						"required": []string{"to", "question"},
					},
				},
				map[string]any{
					"name":        "post_board",
					"description": "Post a short update to the shared team board so other members can see progress, findings, failed hypotheses, blockers, or requests in real time.",
					"inputSchema": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"kind": map[string]any{
								"type":        "string",
								"enum":        []string{"progress", "finding", "failed_hypothesis", "blocker", "request", "update"},
								"description": "Message kind",
							},
							"text": map[string]any{
								"type":        "string",
								"description": "Concise message text",
							},
							"to": map[string]any{
								"type":        "string",
								"description": "Optional target member name or id",
							},
						},
						"required": []string{"text"},
					},
				},
				map[string]any{
					"name":        "read_board",
					"description": "Read recent messages from the shared team board.",
					"inputSchema": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"kind": map[string]any{
								"type":        "string",
								"description": "Optional filter: progress/finding/failed_hypothesis/blocker/request/update",
							},
							"limit": map[string]any{
								"type":        "integer",
								"description": "Max messages to return (default 20)",
							},
						},
					},
				},
			},
		})
	case "tools/call":
		var params struct {
			Name      string `json:"name"`
			Arguments struct {
				To       string `json:"to"`
				Question string `json:"question"`
				Kind     string `json:"kind"`
				Text     string `json:"text"`
				Limit    int    `json:"limit"`
				AfterID  string `json:"afterId"`
			} `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			writeRPCError(-32602, "invalid params: "+err.Error())
			return
		}
		switch params.Name {
		case "ask_agent":
			answer, err := g.svc.askCrewPeer(r.Context(), runID, nodeID, params.Arguments.To, params.Arguments.Question)
			if err != nil {
				writeResult(map[string]any{
					"content": []any{map[string]any{"type": "text", "text": "提问失败：" + err.Error()}},
					"isError": true,
				})
				return
			}
			writeResult(map[string]any{
				"content": []any{map[string]any{"type": "text", "text": answer}},
				"isError": false,
			})
		case "post_board":
			post, err := g.svc.postCrewBoardByNode(runID, nodeID, params.Arguments.Kind, params.Arguments.Text, params.Arguments.To)
			if err != nil {
				writeResult(map[string]any{
					"content": []any{map[string]any{"type": "text", "text": "发布黑板消息失败：" + err.Error()}},
					"isError": true,
				})
				return
			}
			writeResult(map[string]any{
				"content": []any{map[string]any{"type": "text", "text": "已发布到团队黑板：" + post.ID}},
				"isError": false,
			})
		case "read_board":
			limit := params.Arguments.Limit
			if limit <= 0 {
				limit = 20
			}
			posts, err := g.svc.readCrewBoardPostsAfter(runID, params.Arguments.Kind, params.Arguments.AfterID, limit)
			if err != nil {
				writeResult(map[string]any{
					"content": []any{map[string]any{"type": "text", "text": "读取黑板失败：" + err.Error()}},
					"isError": true,
				})
				return
			}
			if len(posts) == 0 {
				writeResult(map[string]any{
					"content": []any{map[string]any{"type": "text", "text": "（团队黑板暂无消息）"}},
					"isError": false,
				})
				return
			}
			var b strings.Builder
			for _, post := range posts {
				b.WriteString(post.ID + " " + CrewBoardPostLine(post) + "\n")
			}
			writeResult(map[string]any{
				"content": []any{map[string]any{"type": "text", "text": strings.TrimSpace(b.String())}},
				"isError": false,
			})
		default:
			writeRPCError(-32601, "unknown tool: "+params.Name)
		}
	default:
		writeRPCError(-32601, "method not found: "+req.Method)
	}
}

// streamEvents pushes run status via SSE.
//
// Why SSE instead of WebSocket: only server-to-client push is needed, and SSE
// is plain HTTP, viewable directly with curl, and needs no extra handshake
// protocol. Being curl-friendly is a real benefit for "watch a run from a
// script".
func (g *Gateway) streamEvents(w http.ResponseWriter, r *http.Request, id string) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "这个连接不支持流式输出")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	// Push status every 500ms.
	//
	// No event subscription because Snapshot is already a complete snapshot and
	// the push frequency is controlled here — a subscription model would push
	// too often when nodes change frequently.
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	var last string
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			tree := g.svc.Snapshot(id)
			body, err := json.Marshal(tree)
			if err != nil {
				continue
			}
			// Push only when content changes: resending an unchanged state would
			// make the client re-render needlessly.
			if string(body) == last {
				continue
			}
			last = string(body)

			if _, err := fmt.Fprintf(w, "data: %s\n\n", body); err != nil {
				return
			}
			flusher.Flush()

			// Terminal state: close after pushing so the client knows it need
			// not wait any longer.
			if tree.Status != "active" {
				return
			}
		}
	}
}

// writeJSON writes a JSON response.
func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// writeError writes an error response.
func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"error": msg})
}
