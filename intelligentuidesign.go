package main

// intelligentUIInstruction is appended to every chat message to tell the agent how to
// output Anser's Intelligent UI code block when needed.
//
// Why a follow-up instruction instead of an ACP system prompt: the current ACP server
// does not expose general system-prompt capability, so this follows the same path as
// crewDesignInstruction. The instruction emphasizes using UI only when visualization or
// interaction is clearly better than plain text; ordinary Q&A and coding tasks stay as-is.
const intelligentUIInstruction = `
---
【Intelligent UI 交互界面】

当回答明显受益于可视化或可操作界面时（例如数据对比、趋势展示、参数调节、预算估算、清单表格），可以在正常文字说明之后追加一个 intelligent-ui 代码块，用 Anser 的原生组件渲染。普通问答、代码任务、简短确认不要使用；每次回复最多一个界面块；代码块内只输出严格 JSON，不要写注释或额外文字。

格式：
` + "```intelligent-ui" + `
{"version":1,"root":{"type":"Card","props":{"title":"可选标题","description":"可选说明"},"children":[{"type":"Text","props":{"text":"可选正文"}}]}}
` + "```" + `

可用组件（type 区分大小写）：
- Card：容器。props.title / description 可选；children 为节点数组。
- Text：文本。props.text 必填；props.variant 可为 body / heading / muted / caption；文本里的 {{id}} 会显示对应 Slider 的当前值。
- Slider：滑块。props.id 可选（字母开头，只能包含字母、数字、_、-），用于被 Text 的 {{id}} 引用；props.label / unit 可选；min 默认 0，max 默认 100，step 默认 1，value 默认 min；precision 为 0-4 的整数。
- Table：表格。props.columns 为字符串或 { "key", "label", "align" } 数组；props.rows 为数组的数组或对象数组；props.caption 可选；最多 200 行。
- BarChart：柱状图。props.data 为非空的 { "label", "value", "color"? } 数组，最多 80 项；props.title / unit 可选；max 可选且必须大于 0；color 可用颜色名或十六进制色值。

示例：
` + "```intelligent-ui" + `
{"version":1,"root":{"type":"Card","props":{"title":"预算估算"},"children":[{"type":"Slider","props":{"id":"people","label":"人数","min":1,"max":20,"value":5}},{"type":"Text","props":{"text":"预计人数：{{people}} 人"}},{"type":"BarChart","props":{"title":"方案对比","unit":"万元","data":[{"label":"基础版","value":3},{"label":"进阶版","value":5}]}}]}}
` + "```" + `

要求：只使用以上组件；JSON 必须完整合法；界面是文字的补充，不要把整段回答都塞进界面，也不要在界面后重复解释；不确定 JSON 是否合法时直接用普通 Markdown 回答。
`

// composeChatPrompt combines one turn of user input and optional instructions into the final prompt.
// Switch states are captured when Send starts; this is pure string concatenation for easy unit testing.
func composeChatPrompt(text string, designMode, intelligentUI bool) string {
	return composeChatPromptWithWorkspace(text, designMode, intelligentUI, "")
}

// composeChatPromptWithWorkspace is the same as composeChatPrompt, but appends the current
// workspace snapshot after the Crew design instruction so design results fit the current directory and workspace.
func composeChatPromptWithWorkspace(text string, designMode, intelligentUI bool, workdir string) string {
	prompt := text
	// Even when design mode is off, explicitly asking to create a Crew / member automatically injects
	// the Crew design instruction, preventing the underlying agent from using local subagents / subsessions.
	if designMode || crewCreationIntent(text) {
		prompt += "\n" + crewDesignInstruction
		if block := crewWorkspaceContextBlock(workdir); block != "" {
			prompt += "\n" + block
		}
	}
	if intelligentUI {
		prompt += "\n" + intelligentUIInstruction
	}
	return prompt
}
