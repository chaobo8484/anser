package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// 以下结构体的 JSON 字段名必须与 frontend/src/components/ui/agent-crew.tsx
// 里的 CrewAgent / CrewTool / CrewApproval / CrewProject 完全一致，
// 前端才能直接渲染。
// 注意：CrewAgent 的 logo / modelLogo 是 ReactNode，无法由 Go 提供，故省略；
// 图标统一通过 icon（AgentIconName 字符串）表达。

// CrewTool 是 agent 当前正在调用的工具。
type CrewTool struct {
	Name   string `json:"name"`
	Active bool   `json:"active,omitempty"`
}

// CrewApproval 是 waiting 状态的 agent 待批准的动作。
type CrewApproval struct {
	Summary string   `json:"summary"`
	Detail  []string `json:"detail,omitempty"`
}

// CrewAgent 是 crew 树上的一个节点。
type CrewAgent struct {
	ID           string        `json:"id"`
	Name         string        `json:"name"`
	Model        string        `json:"model,omitempty"`
	Icon         string        `json:"icon,omitempty"`
	Status       string        `json:"status"`
	Activity     string        `json:"activity,omitempty"`
	Error        string        `json:"error,omitempty"`
	Context      float64       `json:"context,omitempty"`
	ContextLimit int           `json:"contextLimit,omitempty"`
	Tools        []CrewTool    `json:"tools,omitempty"`
	Task         string        `json:"task,omitempty"`
	Approval     *CrewApproval `json:"approval,omitempty"`
	Dispatch     string        `json:"dispatch,omitempty"`
	Started      int64         `json:"started,omitempty"`
	Ended        int64         `json:"ended,omitempty"`
	Cost         float64       `json:"cost,omitempty"`
	// Branch / Commit 是这个节点提交到哪、提交号是什么。
	// 空表示没有提交（无改动，或项目不是 git）。
	// 前端不用它们，但运行记录和合并都靠它们溯源。
	Branch string `json:"branch,omitempty"`
	Commit string `json:"commit,omitempty"`
	// Acceptable 表示这次运行有合并结果等着被接受。
	// 只出现在主控节点上，前端据此决定要不要显示「接受」。
	Acceptable bool `json:"acceptable,omitempty"`
	// Accepted 表示已经被接受过了，按钮应当消失。
	Accepted bool        `json:"accepted,omitempty"`
	Children []CrewAgent `json:"children,omitempty"`
}

// CrewProject 是切换器里的一个项目。
//
// 三个计数字段由后端统计各自的 crew 树得出，这样切换器里每个项目都能显示
// 自己的状态，而不只是当前打开的那个。前端 AgentCrew 仍会用实际渲染出的树
// 覆盖当前项目的计数（见 liveProjects）—— 那份是实时的，后端这份是列表快照，
// 两者不会打架：当前项目以渲染结果为准，其余项目只有后端这份。
type CrewProject struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Working  int    `json:"working,omitempty"`
	NeedsYou int    `json:"needsYou,omitempty"`
	Failed   int    `json:"failed,omitempty"`
	// Done 只用来区分「整个 crew 已跑完」和「还没开始」：
	// 两者在前端都是零个运行中、零个待处理、零个失败，
	// 不给这个计数的话，一个全部完成的项目在菜单里看起来像空的。
	Done int `json:"done,omitempty"`
	// Live 标记这是一个真实的运行，而不是内置演示树。
	// 前端据此决定能不能「停止」它。
	Live bool `json:"live,omitempty"`
}

// crewNode 是一个运行中的节点。它把「图里的位置」和「运行时的状态」
// 放在一起，因为这两者总是成对出现 —— 单独的图没有意义。
type crewNode struct {
	id    string
	name  string
	role  string
	task  string
	// model 是这个节点实际要用的模型，构造时按角色解析好存进来。
	// 不在 snapshot 里现算，是因为那是热路径（每秒都在跑），
	// 而且解析需要读服务级的配置。
	model string

	mu    sync.Mutex
	state RunState
	// cancel 用来停掉这个节点。nil 表示还没启动或已经结束。
	cancel context.CancelFunc
	// branch 是这个节点提交到的分支，空表示没有提交（无改动或非 git）。
	branch string
	// commit 是提交号，用于运行记录和合并时的溯源。
	commit string
}

// snapshot 把节点当前状态转成前端结构。
func (n *crewNode) snapshot() CrewAgent {
	n.mu.Lock()
	st := n.state
	tools := append([]CrewTool(nil), st.Tools...)
	branch, commit := n.branch, n.commit
	n.mu.Unlock()

	return CrewAgent{
		ID:           n.id,
		Name:         n.name,
		Model:        n.model,
		Icon:         iconForRole(n.role),
		Status:       st.Status,
		Activity:     st.Activity,
		Error:        st.Error,
		Context:      st.Context,
		ContextLimit: st.ContextLimit,
		Tools:        tools,
		Task:         n.task,
		Started:      st.Started,
		Ended:        st.Ended,
		Cost:         st.Cost,
		Branch:       branch,
		Commit:       commit,
	}
}

// crewRun 是一次 crew 运行。
type crewRun struct {
	id      string
	project string
	goal    string
	root    string
	started int64
	// store 管理这次运行的产物。节点之间只通过它交接。
	store *ArtifactStore
	// graph 是任务图，由 execute 建好后存进来。
	graph *TaskGraph
	// maxParallel 是同时执行的节点上限。
	// 1 表示串行；0 或负数按 1 处理。
	maxParallel int

	mu    sync.RWMutex
	nodes []*crewNode
	// lead 是主控节点。前端把树的根画成主控卡片，
	// 其余节点作为它的子节点并排。
	lead *crewNode
	// accepted 表示这次运行的合并结果已经被接到用户分支上。
	//
	// 记下来是为了防止重复接受：第二次接受会把同一个合并
	// 再做一遍，产生一个空合并提交，而且用户会以为又有新改动。
	accepted bool
	// acceptedSHA 是接受后的提交号，用于展示。
	acceptedSHA string
}

// nodeIDs 按声明顺序返回节点 id。
func (r *crewRun) nodeIDs() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, len(r.nodes))
	for i, n := range r.nodes {
		out[i] = n.id
	}
	return out
}

// CrewService 向前端提供 crew 树。
//
// 现在有两条数据来源：
//   - 内置演示树（web-shop / api-server / docs-site），用于界面开发；
//   - 真实运行（Start 之后产生），状态来自实际跑着的 agent 进程。
//
// 两者用同一个 CrewAgent 结构，前端不需要区分。演示树的价值是
// 在没有 API key、没有网络时也能把界面调完。
type CrewService struct {
	mu   sync.RWMutex
	now  func() time.Time
	// active 记录当前选中的项目，供 Snapshot() 无参调用时使用。
	// 前端也会显式传 projectID，这里只是给「没传」的情况兜底。
	active string
	// runs 是进行中和已结束的运行，键是 project id。
	runs map[string]*crewRun
	// adapter 是 agent 后端。测试时替换成假的。
	adapter Adapter
	// repoRoot 是项目根目录，工作区建在它下面。
	repoRoot string
	// models 是角色到模型的映射，空表示用 agent 的默认模型。
	models map[string]string
	// maxParallel 是默认并行度。0 表示串行。
	//
	// 默认串行是刻意的：并行只在写集不相交时安全，而「不相交」
	// 需要每个任务声明 Writes。没声明的任务之间一律视为可能冲突，
	// 所以不声明就等于串行。要并行就显式打开。
	maxParallel int
	// resolveConflicts 决定冲突时是否让 agent 试一次。
	//
	// 默认开着：多数冲突是机械的，让人来做是浪费他的时间。
	// 但 agent 的解决必须被检查（见 crewconflict.go），
	// 所以这个开关只控制「试不试」，不控制「信不信」——
	// 检查永远执行。
	resolveConflicts bool
}

// NewCrewService 创建服务。now 可注入，便于测试。
func NewCrewService() *CrewService {
	root, _ := os.Getwd()
	return &CrewService{
		now:      time.Now,
		active:   "web-shop",
		runs:     make(map[string]*crewRun),
		adapter:  &OpenCodeAdapter{},
		repoRoot: root,
		// 默认让 agent 试解冲突：多数冲突是机械的。
		resolveConflicts: true,
	}
}

// Projects 返回可切换的项目列表。
// 顺序即切换器里的显示顺序，第一个是默认选中项。
//
// 每个项目带上自己的状态计数：切换器要在每一行都显示该 crew 的
// 运行中 / 待处理 / 失败数量，而不只是当前打开的那个。
// 计数来自各自快照出的树，所以和打开该项目后看到的卡片一致。
func (c *CrewService) Projects() []CrewProject {
	c.mu.RLock()
	defer c.mu.RUnlock()

	defs := []CrewProject{
		{ID: "web-shop", Name: "web-shop"},
		{ID: "api-server", Name: "api-server"},
		{ID: "docs-site", Name: "docs-site"},
	}

	// 真实运行排在前面：它们是用户刚发起的，应该先看到。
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
				// 冲突要人处理，和 waiting 同一个桶：
				// 从用户视角看，「需要我」就是「需要我」，
				// 不管是等审批还是等选一边。
				p.NeedsYou++
			case "failed":
				p.Failed++
			case "done":
				p.Done++
			case "skipped":
				// 跳过也算「了结」：一个全部跳过的运行不该在菜单里
				// 看起来像还没开始。但它不增加任何人的负担，
				// 所以只记进 Done 这个「已了结」的桶里。
				p.Done++
			}
		}
		run.mu.RUnlock()
		live = append(live, p)
	}
	sort.Slice(live, func(i, j int) bool { return live[i].ID < live[j].ID })
	defs = append(live, defs...)

	for i := range defs {
		// 真实运行的计数已经在上面算过，跳过演示树的统计。
		if defs[i].Live {
			continue
		}
		tree := treeFor(defs[i].ID, 0)
		defs[i].Working = countStatus(tree, "active")
		defs[i].NeedsYou = countStatus(tree, "waiting")
		defs[i].Failed = countStatus(tree, "failed")
		defs[i].Done = countStatus(tree, "done")
	}
	return defs
}

// countStatus 统计树里处于某个状态的节点数，含根节点。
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

// Snapshot 返回当前 crew 树的根节点。
// projectID 为空时用当前选中项，方便前端首次加载时少传一个参数。
func (c *CrewService) Snapshot(projectID string) CrewAgent {
	c.mu.Lock()
	if projectID != "" {
		c.active = projectID
	}
	active := c.active
	run := c.runs[active]
	c.mu.Unlock()

	// 真实运行优先：同一个 project id 下，跑着的比演示数据可信。
	if run != nil {
		return run.snapshot()
	}

	started := c.now().Add(-12 * time.Minute).UnixMilli()
	return treeFor(active, started)
}

// snapshot 把一次运行转成前端要的树。
//
// 形状固定为「主控 + 若干子节点」：主控是这次运行本身，
// 子节点是实际干活的 agent。这个形状和演示树一致，
// 所以前端的布局、连线、卡片全都不用改。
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

	// 接受状态只挂在主控上：它是「整次运行」的属性，
	// 不属于任何一个子节点。
	lead.Accepted = r.accepted
	// 有合并分支、还没接受过、而且不是冲突中 —— 才是可接受的。
	//
	// 冲突时不该显示「接受」：合并还没完成，接受会合进一个
	// 半成品。等冲突解决、重新合并之后才可接受。
	lead.Acceptable = !r.accepted && r.hasMergedBranch()

	children := make([]CrewAgent, 0, len(r.nodes))
	for _, n := range r.nodes {
		children = append(children, n.snapshot())
	}
	lead.Children = children
	return lead
}

// hasMergedBranch 判断这次运行有没有一个可接受的合并结果。
//
// 看整合节点的状态而不是去问 git：git 查询在每次状态推送时
// 都会发生（每秒多次），而节点状态已经在内存里。
func (r *crewRun) hasMergedBranch() bool {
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
/* 启动与停止                                                          */
/* ------------------------------------------------------------------ */

// StartRequest 是一次运行的请求。
type StartRequest struct {
	// Goal 是这次要完成的事，一句话。
	Goal string
	// Tasks 是拆好的子任务。每个子任务一个节点。
	// 为空时退化成单节点：整件事交给一个 agent。
	Tasks []StartTask
	// Model 是默认模型，空则用 agent 自己的默认值。
	Model string
	// MaxParallel 是同时执行的节点上限。0 表示用服务级默认值，
	// 1 表示串行。并行的节点之间会自动做写集冲突检测。
	MaxParallel int
}

// StartTask 是一个子任务。
type StartTask struct {
	// Name 是这个节点的显示名，比如「实现员」。
	Name string
	// Role 决定用哪个档位的模型和图标：planner / implementer / reviewer。
	Role string
	// Prompt 是这个节点要执行的完整指令。
	Prompt string
	// Model 覆盖角色默认模型，留空则按 Role 取。
	Model string
	// Produces 是它应当产出的文件（相对工作区）。
	// 执行器在节点结束后按这个列表把文件收进产物库。
	//
	// 路径就是文件在工作区里的相对路径，收进产物库后保持同一路径。
	// 所以源码写 "main.go" 就落在运行目录的 main.go，
	// 文档写 "artifacts/plan.md" 就落在 artifacts/plan.md。
	// 这个一致性很重要：下游的 Needs 用同样的路径就能找到它。
	//
	// 代码文件和说明文档都可以写在这里。关键是让它产出「真正的
	// 源文件」而不是把代码贴进 markdown —— 后者实测会发生。
	Produces []string
	// Notes 是给人看的交付说明（相对工作区），可选。
	Notes []string
	// Needs 是它需要读的产物（相对运行目录）。
	// 只有列在这里的文件会被注入 prompt —— 这是 crew 省钱的机制。
	Needs []string
	// Writes 是它会改写的路径（glob，相对工作区）。
	//
	// 并行调度前用它检查写集冲突：两个 agent 同时改同一个文件，
	// 结果取决于谁后写，而且 diff 里看不出发生了什么。
	// 宁可多串行几个节点，也不要在合并阶段才发现冲突。
	Writes []string
	// DependsOn 是它依赖的节点名。为空表示可以立刻开始。
	DependsOn []string
	// Verify 是它的验证契约：节点跑完后实际执行这些命令，
	// 任一失败则节点判为 failed，错误信息会交给下游。
	//
	// 留空则按项目类型推断（见 guessVerify）。想跳过推断
	// 可以用 Verify{Commands: []string{"true"}} 或 NoVerify。
	Verify Verify
	// NoVerify 为 true 时不跑任何验证，包括推断出来的。
	//
	// 用于「这个节点产出代码但不该被编译」的场景：
	// 比如故意写一个编译不过的例子，或者产出的是模板。
	NoVerify bool
}

// Start 发起一次运行，立即返回 run id。
//
// 真正的执行在后台 goroutine 里。前端通过 crew:update 事件
// 持续收到状态更新，不需要轮询 Snapshot。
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

	// 先把每个任务的模型解析好，再加锁。
	// modelForRole 自己要读 c.models，在 c.mu 里调它会造成自锁。
	models := make([]string, len(req.Tasks))
	for i, t := range req.Tasks {
		role := t.Role
		if role == "" {
			role = "implementer"
		}
		models[i] = firstNonEmpty(t.Model, req.Model, c.modelForRole(role))
	}

	c.mu.Lock()
	runID := fmt.Sprintf("run-%d", c.now().Unix())
	// 同一秒内连续启动两次会撞 id，补一个后缀。
	for c.runs[runID] != nil {
		runID = fmt.Sprintf("run-%d-%d", c.now().Unix(), len(c.runs))
	}

	// 产物目录：.anser/runs/<id>/artifacts
	runDir := filepath.Join(c.repoRoot, ".anser", "runs", runID)
	store, err := NewArtifactStore(runDir)
	if err != nil {
		c.mu.Unlock()
		return "", err
	}

	run := &crewRun{
		id:      runID,
		project: runID,
		goal:    req.Goal,
		root:    c.repoRoot,
		started: c.now().UnixMilli(),
		store:   store,
		// 并行度：请求指定 > 服务默认。0 或负数按 1 处理。
		maxParallel: firstPositive(req.MaxParallel, c.maxParallel),
		lead: &crewNode{
			id:     runID + "-lead",
			name:   "主控",
			role:   "planner",
			task:   req.Goal,
			state:  RunState{Status: "active", Activity: "编排中", Started: c.now().UnixMilli()},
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
		// 模型优先级：任务指定 > 请求默认 > 角色配置 > agent 默认。
		run.nodes = append(run.nodes, &crewNode{
			id:    fmt.Sprintf("%s-%d", runID, i+1),
			name:  name,
			role:  role,
			task:  t.Prompt,
			model: models[i],
			state: RunState{Status: "idle", Activity: "排队中"},
		})
	}

	c.runs[runID] = run
	c.active = runID
	c.mu.Unlock()

	// 通知前端有一棵新树，然后开始跑。
	c.emitUpdate(runID)
	go c.execute(run, req)

	return runID, nil
}

// execute 按任务图调度所有节点。
//
// 顺序由拓扑决定，而不是由声明顺序碰巧决定 —— 这两者在链式任务上
// 看起来一样，在菱形结构上完全不同。
//
// 每一轮做三件事：传播跳过、挑一批可并行的就绪节点、并发跑完再进入下一轮。
// 并行度由 maxParallel 控制，批内节点保证写集不相交（见 pickBatch）。
//
// 为什么是「按批」而不是「谁先完成谁先补位」：后者能让 CPU 更满，
// 但会让同一份输入产生不同的执行顺序 —— 排查失败时无法复现。
// 按批牺牲一点吞吐，换来可重复的调度。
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
			// 主控的结论看「有没有真失败」，而不是「有没有没跑完的」。
			// 上游失败导致下游跳过，那是正常的了结，不是错误。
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
				// 比 failed 更接近完成：改动都在，只差一个决定。
				// 用 waiting 而不是 needs_review，是因为主控卡片
				// 讲的是「整轮运行的状态」，而 waiting 在前端
				// 已经有「需要你处理」的视觉语言。
				lead.state.Status = "waiting"
				lead.state.Activity = "合并冲突，需要处理"
			case anyDone:
				lead.state.Status = "done"
				lead.state.Activity = "已完成"
			default:
				lead.state.Status = "idle"
				lead.state.Activity = "没有可执行的节点"
			}
			lead.mu.Unlock()
		}
		c.emitUpdate(run.id)
	}()

	ids := make([]string, len(run.nodes))
	for i, n := range run.nodes {
		ids[i] = n.id
	}
	graph, err := NewTaskGraph(req.Tasks, ids)
	if err != nil {
		// 图本身不合法（环、悬空依赖）：整次运行直接失败，
		// 而不是跑到一半卡住。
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

	// 状态表：调度的唯一真相。每次节点变化后同步到 crewNode。
	status := make(map[string]string, len(ids))
	for _, id := range ids {
		status[id] = "pending"
	}
	nodeByID := make(map[string]*crewNode, len(ids))
	for _, n := range run.nodes {
		nodeByID[n.id] = n
	}

	// 把 pending 落到节点状态上，前端才能看到「排队中」而不是空。
	for _, n := range run.nodes {
		n.mu.Lock()
		n.state.Status = "pending"
		n.state.Activity = "排队中"
		n.mu.Unlock()
	}
	c.emitUpdate(run.id)

	for graph.Remaining(status) > 0 {
		// 先把「上游没了结」的节点标成跳过。
		// 顺序很重要：先传播跳过，再算就绪，否则会漏掉
		// 「A 失败 → B 跳过 → C 因 B 跳过而跳过」这种链式传播。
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
			// 既没有就绪的、也没有可跳过的，说明剩下的节点
			// 依赖着某些永远不会了结的东西。这在环检测之后不该发生，
			// 但留着兜底比死循环好。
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

		// 从就绪节点里挑一批可以同时跑的。
		//
		// 挑法不是「取前 N 个」而是「贪心地加，直到达到上限或出现写集冲突」。
		// 顺序很重要：先到先得保证同一份输入产生同一批节点，
		// 而冲突检测保证并行的节点不会互相踩。
		batch := c.pickBatch(run, req, ready, nodeByID)
		if len(batch) == 0 {
			// 理论上不会发生（ready 非空时至少能挑出一个），
			// 但留个兜底避免死循环。
			break
		}

		for _, id := range batch {
			status[id] = "running"
		}
		c.emitUpdate(run.id)

		// 并发跑这一批，用 channel 收结果。
		//
		// 不用 WaitGroup + 共享 map：那样要在多个 goroutine 里
		// 加锁写 status，而 status 是调度的唯一真相。
		// 收齐再统一写，读写都只发生在调度 goroutine 里。
		type result struct {
			id    string
			final string
		}
		done := make(chan result, len(batch))
		for _, id := range batch {
			n := nodeByID[id]
			go func(id string, n *crewNode) {
				done <- result{id: id, final: c.runNode(run, req, n)}
			}(id, n)
		}
		for range batch {
			r := <-done
			status[r.id] = r.final
			c.emitUpdate(run.id)
		}
	}
}

// pickBatch 从就绪节点里挑出一批可以同时执行的。
//
// 三个约束，按优先级：
//  1. 数量不超过 MaxParallel
//  2. 批内任意两个节点的写集不能相交（否则两个 agent 改同一个文件）
//  3. 保持声明顺序（同一份输入产生同一批，日志可对比）
//
// 冲突时不是跳过这个节点，而是把它留给下一批 —— 它仍然是就绪的，
// 只是这一轮不跑。这样串行化只影响顺序，不影响正确性。
//
// 关于「没声明 Writes」：那种节点被视为「可能改任何东西」，
// 因此与任何已选节点都冲突。这是安全默认 —— 想并行就必须
// 显式声明写集，而不是靠不声明来「意外获得」并行。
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
		// 没声明写集的节点不与任何人并行。
		// 它可能改任何文件，而「可能改任何文件」和「确定改某个文件」
		// 放在一起跑就是隐患。
		if len(writesOf[id]) == 0 {
			if len(batch) == 0 {
				// 它是这一批的第一个：可以跑，但后面不能再加人。
				batch = append(batch, id)
				break
			}
			continue
		}
		clash := false
		for _, chosen := range batch {
			// 已选的没声明写集：同样冲突。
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

// taskFor 找到某个节点对应的请求任务。
//
// 节点和任务是按下标一一对应的（Start 里同时建的），
// 但 run.nodes 的顺序在并发下不该被依赖，所以按 id 反查。
func taskFor(req StartRequest, run *crewRun, nodeID string) StartTask {
	ids := run.nodeIDs()
	for i, id := range ids {
		if id == nodeID && i < len(req.Tasks) {
			return req.Tasks[i]
		}
	}
	return StartTask{}
}

// verifyNode 跑一个节点的验证闸门。
//
// 三条路径，优先级从高到低：
//  1. NoVerify：显式关闭，什么都不跑
//  2. 显式声明了 Commands：按声明的跑
//  3. 没声明：按项目类型推断（只对代码产出生效）
//
// 推断出来的命令如果项目里没有对应工具（比如推断出 npx tsc
// 但没装 node_modules），会失败 —— 那是真实问题，不该掩盖。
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

	// 验证期间把状态推给前端：跑测试可能要几十秒，
	// 卡片上停在「验证未通过」而实际上还在跑会让人误判。
	n.mu.Lock()
	n.state.Activity = "验证中: " + v.Commands[0]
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

// runNode 跑完一个节点，返回它的终态（done / failed / skipped / needs_review）。
//
// 抽成独立方法是为了让调度循环读起来是调度，而不是被二十行
// 工作区创建、prompt 组装、产物收集淹没。调度逻辑本身只有十几行，
// 那些细节属于「怎么跑一个节点」，不是「什么时候跑哪个节点」。
func (c *CrewService) runNode(run *crewRun, req StartRequest, n *crewNode) string {
	// 找到这个节点对应的请求任务，拿它的产物契约。
	var task StartTask
	for i, id := range run.nodeIDs() {
		if id == n.id {
			task = req.Tasks[i]
			break
		}
	}

	// 整合节点不走 agent。
	//
	// 合并是机械操作：哪个分支、什么顺序、冲突在哪些文件，
	// 全都可以由 git 回答。让模型来做这件事，既要花钱又更不可靠 ——
	// 它可能「觉得」冲突不重要就自己挑了。冲突交给人。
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

	// 组装 prompt：任务 + 声明需要的产物 + 交付要求。
	//
	// 这一步是 crew 的核心。下游节点看到的东西完全由 Needs 决定，
	// 而不是由「上游说过什么」决定。BuildPrompt 在产物缺失时返回错误，
	// 因为让下游凭猜测干活比直接失败更糟。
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

	// 验收命令：显式声明的优先，没声明就按项目类型推断。
	// 必须在 BuildPrompt 之前定下来 —— prompt 里要告诉 agent
	// 交付后会跑什么，它才会在写的时候就朝可编译的方向走。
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

	// 需要读的产物也要放进工作区，否则 agent 看不到它们。
	// prompt 里已经贴了内容，但有些 agent 会去读文件而不是看 prompt。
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

	runner := &NodeRunner{
		Adapter: c.adapter,
		OnUpdate: func(st RunState) {
			n.mu.Lock()
			// cancel 由节点自己持有，不要被 runner 覆盖掉。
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
	}

	runErr := runner.Run(ctx, spec)
	cancel()

	final := "done"

	// 收产物：只有节点成功时才收，失败的节点交出来的东西不该被下游信任。
	//
	// Notes 也一起收 —— 它们不进下游的 prompt，但要留在运行记录里，
	// 否则「这个节点干了什么、怎么验证的」就只剩产物文件，读不出过程。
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
				// 声明的产物没产出，算失败。
				// 否则下游会拿到空输入，然后「成功地」做错事。
				//
				// 把工作区里实际有哪些文件写进错误信息：排查时最想知道
				// 的就是「它到底写了什么」，而不是「少了哪个」。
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

		// 产物齐了才验证。
		//
		// 顺序很重要：产物缺失时跑验证没有意义（缺的那个文件
		// 大概率是编译错误的根源，而报出来的会是「找不到符号」，
		// 完全指向错误的方向）。先确认它交了东西，再看交的东西对不对。
		if final == "done" {
			if vr := c.verifyNode(run, task, n, ws.Dir, ns); !vr.Passed && !vr.Skipped {
				if task.Verify.SkipOnFailure {
					// 声明了「失败不算失败」：只记录，不改状态。
					// 用于端到端测试依赖网络这类不可靠验证。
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

		// 提交：把工作区里的改动落到它自己的分支上。
		//
		// 这一步不能省。`git worktree add -B` 只创建分支，agent
		// 的写入是未提交改动。没有提交，后续合并会「成功」但什么
		// 也没合进来 —— 空合并是合法的，所以不会报错。那种静默
		// 失败最难查。
		//
		// 只在 done 之后提交：验证没过的改动不该进入分支历史，
		// 否则合并时会把坏代码一起带进主线。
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
				// 记下分支和提交号，合并时按分支名找。
				//
				// 不覆盖 Activity：卡片上那一行讲的是「它在做什么」，
				// 而提交号属于运行记录，不属于卡片。
				n.mu.Lock()
				n.branch = ws.Branch
				n.commit = cr.SHA
				n.mu.Unlock()
			default:
				// 没有改动。只读节点（审查员）本来就这样。
				n.mu.Lock()
				n.branch = ""
				n.commit = ""
				n.mu.Unlock()
			}
		}
	} else {
		final = "failed"
		// 运行本身失败了：把工作区内容也记下来。
		// 失败时最常问的是「它有没有留下半成品」。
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

// runIntegrator 执行整合节点：把上游节点提交的分支合并起来。
//
// 它是图里的一个普通节点，所以调度器不用为它写特例 —— 但它不启动
// agent 进程，因为合并是可判定操作。
//
// 三种结局：
//   - done：全部分支合进来
//   - needs_review：遇到冲突，停下等人处理
//   - failed：不是冲突的错误（分支不存在、git 本身坏了）
//
// needs_review 单独存在是核心设计：冲突不是失败。代码可能是对的，
// 只是两条改动碰到了同一处。标成 failed 会让人以为节点坏了，
// 而实际要做的只是选一边。
func (c *CrewService) runIntegrator(run *crewRun, n *crewNode, task StartTask) string {
	n.mu.Lock()
	n.state.Status = "active"
	n.state.Activity = "合并中"
	n.state.Started = c.now().UnixMilli()
	n.mu.Unlock()
	c.emitUpdate(run.id)

	// 收集上游节点提交的分支。
	//
	// 用 DependsOn 而不是「所有 done 节点」：整合节点应当只合并
	// 它声明的那些上游。合并范围由声明决定，不由「碰巧跑完了什么」
	// 决定 —— 后者会让一次运行的结果取决于调度顺序。
	branches := c.branchesOf(run, task.DependsOn)
	if len(branches) == 0 {
		n.mu.Lock()
		n.state.Ended = c.now().UnixMilli()
		final := "done"
		if len(task.DependsOn) > 0 {
			// 声明了上游却一个分支都没拿到：这是异常，不是「没事可做」。
			//
			// 最可能的原因是上游没有提交（无改动，或者提交失败但
			// 状态没被更新）。静默返回 done 会让整次运行看起来成功，
			// 而实际上没有任何改动被合进来 —— 那种假成功最难查。
			final = "failed"
			n.state.Status = "failed"
			n.state.Activity = "没有可合并的分支"
			n.state.Error = fmt.Sprintf(
				"声明了上游 %s，但它们都没有提交分支；检查上游是否真的改了文件",
				strings.Join(task.DependsOn, ", "))
		} else {
			// 没声明上游：整合节点本来就没活干，这是合法的空操作。
			n.state.Status = "done"
			n.state.Activity = "没有需要合并的分支"
		}
		n.mu.Unlock()
		return final
	}

	// 不是 git 仓库：没法合并。
	//
	// 这不是错误，而是「合并这个动作在这里没有意义」。非 git 项目
	// 本来就没有分支隔离，各节点的改动是直接落在同一个目录上的。
	if !canUseWorktree(run.root) {
		n.mu.Lock()
		n.state.Status = "done"
		n.state.Activity = "非 git 项目，无需合并"
		n.state.Ended = c.now().UnixMilli()
		n.mu.Unlock()
		return "done"
	}

	// 冲突时让 agent 试一次。关掉这个开关就退回「冲突一律交给人」。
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
		// 冲突是 agent 解的时候，状态行要说清楚 ——
		// 「已合并」和「agent 解了冲突后已合并」对用户的含义不同：
		// 后者值得他看一眼 diff。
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

// branchesOf 取若干节点已提交的分支。
//
// dependsOn 里是节点的**名字**（用户在 StartRequest 里写的就是名字，
// 建图时内部转成 id）。这里必须做同样的转换 —— 直接拿名字当 id 查
// 会一个都查不到，于是「没有分支可合」并返回 done。那种假成功
// 比报错难查得多：日志说合并成功，主仓库却什么都没变。
//
// 跳过没提交的节点（空改动或非 git）：它们没有分支可合，
// 而把空字符串传给 git 会得到一个含义不明的错误。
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
		// 先按名字找，找不到再按 id —— 让调用方两种写法都能用。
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

// Stop 停止一次运行。
func (c *CrewService) Stop(projectID string) string {
	c.mu.RLock()
	run := c.runs[projectID]
	c.mu.RUnlock()
	if run == nil {
		return "没有这个运行"
	}

	run.mu.RLock()
	nodes := append([]*crewNode(nil), run.nodes...)
	run.mu.RUnlock()

	stopped := 0
	for _, n := range nodes {
		n.mu.Lock()
		if n.cancel != nil {
			n.cancel()
			stopped++
		}
		n.mu.Unlock()
	}
	c.emitUpdate(projectID)
	return fmt.Sprintf("已停止 %d 个节点", stopped)
}

// Accept 把一次运行的合并结果接到用户当前分支。
//
// 这是唯一会改动用户工作区的操作，所以它做完整的前置检查，
// 并且失败时回退到接受前的提交。前端应当把它做成需要确认的
// 动作，而不是顺手点一下就执行。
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

	c.emitUpdate(projectID)
	return res.Message, nil
}

// Discard 丢掉一次运行的合并结果。
//
// 只删合并分支，不动用户的工作区，所以不需要前置检查。
func (c *CrewService) Discard(projectID string) (string, error) {
	c.mu.RLock()
	run := c.runs[projectID]
	c.mu.RUnlock()
	if run == nil {
		return "", fmt.Errorf("丢弃: 没有这个运行")
	}

	run.mu.RLock()
	root := run.root
	run.mu.RUnlock()

	if err := DiscardRun(root, projectID); err != nil {
		return "", err
	}
	return "已丢弃运行 " + projectID + " 的合并结果", nil
}

// emitUpdate 把一次运行的最新树推给前端。
func (c *CrewService) emitUpdate(projectID string) {
	c.mu.RLock()
	run := c.runs[projectID]
	c.mu.RUnlock()
	if run == nil {
		return
	}
	emitChatEvent("anser:crew:update", struct {
		Project string    `json:"project"`
		Tree    CrewAgent `json:"tree"`
	}{Project: projectID, Tree: run.snapshot()})
}

/* ------------------------------------------------------------------ */
/* 角色                                                                */
/* ------------------------------------------------------------------ */

// modelForRole 按角色选模型档位。
// 这是 crew 省钱的第二个机制：贵的模型只用在判断上，不用在执行上。 规划与审阅影响全局，值得用最强的；实现是量大的机械活，中档就够。
//
// 注意这里返回空字符串时表示「用 agent 自己的默认模型」。
// 不硬编码具体模型名 —— 不同机器上装了哪些 provider 是不一样的，
// 写死一个 anthropic/xxx 在没配该 provider 的机器上会直接报错。
// 要指定模型请在 StartRequest.Model 或 StartTask.Model 里给，
// 或者用 SetModels 配置角色档位。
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

// SetModels 配置角色到模型的映射。
//
// 前端设置页可以调它：planner 用最强模型、implementer 用便宜的，
// 这套策略因机器而异，不该写死在代码里。
func (c *CrewService) SetModels(models map[string]string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.models = models
}

// SetMaxParallel 配置默认并行度。
//
// 0 或负数表示串行。并行只在写集不相交时安全，
// 所以默认值必须是串行 —— 显式打开而不是显式关闭。
func (c *CrewService) SetMaxParallel(n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.maxParallel = n
}

// SetResolveConflicts 配置冲突时是否让 agent 试一次。
//
// 关掉它等于「冲突一律交给人」。注意它只控制「试不试」：
// 即使开着，agent 的解决也要通过存活检查和验证才被接受 ——
// 那个检查没有开关，因为它的作用正是防止 agent 悄悄删掉实现。
func (c *CrewService) SetResolveConflicts(on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.resolveConflicts = on
}

// GatewayInfo 是网关的连接信息，供界面显示「怎么从外部发起」。
type GatewayInfo struct {
	// URL 是基地址，空表示网关没启动。
	URL string `json:"url"`
	// Example 是一条可以直接粘贴到终端的示例命令。
	Example string `json:"example"`
}

// Gateway 返回网关信息。
//
// 界面用它显示「从终端发起」的命令：网关是外部入口，
// 但用户需要知道它在哪个端口、怎么调，否则等于不存在。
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

// firstPositive 返回第一个正整数，都没有则返回 1。
func firstPositive(vals ...int) int {
	for _, v := range vals {
		if v > 0 {
			return v
		}
	}
	return 1
}

// iconForRole 给节点选图标。前端的图标名是固定枚举。
func iconForRole(role string) string {
	switch role {
	case "planner":
		return "claudecode"
	case "reviewer":
		return "cursor"
	case "implementer":
		return "codex"
	case "integrator":
		// 合并节点不是一个 agent，但它需要在前端有个图标。
		// 复用 opencode 的标记，因为它是「执行器自己的动作」。
		return "opencode"
	default:
		return "opencode"
	}
}

/* ------------------------------------------------------------------ */
/* 演示树                                                              */
/* ------------------------------------------------------------------ */

// treeFor 按项目 ID 取对应的演示树。
// 单独抽出来，是因为 Projects() 也要遍历这些树来统计状态计数 ——
// 两处各写一份 switch 迟早会漏掉新增的项目。
func treeFor(projectID string, started int64) CrewAgent {
	switch projectID {
	case "api-server":
		return apiServerTree(started)
	case "docs-site":
		return docsSiteTree(started)
	default:
		return webShopTree(started)
	}
}

// workspacePath 返回一次运行的工作区根目录，供调试用。
func (c *CrewService) workspacePath(projectID string) string {
	return filepath.Join(c.repoRoot, ".anser", "runs", projectID)
}
