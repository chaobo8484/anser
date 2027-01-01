package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Handoff contract: nodes pass information only through artifact files, never
// conversation history.
//
// This is the most fundamental difference between crew and subagents, and
// where the cost savings come from. Subagents pass the parent's full context
// to the child, costing the sum of both contexts; crew has upstream write its
// conclusions to files and downstream read only what it declares it needs.
//
// Directory layout (one directory per run):
//
//	.anser/runs/<run-id>/
//	  artifacts/
//	    plan.md              ← planner's artifact
//	    tasks/01-auth.md     ← extracted subtasks
//	    findings/review.md   ← reviewer's conclusion
//	  artifacts.json         ← index: who produced what
//
// Artifacts deliberately use Markdown rather than JSON: readable by both
// humans and agents, can be committed to git, diffed, and manually edited.

// Artifact is a single artifact.
type Artifact struct {
	// Path is relative to the run directory, e.g. "artifacts/plan.md".
	Path string `json:"path"`
	// By is the id of the node that produced it.
	By string `json:"by"`
	// At is the write time.
	At int64 `json:"at"`
	// Bytes is the size, used to estimate how much downstream has to read.
	Bytes int `json:"bytes"`
}

// ArtifactStore manages a run's artifacts.
//
// It is also the implementation of the "handoff contract": nodes declare
// which artifacts they need, and the executor decides what to show them based
// on that — rather than giving them the entire upstream transcript.
type ArtifactStore struct {
	// dir is the run's root directory (.anser/runs/<id>).
	dir string
	// mu protects index.
	mu    sync.Mutex
	index []Artifact
}

// NewArtifactStore prepares a run's artifact directory.
func NewArtifactStore(runDir string) (*ArtifactStore, error) {
	for _, sub := range []string{"artifacts", "artifacts/tasks", "artifacts/findings"} {
		if err := os.MkdirAll(filepath.Join(runDir, sub), 0o755); err != nil {
			return nil, fmt.Errorf("artifacts: %w", err)
		}
	}
	s := &ArtifactStore{dir: runDir}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

// load restores the index from disk.
//
// The index is stored as JSON but can also be rebuilt from the filesystem —
// the latter is the crash-recovery fallback: even if artifacts.json is lost
// or corrupted, scanning the directory tells us what is there.
func (s *ArtifactStore) load() error {
	path := filepath.Join(s.dir, "artifacts.json")
	body, err := os.ReadFile(path)
	if err == nil {
		var idx []Artifact
		if json.Unmarshal(body, &idx) == nil {
			s.index = idx
			return nil
		}
	}
	// Fallback: rebuild by scanning the directory. By is unknown, leave it empty.
	entries, err := os.ReadDir(filepath.Join(s.dir, "artifacts"))
	if err != nil {
		return nil
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		p := filepath.Join("artifacts", e.Name())
		info, _ := e.Info()
		s.index = append(s.index, Artifact{
			Path:  filepath.ToSlash(p),
			Bytes: int(info.Size()),
		})
	}
	return nil
}

// save persists the index. Uses the shared atomic write: temp file + fsync + rename.
func (s *ArtifactStore) save() error {
	return atomicWriteJSON(filepath.Join(s.dir, "artifacts.json"), s.index, 0o644)
}

// Record scans a node's workspace after it finishes and records added or
// modified artifacts in the index.
//
// Why scan the workspace instead of having the agent report: the agent does
// not know what it is "supposed" to produce, it just does the work. The
// executor knows what each node should deliver (Node.Produces), so it collects.
func (s *ArtifactStore) Record(nodeID string, paths []string, workspace string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, rel := range paths {
		src := filepath.Join(workspace, filepath.FromSlash(rel))
		body, err := os.ReadFile(src)
		if err != nil {
			// The node did not produce a declared file: skip it; the verification gate decides failure.
			continue
		}
		dst := filepath.Join(s.dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, body, 0o644); err != nil {
			return err
		}

		// Rewriting the same path updates it rather than appending — rerunning a node should overwrite, not stack.
		found := false
		for i := range s.index {
			if s.index[i].Path == rel {
				s.index[i].By = nodeID
				s.index[i].At = time.Now().UnixMilli()
				s.index[i].Bytes = len(body)
				found = true
				break
			}
		}
		if !found {
			s.index = append(s.index, Artifact{
				Path:  rel,
				By:    nodeID,
				At:    time.Now().UnixMilli(),
				Bytes: len(body),
			})
		}
	}
	sort.Slice(s.index, func(i, j int) bool { return s.index[i].Path < s.index[j].Path })
	return s.save()
}

// Read reads an artifact. Returns content and whether it was found.
func (s *ArtifactStore) Read(rel string) (string, bool) {
	body, err := os.ReadFile(filepath.Join(s.dir, filepath.FromSlash(rel)))
	if err != nil {
		return "", false
	}
	return string(body), true
}

// Index returns a copy of the index.
func (s *ArtifactStore) Index() []Artifact {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Artifact(nil), s.index...)
}

// PlaceInto copies specified artifacts into a node's workspace.
//
// Why both inject into the prompt and copy files: content in the prompt
// guarantees the agent sees it (some agents do not read files), while the
// file lets it grep, cite line numbers, or open it in an editor. Each has its
// use case, and providing both is easiest.
func (s *ArtifactStore) PlaceInto(workspace string, rels []string) error {
	for _, rel := range rels {
		body, ok := s.Read(rel)
		if !ok {
			return fmt.Errorf("产物不存在: %s", rel)
		}
		dst := filepath.Join(workspace, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, []byte(body), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// HasAll checks whether all these artifacts have been produced.
func (s *ArtifactStore) HasAll(rels []string) bool {
	for _, rel := range rels {
		if _, err := os.Stat(filepath.Join(s.dir, filepath.FromSlash(rel))); err != nil {
			return false
		}
	}
	return true
}

/* ------------------------------------------------------------------ */
/* Prompt assembly                                                    */
/* ------------------------------------------------------------------ */

// NodeSpec describes a node's position and contract in the graph.
//
// Difference from StartTask: StartTask is the "request submitted by the user",
// while NodeSpec is the "result after executor parsing" — the latter carries
// artifact paths, dependencies, and the actual context to inject.
type NodeSpec struct {
	ID    string
	Name  string
	Role  string
	Model string

	// Prompt is this node's own task instructions.
	Prompt string

	// Produces are the files it should produce (relative to workspace).
	// The executor collects artifacts by this list after the node finishes.
	//
	// Code files and documentation both go here — what matters is "what to
	// produce", not "how many docs to produce". Early versions only had nodes
	// produce impl.md, and agents pasted the entire code into markdown while
	// the actual .go files were never collected.
	Produces []string

	// Notes are human-facing delivery notes (relative to workspace), optional.
	// Kept separate from Produces because their purposes differ: code goes
	// into the repo, notes only need to be readable in the run record.
	Notes []string

	// Needs are the artifacts it needs to read (relative to run directory).
	// This is the handoff contract: only files listed here are injected into the prompt.
	Needs []string

	// Writes are the paths it will modify (globs, relative to workspace).
	// Used before parallel scheduling to check write-set conflicts — if two
	// agents modify the same file simultaneously, the result depends on who
	// writes last, and the diff does not reveal what happened.
	Writes []string

	// DependsOn are prerequisite node ids. Empty means it can start immediately.
	DependsOn []string

	// Verify are check commands run after delivery. They are written into the
	// prompt's acceptance section so the agent can run them before delivering.
	Verify []string
}

// BuildPrompt assembles a node's complete prompt.
//
// The structure is fixed in three parts: task → input artifacts → delivery
// requirements. The order matters: say what to do first (let the model form a
// goal), then give material (avoid it reading a pile of files with no idea
// why), and finally state deliverables (let it know when it is done).
func BuildPrompt(spec NodeSpec, store *ArtifactStore) (string, error) {
	var b strings.Builder

	b.WriteString("# 任务\n\n")
	b.WriteString(spec.Prompt)
	b.WriteString("\n")

	// Input artifacts: inject only declared needs; this is the cost-saving mechanism.
	if len(spec.Needs) > 0 {
		b.WriteString("\n# 输入\n\n")
		b.WriteString("以下是上游节点产出的文件，已放在工作区里：\n\n")
		for _, rel := range spec.Needs {
			content, ok := store.Read(rel)
			if !ok {
				// Missing input is a fatal error, not something to ignore.
				// Letting downstream guess is worse than failing directly.
				return "", fmt.Errorf("节点 %s 需要的产物不存在: %s", spec.ID, rel)
			}
			b.WriteString("## " + rel + "\n\n")
			b.WriteString(content)
			if !strings.HasSuffix(content, "\n") {
				b.WriteString("\n")
			}
			b.WriteString("\n")
		}
	}

	// Delivery requirements: clearly state which files to produce and where.
	// Without this section the agent leaves results in its answer, which does
	// not enter the artifact index and is inaccessible to downstream nodes.
	if len(spec.Produces) > 0 {
		b.WriteString("\n# 交付\n\n")
		b.WriteString("完成后，把结果写入以下文件（相对于当前工作目录）：\n\n")
		for _, rel := range spec.Produces {
			b.WriteString("- `" + rel + "`\n")
		}
		b.WriteString("\n这些文件是下游节点的唯一输入，所以内容要完整、自足 —— ")
		b.WriteString("不要写「见上文」或「同上」，下游看不到你这次的对话。\n")

		// The difference between code files and docs must be stated clearly, or
		// the agent will paste the entire code into markdown (observed in
		// practice) and no real source file will exist.
		if hasCodeFile(spec.Produces) {
			b.WriteString("\n其中代码文件要写成可以直接编译/运行的源文件，")
			b.WriteString("不要把代码贴进 Markdown —— 源码文件本身才是交付物。\n")
		}
	}

	if len(spec.Notes) > 0 {
		b.WriteString("\n# 说明\n\n")
		b.WriteString("另外写一份简短说明（不超过 30 行），记录做了什么、怎么验证的：\n\n")
		for _, rel := range spec.Notes {
			b.WriteString("- `" + rel + "`\n")
		}
	}

	// Verification requirements: tell it what checks run after delivery.
	//
	// The value of this section is not "post-hoc notification" but steering
	// the agent toward compilable code while writing. Observed: without
	// warning, agents write code that "looks right" but misses imports; with
	// warning, they run a compile themselves before delivering.
	if len(spec.Verify) > 0 {
		b.WriteString("\n# 验收\n\n")
		b.WriteString("交付后会执行以下检查，任何一条失败都算这个节点没完成：\n\n")
		for _, cmd := range spec.Verify {
			b.WriteString("- `" + cmd + "`\n")
		}
		b.WriteString("\n请自己先跑一遍，确认能通过再交付。\n")
	}

	return b.String(), nil
}

// hasCodeFile reports whether the produces list contains source files.
//
// Detected by extension for common languages. This lets BuildPrompt add a key
// reminder for the "producing code" case without bothering pure-documentation
// nodes.
func hasCodeFile(paths []string) bool {
	codeExt := map[string]bool{
		".go": true, ".ts": true, ".tsx": true, ".js": true, ".jsx": true,
		".py": true, ".rs": true, ".java": true, ".kt": true, ".rb": true,
		".c": true, ".h": true, ".cpp": true, ".hpp": true, ".cs": true,
		".swift": true, ".php": true, ".sql": true, ".sh": true,
	}
	for _, p := range paths {
		if codeExt[strings.ToLower(filepath.Ext(p))] {
			return true
		}
	}
	return false
}
