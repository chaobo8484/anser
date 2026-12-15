package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// HTTP 网关：让 crew 能从终端、编辑器、脚本里被发起。
//
// 为什么需要它：界面只是一个观察者。真正用起来的时候，触发点
// 往往是别的地方 —— 一个 CI 步骤、一个编辑器快捷键、一条 shell
// 命令。把这些都做成按钮会把界面变成一堆入口。
//
// 三个端点，够用即可：
//
//	POST /runs          发起一次运行（给了 tasks 就直接跑，没给就让 planner 拆）
//	GET  /runs/{id}     查状态
//	GET  /runs/{id}/events   SSE 实时推送
//
// 不做鉴权：它只监听 127.0.0.1。跨机器访问需要显式配置，
// 而那时鉴权才成为真问题。

// Gateway 是一个本地 HTTP 服务。
type Gateway struct {
	svc  *CrewService
	addr string
	srv  *http.Server

	mu   sync.Mutex
	ln   net.Listener
	port int
}

// NewGateway 创建网关。addr 形如 "127.0.0.1:0"，端口 0 表示随机。
//
// 用随机端口而不是固定端口：固定端口会和用户机器上别的服务撞，
// 而撞了之后的报错（address already in use）对用户毫无意义。
func NewGateway(svc *CrewService, addr string) *Gateway {
	return &Gateway{svc: svc, addr: addr}
}

// Start 启动监听并返回实际地址。
func (g *Gateway) Start() (string, error) {
	mux := http.NewServeMux()
	mux.HandleFunc("/runs", g.handleRuns)
	mux.HandleFunc("/runs/", g.handleRunByID)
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
		// 超时要有，但 SSE 会长时间挂着 —— 所以 ReadHeader 短、
		// Write 不设上限（由连接自己断）。
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		_ = g.srv.Serve(ln)
	}()

	return g.URL(), nil
}

// URL 返回网关的基地址。
func (g *Gateway) URL() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.port == 0 {
		return ""
	}
	return fmt.Sprintf("http://127.0.0.1:%d", g.port)
}

// Stop 关闭网关。
func (g *Gateway) Stop() error {
	if g.srv == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return g.srv.Shutdown(ctx)
}

// handleHealth 供调用方确认网关活着。
func (g *Gateway) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleRuns 处理 POST /runs。
func (g *Gateway) handleRuns(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "只支持 POST")
		return
	}

	var req RunRequest
	// 限制请求体大小：一个任务列表不该有几十兆。
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "请求体不是合法 JSON: "+err.Error())
		return
	}

	if strings.TrimSpace(req.Goal) == "" {
		writeError(w, http.StatusBadRequest, "goal 不能为空")
		return
	}

	// 给了 tasks 就用给的，没给就让 planner 拆。
	//
	// 两条路径的差别只在「图从哪来」，之后完全一样 ——
	// 所以拆解放在这里，而不是让执行器知道有两种输入。
	if len(req.Tasks) == 0 {
		tasks, err := g.planTasks(r.Context(), req)
		if err != nil {
			writeError(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		req.Tasks = tasks
	}

	// 归一化角色：调用方写 "coder" 这类近义词是自然的，
	// 不该让整次运行失败。
	for i := range req.Tasks {
		req.Tasks[i].Role = normalizeRole(req.Tasks[i].Role)
	}

	// 换目录（如果请求指定了）。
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

// planTasks 让 planner 拆解目标。
func (g *Gateway) planTasks(ctx context.Context, req RunRequest) ([]RunTask, error) {
	if g.svc.adapter == nil {
		return nil, fmt.Errorf("没有可用的 adapter，无法拆解任务；请直接提供 tasks")
	}

	model := req.Model
	if model == "" {
		model = g.svc.modelForRole("planner")
	}

	// 在一个临时目录里跑 planner：它只产出 JSON，不该碰用户的项目。
	tmp, err := os.MkdirTemp("", "anser-plan-")
	if err != nil {
		return nil, fmt.Errorf("创建规划目录失败: %w", err)
	}
	defer os.RemoveAll(tmp)

	resolver := &AdapterResolver{Adapter: g.svc.adapter, Model: model}
	text, err := resolver.Resolve(tmp, nil, planPrompt(req.Goal))
	if err != nil {
		return nil, fmt.Errorf("规划失败: %w", err)
	}

	tasks, err := ParsePlan(text)
	if err != nil {
		return nil, fmt.Errorf("规划输出无法解析: %w", err)
	}
	return tasks, nil
}

// handleRunByID 处理 GET /runs/{id} 和 /runs/{id}/events。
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

	// /runs/{id}/accept 与 /runs/{id}/discard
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

// streamEvents 用 SSE 推送运行状态。
//
// 为什么是 SSE 而不是 WebSocket：这里只需要服务端单向推，
// 而 SSE 是普通 HTTP、能用 curl 直接看、不需要额外的握手协议。
// 对「脚本里盯着一次运行」这个场景，curl 可用是很实际的好处。
func (g *Gateway) streamEvents(w http.ResponseWriter, r *http.Request, id string) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "这个连接不支持流式输出")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	// 每 500ms 推一次状态。
	//
	// 不用事件订阅是因为 Snapshot 已经是完整快照，而推送频率
	// 由这里控制 —— 订阅模式在节点频繁变化时会推得过密。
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
			// 只在内容变化时推：状态没变时重复推会让客户端
			// 做无谓的重渲染。
			if string(body) == last {
				continue
			}
			last = string(body)

			if _, err := fmt.Fprintf(w, "data: %s\n\n", body); err != nil {
				return
			}
			flusher.Flush()

			// 终态：推完就断开，让客户端知道不用再等。
			if tree.Status != "active" {
				return
			}
		}
	}
}

// writeJSON 输出 JSON 响应。
func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// writeError 输出一个错误响应。
func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"error": msg})
}
