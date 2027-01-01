package main

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

// Task graph: topological scheduling and readiness decisions.
//
// Deliberately no third-party graph library. Only three capabilities are needed:
//   1. Cycle detection (one-time before start)
//   2. Finding nodes whose dependencies are all done
//   3. Marking downstream nodes as skipped on failure
//
// All three fit in a few dozen lines, while a general graph library would bury them in
// abstractions. The less code the executor has to read, the easier it is to locate problems.

// TaskGraph is the task graph of one run.
type TaskGraph struct {
	// nodes are stored in declaration order to keep scheduling results stable and reproducible.
	nodes []*graphNode
	// byID is used for dependency lookup.
	byID map[string]*graphNode
}

type graphNode struct {
	id string
	// deps are the node ids it depends on (those nodes must finish first).
	deps []string
	// dependents are node ids that depend on it, used to propagate "skip" on failure.
	dependents []string
	// writes are the paths (glob) it will modify, used for conflict detection before parallel runs.
	writes []string
}

// NewTaskGraph builds a graph from the task list.
//
// Dependencies are declared by node name (Name) rather than id because users write names in
// StartRequest. Convert them all to ids when building the graph.
func NewTaskGraph(tasks []StartTask, ids []string) (*TaskGraph, error) {
	if len(tasks) != len(ids) {
		return nil, fmt.Errorf("任务数与 id 数不一致: %d vs %d", len(tasks), len(ids))
	}

	g := &TaskGraph{byID: make(map[string]*graphNode, len(tasks))}

	// Create nodes first, then edges — dependencies may point to tasks declared later.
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
				// Depending on a nonexistent name is a configuration error and must be reported before start.
				// Discovering it only at runtime would show up as "the node never starts".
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

// detectCycle finds cycles with DFS.
//
// Cycles are fatal: they would keep the "ready set" empty forever and hang the run without an
// error. So detect them once before starting.
func (g *TaskGraph) detectCycle() error {
	const (
		white = 0 // unvisited
		gray  = 1 // on stack
		black = 2 // finished
	)
	color := make(map[string]int, len(g.nodes))
	var stack []string

	var visit func(id string) error
	visit = func(id string) error {
		switch color[id] {
		case gray:
			// Found a cycle: extract the cycle portion from the stack and report it to the user.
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

	// Traverse in declaration order so reported cycles are stable.
	for _, n := range g.nodes {
		if err := visit(n.id); err != nil {
			return err
		}
	}
	return nil
}

// Ready returns the node ids that can start now.
//
// A node can start when its own status is pending and all dependencies are done.
// If any dependency is failed or skipped, the node should be skipped — that is handled by
// MarkSkipped and not returned here.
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

// Blocked returns nodes that should be skipped because an upstream node failed/was skipped.
//
// The insight implemented here: a task does not need to be "completed", only "settled".
// When an upstream failure makes downstream work unnecessary, mark it skipped rather than
// failed — otherwise one node's failure makes the entire chain look red and hides the fact
// that "only one thing is actually wrong".
//
// needs_review also propagates skip: the upstream change has not been merged yet, and building
// on top of it would only stack more changes on the wrong baseline. Rerunning after the conflict
// is resolved is the right approach.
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

// Remaining returns the number of nodes not yet settled.
//
// needs_review counts as "settled": it has stopped and is waiting for a person.
// If it counted as unsettled, the scheduling loop would wait for it to recover on its own —
// which it never will — so every run would end only at the deadlock fallback.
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

// Conflicts returns paths whose write sets overlap between two nodes.
//
// This must be checked before running in parallel: if two agents modify the same file at once,
// the result depends on who writes last, and the diff does not reveal what happened.
//
// Uses simple glob prefix matching rather than a full glob library: the most common declarations
// are "internal/auth/*" and "internal/auth/login.go", so prefix checks suffice and are predictable.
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

// pathsOverlap reports whether two path declarations may hit the same file.
//
// This decision directly determines parallelism, so it must be neither too broad nor too narrow:
//   - Too broad: any tasks in the same directory get serialized, leaving no parallelism.
//   - Too narrow: two agents modify the same file and only find out during merge.
//
// Rules:
//   - With a wildcard, match by prefix ("internal/auth/*" covers all files under that directory)
//   - Without wildcards, only exact equality conflicts
//   - If one declaration is the parent directory of the other, they also conflict (whole directory
//     vs a single file inside it)
func pathsOverlap(a, b string) bool {
	hasGlob := func(p string) bool { return strings.ContainsAny(p, "*?[") }

	// Starts with a wildcard ("*" or "**/*.go"): may conflict with anything.
	if hasGlob(a) && prefixOf(a) == "" {
		return true
	}
	if hasGlob(b) && prefixOf(b) == "" {
		return true
	}

	// A side with a wildcard is checked by prefix.
	if hasGlob(a) && strings.HasPrefix(b, prefixOf(a)) {
		return true
	}
	if hasGlob(b) && strings.HasPrefix(a, prefixOf(b)) {
		return true
	}

	// Neither side has a wildcard: only exact equality conflicts.
	if a == b {
		return true
	}

	// Parent directory relationship: changing "internal" and changing "internal/auth/a.go" collide.
	// Use a separator-boundary prefix check to avoid "internal" matching "internals/x.go".
	if isDirPrefix(a, b) || isDirPrefix(b, a) {
		return true
	}
	return false
}

// prefixOf takes the fixed prefix of a glob.
func prefixOf(p string) string {
	if i := strings.IndexAny(p, "*?["); i >= 0 {
		return p[:i]
	}
	return p
}

// isDirPrefix reports whether a is a parent directory of b (aligned by path separator).
func isDirPrefix(a, b string) bool {
	a = strings.TrimSuffix(filepath.ToSlash(a), "/")
	b = filepath.ToSlash(b)
	return strings.HasPrefix(b, a+"/")
}

// IDs returns node ids in declaration order.
func (g *TaskGraph) IDs() []string {
	out := make([]string, len(g.nodes))
	for i, n := range g.nodes {
		out[i] = n.id
	}
	return out
}

// Dependents returns the ids of nodes directly depending on a node.
func (g *TaskGraph) Dependents(id string) []string {
	n := g.byID[id]
	if n == nil {
		return nil
	}
	return append([]string(nil), n.dependents...)
}

// SortByDeclaration sorts a set of ids in declaration order.
//
// When scheduling results come from a map or random order, this restores a stable order —
// the same input should produce the same execution order, otherwise logs cannot be compared.
func (g *TaskGraph) SortByDeclaration(ids []string) []string {
	rank := make(map[string]int, len(g.nodes))
	for i, n := range g.nodes {
		rank[n.id] = i
	}
	out := append([]string(nil), ids...)
	sort.SliceStable(out, func(i, j int) bool { return rank[out[i]] < rank[out[j]] })
	return out
}
