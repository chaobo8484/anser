package main

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

// 任务图：拓扑调度与就绪判定。
//
// 这里刻意不引第三方图库。需要的能力只有三样：
//   1. 环检测（启动前一次性）
//   2. 找出「所有依赖都已完成」的节点
//   3. 失败时把下游标记为跳过
//
// 三样都能在几十行内写完，而一个通用图库会把这三样埋进抽象里。
// 执行器要读的代码越少，出问题时越容易定位。

// TaskGraph 是一次运行的任务图。
type TaskGraph struct {
	// nodes 按声明顺序保存，保证调度结果稳定可复现。
	nodes []*graphNode
	// byID 用于依赖查找。
	byID map[string]*graphNode
}

type graphNode struct {
	id string
	// deps 是它依赖的节点 id（这些节点必须先完成）。
	deps []string
	// dependents 是依赖它的节点 id，失败时用这个反向传播「跳过」。
	dependents []string
	// writes 是它会改写的路径（glob），用于并行前的冲突检测。
	writes []string
}

// NewTaskGraph 从任务列表建图。
//
// 依赖用节点名（Name）声明而不是 id，因为用户在 StartRequest 里
// 写的是名字。建图时统一转成 id。
func NewTaskGraph(tasks []StartTask, ids []string) (*TaskGraph, error) {
	if len(tasks) != len(ids) {
		return nil, fmt.Errorf("任务数与 id 数不一致: %d vs %d", len(tasks), len(ids))
	}

	g := &TaskGraph{byID: make(map[string]*graphNode, len(tasks))}

	// 先建节点，再连边 —— 依赖可能指向后面声明的任务。
	nameToID := make(map[string]string, len(tasks))
	for i, t := range tasks {
		n := &graphNode{id: ids[i], writes: t.Writes}
		g.nodes = append(g.nodes, n)
		g.byID[n.id] = n
		if t.Name != "" {
			if prev, dup := nameToID[t.Name]; dup {
				return nil, fmt.Errorf("任务名重复: %q（%s 与 %s）", t.Name, prev, ids[i])
			}
			nameToID[t.Name] = ids[i]
		}
	}

	for i, t := range tasks {
		n := g.byID[ids[i]]
		for _, dep := range t.DependsOn {
			depID, ok := nameToID[dep]
			if !ok {
				// 依赖一个不存在的名字是配置错误，必须启动前就报出来。
				// 放到运行时才发现的话，会表现为「节点永远不开始」。
				return nil, fmt.Errorf("任务 %q 依赖的 %q 不存在", t.Name, dep)
			}
			if depID == n.id {
				return nil, fmt.Errorf("任务 %q 依赖了自己", t.Name)
			}
			n.deps = append(n.deps, depID)
			g.byID[depID].dependents = append(g.byID[depID].dependents, n.id)
		}
	}

	if err := g.detectCycle(); err != nil {
		return nil, err
	}
	return g, nil
}

// detectCycle 用 DFS 找环。
//
// 环是致命的：它会让「就绪集合」永远为空，运行卡住而不报错。
// 所以在启动前一次性查出来。
func (g *TaskGraph) detectCycle() error {
	const (
		white = 0 // 未访问
		gray  = 1 // 在栈上
		black = 2 // 已完成
	)
	color := make(map[string]int, len(g.nodes))
	var stack []string

	var visit func(id string) error
	visit = func(id string) error {
		switch color[id] {
		case gray:
			// 找到环：从栈里截出环的部分，报给人看。
			var cycle []string
			started := false
			for _, s := range stack {
				if s == id {
					started = true
				}
				if started {
					cycle = append(cycle, s)
				}
			}
			cycle = append(cycle, id)
			return fmt.Errorf("任务图有环: %s", strings.Join(cycle, " → "))
		case black:
			return nil
		}
		color[id] = gray
		stack = append(stack, id)
		for _, dep := range g.byID[id].deps {
			if err := visit(dep); err != nil {
				return err
			}
		}
		stack = stack[:len(stack)-1]
		color[id] = black
		return nil
	}

	// 按声明顺序遍历，保证报出来的环是稳定的。
	for _, n := range g.nodes {
		if err := visit(n.id); err != nil {
			return err
		}
	}
	return nil
}

// Ready 返回当前可以开始的节点 id。
//
// 一个节点可以开始的条件：它自己的状态是 pending，且所有依赖都是 done。
// 依赖里只要有一个是 failed 或 skipped，这个节点就应该被跳过 ——
// 那一步由 MarkSkipped 处理，不在这里返回。
func (g *TaskGraph) Ready(status map[string]string) []string {
	var out []string
	for _, n := range g.nodes {
		if status[n.id] != "pending" {
			continue
		}
		ok := true
		for _, dep := range n.deps {
			if status[dep] != "done" {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, n.id)
		}
	}
	return out
}

// Blocked 返回因为上游失败/跳过而应当跳过的节点。
//
// 这是 Dagu 那个洞察的落地：任务不需要「完成」，只需要「了结」。
// 上游挂了导致下游不用跑，那是 skipped 而不是 failed ——
// 否则一个节点的失败会让整条链看起来全是红的，
// 掩盖了「真正出问题的只有一个」这个事实。
//
// needs_review 也传播跳过：上游的改动还没合进来，下游基于它
// 继续做只会在错误的基线上叠加更多改动。等冲突解决后重跑
// 才是正确的做法。
func (g *TaskGraph) Blocked(status map[string]string) []string {
	var out []string
	for _, n := range g.nodes {
		if status[n.id] != "pending" {
			continue
		}
		for _, dep := range n.deps {
			s := status[dep]
			if s == "failed" || s == "skipped" || s == "needs_review" {
				out = append(out, n.id)
				break
			}
		}
	}
	return out
}

// Remaining 返回还没了结的节点数。
//
// needs_review 算「已了结」：它已经停下了，在等人处理。
// 如果把它算成未了结，调度循环会一直等它自己变好 —— 而它不会，
// 于是每次运行都要等到死锁兜底才结束。
func (g *TaskGraph) Remaining(status map[string]string) int {
	n := 0
	for _, node := range g.nodes {
		switch status[node.id] {
		case "done", "failed", "skipped", "needs_review":
		default:
			n++
		}
	}
	return n
}

// Conflicts 返回两个节点之间写集重叠的路径。
//
// 并行之前必须查这个：两个 agent 同时改同一个文件，
// 结果取决于谁后写，而且 diff 里看不出发生了什么。
//
// 用简单的 glob 前缀匹配而不是完整 glob 库：
// 声明里最常见的是 "internal/auth/*" 和 "internal/auth/login.go"，
// 前缀判断足够，而且行为可预测。
func Conflicts(a, b []string) []string {
	var hits []string
	for _, pa := range a {
		for _, pb := range b {
			if pathsOverlap(pa, pb) {
				hits = append(hits, pa+" ↔ "+pb)
			}
		}
	}
	return hits
}

// pathsOverlap 判断两个路径声明是否可能命中同一个文件。
//
// 这里的判断直接决定并行度，所以既不能太宽也不能太窄：
//   - 太宽：任何同目录的任务都被串行化，并行等于没有
//   - 太窄：两个 agent 改同一个文件，合并时才发现
//
// 规则：
//   - 含通配符的按前缀判断（"internal/auth/*" 覆盖该目录下所有文件）
//   - 都不含通配符时，只有完全相同才算冲突
//   - 一个声明是另一个的父目录时也算冲突（改整个目录 vs 改其中某个文件）
func pathsOverlap(a, b string) bool {
	hasGlob := func(p string) bool { return strings.ContainsAny(p, "*?[") }

	// 以通配符开头（"*" 或 "**/*.go"）：与任何东西都可能冲突。
	if hasGlob(a) && prefixOf(a) == "" {
		return true
	}
	if hasGlob(b) && prefixOf(b) == "" {
		return true
	}

	// 含通配符的一方按前缀判断。
	if hasGlob(a) && strings.HasPrefix(b, prefixOf(a)) {
		return true
	}
	if hasGlob(b) && strings.HasPrefix(a, prefixOf(b)) {
		return true
	}

	// 都不含通配符：完全相同才冲突。
	if a == b {
		return true
	}

	// 父目录关系：改 "internal" 和改 "internal/auth/a.go" 会撞。
	// 用带分隔符的前缀判断，避免 "internal" 误匹配 "internals/x.go"。
	if isDirPrefix(a, b) || isDirPrefix(b, a) {
		return true
	}
	return false
}

// prefixOf 取 glob 里能确定的前缀部分。
func prefixOf(p string) string {
	if i := strings.IndexAny(p, "*?["); i >= 0 {
		return p[:i]
	}
	return p
}

// isDirPrefix 判断 a 是不是 b 的父目录（按路径分隔符对齐）。
func isDirPrefix(a, b string) bool {
	a = strings.TrimSuffix(filepath.ToSlash(a), "/")
	b = filepath.ToSlash(b)
	return strings.HasPrefix(b, a+"/")
}

// IDs 返回按声明顺序的节点 id。
func (g *TaskGraph) IDs() []string {
	out := make([]string, len(g.nodes))
	for i, n := range g.nodes {
		out[i] = n.id
	}
	return out
}

// Dependents 返回直接依赖某节点的 id 列表。
func (g *TaskGraph) Dependents(id string) []string {
	n := g.byID[id]
	if n == nil {
		return nil
	}
	return append([]string(nil), n.dependents...)
}

// SortByDeclaration 按声明顺序排列一组 id。
//
// 调度结果是 map 或随机顺序时，用它恢复稳定顺序 ——
// 同一份输入应该产生同一份执行顺序，否则日志没法对比。
func (g *TaskGraph) SortByDeclaration(ids []string) []string {
	rank := make(map[string]int, len(g.nodes))
	for i, n := range g.nodes {
		rank[n.id] = i
	}
	out := append([]string(nil), ids...)
	sort.SliceStable(out, func(i, j int) bool { return rank[out[i]] < rank[out[j]] })
	return out
}
