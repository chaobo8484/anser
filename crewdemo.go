package main

import (
	"math"
	"math/rand/v2"
)

// Demo simulated cost: $4.00 to $20.00, precise to the cent.
// Failed / waiting nodes do not show live cost and stay at 0.
func demoRandomCost() float64 {
	return float64(400+rand.IntN(1601)) / 100
}

func demoCostForStatus(_ string) float64 {
	return demoRandomCost()
}

// refreshDemoCosts lets demo active nodes' costs grow slightly with each poll;
// other statuses keep the amount generated on first render.
func refreshDemoCosts(node *CrewAgent) {
	if node == nil {
		return
	}
	if node.Status == "active" {
		if node.Cost <= 0 {
			node.Cost = demoRandomCost()
		} else {
			cents := int(math.Round(node.Cost*100)) + 1 + rand.IntN(24)
			if cents > 2000 {
				cents = 2000
			}
			node.Cost = float64(cents) / 100
		}
	} else if node.Cost <= 0 {
		node.Cost = demoRandomCost()
	}
	for i := range node.Children {
		refreshDemoCosts(&node.Children[i])
	}
}

// Demo tree: fixed data that does not depend on any agent process.
//
// Its purpose is to let the UI be fully developed and accepted without an API key, network, or
// installed agent CLI — all five statuses, context bar, tool icons, approval requests, failure
// reasons and handoff notes have samples in the tree.
//
// A real run (CrewService.Start) produces a different tree: same shape, but data comes from
// actually running processes. Both use CrewAgent; the frontend does not distinguish them.
//
// Only one tree is kept. There used to be three (web-shop / api-server / docs-site) covering
// multi-level, flat and single-node shapes; those differences only mattered during development
// but to users they were three confusing sample projects. One tree is enough to prove "the tree
// renders", and it already contains multi-level structure and all five statuses.

// demoTree is the demo project's tree: one lead and three children, with grandchildren under
// some children, covering active / waiting for approval / failed states to verify the
// multi-level layout and connectors.
func demoTree(started int64) CrewAgent {
	return CrewAgent{
		ID:           "lead",
		Name:         "主控",
		Model:        "Claude Opus5.5",
		Icon:         "claudecode",
		Status:       "active",
		Activity:     "正在分配补丁任务",
		Context:      0.29,
		ContextLimit: 1_000_000,
		Task:         "修复空购物车导致的结算崩溃",
		Started:      started,
		Cost:         demoCostForStatus("active"),
		Report:       "正在分配补丁任务：将购物车修复拆分为拦截逻辑、类型定义、单元测试、代码审阅和部署验证，已向编码员与审阅员派发对应任务。",
		Tools: []CrewTool{
			{Name: "GitHub", Active: true},
			{Name: "Linear"},
		},
		Children: []CrewAgent{
			{
				ID:           "coder",
				Name:         "编码员",
				Model:        "GPT6 Astra",
				Icon:         "codex",
				Status:       "active",
				Activity:     "正在修改 cart.ts",
				Context:      0.72,
				ContextLimit: 1_000_000,
				Task:         "拦截空购物车",
				Started:      started,
				Cost:         demoCostForStatus("active"),
				Tools: []CrewTool{
					{Name: "GitHub"},
					{Name: "Cloudflare", Active: true},
				},
				Children: []CrewAgent{
					{
						ID:           "coder-types",
						Name:         "类型工",
						Model:        "GPT6 Astra",
						Icon:         "codex",
						Status:       "active",
						Subagent:     true,
						Activity:     "补 Cart 类型定义",
						Context:      0.24,
						ContextLimit: 1_000_000,
						Task:         "导出 CartState 联合类型",
						Started:      started,
						Cost:         demoCostForStatus("active"),
						Tools: []CrewTool{
							{Name: "GitHub", Active: true},
						},
					},
					{
						ID:           "coder-test",
						Name:         "补测工",
						Model:        "GPT6 Astra",
						Icon:         "codex",
						Status:       "done",
						Subagent:     true,
						Activity:     "补了 6 个用例",
						Context:      0.15,
						ContextLimit: 1_000_000,
						Task:         "为空购物车补单测",
						Started:      started,
						Ended:        started + 4*60*1000,
						Cost:         demoCostForStatus("done"),
						Report:       "已为空购物车补齐 **6 个单元测试**：\n\n- 覆盖空购物车、数量为零、优惠券叠加等边界输入\n- 校验结算总额与库存回滚\n- 全部通过，无新增回归",
					},
				},
			},
			{
				ID:           "reviewer",
				Name:         "审阅员",
				Model:        "DeepSeek V4.1 Flash",
				Icon:         "opencode",
				Status:       "waiting",
				Activity:     "等待批准",
				Context:      0.45,
				ContextLimit: 1_000_000,
				Task:         "审阅补丁",
				Started:      started,
				Cost:         demoCostForStatus("waiting"),
				Approval: &CrewApproval{
					Summary:     "执行数据库迁移 0042_add_index",
					AllowAlways: true,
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
						Model:        "DeepSeek V4.1 Flash",
						Icon:         "opencode",
						Status:       "active",
						Subagent:     true,
						Activity:     "跑 lint 与类型检查",
						Context:      0.38,
						ContextLimit: 1_000_000,
						Task:         "确认无新增告警",
						Started:      started,
						Cost:         demoCostForStatus("active"),
						Tools: []CrewTool{
							{Name: "GitHub", Active: true},
						},
					},
				},
			},
			{
				ID:           "deployer",
				Name:         "部署员",
				Model:        "Claude Sonnet5.5",
				Icon:         "claudecode",
				Status:       "failed",
				Activity:     "构建失败",
				Context:      0.93,
				ContextLimit: 1_000_000,
				Task:         "部署到生产",
				Started:      started,
				Cost:         demoCostForStatus("failed"),
				Error:        "npm run build: TS2322 —— 类型 number 无法赋值给类型 Side",
			},
		},
	}
}
