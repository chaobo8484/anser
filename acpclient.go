package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Agent Client Protocol (ACP) client.
//
// Why ACP instead of continuing with `opencode run --format json`:
//
//	The NDJSON approach is a one-shot process; every turn has to resend the full history
//	in the prompt, and `--auto` grants all permissions. ACP is a long-lived JSON-RPC session:
//	  - the session is held on the server, so context does not need resending each turn
//	  - permission requests can be approved one at a time (session/request_permission)
//	  - cancellation is the protocol-level session/cancel; no need to kill the process
//
// Wire format: **newline-delimited raw JSON**, not LSP-style Content-Length framing.
// This was confirmed empirically — sending Content-Length headers leaves the agent completely silent.
//
// Protocol version 1 (current stable).

// acpDefaultTimeout is the timeout for ordinary requests.
//
// session/prompt uses a longer timeout (it waits for the whole generation to finish);
// protocol handshake requests use this one.
const acpDefaultTimeout = 60 * time.Second

// acpMaxLineBytes is the limit for a single line of JSON.
//
// Prevents unbounded memory growth if an agent sends a huge chunk without newlines —
// a compliant agent does not send multi-MB single lines; exceeding this means something
// went wrong, and disconnecting is better than growing without bound.
const acpMaxLineBytes = 16 * 1024 * 1024

// acpClient is a single ACP session connection.
type acpClient struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser

	mu      sync.Mutex
	nextID  atomic.Int64
	pending map[int64]chan acpResponse

	// updates are subscribers to session/update. Keys are auto-incrementing ids.
	updates   map[int64]updateListener
	listeners atomic.Int64

	// sessionID is returned by session/new.
	sessionID string

	// handler handles agent-initiated requests (permissions, file reads/writes, terminals).
	handler acpHandler

	// procCancel ends the process. Called only by Close — it governs the
	// whole ACP session's lifetime, not a single turn.
	procCancel context.CancelFunc

	closed atomic.Bool
	done   chan struct{}
}

// acpResponse is a JSON-RPC response.
type acpResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *int64          `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *acpError       `json:"error,omitempty"`
}

type acpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func (e *acpError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("ACP 错误 %d", e.Code)
}

// acpHandler handles requests sent by the agent.
//
// These are agent → client: the agent needs to read files, run commands, or request authorization.
// Returning nil means "use default behavior"; returning raw means a result to send back to the agent.
type acpHandler interface {
	// RequestPermission handles a permission request and returns the chosen optionId.
	RequestPermission(ctx context.Context, req acpPermissionRequest) (string, error)
}

// acpClientOptions are the optional ACP capabilities enabled when connecting.
type acpClientOptions struct {
	// Subagents declares support for ACP native subagent child sessions (clientCapabilities.subagents).
	// Claude Code / Codex use this to represent Task / spawn_agent as separate child sessions rather
	// than ordinary tool calls; agents that do not support it ignore this capability declaration.
	Subagents bool
	// MCPServers is the list of MCP servers passed to session/new.
	MCPServers []any
}

// acpPermissionRequest is the parameter for session/request_permission.
type acpPermissionRequest struct {
	SessionID string          `json:"sessionId"`
	ToolCall  json.RawMessage `json:"toolCall"`
	Options   []acpPermOption `json:"options"`
}

// acpPermOption is a permission option.
type acpPermOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

// newACPClient starts an agent's ACP server and completes the initialize handshake.
//
// The agent parameter is an id from agentregistry.go (opencode / claudecode / codex).
// An empty string means the default. All three agents speak the same ACP protocol and differ
// only in command line, so sessions, streaming events, and permission requests all share this implementation.
//
// **Do not tie the process lifetime to the caller's ctx.**
//
// This was a pitfall found in practice: ACP sessions are long-lived, while the caller (ChatService.Send)
// calls defer cancel() every turn. If that ctx were passed to exec.CommandContext, the process would
// be killed as soon as the first turn ended, and the second turn's write would fail with
// "The pipe is being closed".
//
// So the process uses its own ctx, ended only by Close(). The passed-in ctx only bounds
// waiting during the handshake.
func newACPClient(ctx context.Context, workdir, agent string, handler acpHandler, opts ...acpClientOptions) (*acpClient, error) {
	spec := agentByID(agent)
	if spec == nil {
		spec = agentByID(defaultAgentID)
	}
	bin, args, ok := resolveAgentCommand(spec)
	if !ok {
		return nil, errAgentUnavailable(spec.name)
	}

	// Process lifetime is independent of any single turn.
	procCtx, procCancel := context.WithCancel(context.Background())

	cmd := exec.CommandContext(procCtx, bin, args...)
	cmd.Dir = workdir
	// Do not pop up a console window. This subprocess is long-lived (alive for the whole
	// conversation); without this, the user would see a black window hanging around —
	// worse than a brief flash.
	hideWindow(cmd)
	// PWD must be set alongside Dir. opencode determines the working directory from the
	// environment variable, not the process's real CWD — a pitfall already hit in the NDJSON approach.
	cmd.Env = append(os.Environ(), "PWD="+workdir, "OLDPWD="+workdir)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		procCancel()
		return nil, fmt.Errorf("stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		procCancel()
		return nil, fmt.Errorf("stdout: %w", err)
	}
	// Collect stderr separately: the real reason for a handshake failure is usually there.
	var stderrBuf strings.Builder
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		procCancel()
		return nil, fmt.Errorf("start: %w", err)
	}

	c := &acpClient{
		cmd:     cmd,
		stdin:   stdin,
		pending: make(map[int64]chan acpResponse),
		handler: handler,
		done:    make(chan struct{}),
		// procCancel is only for Close; not exposed externally.
		procCancel: procCancel,
	}

	go c.readLoop(stdout)

	// Handshake. An initialize failure means this opencode version does not support ACP,
	// or the protocol version is incompatible — both must be reported clearly.
	clientCapabilities := acpInitializeCapabilities(len(opts) > 0 && opts[0].Subagents)
	if _, err := c.call(ctx, "initialize", map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": clientCapabilities,
	}); err != nil {
		_ = cmd.Process.Kill()
		msg := strings.TrimSpace(stderrBuf.String())
		if msg != "" {
			return nil, fmt.Errorf("initialize 失败: %w（stderr: %s）", err, msg)
		}
		return nil, fmt.Errorf("initialize 失败: %w", err)
	}

	return c, nil
}

// readLoop reads the agent's output line by line.
//
// There is a recover layer here: dispatchUpdate calls upper-layer callbacks (history collection,
// event translation), and a panic in that code travels up the call stack to here.
// This goroutine is not on the HTTP/UI request chain, so nobody recovers for it —
// a single panic would exit the whole process, and the user would see the window vanish.
//
// The cost was observed in practice: historyCollector copied strings.Builder by value,
// panic reached when merging the second chunk, and clicking a history conversation took down the whole app.
// The root cause is fixed, but keep this "a parse failure must not kill the process" line of defense:
// a malformed update should at worst fail that turn, not take down the whole app.
func (c *acpClient) readLoop(r io.Reader) {
	defer close(c.done)

	reader := bufio.NewReaderSize(r, 64*1024)
	for {
		line, err := reader.ReadString('\n')
		if len(line) > acpMaxLineBytes {
			// Unbounded flood without newlines: a compliant agent will not do this;
			// disconnecting is better than blowing up memory.
			return
		}
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			c.handleLineSafely(trimmed)
		}
		if err != nil {
			// EOF or read error: connection ended. When readLoop exits, done closes,
			// all waiting requests wake up and report an error.
			return
		}
	}
}

// handleLineSafely wraps a recover so one bad message cannot kill the process.
//
// After recovering, continue reading the next line rather than exiting the loop: a failed
// update is usually specific to that message (changed field format, odd text), and later
// messages are still valuable — especially when loading history, where losing one message
// is far better than losing the entire history.
func (c *acpClient) handleLineSafely(line string) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("acp: 处理消息时 panic，已跳过这一条: %v", r)
		}
	}()
	c.handleLine(line)
}

// handleLine handles one line of JSON.
func (c *acpClient) handleLine(line string) {
	var msg acpResponse
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		// Skip non-JSON lines: agents occasionally mix logs into stdout.
		return
	}

	// Has id and no method = response; has method = request or notification.
	if msg.Method != "" {
		c.handleIncoming(msg)
		return
	}
	if msg.ID != nil {
		c.mu.Lock()
		ch, ok := c.pending[*msg.ID]
		if ok {
			delete(c.pending, *msg.ID)
		}
		c.mu.Unlock()
		if ok {
			// Non-blocking send: the caller may have already given up due to timeout,
			// and a channel buffer of 1 keeps readLoop from blocking.
			select {
			case ch <- msg:
			default:
			}
		}
	}
}

// acpInitializeCapabilities builds clientCapabilities for the initialize request.
func acpInitializeCapabilities(subagents bool) map[string]any {
	caps := map[string]any{
		// Declare support for form-based elicitation: opencode's question tool uses this to send
		// questions to the client and wait for user answers (the Build page has a matching form).
		"elicitation": map[string]any{"form": map[string]any{}},
	}
	if subagents {
		// ACP v1 native child sessions: when the client declares this, the adapter announces
		// subagents via subagent_update and pushes their work status over the child session.
		caps["subagents"] = map[string]any{}
	}
	return caps
}

// handleIncoming handles messages sent by the agent on its own initiative.
func (c *acpClient) handleIncoming(msg acpResponse) {
	// Notifications have no id; requests have an id.
	isRequest := msg.ID != nil

	switch msg.Method {
	case "session/update":
		// Session updates pushed by the agent: text, tool calls, usage.
		// This is the main information source in ACP.
		var params struct {
			SessionID string    `json:"sessionId"`
			Update    acpUpdate `json:"update"`
		}
		if err := json.Unmarshal(msg.Params, &params); err == nil {
			// The sessionId in the envelope decides whether this update belongs to the main session
			// or a child session; subagent_update's own update.sessionId is the announced child session id.
			params.Update.OwnerSessionID = params.SessionID
			c.dispatchUpdate(params.Update)
		}

	case "session/request_permission":
		var req acpPermissionRequest
		_ = json.Unmarshal(msg.Params, &req)
		if !isRequest {
			break
		}
		id := *msg.ID
		// Handle asynchronously: Crew approvals wait indefinitely for the user to click approve/reject;
		// blocking readLoop would stop this turn's session/update and other responses from arriving.
		go func() {
			var chosen string
			if c.handler != nil {
				chosen, _ = c.handler.RequestPermission(context.Background(), req)
			}
			if chosen == "" {
				// No handler or nothing chosen: fall back to rejecting rather than pretending to approve.
				// Silent approval is a dangerous default.
				chosen = "reject_once"
			}
			c.respond(id, map[string]any{"optionId": chosen}, nil)
		}()

	case "elicitation/create":
		// The agent asks the user a question (opencode's question tool). Must handle asynchronously:
		// blocking readLoop would also block this turn's other session/update messages. After the user
		// answers, the goroutine sends the JSON-RPC response.
		var req acpElicitationRequest
		_ = json.Unmarshal(msg.Params, &req)
		if !isRequest {
			break
		}
		id := *msg.ID
		handler, ok := c.handler.(acpElicitationHandler)
		if !ok {
			// Callers that do not implement a question UI (e.g. Crew auto-approver): clearly report
			// unsupported so the agent can follow its fallback strategy instead of hanging.
			c.respond(id, nil, &acpError{
				Code:    -32601,
				Message: "客户端不支持 elicitation/create",
			})
			break
		}
		go func() {
			resp, err := handler.RequestElicitation(context.Background(), req)
			if err != nil {
				resp = acpElicitationResponse{Action: "cancel"}
			}
			switch resp.Action {
			case "accept", "decline", "cancel":
			default:
				resp.Action = "cancel"
			}
			result := map[string]any{"action": resp.Action}
			if resp.Action == "accept" && resp.Content != nil {
				result["content"] = resp.Content
			}
			c.respond(id, result, nil)
		}()

	default:
		// Other agent → client requests (fs/*, terminal/*) are not implemented;
		// return "method not found" per JSON-RPC so the agent can degrade on its own.
		//
		// Why not silently ignore: the agent would wait forever for a response and appear stuck.
		if isRequest {
			c.respond(*msg.ID, nil, &acpError{
				Code:    -32601,
				Message: "客户端不支持 " + msg.Method,
			})
		}
	}
}

// respond sends a response.
func (c *acpClient) respond(id int64, result any, errObj *acpError) {
	msg := map[string]any{"jsonrpc": "2.0", "id": id}
	if errObj != nil {
		msg["error"] = errObj
	} else {
		msg["result"] = result
	}
	_ = c.write(msg)
}

// call sends a request and waits for the response.
//
// A timeout is required: under some conditions an agent neither responds nor errors
// (observed: when the default model is unavailable, session/prompt hangs forever).
// Without a timeout the caller would wait indefinitely.
func (c *acpClient) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	return c.callWithTimeout(ctx, method, params, acpDefaultTimeout)
}

func (c *acpClient) callWithTimeout(ctx context.Context, method string, params any, timeout time.Duration) (json.RawMessage, error) {
	id := c.nextID.Add(1)
	ch := make(chan acpResponse, 1)

	c.mu.Lock()
	c.pending[id] = ch
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()

	if err := c.write(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	}); err != nil {
		return nil, err
	}

	// Even with a timeout, also respect ctx cancellation; whichever signal arrives first wins.
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, fmt.Errorf("%s 超时（%s）", method, timeout)
	case <-c.done:
		return nil, fmt.Errorf("连接已关闭")
	case resp := <-ch:
		if resp.Error != nil {
			return nil, resp.Error
		}
		return resp.Result, nil
	}
}

// notify sends a notification (no id, does not wait for a response).
func (c *acpClient) notify(method string, params any) error {
	return c.write(map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	})
}

// write writes one line of JSON.
func (c *acpClient) write(v any) error {
	if c.closed.Load() {
		return fmt.Errorf("连接已关闭")
	}
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// Newline-delimited — not Content-Length framing.
	_, err = c.stdin.Write(append(body, '\n'))
	return err
}

// Close closes the connection.
//
// Must wait until the process actually exits before returning: opencode keeps open file
// handles in the working directory, and returning early would make callers (e.g. t.TempDir
// cleanup) hit "file in use".
func (c *acpClient) Close() error {
	if c == nil {
		return nil
	}
	if c.closed.Swap(true) {
		return nil
	}

	// Zero-value client (no real connection ever created): return immediately.
	if c.cmd == nil {
		return nil
	}

	// Close stdin first: the normal exit path; the agent sees EOF and cleans up on its own.
	if c.stdin != nil {
		_ = c.stdin.Close()
	}

	if c.cmd.Process == nil {
		return nil
	}

	// Give it a little time to exit on its own, then kill on timeout.
	//
	// Why not Kill right away: opencode may not have time to flush to disk when killed,
	// leaving partial session state. Ask nicely first.
	waited := make(chan struct{})
	go func() {
		_ = c.cmd.Wait()
		close(waited)
	}()

	select {
	case <-waited:
		return nil
	case <-time.After(2 * time.Second):
	}

	_ = c.cmd.Process.Kill()
	// After Kill, wait again to ensure handles are really released.
	select {
	case <-waited:
	case <-time.After(2 * time.Second):
	}

	// Release the process ctx to avoid leaks.
	if c.procCancel != nil {
		c.procCancel()
	}
	return nil
}
