# M2 设计：DAG 执行器

调研了几个开源实现和官方文档后，记下对 M2 有直接影响的结论。

## 参考来源

| 来源 | 关键结论 |
| --- | --- |
| [Aider Architect/Editor](https://aider.chat/2024/09/26/architect.html) | 把「推理」和「改代码」拆成两次推理，o1 + DeepSeek 达到 85% SOTA。分工让各自专注，模型越强越需要 |
| [Conductor worktrees](https://www.conductor.build/docs/concepts/git-worktrees) | worktree 只带 tracked 文件，gitignored 的 `.env` 不会带过去；`.context` 目录放交接笔记 |
| [Conductor parallel agents](https://www.conductor.build/docs/concepts/parallel-agents) | 共享 vs 隔离取决于「各自落地」还是「共享同一份状态」，有明确的决策表 |
| [Conductor workflow](https://www.conductor.build/docs/concepts/workflow) | **不做自动合并**。冲突交给 agent 处理，人做最终审查 |
| [Dagu Agent DAGs](https://dagu.sh/blog/introducing-agent-dags) | 第三种形状：声明任务和「什么算完成」，模型决定顺序。任务不需要「完成」，只需「了结」 |
| [Claude Code agents](https://code.claude.com/docs/en/agents) | subagent 的价值是隔离上下文，不是并行。五种并行形态各有适用场景 |
| [Claude Code worktrees](https://code.claude.com/docs/en/worktrees) | `.worktreeinclude` 把 gitignored 文件带进 worktree |

## 最重要的三个决定

### 1. 不做自动合并

Conductor 明确把冲突交给 agent、把审查交给人。这否定了「多个 agent 并行改代码 + git 自动 merge」的想法。

Anser 的做法：每个节点一个 worktree，**合并不在执行器里**。执行器只负责把产物和分支准备好，合并是一个显式的、可能失败的步骤。

### 2. 共享还是隔离，看任务形状

| 任务形状 | 用 | 理由 |
| --- | --- | --- |
| 两个功能可以各自上线 | 多个 worktree | 各自分支、各自 PR |
| 一个功能需要实现 + 补测试 | 同一个 worktree | 需要同一份最新代码 |
| 一个分支需要第二意见 | 同一个 worktree | 评论要针对同一个 diff |
| 探索性实验可能丢弃 | 多个 worktree | 隔离，随时可丢 |

这直接影响 `NodeSpec` 的字段设计：需要一个 `Share` 字段声明节点是否与别人共用工作区。

### 3. worktree 必须补 gitignored 文件

这是调研中发现的一个真实陷阱：worktree 从 tracked 文件创建，`.env.local`、本地证书、生成的配置都不会带过去。并行跑起来会因为缺配置而失败，而错误信息完全不指向真正原因。

修法：在运行目录放一个 `.worktreeinclude`，列出需要复制的 gitignored 文件模式。

## 对现有代码的改动

### NodeSpec 新增字段

```go
type NodeSpec struct {
    // ... 已有字段

    // Share 声明这个节点是否与同组的其他节点共用工作区。
    // 为空表示独占（默认）；设为组名则同组的节点共用一个 worktree。
    Share string

    // Timeout 是单个节点的最长运行时间，0 表示用全局默认。
    Timeout time.Duration
}
```

### 执行器改成 DAG 调度

现在是 `for i, n := range run.nodes` 的串行循环。改成：

1. 建图：`DependsOn` 决定边
2. 拓扑排序，找出「所有依赖都已完成」的节点集合
3. 这个集合里的节点并行跑（受 `MaxParallel` 限制）
4. 任一节点完成就重新计算就绪集合
5. 有节点失败时，把依赖它的节点标记为「跳过」而不是「失败」

关键细节：**「跳过」不等于「失败」**。Dagu 那篇文章的洞察——任务不需要完成，只需要了结。上游失败导致下游不用跑，那是 `skipped`，不是 `failed`。运行整体的成功与否由「声明的产物是否齐全」决定，而不是「每个节点是否都跑了」。

### 并行安全的前置条件

并行之前必须确认写集不相交。做法：

- `NodeSpec.Writes` 声明这个节点会改哪些路径（glob）
- 调度时检查同批并行的节点之间有没有交集
- 有交集就串行化，或者拒绝启动并报错

这比「跑起来再说」可靠得多——冲突在调度阶段暴露，而不是在合并阶段。

## 分步实现

**M2.1 —— 拓扑调度（不做并行）**
把串行循环换成 DAG 调度，但仍然一次只跑一个。这一步验证图的正确性：依赖顺序、跳过传播、环检测。

**M2.2 —— 并行执行**
加 `MaxParallel`，同批节点并发跑。这一步验证 worktree 隔离真的有效。

**M2.3 —— 写集冲突检测**
加 `Writes` 声明和调度期检查。

**M2.4 —— gitignored 文件复制**
`.worktreeinclude` 支持。

**M2.5 —— 合并节点**
一个显式的 `integrator` 节点，负责把各分支合起来。它可以失败，失败时运行状态是 `needs_review` 而不是 `failed`。

## 不做的事

- **不做通用的工作流引擎。** 不需要 Temporal、不需要状态机 DSL。拓扑排序 + goroutine + channel，几百行够。
- **不做自动合并。** 见上。
- **不做动态规划。** Dagu 的「模型决定顺序」很有意思，但那是 M4 之后的事。先把声明式的图跑稳。
- **不做跨进程持久化。** 现在是进程内状态，重启即丢。M5 再解决。

## 一个待验证的假设

Dagu 说「任务不需要完成，只需要了结」。这在 Anser 里意味着：一个节点可以因为「上游产物表明不需要它」而跳过，运行仍然成功。

但 M1 的闸门现在要求「声明的产物必须齐全，否则失败」。这两者需要调和：

- 节点自己失败 → 依赖它的节点 `skipped`
- 节点主动判断「不需要做」→ 需要一种显式声明方式

暂时的做法：让节点可以产出 `SKIP` 标记文件，执行器看到就把状态设为 `skipped` 而不是 `failed`。等真实场景跑几次再决定要不要更正式的机制。
