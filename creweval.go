package main

import (
	"database/sql"
	"strings"
)

/*
 * P2.6: lightweight run evaluation metrics.
 *
 * Each finished run records one row in crew_run_metrics: status, duration, cost/token,
 * attempt count, board post distribution, handoff and report counts. Used to compare
 * collaboration modes (e.g. board on/off) or the value of future workflow mode, instead of
 * tuning architecture by gut feeling.
 */

type CrewRunMetric struct {
	RunID            string  `json:"runId"`
	CrewID           string  `json:"crewId,omitempty"`
	Root             string  `json:"root,omitempty"`
	Goal             string  `json:"goal,omitempty"`
	Status           string  `json:"status"`
	ReportKind       string  `json:"reportKind,omitempty"`
	BoardEnabled     bool    `json:"boardEnabled"`
	StartedAt        int64   `json:"startedAt,omitempty"`
	EndedAt          int64   `json:"endedAt,omitempty"`
	DurationMs       int64   `json:"durationMs,omitempty"`
	Attempts         int     `json:"attempts,omitempty"`
	Cost             float64 `json:"cost,omitempty"`
	Tokens           int     `json:"tokens,omitempty"`
	BoardPosts       int     `json:"boardPosts,omitempty"`
	ProgressPosts    int     `json:"progressPosts,omitempty"`
	Findings         int     `json:"findings,omitempty"`
	FailedHypotheses int     `json:"failedHypotheses,omitempty"`
	Blockers         int     `json:"blockers,omitempty"`
	Requests         int     `json:"requests,omitempty"`
	Handoffs         int     `json:"handoffs,omitempty"`
	Reports          int     `json:"reports,omitempty"`
	Error            string  `json:"error,omitempty"`
}

type CrewMetricSummary struct {
	Runs             int     `json:"runs"`
	Done             int     `json:"done"`
	Failed           int     `json:"failed"`
	Stopped          int     `json:"stopped"`
	NeedsReview      int     `json:"needsReview"`
	SuccessRate      float64 `json:"successRate"`
	AvgDurationMs    float64 `json:"avgDurationMs"`
	TotalCost        float64 `json:"totalCost"`
	AvgCost          float64 `json:"avgCost"`
	TotalTokens      int     `json:"totalTokens"`
	AvgBoardPosts    float64 `json:"avgBoardPosts"`
	FailedHypotheses int     `json:"failedHypotheses"`
	Blockers         int     `json:"blockers"`
	Requests         int     `json:"requests"`
	Retries          int     `json:"retries"`
}

func (s *crewStore) SaveRunMetric(m CrewRunMetric) error {
	if s == nil || s.db == nil || strings.TrimSpace(m.RunID) == "" {
		return nil
	}
	_, err := s.db.Exec(
		`INSERT INTO crew_run_metrics(
		   run_id,crew_id,root,goal,status,report_kind,board_enabled,started_at,ended_at,duration_ms,
		   attempts,cost,tokens,board_posts,progress_posts,findings,failed_hypotheses,
		   blockers,requests,handoffs,reports,error
		 ) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		 ON CONFLICT(run_id) DO UPDATE SET
		   crew_id=excluded.crew_id, root=excluded.root, goal=excluded.goal,
		   status=excluded.status, report_kind=excluded.report_kind,
		   board_enabled=excluded.board_enabled,
		   started_at=excluded.started_at, ended_at=excluded.ended_at,
		   duration_ms=excluded.duration_ms, attempts=excluded.attempts,
		   cost=excluded.cost, tokens=excluded.tokens, board_posts=excluded.board_posts,
		   progress_posts=excluded.progress_posts, findings=excluded.findings,
		   failed_hypotheses=excluded.failed_hypotheses, blockers=excluded.blockers,
		   requests=excluded.requests, handoffs=excluded.handoffs,
		   reports=excluded.reports, error=excluded.error`,
		m.RunID, m.CrewID, m.Root, m.Goal, m.Status, m.ReportKind, boolToInt(m.BoardEnabled),
		m.StartedAt, m.EndedAt, m.DurationMs, m.Attempts, m.Cost, m.Tokens, m.BoardPosts,
		m.ProgressPosts, m.Findings, m.FailedHypotheses, m.Blockers, m.Requests,
		m.Handoffs, m.Reports, m.Error,
	)
	return err
}

func (s *crewStore) ListRunMetrics(crewID string, limit int) ([]CrewRunMetric, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	if limit <= 0 {
		limit = 100
	}
	crewID = strings.TrimSpace(crewID)
	var rows *sql.Rows
	var err error
	if crewID == "" {
		rows, err = s.db.Query(
			`SELECT run_id,crew_id,root,goal,status,report_kind,board_enabled,started_at,ended_at,duration_ms,
			        attempts,cost,tokens,board_posts,progress_posts,findings,failed_hypotheses,
			        blockers,requests,handoffs,reports,error
			 FROM crew_run_metrics ORDER BY ended_at DESC, run_id DESC LIMIT ?`, limit)
	} else {
		rows, err = s.db.Query(
			`SELECT run_id,crew_id,root,goal,status,report_kind,board_enabled,started_at,ended_at,duration_ms,
			        attempts,cost,tokens,board_posts,progress_posts,findings,failed_hypotheses,
			        blockers,requests,handoffs,reports,error
			 FROM crew_run_metrics WHERE crew_id=? ORDER BY ended_at DESC, run_id DESC LIMIT ?`, crewID, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CrewRunMetric
	for rows.Next() {
		var m CrewRunMetric
		var boardEnabled int
		if err := rows.Scan(
			&m.RunID, &m.CrewID, &m.Root, &m.Goal, &m.Status, &m.ReportKind,
			&boardEnabled, &m.StartedAt, &m.EndedAt, &m.DurationMs, &m.Attempts,
			&m.Cost, &m.Tokens, &m.BoardPosts, &m.ProgressPosts, &m.Findings,
			&m.FailedHypotheses, &m.Blockers, &m.Requests, &m.Handoffs, &m.Reports, &m.Error,
		); err != nil {
			return nil, err
		}
		m.BoardEnabled = boardEnabled != 0
		out = append(out, m)
	}
	return out, rows.Err()
}

func (c *CrewService) recordCrewRunMetrics(run *crewRun, stage, reportKind, errorText string, endedAt int64) {
	if c == nil || c.store == nil || run == nil {
		return
	}
	run.mu.RLock()
	runID := strings.TrimSpace(run.id)
	crewID := strings.TrimSpace(run.crewID)
	root := strings.TrimSpace(run.root)
	goal := strings.TrimSpace(run.goal)
	started := run.started
	handoffs := len(run.handoffs)
	run.mu.RUnlock()
	if runID == "" {
		return
	}
	metric := CrewRunMetric{
		RunID:        runID,
		CrewID:       crewID,
		Root:         root,
		Goal:         crewStoreSummary(goal),
		Status:       strings.TrimSpace(stage),
		ReportKind:   strings.TrimSpace(reportKind),
		BoardEnabled: !run.boardDisabled,
		StartedAt:    started,
		EndedAt:      endedAt,
		Error:        truncateReportRunes(strings.TrimSpace(errorText), 1000),
		Handoffs:     handoffs,
	}
	if started > 0 && endedAt >= started {
		metric.DurationMs = endedAt - started
	}
	metric.Cost, metric.Tokens = crewRunUsage(run)
	if assignments, err := c.store.ListAssignments(runID); err == nil {
		metric.Attempts = len(assignments)
	}
	if reports, err := c.store.ListReports(runID); err == nil {
		metric.Reports = len(reports)
	}
	run.boardMu.Lock()
	metric.BoardPosts = len(run.board)
	for _, post := range run.board {
		switch normalizeCrewBoardKind(post.Kind) {
		case "progress":
			metric.ProgressPosts++
		case "finding":
			metric.Findings++
		case "failed_hypothesis":
			metric.FailedHypotheses++
		case "blocker":
			metric.Blockers++
		case "request":
			metric.Requests++
		}
	}
	run.boardMu.Unlock()
	_ = c.store.SaveRunMetric(metric)
}

func (c *CrewService) ListCrewRunMetrics(crewID string, limit int) []CrewRunMetric {
	if c == nil || c.store == nil {
		return nil
	}
	list, err := c.store.ListRunMetrics(crewID, limit)
	if err != nil {
		return nil
	}
	return list
}

func summarizeCrewMetrics(metrics []CrewRunMetric) CrewMetricSummary {
	var sum CrewMetricSummary
	sum.Runs = len(metrics)
	if sum.Runs == 0 {
		return sum
	}
	var totalDuration int64
	for _, m := range metrics {
		switch strings.TrimSpace(m.Status) {
		case "done":
			sum.Done++
		case "failed":
			sum.Failed++
		case "stopped":
			sum.Stopped++
		case "needs_review":
			sum.NeedsReview++
		}
		totalDuration += m.DurationMs
		sum.TotalCost += m.Cost
		sum.TotalTokens += m.Tokens
		sum.AvgBoardPosts += float64(m.BoardPosts)
		sum.FailedHypotheses += m.FailedHypotheses
		sum.Blockers += m.Blockers
		sum.Requests += m.Requests
		if m.Attempts > 1 {
			sum.Retries += m.Attempts - 1
		}
	}
	sum.SuccessRate = float64(sum.Done) / float64(sum.Runs)
	sum.AvgDurationMs = float64(totalDuration) / float64(sum.Runs)
	sum.AvgCost = sum.TotalCost / float64(sum.Runs)
	sum.AvgBoardPosts /= float64(sum.Runs)
	return sum
}

func (c *CrewService) CrewMetricSummary(crewID string) CrewMetricSummary {
	return summarizeCrewMetrics(c.ListCrewRunMetrics(crewID, 1000))
}

// CrewBoardComparison summarizes board-on and board-off runs separately for A/B evaluation.
type CrewBoardComparison struct {
	BoardOn  CrewMetricSummary `json:"boardOn"`
	BoardOff CrewMetricSummary `json:"boardOff"`
}

func (c *CrewService) CrewBoardComparison(crewID string) CrewBoardComparison {
	metrics := c.ListCrewRunMetrics(crewID, 5000)
	var on, off []CrewRunMetric
	for _, m := range metrics {
		if m.BoardEnabled {
			on = append(on, m)
		} else {
			off = append(off, m)
		}
	}
	return CrewBoardComparison{
		BoardOn:  summarizeCrewMetrics(on),
		BoardOff: summarizeCrewMetrics(off),
	}
}
