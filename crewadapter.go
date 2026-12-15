package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// 适配器层：把「跑一个 agent 完成一件任务」这件事从执行器里分离出来。
//
// 为什么要有这一层：crew 的价值在于编排多家 agent，而不是绑死一家。
// 上层（执行器、图、验证闸门）只认 Spec / Event 这两个结构，
// 换一家 agent 只需要实现一个新的 Adapter。
//
// 事件用 channel 而不是回调：执行器要能在 select 里同时等
// agent 事件、取消信号和超时，回调做不到这件事。

// Spec 是一次 agent 调用的完整输入。
//
// 这里刻意不包含「对话历史」。crew 的交接靠产物文件，不靠 transcript ——
// 把上游的完整上下文塞给下游是 subagent 的做法，也是它贵的原因。
type Spec struct {
	// Prompt 是这次要 agent 做的事，已经是拼装好的完整指令。
	Prompt string
	// Workdir 是这个 agent 的工作目录。每个节点一个独立 worktree，
	// 所以这里不是项目根目录。
	Workdir string
	// Model 形如 "provider/model#variant"，空则用 agent 自己的默认值。
	Model string
	// Title 给会话起个名字，方便在 opencode 的会话列表里认出来。
	Title string
}

// EventKind 是事件类型。
type EventKind string

const (
	// EventText 是一段新增的助手文本。
	EventText EventKind = "text"
	// EventTool 是一次工具调用（开始或结束，看 Tool.Done）。
	EventTool EventKind = "tool"
	// EventStep 是模型的一次「思考-调用-输出」回合结束，带 token 与花费。
	EventStep EventKind = "step"
	// EventDone 是整轮结束。
	EventDone EventKind = "done"
	// EventError 是失败。
	EventError EventKind = "error"
)

// Event 是适配器向上抛的一个事实。
type Event struct {
	Kind EventKind
	Text string
	Tool *ToolCall
	// Usage 只有 EventStep 才有。
	Usage *Usage
	// Err 只有 EventError 才有。
	Err error
}

// ToolCall 是一次工具调用。
type ToolCall struct {
	// Name 是工具名（write / shell / read ...），用于在卡片上选图标。
	Name string
	// Title 是给人看的一行描述。
	Title string
	// Detail 是工具的关键参数，比如文件路径或命令。
	Detail string
	// Done 表示这次调用已经结束。
	Done bool
	// OK 表示调用成功（Done 为 true 时有效）。
	OK bool
}

// Usage 是一次模型回合的用量。
//
// CacheRead 单独记：命中前缀缓存的部分只按极低的费率计费，
// 把它和普通 input 混在一起就看不出「省钱」到底省在哪里。
type Usage struct {
	Input     int     `json:"input"`
	Output    int     `json:"output"`
	Reasoning int     `json:"reasoning"`
	CacheRead int     `json:"cacheRead"`
	Cost      float64 `json:"cost"`
}

// Adapter 是一个 agent 后端。
type Adapter interface {
	// Name 是显示名，也用于在 UI 上选图标。
	Name() string
	// Run 阻塞执行直到完成、失败或被取消。
	// 事件通过 events 抛出；调用方负责关闭它。
	Run(ctx context.Context, spec Spec, events chan<- Event) error
}

/* ------------------------------------------------------------------ */
/* OpenCode 适配器                                                     */
/* ------------------------------------------------------------------ */

// OpenCodeAdapter 通过 `opencode run --format json` 驱动 opencode。
//
// 选它做第一个适配器，是因为它的 headless 输出是逐行 JSON，
// 每种事件自带 type，而且 step_finish 里直接带 cost 和 tokens.cache ——
// 这两样正是 crew 的成本核算需要的。
type OpenCodeAdapter struct {
	// Bin 是可执行文件路径，默认 "opencode"。
	Bin string
}

func (a *OpenCodeAdapter) Name() string { return "opencode" }

// opencodeEvent 是 `opencode run --format json` 的一行输出。
//
// 只解出需要的字段：完整结构里还有 messageID、part.id 等，
// 那些对 crew 的界面没有意义。
type opencodeEvent struct {
	Type      string `json:"type"`
	Timestamp int64  `json:"timestamp"`
	SessionID string `json:"sessionID"`
	Part      struct {
		Type string `json:"type"`
		Text string `json:"text"`
		Tool string `json:"tool"`
		// State 只在 tool_use 里有意义。
		State struct {
			Status string          `json:"status"`
			Input  json.RawMessage `json:"input"`
			Output string          `json:"output"`
			Title  string          `json:"title"`
		} `json:"state"`
		// 只有 step-finish 才有。
		Reason string `json:"reason"`
		Cost   float64 `json:"cost"`
		Tokens struct {
			Input     int `json:"input"`
			Output    int `json:"output"`
			Reasoning int `json:"reasoning"`
			Cache     struct {
				Read  int `json:"read"`
				Write int `json:"write"`
			} `json:"cache"`
		} `json:"tokens"`
	} `json:"part"`
}

// resolveOpenCodeBinary 找到真正的 opencode 可执行文件。
//
// 为什么不能直接 exec "opencode"：在 Windows 上那是 npm 装的
// opencode.ps1 / opencode.cmd 包装器。包装器会再起一个 shell 去跑
// node_modules 里的 exe，而 Go 设的 cmd.Dir 在那个 shell 里丢失了 ——
// 实测 agent 把文件写到了调用方的目录，而不是传入的 worktree。
// 直接定位 exe 就绕开了这层包装。
func resolveOpenCodeBinary() string {
	if p, err := exec.LookPath("opencode"); err == nil {
		// LookPath 在 Windows 上可能返回 .cmd/.ps1，也可能返回 exe。
		// 只接受 exe：其余都是包装器。
		if strings.HasSuffix(strings.ToLower(p), ".exe") {
			return p
		}
		// 包装器旁边通常就是真正的 exe。
		dir := filepath.Dir(p)
		candidates := []string{
			filepath.Join(dir, "node_modules", "@opencode", "cli", "bin", "opencode.exe"),
			filepath.Join(dir, "node_modules", "opencode-ai", "bin", "opencode.exe"),
		}
		for _, c := range candidates {
			if _, err := os.Stat(c); err == nil {
				return c
			}
		}
	}
	return "opencode"
}

func (a *OpenCodeAdapter) Run(ctx context.Context, spec Spec, events chan<- Event) error {
	bin := a.Bin
	if bin == "" {
		bin = resolveOpenCodeBinary()
	}

	args := []string{"run", "--format", "json", "--auto"}
	// --standalone 让 CLI 自带私有服务端，而不是连到后台常驻的那个。
	// 常驻服务端有自己的工作目录，不加这个标志时 agent 会写到那里去，
	// 而不是我们传入的 worktree。
	args = append(args, "--standalone")
	if spec.Model != "" {
		args = append(args, "--model", spec.Model)
	}
	if spec.Title != "" {
		args = append(args, "--title", spec.Title)
	}
	// 归档：脚本化的运行不该出现在用户的会话列表里，
	// 否则跑几次 crew 就把列表刷满了。
	args = append(args, "--archived")
	args = append(args, spec.Prompt)

	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = spec.Workdir
	// PWD 必须跟着一起设，否则 opencode 会写到调用方的目录去。
	//
	// 原因：opencode 判定「工作目录」用的是环境变量 PWD，不是进程的
	// 真实 CWD。在 PowerShell 里 Set-Location 会同步更新 $env:PWD，
	// 所以手动跑总是对的；而 exec.Command 的 Dir 只改 CWD、不动 PWD，
	// 于是 agent 把文件写到了 Anser 自己的启动目录（实测：项目根）。
	//
	// 这个坑很难从现象上看出来 —— 工具调用成功、输出正常，
	// 只有文件出现在了错误的地方。所以这里两个都设。
	cmd.Env = append(os.Environ(), "PWD="+spec.Workdir, "OLDPWD="+spec.Workdir)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("opencode: stdout: %w", err)
	}
	// stderr 单独收着：失败时的真正原因几乎总在这里，
	// 而 stdout 只有半截 JSON 事件流。
	var stderrBuf strings.Builder
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("opencode: start: %w", err)
	}

	// 逐行读。opencode 的 --format json 是 NDJSON：
	// 一行一个完整对象，不需要流式解析器。
	scanner := bufio.NewScanner(stdout)
	// 工具输出可能很长（一次 shell 的完整 stdout），
	// 默认的 64KB 上限会截断，给到 8MB。
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var ev opencodeEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			// 一行坏了不该中断整轮：opencode 偶尔会往 stdout
			// 混进非 JSON 的提示行。跳过即可。
			continue
		}
		for _, out := range translateOpenCode(&ev) {
			select {
			case events <- out:
			case <-ctx.Done():
				_ = cmd.Wait()
				return ctx.Err()
			}
		}
	}

	// Wait 必须在读完之后调用，否则管道可能死锁。
	waitErr := cmd.Wait()
	if waitErr != nil {
		msg := strings.TrimSpace(stderrBuf.String())
		if msg == "" {
			msg = waitErr.Error()
		}
		return fmt.Errorf("opencode: %s", msg)
	}
	if err := scanner.Err(); err != nil && err != io.EOF {
		return fmt.Errorf("opencode: read: %w", err)
	}
	return nil
}

// translateOpenCode 把一条 opencode 事件翻译成 0..n 个 crew 事件。
func translateOpenCode(ev *opencodeEvent) []Event {
	switch ev.Type {
	case "text":
		if ev.Part.Text == "" {
			return nil
		}
		return []Event{{Kind: EventText, Text: ev.Part.Text}}

	case "tool_use":
		tc := &ToolCall{
			Name: ev.Part.Tool,
			// Title 是 opencode 自己给的短描述；没有就退回工具名。
			Title:  firstNonEmpty(ev.Part.State.Title, ev.Part.Tool),
			Detail: toolDetail(ev.Part.Tool, ev.Part.State.Input),
			// status 为 "completed" 表示这次调用已经结束。
			Done: ev.Part.State.Status == "completed",
			OK:   ev.Part.State.Status == "completed",
		}
		return []Event{{Kind: EventTool, Tool: tc}}

	case "step_finish":
		return []Event{{
			Kind: EventStep,
			Usage: &Usage{
				Input:     ev.Part.Tokens.Input,
				Output:    ev.Part.Tokens.Output,
				Reasoning: ev.Part.Tokens.Reasoning,
				CacheRead: ev.Part.Tokens.Cache.Read,
				Cost:      ev.Part.Cost,
			},
		}}
	}
	return nil
}

// toolDetail 从工具参数里抽出最有信息量的一项。
//
// 卡片上只放得下一行，所以按工具类型挑一个字段：
// 文件工具给路径，shell 给命令。选错字段的话卡片上会是一串 JSON。
func toolDetail(tool string, raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return ""
	}
	pick := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := m[k].(string); ok && v != "" {
				return v
			}
		}
		return ""
	}
	switch tool {
	case "shell", "bash":
		return pick("command", "description")
	case "read", "write", "edit", "patch":
		return pick("path", "filePath", "file_path", "file")
	case "grep", "glob":
		return pick("pattern", "query")
	case "webfetch", "fetch":
		return pick("url")
	}
	// 未知工具：按常见字段名兜底，总比显示空好。
	return pick("path", "command", "pattern", "query", "url", "name")
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// 保证接口被实现，编译期就能发现签名漂移。
var _ Adapter = (*OpenCodeAdapter)(nil)
