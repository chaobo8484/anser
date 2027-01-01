package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// CrewRunRecord is a summary of one Crew run, used in the right sidebar's run history list.
type CrewRunRecord struct {
	ID       string  `json:"id"`
	CrewID   string  `json:"crewID"`
	Goal     string  `json:"goal"`
	Status   string  `json:"status"`
	Started  int64   `json:"started,omitempty"`
	Ended    int64   `json:"ended,omitempty"`
	Report   string  `json:"report,omitempty"`
	Cost     float64 `json:"cost,omitempty"`
	Tokens   int     `json:"tokens,omitempty"`
	Accepted bool    `json:"accepted,omitempty"`
}

// crewRunArchive is the historical run content persisted to .anser/runs/<id>/record.json.
// It keeps the full tree and handoff records so that after a restart a run's report and timeline can be viewed just as before.
type crewRunArchive struct {
	Record   CrewRunRecord `json:"record"`
	Tree     CrewAgent     `json:"tree"`
	Handoffs []CrewHandoff `json:"handoffs,omitempty"`
	Root     string        `json:"root,omitempty"`
}

func crewRunRecordPath(root, runID string) string {
	return filepath.Join(root, ".anser", "runs", runID, "record.json")
}

// crewRunsRoot returns the parent directory of all run directories in the current project.
func (c *CrewService) crewRunsRoot() string {
	if root := strings.TrimSpace(c.crewRoot()); root != "" {
		return filepath.Join(root, ".anser", "runs")
	}
	return ""
}

func loadArchivedRuns(root string) map[string]*crewRunArchive {
	out := map[string]*crewRunArchive{}
	runsDir := filepath.Join(root, ".anser", "runs")
	entries, err := os.ReadDir(runsDir)
	if err != nil {
		return out
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		path := filepath.Join(runsDir, entry.Name(), "record.json")
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var arc crewRunArchive
		if err := json.Unmarshal(data, &arc); err != nil {
			quarantineCorruptFile(path)
			continue
		}
		if strings.TrimSpace(arc.Record.ID) == "" {
			arc.Record.ID = entry.Name()
		}
		if strings.TrimSpace(arc.Record.CrewID) == "" {
			continue
		}
		if strings.TrimSpace(arc.Root) == "" {
			arc.Root = root
		}
		out[arc.Record.ID] = &arc
	}
	return out
}

// archivedMapLocked reads the current workspace's archived run cache; rescans disk on workspace change or first access.
// Callers must hold c.archiveMu.
func (c *CrewService) archivedMapLocked() map[string]*crewRunArchive {
	root := strings.TrimSpace(c.repoRoot)
	if root == "" {
		if c.archived == nil {
			c.archived = map[string]*crewRunArchive{}
		}
		return c.archived
	}
	if c.archived == nil || c.archiveRoot != root {
		c.archived = loadArchivedRuns(root)
		c.archiveRoot = root
	}
	return c.archived
}

func (c *CrewService) lookupArchivedRun(runID string) *crewRunArchive {
	runID = strings.TrimSpace(runID)
	if c == nil || runID == "" {
		return nil
	}
	c.archiveMu.Lock()
	defer c.archiveMu.Unlock()
	return c.archivedMapLocked()[runID]
}

func (c *CrewService) listArchivedRuns() []*crewRunArchive {
	if c == nil {
		return nil
	}
	c.archiveMu.Lock()
	defer c.archiveMu.Unlock()
	m := c.archivedMapLocked()
	out := make([]*crewRunArchive, 0, len(m))
	for _, arc := range m {
		out = append(out, arc)
	}
	return out
}

func (c *CrewService) rememberArchivedRun(arc *crewRunArchive) {
	if c == nil || arc == nil || strings.TrimSpace(arc.Record.ID) == "" {
		return
	}
	c.archiveMu.Lock()
	defer c.archiveMu.Unlock()
	m := c.archivedMapLocked()
	m[arc.Record.ID] = arc
}

func summarizeCrewRun(r *crewRun) CrewRunRecord {
	if r == nil {
		return CrewRunRecord{}
	}
	r.mu.RLock()
	id, crewID, goal, started := r.id, r.crewID, r.goal, r.started
	finalAnswer, accepted := r.finalAnswer, r.accepted
	r.mu.RUnlock()

	tree := r.snapshot()
	report := strings.TrimSpace(finalAnswer)
	if report == "" {
		report = strings.TrimSpace(tree.Report)
	}
	cost, tokens := crewRunUsage(r)
	return CrewRunRecord{
		ID:       id,
		CrewID:   crewID,
		Goal:     goal,
		Status:   tree.Status,
		Started:  started,
		Ended:    tree.Ended,
		Report:   report,
		Cost:     cost,
		Tokens:   tokens,
		Accepted: accepted,
	}
}

// CrewRuns returns all run records for a Crew, ordered newest to oldest by start time.
// It merges runs in the current process with runs archived on disk.
func (c *CrewService) CrewRuns(crewID string) []CrewRunRecord {
	crewID = strings.TrimSpace(crewID)
	if c == nil || crewID == "" {
		return nil
	}
	c.mu.RLock()
	live := make([]*crewRun, 0)
	for _, r := range c.runs {
		if runCrewID(r) == crewID {
			live = append(live, r)
		}
	}
	c.mu.RUnlock()

	seen := map[string]bool{}
	out := make([]CrewRunRecord, 0, len(live))
	for _, r := range live {
		rec := summarizeCrewRun(r)
		if rec.ID == "" {
			continue
		}
		seen[rec.ID] = true
		out = append(out, rec)
	}
	for _, arc := range c.listArchivedRuns() {
		if arc == nil || arc.Record.CrewID != crewID || seen[arc.Record.ID] {
			continue
		}
		rec := arc.Record
		if rec.Status == "" {
			rec.Status = arc.Tree.Status
		}
		if rec.Started == 0 {
			rec.Started = arc.Tree.Started
		}
		if rec.Ended == 0 {
			rec.Ended = arc.Tree.Ended
		}
		if rec.Goal == "" {
			rec.Goal = arc.Tree.Task
		}
		out = append(out, rec)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Started != out[j].Started {
			return out[i].Started > out[j].Started
		}
		return out[i].ID > out[j].ID
	})
	return out
}

// archiveRun writes the run tree, handoff records, and summary to disk for the run history list and post-restart viewing.
func (c *CrewService) archiveRun(run *crewRun) {
	if c == nil || run == nil {
		return
	}
	run.mu.RLock()
	root := strings.TrimSpace(run.root)
	id := strings.TrimSpace(run.id)
	run.mu.RUnlock()
	if root == "" || id == "" {
		return
	}
	tree := run.snapshot()
	// After a restart only the archived snapshot exists and there is no run object that can be accepted; do not wrongly show the Accept button.
	tree.Acceptable = false
	run.mu.RLock()
	handoffs := append([]CrewHandoff(nil), run.handoffs...)
	run.mu.RUnlock()
	rec := summarizeCrewRun(run)
	rec.Status = tree.Status
	rec.Ended = tree.Ended
	if rec.Goal == "" {
		rec.Goal = tree.Task
	}
	arc := &crewRunArchive{Record: rec, Tree: tree, Handoffs: handoffs, Root: root}
	if err := atomicWriteJSON(crewRunRecordPath(root, id), arc, 0o644); err != nil {
		return
	}
	c.rememberArchivedRun(arc)
}

// archivedLatestCrewRunID finds the Crew's most recent run from disk archives when there is no in-memory run.
func (c *CrewService) archivedLatestCrewRunID(crewID string) string {
	var best *crewRunArchive
	for _, arc := range c.listArchivedRuns() {
		if arc == nil || arc.Record.CrewID != crewID {
			continue
		}
		if best == nil || arc.Record.Started > best.Record.Started ||
			(arc.Record.Started == best.Record.Started && arc.Record.ID > best.Record.ID) {
			best = arc
		}
	}
	if best == nil {
		return ""
	}
	return best.Record.ID
}
