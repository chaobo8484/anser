import { useEffect, useRef, useState } from 'react'
import { Bot, ChevronDown, MessageSquare } from 'lucide-react'
import ReactMarkdown, { type Components } from 'react-markdown'
import remarkGfm from 'remark-gfm'
import type { CrewAgent, CrewBoardPost } from './agent-crew'
import { AGENT_ICONS, AgentIcon, type AgentIconName } from './agent-icon'
import { Avatar } from './avatar'
import { Badge, type BadgeTone } from './badge'
import { AgentHandoff } from '../assistant-ui/elements/agent-handoff'

const REMARK_PLUGINS = [remarkGfm]

const MARKDOWN_COMPONENTS: Components = {
  a: ({ node, ...props }) => {
    void node
    return <a {...props} target="_blank" rel="noreferrer noopener" />
  },
}

const KIND_META: Record<
  string,
  { zh: string; en: string; tone: BadgeTone }
> = {
  progress: { zh: '进展', en: 'Progress', tone: 'info' },
  finding: { zh: '发现', en: 'Finding', tone: 'success' },
  failed_hypothesis: { zh: '失败假设', en: 'Failed', tone: 'warning' },
  blocker: { zh: '阻塞', en: 'Blocker', tone: 'danger' },
  request: { zh: '求助', en: 'Request', tone: 'purple' },
  update: { zh: '更新', en: 'Update', tone: 'neutral' },
}

function asAgentIcon(value?: string): AgentIconName | null {
  return typeof value === 'string' &&
    (AGENT_ICONS as readonly string[]).includes(value)
    ? (value as AgentIconName)
    : null
}

function BoardAgentIcon({ agent }: { agent?: CrewAgent }) {
  if (agent?.logo) return <>{agent.logo}</>
  const icon = asAgentIcon(agent?.icon)
  if (icon) return <AgentIcon name={icon} size={14} />
  if (agent) return <Avatar kind="agent" seed={agent.id} name={agent.name} size={14} />
  return <Bot size={13} strokeWidth={1.8} aria-hidden="true" />
}

function isTerminalStatus(status?: string): boolean {
  return status === 'done' || status === 'failed' || status === 'stopped'
}

function formatBoardTime(ms?: number): string {
  if (!Number.isFinite(ms) || !ms) return ''
  const d = new Date(ms as number)
  if (Number.isNaN(d.getTime())) return ''
  return d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
}

/**
 * Run-level shared board: shows progress, findings, failed hypotheses, and requests shared among team members.
 * Data comes from the run snapshot (CrewAgent.board); new posts push in live via anser:crew:update.
 */
export function CrewBoardPanel({
  posts,
  locale,
  agents,
  status,
}: {
  posts?: readonly CrewBoardPost[]
  locale: string
  agents?: ReadonlyMap<string, CrewAgent>
  status?: string
}) {
  const [open, setOpen] = useState(false)
  const listRef = useRef<HTMLDivElement | null>(null)
  const list = posts ?? []
  const zh = locale === 'zh'
  const settled = isTerminalStatus(status)

  useEffect(() => {
    if (!open) return
    const el = listRef.current
    if (el) el.scrollTop = el.scrollHeight
  }, [open, list.length, list[list.length - 1]?.id])

  if (list.length === 0) return null

  return (
    <section className="crew-board" data-open={open ? '' : undefined}>
      <button
        type="button"
        className="crew-board__toggle"
        aria-expanded={open}
        onClick={() => setOpen((v) => !v)}
      >
        <span className="crew-board__icon" aria-hidden="true">
          <MessageSquare size={13.5} strokeWidth={2} />
        </span>
        <span className="crew-board__title">
          {zh ? '团队黑板' : 'Team board'}
        </span>
        <Badge
          tone={open ? 'info' : 'neutral'}
          size="sm"
          count={list.length}
          className="crew-board__count"
        />
        <ChevronDown
          className="crew-board__chevron"
          size={14}
          strokeWidth={1.9}
          aria-hidden="true"
        />
      </button>
      <div
        className="crew-board__collapse"
        data-open={open ? '' : undefined}
        aria-hidden={!open}
      >
        <div className="crew-board__collapse-inner">
          <div className="crew-board__list quiet-scrollbar" ref={listRef}>
            {list.map((post) => {
              const kind = post.kind || 'update'
              const meta = KIND_META[kind] ?? KIND_META.update
              const target = post.toNodeName || post.toNodeId
              const fromAgent = post.nodeId ? agents?.get(post.nodeId) : undefined
              const toAgent = post.toNodeId ? agents?.get(post.toNodeId) : undefined
              const fromName =
                post.nodeName || post.nodeId || (zh ? '系统' : 'system')
              const markdown = (
                <div className="crew-board__text crew-board__markdown">
                  <ReactMarkdown
                    remarkPlugins={REMARK_PLUGINS}
                    components={MARKDOWN_COMPONENTS}
                  >
                    {post.text}
                  </ReactMarkdown>
                </div>
              )
              if (target) {
                return (
                  <article
                    key={post.id}
                    className="crew-board__post crew-board__post--handoff"
                    data-kind={kind}
                  >
                    <div className="crew-board__handoff-meta">
                      <Badge
                        tone={meta.tone}
                        size="sm"
                        className="crew-board__kind"
                      >
                        {zh ? meta.zh : meta.en}
                      </Badge>
                      {post.createdAt ? (
                        <time className="crew-board__time">
                          {formatBoardTime(post.createdAt)}
                        </time>
                      ) : null}
                    </div>
                    <AgentHandoff
                      from={fromName}
                      to={target}
                      fromIcon={<BoardAgentIcon agent={fromAgent} />}
                      toIcon={<BoardAgentIcon agent={toAgent} />}
                      reason=""
                      carried={[]}
                      settled={settled}
                      className="crew-board__agent-handoff"
                    />
                    {markdown}
                  </article>
                )
              }
              return (
                <article
                  key={post.id}
                  className="crew-board__post"
                  data-kind={kind}
                >
                  <div className="crew-board__meta">
                    <span className="crew-board__agent">
                      <BoardAgentIcon agent={fromAgent} />
                    </span>
                    <span className="crew-board__node">{fromName}</span>
                    <Badge
                      tone={meta.tone}
                      size="sm"
                      className="crew-board__kind"
                    >
                      {zh ? meta.zh : meta.en}
                    </Badge>
                    {post.createdAt ? (
                      <time className="crew-board__time">
                        {formatBoardTime(post.createdAt)}
                      </time>
                    ) : null}
                  </div>
                  {markdown}
                </article>
              )
            })}
          </div>
        </div>
      </div>
    </section>
  )
}
