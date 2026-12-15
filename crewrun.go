package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// 这一层是给「新建运行」界面用的。
//
// 和 crewservice.go 的区别：那里是「怎么跑」，这里是「跑之前需要知道
// 什么」。分开是因为前者是执行语义（DAG、worktree、验证），后者是
// 界面需要的事实（当前目录是 git 吗、有哪些模型可用、这个请求合法吗）。
// 混在一起会让两边都变难读。

// RunEnv 是新建运行界面需要知道的环境事实。
type RunEnv struct {
	// Dir 是当前工作目录。
	Dir string
	// IsGit 表示能不能用 worktree 隔离。
	IsGit bool
	// HasCommit 表示仓库有提交。刚 git init 的仓库没有，
	// 那时会退化成普通目录拷贝（见 canUseWorktree）。
	HasCommit bool
	// Branch 是当前分支名，非 git 或 detached 时为空。
	Branch string
	// Dirty 表示有未提交改动。
	//
	// 不影响能不能跑（每个节点有自己的 worktree），但值得提示：
	// 最后「接受」时会要求工作区干净。
	Dirty bool
}

// Env 返回当前工作目录的环境事实。
func (c *CrewService) Env() RunEnv {
	root := c.repoRoot
	env := RunEnv{Dir: root}

	env.IsGit = isGitRepo(root)
	if !env.IsGit {
		return env
	}
	env.HasCommit = canUseWorktree(root)

	if out, err := gitIn(root, "symbolic-ref", "--short", "HEAD"); err == nil {
		env.Branch = strings.TrimSpace(out)
	}
	if out, err := gitIn(root, "status", "--porcelain", "--untracked-files=no"); err == nil {
		env.Dirty = strings.TrimSpace(out) != ""
	}
	return env
}

// SetWorkDir 切换 crew 的工作目录。
//
// 为什么要能切：crew 要跑在用户的**项目**里，而不是 Anser 自己的
// 安装目录。默认用启动目录只适合开发调试。
func (c *CrewService) SetWorkDir(dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("工作目录无效: %w", err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return fmt.Errorf("工作目录不存在: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("不是目录: %s", abs)
	}

	c.mu.Lock()
	c.repoRoot = abs
	c.mu.Unlock()
	return nil
}

// ModelOption 是可选模型的一条记录。
type ModelOption struct {
	// ID 是传给 adapter 的完整标识，比如 "opencode/deepseek-v4.1-flash-free"。
	ID string `json:"id"`
	// Label 是给人看的名字。
	Label string `json:"label"`
	// Free 表示不花钱。
	Free bool `json:"free"`
}

// Models 返回本机可用的模型列表。
//
// 通过 `opencode models` 查询而不是写死：装了哪些 provider 因机器而异，
// 写死的列表在别的机器上会直接报错（这正是 modelForRole 不硬编码
// 模型名的原因）。
func (c *CrewService) Models() []ModelOption {
	bin := resolveOpenCodeBinary()
	cmd := exec.Command(bin, "models")
	out, err := cmd.Output()
	if err != nil {
		return nil
	}

	var opts []ModelOption
	seen := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		id := strings.TrimSpace(line)
		if id == "" || strings.Contains(id, " ") || seen[id] {
			continue
		}
		// 只收带 provider 前缀的（形如 provider/model）。
		if !strings.Contains(id, "/") {
			continue
		}
		seen[id] = true
		opts = append(opts, ModelOption{
			ID:    id,
			Label: modelLabel(id),
			Free:  strings.HasSuffix(id, "-free"),
		})
	}

	// 免费排前面：默认应该是不花钱的选择。
	sort.SliceStable(opts, func(i, j int) bool {
		if opts[i].Free != opts[j].Free {
			return opts[i].Free
		}
		return opts[i].ID < opts[j].ID
	})
	return opts
}

// modelLabel 从模型 ID 提炼一个短标签。
//
// 完整 ID 形如 "magpie/trae-cn/deepseek-v4.1-flash-max"，
// 取最后一段做标签，provider 放在提示里。
func modelLabel(id string) string {
	parts := strings.Split(id, "/")
	if len(parts) == 0 {
		return id
	}
	return parts[len(parts)-1]
}

// ValidateRun 在启动前检查请求是否合法。
//
// 为什么不在 Start 里做：Start 已经返回 error 了，但那些错误是
// 「跑起来之后才发现」（比如任务图有环）。界面需要在**点击之前**
// 就告诉用户哪里不对，否则用户要等一次失败才知道。
//
// 这里的检查是 Start 的前置子集，不是替代：Start 仍然自己做检查，
// 因为它是公开 API，不能依赖调用方先调过 ValidateRun。
func (c *CrewService) ValidateRun(req StartRequest) []string {
	var problems []string

	if strings.TrimSpace(req.Goal) == "" {
		problems = append(problems, "目标不能为空")
	}
	if len(req.Tasks) == 0 {
		// 空任务列表是合法的：Start 会退化成单节点。
		return problems
	}

	// 任务名唯一且非空 —— 依赖是按名字声明的，重名会让图建不起来。
	names := map[string]int{}
	for i, t := range req.Tasks {
		if strings.TrimSpace(t.Name) == "" {
			problems = append(problems, fmt.Sprintf("第 %d 个任务没有名字", i+1))
			continue
		}
		names[t.Name]++
	}
	for name, n := range names {
		if n > 1 {
			problems = append(problems, fmt.Sprintf("任务名重复: %q", name))
		}
	}

	// 依赖必须存在，且不能依赖自己。
	for _, t := range req.Tasks {
		for _, dep := range t.DependsOn {
			if dep == t.Name {
				problems = append(problems, fmt.Sprintf("%q 依赖了自己", t.Name))
				continue
			}
			if names[dep] == 0 {
				problems = append(problems, fmt.Sprintf("%q 依赖了不存在的任务 %q", t.Name, dep))
			}
		}
	}

	// 环检测：用 Start 里的同一套逻辑，保证两边判断一致。
	if len(problems) == 0 {
		ids := make([]string, len(req.Tasks))
		for i := range req.Tasks {
			ids[i] = fmt.Sprintf("t%d", i)
		}
		if _, err := NewTaskGraph(req.Tasks, ids); err != nil {
			problems = append(problems, err.Error())
		}
	}

	return problems
}
