# Anser

Wails v3 + React + TypeScript 桌面应用。Go 负责后端逻辑，React 负责界面，构建产物是单个原生可执行文件。

## 环境

| 依赖 | 版本 | 说明 |
| --- | --- | --- |
| Go | 1.27.4 | `D:\AAA_Dev\tools\go`（便携版） |
| Wails CLI | v3.1.0 | `go install github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0` |
| task | 3.x | `go install github.com/go-task/task/v3/cmd/task@latest` |
| Node / pnpm | 24 / 10 | 前端构建 |
| WebView2 Runtime | 158.0.4370.61 | Windows 上唯一必需的系统组件 |

Windows 下**不需要** gcc / Visual Studio：Wails 走 WebView2，Go 侧 `CGO_ENABLED=0`。

## 命令

| 命令 | 作用 |
| --- | --- |
| `task dev` | 开发模式：Vite 热更新 + Go 改动自动重编译重启 |
| `task build` | 构建到 `bin/anser.exe` |
| `task build DEVTOOLS=true` | 同上，并启用 DevTools |
| `task run` | 运行已构建的可执行文件 |
| `task package` | 打 NSIS 安装包（需先装 NSIS） |

## 目录结构

```
main.go               应用入口：创建 App、注册 Service、开窗口
appservice.go         运行环境信息（GetInfo / Ping）
crewservice.go        crew 树数据（Snapshot / Steer）
build/                各平台构建配置、图标、安装包脚本
  config.yml          产品信息（公司、版本、标识符）
  windows/            Windows 资源、manifest、NSIS 脚本
frontend/             React 前端
  src/App.tsx         页面：拉取 crew 树并渲染 AgentCrew
  src/TitleBar.tsx    无边框窗口的自绘标题栏
  src/components/ui/  13 个自包含组件（自带 CSS，无外部依赖）
  src/styles/         组件样式表
  bindings/           wails3 自动生成的 TS 代理，勿手改
  public/style.css    页面级样式
Taskfile.yml          构建任务入口，PACKAGE_MANAGER 已设为 pnpm
```

## 前后端调用

在 Go 里定义方法，`task build` 或 `wails3 generate bindings` 会生成 TypeScript 代理：

```go
// appservice.go
func (a *AppService) Ping(message string) string {
    return "pong ← " + message
}
```

前端直接调用，无需手写 IPC：

```ts
import { AppService } from '../bindings/agent-team'
const reply = await AppService.Ping('hello')
```

新增 Service 后要在 `main.go` 的 `application.Options.Services` 里注册。

## crew 组件

`src/components/ui/` 下是自包含的 agent crew 组件，不依赖 Tailwind、clsx 或任何 UI 库，CSS 通过 `injectCss` 在运行时注入。

数据流：`CrewService.Snapshot()` → `bindings/agent-team/crewservice.ts` → `App.tsx` → `AgentCrew`。

Go 侧结构体（`crewservice.go`）的 JSON 字段必须与 `agent-crew.tsx` 的 `CrewAgent` 一致。改字段后重新生成 bindings：

```powershell
wails3 generate bindings -ts -i
```

`CrewAgent.logo` / `modelLogo` 是 `ReactNode`，Go 无法提供；图标统一走 `icon` 字段（`AgentIconName` 字符串枚举，如 `claudecode`、`codex`、`cursor`、`opencode`）。

## crew 运行时（M0 + M1 + M2.1 ~ M2.6）

crew 可以编排多个 coding agent 完成一件任务。当前实现了单机版本，带产物交接契约和 DAG 调度。

### 结构

| 文件 | 职责 |
| --- | --- |
| `crewadapter.go` | 适配器接口 + OpenCode 实现。把 `Spec` 跑成 `Event` 流 |
| `crewnode.go` | 单节点运行器（状态机）+ 工作区（git worktree / 目录拷贝） |
| `crewartifact.go` | 产物库 + prompt 组装（交接契约） |
| `crewgraph.go` | 任务图：拓扑调度、环检测、失败传播、写集冲突检测 |
| `crewverify.go` | 验证闸门：跑检查命令、超时、错误归因 |
| `crewmerge.go` | 节点提交 + 分支合并 + 冲突报告 |
| `crewaccept.go` | 接受 / 丢弃运行结果（唯一会改用户分支的操作） |
| `crewconflict.go` | 冲突解决的可信性检查（存活分析、标记检测） |
| `crewresolve.go` | 用 agent 解冲突的 resolver |
| `crewservice.go` | 服务层：`Start` / `Stop` / `Snapshot`，把运行状态推给前端 |
| `crewdemo.go` | 内置演示树，没有 agent CLI 时也能开发界面 |

### 数据流

```
Start(req) → 建 crewRun + 任务图（环检测在启动前）
          → 调度循环：传播跳过 → 挑一批就绪节点 → 并发跑完
          → 每节点：worktree + 本地文件 + BuildPrompt(任务 + Needs + 交付 + 验收)
          → NodeRunner → OpenCodeAdapter → opencode 进程
          → Event 流 → RunState → anser:crew:update → 前端
          → 收产物（Produces）→ 验证闸门 → 提交到节点分支
          → 整合节点：合并分支（在独立 worktree 里）→ done / needs_review
          → 用户接受：合并分支接到当前分支（唯一会改用户工作区的步骤）
```

前端订阅 `anser:crew:update`（见 `App.tsx`），收到的是整棵树，不是增量。

### 交接契约（M1 的核心）

节点之间**只通过产物文件传递信息，不传对话历史**。这是 crew 与 subagent 最本质的区别。

实测数据（免费模型 `opencode/deepseek-v4.1-flash-free`）：

| 节点 | 输入 tokens | 说明 |
| --- | --- | --- |
| 规划员 | 13,991 | 拿到任务，产出 plan.md |
| 实现员 | 14,218 | 只拿到任务 + plan.md（1792 字节） |

比值 **1.02**。如果实现员继承了规划员的完整 transcript，这个比值会在 2 以上。

三个字段决定一切：

- `Needs` —— 它要读哪些产物。**只有列在这里的会被注入 prompt。**
- `Produces` —— 它要交哪些文件。路径相对工作区，收进产物库后保持同一路径。
- `Notes` —— 附加说明，只进运行记录，不进下游 prompt。

### DAG 调度（M2.1）

调度按依赖关系而不是声明顺序。四个状态决定一切：

| 状态 | 含义 |
| --- | --- |
| `pending` | 等待依赖完成 |
| `running` | 正在跑 |
| `done` | 完成，产物已收集 |
| `failed` | 自己出错 |
| `skipped` | 上游未了结，**没有执行** |

**`skipped` 不是 `failed`。** 上游失败导致下游不用跑，那是正常的了结。合并成 `failed` 会让整条链看起来全是红的，掩盖「真正出问题的只有一个」这个事实。

这个区分来自 [Dagu 的 Agent DAG 设计](https://dagu.sh/blog/introducing-agent-dags)：任务不需要「完成」，只需要「了结」。

启动前会做三件检查，任何一件失败都直接报错而不是跑到一半卡住：

- **环检测**：DFS 找环，报出完整路径
- **悬空依赖**：依赖一个不存在的任务名
- **重名**：两个任务用同一个 `Name`

### 并行执行（M2.2）

`MaxParallel` 控制同时跑几个节点。默认串行 —— 并行只在写集不相交时安全，而「不相交」需要每个任务显式声明 `Writes`，所以是**显式打开**而不是显式关闭。

调度每一轮做三件事：传播跳过、挑一批可并行的就绪节点、并发跑完再进下一轮。

**为什么按批而不是「谁先完成谁补位」**：后者能让 CPU 更满，但同一份输入会产生不同的执行顺序 —— 排查失败时无法复现。按批牺牲一点吞吐，换来可重复的调度。

`pickBatch` 的三个约束，按优先级：

1. 数量不超过 `MaxParallel`
2. 批内任意两个节点的写集不相交
3. 保持声明顺序

冲突时不是跳过节点，而是留给下一批 —— 它仍然是就绪的，只是这一轮不跑。串行化只影响顺序，不影响正确性。

**没声明 `Writes` 的节点一律串行。** 这是安全默认：不声明写集意味着「可能改任何东西」，两个这样的节点放在一起跑就是隐患。想并行就必须显式声明，而不是靠不声明「意外获得」并行。

实测：3 个互不依赖的节点，`MaxParallel = 3` 时峰值并发达到 3，总耗时约等于单个节点（串行需 3 倍）。两个都写 `shared.md` 的节点，即使上限是 3 也串行执行。

### 工作区与本地文件（M2.2）

每个节点在 `.anser/runs/<run-id>/ws/<node-id>` 建 git worktree，分支名 `anser/<run-id>/<node-id>`。

**worktree 只带 tracked 文件。** `.env`、本地证书、生成的配置都不会过去，并行跑起来会因为缺配置失败，而错误信息完全不指向真正原因（表现为「命令找不到」「连接被拒」）。`NewWorkspace` 建好 worktree 后会复制这些文件：

| 来源 | 内容 |
| --- | --- |
| 内置默认 | `.env`、`.env.*`、`*.pem`、`*.key`、`*.crt`、`.npmrc`、`.yarnrc`、`.tool-versions` |
| 仓库根 `.worktreeinclude` | 一行一个模式，支持精确路径和单层通配，`#` 开头是注释 |

**只复制 git 确实忽略的文件。** 这既是安全边界（不把改了一半的源码带过去），也避免与 worktree 里已有的 tracked 文件冲突。没有 git 的环境下不做复制 —— 宁可不带。

含凭证的文件（`.env`、`*.pem`、`id_rsa` 等）按 0600 写入。Windows 上 `os.Chmod` 只能切换只读位，这条只在 Linux/macOS 生效。

**重跑会先清空旧工作区。** 超时重试时残留目录会让 `git worktree add` 直接失败，节点看起来「一跑就挂」。非 git 路径更危险：残留的产物文件会让「产物是否齐全」的检查通过，节点「成功」却什么也没做。

**非 git 项目的工作区要拷入项目文件。** 这一点曾经漏掉，后果比想象中严重：工作区是空目录，agent 看不到 `go.mod`、`package.json`、现有源码，只能凭 prompt 凭空写孤立文件——「实现一个功能」变成「造一个和项目无关的文件」。这个 bug 在 git 项目里完全看不到（worktree 自带 tracked 文件），只在非 git 项目里出现，很容易漏测。

复制时跳过 `.git`、`.anser`、`node_modules`、`vendor`、`.venv`、`target`、`dist`、`build`。依赖目录动辄几十万文件，复制它们会让「创建工作区」从毫秒级变成分钟级，而 agent 需要的是源码不是依赖。

**刚 `git init` 的仓库不能用 worktree。** 没有 HEAD 时 `git worktree add ... HEAD` 会以 `invalid reference: HEAD` 失败，每个节点都挂。这不是罕见情况——用户新建项目的第一步就是 init，然后立刻想让 crew 写初始代码，正好撞上这个窗口。`canUseWorktree` 比 `isGitRepo` 多检查一次 `rev-parse --verify HEAD`，没有提交就退化成普通目录（没有提交就没有已跟踪基线，worktree 本身也给不出东西）。

### 验证闸门（M2.3）

节点说「做完了」之后，实际跑一遍检查。没有闸门时，「成功」只意味着「agent 进程退出了 0」—— 一个声称改好代码、实际编译不过的节点会被判为 `done`，下游拿着坏输入继续工作，错误在最后一刻才暴露且无法归因。

闸门只判断**有没有坏**，不判断**好不好**。品味交给 reviewer 节点；编译和测试这类机器能查的东西不该浪费模型。

**三条路径，优先级从高到低：**

| 情况 | 行为 |
| --- | --- |
| `NoVerify: true` | 什么都不跑 |
| 显式声明 `Verify.Commands` | 按声明跑 |
| 都没声明 | 按项目类型推断 |

**推断规则**（只在 `Produces` 含源码文件时生效）：

| 项目信号 | 推断命令 |
| --- | --- |
| `go.mod` | `go build ./...` + `go vet ./...` |
| `Cargo.toml` | `cargo check` |
| `tsconfig.json` | `npx tsc --noEmit` |
| `package.json` | `node --check .` |
| `pyproject.toml` / `setup.py` | `python -m compileall -q .` |

纯文档节点不做推断 —— 改文档的节点没有测试可跑，硬塞一个 build 会因「没有源码」而假失败。

**验证在节点自己的 worktree 里跑。** 在主仓库跑等于验证了一份没有这次改动的代码，通过与否都没有意义。

**闸门失败必须可归因。** 错误信息带命令、退出码、输出尾部（取尾部是因为编译错误的关键行通常在最后）。另外会从常见错误里提炼一句线索：

| 输出特征 | 线索 |
| --- | --- |
| `missing go.sum entry` | 先运行 `go mod tidy` |
| `cannot find module` | 先运行包管理器的 install |
| `permission denied` | 检查文件权限或路径被占用 |
| `no such file or directory` | 产物没生成，或路径写错了 |

**超时必须真的生效。** 这是实现里最容易写错的一处：`exec.CommandContext` 只杀 shell，而 `sh -c "sleep 10"` 会 fork 子进程，子进程继续持有 stdout 管道，于是 `CombinedOutput` 一直等到它自己退出。实测 500ms 超时的 `sleep 10` 会真的等 10 秒。正确做法是让命令跑在独立进程组里，超时时杀整组（Unix 用 `Setpgid` + `kill(-pid)`，Windows 用 `CREATE_NEW_PROCESS_GROUP` + `taskkill /T /F`），并且不等待可能永远不返回的 `Wait`。

**`SkipOnFailure`** 用于「验证有价值但不可靠」的场景：端到端测试依赖网络，抖动不该把一次正确的实现判为失败。只记警告，不改状态。

### 提交与合并（M2.4）

**先说一个容易忽略的前提：agent 写出的文件默认不在分支上。**

`git worktree add -B` 只创建分支，agent 的写入留在工作区里，是未提交改动。没有提交这一步，「合并分支」什么也合不到 —— 而且**不会报错，因为空合并是合法的**。那种静默失败最难查。

所以节点在验证通过后会做一次提交：

| 情况 | 行为 |
| --- | --- |
| 有改动 | `git add -A` + commit，记下 SHA 和分支名 |
| 无改动 | 不提交（不造空提交，否则合并历史全是噪声） |
| 非 git | 跳过 |

提交用 `--no-verify` 跳过 pre-commit 钩子：用户的钩子可能跑 lint 或测试，那会让提交失败，而失败原因和节点的产出混在一起无法区分。验证是闸门的职责，不是提交的。

**只在验证通过后提交。** 验证没过的改动不该进入分支历史，否则合并时会把坏代码一起带进主线。

**整合节点不走 agent。** 合并是机械操作：哪个分支、什么顺序、冲突在哪些文件，git 都能回答。让模型来做既花钱又更不可靠——它可能「觉得」冲突不重要就自己挑了。

| 结局 | 含义 |
| --- | --- |
| `done` | 全部分支合进来 |
| `needs_review` | 遇到冲突，停下等人处理 |
| `failed` | 不是冲突的错误（分支不存在、git 本身坏了） |

**`needs_review` 不是 `failed`。** 代码可能是对的，只是两条改动碰到了同一处。标成 `failed` 会让人以为节点坏了，而实际要做的只是选一边。前端用琥珀色（和 `waiting` 同一个视觉语言），不是红色。

冲突时**不 abort**：abort 会让冲突信息消失，而用户需要看到是哪些文件冲突了。留在中间态，用户可以自己解决，也可以调 `AbortMerge` 退出。

**合并目标是一个独立临时分支**（`anser/<run-id>/merged`），不动用户的当前分支。crew 跑完要不要接受这批改动是用户的决定，直接改 main 等于替他做了这个决定，而且没有回退点。

**`needs_review` 会传播跳过。** 上游的改动还没合进来，下游基于它继续做只会在错误的基线上叠加更多改动。它同时算「已了结」——否则调度循环会一直等它自己变好，而它不会。

**`DependsOn` 用名字，内部一律用 id。** 这是个踩过的坑：`TaskGraph` 建图时会把名字转成 id，但整合节点收集分支时最初直接拿 `DependsOn` 当 id 查，结果一个都查不到，于是判定「没有分支可合」并返回 `done`。日志说合并成功，主仓库却什么都没变——**假成功比报错难查得多**。现在按名字解析，查不到再回退到 id；并且声明了上游却一个分支都没拿到时判 `failed` 而不是静默成功。

### 接受这次运行（M2.5）

前面所有步骤都在隔离的 worktree 里折腾，失败了不影响用户的工作区。**接受这一步会改用户正在用的分支**，所以它的设计原则和别处不同：

> 要么完整成功，要么什么都没变。

做法是先检查所有前置条件，全部满足才动手。任何一个不满足就拒绝并说明原因，而不是「试一下，失败了再说」——中途失败会把用户留在半完成状态里，那比直接拒绝糟得多。

**三个前置条件：**

| 条件 | 为什么 |
| --- | --- |
| 合并分支存在 | 没有就没有可接受的（这次运行可能还没合并） |
| 工作区干净 | 有未提交改动时，合并会把它们和 crew 的改动混在一起，冲突后无法区分 |
| 不在 detached HEAD | 「接到当前分支」在那种状态下没有意义，应该拒绝而不是猜一个目标 |

未跟踪文件不阻止接受：用户新建的草稿和这次合并无关。

**失败会回退。** 记录接受前的提交号，合并失败时 `reset --hard` 回去。用 `reset --hard` 而不是 `merge --abort`，因为 abort 只在冲突时有效，而失败可能是别的原因（比如 hook 拒绝）。

**丢弃只删合并分支**，不动当前分支，所以它总是安全的，不需要任何前置检查。

**重复接受会报错。** 第二次接受会把同一个合并再做一遍，产生空合并提交，而用户会以为又有新改动。

#### 一个比 M2.5 本身更早的 bug

写端到端测试时发现的：**合并阶段就已经动了用户的分支。**

`MergeBranches` 最初用 `git checkout -B` 在**主仓库**里创建目标分支，于是用户的工作区被切到了 `anser/<run-id>/merged`，合并出来的文件直接出现在他的目录里——而那时他还没点接受。

这违背了我在 M2.4 里写下的原则（「直接改 main 等于替他做了决定」），但实现没做到。测试的断言当时也写错了：它断言「合并后主仓库里有 alpha.txt」，等于把错误行为固化成了期望。

修复是把合并也放进独立的 worktree：建临时目录、在里面 checkout + merge、完成后只留分支、删掉目录。用户的工作区一动不动。

**教训**：写「隔离」的时候，光把 agent 关进 worktree 不够，执行器自己的动作（合并、提交、清理）也必须遵守同一条边界。而验证这一点的方法，是断言「用户的工作区没有变化」，不是断言「合并产生了正确结果」——后者在错误实现下也会通过。

### 冲突的 agent 解决（M2.6）

冲突是最常见的「运行停住了」的原因，而多数冲突是机械的（两边改了相邻的行、都加了一个 import）。让人来做是浪费他的时间。

但危险在于：**模型很容易为了让代码通过而删掉一方的实现**。那种删除在 diff 里看起来是正常改动，review 时很难注意到，而功能已经悄悄消失了。

所以核心不是「怎么让 agent 解冲突」，而是**怎么发现它删掉了东西**。三道闸门，任一不过就退回 `needs_review`：

| 闸门 | 检查什么 |
| --- | --- |
| 冲突标记 | 不能残留 `<<<<<<<` / `>>>>>>>` |
| 存活分析 | 两侧的独有内容不能整侧消失 |
| 验证命令 | 解决后必须能编译/通过测试 |

**存活分析是关键。** 在 agent 动手之前先抓下两侧原始内容（`git show :2:` / `:3:`），解决后对比：某一侧「独有的有意义行」如果一行都没留下，就判定它被整侧删掉了。

阈值是「独有内容至少 3 行、且一行都没留下」，不是按比例：少于 3 行时样本太小（两侧各加一个 import，解完留一个可能是正常的），而真正要抓的失败模式是「整侧消失」，那是非零即一的现象。

「有意义」会忽略空行、纯符号行、和短于 6 个字符的行——否则一个删掉整段实现的解决方式，会因为保留了几个花括号而看起来「存活良好」。

**验证放在存活检查之后。** 反过来的话，一个把两侧都删掉的「解决」可能因为「没有语法错误」而通过——空文件是能编译的。

**检查失败时保留 agent 的说明。** 「它打算删掉 betaFeature」和「它删掉了 betaFeature 所以被拒」是两条互补的信息，都要给用户看。

`SetResolveConflicts(false)` 关掉「试一次」。但那个开关只控制试不试，**不控制信不信**——检查永远执行。

### 写集冲突检测

`Writes` 声明节点会改哪些路径，`Conflicts` 判断两个节点是否可能撞车。规则：

| 情况 | 判定 |
| --- | --- |
| 完全相同 | 冲突 |
| 同目录不同文件 | **不冲突**（否则并行度归零） |
| 一个含 glob，另一个落在前缀内 | 冲突 |
| 一个是另一个的父目录 | 冲突 |
| 以通配符开头（`*.go`） | 与任何东西都冲突 |

### 关键约束

**1. 产物路径必须自洽**

`Produces` 的路径既是工作区里的相对路径，也是产物库里的相对路径。源码写 `main.go` 就落在运行目录根部，写 `artifacts/main.go` 就落在 artifacts 下。下游的 `Needs` 用同样的路径找到它。

**2. 缺产物即失败**

节点跑完但没交出声明的文件，状态会被判为 `failed`。否则下游会拿到空输入，然后「成功地」做错事。

失败信息里会带上工作区实际内容，排查时最想知道的就是「它到底写了什么」。

**3. 代码文件必须写成源码**

早期版本只让节点产出 `impl.md`，结果 agent 把整份代码贴进了 markdown，真正的 `.go` 文件反而不存在。`BuildPrompt` 现在会检测 `Produces` 里有没有代码扩展名，有的话额外要求「写成可直接编译的源文件，不要贴进 Markdown」。

**4. 模型不硬编码**

`modelForRole` 默认返回空（用 agent 自己的默认模型）。要分档用 `CrewService.SetModels` 配置。硬编码 `anthropic/claude-opus-4-5` 在没配该 provider 的机器上会直接报错。

### OpenCode 适配器的两个坑

**`--standalone` 是必须的。** 不加它，CLI 会连到后台常驻服务端，而那个服务端有自己的工作目录，agent 会把文件写到那里去。

**`PWD` 环境变量必须设。** 这是最难发现的一个：opencode 判定工作目录用的是环境变量 `PWD`，不是进程的真实 CWD。在 PowerShell 里 `Set-Location` 会同步更新 `$env:PWD`，所以手动测试总是对的；而 Go 的 `exec.Command.Dir` 只改 CWD、不动 `PWD`，于是 agent 把文件写到了 Anser 自己的启动目录。现象是「工具调用成功、输出正常，但文件出现在错误的地方」。

```go
cmd.Dir = spec.Workdir
cmd.Env = append(os.Environ(), "PWD="+spec.Workdir, "OLDPWD="+spec.Workdir)
```

另外要直接调用 `opencode.exe`，不要用 `opencode.cmd` / `.ps1` 包装器 —— 包装器会再起一个 shell，`cmd.Dir` 在那层丢失。

### 测试

```powershell
# 单元测试（不碰网络）
go test .

# 端到端（需要本机装好 opencode 并有可用模型）
# 默认用免费模型 opencode/deepseek-v4.1-flash-free，不花钱
$env:ANSER_E2E='1'; go test -run TestOpenCode -v -timeout 10m .
$env:ANSER_E2E='1'; go test -run TestHandoffContract -v -timeout 15m .
$env:ANSER_E2E='1'; go test -run TestDAGExecution -v -timeout 15m .
$env:ANSER_E2E='1'; go test -run TestDAGSkipOnFailure -v -timeout 10m .
$env:ANSER_E2E='1'; go test -run TestProducesEnforcement -v -timeout 8m .
$env:ANSER_E2E='1'; go test -run TestParallelExecution -v -timeout 20m .
$env:ANSER_E2E='1'; go test -run TestParallelWriteConflict -v -timeout 20m .
$env:ANSER_E2E='1'; go test -run TestVerifyGate -v -timeout 30m .
$env:ANSER_E2E='1'; go test -run TestIntegrator -v -timeout 30m .
$env:ANSER_E2E='1'; go test -run TestAccept -v -timeout 30m .
```

并发相关的检查用 `-race` 跑一遍，能抓到只在并行时出现的共享状态问题：

```powershell
$env:ANSER_E2E='1'; go test -race -run TestParallelExecution -timeout 20m .
```

**免费模型有额度上限。** 额度耗尽时 opencode 会返回 `provider.free-limit`（HTTP 429），错误信息形如「Free usage limit reached」，并给出 `retryAfterMs`。这种情况下端到端测试全部失败，但失败原因是额度而不是代码 —— 不要据此改代码。用下面的命令确认是不是额度问题：

```powershell
& "$env:APPDATA\npm\node_modules\@opencode\cli\bin\opencode.exe" run --standalone `
  --model opencode/deepseek-v4.1-flash-free "say hi"
```

**额度耗尽时换一个模型。** 测试通过 `ANSER_TEST_MODEL` 读模型名，不设就用免费模型：

```powershell
$env:ANSER_E2E='1'
$env:ANSER_TEST_MODEL='magpie/trae-cn/deepseek-v4.1-flash-max'
go test -run TestIntegrator -v -timeout 30m .
```

换模型不会让测试变宽松：断言只看状态流转、产物是否存在、上下文比值，不依赖模型的具体能力。

**opencode 必须能解析到真正的 exe。** `resolveOpenCodeBinary` 会拒绝 `.cmd` / `.ps1` 包装器（它们会再起一层 shell，`cmd.Dir` 在那层丢失）。它从 `LookPath` 找到的包装器所在目录出发，去找同级的 `node_modules/@opencode/cli/bin/opencode.exe`。如果前端依赖被重装成不含 opencode 的版本，这个查找会失败，所有端到端测试报 `exit status 1`。

### 调研记录

`docs/m2-design.md` 记录了 M2 的设计依据，包括 Aider、Conductor、Dagu、Claude Code 的做法和取舍。

### 还没做的

- **持久化**：进程重启后运行状态丢失
- **角色模板**：还没有 `feature` / `bugfix` / `refactor` 这些预置图
- **前端并行度开关**：`SetMaxParallel` 已就绪，设置页还没接
- **前端验证开关**：`Verify` / `NoVerify` 已就绪，设置页还没接
- **失败重试**：节点失败后不自动重试，闸门失败也不会带着错误信息再跑一轮
- **闸门的分层**：现在只有「全过或全不过」。更细的做法是区分 lint / build / test 三级，前一级失败就不跑后面的
- **冲突解决的调优**：现在只有「全信」或「全不信」两道闸门，还没有「让 agent 按冲突报告重试一次」
- **冲突后的重跑**：`needs_review` 之后只能人手动改代码再重跑，没有「让 agent 按冲突报告修一遍」的路径
- **接受前的预览**：现在只有「接受 / 丢弃」两个动作，没有「先看看 diff」的中间步骤

## DevTools

**DevTools 是否可用由构建标签在编译期决定，不是运行时开关。**

Wails 有两个互斥的构建标签文件：

| 构建标签 | 编译进的文件 | DevTools |
| --- | --- | --- |
| `production` | `webview_window_windows_production.go` | 硬编码 `false`，无法打开 |
| `production,devtools` | `webview_window_windows_devtools.go` | 可用 |

所以只设 `DevToolsEnabled: true` 是**没用的**，必须带标签构建：

```powershell
task build DEVTOOLS=true
```

`main.go` 里已绑定 `F12` 和 `Ctrl+Shift+I`（Wails v3 不内置快捷键，需自己加）。

如果 DevTools 窗口打不开，用 CDP 端口兜底：

```powershell
$env:WAILS_DEBUG_PORT = 9333
bin\anser.exe
# 浏览器打开 http://127.0.0.1:9333/json/list 获取调试地址
```

## 窗口外观

窗口是**无边框**的（`Frameless: true`）：系统标题栏连同图标、文字、三个按钮一起被移除，改由前端 `src/TitleBar.tsx` 自绘右上角的三个按钮。

相关设置缺一不可：

| 设置 | 位置 | 作用 |
| --- | --- | --- |
| `Frameless: true` | `WebviewWindowOptions` | 移除系统标题栏 |
| `NonClientRegionSupport: true` | `WindowsWindow` | 让 CSS `app-region: drag` 生效，标题栏可拖动 |
| `Theme: application.Light` | `WindowsWindow` | 浅色标题栏配色 |

自绘按钮通过 `@wailsio/runtime` 的 `Window` 实例控制：

```ts
import { Window } from '@wailsio/runtime'
Window.Minimise()       // 最小化
Window.ToggleMaximise() // 最大化 / 还原
Window.Close()          // 关闭
```

按钮字形取自 Windows 自带的图标字体，与系统原生标题栏一致，而不是手绘 SVG：

| 字体 | 系统 |
| --- | --- |
| `Segoe Fluent Icons` | Windows 11 |
| `Segoe MDL2 Assets` | Windows 10 |

两套字体码位相同，CSS 里按顺序回退即可。用到的字形：

| 按钮 | 码位 | 名称 |
| --- | --- | --- |
| 最小化 | `U+E921` | ChromeMinimize |
| 最大化 | `U+E922` | ChromeMaximize |
| 还原 | `U+E923` | ChromeRestore |
| 关闭 | `U+E8BB` | ChromeClose |

按钮区必须设 `app-region: no-drag`，否则点击会被窗口拖拽吞掉。

`App.tsx` 里 TitleBar 在**每个渲染分支**都会出现（加载中、出错、正常），否则这些状态下窗口既不能拖动也不能关闭。

主题切换：组件默认浅色，靠 `.dark` 类切到深色。要改深色，在 `App.tsx` 的 `useEffect` 里给 `document.documentElement` 加回 `dark` 类，并把 `WindowsWindow.Theme` 改为 `application.Dark`。

## 注意

- `frontend/bindings/` 是生成产物，改 Go 方法签名后重新生成即可，不要手改。
- 模板默认用 npm，本项目已把 `Taskfile.yml` 的 `PACKAGE_MANAGER` 改为 `pnpm`。若改回 npm 会因 `workspace:` 协议报 `EUNSUPPORTEDPROTOCOL`。
- 产品信息（版本号、公司名、标识符）在 `build/config.yml`，改完执行 `task common:update:build-assets` 同步资源。
- `go.mod` 的 module 名仍是 `agent-team`，它决定 bindings 的 import 路径，与显示名无关，不要随意改。
