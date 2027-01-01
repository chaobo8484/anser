//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

// sysProcAttrNewGroup runs the command in its own process group.
//
// On Unix this is equivalent to setsid: the command becomes the session leader,
// so on timeout we can signal the whole process group and also kill every child it forked.
func sysProcAttrNewGroup() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}

// killProcessGroup kills the command and all its child processes.
//
// A negative PID means "the entire process group". This is the purpose of Setpgid:
// killing only the shell leaves child processes like `sleep` or `go test` holding the pipes,
// so Wait never returns.
func killProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pgid := cmd.Process.Pid
	// SIGKILL the whole group first, then also kill the main process as a fallback.
	_ = syscall.Kill(-pgid, syscall.SIGKILL)
	_ = cmd.Process.Kill()
}
