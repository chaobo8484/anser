package main

// 演示树：不依赖任何 agent 进程的固定数据。
//
// 它的作用是让界面可以在没有 API key、没有网络、没有安装 agent CLI
// 的环境下完整开发与验收 —— 五种状态、上下文条、工具图标、审批请求、
// 失败原因、交接备注，每一样都能在这些树里找到样本。
//
// 真实运行（CrewService.Start）产生的是另一种树：形状相同，
// 但数据来自实际跑着的进程。两者共用 CrewAgent，前端不区分。

// webShopTree 是默认演示项目：一主三子，覆盖运行中 / 待批准 / 失败三种状态。
// 子节点下再挂孙节点，用于验证多层级布局与连线。
func webShopTree(started int64) CrewAgent {
	return CrewAgent{
		ID:           "lead",
		Name:         "主控",
		Model:        "Claude Opus",
		Icon:         "claudecode",
		Status:       "active",
		Activity:     "分配补丁任务",
		Context:      0.29,
		ContextLimit: 200_000,
		Task:         "修复空购物车导致的结算崩溃",
		Started:      started,
		Tools: []CrewTool{
			{Name: "GitHub", Active: true},
			{Name: "Linear"},
		},
		Children: []CrewAgent{
			{
				ID:           "coder",
				Name:         "编码员",
				Model:        "Claude Sonnet",
				Icon:         "codex",
				Status:       "active",
				Activity:     "正在修改 cart.ts",
				Context:      0.72,
				ContextLimit: 200_000,
				Task:         "拦截空购物车",
				Started:      started,
				Tools: []CrewTool{
					{Name: "GitHub"},
					{Name: "Figma", Active: true},
				},
				Children: []CrewAgent{
					{
						ID:           "coder-types",
						Name:         "类型工",
						Model:        "Claude Sonnet",
						Icon:         "codex",
						Status:       "active",
						Activity:     "补 Cart 类型定义",
						Context:      0.24,
						ContextLimit: 100_000,
						Task:         "导出 CartState 联合类型",
						Started:      started,
						Tools: []CrewTool{
							{Name: "GitHub", Active: true},
						},
					},
					{
						ID:           "coder-test",
						Name:         "补测工",
						Model:        "Claude Sonnet",
						Icon:         "cursor",
						Status:       "done",
						Activity:     "补了 6 个用例",
						Context:      0.15,
						ContextLimit: 100_000,
						Task:         "为空购物车补单测",
						Started:      started,
						Ended:        started + 4*60*1000,
						Cost:         0.08,
					},
				},
			},
			{
				ID:           "reviewer",
				Name:         "审阅员",
				Model:        "Claude Sonnet",
				Icon:         "cursor",
				Status:       "waiting",
				Activity:     "等待批准",
				Context:      0.45,
				ContextLimit: 100_000,
				Task:         "审阅补丁",
				Started:      started,
				Approval: &CrewApproval{
					Summary: "执行数据库迁移 0042_add_index",
					Detail: []string{
						"变更文件：migrations/0042_add_index.sql",
						"预计耗时：约 40 秒",
						"影响表：orders",
					},
				},
				Children: []CrewAgent{
					{
						ID:           "reviewer-lint",
						Name:         "检查工",
						Model:        "Claude Sonnet",
						Icon:         "opencode",
						Status:       "active",
						Activity:     "跑 lint 与类型检查",
						Context:      0.38,
						ContextLimit: 100_000,
						Task:         "确认无新增告警",
						Started:      started,
						Tools: []CrewTool{
							{Name: "GitHub", Active: true},
						},
					},
				},
			},
			{
				ID:           "deployer",
				Name:         "部署员",
				Model:        "Claude Sonnet",
				Icon:         "opencode",
				Status:       "failed",
				Activity:     "构建失败",
				Context:      0.93,
				ContextLimit: 100_000,
				Task:         "部署到生产",
				Started:      started,
				Error:        "npm run build: TS2322 —— 类型 number 无法赋值给类型 Side",
			},
		},
	}
}

// apiServerTree 演示一个更扁平的 crew：主控带两个子代理，没有失败项。
// 用它验证切换器在「没有红色」时的样子。
func apiServerTree(started int64) CrewAgent {
	return CrewAgent{
		ID:           "api-lead",
		Name:         "API 主控",
		Model:        "Claude Opus",
		Icon:         "claudecode",
		Status:       "active",
		Activity:     "设计鉴权中间件",
		Context:      0.41,
		ContextLimit: 200_000,
		Task:         "为订单服务加上 JWT 鉴权",
		Started:      started,
		Tools: []CrewTool{
			{Name: "GitHub", Active: true},
		},
		Children: []CrewAgent{
			{
				ID:           "schema",
				Name:         "建模员",
				Model:        "Claude Sonnet",
				Icon:         "codex",
				Status:       "active",
				Activity:     "正在写 token 表结构",
				Context:      0.33,
				ContextLimit: 200_000,
				Task:         "设计 token 持久化",
				Started:      started,
				Tools: []CrewTool{
					{Name: "PostgreSQL", Active: true},
				},
			},
			{
				ID:           "tester",
				Name:         "测试员",
				Model:        "Claude Sonnet",
				Icon:         "cursor",
				Status:       "waiting",
				Activity:     "等待批准",
				Context:      0.18,
				ContextLimit: 100_000,
				Task:         "补充鉴权单测",
				Started:      started,
				Approval: &CrewApproval{
					Summary: "新增 12 个测试文件",
					Detail: []string{
						"目录：internal/auth/testdata",
						"预计耗时：约 2 分钟",
					},
				},
			},
		},
	}
}

// docsSiteTree 演示一个单代理的 crew：没有子节点，用来验证树的边界情况。
func docsSiteTree(started int64) CrewAgent {
	return CrewAgent{
		ID:           "docs-lead",
		Name:         "文档主控",
		Model:        "Claude Sonnet",
		Icon:         "claudecode",
		Status:       "done",
		Activity:     "已生成 API 参考",
		Context:      0.12,
		ContextLimit: 200_000,
		Task:         "重写 v3 迁移指南",
		Started:      started,
		Ended:        started + 9*60*1000,
		Cost:         0.42,
		Tools: []CrewTool{
			{Name: "GitHub"},
		},
	}
}

// Steer 处理前端对某个 agent 的操作（暂停、停止、批准等）。
//
// 真实运行里的暂停 / 停止要作用到具体进程上，现在只做状态回执；
// 停止整个运行请用 Stop。
func (c *CrewService) Steer(agentID string, action string, message string) string {
	c.mu.Lock()
	defer c.mu.Unlock()

	switch action {
	case "pause", "stop", "resume", "approve", "decline", "retry", "message":
		if message != "" {
			return "已对 " + agentID + " 执行 " + action + "：" + message
		}
		return "已对 " + agentID + " 执行 " + action
	default:
		return "未知操作：" + action
	}
}
