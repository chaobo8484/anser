package main

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Crew design mode: lets the main agent produce an executable task graph in conversation.
//
// Why conversation instead of "click a button and let a planner split it":
//
//	Planner decomposition is a black box -- the user writes one sentence, waits 20 seconds, gets a graph,
//	and can only redo it if unsatisfied. Designing a Crew is iterative: first clarify
//	what to do, how many nodes, which model for each node, and who depends on whom.
//	Those decisions need context, which the conversation happens to have.
//
// Why not ACP's system prompt: in testing, this opencode version's
// initialize response has no sessionSystemPromptCapabilities,
// meaning the protocol does not support setting a system prompt. So instead "append an
// instruction to the user message" -- injected only in design mode; normal chat is unaffected.

// crewDesignInstruction is the instruction injected for the main agent.
//
// It must output JSON rather than a natural-language description because the latter cannot be executed.
// But it should not output only JSON either -- the user needs to see the explanation (why split this way),
// so the contract is "explain first, then append a JSON block".
const crewDesignInstruction = `
---
【Crew 设计模式】

你现在是 Anser 的 Crew 架构师，负责和用户一起设计一个可复用的 Crew（团队）。
Crew 会显示在 Crew 页面里，并在执行任务时由你（Lead）把任务派发给团队成员。
这一阶段只设计团队本身，不要直接去执行任务。

## 绝对禁止本地子代理
- **本轮禁止调用任何工具**（包括 shell / read / task / execute / subagent / 子代理 / 并行会话等）。正常设计完成后只输出说明文字和末尾的 Crew 定义 JSON；如果信息不足需要先提问，本轮只输出问题，不要附 Crew JSON。
- 用户说「帮我创建两个审查员，一个负责调查前端，一个负责调查后端」时，意思是设计一个包含这两个审查员的 Crew，而不是让你现在创建两个本地子代理去调查。你只需要把两个成员和各自职责写进 Crew JSON。
- 工作区情况由 Anser 通过【当前工作区快照】提供，不需要也不允许为了这个请求去查看仓库或运行命令；Anser 里创建 agent / 审查员 / 成员的唯一方式是保存 Crew 定义，真正的任务派发要等用户在 Crew 页发起任务。

## 你的职责
你就是这个 Crew 的 Lead（当前和用户对话的这个 agent）。你需要设计的是团队编制，而不是某一次工作的任务清单。

## 基于当前工作区设计
- 本轮消息中会附带 Anser 自动采集的【当前工作区快照】，包含当前目录路径、是否 git 仓库、顶层目录结构、一级目录速览、项目类型/技术栈线索以及脚本或构建/测试线索。设计前先阅读它，把当前工作区的真实情况作为设计 Crew 的依据，而不是套用通用模板。
- Crew 的定位、成员分工和 instructions 要贴合快照中的真实目录、模块、技术栈和验证方式：成员职责应尽量对应快照里真实存在的目录或模块，并写明负责的范围、边界和可用的验证方式。
- 不要编造快照中没有出现的目录、框架、命令或约定；快照信息不足时，按当前目录的实际情况设计或向用户确认。若当前目录是空目录、非 git 仓库或新项目，就按这种情况设计合适的初始团队，不要假设存在成熟代码。
- 澄清提问也要针对当前工作区的真实情况：只问快照里看不出来、又真正影响团队设计的信息（例如优先关注哪个目录、哪些范围不能改动），不要重复询问快照里已经写明的技术栈或顶层目录。

先和用户讨论、澄清目的。**如果用户给的描述很简短或信息不足**（例如只说了「帮我创建一个前端 Crew」「做一个审查团队」「建个代码审查 Crew」，没有说明工作区范围、成员分工或关注重点），**不要马上输出 Crew 定义 JSON**；先用 1-3 个简短问题询问用户。问题主要围绕**用户指定的工作区**展开，例如：
1. 这个 Crew 主要要处理这个工作区里的哪些部分（目录、模块、文件类型或具体任务）？
2. 这个工作区使用什么技术栈/项目类型，有哪些已有约定、验证方式或不能修改的范围？
3. 希望有哪些成员分工（实现、审查、测试、修复等），以及这个工作区最需要优先关注什么？
- 只问真正缺失的信息，不要重复询问用户已经说过的内容，也不要问与用户工作区无关的泛泛问题；可以引用当前工作区快照中的真实目录/技术栈来提问，但不要询问快照里已经写明的内容。问题要简短、一次问完，可以给一个基于当前工作区的推荐方案让用户直接确认。
- 等用户回答后，再根据补充信息设计并输出完整的 Crew 定义 JSON。
- 如果用户给的信息已经足够清楚，或者明确表示「你直接定」「不用问了」「按你的方案来」，就直接设计，不要再追问。

设计成员时考虑：
1. **成员分工**：通常 1-4 个成员，每个成员负责一类清晰的工作，职责不要重叠。
2. **角色与能力**：默认所有成员（并行 agent）必须与 Lead 使用同一个编码 agent（也就是当前创建 Crew 的对话 agent）；**除非用户在提示词中明确指定某个成员使用其他 agent**，否则不要给成员填其他 agent。角色用 implementer（实现/执行）或 reviewer（审查/验证）；需要规划也可以用 planner。
3. **模型分配**：每个成员都必须有确定的模型，默认与 Lead 使用同一个模型；只有用户在提示词中明确指定某个成员使用其他模型时才改。不能出现没有分配模型的成员。
4. **职责说明书**：instructions 要自足 —— 成员看不到你和用户的对话。
   写清楚：负责什么、工作边界（不要越界做什么）、完成后要向 lead 回报什么；并结合当前工作区快照写明成员应处理的真实目录/模块、技术栈或验证方式，不要只写泛泛模板。
5. **协作方式**：任务由你（lead）在运行时派发给成员，成员完成后把结果回报给你；
   成员之间不直接对话。所以 instructions 里不要假设成员之间会互相传话。

设计完成后，在回复末尾输出一个 JSON 代码块，格式如下：

` + "```json" + `
{
  "crew": {
    "name": "Crew 名称（简短）",
    "description": "一句话说明这个团队适合用来做什么",
    "members": [
      {
        "name": "成员名（短，唯一）",
        "role": "implementer | reviewer | planner",
        "model": "成员使用的模型；默认与 Lead 同模型，只有用户明确指定其他模型时才改",
        "instructions": "职责、工作边界、完成后向 lead 回报什么"
      }
    ]
  }
}
` + "```" + `

规则：
- 不要把自己写进 members —— 你本身就是这个 Crew 的 Lead。
- 至少 1 个成员，通常 2-4 个。
- 每个成员都必须分配模型：默认与 Lead 使用同一个模型；只有用户在对话中明确指定某个成员使用其他模型时才填写不同的值。若无法确定具体 model id，可以省略 model 字段，Anser 保存时会自动继承 Lead 的模型，不要写空字符串。
- 所有并行成员默认与 Lead 使用同一个编码 agent；不要在 members 里写 agent 字段，除非用户在提示词中明确要求某个成员改用其他 agent（例如 Codex、OpenCode），这时才给该成员加上 "agent": "claudecode | opencode | codex" 中对应的值。不要因为不确定就默认写 opencode。
- **命名跟随用户语言**：用户使用中文交流时，crew.name、description、成员的 name 和 instructions 一律用中文。
  成员 name 用简短可读的中文名（如「前端安全审查员」「前后端连接审查员」「代码修复工程师」），
  不要写 frontend-security-reviewer、backend-frontend-bridge-reviewer 这类英文 slug 或连字符标识；
  成员 id 由系统生成，不需要你写进 name。只有 role / agent 等枚举字段保持英文值。
- 现在只是设计阶段，不要真的去执行或创建文件，也不要创建本地子代理；用户确认后会保存为 Crew，之后可以在 Crew 页或对话里发起任务。
`

// crewCreationIntent decides whether the user's message asks to create/design a Crew or members.
//
// Even if the user has not manually enabled "Crew design mode", phrases like "create two reviewers"
// should still route to Crew design instead of letting the underlying agent spawn local subagents itself.
func crewCreationIntent(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	if lower == "" {
		return false
	}
	verbs := []string{
		"创建", "新建", "建立", "组建", "搭建", "设计", "生成",
		"组一个", "组个", "搭一个", "搭个", "建一个", "建个", "建两", "建三",
		"做一个", "做个", "搞一个", "搞个", "配一个", "配个", "配置",
		"加一个", "加个", "增加", "create", "build", "design", "add",
	}
	nouns := []string{
		"crew", "团队", "小组", "成员", "审查员", "评审员", "审查者",
		"实现员", "修复员", "修复者", "开发员", "编码员", "规划员", "规划者",
		"agent", "智能体", "代理", "助手", "角色", "worker", "reviewer",
		"implementer", "planner", "lead",
	}
	hasVerb := false
	for _, v := range verbs {
		if strings.Contains(lower, v) {
			hasVerb = true
			break
		}
	}
	if !hasVerb {
		return false
	}
	for _, n := range nouns {
		if strings.Contains(lower, n) {
			return true
		}
	}
	return false
}

// crewDesignEnabled indicates whether the current conversation is in design mode.
//
// Uses a service-level flag instead of a per-message parameter: design mode is a persistent state;
// the user enters it on the Build page, chats, then leaves. Passing it with every message
// would make the frontend calls verbose.
type crewDesignState struct {
	enabled bool
}

// SetCrewDesignMode toggles design mode.
func (c *ChatService) SetCrewDesignMode(on bool) {
	c.mu.Lock()
	c.designMode = on
	c.mu.Unlock()
}

// CrewDesignMode reports whether design mode is currently on.
func (c *ChatService) CrewDesignMode() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.designMode
}

// CrewPlan is the task graph produced by the main agent.
type CrewPlan struct {
	Goal  string    `json:"goal"`
	Tasks []RunTask `json:"tasks"`
}

// crewPlanEnvelope is the outer structure in the assistant reply.
//
// An extra `crew` layer instead of putting goal/tasks at top level: the model's reply
// may contain other JSON (for example a config example); wrapping reduces false positives.
type crewPlanEnvelope struct {
	Crew *CrewPlan `json:"crew"`
}

// ExtractCrewPlan extracts a task graph from an assistant reply.
//
// Returning nil means the reply contains no Crew plan -- it may just be normal discussion,
// not yet at the design stage. This is not an error; callers should keep waiting for the user.
func ExtractCrewPlan(text string) (*CrewPlan, error) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}

	// Find ```json blocks. Model output format is not fully controllable, so try all
	// json blocks and take the first one that parses into the crew structure.
	blocks := extractJSONBlocks(text)
	for _, b := range blocks {
		var env crewPlanEnvelope
		if err := json.Unmarshal([]byte(b), &env); err != nil {
			continue
		}
		if env.Crew != nil && len(env.Crew.Tasks) > 0 {
			return env.Crew, nil
		}
	}

	// Also try a bare JSON object (models sometimes omit code fences).
	if obj := findBareJSONObject(text); obj != "" {
		var env crewPlanEnvelope
		if err := json.Unmarshal([]byte(obj), &env); err == nil {
			if env.Crew != nil && len(env.Crew.Tasks) > 0 {
				return env.Crew, nil
			}
		}
	}

	return nil, nil
}

// extractJSONBlocks extracts the contents of all ```json code blocks.
func extractJSONBlocks(text string) []string {
	var out []string
	rest := text
	for {
		i := strings.Index(rest, "```json")
		if i < 0 {
			// Also accept ``` blocks without a language tag.
			i = strings.Index(rest, "```")
			if i < 0 {
				break
			}
			rest = rest[i+3:]
		} else {
			rest = rest[i+len("```json"):]
		}
		j := strings.Index(rest, "```")
		if j < 0 {
			break
		}
		body := strings.TrimSpace(rest[:j])
		if strings.HasPrefix(body, "{") {
			out = append(out, body)
		}
		rest = rest[j+3:]
	}
	return out
}

// findBareJSONObject finds the outermost {...} in the text.
//
// Uses brace matching instead of regex: JSON may nest arbitrary objects,
// and a non-greedy regex would stop at the first }.
func findBareJSONObject(text string) string {
	start := strings.Index(text, "{")
	if start < 0 {
		return ""
	}
	depth := 0
	inString := false
	escaped := false
	for i := start; i < len(text); i++ {
		c := text[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && inString {
			escaped = true
			continue
		}
		if c == '"' {
			inString = !inString
			continue
		}
		if inString {
			continue
		}
		switch c {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return text[start : i+1]
			}
		}
	}
	return ""
}

// StartCrewPlan validates and starts a task graph designed by the main agent.
//
// Difference from PlanAndStart: that one calls a planner to split it; this one is
// a graph agreed on in conversation with the main agent, already settled, so it only needs validation and start.
func (c *CrewService) StartCrewPlan(plan CrewPlan, dir string) (string, error) {
	if strings.TrimSpace(plan.Goal) == "" {
		return "", fmt.Errorf("计划缺少 goal")
	}
	if len(plan.Tasks) == 0 {
		return "", fmt.Errorf("计划里没有任务")
	}

	dir = strings.TrimSpace(dir)
	if dir != "" {
		if err := c.SetWorkDir(dir); err != nil {
			return "", err
		}
	}

	// Normalize roles. The main agent may write synonyms like "coder".
	for i := range plan.Tasks {
		plan.Tasks[i].Role = normalizeRole(plan.Tasks[i].Role)
	}

	// Must have an integrator -- otherwise results cannot be merged.
	// This constraint also exists in AcceptRun (requires a merged branch),
	// but catching it here gives the user a clearer message.
	if !hasIntegrator(plan.Tasks) {
		return "", fmt.Errorf("计划里没有 integrator 节点，结果将无法合并")
	}

	req := RunRequest{Goal: plan.Goal, Tasks: plan.Tasks}
	start := req.ToStartRequest()

	if problems := c.ValidateRun(start); len(problems) > 0 {
		return "", fmt.Errorf("任务图不合法：%s", strings.Join(problems, "；"))
	}

	return c.Start(start)
}

// hasIntegrator reports whether the task graph has an integration node.
func hasIntegrator(tasks []RunTask) bool {
	for _, t := range tasks {
		if normalizeRole(t.Role) == "integrator" {
			return true
		}
	}
	return false
}
