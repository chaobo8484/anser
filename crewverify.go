package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// 验证闸门：节点说「做完了」之后，实际检查一下是不是真做对了。
//
// 为什么需要它：没有闸门时，「成功」只意味着「agent 进程退出了 0」。
// 一个声称改好了代码、实际编译不过的节点会被判为 done，下游拿着
// 坏输入继续工作 —— 错误在最后一刻才暴露，而且已经无法归因到哪个
// 节点。
//
// 设计上有三条约束：
//
//  1. 闸门不判断「做得好不好」，只判断「有没有坏」。品味交给 reviewer
//     节点，机器能查的东西（编译、测试）不该浪费模型。
//  2. 闸门失败必须可归因。错误信息要带命令、退出码、输出的关键几行，
//     否则「验证失败」和「什么都没做」对排查者是一样的。
//  3. 闸门是节点的可选契约。不是每个节点都值得跑测试（改文档的节点
//     没有测试可跑），所以没声明就跳过，而不是猜一个默认值。

// Verify 描述一个节点的验证契约。
type Verify struct {
	// Commands 是依次执行的命令，任一失败即闸门失败。
	//
	// 为什么是命令而不是「跑 go test」这类枚举：验证方式因项目而异，
	// 硬编码一套等于把 crew 绑死在 Go 项目上。调用方（角色模板或
	// 前端）知道该项目怎么验证。
	Commands []string
	// Timeout 是单条命令的超时。0 表示用默认值。
	//
	// 必须有超时：一个挂住的测试进程会让整个运行永远不结束，
	// 而「永远在跑」比「失败」更难处理 —— 用户不知道该等还是该杀。
	Timeout time.Duration
	// SkipOnFailure 为 true 时闸门失败不改变节点状态，只记录警告。
	//
	// 用于「验证有价值但不可靠」的场景：比如端到端测试依赖网络，
	// 网络抖动不该把一次正确的实现判为失败。
	SkipOnFailure bool
}

// defaultVerifyTimeout 是单条验证命令的默认超时。
//
// 3 分钟是个折中：够跑完中型项目的单元测试，又不至于让挂住的
// 命令拖太久。真要跑长测试的项目会显式声明 Timeout。
const defaultVerifyTimeout = 3 * time.Minute

// VerifyResult 是一次闸门的结果。
type VerifyResult struct {
	// Passed 表示所有命令都成功。
	Passed bool
	// Command 是失败的那条命令（通过时为空）。
	Command string
	// ExitCode 是失败命令的退出码。
	ExitCode int
	// Output 是失败命令输出的尾部（截断后）。
	Output string
	// Skipped 表示因为没有命令而跳过。
	Skipped bool
}

// Error 把结果转成人类可读的错误。通过或跳过时返回 nil。
func (r VerifyResult) Error() error {
	if r.Passed || r.Skipped {
		return nil
	}
	if r.Command == "" {
		return errors.New("验证失败")
	}
	msg := fmt.Sprintf("验证失败: `%s` 退出码 %d", r.Command, r.ExitCode)
	if r.Output != "" {
		msg += "\n" + r.Output
	}
	return errors.New(msg)
}

// RunVerify 在目录里依次执行验证命令。
//
// 为什么在节点的 worktree 里跑而不是在主仓库：节点改的文件只在
// worktree 里。在主仓库跑等于验证了一份没有这次改动的代码 ——
// 通过与否都没有意义。
func RunVerify(ctx context.Context, dir string, v Verify) VerifyResult {
	if len(v.Commands) == 0 {
		return VerifyResult{Passed: true, Skipped: true}
	}

	timeout := v.Timeout
	if timeout <= 0 {
		timeout = defaultVerifyTimeout
	}

	for _, raw := range v.Commands {
		cmdStr := strings.TrimSpace(raw)
		if cmdStr == "" {
			continue
		}

		res := runOneVerify(ctx, dir, cmdStr, timeout)
		if !res.Passed {
			return res
		}
	}
	return VerifyResult{Passed: true}
}

// runOneVerify 跑一条命令并收结果。
func runOneVerify(ctx context.Context, dir, cmdStr string, timeout time.Duration) VerifyResult {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// 用 shell 执行：验证命令常带管道、&&、重定向，
	// 拆成 argv 会让这些语法失效，而用户写命令时就是这么写的。
	cmd := exec.CommandContext(cctx, shellName(), shellArgs(cmdStr)...)
	cmd.Dir = dir

	// 必须自己管 stdout/stderr 而不是用 CombinedOutput。
	//
	// 原因：`sh -c "sleep 10"` 会 fork 一个子进程跑 sleep，
	// 而 exec.CommandContext 在超时时只杀 sh 本身。sh 死了，
	// sleep 还活着并继续持有 stdout 管道 —— CombinedOutput
	// 会一直等到管道关闭，也就是等到 sleep 自己退出。
	// 实测超时 500ms 的 `sleep 10` 会真的等 10 秒。
	//
	// 解法：用进程组 + 杀整组，并且用一个能「超时就放弃等待」
	// 的读法，而不是让 Wait 阻塞在管道上。
	cmd.SysProcAttr = sysProcAttrNewGroup()

	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf

	if err := cmd.Start(); err != nil {
		return VerifyResult{
			Passed:   false,
			Command:  cmdStr,
			ExitCode: -1,
			Output:   "启动失败: " + err.Error(),
		}
	}

	// 等命令结束，同时监听超时。
	waitErr := make(chan error, 1)
	go func() { waitErr <- cmd.Wait() }()

	var err error
	select {
	case err = <-waitErr:
		// 正常结束（成功或失败）
	case <-cctx.Done():
		// 超时：杀掉整个进程组，然后不等 Wait ——
		// 它可能因为残留的子进程继续持有管道而永远不返回。
		killProcessGroup(cmd)
		text := buf.String()
		return VerifyResult{
			Passed:   false,
			Command:  cmdStr,
			ExitCode: -1,
			Output:   fmt.Sprintf("超时（%s）", timeout) + tailOutput(text, 800),
		}
	}

	text := buf.String()
	if err == nil {
		return VerifyResult{Passed: true, Command: cmdStr}
	}

	code := -1
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		code = exitErr.ExitCode()
	}
	return VerifyResult{
		Passed:   false,
		Command:  cmdStr,
		ExitCode: code,
		Output:   tailOutput(text, 800),
	}
}

// tailOutput 截取输出的尾部。
//
// 取尾部而不是头部：编译错误和测试失败的关键信息通常在最后几行，
// 而开头往往是工具打印的版本号和进度条。
func tailOutput(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	// 从后往前找一个换行，避免从一行中间开始截。
	cut := s[len(s)-max:]
	if i := strings.Index(cut, "\n"); i >= 0 && i < len(cut)-1 {
		cut = cut[i+1:]
	}
	return "…" + cut
}

// guessVerify 在没有显式声明时，按项目里的文件推断验证命令。
//
// 这是「尽力而为」而不是「可靠默认」：推断错了会给出误导性的失败，
// 所以只在非常明确的信号下才返回命令，其余情况返回空（跳过闸门）。
//
// 为什么还要做推断：绝大多数用户不会主动写 Verify 字段，
// 而「改了 Go 代码就 go build 一下」几乎是零成本的正确检查。
// 完全不做的话，闸门在实践中等于不存在。
func guessVerify(dir string, produces []string) Verify {
	if !hasCodeFile(produces) {
		return Verify{}
	}

	switch {
	case fileExists(filepath.Join(dir, "go.mod")):
		// 先 vet 再 build：vet 能抓到 build 漏掉的问题（printf 参数
		// 不匹配、不可达代码），而它比测试快得多。
		return Verify{Commands: []string{"go build ./...", "go vet ./..."}}
	case fileExists(filepath.Join(dir, "Cargo.toml")):
		return Verify{Commands: []string{"cargo check"}}
	case fileExists(filepath.Join(dir, "tsconfig.json")):
		return Verify{Commands: []string{"npx tsc --noEmit"}}
	case fileExists(filepath.Join(dir, "package.json")):
		// 只做语法检查，不跑 build：package.json 的 build 脚本
		// 可能是部署用的，副作用大。
		return Verify{Commands: []string{"node --check ."}}
	case fileExists(filepath.Join(dir, "pyproject.toml")),
		fileExists(filepath.Join(dir, "setup.py")):
		return Verify{Commands: []string{"python -m compileall -q ."}}
	}
	return Verify{}
}

// fileExists 判断路径是否存在。
func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// shellName 返回当前平台的 shell 名。
func shellName() string {
	if runtime.GOOS == "windows" {
		return "cmd"
	}
	return "sh"
}

// shellArgs 把一条命令包成 shell 的调用参数。
func shellArgs(cmdStr string) []string {
	if runtime.GOOS == "windows" {
		return []string{"/c", cmdStr}
	}
	return []string{"-c", cmdStr}
}

// compileFailureHints 从常见编译输出里提炼一句「该改什么」。
//
// 为什么需要它：闸门把原始输出交给下游，下游 agent 会去修 ——
// 但如果错误信息里带着「先跑 go mod tidy」这类明确指引，
// 修复成功率会高很多。这些是最高频的几类环境性失败。
//
// 顺序有意义：越具体的规则越靠前。`missing go.sum entry` 是 Go 特有的，
// 而 `cannot find module` 同时出现在 Node 和 Go 的错误里 ——
// 放前面会把 Node 的错误误判成 Go 的。
var compileFailureHints = []struct {
	pattern *regexp.Regexp
	hint    string
}{
	{
		regexp.MustCompile(`(?i)missing go\.sum entry`),
		"依赖未安装或 go.mod 不完整，先运行 go mod tidy",
	},
	{
		regexp.MustCompile(`(?i)cannot find module|module not found`),
		"依赖未安装，先运行包管理器的 install",
	},
	{
		regexp.MustCompile(`(?i)cannot find package|could not resolve`),
		"依赖未安装，先运行包管理器的 install",
	},
	{
		regexp.MustCompile(`(?i)permission denied|access is denied`),
		"权限不足：检查文件权限，或该路径被另一个进程占用",
	},
	{
		regexp.MustCompile(`(?i)no such file or directory|cannot find the path`),
		"缺少文件：可能是产物没生成，或路径写错了",
	},
}

// ExplainFailure 给验证失败补一句可能的原因。
//
// 返回空字符串表示没有可提炼的线索 —— 那种情况下原始输出
// 已经是最好的信息，硬加一句猜测只会误导。
func ExplainFailure(output string) string {
	for _, h := range compileFailureHints {
		if h.pattern.MatchString(output) {
			return h.hint
		}
	}
	return ""
}
