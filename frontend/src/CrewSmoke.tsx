/* A standalone smoke page for the synced components. It is not wired into the
   app; open it to confirm the crew renders in this project before touching
   App.tsx.

   To try it, temporarily point src/main.tsx at this file instead of App. */

import { AgentCrew, type CrewAgent } from './components/ui/agent-crew'

const crew: CrewAgent = {
  id: 'lead',
  name: '主控',
  model: 'Claude Opus',
  icon: 'claudecode',
  status: 'active',
  activity: '分配补丁任务',
  context: 0.29,
  contextLimit: 200_000,
  task: '修复空购物车导致的结算崩溃',
  started: Date.now(),
  tools: [{ name: 'GitHub', active: true }, { name: 'Linear' }],
  children: [
    {
      id: 'coder',
      name: '编码员',
      model: 'Claude Sonnet',
      icon: 'codex',
      status: 'active',
      activity: '正在修改 cart.ts',
      context: 0.72,
      contextLimit: 200_000,
      task: '拦截空购物车',
      started: Date.now(),
      tools: [{ name: 'GitHub' }, { name: 'Figma', active: true }],
    },
    {
      id: 'reviewer',
      name: '审阅员',
      model: 'Claude Sonnet',
      icon: 'cursor',
      status: 'waiting',
      activity: '等待批准',
      context: 0.45,
      contextLimit: 100_000,
      task: '审阅补丁',
      started: Date.now(),
      approval: { summary: '执行数据库迁移 0042_add_index' },
    },
    {
      id: 'deployer',
      name: '部署员',
      model: 'Claude Sonnet',
      icon: 'opencode',
      status: 'failed',
      activity: '构建失败',
      context: 0.93,
      contextLimit: 100_000,
      task: '部署到生产',
      started: Date.now(),
      error: 'npm run build: TS2322 —— 类型 number 无法赋值给类型 Side',
    },
  ],
}

export default function CrewSmoke() {
  return (
    <div className="dark" style={{ padding: 24, background: '#0d1117', minHeight: '100vh' }}>
      <AgentCrew root={crew} locale="zh" />
    </div>
  )
}
