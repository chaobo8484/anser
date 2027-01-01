//go:build windows

package main

import (
	"os/exec"
	"syscall"
)

// hideWindow prevents child processes from popping up a console window.
//
// Why this is required: Anser is a GUI app (built with -H windowsgui),
// so it has no console of its own. When Windows starts a console program
// (git.exe, opencode.exe, cmd.exe, ...) whose parent has no console, the
// system **allocates a new one** and shows it — the user sees a black
// window flash by, or one that stays open.
//
// CREATE_NO_WINDOW tells the system "give this child process a console, but
// don't show it". Unlike DETACHED_PROCESS, it still provides a console (the
// child's stdout/stderr work normally); DETACHED_PROCESS provides none. We
// want the former — the child's output must be readable through pipes.
//
// Note this is an **additive** flag, not an override: the caller may have
// already set CREATE_NEW_PROCESS_GROUP (for killing the whole group), so we
// merge with |=.
const createNoWindow = 0x08000000 // syscall.CREATE_NO_WINDOW

func hideWindow(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= createNoWindow
}
