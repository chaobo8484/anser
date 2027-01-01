//go:build windows

package main

import (
	"os/exec"
	"strconv"
	"syscall"
)

// sysProcAttrNewGroup runs the command in its own process group and without opening a console window.
//
// This allows killing the whole group on timeout instead of only the shell. On Windows,
// CREATE_NEW_PROCESS_GROUP is one of the prerequisites for taskkill /T to work.
//
// We must also set CREATE_NO_WINDOW / HideWindow: Anser is a GUI app with no console
// of its own, and Windows **allocates and displays a new console** when launching a
// console subprocess. Users see verification commands (go build, npm test) pop up a
// black window. This flag tells the system "create a console but do not show it".
func sysProcAttrNewGroup() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | createNoWindow,
		HideWindow:    true,
	}
}

// killProcessGroup kills the command and all its child processes.
//
// Why taskkill /T is required: Windows has no concept of a "process group signal",
// and killing the parent does not kill its children. Verification commands (go test,
// npm run) spawn chains of child processes, so killing only the shell leaves orphan
// processes holding the pipes open.
func killProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	// /T kills the whole tree, /F forces it. Ignore errors: the process may have already exited.
	kill := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
	hideWindow(kill)
	_ = kill.Run()
	// Fallback: taskkill occasionally fails due to insufficient permissions; at least kill the main process.
	_ = cmd.Process.Kill()
}
