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

// Verification gate: after a node says "done", actually check whether it really did it right.
//
// Why needed: without a gate, "success" only means "the agent process exited 0".
// A node that claims the code is fixed but does not compile would be marked done, and downstream
// keeps working on bad input -- the error surfaces only at the last moment and can no longer be
// attributed to any node.
//
// Three design constraints:
//
//  1. The gate does not judge "is it good", only "is it broken". Taste is left to reviewer
//     nodes; things machines can check (compilation, tests) should not waste a model.
//  2. Gate failures must be attributable. Error messages must include the command, exit code, and key output lines,
//     otherwise "verification failed" and "did nothing" look the same to a troubleshooter.
//  3. The gate is an optional contract for nodes. Not every node is worth running tests on (a docs node
//     has no tests to run), so skip when undeclared rather than guessing a default.

// Verify describes a node's verification contract.
type Verify struct {
	// Commands are run in order; any failure fails the gate.
	//
	// Why commands instead of an enum like "run go test": verification differs per project,
	// hardcoding one binds the crew to Go projects. The caller (role template or
	// frontend) knows how to verify that project.
	Commands []string
	// Timeout is the per-command timeout. 0 means use the default.
	//
	// A timeout is required: a hung test process would make the whole run never finish,
	// and "running forever" is harder to handle than "failed" -- the user does not know whether to wait or kill it.
	Timeout time.Duration
	// SkipOnFailure: when true, gate failure does not change the node status, only records a warning.
	//
	// Used for "verification is valuable but unreliable" cases: e.g. e2e tests depend on the network,
	// and network flakiness should not mark a correct implementation as failed.
	SkipOnFailure bool
}

// defaultVerifyTimeout is the default timeout for a single verification command.
//
// 3 minutes is a compromise: enough for unit tests of a medium project, without letting a hung
// command stall too long. Projects with long tests can declare Timeout explicitly.
const defaultVerifyTimeout = 3 * time.Minute

// VerifyResult is the result of one gate run.
type VerifyResult struct {
	// Passed means all commands succeeded.
	Passed bool
	// Command is the failed command (empty when passed).
	Command string
	// ExitCode is the exit code of the failed command.
	ExitCode int
	// Output is the tail of the failed command's output (truncated).
	Output string
	// Skipped means it was skipped because there were no commands.
	Skipped bool
}

// Error turns the result into a human-readable error. Returns nil when passed or skipped.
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

// RunVerify runs verification commands in order in dir.
//
// Why run in the node's worktree instead of the main repo: the node's changes exist only in
// the worktree. Running in the main repo verifies code without this change --
// pass or fail, it is meaningless.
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

// runOneVerify runs one command and collects the result.
func runOneVerify(ctx context.Context, dir, cmdStr string, timeout time.Duration) VerifyResult {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Run via shell: verification commands often contain pipes, &&, redirects;
	// splitting into argv would break that syntax, and users write commands that way.
	cmd := exec.CommandContext(cctx, shellName(), shellArgs(cmdStr)...)
	cmd.Dir = dir

	// Must manage stdout/stderr ourselves instead of using CombinedOutput.
	//
	// Reason: `sh -c "sleep 10"` forks a child process to run sleep,
	// and exec.CommandContext only kills sh itself on timeout. With sh dead,
	// sleep is still alive and holds the stdout pipe -- CombinedOutput
	// keeps waiting until the pipe closes, i.e. until sleep exits by itself.
	// Observed: a `sleep 10` with 500ms timeout really waits 10 seconds.
	//
	// Solution: use a process group + kill the whole group, and a read approach that
	// "gives up waiting on timeout" instead of letting Wait block on the pipe.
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

	// Wait for the command to finish while watching for timeout.
	waitErr := make(chan error, 1)
	go func() { waitErr <- cmd.Wait() }()

	var err error
	select {
	case err = <-waitErr:
		// Exited normally (success or failure)
	case <-cctx.Done():
		// Timeout: kill the whole process group and do not wait for Wait --
		// it may never return because leftover children still hold the pipe.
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

// tailOutput returns the tail of the output.
//
// Take the tail rather than the head: key info for compile errors and test failures is usually in the last lines,
// while the start is often tool version numbers and progress bars.
func tailOutput(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	// Find a newline scanning backward, to avoid cutting mid-line.
	cut := s[len(s)-max:]
	if i := strings.Index(cut, "\n"); i >= 0 && i < len(cut)-1 {
		cut = cut[i+1:]
	}
	return "…" + cut
}

// guessVerify infers verification commands from project files when none are declared.
//
// This is "best effort", not a "reliable default": a wrong guess gives misleading failures,
// so only return a command on very clear signals; otherwise return empty (skip the gate).
//
// Why infer at all: most users will not fill the Verify field,
// while "run go build after changing Go code" is an almost zero-cost correct check.
// Without any inference, the gate would effectively not exist in practice.
func guessVerify(dir string, produces []string) Verify {
	if !hasCodeFile(produces) {
		return Verify{}
	}

	switch {
	case fileExists(filepath.Join(dir, "go.mod")):
		// vet before build: vet catches issues build misses (printf argument
		// mismatches, unreachable code), and it is much faster than tests.
		return Verify{Commands: []string{"go build ./...", "go vet ./..."}}
	case fileExists(filepath.Join(dir, "Cargo.toml")):
		return Verify{Commands: []string{"cargo check"}}
	case fileExists(filepath.Join(dir, "tsconfig.json")):
		return Verify{Commands: []string{"npx tsc --noEmit"}}
	case fileExists(filepath.Join(dir, "package.json")):
		// Syntax check only, no build: package.json's build script
		// may be for deployment and have heavy side effects.
		return Verify{Commands: []string{"node --check ."}}
	case fileExists(filepath.Join(dir, "pyproject.toml")),
		fileExists(filepath.Join(dir, "setup.py")):
		return Verify{Commands: []string{"python -m compileall -q ."}}
	}
	return Verify{}
}

// fileExists reports whether a path exists.
func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// shellName returns the platform's shell name.
func shellName() string {
	if runtime.GOOS == "windows" {
		return "cmd"
	}
	return "sh"
}

// shellArgs wraps a command into shell invocation arguments.
func shellArgs(cmdStr string) []string {
	if runtime.GOOS == "windows" {
		return []string{"/c", cmdStr}
	}
	return []string{"-c", cmdStr}
}

// compileFailureHints extracts a "what to fix" hint from common compiler output.
//
// Why needed: the gate hands raw output downstream, and the downstream agent will fix it --
// but if the error message carries clear guidance like "run go mod tidy first",
// the fix success rate is much higher. These are the most frequent environment-level failures.
//
// Order matters: more specific rules come first. `missing go.sum entry` is Go-specific,
// while `cannot find module` appears in both Node and Go errors --
// putting it first would misclassify Node errors as Go's.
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

// ExplainFailure adds a likely cause to a verification failure.
//
// Returning an empty string means no clue could be extracted -- in that case the raw output
// is already the best information, and forcing a guess would only mislead.
func ExplainFailure(output string) string {
	for _, h := range compileFailureHints {
		if h.pattern.MatchString(output) {
			return h.hint
		}
	}
	return ""
}
