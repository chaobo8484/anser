//go:build windows

package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

type terminalProcEntry struct {
	pid  uint32
	ppid uint32
	name string
}

func detectTerminalAgentProcesses(rootPID int) (string, bool) {
	if rootPID <= 0 {
		return "", false
	}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return "", false
	}
	defer windows.CloseHandle(snap)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return "", false
	}
	procs := make(map[uint32]terminalProcEntry)
	for {
		procs[entry.ProcessID] = terminalProcEntry{
			pid:  entry.ProcessID,
			ppid: entry.ParentProcessID,
			name: windows.UTF16ToString(entry.ExeFile[:]),
		}
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}

	children := make(map[uint32][]uint32)
	for _, proc := range procs {
		children[proc.ppid] = append(children[proc.ppid], proc.pid)
	}
	queue := append([]uint32(nil), children[uint32(rootPID)]...)
	hasChild := len(queue) > 0
	seen := make(map[uint32]bool)
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		if seen[pid] {
			continue
		}
		seen[pid] = true
		proc, ok := procs[pid]
		if !ok {
			continue
		}
		if agent := terminalAgentFromExe(proc.name); agent != "" {
			return agent, true
		}
		queue = append(queue, children[pid]...)
	}
	return "", hasChild
}
