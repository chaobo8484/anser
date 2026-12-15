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

// 交接契约：节点之间只通过产物文件传递信息，不传对话历史。
//
// 这是 crew 与 subagent 最本质的区别，也是它省钱的地方。
// subagent 把父的完整上下文塞给子，代价是两边上下文之和；
// crew 让上游把结论写成文件，下游只读自己声明需要的那些。
//
// 目录形状（一次运行一个目录）：
//
//	.anser/runs/<run-id>/
//	  artifacts/
//	    plan.md              ← 规划员的产物
//	    tasks/01-auth.md     ← 拆出来的子任务
//	    findings/review.md   ← 审阅员的结论
//	  artifacts.json         ← 索引：谁产出了什么
//
// 产物刻意用 Markdown 而不是 JSON：人和 agent 都读得懂，
// 可以直接进 git、可以 diff、用户也能手改。

// Artifact 是一份产物。
type Artifact struct {
	// Path 相对运行目录，比如 "artifacts/plan.md"。
	Path string `json:"path"`
	// By 是产出它的节点 id。
	By string `json:"by"`
	// At 是写入时间。
	At int64 `json:"at"`
	// Bytes 是大小，用于估算「下游要读多少」。
	Bytes int `json:"bytes"`
}

// ArtifactStore 管理一次运行的产物。
//
// 它同时是「交接契约」的落地：节点声明自己需要哪些产物，
// 执行器据此决定给它看什么 —— 而不是把上游的 transcript 全给它。
type ArtifactStore struct {
	// dir 是运行的根目录（.anser/runs/<id>）。
	dir string
	// mu 保护 index。
	mu    sync.Mutex
	index []Artifact
}

// NewArtifactStore 准备一个运行的产物目录。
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

// load 从磁盘恢复索引。
//
// 索引存成 JSON 但也可以从文件系统重建 —— 后者是崩溃恢复的兜底：
// 即使 artifacts.json 丢了或写坏了，扫一遍目录也能知道有什么。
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
	// 回退：扫目录重建。By 字段无从得知，留空。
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

// save 把索引落盘。先写临时文件再 rename，避免写一半崩掉留下坏 JSON。
func (s *ArtifactStore) save() error {
	body, err := json.MarshalIndent(s.index, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(s.dir, "artifacts.json.tmp")
	if err := os.WriteFile(tmp, body, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(s.dir, "artifacts.json"))
}

// Record 在节点结束后扫描它的工作区，把新增/修改的产物记进索引。
//
// 为什么扫工作区而不是让 agent 主动上报：agent 不知道自己「应该」
// 产出什么，它只是干活。执行器知道每个节点该交什么（Node.Produces），
// 所以由执行器去收。
func (s *ArtifactStore) Record(nodeID string, paths []string, workspace string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, rel := range paths {
		src := filepath.Join(workspace, filepath.FromSlash(rel))
		body, err := os.ReadFile(src)
		if err != nil {
			// 节点没产出声明的文件：跳过，由验证闸门去判定失败。
			continue
		}
		dst := filepath.Join(s.dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, body, 0o644); err != nil {
			return err
		}

		// 同一路径重写就更新，不追加 —— 重跑一个节点应该覆盖而不是堆叠。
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

// Read 读一份产物。返回内容与是否找到。
func (s *ArtifactStore) Read(rel string) (string, bool) {
	body, err := os.ReadFile(filepath.Join(s.dir, filepath.FromSlash(rel)))
	if err != nil {
		return "", false
	}
	return string(body), true
}

// Index 返回索引副本。
func (s *ArtifactStore) Index() []Artifact {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Artifact(nil), s.index...)
}

// PlaceInto 把指定产物复制进节点的工作区。
//
// 为什么既贴进 prompt 又复制文件：prompt 里的内容保证了 agent
// 一定能看到（有些 agent 不读文件），文件则让它可以 grep、引用行号、
// 或者用编辑器打开。两种方式各有场景，都给最省事。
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

// HasAll 检查这些产物是否都已经产出。
func (s *ArtifactStore) HasAll(rels []string) bool {
	for _, rel := range rels {
		if _, err := os.Stat(filepath.Join(s.dir, filepath.FromSlash(rel))); err != nil {
			return false
		}
	}
	return true
}

/* ------------------------------------------------------------------ */
/* Prompt 组装                                                         */
/* ------------------------------------------------------------------ */

// NodeSpec 描述一个节点在图里的位置与契约。
//
// 与 StartTask 的区别：StartTask 是「用户提交的请求」，
// NodeSpec 是「执行器解析后的结果」—— 后者带上了产物路径、
// 依赖关系、以及实际要注入的上下文。
type NodeSpec struct {
	ID    string
	Name  string
	Role  string
	Model string

	// Prompt 是这个节点自己的任务说明。
	Prompt string

	// Produces 是它应当产出的文件（相对工作区）。
	// 执行器在节点结束后按这个列表收产物。
	//
	// 代码文件和说明文档都写在这里 —— 关键是「产出什么」而不是
	// 「产出多少文档」。早期版本只让节点产出 impl.md，结果 agent
	// 把整份代码贴进了 markdown 里，真正的 .go 文件反而没被收集。
	Produces []string

	// Notes 是给人看的交付说明（相对工作区），可选。
	// 和 Produces 分开是因为它们的用途不同：代码要进仓库，
	// 说明只需要在运行记录里能读到。
	Notes []string

	// Needs 是它需要读的产物（相对运行目录）。
	// 这就是交接契约：只有列在这里的文件会被注入 prompt。
	Needs []string

	// Writes 是它会改写的路径（glob，相对工作区）。
	// 并行调度前用它检查写集冲突 —— 两个 agent 同时改同一个文件，
	// 结果取决于谁后写，而且 diff 里看不出发生了什么。
	Writes []string

	// DependsOn 是前置节点 id。空表示可以立刻开始。
	DependsOn []string

	// Verify 是交付后会执行的检查命令。它会写进 prompt 的验收段，
	// 让 agent 在交付前自己先跑一遍。
	Verify []string
}

// BuildPrompt 组装一个节点的完整 prompt。
//
// 结构固定为三段：任务 → 输入产物 → 交付要求。
// 这个顺序有讲究：先说做什么（让模型建立目标），
// 再给材料（避免它先读一堆不知道干什么的文件），
// 最后说交付什么（让它知道什么时候算完）。
func BuildPrompt(spec NodeSpec, store *ArtifactStore) (string, error) {
	var b strings.Builder

	b.WriteString("# 任务\n\n")
	b.WriteString(spec.Prompt)
	b.WriteString("\n")

	// 输入产物：只注入声明需要的，这是省钱的机制。
	if len(spec.Needs) > 0 {
		b.WriteString("\n# 输入\n\n")
		b.WriteString("以下是上游节点产出的文件，已放在工作区里：\n\n")
		for _, rel := range spec.Needs {
			content, ok := store.Read(rel)
			if !ok {
				// 缺输入是致命错误，不是可以忽略的。
				// 让下游凭猜测干活比直接失败更糟。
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

	// 交付要求：明确说产出哪些文件、写到哪里。
	// 不写这一段的话 agent 会把结果留在回答里，
	// 而回答不进产物索引，下游拿不到。
	if len(spec.Produces) > 0 {
		b.WriteString("\n# 交付\n\n")
		b.WriteString("完成后，把结果写入以下文件（相对于当前工作目录）：\n\n")
		for _, rel := range spec.Produces {
			b.WriteString("- `" + rel + "`\n")
		}
		b.WriteString("\n这些文件是下游节点的唯一输入，所以内容要完整、自足 —— ")
		b.WriteString("不要写「见上文」或「同上」，下游看不到你这次的对话。\n")

		// 代码文件与说明文档的区别必须说清楚，否则 agent 会把
		// 整份代码贴进 markdown（实测会发生），真正的源文件反而不存在。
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

	// 验证要求：告诉它交付后会跑什么检查。
	//
	// 这一段的价值不是「事后通知」，而是让它在写的时候就朝可编译的
	// 方向走。实测：不提前说，agent 会写出「看起来对」但漏 import
	// 的代码；提前说了，它自己会跑一次编译再交。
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

// hasCodeFile 判断产出列表里有没有源码文件。
//
// 按扩展名判断，覆盖常见的几种。这样 BuildPrompt 能针对
// 「产出代码」这个场景加一句关键提示，而纯文档节点不会被打扰。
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
