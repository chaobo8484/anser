//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

// sysProcAttrNewGroup 让命令跑在自己的进程组里。
//
// Unix 上这等价于 setsid：命令成为新会话的首进程，
// 超时时可以按进程组发信号，连带杀掉它 fork 出来的所有子进程。
func sysProcAttrNewGroup() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}

// killProcessGroup 杀掉命令及其所有子进程。
//
// 负号 PID 表示「整个进程组」。这正是 Setpgid 的目的：
// 只杀 shell 会留下 `sleep`、`go test` 这类子进程继续持有管道，
// 导致 Wait 永远不返回。
func killProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pgid := cmd.Process.Pid
	// 先 SIGKILL 整组，再兜底杀主进程。
	_ = syscall.Kill(-pgid, syscall.SIGKILL)
	_ = cmd.Process.Kill()
}
