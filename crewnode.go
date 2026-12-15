package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// 运行器：把一个节点的生命周期跑完，并在过程中持续把状态推给前端。
//
// 它只关心一个节点，不知道图的存在。这是有意的 —— 图（谁依赖谁、
// 并行几个）是执行器的事，节点内部（起进程、收事件、算花费）是这里的事。
// 两者分开之后，单节点可以独立测试，图也可以单独调。

// RunState 是一个节点的运行时状态。字段名与前端 CrewAgent 对齐。
type RunState struct {
	Status   string
	Activity string
	Tools    []CrewTool
	Error    string
	Cost     float64
	// Context 是最近一次模型回合的输入 token 数，用来画上下文占用条。
	// 分母用 ContextLimit（模型的窗口大小）。
	Context      float64
	ContextLimit int
	Started      int64
	Ended        int64
}

// NodeRunner 跑一个节点。
type NodeRunner struct {
	Adapter Adapter
	// OnUpdate 在状态变化时被调用。由调用方保证串行（运行器内部已加锁）。
	OnUpdate func(RunState)
	// ContextLimit 是上下文窗口大小，用于计算占用比例。
	ContextLimit int
}

// Run 执行一个节点直到结束。
//
// 返回的 error 表示这一轮失败；ctx 取消导致的失败会返回 ctx.Err()，
// 调用方据此区分「用户停的」和「自己坏的」。
func (r *NodeRunner) Run(ctx context.Context, spec Spec) error {
	started := time.Now().UnixMilli()
	limit := r.ContextLimit
	if limit == 0 {
		limit = 200_000
	}

	st := RunState{
		Status:       "active",
		Activity:     "启动中",
		ContextLimit: limit,
		Started:      started,
	}
	var mu sync.Mutex
	push := func() {
		mu.Lock()
		snapshot := st
		// Tools 是切片，快照时复制一份，避免调用方读到正在被改的底层数组。
		snapshot.Tools = append([]CrewTool(nil), st.Tools...)
		mu.Unlock()
		if r.OnUpdate != nil {
			r.OnUpdate(snapshot)
		}
	}
	push()

	events := make(chan Event, 64)
	// 适配器在独立 goroutine 里跑，主 goroutine 消费事件。
	// 这样事件堆积时不会阻塞子进程的 stdout 读取。
	errCh := make(chan error, 1)
	go func() {
		defer close(events)
		errCh <- r.Adapter.Run(ctx, spec, events)
	}()

	for ev := range events {
		switch ev.Kind {
		case EventText:
			// 助手文本：取第一行当活动描述，太长就截断。
			// 卡片上只有一行，完整内容在详情面板里。
			mu.Lock()
			st.Activity = firstLine(ev.Text)
			mu.Unlock()
			push()

		case EventTool:
			if ev.Tool == nil {
				break
			}
			mu.Lock()
			// 活动描述跟着工具走：用户看到的应该是「正在写 cart.ts」，
			// 而不是模型的旁白。
			st.Activity = toolActivity(ev.Tool)
			// 工具列表维护成「当前这一轮用过的工具」，去重。
			// active 标记最近一次还没结束的调用。
			st.Tools = upsertTool(st.Tools, ev.Tool)
			mu.Unlock()
			push()

		case EventStep:
			if ev.Usage == nil {
				break
			}
			mu.Lock()
			st.Cost += ev.Usage.Cost
			// 上下文占用 = 本次输入的 token 数（含缓存读取）。
			// 缓存命中的部分仍然占窗口，所以要算进去。
			used := ev.Usage.Input + ev.Usage.CacheRead
			if used > 0 {
				st.Context = float64(used) / float64(limit)
				if st.Context > 1 {
					st.Context = 1
				}
			}
			mu.Unlock()
			push()
		}
	}

	// 等适配器返回，拿到真正的错误（如果有）。
	runErr := <-errCh
	ended := time.Now().UnixMilli()

	mu.Lock()
	st.Ended = ended
	if runErr != nil {
		st.Status = "failed"
		st.Error = runErr.Error()
		st.Activity = "失败"
	} else {
		st.Status = "done"
		st.Activity = "已完成"
	}
	mu.Unlock()
	push()

	return runErr
}

// firstLine 取第一行非空文本，并按卡片宽度截断。
func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	const max = 60
	runes := []rune(s)
	if len(runes) > max {
		return string(runes[:max]) + "…"
	}
	return s
}

// toolActivity 把一次工具调用翻译成一句人话。
func toolActivity(t *ToolCall) string {
	verb := map[string]string{
		"read": "读取", "write": "写入", "edit": "修改", "patch": "修改",
		"shell": "执行", "bash": "执行", "grep": "搜索", "glob": "查找",
		"webfetch": "抓取", "fetch": "抓取",
	}[t.Name]
	if verb == "" {
		verb = "调用 " + t.Name
	}
	if t.Detail != "" {
		return verb + " " + filepath.Base(t.Detail)
	}
	if t.Title != "" {
		return verb + " " + t.Title
	}
	return verb
}

// upsertTool 把一次调用并进工具列表：同名工具只保留一条，
// 用 active 标记它当前是否正在执行。
func upsertTool(list []CrewTool, t *ToolCall) []CrewTool {
	// 先把所有工具的 active 清掉 —— 同一时刻只有一个工具在跑。
	for i := range list {
		list[i].Active = false
	}
	for i := range list {
		if list[i].Name == t.Name {
			list[i].Active = !t.Done
			return list
		}
	}
	return append(list, CrewTool{Name: t.Name, Active: !t.Done})
}

/* ------------------------------------------------------------------ */
/* 工作区                                                              */
/* ------------------------------------------------------------------ */

// Workspace 是一个节点独占的工作目录。
//
// 每个节点一个 git worktree，理由是并行：两个 agent 同时改同一个
// checkout 会互相踩，而且分不清谁改了什么。worktree 让每个节点
// 有一个独立的、可独立 diff 和丢弃的目录。
type Workspace struct {
	// Dir 是这个节点的工作目录。
	Dir string
	// Branch 是它所在的临时分支。
	Branch string
	// root 是主仓库，用于清理。
	root string
}

// NewWorkspace 为一个节点准备独立工作区。
//
// 优先用 git worktree（并行安全、可丢弃）；仓库不是 git 时退化成
// 普通目录拷贝 —— 让 crew 在没有 git 的目录里也能跑，只是失去隔离。
//
// 建好之后会把 gitignored 的本地文件复制进去。这一步不能省：
// worktree 从 tracked 文件创建，`.env.local`、本地证书、生成的配置
// 都不会带过去。并行跑起来会因为缺配置而失败，而错误信息
// 完全不指向真正原因（表现为「命令找不到」「连接被拒」之类）。
func NewWorkspace(repoRoot, runID, nodeID string) (*Workspace, error) {
	base := filepath.Join(repoRoot, ".anser", "runs", runID, "ws", nodeID)
	if err := os.MkdirAll(filepath.Dir(base), 0o755); err != nil {
		return nil, fmt.Errorf("workspace: %w", err)
	}

	// 是 git 仓库且已经有提交，才能用 worktree。
	if canUseWorktree(repoRoot) {
		branch := "anser/" + runID + "/" + nodeID
		// 目录已存在说明这是重跑（超时、崩溃后重试）。
		// 先清掉：`git worktree add` 在目录存在时会直接失败，
		// 而这个失败会让重试永远不可能成功 —— 节点看起来「一跑就挂」。
		//
		// 用 worktree remove 而不是 os.RemoveAll：前者会同时清掉
		// .git/worktrees 里的注册项，否则主仓库会累积一堆
		// 指向已删目录的僵尸 worktree。
		if _, err := os.Stat(base); err == nil {
			rm := exec.Command("git", "worktree", "remove", "--force", base)
			rm.Dir = repoRoot
			if out, rmErr := rm.CombinedOutput(); rmErr != nil {
				// 可能它根本不是 worktree（残留的普通目录），
				// 那就直接删。这一步失败才真的算错误。
				if err := os.RemoveAll(base); err != nil {
					return nil, fmt.Errorf("workspace: 清理旧工作区 %s: %s: %w",
						base, strings.TrimSpace(string(out)), err)
				}
			}
			// 注册项可能还在（worktree remove 成功但目录被外部删过），
			// prune 是幂等的，多调一次没有代价。
			prune := exec.Command("git", "worktree", "prune")
			prune.Dir = repoRoot
			_ = prune.Run()
		}

		// -B 覆盖同名分支：重跑同一个节点时不该因为分支已存在而失败。
		cmd := exec.Command("git", "worktree", "add", "-B", branch, base, "HEAD")
		cmd.Dir = repoRoot
		if out, err := cmd.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("workspace: git worktree: %s: %w", strings.TrimSpace(string(out)), err)
		}
		w := &Workspace{Dir: base, Branch: branch, root: repoRoot}
		// 复制本地文件。失败不致命 —— 有些项目根本不需要，
		// 而把它当致命错误会让「没配 .worktreeinclude」变成启动失败。
		if err := w.copyIgnoredFiles(); err != nil {
			return nil, fmt.Errorf("workspace: 复制本地文件: %w", err)
		}
		return w, nil
	}

	// 不是 git：普通目录。
	//
	// 同样要清空旧内容。残留文件会造成更隐蔽的错误：
	// 上一轮写的产物还在，HasAll 检查会通过，于是节点「成功」
	// 却什么也没产出 —— 这种假成功比直接失败难查得多。
	if err := os.RemoveAll(base); err != nil {
		return nil, fmt.Errorf("workspace: 清理旧目录: %w", err)
	}
	if err := os.MkdirAll(base, 0o755); err != nil {
		return nil, fmt.Errorf("workspace: %w", err)
	}

	// 必须把项目文件拷进来。
	//
	// 这一点曾经漏掉，后果比想象中严重：工作区是个空目录，
	// agent 看不到 go.mod、package.json、现有源码 —— 它只能
	// 凭 prompt 凭空写代码。于是「实现一个功能」变成「在一个
	// 空白目录里造一个孤立文件」，既没法编译也没法集成。
	//
	// 而这个问题在 git 仓库里完全看不到（worktree 自带 tracked
	// 文件），所以只在非 git 项目里出现，很容易漏测。
	w := &Workspace{Dir: base, root: repoRoot}
	if err := w.copyProjectFiles(); err != nil {
		return nil, fmt.Errorf("workspace: 复制项目文件: %w", err)
	}
	return w, nil
}

// copyProjectFiles 把主目录的项目文件复制进工作区（仅非 git 路径用）。
//
// 跳过三类：
//   - `.git`：没必要，而且巨大
//   - `.anser`：运行产物自己，复制进去会递归膨胀
//   - `node_modules`、`vendor` 这类依赖目录：几十万文件，
//     复制耗时远超收益。让 agent 自己 install。
//
// 这是「够用」而不是「完整」：真要精确控制，项目应该用 git
// （worktree 天然只带 tracked 文件）。
func (w *Workspace) copyProjectFiles() error {
	if w == nil || w.root == "" || w.Dir == "" {
		return nil
	}

	skipDirs := map[string]bool{
		".git":         true,
		".anser":       true,
		"node_modules": true,
		"vendor":       true,
		".venv":        true,
		"venv":         true,
		"__pycache__":  true,
		"target":       true, // Rust / Maven
		"dist":         true,
		"build":        true,
	}

	return filepath.Walk(w.root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			// 单个文件读不到不算致命：权限问题或正在被删。
			return nil
		}
		rel, relErr := filepath.Rel(w.root, p)
		if relErr != nil || rel == "." {
			return nil
		}
		if info.IsDir() {
			if skipDirs[info.Name()] {
				return filepath.SkipDir
			}
			return nil
		}

		// 只复制普通文件。符号链接跳过 —— 复制它们可能
		// 指向工作区外，也可能形成环。
		if !info.Mode().IsRegular() {
			return nil
		}

		dst := filepath.Join(w.Dir, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		body, readErr := os.ReadFile(p)
		if readErr != nil {
			return nil
		}
		// 权限按 0644 写。这里不像 copyIgnoredFiles 那样区分
		// 密钥文件：这是整个项目，而密钥文件本来就在里面。
		if err := os.WriteFile(dst, body, 0o644); err != nil {
			return err
		}
		return nil
	})
}

// defaultIgnoredPatterns 是默认要复制的本地文件。
//
// 这份列表来自实际踩过的坑：`.env` 类文件缺失会让应用起不来，
// 而错误信息通常只报「配置项为空」，看不出是文件没复制过来。
// 用户可以用 .worktreeinclude 覆盖或追加。
var defaultIgnoredPatterns = []string{
	".env",
	".env.*",
	".env.local",
	"*.pem",
	"*.key",
	"*.crt",
	".npmrc",
	".yarnrc",
	".tool-versions",
}

// copyIgnoredFiles 把主仓库里 gitignored 的本地文件复制进 worktree。
//
// 为什么需要它：worktree 只带 tracked 文件。Conductor 和 Claude Code
// 都遇到过这个问题，解法都是「显式声明要带哪些」。
//
// 两个来源：
//   - 仓库根的 .worktreeinclude：一行一个模式，支持 glob
//   - 内置的默认列表（.env 等）
//
// 只复制 git 确实忽略的文件 —— 这既是安全边界（不会把改了一半的
// 源码带过去），也避免了与 worktree 里已有的 tracked 文件冲突。
func (w *Workspace) copyIgnoredFiles() error {
	if w == nil || w.root == "" || w.Dir == "" {
		return nil
	}

	patterns := append([]string(nil), defaultIgnoredPatterns...)
	if body, err := os.ReadFile(filepath.Join(w.root, ".worktreeinclude")); err == nil {
		for _, line := range strings.Split(string(body), "\n") {
			line = strings.TrimSpace(line)
			// 跳过空行和注释
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			patterns = append(patterns, line)
		}
	}

	// 只处理确实被 git 忽略的路径：这是安全边界。
	// 没有 git 的环境下 ignore 查询会失败，那就全都不复制 ——
	// 宁可不带，也不要把改了一半的源码带进 worktree。
	ignored := w.ignoredSet()
	if len(ignored) == 0 {
		return nil
	}

	for _, pat := range patterns {
		for _, rel := range matchIgnored(ignored, pat) {
			if err := copyOne(w.root, w.Dir, rel); err != nil {
				return err
			}
		}
	}
	return nil
}

// ignoredSet 返回主仓库里被 git 忽略的相对路径集合。
//
// 用 `git ls-files --others --ignored --exclude-standard`：
// 它列出的正是「存在、未被跟踪、被忽略」的文件，正是要带走的那些。
func (w *Workspace) ignoredSet() map[string]bool {
	cmd := exec.Command("git", "ls-files", "--others", "--ignored", "--exclude-standard", "-z")
	cmd.Dir = w.root
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	set := make(map[string]bool)
	for _, rel := range strings.Split(string(out), "\x00") {
		if rel == "" {
			continue
		}
		set[filepath.ToSlash(rel)] = true
	}
	return set
}

// matchIgnored 在忽略集合里找匹配某个模式的文件。
//
// 只支持两种模式，覆盖实际用到的全部场景：
//   - 精确路径（".env"）
//   - 单层通配（".env.*"、"*.pem"）
//
// 不做递归 glob：`.env` 这类文件都在仓库根，而复杂的模式
// 用 .worktreeinclude 写出来往往是为了覆盖整个目录 ——
// 那属于「带一整个本地目录」的需求，和这里的场景不同。
func matchIgnored(ignored map[string]bool, pattern string) []string {
	pattern = filepath.ToSlash(pattern)
	var out []string

	if !strings.ContainsAny(pattern, "*?[") {
		if ignored[pattern] {
			out = append(out, pattern)
		}
		return out
	}

	// 通配只作用于文件名（最后一段），目录部分必须精确匹配。
	// 这样 ".env.*" 匹配根目录的 .env.local，而不会匹配
	// "some/deep/dir/.env.local" —— 后者属于「带整个子树」，
	// 不是这个模式的意图。
	dir, filePat := "", pattern
	if i := strings.LastIndex(pattern, "/"); i >= 0 {
		dir, filePat = pattern[:i], pattern[i+1:]
	}
	for rel := range ignored {
		if dir != "" {
			if !strings.HasPrefix(rel, dir+"/") {
				continue
			}
			// 只匹配该目录下第一层
			rest := rel[len(dir)+1:]
			if strings.Contains(rest, "/") {
				continue
			}
			if ok, _ := filepath.Match(filePat, rest); ok {
				out = append(out, rel)
			}
			continue
		}
		// 根目录：文件名不含路径分隔符
		if strings.Contains(rel, "/") {
			continue
		}
		if ok, _ := filepath.Match(filePat, rel); ok {
			out = append(out, rel)
		}
	}
	return out
}

// copyOne 复制单个文件，保留权限位。
func copyOne(srcRoot, dstRoot, rel string) error {
	src := filepath.Join(srcRoot, filepath.FromSlash(rel))
	dst := filepath.Join(dstRoot, filepath.FromSlash(rel))

	info, err := os.Stat(src)
	if err != nil {
		// 文件可能在两次调用之间被删了，不算错误。
		return nil
	}
	if info.IsDir() {
		return nil
	}

	body, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}

	// 权限：Windows 上 Stat 返回的 Mode().Perm() 不可靠（常见结果是
	// 0666，即使源文件是 0600），所以按文件名推断而不是照搬。
	// 私钥和 .env 这类文件默认收紧到 0600 —— 它们通常含凭证，
	// 而 0644 会让同机的其他用户读到。
	perm := os.FileMode(0o644)
	if isSecretFile(rel) {
		perm = 0o600
	}
	if err := os.WriteFile(dst, body, perm); err != nil {
		return err
	}
	// WriteFile 的 perm 只在创建时生效；如果目标已存在，
	// 显式 Chmod 才能确保权限正确（重跑同一个节点会走到这里）。
	return os.Chmod(dst, perm)
}

// isSecretFile 判断一个文件是否含凭证。
//
// 这类文件复制进 worktree 后应当只有属主可读。判断按名字，
// 因为内容不可靠（.env 里也可能只有端口号），而误判的代价
// 是「权限比需要的小」，不会造成问题。
func isSecretFile(rel string) bool {
	base := strings.ToLower(filepath.Base(rel))
	switch {
	case base == ".env" || strings.HasPrefix(base, ".env."):
		return true
	case strings.HasSuffix(base, ".pem"),
		strings.HasSuffix(base, ".key"),
		strings.HasSuffix(base, ".p12"),
		strings.HasSuffix(base, ".pfx"):
		return true
	case base == ".npmrc" || base == ".yarnrc":
		// 这两个文件常含 registry token
		return true
	case base == "id_rsa" || base == "id_ed25519":
		return true
	}
	return false
}

// Cleanup 移除工作区。
//
// 保留分支不删：节点产出的补丁还在那个分支上，删掉就找不回来了。
// 调用方（执行器）决定什么时候合并、什么时候真正丢弃。
func (w *Workspace) Cleanup(keep bool) {
	if w == nil || w.root == "" || w.Branch == "" {
		return
	}
	if keep {
		return
	}
	cmd := exec.Command("git", "worktree", "remove", "--force", w.Dir)
	cmd.Dir = w.root
	_ = cmd.Run()
}

// isGitRepo 判断目录是否在一个 git 仓库里。
func isGitRepo(dir string) bool {
	cmd := exec.Command("git", "rev-parse", "--git-dir")
	cmd.Dir = dir
	return cmd.Run() == nil
}

// canUseWorktree 判断能否为这个目录创建 git worktree。
//
// 比 isGitRepo 多一个条件：仓库必须至少有一个提交。
//
// 为什么需要这个额外检查：刚 `git init` 的仓库没有 HEAD，
// 而 `git worktree add ... HEAD` 会以 `invalid reference: HEAD`
// 失败。这不是罕见情况 —— 用户新建项目时的第一步就是 init，
// 然后立刻想让 crew 帮忙写初始代码，正好撞上这个窗口。
//
// 那种情况下退化成普通目录拷贝是正确的：没有提交就没有
// 「已跟踪的基线」，worktree 本身也给不出任何东西。
func canUseWorktree(dir string) bool {
	if !isGitRepo(dir) {
		return false
	}
	// rev-parse --verify 在 HEAD 不存在时返回非零。
	cmd := exec.Command("git", "rev-parse", "--verify", "HEAD")
	cmd.Dir = dir
	return cmd.Run() == nil
}

// listFiles 列出工作区里的文件（相对路径，跳过 .git 和 artifacts）。
//
// 只在失败时调用，用来把「它到底写了什么」写进错误信息 ——
// 排查产物缺失时，最需要知道的就是这个。
func listFiles(dir string) []string {
	var out []string
	_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil || info == nil {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil || rel == "." {
			return nil
		}
		// 跳过 git 内部和产物目录，它们不是「节点写的文件」。
		base := filepath.Base(rel)
		if base == ".git" || base == "artifacts" {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if info.IsDir() {
			return nil
		}
		out = append(out, filepath.ToSlash(rel))
		return nil
	})
	return out
}
