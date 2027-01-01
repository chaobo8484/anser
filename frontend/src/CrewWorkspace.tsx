import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import {
  AssistantRuntimeProvider,
  useAuiState,
  useExternalStoreRuntime,
  type AppendMessage,
  type ThreadMessageLike,
} from '@assistant-ui/react'
import {
  ChevronLeft,
  ChevronRight,
  FileSearchIcon,
  GlobeIcon,
  Hammer,
  PenLineIcon,
  SearchIcon,
  TerminalIcon,
  WrenchIcon,
  Zap,
  type LucideIcon,
} from 'lucide-react'
import { Events } from '@wailsio/runtime'
import { ArcButton } from './components/arc/button/button'
import { ArcTooltip, ArcTooltipProvider } from './components/arc/tooltip/tooltip'
import { AgentHandoff } from './components/assistant-ui/elements/agent-handoff'
import { AssistantSidebar } from './components/assistant-ui/elements/assistant-sidebar.aui'
import { AssistantMessage } from './components/assistant-ui/elements/thread.aui'
import {
  CollapsibleRoot as Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from './components/assistant-ui/elements/collapsible-root'
import { collapsePanel } from './components/assistant-ui/elements/surfaces'
import type { TimelineStep } from './components/assistant-ui/elements/tool-timeline'
import { parseToolDiff } from './chat-tool-diff'
import { CrewBoardPanel } from './components/ui/crew-board-panel'
import { AGENT_ICONS, AgentIcon, type AgentIconName } from './components/ui/agent-icon'
import type { CrewAgent, CrewHandoff, CrewTimelineStep } from './components/ui/agent-crew'
import type { CrewLocale } from './components/ui/crew-copy'
import type { ChatHistoryMessage, CrewRunRecord, ModelOption } from '../bindings/anser/models'
import { ChatService } from '../bindings/anser'
import { BuildPickers, AgentMenuPicker, type AgentPickerOption } from './build-pickers'
import {
  ModelPicker,
  type ModelOverviewEntry,
} from './ModelPicker'
import { loadAgentModels } from './build-selection'
import { Avatar } from './components/ui/avatar'
import { ModelIcon, agentBrand, brandOf, modelShortName } from './components/ui/model-icon'
import { historyToInitialMessages } from './chat-history'

/**
 * Left/right split of the Crew page: the Crew tree on the left, an assistant-sidebar Thread on the right.
 *
 * The right column shows the "reply / handoff" content from a Crew run:
 *   - member reports and the lead's final summary (from the run tree snapshot's report)
 *   - handoff events between the lead and members (from real-time anser:crew:handoff events),
 *     rendered with the assistant-ui AgentHandoff component
 *   - the bottom Composer can send follow-up instructions to the lead while running (Steer message)
 * The right panel can be hidden via a button in the parent layer.
 */

/** Maps an id to the corresponding Crew node (finds lead / members / nested nodes). */
function crewAgentMap(root: CrewAgent): Map<string, CrewAgent> {
  const map = new Map<string, CrewAgent>()
  const walk = (a: CrewAgent) => {
    map.set(a.id, a)
    a.children?.forEach(walk)
  }
  walk(root)
  return map
}

/** All agents in the current run tree, so handoff messages in the thread can read the latest tool timeline. */
const CrewAgentsContext = createContext<ReadonlyMap<string, CrewAgent>>(new Map())

const CREW_TIMELINE_ICONS: Record<string, LucideIcon> = {
  read: FileSearchIcon,
  write: PenLineIcon,
  edit: PenLineIcon,
  patch: PenLineIcon,
  apply_patch: PenLineIcon,
  multiedit: PenLineIcon,
  shell: TerminalIcon,
  bash: TerminalIcon,
  execute: TerminalIcon,
  grep: SearchIcon,
  search: SearchIcon,
  glob: FileSearchIcon,
  webfetch: GlobeIcon,
  fetch: GlobeIcon,
  websearch: GlobeIcon,
  read_file: FileSearchIcon,
  write_file: PenLineIcon,
  edit_file: PenLineIcon,
  multi_edit: PenLineIcon,
  exec_command: TerminalIcon,
  write_stdin: TerminalIcon,
}

const CREW_TOOL_VERBS: Record<string, string> = {
  read: '读取',
  write: '写入',
  edit: '修改',
  patch: '修改',
  apply_patch: '修改',
  multiedit: '修改',
  shell: '执行',
  bash: '执行',
  execute: '执行',
  grep: '搜索',
  search: '搜索',
  glob: '查找',
  webfetch: '抓取',
  fetch: '抓取',
  websearch: '搜索',
  read_file: '读取',
  write_file: '写入',
  edit_file: '修改',
  multi_edit: '修改',
  exec_command: '执行',
  write_stdin: '执行',
}

function splitTimelineActivity(
  activity: string,
  tool: string,
): { verb: string; chip?: string } {
  const text = activity.trim()
  const special = /^(委派子代理|子代理已完成|子代理失败)[：:]\s*(.+)$/.exec(text)
  if (special) return { verb: special[1], chip: special[2].trim() }
  const match = /^(\S+)(?:\s+([\s\S]+))?$/.exec(text)
  if (!match) return { verb: tool || '工具' }
  return { verb: match[1], chip: match[2]?.trim() }
}

function crewTimelineStepToStep(step: CrewTimelineStep): TimelineStep {
  const tool = (step.tool ?? '').trim()
  const toolLower = tool.toLowerCase()
  const icon = CREW_TIMELINE_ICONS[toolLower] ?? WrenchIcon
  const activity = step.activity.trim()
  const parsed = splitTimelineActivity(activity, tool)
  const detail = (step.detail ?? '').trim()
  const knownVerb = CREW_TOOL_VERBS[toolLower]
  const verb = knownVerb || parsed.verb
  const chipSource = knownVerb
    ? detail || parsed.chip || tool || activity
    : parsed.chip || detail || tool || activity
  const chip = chipSource || undefined
  const body =
    !chipSource
      ? undefined
      : detail && detail !== chipSource
        ? detail
        : parsed.chip && parsed.chip.length > 48
          ? parsed.chip
          : activity.length > 48
            ? activity
            : undefined
  const isShellTool =
    toolLower === 'shell' ||
    toolLower === 'bash' ||
    toolLower === 'execute' ||
    verb === '执行'
  const command = isShellTool
    ? (detail || parsed.chip || activity).trim()
    : undefined
  const diff = parseToolDiff((step as { diff?: unknown }).diff)
  return {
    id: step.id,
    verb,
    chip,
    command: command || undefined,
    output: command && step.output ? step.output : undefined,
    running: !step.done,
    diff: diff
      ? {
          file: diff.file || chip || '',
          additions: diff.additions,
          deletions: diff.deletions,
          lines: diff.lines,
        }
      : undefined,
    failed: Boolean(step.done) && step.ok === false,
    icon,
    body,
  }
}

function asAgentIcon(value: unknown): AgentIconName | null {
  return typeof value === 'string' &&
    (AGENT_ICONS as readonly string[]).includes(value)
    ? (value as AgentIconName)
    : null
}

/** Signature summarizing returned agent content (member reports + lead summary), used to detect new content. */
function reportSignature(node: CrewAgent): string {
  const parts: string[] = []
  const walk = (n: CrewAgent) => {
    const report = (n.report ?? '').trim()
    if (report) parts.push(`${n.id}:${report}`)
    n.children?.forEach(walk)
  }
  walk(node)
  return parts.join('\u0000')
}

/** Converts a backend handoff event label into the AgentHandoff reason text. */
function handoffReason(label: string, locale: CrewLocale): string {
  const value = label.trim()
  if (!value) return locale === 'zh' ? '交接工作' : 'Handing off work'
  if (value === '回报' || value.toLowerCase() === 'report') {
    return locale === 'zh' ? '回报工作进展' : 'Reporting back on progress'
  }
  return value
}

type HandoffEntry = {
  kind: 'handoff'
  time: number
  order: number
  from: string
  to: string
  fromId: string
  toId: string
  fromIcon?: string
  toIcon?: string
  reason: string
}

type MessageEntry = {
  kind: 'message'
  time: number
  order: number
  message: ThreadMessageLike
}

type Entry = HandoffEntry | MessageEntry

let localMessageSeq = 0

function isTerminalStatus(status: string): boolean {
  return status === 'done' || status === 'failed' || status === 'stopped'
}

/** Demo has no real run record, so a fixed set of handoff events lets the right panel use the real message rendering. */
function demoHandoffsFor(root: CrewAgent): CrewHandoff[] {
  const base = root.started ?? Date.now()
  return [
    {
      id: 'demo-handoff-1',
      from: 'lead',
      to: 'coder',
      label: '拦截空购物车并补齐 CartState 类型定义',
      time: base + 45_000,
    },
    {
      id: 'demo-handoff-2',
      from: 'lead',
      to: 'reviewer',
      label: '审阅补丁并确认数据库迁移',
      time: base + 90_000,
    },
    {
      id: 'demo-handoff-3',
      from: 'coder-test',
      to: 'lead',
      label: '回报：6 个空购物车用例全部通过',
      time: base + 4 * 60_000 + 10_000,
    },
    {
      id: 'demo-handoff-4',
      from: 'lead',
      to: 'deployer',
      label: '部署到预发环境',
      time: base + 5 * 60_000,
    },
  ]
}

function buildCrewMessages(
  root: CrewAgent,
  handoffs: readonly CrewHandoff[],
  locale: CrewLocale,
): ThreadMessageLike[] {
  const agents = crewAgentMap(root)
  const members = (root.children ?? [])
    .filter((m) => (m.report ?? '').trim() !== '')
    .sort((a, b) => (a.ended ?? a.started ?? 0) - (b.ended ?? b.started ?? 0))
  const summary = (root.report ?? '').trim()
  if (members.length === 0 && !summary && handoffs.length === 0) return []

  const messages: ThreadMessageLike[] = []
  const entries: Entry[] = []
  let order = 0

  for (const h of handoffs) {
    const fromAgent = agents.get(h.from)
    const toAgent = agents.get(h.to)
    const from = fromAgent?.name ?? h.from
    const to = toAgent?.name ?? h.to
    entries.push({
      kind: 'handoff',
      time: h.time ?? 0,
      order: order++,
      from,
      to,
      fromId: h.from,
      toId: h.to,
      fromIcon: fromAgent?.icon,
      toIcon: toAgent?.icon,
      reason: handoffReason(h.label ?? '', locale),
    })
  }

  for (const m of members) {
    entries.push({
      kind: 'message',
      time: m.ended ?? m.started ?? 0,
      order: order++,
      message: {
        id: `${m.id}:report`,
        role: 'assistant',
        content: [{ type: 'text', text: (m.report ?? '').trim() }],
        ...(m.ended ? { createdAt: new Date(m.ended) } : {}),
        metadata: {
          custom: {
            kind: 'member-report',
            sourceId: m.id,
            sourceAgent: m.name,
            sourceIcon: m.icon ?? '',
            sourceModel: m.model ?? '',
            sourceTime: m.ended ?? 0,
          },
        },
      },
    })
  }

  if (summary) {
    entries.push({
      kind: 'message',
      time: root.ended ?? Number.MAX_SAFE_INTEGER,
      order: order++,
      message: {
        id: `${root.id}:summary`,
        role: 'assistant',
        content: [{ type: 'text', text: summary }],
        ...(root.ended ? { createdAt: new Date(root.ended) } : {}),
        metadata: {
          custom: {
            sourceAgent: root.name,
            sourceModel: root.model ?? '',
            sourceTime: root.ended ?? 0,
          },
        },
      },
    })
  }

  entries.sort((a, b) => a.time - b.time || a.order - b.order)
  entries.forEach((entry, index) => {
    if (entry.kind === 'message') {
      messages.push(entry.message)
      return
    }
    // The next event after a handoff (a report or the next handoff) marks it as settled;
    // at run end the last handoff also settles, so the arrow doesn't stay stuck in the blue in-flight state.
    const settled =
      index < entries.length - 1 || isTerminalStatus(root.status ?? '')
    const text = `${entry.from} → ${entry.to}：${entry.reason}`
    messages.push({
      id: `handoff:${entry.time}:${entry.order}:${entry.from}:${entry.to}`,
      role: 'assistant',
      content: [{ type: 'text', text }],
      ...(entry.time ? { createdAt: new Date(entry.time) } : {}),
      metadata: {
        custom: {
          kind: 'handoff',
          from: entry.from,
          to: entry.to,
          fromId: entry.fromId,
          toId: entry.toId,
          fromIcon: entry.fromIcon ?? '',
          toIcon: entry.toIcon ?? '',
          reason: entry.reason,
          settled,
        },
      },
    })
  })
  return messages
}

/**
 * Rebuild the messages array only when "reply / handoff content" changes.
 *
 * During a run every status push produces a new root object (progress, tools, elapsed time all change),
 * but report text and handoff events mostly don't; rebuilding messages without comparing content makes
 * Thread needlessly re-sync and interrupts scroll position.
 */
function crewMessageKey(
  root: CrewAgent,
  handoffs: readonly CrewHandoff[],
  locale: CrewLocale,
): string {
  const parts: string[] = [
    locale,
    root.id,
    root.status ?? '',
    root.task ?? '',
    root.report ?? '',
    String(root.ended ?? 0),
  ]
  for (const c of root.children ?? []) {
    parts.push(
      [
        c.id,
        c.name,
        c.model ?? '',
        c.report ?? '',
        String(c.started ?? 0),
        String(c.ended ?? 0),
      ].join('\u0001'),
    )
  }
  for (const h of handoffs) {
    parts.push(
      [h.id, h.from, h.to, h.label ?? '', String(h.time ?? 0)].join('\u0001'),
    )
  }
  return parts.join('\u0002')
}

/** Renders handoff events with the assistant-ui AgentHandoff component. */
function CrewHandoffMessage() {
  const from = useAuiState((s) => {
    const value = s.message.metadata.custom.from
    return typeof value === 'string' ? value : ''
  })
  const to = useAuiState((s) => {
    const value = s.message.metadata.custom.to
    return typeof value === 'string' ? value : ''
  })
  const reason = useAuiState((s) => {
    const value = s.message.metadata.custom.reason
    return typeof value === 'string' ? value : ''
  })
  const fromIcon = useAuiState((s) => {
    const value = s.message.metadata.custom.fromIcon
    return typeof value === 'string' ? value : ''
  })
  const toIcon = useAuiState((s) => {
    const value = s.message.metadata.custom.toIcon
    return typeof value === 'string' ? value : ''
  })
  const fromId = useAuiState((s) => {
    const value = s.message.metadata.custom.fromId
    return typeof value === 'string' ? value : ''
  })
  const settled = useAuiState((s) => s.message.metadata.custom.settled === true)
  const agents = useContext(CrewAgentsContext)
  const sender = fromId ? agents.get(fromId) : undefined
  const senderTimeline = sender?.timeline
  const steps = useMemo(
    () => (senderTimeline ?? []).map(crewTimelineStepToStep),
    [senderTimeline],
  )
  const hasTools = (senderTimeline?.length ?? 0) > 0
  const fromIconName = asAgentIcon(fromIcon)
  const toIconName = asAgentIcon(toIcon)
  return (
    <AgentHandoff
      from={from}
      to={to}
      fromIcon={
        fromIconName ? <AgentIcon name={fromIconName} size={12} /> : undefined
      }
      toIcon={
        toIconName ? <AgentIcon name={toIconName} size={12} /> : undefined
      }
      reason={reason}
      carried={[]}
      settled={settled}
      steps={steps}
      streaming={!settled && sender?.status === 'active'}
      timelineLabel={
        hasTools
          ? `执行过程 · ${steps.length} 个步骤`
          : '交接信息'
      }
      className="crew-agent-handoff"
    />
  )
}

function CrewMemberReportMessage() {
  const [open, setOpen] = useState(false)
  const sourceAgent = useAuiState((s) => {
    const value = s.message.metadata.custom.sourceAgent
    return typeof value === 'string' ? value : ''
  })
  const sourceId = useAuiState((s) => {
    const value = s.message.metadata.custom.sourceId
    return typeof value === 'string' ? value : ''
  })
  const sourceIcon = useAuiState((s) => {
    const value = s.message.metadata.custom.sourceIcon
    return typeof value === 'string' ? value : ''
  })
  const agents = useContext(CrewAgentsContext)
  const agent = sourceId ? agents.get(sourceId) : undefined
  const icon = agent ? (
    crewPickerIcon(agent)
  ) : asAgentIcon(sourceIcon) ? (
    <AgentIcon name={asAgentIcon(sourceIcon)!} size={12} />
  ) : (
    <Avatar kind="agent" seed={sourceId || sourceAgent || 'member'} name={sourceAgent || '成员'} size={14} />
  )
  return (
    <Collapsible
      open={open}
      onOpenChange={setOpen}
      data-slot="crew-member-report"
      className="flex w-full flex-col items-start gap-2"
    >
      <CollapsibleTrigger className="flex cursor-pointer items-center gap-1.5 rounded-full bg-foreground/[0.04] px-2.5 py-1 text-xs text-foreground/80 transition-colors duration-500 hover:bg-foreground/[0.07] forced-colors:border dark:bg-foreground/[0.06]">
        {icon}
        <span>{sourceAgent || '成员回报'}</span>
        <ChevronRight
          className={`size-3 opacity-60 transition-transform duration-200 ${open ? 'rotate-90' : ''}`}
          aria-hidden="true"
        />
      </CollapsibleTrigger>
      <CollapsibleContent className={`${collapsePanel} w-full outline-none`}>
        <AssistantMessage />
      </CollapsibleContent>
    </Collapsible>
  )
}

function CrewAssistantMessage() {
  const kind = useAuiState((s) => s.message.metadata.custom.kind)
  if (kind === 'handoff') return <CrewHandoffMessage />
  if (kind === 'member-report') return <CrewMemberReportMessage />
  return <AssistantMessage />
}

/* Buttons to the right of the input: build mode shows agent / model pickers, run mode shows the
   Crew agent picker (message the lead or a specific member); both modes share the same flex container. */
const CrewModeContext = createContext<{
  mode: 'build' | 'run'
  toggleMode: () => void
  zh: boolean
  runAgents: readonly AgentPickerOption[]
  runAgentId: string
  onRunAgentChange: (id: string) => void
  runModel: { label: string; icon?: ReactNode; value: string; agent: string }
  onRunModelChange: (model: string) => void
  runOverview: readonly ModelOverviewEntry[]
}>({
  mode: 'run',
  toggleMode: () => {},
  zh: true,
  runAgents: [],
  runAgentId: '',
  onRunAgentChange: () => {},
  runModel: { label: '', value: '', agent: '' },
  onRunModelChange: () => {},
  runOverview: [],
})

/* Mode toggle button: a single button showing the current mode; click to switch to the other.
   Anchored on the left of the Composer action row (.aui-composer-leading): the position is the
   same in both modes and doesn't shift as the right-side agent / model pickers appear or collapse. */
function CrewModeButton() {
  const { mode, toggleMode, zh } = useContext(CrewModeContext)
  const label =
    mode === 'build' ? (zh ? '构建' : 'Build') : zh ? '运行' : 'Run'
  const hint = zh
    ? mode === 'build'
      ? '点击切换到运行模式'
      : '点击切换到构建模式'
    : mode === 'build'
      ? 'Click to switch to Run'
      : 'Click to switch to Build'
  return (
    <ArcTooltipProvider>
      <ArcTooltip content={hint}>
        <ArcButton
          className={`crew-sidebar__mode-btn crew-sidebar__mode-btn--${mode}`}
          aria-label={
            zh
              ? mode === 'build'
                ? '当前构建模式，点击切换到运行'
                : '当前运行模式，点击切换到构建'
              : mode === 'build'
                ? 'Build mode, click to switch to Run'
                : 'Run mode, click to switch to Build'
          }
          onClick={toggleMode}
        >
          {mode === 'build' ? (
            <Hammer
              className="crew-sidebar__mode-icon"
              size={13}
              strokeWidth={1.9}
              aria-hidden="true"
            />
          ) : (
            <Zap
              className="crew-sidebar__mode-icon"
              size={13}
              strokeWidth={1.9}
              aria-hidden="true"
            />
          )}
          <span>{label}</span>
        </ArcButton>
      </ArcTooltip>
    </ArcTooltipProvider>
  )
}

/* Run-mode agent picker: lists the current Crew's lead and members; whichever is chosen receives the message.
   Icons follow the same set as the cards (custom logo → agent brand icon → generated avatar). */
function crewPickerIcon(agent: CrewAgent): ReactNode {
  if (agent.logo) return agent.logo
  const name = asAgentIcon(agent.icon)
  if (name) return <AgentIcon name={name} size={14} />
  return <Avatar kind="agent" seed={agent.id} name={agent.name} size={14} />
}

function CrewRunAgentPicker() {
  const { zh, runAgents, runAgentId, onRunAgentChange } =
    useContext(CrewModeContext)
  return (
    <AgentMenuPicker
      options={runAgents}
      value={runAgentId}
      onChange={onRunAgentChange}
      compact
      ariaLabel={zh ? '选择消息接收的 agent' : 'Choose message recipient'}
      triggerLabel={zh ? '选择 agent' : 'Agent'}
      menuLabel={zh ? 'Crew 中的 agent' : 'Agents in this crew'}
      emptyLabel={zh ? '没有可选的 agent' : 'No agents'}
    />
  )
}

/* Current model of the selected Crew agent: the name prefers the backend-resolved display name,
   falling back to the last segment of the model id; the icon shares its source with the Crew card's model mark. */
function crewModelView(
  agent: CrewAgent,
  zh: boolean,
): { label: string; icon?: ReactNode } {
  const model = (agent.model ?? '').trim()
  const label =
    (agent.modelLabel ?? '').trim() ||
    modelShortName(model) ||
    model ||
    (zh ? '默认模型' : 'Default')
  if (agent.modelLogo) return { label, icon: agent.modelLogo }
  const brand =
    brandOf(model) ??
    brandOf(label) ??
    (model.toLowerCase() === 'default' || !model
      ? agentBrand(agent.icon)
      : null)
  if (brand) return { label, icon: <ModelIcon brand={brand} size={14} /> }
  return {
    label,
    icon: (
      <span className="text-[11px] leading-none font-medium" aria-hidden="true">
        {label.slice(0, 1).toUpperCase()}
      </span>
    ),
  }
}

/* The icon on a Crew node is the agent identity; the model catalog is still queried by the underlying agent. */
function crewAgentIdOf(agent: CrewAgent): string {
  const icon = (agent.icon ?? '').trim().toLowerCase()
  if (icon === 'claudecode' || icon === 'claude') return 'claudecode'
  if (icon === 'codex') return 'codex'
  return 'opencode'
}

/* Model picker on the right in run mode: switches the model of the currently selected Crew agent. */
function CrewRunModelPicker() {
  const {
    zh,
    runModel,
    onRunModelChange,
    runOverview,
    runAgentId,
    onRunAgentChange,
  } = useContext(CrewModeContext)
  const agentId = runModel.agent
  const [models, setModels] = useState<ModelOption[]>([])
  const [loading, setLoading] = useState(false)

  useEffect(() => {
    if (!agentId) {
      setModels([])
      setLoading(false)
      return
    }
    let alive = true
    setModels([])
    setLoading(true)
    void loadAgentModels(agentId).then((list) => {
      if (!alive) return
      setModels(list)
      setLoading(false)
    })
    return () => {
      alive = false
    }
  }, [agentId])

  if (!runModel.label && !agentId) return null
  return (
    <ModelPicker
      agent={agentId}
      models={models}
      value={runModel.value}
      onChange={onRunModelChange}
      loading={loading}
      compact
      fallbackLabel={runModel.label || (zh ? '选择模型' : 'Model')}
      fallbackIcon={runModel.icon}
      overview={runOverview}
      overviewSelectedId={runAgentId}
      onOverviewSelect={onRunAgentChange}
    />
  )
}

/* Buttons to the right of the input: both modes keep this flex container;
   build mode holds the agent / model pickers, run mode holds the Crew agent picker,
   followed on the right by the currently selected agent's model.
   Default is icon-only (name in tooltip, full name in the menu), so the button group's
   width stays constant when the panel width changes and nothing shifts. */
function CrewComposerExtra() {
  const { mode } = useContext(CrewModeContext)
  return (
    <div className="flex items-center">
      {mode === 'build' ? (
        <BuildPickers compact />
      ) : (
        <div className="flex items-center gap-1.5">
          <CrewRunAgentPicker />
          <CrewRunModelPicker />
        </div>
      )}
    </div>
  )
}

const CREW_THREAD_COMPONENTS = {
  AssistantMessage: CrewAssistantMessage,
  ComposerExtra: CrewComposerExtra,
}

const RUN_STATUS_TEXT: Record<string, { zh: string; en: string }> = {
  active: { zh: '运行中', en: 'Working' },
  pending: { zh: '排队中', en: 'Queued' },
  waiting: { zh: '待你处理', en: 'Needs you' },
  paused: { zh: '已暂停', en: 'Paused' },
  done: { zh: '已完成', en: 'Done' },
  failed: { zh: '失败', en: 'Failed' },
  stopped: { zh: '已停止', en: 'Stopped' },
  skipped: { zh: '已跳过', en: 'Skipped' },
  needs_review: { zh: '待解冲突', en: 'Needs review' },
  idle: { zh: '待命', en: 'Idle' },
}

function runStatusText(status: string | undefined, zh: boolean): string {
  const key = (status ?? '').trim()
  const text = RUN_STATUS_TEXT[key]
  return text ? (zh ? text.zh : text.en) : key || (zh ? '未知状态' : 'Unknown')
}

export default function CrewWorkspace({
  root,
  locale,
  handoffs = [],
  runs = [],
  activeRunID = '',
  visible = true,
  runActive = false,
  demo = false,
  focusReport = null,
  onSendMessage,
  onRunModelChange,
  buildConversationID = '',
  buildConversationLoading = false,
  onToggleSidebar,
  children,
}: {
  root: CrewAgent
  locale: CrewLocale
  /** Currently selected Crew name, shown in the right panel's title bar. */
  title: string
  /** Real-time handoff events between the lead and members. */
  handoffs?: readonly CrewHandoff[]
  /** All run records of this Crew (including on-disk history), shown in the right sidebar header area. */
  runs?: readonly CrewRunRecord[]
  /** Id of the run currently being viewed. */
  activeRunID?: string
  /** Switches to that run's results after selecting a run record. */
  onSelectRun?: (runID: string) => void | Promise<void>
  /** Whether the right panel is visible; when hidden the left column fills the page. */
  visible?: boolean
  /** Whether the current Crew is in a running state that accepts messages. */
  runActive?: boolean
  /** Whether this is the built-in Demo: shows sample content on the right when there are no messages yet. */
  demo?: boolean
  /** After clicking a report block in the panel, opens the right sidebar and focuses the corresponding message. */
  focusReport?: { messageId: string; nonce: number } | null
  /** Sends a follow-up instruction from the sidebar Composer to the given agent (lead by default). */
  onSendMessage?: (text: string, agentId: string) => Promise<void> | void
  /** Switches the model of the currently selected Crew agent. */
  onRunModelChange?: (agentId: string, model: string) => Promise<void> | void
  /** Build conversation id that designed this Crew; build mode shows that conversation's history. */
  buildConversationID?: string
  /** Currently recovering the build conversation associated with an old Crew. */
  buildConversationLoading?: boolean
  /** Toggles the right panel shown / hidden. */
  onToggleSidebar?: () => void
  children: ReactNode
}) {
  const [mode, setMode] = useState<'build' | 'run'>('run')
  const isBuildMode = mode === 'build'
  const zh = locale === 'zh'

  /* Build mode shows the Build conversation content for this Crew instead of stitching a summary. */
  const buildConversation = (buildConversationID ?? '').trim()
  const [buildMessages, setBuildMessages] = useState<ThreadMessageLike[]>([])
  const [buildLoadedID, setBuildLoadedID] = useState('')
  const [buildSending, setBuildSending] = useState(false)
  const buildSendCleanupRef = useRef<(() => void) | null>(null)
  const newBuildConversationRef = useRef('')
  const buildPending =
    (isBuildMode && buildConversationLoading && !buildConversation) ||
    (isBuildMode && Boolean(buildConversation) && buildLoadedID !== buildConversation)

  useEffect(
    () => () => {
      buildSendCleanupRef.current?.()
      buildSendCleanupRef.current = null
    },
    [],
  )

  const sendBuildMessage = useCallback(
    async (text: string) => {
      if (buildSending) return
      const conversationID =
        buildConversation ||
        (newBuildConversationRef.current ||= `conv-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`)
      const chatID = `crew-build-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 8)}`
      const now = Date.now()
      const userMsg: ThreadMessageLike = {
        id: `${chatID}:user`,
        role: 'user',
        content: [{ type: 'text', text }],
        createdAt: new Date(now),
      }
      const assistantID = `${chatID}:assistant`
      const assistantPlaceholder: ThreadMessageLike = {
        id: assistantID,
        role: 'assistant',
        content: [{ type: 'text', text: '' }],
        createdAt: new Date(now + 1),
      }
      setBuildSending(true)
      setBuildMessages((prev) => [...prev, userMsg, assistantPlaceholder])

      await new Promise<void>((resolve) => {
        let answer = ''
        let settled = false
        let offDelta = () => {}
        let offDone = () => {}
        let offError = () => {}
        const cleanup = () => {
          offDelta()
          offDone()
          offError()
          buildSendCleanupRef.current = null
        }
        const finish = (error?: string) => {
          if (settled) return
          settled = true
          cleanup()
          void (async () => {
            // Whether it succeeds or fails, wait for Go to persist the assistant message (including error / tools)
            // and reload from history, so the sidebar and main chat page show the same timeline and ErrorState.
            await new Promise((r) => window.setTimeout(r, 180))
            let reloaded = false
            try {
              const msgs = await ChatService.LoadChatHistory(conversationID)
              if (msgs && msgs.length > 0) {
                setBuildMessages(
                  historyToInitialMessages(msgs as unknown as ChatHistoryMessage[]),
                )
                reloaded = true
              }
            } catch {
              // Fall back to local message updates so error state isn't lost.
            }
            if (!reloaded) {
              setBuildMessages((prev) => {
                const content = answer ? [{ type: 'text' as const, text: answer }] : []
                if (error) {
                  const failed = {
                    ...(prev.find((m) => m.id === assistantID) ?? {
                      id: assistantID,
                      role: 'assistant' as const,
                      createdAt: new Date(now + 1),
                    }),
                    content,
                    status: {
                      type: 'incomplete' as const,
                      reason: 'error' as const,
                      error,
                    },
                  } satisfies ThreadMessageLike
                  if (prev.some((m) => m.id === assistantID)) {
                    return prev.map((m) => (m.id === assistantID ? failed : m))
                  }
                  return [...prev, failed]
                }
                if (!answer) return prev
                return prev.map((m) =>
                  m.id === assistantID ? { ...m, content } : m,
                )
              })
            }
            setBuildSending(false)
            resolve()
          })()
        }
        buildSendCleanupRef.current = () => {
          if (settled) return
          settled = true
          cleanup()
          void ChatService.Cancel(chatID).catch(() => {})
          setBuildMessages((prev) =>
            prev.map((m) =>
              m.id === assistantID
                ? {
                    ...m,
                    content: answer ? [{ type: 'text', text: answer }] : [],
                    status: {
                      type: 'incomplete',
                      reason: 'cancelled',
                    },
                  }
                : m,
            ),
          )
          setBuildSending(false)
          resolve()
        }
        offDelta = Events.On('anser:chat:delta', (ev) => {
          const d = ev.data as { id?: string; text?: string }
          if (d?.id !== chatID || !d.text) return
          answer += d.text
          setBuildMessages((prev) =>
            prev.map((m) =>
              m.id === assistantID
                ? { ...m, content: [{ type: 'text', text: answer }] }
                : m,
            ),
          )
        })
        offDone = Events.On('anser:chat:done', (ev) => {
          if ((ev.data as { id?: string })?.id === chatID) finish()
        })
        offError = Events.On('anser:chat:error', (ev) => {
          const d = ev.data as { id?: string; message?: string }
          if (d?.id === chatID) finish(d.message || '模型调用失败')
        })
        void ChatService.Send(chatID, text, '', conversationID).catch((err: unknown) =>
          finish(String(err)),
        )
      })
    },
    [buildConversation, buildSending],
  )
  const cancelBuildMessage = useCallback(async () => {
    buildSendCleanupRef.current?.()
  }, [])
  useEffect(() => {
    if (!isBuildMode) return
    if (!buildConversation) {
      setBuildMessages([])
      setBuildLoadedID('')
      return
    }
    let alive = true
    ChatService.LoadChatHistory(buildConversation)
      .then((msgs) => {
        if (!alive) return
        setBuildMessages(
          historyToInitialMessages(
            (msgs ?? []) as unknown as ChatHistoryMessage[],
          ),
        )
        setBuildLoadedID(buildConversation)
      })
      .catch((err: unknown) => {
        if (!alive) return
        console.warn('加载构建会话历史失败:', err)
        setBuildMessages([])
        setBuildLoadedID(buildConversation)
      })
    return () => {
      alive = false
    }
  }, [isBuildMode, buildConversation])

  const effectiveHandoffs = useMemo(
    () =>
      demo && handoffs.length === 0 ? demoHandoffsFor(root) : handoffs,
    [demo, handoffs, root],
  )
  const runKey = `${locale}\u0000${crewMessageKey(root, effectiveHandoffs, locale)}`
  // eslint-disable-next-line react-hooks/exhaustive-deps
  const baseMessages = useMemo(
    () => buildCrewMessages(root, effectiveHandoffs, locale),
    [runKey],
  )
  const agents = useMemo(() => crewAgentMap(root), [root])

  /* Target agent for the run-mode Composer: lead by default; resets to lead when switching Crew or run,
     and also falls back to lead if the selected member is no longer in the current tree. */
  const [runAgentId, setRunAgentId] = useState(root.id)
  useEffect(() => {
    setRunAgentId(root.id)
  }, [root.id])
  const runAgentOptions = useMemo<AgentPickerOption[]>(() => {
    const out: AgentPickerOption[] = []
    const walk = (agent: CrewAgent) => {
      if (agent.subagent) return
      out.push({
        id: agent.id,
        name: agent.name,
        icon: crewPickerIcon(agent),
      })
      agent.children?.forEach(walk)
    }
    walk(root)
    return out
  }, [root])
  const runTarget = agents.get(runAgentId) ?? root
  const runTargetId = runTarget.subagent ? root.id : runTarget.id
  const runModel = useMemo(
    () => ({
      ...crewModelView(runTarget, zh),
      value: (runTarget.model ?? '').trim(),
      agent: crewAgentIdOf(runTarget),
    }),
    [runTarget, zh],
  )
  const runOverview = useMemo<ModelOverviewEntry[]>(() => {
    const out: ModelOverviewEntry[] = []
    const walk = (agent: CrewAgent) => {
      if (agent.subagent) return
      const view = crewModelView(agent, zh)
      out.push({
        id: agent.id,
        name: agent.name,
        model: view.label,
        icon: crewPickerIcon(agent),
        modelIcon: view.icon,
      })
      agent.children?.forEach(walk)
    }
    walk(root)
    return out
  }, [root, zh])

  // Messages sent from the sidebar also stay in the thread so the user at least sees what they sent during the
  // current run; isolated by lead node id so switching Crew or starting a new run doesn't carry them into another conversation.
  const [sentByRoot, setSentByRoot] = useState<Record<string, ThreadMessageLike[]>>({})
  const messages = useMemo(() => {
    if (isBuildMode) return buildPending ? [] : buildMessages
    const sent = sentByRoot[root.id]
    return sent && sent.length > 0 ? [...baseMessages, ...sent] : baseMessages
  }, [
    isBuildMode,
    buildPending,
    buildMessages,
    baseMessages,
    root.id,
    sentByRoot,
  ])

  const onNew = useCallback(
    async (message: AppendMessage) => {
      const text = message.content
        .map((part) => (part.type === 'text' ? part.text : ''))
        .join('\n')
        .trim()
      if (!text) return
      if (isBuildMode) {
        await sendBuildMessage(text)
        return
      }
      if (!onSendMessage) return
      await onSendMessage(text, runTargetId)
      const local: ThreadMessageLike = {
        id: `local:${root.id}:${Date.now()}:${++localMessageSeq}`,
        role: 'user',
        content: [{ type: 'text', text }],
        createdAt: new Date(),
      }
      setSentByRoot((prev) => ({
        ...prev,
        [root.id]: [...(prev[root.id] ?? []), local],
      }))
    },
    [isBuildMode, onSendMessage, root.id, runTargetId, sendBuildMessage],
  )

  const canSend = isBuildMode
    ? !buildPending && !buildSending
    : runActive && Boolean(onSendMessage)

  const runtime = useExternalStoreRuntime<ThreadMessageLike>({
    messages,
    convertMessage: (message) => message,
    isSendDisabled: !canSend,
    isRunning: isBuildMode ? buildSending : false,
    onNew,
    onCancel: isBuildMode ? cancelBuildMessage : undefined,
  })

  const recipientName = (runTarget.name || (zh ? '主控' : 'lead')).trim()
  const composerPlaceholder = isBuildMode
    ? buildPending
      ? zh
        ? '正在加载构建会话…'
        : 'Loading build conversation…'
      : buildSending
        ? zh
          ? '正在生成回复…'
          : 'Generating…'
        : zh
          ? '继续和构建 agent 对话…'
          : 'Message the build agent…'
    : canSend
      ? zh
        ? `给${recipientName}发消息…`
        : `Message ${recipientName}…`
      : zh
        ? `运行 Crew 后可向${recipientName}发送消息…`
        : `Run the crew to message ${recipientName}…`
  // The glow indicates "new returned content arrived while closed"; opening the panel marks it read,
  // after which closing again won't keep glowing until new reports/summary arrive while closed.
  const reportKey = reportSignature(root)
  const [seenReportKey, setSeenReportKey] = useState('')
  useEffect(() => {
    if (visible) setSeenReportKey(reportKey)
  }, [visible, reportKey])
  const hasUnreadReport = Boolean(reportKey) && reportKey !== seenReportKey
  const showGlow = !visible && hasUnreadReport
  const toggleLabel = visible
    ? zh
      ? '隐藏右侧面板'
      : 'Hide panel'
    : zh
      ? '显示右侧面板'
      : 'Show panel'
  const toggleButton = onToggleSidebar ? (
    <button
      type="button"
      className="crew-sidebar-edge-toggle"
      data-has-output={showGlow ? '' : undefined}
      onClick={onToggleSidebar}
      aria-label={toggleLabel}
      aria-pressed={visible}
    >
      {visible ? (
        <ChevronRight size={15} strokeWidth={1.8} aria-hidden="true" />
      ) : (
        <ChevronLeft size={15} strokeWidth={1.8} aria-hidden="true" />
      )}
    </button>
  ) : null

  const activeRun = useMemo(
    () => runs.find((run) => run.id === activeRunID) ?? null,
    [activeRunID, runs],
  )

  const modeCtx = useMemo(
    () => ({
      mode,
      zh,
      runAgents: runAgentOptions,
      runAgentId: runTargetId,
      onRunAgentChange: setRunAgentId,
      runModel,
      onRunModelChange: (model: string) => {
        void onRunModelChange?.(runTargetId, model)
      },
      runOverview,
      toggleMode: () =>
        setMode((current) => (current === 'build' ? 'run' : 'build')),
    }),
    [
      mode,
      zh,
      runAgentOptions,
      runTargetId,
      runModel,
      onRunModelChange,
      runOverview,
    ],
  )

  const emptyState = isBuildMode ? (
    <div className="crew-sidebar__empty">
      <p className="crew-sidebar__empty-title">
        {buildPending
          ? zh
            ? '正在加载构建会话…'
            : 'Loading build conversation…'
          : zh
            ? '暂无构建会话'
            : 'No build conversation'}
      </p>
      {!buildPending ? (
        <p className="crew-sidebar__empty-desc">
          {buildConversation
            ? zh
              ? '这次构建对话还没有内容。'
              : 'This build conversation has no messages yet.'
            : zh
              ? '这个 Crew 还没有关联的 Build 对话。'
              : 'This crew is not linked to a build conversation yet.'}
        </p>
      ) : null}
    </div>
  ) : activeRunID ? (
    <div className="crew-sidebar__empty">
      <p className="crew-sidebar__empty-title">
        {runStatusText(activeRun?.status ?? root.status, zh)}
      </p>
      <p className="crew-sidebar__empty-desc">
        {(activeRun?.goal || root.task || '').trim() ||
          (zh
            ? '这次运行还没有返回内容。'
            : 'This run has not produced any output yet.')}
      </p>
    </div>
  ) : (
    <div className="crew-sidebar__empty">
      <p className="crew-sidebar__empty-title">
        {zh ? '还没有返回内容' : 'No output yet'}
      </p>
      <p className="crew-sidebar__empty-desc">
        {zh
          ? '运行 Crew 后，成员的回报、交接与主控总结会显示在这里。'
          : 'Member reports, handoffs and the lead summary appear here after the crew runs.'}
      </p>
    </div>
  )

  const workspaceRef = useRef<HTMLDivElement>(null)

  // Clicking a report/summary in the detail panel: switch back to run mode, scroll to the message, and briefly highlight it.
  useEffect(() => {
    if (!focusReport) return
    setMode('run')
    let cancelled = false
    const timers: number[] = []
    let highlightedEl: HTMLElement | null = null

    const findTarget = () => {
      const root = workspaceRef.current
      if (!root) return null
      const viewport = root.querySelector<HTMLElement>(
        '[data-slot="aui_thread-viewport"]',
      )
      if (!viewport || viewport.clientWidth <= 0) return null
      const messages = viewport.querySelectorAll<HTMLElement>('[data-message-id]')
      for (const el of messages) {
        if (el.getAttribute('data-message-id') === focusReport.messageId) {
          return { viewport, el }
        }
      }
      return null
    }

    const run = () => {
      if (cancelled) return
      const found = findTarget()
      if (!found) return
      const { viewport, el } = found
      const vr = viewport.getBoundingClientRect()
      const er = el.getBoundingClientRect()
      const top =
        viewport.scrollTop +
        (er.top - vr.top) -
        Math.max(16, (viewport.clientHeight - er.height) / 2)
      viewport.scrollTo({ top: Math.max(0, top), behavior: 'auto' })
      if (!highlightedEl) {
        highlightedEl = el
        el.classList.add('crew-thread-message--focus')
        timers.push(
          window.setTimeout(() => {
            el.classList.remove('crew-thread-message--focus')
            if (highlightedEl === el) highlightedEl = null
          }, 1700),
        )
      }
    }

    run()
    for (const delay of [80, 220, 420, 600]) {
      timers.push(window.setTimeout(run, delay))
    }
    return () => {
      cancelled = true
      for (const timer of timers) window.clearTimeout(timer)
      highlightedEl?.classList.remove('crew-thread-message--focus')
    }
  }, [focusReport])

  return (
    <CrewAgentsContext.Provider value={agents}>
      <CrewModeContext.Provider value={modeCtx}>
        <AssistantRuntimeProvider runtime={runtime}>
        <div
          ref={workspaceRef}
          className={`crew-workspace${
            visible ? '' : ' crew-workspace--collapsed'
          }`}
        >
          <AssistantSidebar
            visible={visible}
            panelToggle={visible ? toggleButton : null}
            panelHeader={
              mode === 'run' ? (
                <CrewBoardPanel
                  posts={root.board}
                  locale={locale}
                  agents={agents}
                  status={root.status}
                />
              ) : null
            }
            threadProps={{
              autoFocus: false,
              hideWorkspaceBar: true,
              composerPlaceholder,
              composerLeading: <CrewModeButton />,
              emptyState,
              components: CREW_THREAD_COMPONENTS,
            }}
          >
            {children}
          </AssistantSidebar>
          {!visible ? toggleButton : null}
        </div>
        </AssistantRuntimeProvider>
      </CrewModeContext.Provider>
    </CrewAgentsContext.Provider>
  )
}
