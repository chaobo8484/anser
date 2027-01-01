package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
)

// Lead-driven Crew scheduling loop.
//
// Unlike the old static DAG executor (execute): a Crew definition only
// describes the team (lead + members). Dispatch happens at runtime — the lead
// decides who gets the next task and gives instructions; members report results
// back to the lead, which decides whether to keep dispatching or wrap up with a
// summary.

// maxLeadRounds is the maximum number of dispatch rounds for the lead, to keep
// the model from delegating endlessly.
const maxLeadRounds = 8

// maxParallelDispatch is the maximum number of parallel members in one
// dispatch_many call.
const maxParallelDispatch = 4

// ACPAdapter runs a single-turn task through an ACP session.
//
// Unlike OpenCodeAdapter (a one-shot CLI process), ACP lets each member use a
// different agent such as opencode / claudecode / codex, matching the Crew
// requirement that members can use different agents.
type ACPAdapter struct{}

func (a *ACPAdapter) Name() string { return "acp" }

func (a *ACPAdapter) Run(ctx context.Context, spec Spec, events chan<- Event) error {
	agent := strings.TrimSpace(spec.Agent)
	if agent == "" {
		agent = defaultAgentID
	}
	handler := &crewPermissionHandler{onRequest: spec.Permission}
	sess, err := acpNewSession(ctx, spec.Workdir, agent, spec.Model, handler, acpClientOptions{
		Subagents:  true,
		MCPServers: spec.MCPServers,
	})
	if err != nil {
		return err
	}
	defer func() { _ = sess.Close() }()
	if spec.Subagents != nil {
		spec.Subagents.set(func(childID string) error {
			return sess.CancelSubagent(childID)
		})
	}
	// Tell upper layers the model the session actually uses: if the requested
	// model is unavailable the session falls back to the agent's default model,
	// and subsequent context-window accounting must be kept under that model.
	if sess.model != "" {
		select {
		case events <- Event{Kind: EventStep, Usage: &Usage{Model: sess.model}}:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return sess.Prompt(ctx, spec.Prompt, events)
}

// crewPermissionHandler handles ACP permission requests.
//
// When onRequest is set, it delegates to the Crew runtime's approval-wait flow
// (the node enters waiting for user approve/deny); without a bound runtime (for
// example the old single-node path or tests) it auto-approves: prefer
// allow_always / allow_once, otherwise pick the first allow-like option.
type crewPermissionHandler struct {
	onRequest func(ctx context.Context, req acpPermissionRequest) (string, error)
}

func (h *crewPermissionHandler) RequestPermission(ctx context.Context, req acpPermissionRequest) (string, error) {
	if h.onRequest != nil {
		return h.onRequest(ctx, req)
	}
	for _, kind := range []string{"allow_always", "allow_once"} {
		for _, o := range req.Options {
			if o.Kind == kind {
				return o.OptionID, nil
			}
		}
	}
	for _, o := range req.Options {
		if strings.Contains(o.Kind, "allow") {
			return o.OptionID, nil
		}
	}
	if len(req.Options) > 0 {
		return req.Options[0].OptionID, nil
	}
	return "", nil
}

// capturingAdapter wraps an Adapter and records its output body text as the
// report.
type capturingAdapter struct {
	inner Adapter
	mu    sync.Mutex
	text  strings.Builder
}

func (a *capturingAdapter) Name() string {
	if a.inner == nil {
		return "capture"
	}
	return a.inner.Name()
}

func (a *capturingAdapter) Run(ctx context.Context, spec Spec, out chan<- Event) error {
	if a.inner == nil {
		return fmt.Errorf("没有配置 agent adapter")
	}
	in := make(chan Event, 64)
	errCh := make(chan error, 1)
	go func() {
		defer close(in)
		errCh <- a.inner.Run(ctx, spec, in)
	}()
	for ev := range in {
		if ev.Kind == EventText && ev.Text != "" {
			a.mu.Lock()
			a.text.WriteString(ev.Text)
			a.mu.Unlock()
		}
		select {
		case out <- ev:
		case <-ctx.Done():
			// Keep draining in so inner cannot block on sending; it exits after
			// ctx is canceled.
			for range in {
			}
			return <-errCh
		}
	}
	return <-errCh
}

func (a *capturingAdapter) Text() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.text.String()
}

func (c *CrewService) crewAdapter() Adapter {
	c.mu.RLock()
	a := c.acpAdapter
	c.mu.RUnlock()
	if a == nil {
		return &ACPAdapter{}
	}
	return a
}

// StartCrew starts a task based on a saved Crew definition.
//
// The lead is the definition's Lead (usually the agent that designed this Crew
// in Build); it decides whether to dispatch or finish by outputting JSON, and
// member reports are collected and returned to the lead.
func (c *CrewService) StartCrew(crewID string, goal string) (string, error) {
	def, err := c.GetCrew(crewID)
	if err != nil {
		return "", err
	}
	goal = strings.TrimSpace(goal)
	if goal == "" {
		return "", fmt.Errorf("任务目标不能为空")
	}
	if len(def.Members) == 0 {
		return "", fmt.Errorf("Crew 没有成员")
	}
	return c.launchCrewRun(def, goal, nil, "")
}

// PrepareCrewRun creates a new Crew run record without executing it.
// The run starts paused (activity "待运行") and only begins when the user resumes it.
func (c *CrewService) PrepareCrewRun(crewID string, goal string) (string, error) {
	def, err := c.GetCrew(crewID)
	if err != nil {
		return "", err
	}
	goal = strings.TrimSpace(goal)
	if goal == "" {
		goal = strings.TrimSpace(def.Description)
	}
	if goal == "" {
		goal = strings.TrimSpace(def.Name)
	}
	if goal == "" {
		return "", fmt.Errorf("任务目标不能为空")
	}
	if len(def.Members) == 0 {
		return "", fmt.Errorf("Crew 没有成员")
	}
	return c.launchCrewRunMode(def, goal, nil, "", crewRunMeta{}, true)
}

// launchCrewRun creates and starts a Crew run; when existing is non-nil it
// reuses the ticket id and starts a new Assignment (recovery/retry).
func (c *CrewService) launchCrewRun(def CrewDef, goal string, existing *crewTicket, recoveryNote string) (string, error) {
	return c.launchCrewRunMeta(def, goal, existing, recoveryNote, crewRunMeta{})
}

func (c *CrewService) launchCrewRunMeta(def CrewDef, goal string, existing *crewTicket, recoveryNote string, meta crewRunMeta) (string, error) {
	return c.launchCrewRunMode(def, goal, existing, recoveryNote, meta, false)
}

func (c *CrewService) launchCrewRunMode(def CrewDef, goal string, existing *crewTicket, recoveryNote string, meta crewRunMeta, prepared bool) (string, error) {
	goal = strings.TrimSpace(goal)
	if goal == "" {
		return "", fmt.Errorf("任务目标不能为空")
	}
	if len(def.Members) == 0 {
		return "", fmt.Errorf("Crew 没有成员")
	}

	leadName := strings.TrimSpace(def.Lead.Name)
	if leadName == "" {
		leadName = "主控"
	}
	leadAgent := strings.TrimSpace(def.Lead.Agent)
	if leadAgent == "" {
		leadAgent = defaultAgentID
	}
	leadModel := c.resolveCrewModel(leadAgent, def.Lead.Model)

	memberModels := make([]string, len(def.Members))
	memberLimits := make([]int, len(def.Members))
	for i, m := range def.Members {
		memberModels[i] = c.resolveCrewModel(m.Agent, firstNonEmpty(
			memberModelFor(def, m),
			c.modelForRole(normalizeRole(m.Role)),
		))
		memberLimits[i] = c.ensureModelContextLimit(m.Agent, memberModels[i])
	}
	leadLimit := c.ensureModelContextLimit(leadAgent, leadModel)
	root := c.crewRoot()
	if existing != nil {
		if oldRoot := strings.TrimSpace(existing.Root); oldRoot != "" {
			root = oldRoot
		}
		if c.liveRunActive(existing.ID) {
			return "", fmt.Errorf("这次运行仍在进行")
		}
		if meta.ThreadID == "" {
			meta.ThreadID = existing.ThreadID
		}
		if meta.SourceID == "" {
			meta.SourceID = existing.SourceID
		}
		if meta.SubscriptionID == "" {
			meta.SubscriptionID = existing.SubscriptionID
		}
		if meta.MandateID == "" {
			meta.MandateID = existing.MandateID
		}
	} else if strings.TrimSpace(meta.Root) != "" {
		root = strings.TrimSpace(meta.Root)
	}

	c.mu.Lock()
	runID := ""
	if existing != nil {
		runID = strings.TrimSpace(existing.ID)
	}
	if runID == "" {
		runID = fmt.Sprintf("run-%d", c.now().Unix())
		for c.runs[runID] != nil || (c.store != nil && c.store.TicketExists(runID)) {
			runID = fmt.Sprintf("run-%d-%d", c.now().Unix(), len(c.runs))
		}
	}
	started := c.now().UnixMilli()

	ctx, cancel := context.WithCancel(context.Background())
	run := &crewRun{
		id:             runID,
		project:        runID,
		crewID:         def.ID,
		goal:           goal,
		root:           root,
		started:        started,
		maxParallel:    1,
		guard:          c.GuardLimits(),
		done:           make(chan struct{}),
		prepared:       prepared,
		leadDef:        CrewLead{Name: leadName, Agent: leadAgent, Model: leadModel},
		cancel:         cancel,
		recoveryNote:   strings.TrimSpace(recoveryNote),
		threadID:       strings.TrimSpace(meta.ThreadID),
		sourceID:       strings.TrimSpace(meta.SourceID),
		subscriptionID: strings.TrimSpace(meta.SubscriptionID),
		mandateID:      strings.TrimSpace(meta.MandateID),
		threadContext:  strings.TrimSpace(meta.ThreadContext),
		boardDisabled:  c.boardDisabled,
		lead: &crewNode{
			id:     runID + "-lead",
			name:   leadName,
			role:   "planner",
			agent:  leadAgent,
			task:   goal,
			model:  leadModel,
			icon:   crewIconForAgent(leadAgent),
			paused: prepared,
			state: RunState{
				Status:       map[bool]string{true: "paused", false: "pending"}[prepared],
				Activity:     map[bool]string{true: "待运行", false: "准备中"}[prepared],
				ContextLimit: leadLimit,
				Started:      started,
			},
		},
	}

	for i, m := range def.Members {
		mid := strings.TrimSpace(m.ID)
		if mid == "" {
			mid = fmt.Sprintf("m%d", i+1)
		}
		name := strings.TrimSpace(m.Name)
		if name == "" {
			name = fmt.Sprintf("成员 %d", i+1)
		}
		run.nodes = append(run.nodes, &crewNode{
			id:    runID + "-" + mid,
			name:  name,
			role:  normalizeRole(m.Role),
			agent: strings.TrimSpace(m.Agent),
			task:  strings.TrimSpace(m.Instructions),
			model: memberModels[i],
			icon:  crewIconForAgent(m.Agent),
			state: RunState{
				Status:       "idle",
				Activity:     "待命",
				ContextLimit: memberLimits[i],
			},
		})
	}

	// The lead uses a separate worktree/temp workspace so it cannot accidentally
	// modify the user's repository.
	if lws, lerr := NewWorkspace(run.root, runID, "lead"); lerr == nil {
		run.leadWorkspace = lws
	} else {
		log.Printf("acp: 创建 lead 隔离工作区失败，退回项目目录: %v", lerr)
	}

	c.loadCrewBoard(run)
	_ = c.beginRunTicketWithExisting(run, "crew", def, existing)

	c.runs[runID] = run
	c.active = runID
	c.mu.Unlock()

	c.emitUpdate(runID)
	if existing != nil {
		c.appendRunEvent(run, CrewEvent{
			Kind:     "run_resumed",
			Node:     run.lead.id,
			NodeName: leadName,
			Reason:   run.recoveryNote,
		})
	} else {
		c.appendRunEvent(run, CrewEvent{
			Kind:     "run_started",
			Node:     run.lead.id,
			NodeName: leadName,
			Reason:   goal,
		})
	}
	// Board first: a new run seeds the team board with a system message holding
	// the goal and team roster, so members can collaborate around the same
	// shared context once they start.
	if !run.boardDisabled {
		run.boardMu.Lock()
		empty := len(run.board) == 0
		run.boardMu.Unlock()
		if empty {
			seed := fmt.Sprintf("本次目标：%s\n团队：%s", goal, crewMemberRoster(def))
			_, _ = c.postCrewBoard(run, nil, "update", seed, "")
		}
	}
	if !prepared {
		c.ensureCrewGuardWatch(run)
	}
	go c.executeCrew(ctx, run, def)
	return runID, nil
}

type crewDispatchJob struct {
	idx           int
	memberName    string
	memberID      string
	instruction   string
	writes        []string
	dispatchRound int
	parallel      bool
}

type crewDispatchResult struct {
	job    crewDispatchJob
	report string
	branch string
	commit string
	err    error
}

// checkParallelWriteConflicts checks before dispatch whether the write paths
// declared by the lead conflict. Pre-check only runs when both sides declare
// writes; otherwise actual overlapping commits provide the fallback check.
func checkParallelWriteConflicts(newJobs []crewDispatchJob, active map[int]crewDispatchJob) string {
	for i := 0; i < len(newJobs); i++ {
		for j := i + 1; j < len(newJobs); j++ {
			a, b := newJobs[i], newJobs[j]
			if len(a.writes) == 0 || len(b.writes) == 0 {
				continue
			}
			if hits := Conflicts(a.writes, b.writes); len(hits) > 0 {
				return fmt.Sprintf("成员 %s 与 %s 声明的写入路径冲突（%s）",
					a.memberName, b.memberName, strings.Join(hits, "、"))
			}
		}
	}
	idxs := make([]int, 0, len(active))
	for idx := range active {
		idxs = append(idxs, idx)
	}
	sort.Ints(idxs)
	for _, job := range newJobs {
		if len(job.writes) == 0 {
			continue
		}
		for _, idx := range idxs {
			running := active[idx]
			if len(running.writes) == 0 {
				continue
			}
			if hits := Conflicts(job.writes, running.writes); len(hits) > 0 {
				return fmt.Sprintf("成员 %s 与正在执行的 %s 声明的写入路径冲突（%s）",
					job.memberName, running.memberName, strings.Join(hits, "、"))
			}
		}
	}
	return ""
}

// runningMembersNote lists still-running members to the lead so it does not
// dispatch to them again or finish too early.
func runningMembersNote(active map[int]crewDispatchJob) string {
	if len(active) == 0 {
		return ""
	}
	idxs := make([]int, 0, len(active))
	for idx := range active {
		idxs = append(idxs, idx)
	}
	sort.Ints(idxs)
	lines := make([]string, 0, len(active))
	for _, idx := range idxs {
		job := active[idx]
		lines = append(lines, fmt.Sprintf("- %s（id=%s）：仍在执行，尚未回报。", job.memberName, job.memberID))
	}
	return strings.Join(lines, "\n")
}

// executeCrew is the lead's batch scheduling loop (Message Board first).
//
// The lead makes one dispatch decision at the start of each batch and then
// waits for all members in the batch to finish. While running, members
// collaborate directly via post_board/read_board and ask_agent on the team
// board instead of calling back to the lead after each report. Only after the
// whole batch finishes and the goal is still unmet is the lead called again to
// decide the next batch or wrap up.
func (c *CrewService) executeCrew(ctx context.Context, run *crewRun, def CrewDef) {
	inFlight := map[int]crewDispatchJob{}
	completed := make(chan crewDispatchResult, maxParallelDispatch)
	var jobsWG sync.WaitGroup

	defer func() {
		if run.done != nil {
			close(run.done)
		}
		if len(inFlight) > 0 {
			run.mu.RLock()
			cancelRun := run.cancel
			run.mu.RUnlock()
			if cancelRun != nil {
				cancelRun()
			}
		}
		// Wait for members still wrapping up before recording the end state and
		// cleaning temp worktrees: avoids deleting while still writing, and keeps
		// member events from being appended after run_ended.
		jobsWG.Wait()
		run.mu.RLock()
		lead := run.lead
		root := run.root
		run.mu.RUnlock()
		if lead != nil {
			lead.mu.Lock()
			if lead.state.Ended == 0 {
				lead.state.Ended = c.now().UnixMilli()
			}
			// Do not leave the lead in active when the loop exits abnormally (e.g.
			// ctx canceled).
			if lead.state.Status == "active" || lead.state.Status == "pending" {
				lead.state.Status = "failed"
				if ctx.Err() != nil {
					lead.state.Activity = "已停止"
					if lead.state.Error == "" {
						lead.state.Error = "运行已停止"
					}
				} else {
					lead.state.Activity = "未完成"
					if lead.state.Error == "" {
						lead.state.Error = "调度循环提前结束"
					}
				}
			}
			lead.mu.Unlock()
		}
		c.logRunEnded(run)
		removeRunWorktrees(root, run.id)
		run.mu.RLock()
		mergeStatus, mergeBranch, accepted := run.mergeStatus, run.mergeBranch, run.accepted
		run.mu.RUnlock()
		// Failed/stopped runs without an acceptable merge result keep no temp
		// branches; needs_review keeps its branch so the user can inspect or
		// merge manually.
		if !accepted && !(mergeStatus == "done" && mergeBranch != "") && mergeStatus != "needs_review" {
			deleteRunBranches(root, run.id)
		}
		c.emitUpdate(run.id)
	}()

	var history strings.Builder
	leadWorkdir := func() string {
		run.mu.RLock()
		lws := run.leadWorkspace
		run.mu.RUnlock()
		if lws != nil && strings.TrimSpace(lws.Dir) != "" {
			return lws.Dir
		}
		return run.root
	}
	startJob := func(job crewDispatchJob) {
		inFlight[job.idx] = job
		jobsWG.Add(1)
		go func(job crewDispatchJob) {
			defer jobsWG.Done()
			report, branch, commit, err := c.dispatchCrewMember(ctx, run, def, job.idx, job.instruction)
			completed <- crewDispatchResult{job: job, report: report, branch: branch, commit: commit, err: err}
		}(job)
	}
	processResult := func(res crewDispatchResult) {
		delete(inFlight, res.job.idx)
		node := run.nodes[res.job.idx]
		if run.lead != nil {
			c.emitCrewHandoff(run, node.id, run.lead.id, "回报")
		}
		reportForLead := compactCrewReportForLead(res.report, "")
		if rel := c.saveCrewReport(run, node, res.report); rel != "" {
			reportForLead = compactCrewReportForLead(res.report, rel)
		}
		c.autoPostNodeResult(run, node, res.report, res.err)
		verb := "你派发给 "
		if res.job.parallel {
			verb = "你并行派发给 "
		}
		history.WriteString(fmt.Sprintf(
			"\n[第 %d 轮] %s%s（id=%s）的指令：%s\n%s 的回报：\n%s\n",
			res.job.dispatchRound+1, verb, res.job.memberName, res.job.memberID,
			res.job.instruction, res.job.memberName, reportForLead))
		if res.branch != "" || res.commit != "" {
			history.WriteString(fmt.Sprintf("分支：%s 提交：%s\n", res.branch, res.commit))
		}
		if res.err != nil && strings.TrimSpace(res.report) == "" {
			history.WriteString("（该成员执行失败，没有产出回报。）\n")
		}
		if run.lead != nil {
			if len(inFlight) > 0 {
				c.setCrewNodeState(run, run.lead, "active", fmt.Sprintf("成员协作中（%d 位）", len(inFlight)))
			} else {
				c.setCrewNodeState(run, run.lead, "active", "汇总回报")
			}
		}
	}
	waitOne := func() bool {
		select {
		case <-ctx.Done():
			return false
		case res := <-completed:
			processResult(res)
			for {
				select {
				case more := <-completed:
					processResult(more)
				default:
					return true
				}
			}
		}
	}
	drainAll := func() bool {
		for len(inFlight) > 0 {
			if !waitOne() {
				return false
			}
		}
		return true
	}

	for round := 0; round <= maxLeadRounds; round++ {
		if ctx.Err() != nil {
			return
		}
		finalOnly := round >= maxLeadRounds
		if len(inFlight) > 0 {
			// Board first: once a batch of members starts, wait for the whole
			// batch to finish before calling the lead again; no per-report callbacks.
			c.setCrewNodeState(run, run.lead, "active", fmt.Sprintf("成员协作中（%d 位）", len(inFlight)))
			if !drainAll() {
				return
			}
		}
		if ctx.Err() != nil {
			return
		}
		var text string
		for {
			if !c.waitWhilePaused(ctx, run.lead) {
				return
			}
			guidance := takeNodeMessages(run.lead)
			c.syncLeadReports(run)
			running := runningMembersNote(inFlight)
			prompt := buildLeadPrompt(def, run, run.goal, strings.TrimSpace(history.String()), finalOnly, guidance, running)
			run.lead.mu.Lock()
			leadModel := run.lead.model
			run.lead.mu.Unlock()
			if strings.TrimSpace(leadModel) == "" {
				leadModel = run.leadDef.Model
			}
			leadText, err := c.runCrewAgent(ctx, run, run.lead, Spec{
				Agent:   run.leadDef.Agent,
				Model:   leadModel,
				Prompt:  prompt,
				Workdir: leadWorkdir(),
				Title:   def.Name + " · lead",
			})
			if err == nil {
				text = leadText
				// This round is only a decision, not the end of the whole run;
				// restore active so snapshots do not report completion early.
				c.setCrewNodeState(run, run.lead, "active", "处理回报")
				break
			}
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, errAgentInterrupted) {
				_, stopped := nodeStoppedOrPaused(run.lead)
				if stopped {
					return
				}
				continue
			}
			paused, stopped := nodeStoppedOrPaused(run.lead)
			if stopped {
				return
			}
			if paused {
				continue
			}
			if len(inFlight) > 0 {
				run.mu.RLock()
				cancelRun := run.cancel
				run.mu.RUnlock()
				if cancelRun != nil {
					cancelRun()
				}
				jobsWG.Wait()
			}
			c.finishCrewRun(run, "", err)
			return
		}

		action := parseLeadAction(text)
		switch action.Action {
		case "dispatch_many":
			if finalOnly {
				ans := strings.TrimSpace(action.Answer)
				if ans == "" {
					ans = strings.TrimSpace(text)
				}
				c.finishLeadCrewRun(run, ans)
				return
			}
			if len(action.Tasks) == 0 {
				history.WriteString(fmt.Sprintf(
					"\n[第 %d 轮] 并行派发失败：tasks 不能为空。请给出 tasks 列表，或使用单个 dispatch。\n", round+1))
				continue
			}
			if len(action.Tasks) > maxParallelDispatch {
				history.WriteString(fmt.Sprintf(
					"\n[第 %d 轮] 并行派发失败：单次最多派发给 %d 个成员（收到 %d 个任务）。请拆成多轮。\n",
					round+1, maxParallelDispatch, len(action.Tasks)))
				continue
			}
			if len(inFlight)+len(action.Tasks) > maxParallelDispatch {
				history.WriteString(fmt.Sprintf(
					"\n[第 %d 轮] 并行派发失败：同时最多 %d 位成员在执行（已有 %d 位，追加 %d 位）。请等待回报后再派发。\n",
					round+1, maxParallelDispatch, len(inFlight), len(action.Tasks)))
				continue
			}
			jobs := make([]crewDispatchJob, 0, len(action.Tasks))
			seenIdx := map[int]bool{}
			bad := ""
			for _, t := range action.Tasks {
				idx := findCrewMember(def, t.Member)
				if idx < 0 {
					bad = fmt.Sprintf("没有找到成员 %q", t.Member)
					break
				}
				if seenIdx[idx] {
					bad = fmt.Sprintf("同一批里不能重复派发给成员 %q", t.Member)
					break
				}
				if _, busy := inFlight[idx]; busy {
					bad = fmt.Sprintf("成员 %q 正在执行，等它回报后再派发", t.Member)
					break
				}
				seenIdx[idx] = true
				instr := strings.TrimSpace(t.Instruction)
				if instr == "" {
					instr = run.goal
				}
				jobs = append(jobs, crewDispatchJob{
					idx:           idx,
					memberName:    def.Members[idx].Name,
					memberID:      memberIDAt(def, idx),
					instruction:   instr,
					writes:        normalizeWriteDecls(t.Writes),
					dispatchRound: round,
					parallel:      true,
				})
			}
			if bad == "" {
				bad = checkParallelWriteConflicts(jobs, inFlight)
			}
			if bad != "" {
				history.WriteString(fmt.Sprintf(
					"\n[第 %d 轮] 并行派发失败：%s。可选成员：%s。并行任务不能修改同一批文件，请调整 writes 或改成先后派发。\n",
					round+1, bad, crewMemberRoster(def)))
				continue
			}

			if run.lead != nil {
				c.setCrewNodeState(run, run.lead, "active", fmt.Sprintf("成员协作中（%d 位）", len(inFlight)+len(jobs)))
				for _, job := range jobs {
					c.emitCrewHandoff(run, run.lead.id, run.nodes[job.idx].id, job.instruction)
				}
			}
			for _, job := range jobs {
				startJob(job)
			}
			continue

		case "dispatch":
			if finalOnly {
				ans := strings.TrimSpace(action.Answer)
				if ans == "" {
					ans = strings.TrimSpace(text)
				}
				c.finishLeadCrewRun(run, ans)
				return
			}
			idx := findCrewMember(def, action.Member)
			if idx < 0 {
				history.WriteString(fmt.Sprintf(
					"\n[第 %d 轮] 派发失败：没有找到成员 %q。可选成员：%s。请从名单里选一个。\n",
					round+1, action.Member, crewMemberRoster(def)))
				continue
			}
			if _, busy := inFlight[idx]; busy {
				history.WriteString(fmt.Sprintf(
					"\n[第 %d 轮] 派发失败：成员 %q 正在执行，等它回报后再派发。\n", round+1, action.Member))
				continue
			}
			if len(inFlight)+1 > maxParallelDispatch {
				history.WriteString(fmt.Sprintf(
					"\n[第 %d 轮] 派发失败：同时最多 %d 位成员在执行（已有 %d 位）。请等待回报后再派发。\n",
					round+1, maxParallelDispatch, len(inFlight)))
				continue
			}
			member := def.Members[idx]
			instruction := strings.TrimSpace(action.Instruction)
			if instruction == "" {
				instruction = run.goal
			}
			job := crewDispatchJob{
				idx:           idx,
				memberName:    member.Name,
				memberID:      memberIDAt(def, idx),
				instruction:   instruction,
				writes:        normalizeWriteDecls(action.Writes),
				dispatchRound: round,
			}
			if bad := checkParallelWriteConflicts([]crewDispatchJob{job}, inFlight); bad != "" {
				history.WriteString(fmt.Sprintf(
					"\n[第 %d 轮] 派发失败：%s。并行任务不能修改同一批文件，请调整 writes 或等正在执行的成员回报后再派发。\n",
					round+1, bad))
				continue
			}
			if run.lead != nil {
				c.setCrewNodeState(run, run.lead, "active", fmt.Sprintf("成员协作中（%d 位）", len(inFlight)+1))
				// Connection pulse: the lead dispatches a task to a member.
				c.emitCrewHandoff(run, run.lead.id, run.nodes[idx].id, instruction)
			}
			startJob(job)
			continue

		case "finish", "done", "":
			ans := strings.TrimSpace(action.Answer)
			if ans == "" {
				ans = strings.TrimSpace(text)
			}
			if len(inFlight) > 0 {
				names := make([]string, 0, len(inFlight))
				for _, job := range inFlight {
					names = append(names, job.memberName)
				}
				sort.Strings(names)
				history.WriteString(fmt.Sprintf(
					"\n[第 %d 轮] 还有 %d 位成员在执行：%s。等他们回报后再总结。\n",
					round+1, len(inFlight), strings.Join(names, "、")))
				continue
			}
			c.finishLeadCrewRun(run, ans)
			return

		default:
			// The model returned an unrecognized action: treat the text as the
			// final answer and wrap up to avoid spinning.
			ans := strings.TrimSpace(action.Answer)
			if ans == "" {
				ans = strings.TrimSpace(text)
			}
			if len(inFlight) > 0 {
				names := make([]string, 0, len(inFlight))
				for _, job := range inFlight {
					names = append(names, job.memberName)
				}
				sort.Strings(names)
				history.WriteString(fmt.Sprintf(
					"\n[第 %d 轮] 还有 %d 位成员在执行：%s。等他们回报后再总结。\n",
					round+1, len(inFlight), strings.Join(names, "、")))
				continue
			}
			c.finishLeadCrewRun(run, ans)
			return
		}
	}
}

// runCrewAgent runs one agent turn for a node, maintains state, and returns the
// text output.
func (c *CrewService) runCrewAgent(ctx context.Context, run *crewRun, n *crewNode, spec Spec) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	abortNodeApproval(n)
	if strings.TrimSpace(spec.Model) != "" {
		c.ensureModelContextLimit(spec.Agent, spec.Model)
	}

	n.mu.Lock()
	prevCost := n.state.Cost
	prevTokens := n.state.Tokens
	prevContext := n.state.Context
	prevContextUsed := n.state.ContextUsed
	prevContextLimit := n.state.ContextLimit
	prevTimeline := append([]CrewTimelineStep(nil), n.timeline...)
	modelForTurn := strings.TrimSpace(spec.Model)
	if modelForTurn == "" {
		modelForTurn = strings.TrimSpace(n.model)
	}
	if known := c.ModelContextLimit(modelForTurn); known > 0 {
		prevContextLimit = known
		if prevContextUsed > 0 {
			prevContext = contextFraction(prevContextUsed, known)
		}
	} else if modelForTurn != strings.TrimSpace(n.model) ||
		(n.state.Model != "" && n.state.Model != modelForTurn) {
		// After a model switch the old model's context window must not carry
		// over; if unknown keep it 0 until the new model reports usage_update.
		prevContextLimit = 0
		prevContext = 0
	}
	started := n.state.Started
	n.lastSpec = spec
	n.hasLastSpec = true
	if wd := strings.TrimSpace(spec.Workdir); wd != "" {
		n.lastWorkdir = wd
	}
	n.paused = false
	n.stopped = false
	n.interrupted = false
	n.pauseNote = ""
	n.lastProgress = c.now().UnixMilli()
	subagents := &SubagentController{}
	n.subagentCtrl = subagents
	spec.Subagents = subagents
	defer func() {
		subagents.set(nil)
		n.mu.Lock()
		if n.subagentCtrl == subagents {
			n.subagentCtrl = nil
		}
		n.mu.Unlock()
	}()
	n.state = RunState{
		Status:       "active",
		Activity:     "启动中",
		Context:      prevContext,
		ContextLimit: prevContextLimit,
		Model:        modelForTurn,
		Started:      started,
		Cost:         prevCost,
		Tokens:       prevTokens,
	}
	if n.state.Started == 0 {
		n.state.Started = c.now().UnixMilli()
	}
	n.mu.Unlock()
	c.emitUpdate(run.id)

	turnCtx, cancel := context.WithCancel(ctx)
	n.mu.Lock()
	n.cancel = cancel
	n.mu.Unlock()
	defer func() {
		cancel()
		n.mu.Lock()
		n.cancel = nil
		n.mu.Unlock()
		// If an approval is still pending when this turn ends (connection
		// failure, context cancellation, etc.), release the waiting ACP
		// permission callback with a deny.
		abortNodeApproval(n)
	}()

	run.mu.RLock()
	isLead := run.lead == n
	run.mu.RUnlock()

	cap := &capturingAdapter{inner: c.crewAdapter()}
	lastLoggedStatus := ""
	lastLoggedActivity := ""
	loggedTools := 0
	loggedSubagents := map[string]string{}
	runner := &NodeRunner{
		Adapter:        cap,
		ContextLimit:   prevContextLimit,
		InitialContext: prevContext,
		OnUpdate: func(st RunState) {
			st.Cost += prevCost
			st.Tokens += prevTokens
			if started != 0 {
				st.Started = started
			}
			// The end of one lead reply does not mean the whole Crew run is over:
			// NodeRunner marks the node done every turn, but for the lead keep it
			// active here so executeCrew's finishCrewRun sets the final state
			// uniformly, avoiding snapshots that show completion too early.
			if isLead && st.Status == "done" {
				st.Status = "active"
				st.Activity = "处理回报"
			}
			n.mu.Lock()
			if n.interrupted && st.Model != "" && st.Model != n.model {
				// A turn interrupted by pause/stop or model switch may still end
				// with an event reporting the old model; do not let it overwrite
				// the new model we just switched to.
				st.Model = n.model
			}
			if st.Model != "" && st.Model != n.model {
				// The agent fell back to an actually available model: from now on
				// request and display the node under that model, and account the
				// context window to that model as well.
				n.model = st.Model
			}
			limitModel := n.model
			cancelFn := n.cancel
			n.state = st
			n.timeline = mergeCrewTimeline(prevTimeline, st.Timeline)
			n.cancel = cancelFn
			if st.Status == "active" {
				n.lastProgress = c.now().UnixMilli()
			}
			n.mu.Unlock()
			if st.ContextLimit > 0 && strings.TrimSpace(limitModel) != "" {
				c.rememberModelContextLimit(limitModel, st.ContextLimit)
				// Other nodes using the same model (especially members not yet
				// scheduled) also get the window size, so every card shows
				// "used / window" rather than only the current node.
				c.applyModelContextLimit(run, limitModel, st.ContextLimit)
			}
			if st.Status != lastLoggedStatus || st.Activity != lastLoggedActivity {
				lastLoggedStatus, lastLoggedActivity = st.Status, st.Activity
				c.appendRunEvent(run, CrewEvent{
					Kind:     "node_update",
					Node:     n.id,
					NodeName: n.name,
					Status:   st.Status,
					Activity: st.Activity,
					Error:    st.Error,
					Tokens:   st.Tokens,
					Cost:     st.Cost,
				})
			}
			for ; loggedTools < len(st.Timeline); loggedTools++ {
				step := st.Timeline[loggedTools]
				c.appendRunEvent(run, CrewEvent{
					Kind:     "tool",
					Node:     n.id,
					NodeName: n.name,
					Tool:     step.Tool,
					Activity: step.Activity,
					Detail:   step.Detail,
				})
			}
			for _, sa := range st.Subagents {
				sig := sa.Status + "|" + sa.Activity
				if loggedSubagents[sa.ID] == sig {
					continue
				}
				loggedSubagents[sa.ID] = sig
				c.appendRunEvent(run, CrewEvent{
					Kind:     "subagent",
					Node:     n.id,
					NodeName: n.name,
					Subagent: sa.ID,
					Status:   sa.Status,
					Activity: sa.Activity,
					Error:    sa.Error,
					Text:     sa.Name,
				})
			}
			c.emitUpdate(run.id)
		},
	}

	if len(spec.MCPServers) == 0 && run != nil && n != nil {
		if base := activeGatewayURL(); base != "" && run.id != "" && n.id != "" {
			spec.MCPServers = []any{map[string]any{
				"type":    "http",
				"name":    "anser-crew",
				"url":     strings.TrimRight(base, "/") + "/crew-mcp/" + run.id + "/" + n.id,
				"headers": []any{},
			}}
		}
	}
	spec.Permission = func(ctx context.Context, req acpPermissionRequest) (string, error) {
		return c.awaitCrewPermission(ctx, run, n, req, spec.Workdir)
	}
	err := runner.Run(turnCtx, spec)
	if reason := run.abortReason(); reason != "" {
		n.mu.Lock()
		n.stopped = false
		n.paused = false
		n.interrupted = true
		n.state.Status = "failed"
		n.state.Error = reason
		n.state.Activity = "已停止（运行保护）"
		if n.state.Ended == 0 {
			n.state.Ended = c.now().UnixMilli()
		}
		n.mu.Unlock()
		c.emitUpdate(run.id)
		return cap.Text(), errors.New(reason)
	}
	if err != nil {
		n.mu.Lock()
		interrupted := n.interrupted
		n.interrupted = false
		pausedActivity := "已暂停"
		if strings.TrimSpace(n.pauseNote) != "" {
			pausedActivity = n.pauseNote
		}
		if ctx.Err() != nil {
			if n.stopped {
				n.state.Status = "stopped"
				n.state.Activity = "已停止"
				n.state.Error = ""
			} else if n.paused {
				n.state.Status = "paused"
				n.state.Activity = pausedActivity
				n.state.Error = ""
			} else if n.state.Status == "failed" {
				n.state.Activity = "已停止"
				n.state.Error = "已停止"
			}
		} else if n.stopped {
			n.state.Status = "stopped"
			n.state.Activity = "已停止"
			n.state.Error = ""
		} else if n.paused {
			n.state.Status = "paused"
			n.state.Activity = pausedActivity
			n.state.Error = ""
		} else if interrupted {
			// A quick resume already happened: the previous turn was canceled by
			// Steer but is not a failure; let the outer loop restart this turn.
			n.state.Status = "active"
			n.state.Activity = "继续执行"
			n.state.Error = ""
		}
		n.mu.Unlock()
		c.emitUpdate(run.id)
		if interrupted && ctx.Err() == nil {
			return cap.Text(), errAgentInterrupted
		}
	}
	return cap.Text(), err
}

// applyModelContextLimit propagates a newly reported model context window to
// other nodes in the same run that use the same model, so member cards have the
// window size the lead learned before they start.
func (c *CrewService) applyModelContextLimit(run *crewRun, model string, limit int) {
	if run == nil || model == "" || limit <= 0 {
		return
	}
	run.mu.RLock()
	nodes := append([]*crewNode(nil), run.nodes...)
	lead := run.lead
	run.mu.RUnlock()

	all := append(nodes, lead)
	for _, n := range all {
		if n == nil {
			continue
		}
		n.mu.Lock()
		sameModel := n.model == model
		if sameModel && n.state.ContextLimit != limit {
			n.state.ContextLimit = limit
			if n.state.ContextUsed > 0 {
				n.state.Context = contextFraction(n.state.ContextUsed, limit)
			}
		}
		n.mu.Unlock()
	}
}

// dispatchCrewMember dispatches one instruction to a member, waits for it to
// finish, and collects its report. The workspace is cleaned up before
// returning; the branch left by the commit is kept for merge and accept after
// the run ends.
func (c *CrewService) dispatchCrewMember(
	ctx context.Context,
	run *crewRun,
	def CrewDef,
	idx int,
	instruction string,
) (report string, branch string, commit string, err error) {
	member := def.Members[idx]
	if member.Name == "" {
		member.Name = fmt.Sprintf("成员 %d", idx+1)
	}
	node := run.nodes[idx]

	start := c.now().UnixMilli()
	node.mu.Lock()
	prevCost := node.state.Cost
	prevTokens := node.state.Tokens
	started := node.state.Started
	// Once determined, the task description never changes: it defaults to the
	// responsibility description in the Crew definition; only when that is empty
	// does it record the lead's first dispatch instruction, and later dispatches
	// do not overwrite it, so the task shown in the detail panel stays stable
	// until the Crew definition is edited in Build.
	if strings.TrimSpace(node.task) == "" {
		node.task = instruction
	}
	node.report = ""
	node.branch = ""
	node.commit = ""
	node.state = RunState{Status: "active", Activity: "准备工作区", Started: started, Cost: prevCost, Tokens: prevTokens}
	node.pauseNote = ""
	node.lastProgress = 0
	if node.state.Started == 0 {
		node.state.Started = start
	}
	node.mu.Unlock()
	c.emitUpdate(run.id)

	run.mu.Lock()
	run.assignments = append(run.assignments, CrewAssignment{
		ID:          fmt.Sprintf("a%d", len(run.assignments)+1),
		WorkerID:    memberIDAt(def, idx),
		WorkerName:  member.Name,
		Instruction: instruction,
		Status:      "running",
		Started:     start,
	})
	assignIdx := len(run.assignments) - 1
	run.mu.Unlock()

	failAssignment := func(reportText string, cause error) {
		ended := c.now().UnixMilli()
		node.mu.Lock()
		if node.state.Status != "failed" {
			node.state.Status = "failed"
			node.state.Activity = "未完成"
			if node.state.Error == "" && cause != nil {
				node.state.Error = cause.Error()
			}
		}
		node.report = reportText
		node.state.Ended = ended
		node.mu.Unlock()
		run.mu.Lock()
		if assignIdx >= 0 && assignIdx < len(run.assignments) {
			a := &run.assignments[assignIdx]
			a.Status = "failed"
			a.Report = reportText
			a.Ended = ended
		}
		run.mu.Unlock()
		c.emitUpdate(run.id)
	}

	finishStopped := func() (string, string, string, error) {
		stoppedReport := "已被用户停止"
		ended := c.now().UnixMilli()
		node.mu.Lock()
		node.report = stoppedReport
		node.state.Status = "stopped"
		node.state.Activity = "已停止"
		node.state.Error = ""
		node.state.Ended = ended
		node.mu.Unlock()
		run.mu.Lock()
		if assignIdx >= 0 && assignIdx < len(run.assignments) {
			a := &run.assignments[assignIdx]
			a.Status = "stopped"
			a.Report = stoppedReport
			a.Ended = ended
		}
		run.mu.Unlock()
		c.emitUpdate(run.id)
		return stoppedReport, "", "", nil
	}

	attempt := assignIdx + 1
	ws, werr := NewWorkspace(run.root, run.id, fmt.Sprintf("m%d-a%d", idx+1, attempt))
	if werr != nil {
		report = "工作区创建失败：" + werr.Error()
		failAssignment(report, werr)
		return report, "", "", werr
	}
	// Whether committed, failed, or stopped, the workspace is no longer needed;
	// the branch is kept for merge when the run ends.
	defer ws.Cleanup(false)

	var text string
	var rerr error
	for {
		if !c.waitWhilePaused(ctx, node) {
			if ctx.Err() != nil {
				return "", "", "", ctx.Err()
			}
			return finishStopped()
		}
		guidance := takeNodeMessages(node)
		prompt := buildMemberPrompt(member, run.goal, instruction, guidance, crewMemberRoster(def), !run.boardDisabled)
		if note := crewRecoveryNoteFor(run); note != "" {
			prompt += "\n## 恢复提示\n\n" + note + "\n"
		}
		if ctx := crewThreadContextFor(run); ctx != "" {
			prompt += "\n## 线程上下文（之前的工作与讨论，供参考）\n\n" + ctx + "\n"
		}
		if board, incremental := consumeCrewBoardDigest(run, node, 12); board != "" {
			title := "## 团队黑板（其他成员的进展、发现与失败假设，供参考）"
			if incremental {
				title = "## 团队黑板新消息（其他成员的最新进展与发现）"
			}
			prompt += "\n" + title + "\n\n" + board + "\n"
		}
		text, rerr = c.runCrewAgent(ctx, run, node, Spec{
			Agent:   member.Agent,
			Model:   node.model,
			Prompt:  prompt,
			Workdir: ws.Dir,
			Title:   def.Name + " · " + member.Name,
		})
		if rerr == nil {
			break
		}
		if ctx.Err() != nil {
			break
		}
		if errors.Is(rerr, errAgentInterrupted) {
			_, stopped := nodeStoppedOrPaused(node)
			if stopped {
				return finishStopped()
			}
			continue
		}
		paused, stopped := nodeStoppedOrPaused(node)
		if stopped {
			return finishStopped()
		}
		if paused {
			continue
		}
		break
	}
	if rerr != nil {
		if ctx.Err() != nil {
			report = "已停止：" + rerr.Error()
			failAssignment(report, rerr)
			return report, "", "", rerr
		}
		report = "执行失败：" + rerr.Error()
		failAssignment(report, rerr)
		return report, "", "", rerr
	}

	report = strings.TrimSpace(text)
	if report == "" {
		report = "已完成（成员没有输出文字汇报）。"
	}

	var changedFiles []string
	cr, cerr := CommitWorkspace(ws, member.Name)
	if cerr != nil {
		report += "\n提交改动失败：" + cerr.Error()
		failAssignment(report, cerr)
		return report, "", "", cerr
	}
	if cr.Committed {
		branch, commit = ws.Branch, cr.SHA
		changedFiles = branchChangedFiles(ws, branch)
	}

	ended := c.now().UnixMilli()
	node.mu.Lock()
	node.branch = branch
	node.commit = commit
	node.report = report
	node.state.Status = "done"
	node.state.Activity = "已回报 lead"
	node.state.Error = ""
	node.state.Ended = ended
	node.mu.Unlock()

	run.mu.Lock()
	if assignIdx >= 0 && assignIdx < len(run.assignments) {
		a := &run.assignments[assignIdx]
		a.Status = "done"
		a.Report = report
		a.Branch = branch
		a.Commit = commit
		a.ChangedFiles = changedFiles
		a.Ended = ended
	}
	run.mu.Unlock()
	c.emitUpdate(run.id)
	return report, branch, commit, nil
}

func (c *CrewService) setCrewNodeState(run *crewRun, n *crewNode, status, activity string) {
	n.mu.Lock()
	n.state.Status = status
	n.state.Activity = activity
	n.mu.Unlock()
	c.emitUpdate(run.id)
}

// logRunEnded writes a run_ended event once before the run state becomes
// externally visible.
func (c *CrewService) logRunEnded(run *crewRun) {
	if run == nil {
		return
	}
	run.mu.Lock()
	if run.endedLogged {
		run.mu.Unlock()
		return
	}
	run.endedLogged = true
	lead := run.lead
	run.mu.Unlock()
	if lead == nil {
		return
	}
	lead.mu.Lock()
	status, errorText, activity, report := lead.state.Status, lead.state.Error, lead.state.Activity, lead.report
	lead.mu.Unlock()
	c.appendRunEvent(run, CrewEvent{
		Kind:     "run_ended",
		Node:     lead.id,
		NodeName: lead.name,
		Status:   status,
		Activity: activity,
		Error:    errorText,
		Text:     report,
	})
	c.finalizeCrewTicket(run)
	c.archiveRun(run)
}

// finishCrewRun applies the lead's final summary to the run state.
func (c *CrewService) finishCrewRun(run *crewRun, answer string, cause error) {
	answer = strings.TrimSpace(answer)
	if cause != nil {
		if answer == "" {
			answer = "执行失败：" + cause.Error()
		}
	} else if answer == "" {
		answer = "任务已完成（lead 没有给出总结）。"
	}

	run.mu.Lock()
	run.finalAnswer = answer
	lead := run.lead
	run.mu.Unlock()

	if lead != nil {
		ended := c.now().UnixMilli()
		lead.mu.Lock()
		lead.report = answer
		lead.state.Ended = ended
		if cause != nil {
			lead.state.Status = "failed"
			lead.state.Activity = "执行失败"
			lead.state.Error = cause.Error()
		} else {
			lead.state.Status = "done"
			lead.state.Activity = "已完成"
			lead.state.Error = ""
		}
		lead.mu.Unlock()
	}
	c.logRunEnded(run)
	c.emitUpdate(run.id)
}

/* ------------------------------------------------------------------ */
/* lead prompt and parsing                                               */
/* ------------------------------------------------------------------ */

// memberModelFor decides the model a member actually uses.
//
// When a member does not specify its own model it uses the same model as the
// Lead; if the user explicitly set a model for a member in Build, the member's
// own configuration wins. Cross-agent members cannot reuse the Lead's model id
// (model identifiers differ between agents), so in that case the member's agent
// default model is used, avoiding session/set_config_option reporting an
// unknown model.
func memberModelFor(def CrewDef, m CrewMember) string {
	if explicit := strings.TrimSpace(m.Model); explicit != "" {
		return explicit
	}
	leadModel := strings.TrimSpace(def.Lead.Model)
	if leadModel == "" {
		return ""
	}
	leadAgent := strings.TrimSpace(def.Lead.Agent)
	if leadAgent == "" {
		leadAgent = defaultAgentID
	}
	memberAgent := strings.TrimSpace(m.Agent)
	if memberAgent == "" {
		memberAgent = defaultAgentID
	}
	if strings.EqualFold(leadAgent, memberAgent) {
		return leadModel
	}
	return ""
}

func memberIDAt(def CrewDef, idx int) string {
	if idx < 0 || idx >= len(def.Members) {
		return ""
	}
	id := strings.TrimSpace(def.Members[idx].ID)
	if id == "" {
		id = fmt.Sprintf("m%d", idx+1)
	}
	return id
}

func findCrewMember(def CrewDef, ref string) int {
	ref = strings.ToLower(strings.TrimSpace(ref))
	if ref == "" {
		return -1
	}
	for i, m := range def.Members {
		if strings.ToLower(memberIDAt(def, i)) == ref {
			return i
		}
		if strings.ToLower(strings.TrimSpace(m.Name)) == ref {
			return i
		}
	}
	return -1
}

func crewMemberRoster(def CrewDef) string {
	var b strings.Builder
	for i, m := range def.Members {
		if i > 0 {
			b.WriteString("；")
		}
		b.WriteString(fmt.Sprintf("%s(%s)", m.Name, memberIDAt(def, i)))
	}
	return b.String()
}

func buildLeadPrompt(def CrewDef, run *crewRun, goal, history string, finalOnly bool, guidance, running string) string {
	var b strings.Builder
	leadName := def.Lead.Name
	if strings.TrimSpace(leadName) == "" {
		leadName = "主控"
	}
	boardOn := !run.boardDisabled
	if boardOn {
		b.WriteString("你是 Crew 的 lead（" + leadName + "），负责启动团队、处理少量关键决策，并最终向用户总结。协作以团队黑板为主，不要逐轮微观派发。\n\n")
	} else {
		b.WriteString("你是 Crew 的 lead（" + leadName + "），通过把任务派发给团队成员来完成目标。\n\n")
	}
	b.WriteString("## 用户目标\n\n" + goal + "\n\n")
	if note := crewRecoveryNoteFor(run); note != "" {
		b.WriteString("## 恢复提示\n\n" + note + "\n\n")
	}
	if ctx := crewThreadContextFor(run); ctx != "" {
		b.WriteString("## 线程上下文（之前的工作与讨论，供参考）\n\n" + ctx + "\n\n")
	}
	if run.lead != nil && !run.boardDisabled {
		if board := crewBoardDigestFor(run, run.lead.id, crewBoardDigestLimit); board != "" {
			b.WriteString("## 团队黑板（成员共享的进展、发现与失败假设）\n\n" + board + "\n\n")
		}
	}
	b.WriteString("## 团队成员\n\n")
	for i, m := range def.Members {
		role := normalizeRole(m.Role)
		instr := strings.TrimSpace(m.Instructions)
		if instr == "" {
			instr = "（未填写职责说明）"
		}
		b.WriteString(fmt.Sprintf("- id: %s | 名称: %s | 角色: %s | 职责: %s\n",
			memberIDAt(def, i), m.Name, role, strings.ReplaceAll(instr, "\n", " ")))
	}
	b.WriteString("\n## 已经发生的派发与回报\n\n")
	if strings.TrimSpace(history) == "" {
		b.WriteString("（尚无）\n")
	} else {
		b.WriteString(history + "\n")
	}
	if strings.TrimSpace(running) != "" {
		b.WriteString("\n## 正在执行的成员\n\n")
		b.WriteString(running + "\n")
		b.WriteString("这些成员尚未回报；不要重复派发给正在执行的成员。并行成员先完成会先回报给你，可以先处理已完成的回报，但等全部成员回报后才能 finish。\n")
	}
	if strings.TrimSpace(guidance) != "" {
		b.WriteString("\n## 用户补充指令（优先遵守）\n\n" + guidance + "\n")
	}
	if boardOn {
		b.WriteString("\n## 协作方式（Message Board 优先）\n")
		b.WriteString("- 成员通过团队黑板 post_board / read_board 和 ask_agent 直接协作；你只在每批成员全部完成后被再次调用。\n")
		b.WriteString("- 第一轮尽量用 dispatch_many 一次性启动所有需要参与的成员（最多 4 个不同成员），不要逐个派发；只有当前批次全部结束、目标仍未达成时才派发下一批。\n")
		b.WriteString("- 派发时写清目标、范围边界和期望回报即可，把具体协调留给成员之间在黑板完成；不要重复派发正在执行或已经完成的成员。\n")
		b.WriteString("- 汇总时优先结合黑板上的进展、发现、失败假设、阻塞与成员回报，给出简洁最终总结。\n")
		b.WriteString("\n## 你的职责\n")
		b.WriteString("- 启动团队：判断需要哪些成员参与，尽量用 dispatch_many 一次派出；只有存在明确依赖时才分批。\n")
		b.WriteString("- 成员会通过黑板直接共享信息；你不需要逐条转达，只处理黑板/回报中真正需要决策的问题。\n")
		b.WriteString("- 每批成员全部完成后你才会被再次调用：检查目标是否达成；需要返工或补充时再派发下一批，否则 finish 总结。\n")
	} else {
		b.WriteString("\n## 你的职责\n")
		b.WriteString("- 决定下一步：需要成员做事就派发给一个成员；任务之间彼此独立且适合同时进行时，可以用 dispatch_many 并行派发给多个成员（最多 4 个不同成员）。\n")
		b.WriteString("- 每批成员全部完成后你才会被再次调用：检查目标是否达成；需要补充或返工就继续派发下一批，否则 finish 总结。\n")
	}
	b.WriteString("- 派发指令要自足：写清楚做什么、范围边界、期望回报什么（成员看不到你和用户的对话）。\n")
	b.WriteString("- 长回报会被压缩成摘要，并附上全文文件路径；需要细节时再用读文件工具读取该路径，不要猜测未显示的内容。\n")
	b.WriteString("- 每个成员有自己的隔离工作区，并行任务不要修改同一批文件。可在 dispatch 或 dispatch_many 的任务里用 \"writes\":[\"相对路径或 glob\"] 声明预计修改的路径，用于并行前的写集冲突预检；未声明时只能按实际改动在合并时兜底检查。\n")
	b.WriteString("- 你自身运行在隔离工作区里，不要尝试直接修改项目文件；所有代码改动交给成员完成。\n")
	b.WriteString("- 如果需要某位成员提供信息而不是派活，可用 MCP 工具 ask_agent 直接向对方提问并等待回答（to 写成员名称或 id）。\n")
	if boardOn {
		b.WriteString("- 团队黑板：可用 MCP 工具 read_board 查看成员共享的进展/发现/失败假设，用 post_board 发布决策或补充；成员完成/失败时会自动写入黑板。\n")
	}
	b.WriteString("- 最后由你向用户给出简短、清楚的总结，不要只转发成员原文。\n")
	b.WriteString("\n## 输出格式（只输出一个 JSON 对象，不要写别的内容）\n")
	b.WriteString("派发给成员：{\"action\":\"dispatch\",\"member\":\"<成员 id 或名称>\",\"instruction\":\"...\",\"writes\":[\"path/to/file\"]}\n")
	b.WriteString("并行派发（任务彼此独立时用，最多 4 个不同成员）：{\"action\":\"dispatch_many\",\"tasks\":[{\"member\":\"<成员 id 或名称>\",\"instruction\":\"...\",\"writes\":[\"path\"]},{\"member\":\"...\",\"instruction\":\"...\"}]}\n")
	b.WriteString("完成任务：{\"action\":\"finish\",\"answer\":\"给用户的最终总结\"}\n")
	if finalOnly {
		b.WriteString("\n已经达到派发上限，现在必须输出 action 为 finish 的 JSON 汇总已有结果，不要再派发。\n")
	}
	return b.String()
}

func buildMemberPrompt(member CrewMember, goal, instruction, guidance, roster string, boardEnabled bool) string {
	var b strings.Builder
	role := normalizeRole(member.Role)
	b.WriteString("你是 Crew 成员「" + member.Name + "」，角色：" + role + "。\n\n")
	b.WriteString("## 你的职责\n\n")
	if strings.TrimSpace(member.Instructions) == "" {
		if boardEnabled {
			b.WriteString("按团队目标和黑板上的协作信息完成工作，并如实向 lead 回报。\n")
		} else {
			b.WriteString("按 lead 派发的任务完成工作，并如实向 lead 回报。\n")
		}
	} else {
		b.WriteString(strings.TrimSpace(member.Instructions) + "\n")
	}
	b.WriteString("\n## 项目总体目标（仅作背景）\n\n" + goal + "\n\n")
	b.WriteString("## lead 本次派发给你的任务\n\n" + instruction + "\n\n")
	if strings.TrimSpace(roster) != "" {
		b.WriteString("## 团队成员\n\n" + roster + "\n\n")
	}
	if strings.TrimSpace(guidance) != "" {
		b.WriteString("## 用户补充指令（优先遵守）\n\n" + guidance + "\n\n")
	}
	b.WriteString("## 工作与协作要求\n")
	b.WriteString("- 只完成上述任务，不要做任务之外的大范围改动。\n")
	if boardEnabled {
		b.WriteString("- 协作以团队黑板为主：开始前先用 MCP 工具 read_board 查看队友进展，并 post_board（kind=progress）说明你负责的部分，避免重复工作。\n")
		b.WriteString("- 遇到已验证的发现、失败假设、阻塞或需要别人配合时，立即用 MCP 工具 post_board 发布（kind 可选 progress/finding/failed_hypothesis/blocker/request，可用 to 指定接收成员）。\n")
		b.WriteString("- 需要另一位成员的信息时直接用 MCP 工具 ask_agent（to 写成员名称或 id，question 写具体问题）并等待回答；不要所有事情都等 lead 逐轮派发，直接和队友协作推进目标。\n")
	} else {
		b.WriteString("- 如果需要另一位成员的信息，可调用 MCP 工具 ask_agent（to 写成员名称或 id，question 写具体问题）并等待回答；只问必要的问题，得到回答后继续任务。\n")
	}
	b.WriteString("- 完成后用简洁中文向 lead 汇报：做了什么、改了哪些文件、验证结果、遗留问题或需要 lead 决定的事。\n")
	b.WriteString("- 不要向用户提问；有疑问或阻塞就在黑板和回报里说明。\n")
	return b.String()
}

type leadDispatchTask struct {
	Member      string   `json:"member"`
	Instruction string   `json:"instruction"`
	Writes      []string `json:"writes,omitempty"`
}

type leadAction struct {
	Action      string             `json:"action"`
	Member      string             `json:"member"`
	Instruction string             `json:"instruction"`
	Writes      []string           `json:"writes,omitempty"`
	Answer      string             `json:"answer"`
	Tasks       []leadDispatchTask `json:"tasks"`
}

// parseLeadAction extracts a JSON action from the lead's reply.
//
// The model may wrap JSON in a ```json block or add prose before/after it;
// this tries valid JSON objects from both code blocks and body text.
func parseLeadAction(text string) leadAction {
	text = strings.TrimSpace(text)
	if text == "" {
		return leadAction{}
	}
	candidates := extractJSONBlocks(text)
	candidates = append(candidates, scanJSONObjects(text)...)

	// First look for one with action or answer.
	for _, raw := range candidates {
		var a leadAction
		if err := json.Unmarshal([]byte(raw), &a); err != nil {
			continue
		}
		a.Action = strings.ToLower(strings.TrimSpace(a.Action))
		if a.Action == "" && strings.TrimSpace(a.Answer) != "" {
			a.Action = "finish"
		}
		if a.Action == "" && len(a.Tasks) > 0 {
			a.Action = "dispatch_many"
		}
		if a.Action == "dispatch" && len(a.Tasks) > 0 {
			a.Action = "dispatch_many"
		}
		if a.Action != "" {
			return a
		}
	}
	// Accept the shorthand that omits action and gives member/instruction directly.
	for _, raw := range candidates {
		var a leadAction
		if err := json.Unmarshal([]byte(raw), &a); err != nil {
			continue
		}
		if strings.TrimSpace(a.Member) != "" || strings.TrimSpace(a.Instruction) != "" {
			a.Action = "dispatch"
			return a
		}
	}
	return leadAction{}
}

// scanJSONObjects scans text for all balanced {...} objects.
func scanJSONObjects(text string) []string {
	var out []string
	for i := 0; i < len(text); i++ {
		if text[i] != '{' {
			continue
		}
		depth := 0
		inString := false
		escaped := false
		for j := i; j < len(text); j++ {
			c := text[j]
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' && inString {
				escaped = true
				continue
			}
			if c == '"' {
				inString = !inString
				continue
			}
			if inString {
				continue
			}
			switch c {
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					out = append(out, text[i:j+1])
					i = j
					j = len(text)
				}
			}
		}
	}
	return out
}
