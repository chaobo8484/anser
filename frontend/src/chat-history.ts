import type { ThreadMessageLike } from '@assistant-ui/react'
import type { ChatHistoryMessage } from '../bindings/anser/models'
import { toolDiffArg, type ChatJsonValue } from './chat-tool-diff'

/**
 * Convert backend history messages into assistant-ui initialMessages.
 *
 * Tools on assistant messages become tool-call parts so reopened history sessions still
 * render through Tool Timeline; messages without tools keep plain text parts.
 */
function normalizeHistoryToolName(rawName: string): string {
  const name = rawName.trim()
  if (!name) return 'tool'
  const low = name.toLowerCase()
  if (
    low.startsWith('read ') ||
    low.startsWith('read file') ||
    low.startsWith('read file ')
  ) {
    return 'read'
  }
  if (low.startsWith('edit ')) return 'edit'
  if (low.startsWith('write ')) return 'write'
  if (low.startsWith('find ')) return 'glob'
  if (low === 'grep' || low.startsWith('grep ')) return 'grep'
  if (low === 'glob' || low.startsWith('glob ')) return 'glob'
  if (low === 'bash' || low.startsWith('bash ')) return 'bash'
  if (low === 'webfetch' || low.startsWith('webfetch ')) return 'webfetch'
  if (low === 'websearch' || low.startsWith('websearch ')) return 'websearch'
  return name
}

function isQuestionHistoryTool(name: string, title: string): boolean {
  const lowName = name.trim().toLowerCase()
  const lowTitle = title.trim().toLowerCase()
  return (
    lowName === 'question' ||
    lowName === 'askuserquestion' ||
    lowName === 'request_user_input' ||
    lowName === 'asking for your input' ||
    /^asked \d+ questions?$/.test(lowTitle) ||
    /^asking for your input$/.test(lowTitle)
  )
}

export function historyToInitialMessages(
  history: ChatHistoryMessage[],
): ThreadMessageLike[] {
  return history.map((m, i) => {
    const content: Array<
      | { type: 'text'; text: string }
      | { type: 'reasoning'; text: string; status: { type: 'complete' } }
      | {
          type: 'tool-call'
          toolCallId: string
          toolName: string
          args: { [key: string]: ChatJsonValue }
          argsText: string
          result: string
          isError?: boolean
        }
    > = []
    if (m.role === 'assistant') {
      if (m.thinking) {
        content.push({
          type: 'reasoning',
          text: m.thinking,
          status: { type: 'complete' },
        })
      }
      for (const [ti, tool] of (m.tools ?? []).entries()) {
        if (isQuestionHistoryTool(tool.name ?? '', tool.title ?? '')) continue
        const diffArg = toolDiffArg(tool.diff)
        const args: { [key: string]: ChatJsonValue } = {
          activity: tool.activity ?? '',
          detail: tool.detail ?? '',
          title: tool.title ?? '',
          ...(tool.output ? { output: tool.output } : {}),
          ...(typeof tool.linesAdded === 'number'
            ? { linesAdded: tool.linesAdded }
            : {}),
          ...(typeof tool.linesRemoved === 'number'
            ? { linesRemoved: tool.linesRemoved }
            : {}),
          ...(diffArg ? { diff: diffArg } : {}),
        }
        content.push({
          type: 'tool-call',
          toolCallId: tool.id || `history-tool-${i}-${ti}`,
          toolName: normalizeHistoryToolName(tool.name || 'tool'),
          args,
          argsText: JSON.stringify(args),
          result: tool.activity || '完成',
          ...(tool.ok === false ? { isError: true } : {}),
        })
      }
    }
    if (m.text) {
      content.push({ type: 'text', text: m.text })
    }
    const questions =
      m.role === 'assistant' && m.questions && m.questions.length > 0
        ? m.questions
        : undefined
    let linesAdded = 0
    let linesRemoved = 0
    if (m.role === 'assistant') {
      for (const tool of m.tools ?? []) {
        if (tool.ok === false) continue
        linesAdded += tool.linesAdded ?? 0
        linesRemoved += tool.linesRemoved ?? 0
      }
    }
    const hasDiffStats = linesAdded > 0 || linesRemoved > 0
    const assistantError =
      m.role === 'assistant' && typeof m.error === 'string' && m.error.trim()
        ? m.error.trim()
        : ''
    return {
      id: `history-${i}`,
      role: m.role as 'user' | 'assistant',
      content,
      ...(assistantError
        ? {
            status: {
              type: 'incomplete' as const,
              reason: 'error' as const,
              error: assistantError,
            },
          }
        : {}),
      ...(m.time ? { createdAt: new Date(m.time) } : {}),
      ...(m.role === 'assistant' &&
      (m.agent || m.model || m.time || questions || hasDiffStats)
        ? {
            metadata: {
              custom: {
                sourceAgent: m.agent ?? '',
                sourceModel: m.model ?? '',
                sourceTime: m.time ?? 0,
                ...(questions ? { questions } : {}),
                ...(hasDiffStats ? { linesAdded, linesRemoved } : {}),
              },
            },
          }
        : {}),
    }
  })
}
