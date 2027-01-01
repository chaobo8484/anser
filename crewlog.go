package main

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// CrewEvent is one record in the run event log.
//
// The log is written to .anser/runs/<run-id>/events.jsonl, one JSON object per line.
// It is append-only and never rewritten, used for auditing, troubleshooting, and future
// cross-device/replay capabilities; the current UI still primarily uses run tree snapshots,
// with the event log as a persistent supplement.
type CrewEvent struct {
	Time     int64   `json:"time"`
	Kind     string  `json:"kind"`
	Run      string  `json:"run,omitempty"`
	Node     string  `json:"node,omitempty"`
	NodeName string  `json:"nodeName,omitempty"`
	Status   string  `json:"status,omitempty"`
	Activity string  `json:"activity,omitempty"`
	Tool     string  `json:"tool,omitempty"`
	Detail   string  `json:"detail,omitempty"`
	Subagent string  `json:"subagent,omitempty"`
	From     string  `json:"from,omitempty"`
	To       string  `json:"to,omitempty"`
	Label    string  `json:"label,omitempty"`
	Reason   string  `json:"reason,omitempty"`
	Error    string  `json:"error,omitempty"`
	Text     string  `json:"text,omitempty"`
	Tokens   int     `json:"tokens,omitempty"`
	Cost     float64 `json:"cost,omitempty"`
}

// appendRunEvent appends a run event to the current run's events.jsonl (filling in Run automatically).
func (c *CrewService) appendRunEvent(run *crewRun, ev CrewEvent) {
	if c == nil || run == nil || strings.TrimSpace(run.root) == "" || strings.TrimSpace(run.id) == "" {
		return
	}
	if ev.Time == 0 {
		if c != nil && c.now != nil {
			ev.Time = c.now().UnixMilli()
		} else {
			ev.Time = time.Now().UnixMilli()
		}
	}
	if ev.Run == "" {
		ev.Run = run.id
	}
	dir := filepath.Join(run.root, ".anser", "runs", run.id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	run.logMu.Lock()
	defer run.logMu.Unlock()
	f, err := os.OpenFile(filepath.Join(dir, "events.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_ = json.NewEncoder(f).Encode(ev)
}

// RunEvents reads the persisted event log of a run. Returns nil if there is no log or reading fails.
func (c *CrewService) RunEvents(runID string) []CrewEvent {
	runID = strings.TrimSpace(runID)
	if c == nil || runID == "" {
		return nil
	}
	c.mu.RLock()
	run := c.runs[runID]
	c.mu.RUnlock()
	root := ""
	if run != nil {
		run.mu.RLock()
		root = run.root
		run.mu.RUnlock()
	} else if arc := c.lookupArchivedRun(runID); arc != nil {
		root = arc.Root
	} else {
		return nil
	}
	if strings.TrimSpace(root) == "" {
		return nil
	}
	f, err := os.Open(filepath.Join(root, ".anser", "runs", runID, "events.jsonl"))
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []CrewEvent
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var ev CrewEvent
		if json.Unmarshal([]byte(line), &ev) == nil {
			out = append(out, ev)
		}
	}
	return out
}
