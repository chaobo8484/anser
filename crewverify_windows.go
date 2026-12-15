//go:build windows

package main

import (
	"os/exec"
	"strconv"
	"syscall"
)

// sysProcAttrNewGroup 让命令跑在自己的进程组里。
//
// 这样超时时可以整组杀掉，而不是只杀 shell。Windows 上
// CREATE_NEW_PROCESS_GROUP 是 taskkill /T 能工作的前提之一。
func sysProcAttrNewGroup() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP,
	}
}

// killProcessGroup 杀掉命令及其所有子进程。
//
// 为什么必须用 taskkill /T：Windows 没有「进程组信号」的概念，
// 杀父进程不会连带子进程。而验证命令（go test、npm run）
// 恰恰会起一串子进程，只杀 shell 会留下孤儿进程继续持有管道。
func killProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	// /T 杀整棵树，/F 强制。忽略错误：进程可能已经自己退了。
	kill := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
	_ = kill.Run()
	// 兜底：taskkill 偶尔会因为权限不足失败，至少把主进程杀掉。
	_ = cmd.Process.Kill()
}
