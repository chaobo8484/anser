package main

import (
	"fmt"
	"time"
)

// Run guardrails: per-run cost / token / duration limits for a Crew run, plus automatic
// pause when a node has no model events for a long time. Called periodically by a background
// watchdog goroutine; the core decisions live in enforceCrewGuards for easy unit testing.

const crewGuardTickInterval = 2 * time.Second

// crewRunUsage aggregates cumulative cost and tokens for the lead and all members.
func crewRunUsage(r *crewRun) (cost float64, tokens int) {
	if r == nil {
		return 0, 0
	}
	r.mu.RLock()
	lead := r.lead
	nodes := append([]*crewNode(nil), r.nodes...)
	r.mu.RUnlock()
	add := func(n *crewNode) {
		if n == nil {
			return
		}
		n.mu.Lock()
		cost += n.state.Cost
		tokens += n.state.Tokens
		n.mu.Unlock()
	}
	add(lead)
	for _, n := range nodes {
		add(n)
	}
	return cost, tokens
}

// startCrewGuardWatch starts the guardrail watchdog for a run; it exits when the schedule loop ends.
// ensureCrewGuardWatch starts the watchdog at most once, so prepared runs can defer it until resumed.
func (c *CrewService) ensureCrewGuardWatch(run *crewRun) {
	if c == nil || run == nil || run.done == nil {
		return
	}
	run.guardOnce.Do(func() { c.startCrewGuardWatch(run) })
}

func (c *CrewService) startCrewGuardWatch(run *crewRun) {
	if c == nil || run == nil || run.done == nil || !run.guard.Enabled {
		return
	}
	go func() {
		ticker := time.NewTicker(crewGuardTickInterval)
		defer ticker.Stop()
		for {
			select {
			case <-run.done:
				return
			case <-ticker.C:
				c.enforceCrewGuards(run)
				if run.abortReason() != "" {
					return
				}
			}
		}
	}()
}

// abortReason returns why this run was forcibly ended by a guardrail; empty means not aborted.
func (r *crewRun) abortReason() string {
	if r == nil {
		return ""
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.guardReason
}

// enforceCrewGuards is one guardrail tick: first check the whole run's budget, then whether
// each node still actually executing (active flag with cancel) has made no progress for too long.
func (c *CrewService) enforceCrewGuards(run *crewRun) {
	if c == nil || run == nil || run.abortReason() != "" || !run.guard.Enabled {
		return
	}
	run.mu.RLock()
	lead := run.lead
	run.mu.RUnlock()
	if lead != nil {
		lead.mu.Lock()
		leadStatus := lead.state.Status
		lead.mu.Unlock()
		switch leadStatus {
		case "done", "failed", "stopped", "skipped":
			return
		}
	}
	guard := run.guard
	now := c.now()

	if guard.MaxCostUSD > 0 || guard.MaxTokens > 0 || guard.MaxMinutes > 0 {
		cost, tokens := crewRunUsage(run)
		elapsedMs := now.UnixMilli() - run.started
		var reason string
		switch {
		case guard.MaxCostUSD > 0 && cost >= guard.MaxCostUSD:
			reason = fmt.Sprintf("已触发运行预算上限：累计费用 $%.2f 达到上限 $%.2f", cost, guard.MaxCostUSD)
		case guard.MaxTokens > 0 && tokens >= guard.MaxTokens:
			reason = fmt.Sprintf("已触发运行预算上限：累计 token %d 达到上限 %d", tokens, guard.MaxTokens)
		case guard.MaxMinutes > 0 && elapsedMs >= int64(guard.MaxMinutes)*60_000:
			reason = fmt.Sprintf("已触发运行预算上限：运行时长达到上限 %d 分钟", guard.MaxMinutes)
		}
		if reason != "" {
			c.abortCrewRunForGuard(run, reason)
			return
		}
	}

	if guard.StallMinutes > 0 {
		threshold := int64(guard.StallMinutes) * 60_000
		nowMs := now.UnixMilli()
		run.mu.RLock()
		lead := run.lead
		nodes := append([]*crewNode(nil), run.nodes...)
		run.mu.RUnlock()
		check := func(n *crewNode, isLead bool) {
			if n == nil {
				return
			}
			n.mu.Lock()
			stalled := n.state.Status == "active" && n.cancel != nil &&
				n.lastProgress > 0 && nowMs-n.lastProgress >= threshold
			n.mu.Unlock()
			if stalled {
				c.pauseStalledNode(run, n, isLead, guard.StallMinutes)
			}
		}
		check(lead, true)
		for _, n := range nodes {
			check(n, false)
		}
	}
}

// pauseStalledNode pauses a node with no progress for too long and records the reason in activity.
// Reuses the existing pause / errAgentInterrupted recovery path; the user can continue it after clicking resume.
func (c *CrewService) pauseStalledNode(run *crewRun, n *crewNode, isLead bool, minutes int) bool {
	if run == nil || n == nil {
		return false
	}
	n.mu.Lock()
	if n.state.Status != "active" || n.cancel == nil {
		n.mu.Unlock()
		return false
	}
	n.paused = true
	n.interrupted = true
	n.state.Status = "paused"
	n.pauseNote = fmt.Sprintf("疑似卡住，%d 分钟无进展，已自动暂停", minutes)
	n.state.Activity = n.pauseNote
	n.lastProgress = c.now().UnixMilli()
	cancel := n.cancel
	n.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	c.emitUpdate(run.id)
	return true
}

// abortCrewRunForGuard forcibly ends the whole run for exceeding budget and records a clear reason on the lead.
func (c *CrewService) abortCrewRunForGuard(run *crewRun, reason string) {
	if run == nil || reason == "" {
		return
	}
	run.mu.Lock()
	if run.guardReason != "" {
		run.mu.Unlock()
		return
	}
	run.guardReason = reason
	lead := run.lead
	nodes := append([]*crewNode(nil), run.nodes...)
	runCancel := run.cancel
	run.mu.Unlock()

	now := c.now().UnixMilli()
	mark := func(n *crewNode, isLead bool) {
		if n == nil {
			return
		}
		n.mu.Lock()
		switch n.state.Status {
		case "done", "failed", "stopped", "skipped":
			n.mu.Unlock()
			return
		}
		n.stopped = false
		n.paused = false
		n.interrupted = true
		n.state.Status = "failed"
		n.state.Error = reason
		if isLead {
			n.state.Activity = "已停止（运行保护）"
		} else {
			n.state.Activity = "已停止（预算超限）"
		}
		if n.state.Ended == 0 {
			n.state.Ended = now
		}
		cancel := n.cancel
		n.mu.Unlock()
		abortNodeApproval(n)
		if cancel != nil {
			cancel()
		}
	}
	mark(lead, true)
	for _, n := range nodes {
		mark(n, false)
	}

	run.mu.Lock()
	for i := range run.assignments {
		switch run.assignments[i].Status {
		case "running", "pending", "queued":
			run.assignments[i].Status = "failed"
			if run.assignments[i].Ended == 0 {
				run.assignments[i].Ended = now
			}
		}
	}
	run.mu.Unlock()

	if runCancel != nil {
		runCancel()
	}
	c.appendRunEvent(run, CrewEvent{Kind: "guard_abort", Error: reason})
	c.emitUpdate(run.id)
}
