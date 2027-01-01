//go:build !windows

package main

import "os/exec"

// hideWindow is a no-op on non-Windows platforms.
//
// Unix-like systems have no concept of a "console window" -- the child process
// inherits the parent's terminal (if any) and does not pop up an extra window.
// So there is nothing to do here.
// This empty implementation is kept so call sites do not need platform checks: every place
// that starts a process calls hideWindow, keeping a single copy of the code.
func hideWindow(cmd *exec.Cmd) {
	_ = cmd
}
