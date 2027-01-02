package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// The JSON field names of the following structs must exactly match
// CrewAgent / CrewTool / CrewApproval / CrewProject in frontend/src/crew/components/agent-crew.tsx
// so the frontend can render them directly.
// Note: CrewAgent's logo / modelLogo are ReactNode and cannot be provided by Go, so they are omitted;
// icons are expressed uniformly via icon (the AgentIconName string).

// CrewTool is a tool the agent is currently calling.
type CrewTool struct {
	Name   string `json:"name"`
	Active bool   `json:"active,omitempty"`
	// Non-empty Source means this is an MCP / plugin call ("mcp" or "plugin");
	// the frontend shows an icon for it in the card footer; empty means an ordinary built-in tool.
	Source string `json:"source,omitempty"`
}

// CrewTimelineStep is one tool-call record in this agent run,
// used for the full tool timeline in the right-hand handoff message.
type CrewTimelineStep struct {
	ID       string    `json:"id,omitempty"`
	Tool     string    `json:"tool,omitempty"`
	Activity string    `json:"activity"`
	Detail   string    `json:"detail,omitempty"`
	Time     int64     `json:"time,omitempty"`
	Done     bool      `json:"done,omitempty"`
	OK       bool      `json:"ok,omitempty"`
	Diff     *ToolDiff `json:"diff,omitempty"`
	Output   string    `json:"output,omitempty"`
}

// CrewApproval is an action awaiting approval for an agent in waiting state.
type CrewApproval struct {
	Summary string   `json:"summary"`
	Detail  []string `json:"detail,omitempty"`
	// AllowAlways means this permission request offered an allow_always option,
	// so the frontend can show "Always allow".
	AllowAlways bool `json:"allowAlways,omitempty"`
}

// CrewAgent is a node on the crew tree.
type CrewAgent struct {
	ID               string        `json:"id"`
	Name             string        `json:"name"`
	Model            string        `json:"model,omitempty"`
	ModelLabel       string        `json:"modelLabel,omitempty"`
	Icon             string        `json:"icon,omitempty"`
	Status           string        `json:"status"`
	Activity         string        `json:"activity,omitempty"`
	Error            string        `json:"error,omitempty"`
	Context          float64       `json:"context,omitempty"`
	ContextUsed      int           `json:"contextUsed,omitempty"`
	ContextLimit     int           `json:"contextLimit,omitempty"`
	ContextEstimated bool          `json:"contextEstimated,omitempty"`
	Tools            []CrewTool    `json:"tools,omitempty"`
	Task             string        `json:"task,omitempty"`
	Approval         *CrewApproval `json:"approval,omitempty"`
	Dispatch         string        `json:"dispatch,omitempty"`
	Started          int64         `json:"started,omitempty"`
	Ended            int64         `json:"ended,omitempty"`
	Cost             float64       `json:"cost,omitempty"`
	// Branch / Commit record which branch this node committed to and the commit hash.
	// Empty means no commit (no changes, or not a git project).
	// The frontend doesn't use them, but run records and merges rely on them for tracing.
	Branch string `json:"branch,omitempty"`
	Commit string `json:"commit,omitempty"`
	// Acceptable means this run has a merge result waiting to be accepted.
	// Only appears on the lead node; the frontend uses it to decide whether to show "Accept".
	Acceptable bool `json:"acceptable,omitempty"`
	// Accepted means it has already been accepted; the button should disappear.
	Accepted bool `json:"accepted,omitempty"`
	// Report is the latest report this node gave to lead (for members), or the final summary to the user (for lead).
	Report string `json:"report,omitempty"`
	// Tokens is the cumulative token count (across model rounds), used for run budget stats.
	Tokens int `json:"tokens,omitempty"`
	// Timeline is the tool-call record across this agent's whole run (in occurrence order).
	Timeline []CrewTimelineStep `json:"timeline,omitempty"`
	// Board is the messages on the shared board for this run (team collaboration record).
	Board    []CrewBoardPost `json:"board,omitempty"`
	Children []CrewAgent     `json:"children,omitempty"`
	// Subagent marks this node as a model-spawned subagent (not a Crew team member).
	// The frontend treats it as a read-only card and hides steer / retry member actions.
	Subagent bool `json:"subagent,omitempty"`
	// Cancelable means this subagent supports individual cancellation (ACP native sub-session).
	Cancelable bool `json:"cancelable,omitempty"`
}

// CrewProject is one project in the switcher.
//
// The three count fields are computed by the backend from each crew tree, so every project
// in the switcher can show its own state, not only the currently open one. The frontend
// AgentCrew still overrides the current project's counts with the actually rendered tree
// (see liveProjects) — that one is live, while the backend one is a list snapshot. They
// don't conflict: the current project uses the rendered result, the other projects only
// have the backend snapshot.
type CrewProject struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Working  int    `json:"working,omitempty"`
	NeedsYou int    `json:"needsYou,omitempty"`
	Failed   int    `json:"failed,omitempty"`
	// Done only distinguishes "the whole crew has finished" from "not started yet":
	// both show zero running, zero pending, zero failed in the frontend;
	// without this count, a fully completed project looks empty in the menu.
	Done int `json:"done,omitempty"`
	// Live marks this as a real run rather than the built-in demo tree.
	// The frontend uses it to decide whether it can "Stop" it.
	Live bool `json:"live,omitempty"`
}

// crewNode is a running node. It keeps "position in the graph" and "runtime state"
// together, because the two always appear in pairs — a graph alone is meaningless.
type crewNode struct {
	id   string
	name string
	role string
	task string
	// model is the model this node will actually use, resolved by role at construction
	// time and stored. Not computed in snapshot because that's a hot path (runs every
	// second), and resolution needs service-level config.
	model string

	mu    sync.Mutex
	state RunState
	// cancel stops this node. nil means not started yet or already finished.
	cancel context.CancelFunc
	// branch is the branch this node committed to; empty means no commit (no changes or non-git).
	branch string
	// commit is the commit hash, used for run records and merge tracing.
	commit string
	// icon overrides the role-inferred icon (in new scheduling, members show the icon of their agent).
	icon string
	// report is the text the member most recently reported back to lead, or lead's final summary.
	report string
	// approval is the current ACP permission request awaiting user approval. When non-nil
	// the snapshot shows waiting; after approvalCh receives the user choice,
	// awaitCrewPermission returns it to the agent.
	approval      *CrewApproval
	approvalCh    chan string
	approveOption string
	declineOption string
	alwaysOption  string
	// paused / stopped are set by Steer: when paused the scheduling loop waits for resume;
	// when stopped the current turn is cancelled and stays stopped.
	paused  bool
	stopped bool
	// interrupted marks the current turn as cancelled by Steer (to distinguish failure from pause/resume).
	interrupted bool
	// pendingMessages are supplementary instructions the user sent to this agent in the panel;
	// merged into the prompt on the next assembly and then cleared.
	pendingMessages []string
	// lastProgress is the time (ms) of the most recent model event/tool call.
	// The stall guard uses it to judge whether a still-running node has been idle too long.
	lastProgress int64
	// pauseNote is the reason shown on the activity line when auto-paused (empty for manual pause).
	pauseNote string
	// subagentCtrl is the controller available in the current turn to cancel ACP native subagents.
	subagentCtrl *SubagentController
	// timeline is the tool-call timeline retained across turns for this node.
	timeline []CrewTimelineStep
	// agent is the coding agent id this node uses; lastWorkdir is the working directory
	// of the last run; used when members ask each other directly to start a question-only session.
	agent       string
	lastWorkdir string
	// lastSpec saves the last executed Spec, used for "retry" after failure/stop.
	lastSpec    Spec
	hasLastSpec bool
	// boardSeen is the sequence number of board messages already injected into this node's prompt (P2.5 incremental injection).
	boardSeen int64
}

// ModelContextLimit returns the known model context window size; unknown returns 0.
func (c *CrewService) ModelContextLimit(model string) int {
	model = strings.TrimSpace(model)
	if model == "" {
		return 0
	}
	c.limitsMu.RLock()
	limit := c.modelLimits[model]
	c.limitsMu.RUnlock()
	if limit > 0 {
		return limit
	}
	// Runtime usage_update hasn't reported this model yet: look up
	// limit.context in the opencode model catalog, so the Crew card immediately has
	// the total window size after switching models.
	if limit := lookupCatalogModelContextLimit(model); limit > 0 {
		return limit
	}
	if limit := lookupAgentModelContextLimit("", model); limit > 0 {
		return limit
	}
	return parseModelContextWindow(model)
}

// rememberModelContextLimit remembers the model context window size reported by the agent.
func (c *CrewService) rememberModelContextLimit(model string, limit int) {
	model = strings.TrimSpace(model)
	if model == "" || limit <= 0 {
		return
	}
	c.limitsMu.Lock()
	if c.modelLimits == nil {
		c.modelLimits = map[string]int{}
	}
	if c.modelLimits[model] == limit {
		c.limitsMu.Unlock()
		return
	}
	c.modelLimits[model] = limit
	crewSettingsMu.Lock()
	st := loadCrewSettings()
	if st.ModelContextLimits == nil {
		st.ModelContextLimits = map[string]int{}
	}
	st.ModelContextLimits[model] = limit
	saveCrewSettings(st)
	crewSettingsMu.Unlock()
	c.limitsMu.Unlock()
}

// snapshot converts the node's current state into the frontend structure.
func (n *crewNode) snapshot() CrewAgent {
	n.mu.Lock()
	st := n.state
	model := n.model
	if st.Model != "" {
		model = st.Model
	}
	tools := append([]CrewTool(nil), st.Tools...)
	subs := append([]SubagentState(nil), st.Subagents...)
	branch, commit := n.branch, n.commit
	icon, report := n.icon, n.report
	approval := cloneCrewApproval(n.approval)
	timeline := append([]CrewTimelineStep(nil), n.timeline...)
	n.mu.Unlock()

	if icon == "" {
		icon = iconForRole(n.role)
	}
	status := st.Status
	activity := st.Activity
	if approval != nil {
		status = "waiting"
		activity = "等待批准"
	}

	var children []CrewAgent
	if len(subs) > 0 {
		children = make([]CrewAgent, 0, len(subs))
		for _, sa := range subs {
			childStatus := sa.Status
			if childStatus == "" {
				childStatus = "active"
			}
			childActivity := sa.Activity
			if childActivity == "" {
				childActivity = "运行中"
			}
			children = append(children, CrewAgent{
				ID:         "sub:" + n.id + ":" + sa.ID,
				Name:       sa.Name,
				Model:      model,
				ModelLabel: modelDisplayLabel(model),
				Icon:       icon,
				Status:     childStatus,
				Activity:   childActivity,
				Error:      sa.Error,
				Task:       sa.Task,
				Started:    sa.Started,
				Ended:      sa.Ended,
				Subagent:   true,
				Cancelable: !strings.HasPrefix(sa.ID, "tool:"),
			})
		}
	}

	return CrewAgent{
		ID:               n.id,
		Name:             n.name,
		Model:            model,
		ModelLabel:       modelDisplayLabel(model),
		Icon:             icon,
		Status:           status,
		Activity:         activity,
		Error:            st.Error,
		Context:          st.Context,
		ContextUsed:      st.ContextUsed,
		ContextLimit:     st.ContextLimit,
		ContextEstimated: st.ContextEstimated,
		Tools:            tools,
		Task:             n.task,
		Approval:         approval,
		Started:          st.Started,
		Ended:            st.Ended,
		Cost:             st.Cost,
		Branch:           branch,
		Commit:           commit,
		Report:           report,
		Tokens:           st.Tokens,
		Timeline:         timeline,
		Children:         children,
	}
}

// crewRun is one crew run.
type crewRun struct {
	id      string
	project string
	// crewID is the id of the Crew definition this run is based on (in new scheduling, lead dispatches members).
	crewID  string
	goal    string
	root    string
	started int64
	// store manages this run's artifacts. Nodes hand off only through it.
	store *ArtifactStore
	// graph is the task graph, built by execute and stored here.
	graph *TaskGraph
	// maxParallel is the upper limit of nodes executing simultaneously.
	// 1 means serial; 0 or negative is treated as 1.
	maxParallel int

	mu    sync.RWMutex
	nodes []*crewNode
	// lead is the lead node. The frontend draws the tree root as the lead card,
	// with the other nodes side by side as its children.
	lead *crewNode
	// leadDef is the lead agent / model config for this run.
	leadDef CrewLead
	// assignments records every task lead dispatched and the members' reports.
	assignments []CrewAssignment
	// handoffSeq generates increasing ids for dispatch/report events (the frontend uses them to trigger line pulses).
	handoffSeq int
	// handoffs stores all handoff events of this run. When the frontend switches away and
	// back, it uses this to restore the handoff timeline in the right panel instead of
	// being left with an empty state.
	handoffs []CrewHandoff
	// finalAnswer is lead's final summary to the user.
	finalAnswer string
	// cancel cancels the whole run's scheduling loop (the lead loop itself).
	cancel context.CancelFunc
	// accepted means this run's merge result has already been merged into the user's branch.
	//
	// Recorded to prevent double accept: a second accept would redo the same merge,
	// producing an empty merge commit, and the user would think there are new changes.
	accepted bool
	// acceptedSHA is the commit hash after accept, for display.
	acceptedSHA string
	// guard is the run guard settings snapshotted when this run started.
	guard CrewGuardLimits
	// guardReason, when non-empty, is why this run was forcibly ended by the budget guard.
	guardReason string
	// done is closed when the scheduling loop exits, to stop guard patrol.
	done chan struct{}
	// prepared marks a run created without being executed yet (paused until the user resumes it).
	prepared bool
	// guardOnce starts the guardrail watchdog at most once (deferred until a prepared run is resumed).
	guardOnce sync.Once
	// reportSeq generates increasing numbers for member full-report files.
	reportSeq int
	// logMu serializes appends to events.jsonl.
	logMu sync.Mutex
	// askMu/askCount limit direct member-to-member questions per run.
	askMu    sync.Mutex
	askCount int
	// leadWorkspace is lead's isolated workspace, so the lead doesn't modify the user project dir directly.
	leadWorkspace *Workspace
	// Merge/integration state (when the lead-driven Crew ends, merge member branches into
	// anser/<run-id>/merged for Accept / Discard).
	mergeStatus    string // "" | done | needs_review | failed | discarded
	mergeBranch    string
	mergeMessage   string
	mergedBranches []string
	// endedLogged guarantees the run_ended event is written only once, and persisted before state is externally visible.
	endedLogged bool
	// ticketID / assignmentID point to the ticket and current execution attempt in SQLite.
	ticketID          string
	assignmentID      string
	assignmentAttempt int
	// recoveryNote is the hint attached to the agent on restart recovery / retry.
	recoveryNote string
	// P2: run-associated source / thread / subscription, and the thread context injected into the prompt.
	threadID       string
	sourceID       string
	subscriptionID string
	mandateID      string
	threadContext  string
	// boardDisabled disables the team board (takes effect for new runs); default is disabled.
	boardDisabled bool
	// Run-level shared board (P2.5): members share progress, findings, failed hypotheses and help requests.
	boardMu  sync.Mutex
	board    []CrewBoardPost
	boardSeq int64
	// ticketFinalized guarantees the final Report / Ticket state is written only once at wrap-up.
	ticketFinalized bool
}

// crewRunMeta is the P2 association info when triggering a run (source / thread / context / fixed project dir).
type crewRunMeta struct {
	ThreadID       string
	SourceID       string
	SubscriptionID string
	MandateID      string
	ThreadContext  string
	Root           string
}

// CrewHandoff is a handoff record produced when lead dispatches or a member reports.
// It is used both for live events and for restoring the side-panel timeline after switching Crew.
type CrewHandoff struct {
	ID    string `json:"id"`
	From  string `json:"from"`
	To    string `json:"to"`
	Label string `json:"label,omitempty"`
	Time  int64  `json:"time,omitempty"`
}

// CrewAssignment is a dispatch record of one task to a member and its report.
type CrewAssignment struct {
	ID           string   `json:"id"`
	WorkerID     string   `json:"workerId"`
	WorkerName   string   `json:"workerName"`
	Instruction  string   `json:"instruction"`
	Report       string   `json:"report,omitempty"`
	Branch       string   `json:"branch,omitempty"`
	Commit       string   `json:"commit,omitempty"`
	ChangedFiles []string `json:"changedFiles,omitempty"`
	Status       string   `json:"status"`
	Started      int64    `json:"started,omitempty"`
	Ended        int64    `json:"ended,omitempty"`
}

// nodeIDs returns node ids in declaration order.
func (r *crewRun) nodeIDs() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, len(r.nodes))
	for i, n := range r.nodes {
		out[i] = n.id
	}
	return out
}

// CrewService provides the crew tree to the frontend.
//
// There are two data sources now:
//   - Built-in demo tree (demo), for UI development;
//   - Real runs (produced after Start), state comes from actually running agent processes.
//
// Both use the same CrewAgent structure; the frontend doesn't need to distinguish.
// The value of the demo tree is being able to finish UI work with no API key and no network.
type CrewService struct {
	mu  sync.RWMutex
	now func() time.Time
	// active records the currently selected project, used when Snapshot() is called without args.
	// The frontend also passes projectID explicitly; this is only the fallback for "not passed".
	active string
	// runs holds active and finished runs, keyed by project id.
	runs map[string]*crewRun
	// store is the SQLite run state database (Ticket / Assignment / Report).
	// When it can't be opened it is nil, and Crew falls back to pure in-memory; tests don't touch the user config db.
	store *crewStore
	// recoveryMu serializes restart recovery scans, to avoid multiple triggers recovering the same Ticket.
	recoveryMu sync.Mutex
	// archived holds historical runs loaded from disk (.anser/runs/<id>/record.json),
	// so old run results can still be selected and viewed in run records after restart.
	archiveMu   sync.Mutex
	archiveRoot string
	archived    map[string]*crewRunArchive
	// demo is the mutable state of the built-in demo Crew (Steer operations need to see changes).
	demo *CrewAgent
	// adapter is the agent backend. Replaced with a fake in tests.
	adapter Adapter
	// acpAdapter is the agent backend used by the lead scheduling loop (goes through ACP,
	// supports per-member agent selection). Replaced with a fake in tests; falls back to
	// the real ACPAdapter when nil.
	acpAdapter Adapter
	// repoRoot is the project root; workspaces are created under it.
	repoRoot string
	// modelLimits is known model context window sizes, keyed by model id.
	limitsMu    sync.RWMutex
	modelLimits map[string]int
	// models is the role-to-model mapping; empty means use the agent's default model.
	models map[string]string
	// maxParallel is the default parallelism. 0 means serial.
	//
	// Serial by default is deliberate: parallelism is only safe when write sets are
	// disjoint, and "disjoint" requires every task to declare Writes. Undeclared tasks
	// are always considered potentially conflicting, so no declaration means serial.
	// To parallelize, enable it explicitly.
	maxParallel int
	// Run guard: per-run cost/token/duration limits, plus the auto-pause threshold for a node with no progress.
	guardMu sync.RWMutex
	guard   CrewGuardLimits

	// resolveConflicts decides whether to let an agent try once on conflict.
	//
	// Enabled by default: most conflicts are mechanical, and making a human do it wastes
	// their time. But the agent's resolution must be checked (see crewconflict.go), so
	// this switch only controls "whether to try", not "whether to trust" — the check always runs.
	resolveConflicts bool
	// boardDisabled disables the team board (takes effect for new runs), for A/B comparison evaluation.
	boardDisabled bool
}

// NewCrewService creates the service. now is injectable for testing.
func NewCrewService() *CrewService {
	// The default workspace always exists and is writable; a directory the user explicitly
	// picked last time and that still exists takes priority.
	root := defaultInitialWorkspace()

	/* Restore the last used working directory.
	 *
	 * Without restoring: every startup falls back to the install dir, and crew creates
	 * worktrees, branches and .anser in the target dir — the user would have to go to
	 * settings and set it again each time, and if they forget, Anser's own source dir
	 * is treated as the project.
	 *
	 * Verify the directory still exists before restoring: the user may have deleted or
	 * moved that project. If it doesn't exist, fall back to the default workspace so
	 * Crew can still be built without a selected workspace. */
	if st := loadCrewSettings(); st.WorkDir != "" {
		if info, err := os.Stat(st.WorkDir); err == nil && info.IsDir() {
			root = st.WorkDir
		}
	}
	if root == "" {
		root, _ = os.Getwd()
	}

	demoStarted := time.Now().Add(-12 * time.Minute).UnixMilli()
	demo := demoTree(demoStarted)
	limits := map[string]int{}
	for model, limit := range loadCrewSettings().ModelContextLimits {
		if model != "" && limit > 0 {
			limits[model] = limit
		}
	}
	var store *crewStore
	if path := crewStorePath(); path != "" {
		if st, err := openCrewStore(path); err == nil {
			store = st
		} else {
			log.Printf("打开 Crew 状态库失败（退回内存运行记录）: %v", err)
		}
	}
	svc := &CrewService{
		now:         time.Now,
		active:      "demo",
		runs:        make(map[string]*crewRun),
		store:       store,
		demo:        &demo,
		adapter:     &OpenCodeAdapter{},
		acpAdapter:  &ACPAdapter{},
		repoRoot:    root,
		modelLimits: limits,
		guard:       loadCrewGuardLimits(),
		// Default: let the agent try to resolve conflicts: most are mechanical.
		resolveConflicts: true,
		// Team board is opt-in and disabled by default; setting applies to subsequent new runs.
		boardDisabled: !loadCrewSettings().BoardEnabled,
	}
	svc.gcProjectStorage(root)
	// After startup, wait for first-screen loading to finish before recovering the last
	// interrupted run, to avoid competing for window init resources.
	if store != nil {
		time.AfterFunc(crewRecoveryDelay, func() {
			svc.recoverInterruptedTickets()
		})
	}
	return svc
}

// Projects returns the switchable project list.
// Order is display order in the switcher; the first is selected by default.
//
// Each project carries its own status counts: the switcher shows running / needs-attention /
// failed counts on every row, not only the currently open one. Counts come from each project's
// own snapshot tree, so they match the cards seen after opening that project.
func (c *CrewService) Projects() []CrewProject {
	c.mu.RLock()
	defer c.mu.RUnlock()

	// Only one demo project.
	//
	// There used to be three (web-shop / api-server / docs-site) to cover different
	// tree shapes (multi-level, flat, single node). But their value was only during
	// development — in real use the user sees their own runs, and the extra two demo
	// entries just made the project switcher noisy, plus one more "is this a real run or
	// an example" decision.
	//
	// We keep one because: when no run is available, the UI must not be empty.
	// One demo project is enough to prove "the tree can render".
	defs := []CrewProject{
		{ID: "demo", Name: "Demo"},
	}

	// Real runs come first: they were just started by the user and should be seen first.
	live := make([]CrewProject, 0, len(c.runs))
	for id, run := range c.runs {
		run.mu.RLock()
		p := CrewProject{ID: id, Name: run.goal, Live: true}
		if p.Name == "" {
			p.Name = id
		}
		for _, n := range run.nodes {
			switch n.snapshot().Status {
			case "active":
				p.Working++
			case "waiting":
				p.NeedsYou++
			case "needs_review":
				// Conflicts need human handling, same bucket as waiting:
				// from the user's view, "needs me" is "needs me",
				// whether waiting for approval or choosing a side.
				p.NeedsYou++
			case "failed":
				p.Failed++
			case "done":
				p.Done++
			case "skipped":
				// Skipped also counts as "settled": a run where everything was skipped shouldn't
				// look not-started in the menu. But it doesn't burden anyone,
				// so it only goes into the Done ("settled") bucket.
				p.Done++
			}
		}
		run.mu.RUnlock()
		live = append(live, p)
	}
	sort.Slice(live, func(i, j int) bool { return live[i].ID < live[j].ID })
	defs = append(live, defs...)

	for i := range defs {
		// Real runs' counts were computed above; skip demo tree stats.
		if defs[i].Live {
			continue
		}
		var tree CrewAgent
		if c.demo != nil {
			tree = cloneCrewAgent(*c.demo)
		} else {
			tree = treeFor(0)
		}
		defs[i].Working = countStatus(tree, "active")
		defs[i].NeedsYou = countStatus(tree, "waiting")
		defs[i].Failed = countStatus(tree, "failed")
		defs[i].Done = countStatus(tree, "done")
	}
	return defs
}

// countStatus counts nodes in the given state in the tree, including the root.
func countStatus(node CrewAgent, status string) int {
	n := 0
	if node.Status == status {
		n++
	}
	for _, child := range node.Children {
		n += countStatus(child, status)
	}
	return n
}

// Snapshot returns the root node of the current crew tree.
// When projectID is empty, uses the current selection, so the frontend can omit one arg on first load.
func (c *CrewService) Snapshot(projectID string) CrewAgent {
	c.mu.Lock()
	if projectID != "" {
		c.active = projectID
	}
	active := c.active
	run := c.runs[active]
	if run == nil && c.demo == nil {
		started := c.now().Add(-12 * time.Minute).UnixMilli()
		tree := demoTree(started)
		c.demo = &tree
	}
	var demo CrewAgent
	if run == nil && c.demo != nil {
		refreshDemoCosts(c.demo)
		demo = cloneCrewAgent(*c.demo)
	}
	c.mu.Unlock()

	// Real runs take priority: under the same project id, a running run is more trustworthy than demo data.
	if run != nil {
		return run.snapshot()
	}
	if active != "demo" {
		if arc := c.lookupArchivedRun(active); arc != nil {
			return cloneCrewAgent(arc.Tree)
		}
	}

	return demo
}

// snapshot converts a run into the tree the frontend wants.
//
// Shape is fixed as "lead + several children": lead is the run itself, children are
// the agents actually doing the work. This shape matches the demo tree, so the frontend's
// layout, lines and cards don't need to change.
func (r *crewRun) snapshot() CrewAgent {
	r.mu.RLock()
	defer r.mu.RUnlock()

	lead := CrewAgent{}
	if r.lead != nil {
		lead = r.lead.snapshot()
	} else {
		lead = CrewAgent{
			ID:     r.id + "-lead",
			Name:   "主控",
			Status: "active",
		}
	}
	lead.Task = r.goal

	// Accept state only hangs on lead: it is a property of "the whole run",
	// not any single child node.
	lead.Accepted = r.accepted
	// Acceptable when there is a merged branch, not yet accepted, and not in conflict.
	//
	// Don't show "Accept" during conflict: the merge isn't done, accepting would merge in a
	// half-finished result. It becomes acceptable after conflicts are resolved and re-merged.
	lead.Acceptable = !r.accepted && r.hasMergedBranch()

	children := make([]CrewAgent, 0, len(r.nodes))
	for _, n := range r.nodes {
		children = append(children, n.snapshot())
	}
	lead.Children = children
	r.boardMu.Lock()
	if len(r.board) > 0 {
		board := make([]CrewBoardPost, len(r.board))
		copy(board, r.board)
		lead.Board = board
	}
	r.boardMu.Unlock()
	return lead
}

// hasMergedBranch reports whether this run has an acceptable merge result.
//
// Check the integrator node's state instead of asking git: git queries would happen on
// every state push (multiple times per second), while node state is already in memory.
func (r *crewRun) hasMergedBranch() bool {
	// Caller (snapshot) already holds r.mu read lock.
	if r.mergeStatus == "done" && r.mergeBranch != "" {
		return true
	}
	for _, n := range r.nodes {
		if n.role != "integrator" {
			continue
		}
		n.mu.Lock()
		status := n.state.Status
		branch := n.branch
		n.mu.Unlock()
		if status == "done" && branch != "" {
			return true
		}
	}
	return false
}

/* ------------------------------------------------------------------ */
/* Start and stop                                                      */
/* ------------------------------------------------------------------ */

// StartRequest is a run request.
type StartRequest struct {
	// Goal is what this run should accomplish, in one sentence.
	Goal string
	// Tasks are decomposed subtasks. One node per subtask.
	// When empty, falls back to a single node: the whole thing goes to one agent.
	Tasks []StartTask
	// Model is the default model; empty uses the agent's own default.
	Model string
	// MaxParallel is the upper limit of simultaneous nodes. 0 means use the service-level
	// default; 1 means serial. Parallel nodes automatically get write-set conflict detection.
	MaxParallel int
}

// StartTask is a subtask.
type StartTask struct {
	// Name is the display name of this node, e.g. "Implementer".
	Name string
	// Role decides which model tier and icon to use: planner / implementer / reviewer.
	Role string
	// Prompt is the full instruction this node should execute.
	Prompt string
	// Model overrides the role's default model; empty uses Role.
	Model string
	// Non-empty Agent uses the ACP adapter with the specified agent (opencode / claudecode / codex).
	// Empty uses the default OpenCode adapter.
	Agent string
	// Retries is the automatic retry count after failure (max 5).
	Retries int
	// Produces are the files it should produce (relative to the workspace).
	// The executor collects these files into the artifact store when the node ends, per this list.
	//
	// Paths are the file's relative path in the workspace, and stay the same path in the
	// artifact store. So source "main.go" lands at main.go in the run dir, and docs
	// "artifacts/plan.md" lands at artifacts/plan.md. This consistency matters: downstream
	// Needs uses the same path to find it.
	//
	// Both code files and documentation can be listed here. The key is making it produce
	// "real source files" rather than pasting code into markdown — the latter has been observed in practice.
	Produces []string
	// Notes are delivery notes for humans (relative to workspace), optional.
	Notes []string
	// Needs are artifacts it needs to read (relative to the run dir).
	// Only files listed here are injected into the prompt — this is the mechanism that makes crew cheap.
	Needs []string
	// Writes are paths it will modify (glob, relative to workspace).
	//
	// Used before parallel scheduling to check write-set conflicts: two agents editing
	// the same file at once makes the result depend on who writes last, and the diff
	// doesn't show what happened. Better to serialize a few extra nodes than discover
	// conflicts at merge time.
	Writes []string
	// DependsOn are node names it depends on. Empty means it can start immediately.
	DependsOn []string
	// Verify is its verification contract: after the node finishes these commands are actually
	// run; any failure marks the node failed, and the error goes to downstream.
	//
	// Empty infers by project type (see guessVerify). To skip inference,
	// use Verify{Commands: []string{"true"}} or NoVerify.
	Verify Verify
	// NoVerify true means run no verification at all, including inferred.
	//
	// Used for "this node produces code that shouldn't be compiled":
	// e.g. deliberately writing an uncompilable example, or producing templates.
	NoVerify bool
}

// Start launches a run and returns the run id immediately.
//
// Actual execution happens in a background goroutine. The frontend receives
// continuous state updates via crew:update events without polling Snapshot.
func (c *CrewService) Start(req StartRequest) (string, error) {
	if strings.TrimSpace(req.Goal) == "" {
		return "", fmt.Errorf("crew: goal 不能为空")
	}
	if len(req.Tasks) == 0 {
		req.Tasks = []StartTask{{
			Name:   "执行者",
			Role:   "implementer",
			Prompt: req.Goal,
		}}
	}
	return c.launchSequentialRun(req, nil, "")
}

// launchSequentialRun starts a sequential task-graph run; when existing is non-nil, reuses the ticket/run id to start a new Assignment.
func (c *CrewService) launchSequentialRun(req StartRequest, existing *crewTicket, recoveryNote string) (string, error) {
	return c.launchSequentialRunMeta(req, existing, recoveryNote, crewRunMeta{})
}

func (c *CrewService) launchSequentialRunMeta(req StartRequest, existing *crewTicket, recoveryNote string, meta crewRunMeta) (string, error) {
	if strings.TrimSpace(req.Goal) == "" {
		return "", fmt.Errorf("crew: goal 不能为空")
	}
	if len(req.Tasks) == 0 {
		req.Tasks = []StartTask{{
			Name:   "执行者",
			Role:   "implementer",
			Prompt: req.Goal,
		}}
	}

	// Resolve each task's model first, then lock.
	// modelForRole itself reads c.models; calling it inside c.mu would deadlock.
	models := make([]string, len(req.Tasks))
	for i, t := range req.Tasks {
		role := t.Role
		if role == "" {
			role = "implementer"
		}
		if strings.TrimSpace(t.Agent) != "" {
			// When an agent is specified, don't apply the default OpenCode role model, to avoid cross-agent model ids not being portable.
			models[i] = firstNonEmpty(t.Model, req.Model)
		} else {
			models[i] = firstNonEmpty(t.Model, req.Model, c.modelForRole(role))
		}
	}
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
		// Two starts in the same second would collide on id; add a suffix.
		for c.runs[runID] != nil || (c.store != nil && c.store.TicketExists(runID)) {
			runID = fmt.Sprintf("run-%d-%d", c.now().Unix(), len(c.runs))
		}
	}

	// Artifact dir: .anser/runs/<id>/artifacts
	runDir := filepath.Join(root, ".anser", "runs", runID)
	store, err := NewArtifactStore(runDir)
	if err != nil {
		c.mu.Unlock()
		return "", err
	}

	run := &crewRun{
		id:             runID,
		project:        runID,
		goal:           req.Goal,
		root:           root,
		started:        c.now().UnixMilli(),
		store:          store,
		recoveryNote:   strings.TrimSpace(recoveryNote),
		threadID:       strings.TrimSpace(meta.ThreadID),
		sourceID:       strings.TrimSpace(meta.SourceID),
		subscriptionID: strings.TrimSpace(meta.SubscriptionID),
		threadContext:  strings.TrimSpace(meta.ThreadContext),
		boardDisabled:  c.boardDisabled,
		// Parallelism: request-specified > service default. 0 or negative is treated as 1.
		maxParallel: firstPositive(req.MaxParallel, c.maxParallel),
		lead: &crewNode{
			id:    runID + "-lead",
			name:  "主控",
			role:  "planner",
			task:  req.Goal,
			state: RunState{Status: "active", Activity: "编排中", Started: c.now().UnixMilli()},
		},
	}

	for i, t := range req.Tasks {
		role := t.Role
		if role == "" {
			role = "implementer"
		}
		name := t.Name
		if name == "" {
			name = fmt.Sprintf("代理 %d", i+1)
		}
		// Model priority: task-specified > request default > role config > agent default.
		run.nodes = append(run.nodes, &crewNode{
			id:    fmt.Sprintf("%s-%d", runID, i+1),
			name:  name,
			role:  role,
			agent: strings.TrimSpace(t.Agent),
			task:  t.Prompt,
			model: models[i],
			state: RunState{Status: "idle", Activity: "排队中"},
		})
	}

	c.loadCrewBoard(run)
	_ = c.beginRunTicketWithExisting(run, "sequential", req, existing)

	c.runs[runID] = run
	c.active = runID
	c.mu.Unlock()

	// Notify the frontend of a new tree, then start running.
	c.emitUpdate(runID)
	if existing != nil {
		c.appendRunEvent(run, CrewEvent{
			Kind:     "run_resumed",
			Node:     run.lead.id,
			NodeName: run.lead.name,
			Reason:   run.recoveryNote,
		})
	} else {
		c.appendRunEvent(run, CrewEvent{
			Kind:     "run_started",
			Node:     run.lead.id,
			NodeName: run.lead.name,
			Reason:   req.Goal,
		})
	}
	go c.execute(run, req)

	return runID, nil
}

// execute schedules all nodes by the task graph.
//
// Order is determined by topology, not by accidental declaration order — the two look the
// same on chain tasks and completely different on diamonds.
//
// Each round does three things: propagate skips, pick a batch of parallelizable ready nodes,
// run them concurrently and move to the next round. Parallelism is controlled by maxParallel;
// nodes in a batch are guaranteed disjoint write sets (see pickBatch).
//
// Why "by batch" rather than "whoever finishes first refills": the latter keeps the CPU busier
// but makes the same input produce different execution orders — failures aren't reproducible.
// Batching sacrifices a bit of throughput for repeatable scheduling.
func (c *CrewService) execute(run *crewRun, req StartRequest) {
	defer func() {
		run.mu.RLock()
		lead := run.lead
		status := make(map[string]string, len(run.nodes))
		for _, n := range run.nodes {
			status[n.id] = n.snapshot().Status
		}
		run.mu.RUnlock()

		if lead != nil {
			lead.mu.Lock()
			lead.state.Ended = c.now().UnixMilli()
			// Keep stopped if Stop already marked the whole run stopped; don't let node status overwrite it.
			if lead.state.Status != "stopped" {
				// Lead's conclusion looks at "was there any real failure", not "was anything unfinished".
				// Upstream failure causing downstream skip is a normal outcome, not an error.
				anyFailed := false
				anyReview := false
				anyDone := false
				for _, s := range status {
					switch s {
					case "failed":
						anyFailed = true
					case "needs_review":
						anyReview = true
					case "done":
						anyDone = true
					}
				}
				switch {
				case anyFailed:
					lead.state.Status = "failed"
					lead.state.Activity = "有节点失败"
				case anyReview:
					// Closer to done than failed: changes are there, just missing a decision.
					// Use waiting instead of needs_review because the lead card talks about
					// "the whole run's status", and waiting already has the "needs you" visual language in the frontend.
					lead.state.Status = "waiting"
					lead.state.Activity = "合并冲突，需要处理"
				case anyDone:
					lead.state.Status = "done"
					lead.state.Activity = "已完成"
				default:
					lead.state.Status = "idle"
					lead.state.Activity = "没有可执行的节点"
				}
			}
			lead.mu.Unlock()
		}
		c.logRunEnded(run)
		c.emitUpdate(run.id)
	}()

	ids := make([]string, len(run.nodes))
	for i, n := range run.nodes {
		ids[i] = n.id
	}
	graph, err := NewTaskGraph(req.Tasks, ids)
	if err != nil {
		// The graph itself is invalid (cycle, dangling dependency): fail the whole run immediately,
		// instead of getting stuck halfway.
		for _, n := range run.nodes {
			n.mu.Lock()
			n.state.Status = "failed"
			n.state.Error = err.Error()
			n.state.Activity = "任务图无效"
			n.mu.Unlock()
		}
		return
	}
	run.graph = graph

	// Status table: the single source of truth for scheduling. Synced to crewNode after every node change.
	status := make(map[string]string, len(ids))
	for _, id := range ids {
		status[id] = "pending"
	}
	nodeByID := make(map[string]*crewNode, len(ids))
	for _, n := range run.nodes {
		nodeByID[n.id] = n
	}

	// Write pending to node state so the frontend sees "queued" instead of empty.
	for _, n := range run.nodes {
		n.mu.Lock()
		n.state.Status = "pending"
		n.state.Activity = "排队中"
		n.mu.Unlock()
	}
	c.emitUpdate(run.id)

	for graph.Remaining(status) > 0 {
		// First mark nodes whose upstream hasn't settled as skipped.
		// Order matters: propagate skips first, then compute ready, otherwise chained propagation
		// "A failed → B skipped → C skipped because of B" would be missed.
		for _, id := range graph.Blocked(status) {
			status[id] = "skipped"
			n := nodeByID[id]
			n.mu.Lock()
			n.state.Status = "skipped"
			n.state.Activity = "上游未完成，已跳过"
			n.mu.Unlock()
			c.emitUpdate(run.id)
		}

		ready := graph.SortByDeclaration(graph.Ready(status))
		if len(ready) == 0 {
			// Neither ready nor skippable: remaining nodes depend on something that will
			// never settle. This shouldn't happen after cycle detection,
			// but keeping a fallback is better than an infinite loop.
			for _, id := range ids {
				if status[id] != "pending" {
					continue
				}
				status[id] = "failed"
				n := nodeByID[id]
				n.mu.Lock()
				n.state.Status = "failed"
				n.state.Error = "调度死锁：依赖永远无法满足"
				n.mu.Unlock()
			}
			c.emitUpdate(run.id)
			break
		}

		// Pick a batch from ready nodes that can run together.
		//
		// The pick isn't "take first N" but "greedily add until the limit or a write-set
		// conflict appears". Order matters: first-come guarantees the same input produces
		// the same batch, while conflict detection ensures parallel nodes don't step on each other.
		batch := c.pickBatch(run, req, ready, nodeByID)
		if len(batch) == 0 {
			// Theoretically impossible (ready non-empty means at least one can be picked),
			// but keep a fallback to avoid an infinite loop.
			break
		}

		for _, id := range batch {
			status[id] = "running"
		}
		c.emitUpdate(run.id)

		// Run this batch concurrently and collect results via channel.
		//
		// Not using WaitGroup + shared map: that would require locking status writes
		// from multiple goroutines, and status is scheduling's single source of truth.
		// Collect all then write once, so reads/writes only happen in the scheduling goroutine.
		type result struct {
			id    string
			final string
		}
		done := make(chan result, len(batch))
		for _, id := range batch {
			n := nodeByID[id]
			go func(id string, n *crewNode) {
				done <- result{id: id, final: c.runNodeWithRetries(run, req, n)}
			}(id, n)
		}
		for range batch {
			r := <-done
			status[r.id] = r.final
			if node := nodeByID[r.id]; node != nil {
				snap := node.snapshot()
				text := strings.TrimSpace(snap.Activity)
				if strings.TrimSpace(snap.Error) != "" {
					text = strings.TrimSpace(text + "：" + snap.Error)
				}
				if text != "" {
					kind := "finding"
					if r.final != "done" {
						kind = "blocker"
					}
					c.postCrewBoardAuto(run, node, kind, text)
				}
			}
			c.emitUpdate(run.id)
		}
	}
}

// pickBatch picks a batch of ready nodes that can execute simultaneously.
//
// Three constraints, by priority:
//  1. Count does not exceed MaxParallel
//  2. Write sets of any two nodes in the batch must not intersect (otherwise two agents edit the same file)
//  3. Preserve declaration order (same input produces same batch, logs are comparable)
//
// On conflict, don't skip the node — leave it for the next batch; it's still ready,
// just doesn't run this round. That way serialization only affects order, not correctness.
//
// About "undeclared Writes": such nodes are treated as "could modify anything",
// hence conflict with any chosen node. This is the safe default — to parallelize you must
// explicitly declare the write set, not "accidentally get" parallelism by not declaring.
func (c *CrewService) pickBatch(run *crewRun, req StartRequest, ready []string, nodeByID map[string]*crewNode) []string {
	limit := run.maxParallel
	if limit <= 0 {
		limit = 1
	}
	if limit > len(ready) {
		limit = len(ready)
	}

	writesOf := make(map[string][]string, len(ready))
	for _, id := range ready {
		if n := nodeByID[id]; n != nil {
			writesOf[id] = taskFor(req, run, id).Writes
		}
	}

	var batch []string
	for _, id := range ready {
		if len(batch) >= limit {
			break
		}
		// Nodes without declared write sets never run in parallel with anyone.
		// They might modify any file, and "might modify any file" together with
		// "definitely modifies some file" is risky.
		if len(writesOf[id]) == 0 {
			if len(batch) == 0 {
				// It's the first of this batch: can run, but nobody can be added after.
				batch = append(batch, id)
				break
			}
			continue
		}
		clash := false
		for _, chosen := range batch {
			// A chosen node without declared write set: also conflicts.
			if len(writesOf[chosen]) == 0 {
				clash = true
				break
			}
			if len(Conflicts(writesOf[chosen], writesOf[id])) > 0 {
				clash = true
				break
			}
		}
		if clash {
			continue
		}
		batch = append(batch, id)
	}
	return batch
}

// taskFor finds the request task corresponding to a node.
//
// Nodes and tasks correspond one-to-one by index (created together in Start),
// but run.nodes order shouldn't be relied on under concurrency, so look up by id.
func taskFor(req StartRequest, run *crewRun, nodeID string) StartTask {
	ids := run.nodeIDs()
	for i, id := range ids {
		if id == nodeID && i < len(req.Tasks) {
			return req.Tasks[i]
		}
	}
	return StartTask{}
}

// verifyNode runs a node's verification gate.
//
// Three paths, priority high to low:
//  1. NoVerify: explicitly disabled, run nothing
//  2. Explicitly declared Commands: run as declared
//  3. Not declared: infer by project type (only applies to code outputs)
//
// If an inferred command has no corresponding tool in the project (e.g. inferred
// npx tsc but node_modules isn't installed), it fails — that's a real problem and shouldn't be masked.
func (c *CrewService) verifyNode(run *crewRun, task StartTask, n *crewNode, dir string, ns NodeSpec) VerifyResult {
	if task.NoVerify {
		return VerifyResult{Passed: true, Skipped: true}
	}

	v := task.Verify
	if len(v.Commands) == 0 {
		v = guessVerify(dir, ns.Produces)
	}
	if len(v.Commands) == 0 {
		return VerifyResult{Passed: true, Skipped: true}
	}

	// Push status to frontend during verification: tests can take tens of seconds,
	// and the card staying on "verification failed" while actually still running misleads.
	n.mu.Lock()
	n.state.Activity = "验证中"
	n.mu.Unlock()
	c.emitUpdate(run.id)

	ctx, cancel := context.WithCancel(context.Background())
	n.mu.Lock()
	prevCancel := n.cancel
	n.cancel = cancel
	n.mu.Unlock()

	res := RunVerify(ctx, dir, v)

	cancel()
	n.mu.Lock()
	n.cancel = prevCancel
	n.mu.Unlock()

	return res
}

// runNode runs one node and returns its terminal state (done / failed / skipped / needs_review).
//
// Extracted into its own method so the scheduling loop reads like scheduling rather than
// being drowned in twenty lines of workspace creation, prompt assembly, artifact collection.
// The scheduling logic itself is only a dozen lines; those details belong to "how to run a node",
// not "when to run which node".
// runNodeWithRetries automatically retries a failed node per the task's declared Retries;
// each retry restarts in a brand-new worktree, up to 5 retries.
func (c *CrewService) runNodeWithRetries(run *crewRun, req StartRequest, n *crewNode) string {
	task := taskFor(req, run, n.id)
	attempts := 1 + task.Retries
	if attempts < 1 {
		attempts = 1
	}
	if attempts > 6 {
		attempts = 6
	}
	var final string
	for attempt := 1; attempt <= attempts; attempt++ {
		final = c.runNode(run, req, n)
		if final != "failed" || attempt >= attempts {
			return final
		}
		if _, stopped := nodeStoppedOrPaused(n); stopped {
			return final
		}
		n.mu.Lock()
		errText := strings.TrimSpace(n.state.Error)
		n.mu.Unlock()
		if errText == "" {
			errText = "未知错误"
		}
		c.postCrewBoardAuto(run, n, "failed_hypothesis",
			fmt.Sprintf("第 %d/%d 次尝试失败，准备重试：%s", attempt, attempts, errText))
	}
	return final
}

func (c *CrewService) runNode(run *crewRun, req StartRequest, n *crewNode) string {
	// Find this node's corresponding request task to get its artifact contract.
	var task StartTask
	for i, id := range run.nodeIDs() {
		if id == n.id {
			task = req.Tasks[i]
			break
		}
	}

	// Integrator nodes don't use an agent.
	//
	// Merging is mechanical: which branches, what order, conflicts in which files —
	// git can answer all of it. Making a model do this costs money and is less reliable —
	// it might "think" a conflict isn't important and pick on its own. Conflicts go to humans.
	if n.role == "integrator" {
		return c.runIntegrator(run, n, task)
	}

	ws, err := NewWorkspace(run.root, run.id, n.id)
	if err != nil {
		n.mu.Lock()
		n.state.Status = "failed"
		n.state.Error = err.Error()
		n.state.Activity = "工作区创建失败"
		n.mu.Unlock()
		return "failed"
	}

	// Assemble prompt: task + declared needed artifacts + delivery requirements.
	//
	// This step is the core of crew. What downstream nodes see is entirely determined by
	// Needs, not by "what upstream said". BuildPrompt returns an error when artifacts are
	// missing, because making downstream guess is worse than failing outright.
	ns := NodeSpec{
		ID:        n.id,
		Name:      n.name,
		Role:      n.role,
		Model:     n.model,
		Prompt:    n.task,
		Produces:  task.Produces,
		Notes:     task.Notes,
		Needs:     task.Needs,
		Writes:    task.Writes,
		DependsOn: task.DependsOn,
	}

	// Verification commands: explicit declarations first; otherwise infer by project type.
	// Must be settled before BuildPrompt — the prompt tells the agent what will run after
	// delivery, so it heads toward compilable code while writing.
	verify := task.Verify
	if len(verify.Commands) == 0 && !task.NoVerify {
		verify = guessVerify(ws.Dir, task.Produces)
	}
	if !task.NoVerify {
		ns.Verify = verify.Commands
	}

	prompt, err := BuildPrompt(ns, run.store)
	if err != nil {
		n.mu.Lock()
		n.state.Status = "failed"
		n.state.Error = err.Error()
		n.state.Activity = "输入缺失"
		n.mu.Unlock()
		return "failed"
	}
	if note := crewRecoveryNoteFor(run); note != "" {
		prompt += "\n\n## 恢复提示\n\n" + note + "\n"
	}
	if ctx := crewThreadContextFor(run); ctx != "" {
		prompt += "\n\n## 线程上下文（之前的工作与讨论，供参考）\n\n" + ctx + "\n"
	}
	if board, incremental := consumeCrewBoardDigest(run, n, 12); board != "" {
		title := "## 团队黑板（其他节点的进展与发现，供参考）"
		if incremental {
			title = "## 团队黑板新消息（其他节点的最新进展与发现）"
		}
		prompt += "\n\n" + title + "\n\n" + board + "\n"
	}

	// Artifacts to read must also be placed in the workspace, otherwise the agent can't see them.
	// The prompt already pasted the content, but some agents read files instead of the prompt.
	if err := run.store.PlaceInto(ws.Dir, ns.Needs); err != nil {
		n.mu.Lock()
		n.state.Status = "failed"
		n.state.Error = err.Error()
		n.state.Activity = "产物复制失败"
		n.mu.Unlock()
		return "failed"
	}

	ctx, cancel := context.WithCancel(context.Background())
	n.mu.Lock()
	n.cancel = cancel
	n.mu.Unlock()

	adapter := Adapter(c.adapter)
	agent := strings.TrimSpace(n.agent)
	if agent != "" {
		adapter = c.crewAdapter()
	}
	runner := &NodeRunner{
		Adapter: adapter,
		OnUpdate: func(st RunState) {
			n.mu.Lock()
			// cancel is owned by the node itself; don't let runner overwrite it.
			cancelFn := n.cancel
			n.state = st
			n.cancel = cancelFn
			n.mu.Unlock()
			c.emitUpdate(run.id)
		},
	}

	spec := Spec{
		Prompt:  prompt,
		Workdir: ws.Dir,
		Model:   n.model,
		Title:   n.name,
		Agent:   agent,
	}

	runErr := runner.Run(ctx, spec)
	cancel()

	final := "done"

	// Collect artifacts: only when the node succeeds; failed nodes' outputs must not be trusted by downstream.
	//
	// Notes are collected too — they don't go into downstream prompts, but stay in the run record,
	// otherwise "what this node did, how it was verified" would have only artifact files and the process
	// would be unreadable.
	if runErr == nil {
		all := append(append([]string(nil), ns.Produces...), ns.Notes...)
		if len(all) > 0 {
			if err := run.store.Record(n.id, all, ws.Dir); err != nil {
				final = "failed"
				n.mu.Lock()
				n.state.Status = "failed"
				n.state.Error = "产物收集失败: " + err.Error()
				n.mu.Unlock()
			} else if len(ns.Produces) > 0 && !run.store.HasAll(ns.Produces) {
				// Declared artifact not produced: count as failure.
				// Otherwise downstream gets empty input and "successfully" does the wrong thing.
				//
				// Write which files actually exist in the workspace into the error: during debugging
				// what you most want to know is "what did it write", not "which one is missing".
				final = "failed"
				got := listFiles(ws.Dir)
				n.mu.Lock()
				n.state.Status = "failed"
				n.state.Error = fmt.Sprintf("缺少产物 %s；工作区实际内容: %s",
					strings.Join(ns.Produces, ", "), strings.Join(got, ", "))
				n.state.Activity = "缺少产物"
				n.mu.Unlock()
			}
		}

		// Verify only after artifacts are all present.
		//
		// Order matters: running verification when an artifact is missing is meaningless
		// (the missing file is likely the root cause of the compile error, while the reported
		// error would be "undefined symbol", pointing in the wrong direction). First confirm
		// it delivered, then see if what it delivered is right.
		if final == "done" {
			if vr := c.verifyNode(run, task, n, ws.Dir, ns); !vr.Passed && !vr.Skipped {
				if task.Verify.SkipOnFailure {
					// Declared "failure doesn't count as failure": only record, don't change status.
					// Used for unreliable verification like e2e tests depending on network.
					n.mu.Lock()
					if n.state.Error == "" {
						n.state.Error = "验证警告: " + vr.Error().Error()
					}
					n.mu.Unlock()
				} else {
					final = "failed"
					n.mu.Lock()
					n.state.Status = "failed"
					n.state.Error = vr.Error().Error()
					if hint := ExplainFailure(vr.Output); hint != "" {
						n.state.Error += "\n线索: " + hint
					}
					n.state.Activity = "验证未通过"
					n.mu.Unlock()
				}
			}
		}

		// Commit: land the workspace changes onto its own branch.
		//
		// This step can't be skipped. `git worktree add -B` only creates a branch; the agent's
		// writes are uncommitted changes. Without a commit, later merges "succeed" but merge
		// nothing — an empty merge is legitimate, so no error is reported. That kind of silent
		// failure is hardest to debug.
		//
		// Only commit after done: changes that failed verification shouldn't enter branch history,
		// otherwise merges would bring bad code into mainline.
		if final == "done" {
			cr, err := CommitWorkspace(ws, n.name)
			switch {
			case err != nil:
				final = "failed"
				n.mu.Lock()
				n.state.Status = "failed"
				n.state.Error = err.Error()
				n.state.Activity = "提交失败"
				n.mu.Unlock()
			case cr.Committed:
				// Record branch and commit hash; merges find them by branch name.
				//
				// Don't overwrite Activity: the line on the card says "what it's doing",
				// while the commit hash belongs to the run record, not the card.
				n.mu.Lock()
				n.branch = ws.Branch
				n.commit = cr.SHA
				n.mu.Unlock()
			default:
				// No changes. Read-only nodes (reviewers) are naturally like this.
				n.mu.Lock()
				n.branch = ""
				n.commit = ""
				n.mu.Unlock()
			}
		}
	} else {
		final = "failed"
		// The run itself failed: also record the workspace contents.
		// When failing, the most common question is "did it leave half-finished work".
		n.mu.Lock()
		if n.state.Error == "" {
			n.state.Error = runErr.Error()
		}
		n.state.Error += "；工作区: " + strings.Join(listFiles(ws.Dir), ", ")
		n.mu.Unlock()
	}

	n.mu.Lock()
	n.cancel = nil
	n.mu.Unlock()
	return final
}

// runIntegrator executes the integrator node: merges branches committed by upstream nodes.
//
// It's an ordinary node in the graph, so the scheduler doesn't need special cases for it —
// but it doesn't start an agent process, because merging is a decidable operation.
//
// Three outcomes:
//   - done: all branches merged in
//   - needs_review: hit conflict, stop and wait for human handling
//   - failed: non-conflict error (branch missing, git itself broken)
//
// needs_review existing separately is the core design: conflict is not failure. The code may
// be right, just two changes touched the same place. Marking failed would make people think
// the node is broken, while what's actually needed is choosing a side.
func (c *CrewService) runIntegrator(run *crewRun, n *crewNode, task StartTask) string {
	n.mu.Lock()
	n.state.Status = "active"
	n.state.Activity = "合并中"
	n.state.Started = c.now().UnixMilli()
	n.mu.Unlock()
	c.emitUpdate(run.id)

	// Collect branches committed by upstream nodes.
	//
	// Use DependsOn rather than "all done nodes": the integrator should only merge the upstream
	// it declared. Merge scope is determined by declaration, not by "what happened to finish" —
	// the latter would make a run's result depend on scheduling order.
	branches := c.branchesOf(run, task.DependsOn)
	if len(branches) == 0 {
		n.mu.Lock()
		n.state.Ended = c.now().UnixMilli()
		final := "done"
		if len(task.DependsOn) > 0 {
			// Declared upstream but got no branch at all: this is an anomaly, not "nothing to do".
			//
			// Most likely cause is upstream didn't commit (no changes, or commit failed but
			// status wasn't updated). Silently returning done would make the whole run look
			// successful while actually nothing was merged — that kind of fake success is hardest to debug.
			final = "failed"
			n.state.Status = "failed"
			n.state.Activity = "没有可合并的分支"
			n.state.Error = fmt.Sprintf(
				"声明了上游 %s，但它们都没有提交分支；检查上游是否真的改了文件",
				strings.Join(task.DependsOn, ", "))
		} else {
			// No upstream declared: the integrator has no work, which is a valid no-op.
			n.state.Status = "done"
			n.state.Activity = "没有需要合并的分支"
		}
		n.mu.Unlock()
		return final
	}

	// Not a git repo: can't merge.
	//
	// This is not an error, rather "the merge action is meaningless here". Non-git projects
	// have no branch isolation in the first place; node changes land directly in the same directory.
	if !canUseWorktree(run.root) {
		n.mu.Lock()
		n.state.Status = "done"
		n.state.Activity = "非 git 项目，无需合并"
		n.state.Ended = c.now().UnixMilli()
		n.mu.Unlock()
		return "done"
	}

	// Let the agent try once on conflict. Turning this off falls back to "all conflicts go to humans".
	opts := MergeOptions{Verify: task.Verify.Commands}
	if c.resolveConflicts {
		opts.Resolver = &AdapterResolver{
			Adapter: c.adapter,
			Model:   c.modelForRole("integrator"),
			OnActivity: func(msg string) {
				n.mu.Lock()
				n.state.Activity = msg
				n.mu.Unlock()
				c.emitUpdate(run.id)
			},
		}
	}

	outcome, err := MergeBranches(run.root, run.id, branches, opts)

	n.mu.Lock()
	n.state.Ended = c.now().UnixMilli()
	switch {
	case err != nil:
		n.state.Status = "failed"
		n.state.Activity = "合并失败"
		n.state.Error = err.Error()
		n.mu.Unlock()
		return "failed"
	case outcome.Status == "needs_review":
		n.state.Status = "needs_review"
		if outcome.Resolved == false && outcome.ResolveNote != "" {
			n.state.Activity = "冲突未解决，需要处理"
		} else {
			n.state.Activity = "合并冲突，需要处理"
		}
		n.state.Error = outcome.Message
		n.mu.Unlock()
		return "needs_review"
	case outcome.Status == "failed":
		n.state.Status = "failed"
		n.state.Activity = "合并失败"
		n.state.Error = outcome.Message
		n.mu.Unlock()
		return "failed"
	default:
		n.state.Status = "done"
		// When the agent resolved a conflict, the status line must say so clearly —
		// "merged" and "merged after agent conflict resolution" mean different things to the user;
		// the latter deserves a look at the diff.
		switch {
		case outcome.Resolved && len(outcome.Warnings) > 0:
			n.state.Activity = "agent 解了冲突（有警告），已合并"
			n.state.Error = "警告: " + strings.Join(outcome.Warnings, "；")
		case outcome.Resolved:
			n.state.Activity = "agent 解了冲突，已合并"
			if outcome.ResolveNote != "" {
				n.state.Error = outcome.ResolveNote
			}
		default:
			n.state.Activity = outcome.Message
		}
		n.branch = "anser/" + run.id + "/merged"
		n.mu.Unlock()
		return "done"
	}
}

// branchesOf gets the committed branches of several nodes.
//
// dependsOn contains node **names** (what users write in StartRequest; converted to ids
// internally when building the graph). We must do the same conversion here — looking up by
// name as id finds nothing, leading to "no branches to merge" and returning done. That kind
// of fake success is much harder to debug than an error: logs say merge succeeded, but the
// main repo is unchanged.
//
// Skip nodes without a commit (no changes or non-git): they have no branch to merge,
// and passing an empty string to git yields a confusing error.
func (c *CrewService) branchesOf(run *crewRun, dependsOn []string) []string {
	run.mu.RLock()
	nodes := append([]*crewNode(nil), run.nodes...)
	run.mu.RUnlock()

	byName := make(map[string]*crewNode, len(nodes))
	byID := make(map[string]*crewNode, len(nodes))
	for _, n := range nodes {
		byName[n.name] = n
		byID[n.id] = n
	}

	var out []string
	for _, dep := range dependsOn {
		// Look up by name first, then by id — so callers can use either form.
		nd := byName[dep]
		if nd == nil {
			nd = byID[dep]
		}
		if nd == nil {
			continue
		}
		nd.mu.Lock()
		br := nd.branch
		nd.mu.Unlock()
		if br != "" {
			out = append(out, br)
		}
	}
	return out
}

// Stop ends the whole run: lead and all unfinished members become stopped together.
func (c *CrewService) Stop(projectID string) string {
	c.mu.RLock()
	run := c.runs[projectID]
	c.mu.RUnlock()
	if run == nil {
		return "没有这个运行"
	}

	run.mu.RLock()
	nodes := append([]*crewNode(nil), run.nodes...)
	lead := run.lead
	runCancel := run.cancel
	run.mu.RUnlock()

	now := c.now().UnixMilli()
	all := append([]*crewNode(nil), nodes...)
	if lead != nil {
		all = append(all, lead)
	}

	// Mark stopped before cancelling context: when the runner wraps up it sees stopped and
	// stays stopped, instead of accidentally becoming failed or remaining pending.
	stopped := 0
	for _, n := range all {
		n.mu.Lock()
		switch n.state.Status {
		case "active", "pending", "waiting", "paused":
			n.stopped = true
			n.paused = false
			n.interrupted = true
			n.state.Status = "stopped"
			n.state.Activity = "已停止"
			n.state.Error = ""
			if n.state.Ended == 0 {
				n.state.Ended = now
			}
			stopped++
		}
		cancel := n.cancel
		n.mu.Unlock()
		abortNodeApproval(n)
		if cancel != nil {
			cancel()
		}
	}
	if runCancel != nil {
		runCancel()
	}

	run.mu.Lock()
	for i := range run.assignments {
		switch run.assignments[i].Status {
		case "running", "pending", "queued":
			run.assignments[i].Status = "stopped"
			if run.assignments[i].Ended == 0 {
				run.assignments[i].Ended = now
			}
		}
	}
	run.mu.Unlock()

	c.appendRunEvent(run, CrewEvent{Kind: "run_stopped", Reason: fmt.Sprintf("stopped nodes: %d", stopped)})
	c.emitUpdate(run.id)
	return fmt.Sprintf("已结束 %d 个节点", stopped)
}

// Accept merges a run's merge result into the user's current branch.
//
// This is the only operation that modifies the user's workspace, so it does full pre-checks
// and on failure rolls back to the pre-accept commit. The frontend should make it a
// confirmation-required action rather than a casual click.
func (c *CrewService) Accept(projectID string) (string, error) {
	c.mu.RLock()
	run := c.runs[projectID]
	c.mu.RUnlock()
	if run == nil {
		return "", fmt.Errorf("接受: 没有这个运行")
	}

	run.mu.RLock()
	accepted := run.accepted
	root := run.root
	runID := run.id
	run.mu.RUnlock()

	if accepted {
		return "", fmt.Errorf("接受: 这次运行已经被接受过了")
	}

	res, err := AcceptRun(root, projectID)
	if err != nil {
		return "", err
	}

	run.mu.Lock()
	run.accepted = true
	run.acceptedSHA = res.SHA
	run.mu.Unlock()
	c.markCrewTicketResolved(run, "accepted", "已接受合并结果")
	cleanupRunArtifacts(root, runID, true)
	c.archiveRun(run)

	c.emitUpdate(projectID)
	return res.Message, nil
}

// Discard drops a run's merge result.
//
// Only deletes the merge branch, doesn't touch the user's workspace, so no pre-checks needed.
func (c *CrewService) Discard(projectID string) (string, error) {
	c.mu.RLock()
	run := c.runs[projectID]
	c.mu.RUnlock()
	if run == nil {
		return "", fmt.Errorf("丢弃: 没有这个运行")
	}

	run.mu.RLock()
	root := run.root
	runID := run.id
	run.mu.RUnlock()

	if err := DiscardRun(root, projectID); err != nil {
		return "", err
	}
	run.mu.Lock()
	run.mergeStatus = "discarded"
	run.mergeBranch = ""
	run.mergedBranches = nil
	run.mu.Unlock()
	c.markCrewTicketResolved(run, "discarded", "已丢弃合并结果")
	cleanupRunArtifacts(root, runID, true)
	c.archiveRun(run)
	c.emitUpdate(projectID)
	return "已丢弃运行 " + projectID + " 的合并结果", nil
}

// emitUpdate pushes the latest tree of a run to the frontend.
func (c *CrewService) emitUpdate(projectID string) {
	c.mu.RLock()
	run := c.runs[projectID]
	c.mu.RUnlock()
	if run == nil {
		return
	}
	run.mu.RLock()
	crewID := run.crewID
	run.mu.RUnlock()
	emitChatEvent("anser:crew:update", struct {
		Project string    `json:"project"`
		Crew    string    `json:"crew,omitempty"`
		Tree    CrewAgent `json:"tree"`
	}{Project: projectID, Crew: crewID, Tree: run.snapshot()})
}

/* ------------------------------------------------------------------ */
/* Roles                                                               */
/* ------------------------------------------------------------------ */

// modelForRole picks the model tier by role.
// This is crew's second cost-saving mechanism: expensive models only for judgment,
// not execution. Planning and review affect everything, worth the strongest;
// implementation is high-volume mechanical work, mid-tier is enough.
//
// Note returning empty string here means "use the agent's own default model".
// Don't hardcode concrete model names — different machines have different providers installed,
// and hardcoding anthropic/xxx errors on machines without that provider.
// To specify a model, give StartRequest.Model or StartTask.Model,
// or configure role tiers with SetModels.
func (c *CrewService) modelForRole(role string) string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.models != nil {
		if m, ok := c.models[role]; ok {
			return m
		}
	}
	return ""
}

// SetModels configures the role-to-model mapping.
//
// The frontend settings page can call it: planner uses the strongest model,
// implementer uses a cheap one; this policy varies by machine and shouldn't be hardcoded.
func (c *CrewService) SetModels(models map[string]string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.models = models
}

// SetMaxParallel configures the default parallelism.
//
// 0 or negative means serial. Parallelism is only safe when write sets are disjoint,
// so the default must be serial — explicitly enable rather than explicitly disable.
func (c *CrewService) SetMaxParallel(n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.maxParallel = n
}

// GuardLimits returns the current run guard settings.
func (c *CrewService) GuardLimits() CrewGuardLimits {
	if c == nil {
		return defaultCrewGuardLimits()
	}
	c.guardMu.RLock()
	defer c.guardMu.RUnlock()
	return c.guard
}

// SetGuardLimits updates and persists run guard settings. New settings apply to runs started after.
func (c *CrewService) SetGuardLimits(limits CrewGuardLimits) error {
	normalized := normalizeCrewGuardLimits(limits)
	c.guardMu.Lock()
	c.guard = normalized
	c.guardMu.Unlock()

	crewSettingsMu.Lock()
	st := loadCrewSettings()
	st.Guard = &normalized
	saveCrewSettings(st)
	crewSettingsMu.Unlock()
	return nil
}

// SetResolveConflicts configures whether to let an agent try once on conflict.
//
// Turning it off equals "all conflicts go to humans". Note it only controls "whether to try":
// even when on, the agent's resolution must pass the survival check and verification to be
// accepted — that check has no switch, because its purpose is to prevent the agent from
// silently deleting an implementation.
func (c *CrewService) SetResolveConflicts(on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.resolveConflicts = on
}

// BoardEnabled returns whether the team shared board is enabled.
func (c *CrewService) BoardEnabled() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return !c.boardDisabled
}

// SetBoardEnabled toggles the team shared board (takes effect for subsequent new runs) and persists it.
func (c *CrewService) SetBoardEnabled(on bool) {
	c.mu.Lock()
	c.boardDisabled = !on
	c.mu.Unlock()
	crewSettingsMu.Lock()
	st := loadCrewSettings()
	st.BoardEnabled = on
	saveCrewSettings(st)
	crewSettingsMu.Unlock()
}

// GatewayInfo is the gateway connection info, for the UI to show "how to start from outside".
type GatewayInfo struct {
	// URL is the base address; empty means the gateway isn't started.
	URL string `json:"url"`
	// Example is a sample command that can be pasted directly into a terminal.
	Example string `json:"example"`
}

// Gateway returns gateway info.
//
// The UI uses it to show the "start from terminal" command: the gateway is an external entry point,
// but the user needs to know which port it's on and how to call it, otherwise it might as well not exist.
func (c *CrewService) Gateway() GatewayInfo {
	g := gateway
	if g == nil {
		return GatewayInfo{}
	}
	url := g.URL()
	if url == "" {
		return GatewayInfo{}
	}
	example := fmt.Sprintf(
		`curl -X POST %s/runs -H "Content-Type: application/json" `+"\n"+
			`  -d '{"goal":"给登录页加一个记住我选项"}'`,
		url)
	return GatewayInfo{URL: url, Example: example}
}

// firstPositive returns the first positive integer, or 1 if none.
func firstPositive(vals ...int) int {
	for _, v := range vals {
		if v > 0 {
			return v
		}
	}
	return 1
}

// iconForRole picks an icon for a node. Frontend icon names are a fixed enum.
func iconForRole(role string) string {
	switch role {
	case "planner":
		return "claudecode"
	case "reviewer":
		return "cursor"
	case "implementer":
		return "codex"
	case "integrator":
		// The integrator node isn't an agent, but it needs an icon in the frontend.
		// Reuse the opencode mark, since it is "the executor's own action".
		return "opencode"
	default:
		return "opencode"
	}
}

/* ------------------------------------------------------------------ */
/* Demo tree                                                           */
/* ------------------------------------------------------------------ */

// treeFor returns the demo tree.
//
// There's only one demo project now, so no dispatch by ID is needed — keeping this
// function is to keep call sites stable: when adding multiple demo trees again later,
// only this one place needs changing.
func treeFor(started int64) CrewAgent {
	return demoTree(started)
}

// workspacePath returns the workspace root dir of a run, for debugging.
func (c *CrewService) workspacePath(projectID string) string {
	return filepath.Join(c.repoRoot, ".anser", "runs", projectID)
}
