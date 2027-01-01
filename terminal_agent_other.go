//go:build !windows

package main

// Process-tree inspection is currently implemented for Windows ConPTY. Other
// platforms still get command-line based detection in TerminalService.
func detectTerminalAgentProcesses(rootPID int) (string, bool) {
	return "", false
}
