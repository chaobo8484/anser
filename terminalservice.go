package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aymanbagabas/go-pty"
)

const (
	// TerminalDataEvent carries base64 terminal output chunks.
	TerminalDataEvent = "anser:terminal:data"
	// TerminalExitEvent is emitted when the shell process exits.
	TerminalExitEvent = "anser:terminal:exit"
	// TerminalAgentEvent is emitted when the detected agent in a terminal changes.
	TerminalAgentEvent = "anser:terminal:agent"
	// TerminalTitleEvent is emitted when the terminal window title (OSC 0/2) changes.
	TerminalTitleEvent = "anser:terminal:title"

	terminalHistoryLimit = 256 * 1024
)

// Terminal theme queries/reports (DEC color-scheme reporting: CSI ? 996 n and
// private mode 2031). xterm.js does not implement them and ConPTY strips OSC
// color queries, so the backend answers them directly with the dark palette.
var (
	terminalThemeTriggers = [][]byte{
		[]byte("\x1b[?996n"),
		[]byte("\x1b[?2031h"),
	}
	terminalThemeReply = []byte(
		"\x1b[?997;2n" +
			"\x1b]10;rgb:d7d7/dddd/e5e5\x1b\\" +
			"\x1b]11;rgb:0b0b/0d0d/1111\x1b\\" +
			"\x1b]12;rgb:e6e6/eded/f5f5\x1b\\",
	)
)

// TerminalService owns in-process PTY terminals rendered by xterm.js on the
// canvas. Each terminal runs a real ConPTY/pty shell and streams output as
// Wails events, avoiding any polling or external multiplexer dependency.
type TerminalService struct {
	mu         sync.Mutex
	sessions   map[string]*terminalSession
	counter    atomic.Uint64
	historyDir string
}

// terminalPersistMeta is stored next to each terminal history log so a session
// can be recreated with the same id/cwd after the app restarts.
type terminalPersistMeta struct {
	ID    string `json:"id"`
	Shell string `json:"shell,omitempty"`
	Cwd   string `json:"cwd,omitempty"`
	Cols  int    `json:"cols,omitempty"`
	Rows  int    `json:"rows,omitempty"`
	Total uint64 `json:"total,omitempty"`
}

type terminalSession struct {
	info         TerminalSession
	pty          pty.Pty
	cmd          *pty.Cmd
	shellPID     int
	wmu          sync.Mutex
	mu           sync.Mutex
	persistMu    sync.Mutex
	buffer       []byte
	scanTail     []byte
	total        uint64
	dirty        bool
	closed       bool
	exited       bool
	exitCode     int
	agent        string
	pendingAgent string
	pendingAt    time.Time
	title        string
	titleTail    []byte
	inputLine    string
	inputEsc     int
	historyDir   string
	done         chan struct{}
	doneOnce     sync.Once
}

// TerminalSession is the frontend-facing terminal metadata / replay snapshot.
type TerminalSession struct {
	ID           string `json:"id"`
	Shell        string `json:"shell,omitempty"`
	Cwd          string `json:"cwd,omitempty"`
	Cols         int    `json:"cols,omitempty"`
	Rows         int    `json:"rows,omitempty"`
	History      string `json:"history,omitempty"`
	HistoryStart uint64 `json:"historyStart,omitempty"`
	Seq          uint64 `json:"seq,omitempty"`
	Exited       bool   `json:"exited,omitempty"`
	ExitCode     int    `json:"exitCode,omitempty"`
	// Agent is the detected coding agent running in the foreground (opencode,
	// claudecode, codex, ...), empty when the shell prompt is idle.
	Agent string `json:"agent,omitempty"`
	// Title is the latest terminal window title reported via OSC 0/2 (for
	// example opencode sets "OC | <session title>").
	Title string `json:"title,omitempty"`
}

type TerminalAgentPayload struct {
	ID    string `json:"id"`
	Agent string `json:"agent"`
}

type TerminalTitlePayload struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

type TerminalDataPayload struct {
	ID   string `json:"id"`
	Data string `json:"data"`
	Seq  uint64 `json:"seq"`
}

type TerminalExitPayload struct {
	ID   string `json:"id"`
	Code int    `json:"code"`
}

func NewTerminalService() *TerminalService {
	return &TerminalService{
		sessions:   make(map[string]*terminalSession),
		historyDir: terminalHistoryDir(),
	}
}

func terminalHistoryDir() string {
	if runningUnderTest() {
		return ""
	}
	return filepath.Join(configDir(), "terminal-history")
}

func validTerminalHistoryID(id string) bool {
	if id == "" || len(id) > 96 {
		return false
	}
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func terminalPersistPaths(historyDir, id string) (metaPath, logPath string) {
	base := filepath.Join(historyDir, id)
	return base + ".meta.json", base + ".log"
}

func loadTerminalPersistMeta(historyDir, id string) (terminalPersistMeta, bool) {
	var meta terminalPersistMeta
	if historyDir == "" || !validTerminalHistoryID(id) {
		return meta, false
	}
	metaPath, _ := terminalPersistPaths(historyDir, id)
	data, err := os.ReadFile(metaPath)
	if err != nil {
		return meta, false
	}
	if err := json.Unmarshal(data, &meta); err != nil {
		return meta, false
	}
	if meta.ID == "" {
		meta.ID = id
	}
	return meta, true
}

// sanitizeRestoredTerminalHistory makes persisted output from full-screen TUI
// apps (for example opencode running in the alternate screen) replay into the
// normal scrollback instead of leaving the restored xterm stuck in alt-screen
// mode before the new shell prompt arrives.
func sanitizeRestoredTerminalHistory(buf []byte) []byte {
	altSequences := [][]byte{
		[]byte("\x1b[?1049h"), []byte("\x1b[?1049l"),
		[]byte("\x1b[?1047h"), []byte("\x1b[?1047l"),
		[]byte("\x1b[?47h"), []byte("\x1b[?47l"),
	}
	hadAlt := false
	out := buf
	for _, seq := range altSequences {
		if bytes.Contains(out, seq) {
			hadAlt = true
			out = bytes.ReplaceAll(out, seq, nil)
		}
	}
	if !hadAlt {
		return out
	}
	suffix := []byte("\x1b[0m\x1b[?25h\r\n")
	res := make([]byte, 0, len(out)+len(suffix))
	res = append(res, out...)
	res = append(res, suffix...)
	if len(res) > terminalHistoryLimit {
		res = res[len(res)-terminalHistoryLimit:]
	}
	return res
}

func loadTerminalPersistBuffer(historyDir, id string) []byte {
	if historyDir == "" || !validTerminalHistoryID(id) {
		return nil
	}
	_, logPath := terminalPersistPaths(historyDir, id)
	data, err := os.ReadFile(logPath)
	if err != nil || len(data) == 0 {
		return nil
	}
	if len(data) > terminalHistoryLimit {
		data = data[len(data)-terminalHistoryLimit:]
	}
	return sanitizeRestoredTerminalHistory(data)
}

func (t *terminalSession) markDirty() {
	t.mu.Lock()
	t.dirty = true
	t.mu.Unlock()
}

func (t *terminalSession) takeDirty() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.dirty {
		return false
	}
	t.dirty = false
	return true
}

func (t *terminalSession) stopPersist() {
	if t.done == nil {
		return
	}
	t.doneOnce.Do(func() { close(t.done) })
}

// persistNow atomically writes the bounded scrollback buffer plus session
// metadata so the terminal can be restored after the app exits.
func (t *terminalSession) persistNow() {
	if t.historyDir == "" {
		return
	}
	t.persistMu.Lock()
	defer t.persistMu.Unlock()
	t.mu.Lock()
	buf := append([]byte(nil), t.buffer...)
	info := t.info
	total := t.total
	t.dirty = false
	t.mu.Unlock()
	if info.ID == "" || !validTerminalHistoryID(info.ID) {
		return
	}
	if len(buf) > terminalHistoryLimit {
		buf = buf[len(buf)-terminalHistoryLimit:]
	}
	if total < uint64(len(buf)) {
		total = uint64(len(buf))
	}
	if err := os.MkdirAll(t.historyDir, 0o755); err != nil {
		return
	}
	metaPath, logPath := terminalPersistPaths(t.historyDir, info.ID)
	_ = atomicWriteFile(logPath, buf, 0o600)
	_ = atomicWriteJSON(metaPath, terminalPersistMeta{
		ID:    info.ID,
		Shell: info.Shell,
		Cwd:   info.Cwd,
		Cols:  info.Cols,
		Rows:  info.Rows,
		Total: total,
	}, 0o600)
}

func (t *terminalSession) persistLoop() {
	if t.historyDir == "" {
		return
	}
	ticker := time.NewTicker(1500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-t.done:
			t.persistNow()
			return
		case <-ticker.C:
			if t.takeDirty() {
				t.persistNow()
			}
		}
	}
}

func emitTerminalEvent(name string, data any) {
	if appRef != nil {
		appRef.Event.Emit(name, data)
	}
}

func terminalShell() (string, []string) {
	if runtime.GOOS == "windows" {
		for _, name := range []string{"pwsh.exe", "powershell.exe"} {
			if p, err := exec.LookPath(name); err == nil {
				return p, []string{"-NoLogo"}
			}
		}
		if comspec := strings.TrimSpace(os.Getenv("COMSPEC")); comspec != "" {
			return comspec, nil
		}
		return "cmd.exe", nil
	}
	shell := strings.TrimSpace(os.Getenv("SHELL"))
	if shell == "" {
		shell = "/bin/bash"
	}
	return shell, []string{"-l"}
}

// withEnvOverrides replaces existing keys in the inherited environment instead
// of appending duplicate definitions (Windows environment keys are
// case-insensitive, so compare upper-cased names).
func withEnvOverrides(base []string, overrides map[string]string) []string {
	normalized := make(map[string]string, len(overrides))
	for key, value := range overrides {
		normalized[strings.ToUpper(key)] = key + "=" + value
	}
	out := make([]string, 0, len(base)+len(overrides))
	for _, item := range base {
		idx := strings.IndexByte(item, '=')
		if idx > 0 {
			if _, replaced := normalized[strings.ToUpper(item[:idx])]; replaced {
				continue
			}
		}
		out = append(out, item)
	}
	for _, entry := range normalized {
		out = append(out, entry)
	}
	return out
}

// opencodeDarkThemeConfig returns an opencode CLI config content value that
// forces the dark theme. opencode v2 resolves its light/dark variant from a
// palette query over stdin, but Windows ConPTY consumes OSC 10/11 replies, so
// it falls back to light in ConPTY-backed terminals. Preserve any existing
// inline config from the user and only pin theme.mode.
func opencodeDarkThemeConfig(existing string) string {
	existing = strings.TrimSpace(existing)
	if existing == "" {
		return `{"theme":{"mode":"dark"}}`
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(existing), &doc); err != nil || doc == nil {
		return existing
	}
	theme, ok := doc["theme"].(map[string]any)
	if !ok {
		theme = map[string]any{}
	}
	theme["mode"] = "dark"
	doc["theme"] = theme
	encoded, err := json.Marshal(doc)
	if err != nil {
		return existing
	}
	return string(encoded)
}

func terminalCwd(cwd string) string {
	cwd = strings.TrimSpace(cwd)
	if cwd != "" {
		if info, err := os.Stat(cwd); err == nil && info.IsDir() {
			return cwd
		}
	}
	if dir, err := os.Getwd(); err == nil {
		if info, statErr := os.Stat(dir); statErr == nil && info.IsDir() {
			return dir
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		return home
	}
	return ""
}

func normalizeTerminalSize(cols, rows int) (int, int) {
	if cols < 20 {
		cols = 80
	}
	if rows < 5 {
		rows = 24
	}
	if cols > 500 {
		cols = 500
	}
	if rows > 300 {
		rows = 300
	}
	return cols, rows
}

// Create starts a new PTY shell session.
func (s *TerminalService) Create(cwd string, cols int, rows int) (TerminalSession, error) {
	n := s.counter.Add(1)
	id := fmt.Sprintf("term_%d_%d", time.Now().UnixMilli(), n)
	session, err := s.startSession(id, cwd, cols, rows, nil, 0)
	if err != nil {
		return TerminalSession{}, err
	}
	return session.info, nil
}

// startSession launches a shell and wires up event replay/history persistence.
// When seed is non-empty the buffer/total continue from a previous process so
// xterm shows the old scrollback before the new shell prompt.
func (s *TerminalService) startSession(
	id string,
	cwd string,
	cols int,
	rows int,
	seed []byte,
	restoredTotal uint64,
) (*terminalSession, error) {
	cols, rows = normalizeTerminalSize(cols, rows)
	shell, args := terminalShell()
	dir := terminalCwd(cwd)
	p, err := pty.New()
	if err != nil {
		return nil, fmt.Errorf("创建终端失败: %w", err)
	}
	cmd := p.Command(shell, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = withEnvOverrides(os.Environ(), map[string]string{
		"TERM":                        "xterm-256color",
		"COLORTERM":                   "truecolor",
		"TERM_PROGRAM":                "Anser",
		"COLORFGBG":                   "15;0",
		"OPENCODE_CLI_CONFIG_CONTENT": opencodeDarkThemeConfig(os.Getenv("OPENCODE_CLI_CONFIG_CONTENT")),
	})
	_ = p.Resize(cols, rows)
	if err := cmd.Start(); err != nil {
		_ = p.Close()
		return nil, fmt.Errorf("启动终端失败: %w", err)
	}
	_ = p.Resize(cols, rows)

	buffer := append([]byte(nil), seed...)
	if len(buffer) > terminalHistoryLimit {
		buffer = buffer[len(buffer)-terminalHistoryLimit:]
	}
	total := restoredTotal
	if total < uint64(len(buffer)) {
		total = uint64(len(buffer))
	}
	session := &terminalSession{
		info: TerminalSession{
			ID:    id,
			Shell: filepath.Base(shell),
			Cwd:   dir,
			Cols:  cols,
			Rows:  rows,
		},
		pty:        p,
		cmd:        cmd,
		buffer:     buffer,
		total:      total,
		historyDir: s.historyDir,
		done:       make(chan struct{}),
	}
	if cmd.Process != nil {
		session.shellPID = cmd.Process.Pid
	}
	s.mu.Lock()
	if s.sessions == nil {
		s.sessions = make(map[string]*terminalSession)
	}
	s.sessions[id] = session
	s.mu.Unlock()

	go session.run()
	go session.persistLoop()
	session.persistNow()
	return session, nil
}

// restorePersistedSession recreates a previous terminal session from disk using
// the same id, cwd and scrollback. This lets canvas terminals survive an app
// restart instead of opening as a blank shell.
func (s *TerminalService) restorePersistedSession(id string) (*terminalSession, error) {
	meta, ok := loadTerminalPersistMeta(s.historyDir, id)
	if !ok {
		return nil, fmt.Errorf("终端会话不存在")
	}
	seed := loadTerminalPersistBuffer(s.historyDir, id)
	session, err := s.startSession(id, meta.Cwd, meta.Cols, meta.Rows, seed, meta.Total)
	if err != nil {
		return nil, err
	}
	return session, nil
}

// Attach returns the session metadata plus buffered history for xterm replay.
func (s *TerminalService) Attach(id string) (TerminalSession, error) {
	id = strings.TrimSpace(id)
	s.mu.Lock()
	session := s.sessions[id]
	s.mu.Unlock()
	if session == nil {
		restored, err := s.restorePersistedSession(id)
		if err != nil {
			return TerminalSession{}, err
		}
		s.mu.Lock()
		if existing := s.sessions[id]; existing != nil && existing != restored {
			session = existing
			s.mu.Unlock()
			restored.shutdown()
		} else {
			session = restored
			s.mu.Unlock()
		}
	}
	session.mu.Lock()
	defer session.mu.Unlock()
	info := session.info
	info.Exited = session.exited
	info.ExitCode = session.exitCode
	info.History = base64.StdEncoding.EncodeToString(session.buffer)
	info.HistoryStart = session.total - uint64(len(session.buffer))
	info.Seq = session.total
	info.Agent = session.agent
	info.Title = session.title
	return info, nil
}

// Write forwards raw xterm input bytes (keystrokes, escape sequences, paste)
// directly to the PTY.
func (s *TerminalService) Write(id string, data string) error {
	id = strings.TrimSpace(id)
	s.mu.Lock()
	session := s.sessions[id]
	s.mu.Unlock()
	if session == nil {
		return fmt.Errorf("终端会话不存在")
	}
	if data == "" {
		return nil
	}
	session.wmu.Lock()
	defer session.wmu.Unlock()
	session.mu.Lock()
	closed := session.closed
	exited := session.exited
	session.mu.Unlock()
	if closed || exited {
		return fmt.Errorf("终端已退出")
	}
	_, err := session.pty.Write([]byte(data))
	if err == nil {
		session.observeInput(data)
	}
	return err
}

// Resize updates the PTY window size from xterm's fitted cols/rows.
func (s *TerminalService) Resize(id string, cols int, rows int) error {
	id = strings.TrimSpace(id)
	if cols < 2 || rows < 1 {
		return nil
	}
	s.mu.Lock()
	session := s.sessions[id]
	s.mu.Unlock()
	if session == nil {
		return fmt.Errorf("终端会话不存在")
	}
	session.mu.Lock()
	if session.closed || session.exited {
		session.mu.Unlock()
		return nil
	}
	session.info.Cols = cols
	session.info.Rows = rows
	session.mu.Unlock()
	return session.pty.Resize(cols, rows)
}

// Close kills the shell process and removes the session.
func (s *TerminalService) Close(id string) error {
	id = strings.TrimSpace(id)
	s.mu.Lock()
	session := s.sessions[id]
	delete(s.sessions, id)
	s.mu.Unlock()
	if session == nil {
		return nil
	}
	session.shutdown()
	return nil
}

// CloseAll terminates every terminal session (called when the app exits).
func (s *TerminalService) CloseAll() {
	s.mu.Lock()
	sessions := s.sessions
	s.sessions = make(map[string]*terminalSession)
	s.mu.Unlock()
	for _, session := range sessions {
		session.shutdown()
	}
}

func (t *terminalSession) shutdown() {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.closed = true
	t.mu.Unlock()
	t.stopPersist()
	t.persistNow()
	if t.cmd != nil && t.cmd.Process != nil {
		_ = t.cmd.Process.Kill()
	}
	_ = t.pty.Close()
}

func (t *terminalSession) appendOutput(chunk []byte) uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	start := t.total
	t.total += uint64(len(chunk))
	t.buffer = append(t.buffer, chunk...)
	t.dirty = true
	if len(t.buffer) > terminalHistoryLimit {
		trim := len(t.buffer) - terminalHistoryLimit
		t.buffer = append([]byte(nil), t.buffer[trim:]...)
	}
	return start
}

func resetTimer(timer *time.Timer, d time.Duration) {
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	timer.Reset(d)
}

// maybeAnswerThemeQuery scans PTY output for color-scheme queries/mode
// enables and replies on the PTY input with the dark palette used by xterm.
func (t *terminalSession) maybeAnswerThemeQuery(chunk []byte) {
	if len(chunk) == 0 {
		return
	}
	data := make([]byte, 0, len(t.scanTail)+len(chunk))
	data = append(data, t.scanTail...)
	data = append(data, chunk...)
	matched := false
	for {
		best := -1
		bestLen := 0
		for _, trigger := range terminalThemeTriggers {
			idx := bytes.Index(data, trigger)
			if idx >= 0 && (best < 0 || idx < best) {
				best = idx
				bestLen = len(trigger)
			}
		}
		if best < 0 {
			break
		}
		matched = true
		data = data[best+bestLen:]
	}
	keep := 0
	for _, trigger := range terminalThemeTriggers {
		if len(trigger)-1 > keep {
			keep = len(trigger) - 1
		}
	}
	if len(data) > keep {
		data = data[len(data)-keep:]
	}
	t.scanTail = append(t.scanTail[:0], data...)
	if !matched {
		return
	}
	t.wmu.Lock()
	_, _ = t.pty.Write(terminalThemeReply)
	t.wmu.Unlock()
}

func (t *terminalSession) watchAgent(stop <-chan struct{}) {
	t.updateAgent()
	ticker := time.NewTicker(600 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			t.updateAgent()
		}
	}
}

func (t *terminalSession) updateAgent() {
	detected, hasChild := detectTerminalAgentProcesses(t.shellPID)
	t.mu.Lock()
	if t.closed || t.exited {
		t.mu.Unlock()
		return
	}
	next := t.agent
	if detected != "" {
		t.pendingAgent = ""
		next = detected
	} else if t.pendingAgent != "" {
		if hasChild || time.Since(t.pendingAt) < 1500*time.Millisecond {
			next = t.pendingAgent
		} else {
			t.pendingAgent = ""
			next = ""
		}
	} else {
		next = ""
	}
	if next == t.agent {
		t.mu.Unlock()
		return
	}
	t.agent = next
	clearTitle := next == "" && t.title != ""
	if clearTitle {
		t.title = ""
	}
	id := t.info.ID
	t.mu.Unlock()
	emitTerminalEvent(TerminalAgentEvent, TerminalAgentPayload{ID: id, Agent: next})
	if clearTitle {
		emitTerminalEvent(TerminalTitleEvent, TerminalTitlePayload{ID: id, Title: ""})
	}
}

func cleanTerminalTitle(raw string) string {
	raw = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, raw)
	raw = strings.TrimSpace(raw)
	if runes := []rune(raw); len(runes) > 300 {
		raw = string(runes[:300])
	}
	return raw
}

func (t *terminalSession) setTerminalTitle(title string) {
	t.mu.Lock()
	if t.closed || t.exited || t.title == title {
		t.mu.Unlock()
		return
	}
	t.title = title
	id := t.info.ID
	t.mu.Unlock()
	emitTerminalEvent(TerminalTitleEvent, TerminalTitlePayload{ID: id, Title: title})
}

// scanTerminalTitle extracts OSC 0/2 window titles from PTY output chunks.
// Called only from the single output reader goroutine.
func (t *terminalSession) scanTerminalTitle(chunk []byte) {
	if len(chunk) == 0 {
		return
	}
	data := make([]byte, 0, len(t.titleTail)+len(chunk))
	data = append(data, t.titleTail...)
	data = append(data, chunk...)
	oscStart := []byte("\x1b]")
	for {
		idx := bytes.Index(data, oscStart)
		if idx < 0 {
			if len(data) > 0 && data[len(data)-1] == 0x1b {
				t.titleTail = append(t.titleTail[:0], 0x1b)
			} else {
				t.titleTail = t.titleTail[:0]
			}
			return
		}
		if idx > 0 {
			data = data[idx:]
		}
		end, endLen := -1, 0
		for i := 2; i < len(data); i++ {
			if data[i] == 0x07 {
				end, endLen = i, 1
				break
			}
			if data[i] == 0x1b && i+1 < len(data) && data[i+1] == '\\' {
				end, endLen = i, 2
				break
			}
		}
		if end < 0 {
			if len(data) > 4096 {
				data = data[len(data)-4096:]
			}
			t.titleTail = append(t.titleTail[:0], data...)
			return
		}
		payload := data[2:end]
		if len(payload) >= 2 && (payload[0] == '0' || payload[0] == '2') && payload[1] == ';' {
			t.setTerminalTitle(cleanTerminalTitle(string(payload[2:])))
		}
		data = data[end+endLen:]
	}
}

func (t *terminalSession) handleCommandLine(line string) {
	agent := terminalAgentCommandID(line)
	if agent == "" {
		return
	}
	t.updateAgent()
	t.mu.Lock()
	if t.closed || t.exited || t.agent != "" || t.pendingAgent != "" {
		t.mu.Unlock()
		return
	}
	t.pendingAgent = agent
	t.pendingAt = time.Now()
	t.mu.Unlock()
	go t.updateAgent()
}

func (t *terminalSession) observeInput(data string) {
	t.mu.Lock()
	for _, r := range data {
		if t.inputEsc == 1 {
			if r == '[' || r == 'O' {
				t.inputEsc = 2
			} else {
				t.inputEsc = 0
			}
			continue
		}
		if t.inputEsc == 2 {
			if r >= 0x40 && r <= 0x7e {
				t.inputEsc = 0
			}
			continue
		}
		switch r {
		case 0x1b:
			t.inputEsc = 1
		case '\r', '\n':
			line := t.inputLine
			t.inputLine = ""
			t.inputEsc = 0
			if strings.TrimSpace(line) != "" {
				t.mu.Unlock()
				t.handleCommandLine(line)
				t.mu.Lock()
			}
		case '\b', 0x7f:
			if runes := []rune(t.inputLine); len(runes) > 0 {
				t.inputLine = string(runes[:len(runes)-1])
			}
		case 0x03:
			t.inputLine = ""
			t.inputEsc = 0
		default:
			if r >= 0x20 {
				t.inputLine += string(r)
				if len(t.inputLine) > 2048 {
					t.inputLine = t.inputLine[len(t.inputLine)-2048:]
				}
			}
		}
	}
	t.mu.Unlock()
}

func (t *terminalSession) run() {
	stopAgentWatch := make(chan struct{})
	go t.watchAgent(stopAgentWatch)

	raw := make(chan []byte, 32)
	go func() {
		defer close(raw)
		buf := make([]byte, 32*1024)
		for {
			n, err := t.pty.Read(buf)
			if n > 0 {
				chunk := make([]byte, n)
				copy(chunk, buf[:n])
				t.maybeAnswerThemeQuery(chunk)
				t.scanTerminalTitle(chunk)
				raw <- chunk
			}
			if err != nil {
				return
			}
		}
	}()

	broadcastDone := make(chan struct{})
	go func() {
		defer close(broadcastDone)
		timer := time.NewTimer(time.Hour)
		if !timer.Stop() {
			<-timer.C
		}
		defer timer.Stop()
		pending := make([]byte, 0, 32*1024)
		flush := func() {
			if len(pending) == 0 {
				return
			}
			data := make([]byte, len(pending))
			copy(data, pending)
			pending = pending[:0]
			seq := t.appendOutput(data)
			emitTerminalEvent(TerminalDataEvent, TerminalDataPayload{
				ID:   t.info.ID,
				Data: base64.StdEncoding.EncodeToString(data),
				Seq:  seq,
			})
		}
		for {
			select {
			case chunk, ok := <-raw:
				if !ok {
					flush()
					return
				}
				pending = append(pending, chunk...)
				if len(pending) >= 16*1024 {
					flush()
				} else {
					resetTimer(timer, 8*time.Millisecond)
				}
			case <-timer.C:
				flush()
			}
		}
	}()

	waitErr := t.cmd.Wait()
	close(stopAgentWatch)
	// Let the output tube flush remaining bytes; if the pipe never closes
	// (some ConPTY edge cases), closing the pty unblocks it.
	select {
	case <-broadcastDone:
	case <-time.After(300 * time.Millisecond):
		_ = t.pty.Close()
		<-broadcastDone
	}
	code := 0
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			code = -1
		}
	}
	t.mu.Lock()
	t.exited = true
	t.exitCode = code
	t.mu.Unlock()
	t.stopPersist()
	t.persistNow()
	emitTerminalEvent(TerminalExitEvent, TerminalExitPayload{ID: t.info.ID, Code: code})
}
