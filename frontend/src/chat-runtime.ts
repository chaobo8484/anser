import { ChatService } from '../bindings/anser'
import { Events } from '@wailsio/runtime'
import type {
  ChatModelAdapter,
  ChatModelRunResult,
  ThreadAssistantMessagePart,
} from '@assistant-ui/react'
import type { ChatHistoryQuestion } from './chat-question'
import { toolDiffArg, type ChatToolDiff } from './chat-tool-diff'

/** Broadcast after a question is answered: lets the currently running assistant message write the question record into its metadata. */
export const CHAT_QUESTIONS_CHANGED_EVENT = 'anser:chat:questions-changed'

/**
 * Connects the Wails event stream to assistant-ui.
 *
 * assistant-ui's ChatModelAdapter has only one contract:
 *
 *   run(options) returns an AsyncGenerator that yields "the complete content so far" each time.
 *
 * Note it is the **complete content**, not a delta — every yield gives the whole current state of
 * the message, and the library compares it with the previous one and renders only what changed.
 * This is easy to get wrong: copying the backend's incremental text produces garbled messages like
 * "o" + "ne" + " word".
 *
 * So the approach here is: maintain a time-ordered list of blocks, update it on every event, and
 * yield the whole list.
 *
 * Why events instead of having Send return directly:
 * streaming requires "show as it is generated". If Send returned Promise<string>, the frontend could
 * only get the text after the whole response finished, showing a spinner and then all the text at
 * once. Events let each character render as it arrives.
 *
 * Why reasoning and tool calls in addition to text:
 *
 *   Measuring a "read a file then summarize" request, the first text character arrived after
 *   **17.2 seconds** — 0-7s was model thinking, 7-15s was four tool calls (reading files, running
 *   commands). If the UI stayed still during those 17 seconds, users would conclude "it hung",
 *   even though the pipeline itself is streaming.
 *
 *   So reasoning snippets and tool calls also enter the message stream: they are not part of the
 *   answer, but they are evidence of "what is happening". assistant-ui has built-in rendering for
 *   these part types (collapsed Reasoning, tool cards), so there is no need to build them.
 */

/** One-to-one mapping with the event names in chatservice.go on the Go side. */
const DELTA = 'anser:chat:delta'
const THINKING = 'anser:chat:thinking'
const TOOL = 'anser:chat:tool'
const DONE = 'anser:chat:done'
const ERROR = 'anser:chat:error'

interface DeltaPayload {
  id: string
  text: string
}

interface ErrorPayload {
  id: string
  message: string
}

/** Mirror of ChatTool on the Go side. */
interface ToolPayload {
  id: string
  activity: string
  name: string
  title: string
  detail: string
  done: boolean
  ok: boolean
  linesAdded?: number
  linesRemoved?: number
  diff?: ChatToolDiff
  output?: string
}

/**
 * One block in the message content, ordered by arrival.
 *
 * Why not a grouped structure like "reasoning first, then tools, then text":
 * the model's real rhythm is "think → call tool → say something → call tool → say more".
 * Grouping flattens that timing and reads as if everything was thought out before acting,
 * which is not what happened.
 */
type Block =
  | { kind: 'thinking'; text: string }
  | { kind: 'text'; text: string }
  | { kind: 'tool'; tool: ToolPayload }

/** One item in the event queue. */
type Queued =
  | { type: 'delta'; text: string }
  | { type: 'thinking'; text: string }
  | { type: 'tool'; tool: ToolPayload }
  | { type: 'questions' }
  | { type: 'done' }
  | { type: 'error'; message: string }

/**
 * Generates an id for one conversation turn.
 * It only needs to be unique within a single session, so a timestamp plus a sequence number
 * suffices; no third-party library is needed.
 */
let seq = 0
function nextId(): string {
  seq += 1
  return `run-${Date.now()}-${seq}`
}

/**
 * Builds the history sent to the backend from assistant-ui's message list.
 *
 * The backend currently only uses it for context, so a simple format is enough.
 * Taking plain text and prefixing by role is more robust than serializing the whole message
 * structure — messages may contain attachments, tool calls and other fields the backend does not need.
 */
function historyFrom(messages: readonly { role: string; content: readonly unknown[] }[]): string {
  return messages
    .map((m) => {
      const text = m.content
        .map((part) => {
          const p = part as { type?: string; text?: string }
          return p.type === 'text' && typeof p.text === 'string' ? p.text : ''
        })
        .join('')
      return text ? `${m.role}: ${text}` : ''
    })
    .filter(Boolean)
    .join('\n')
}

/**
 * The full conversation history before the current user message.
 *
 * Only used to seed context for the backend when "creating a new ACP session": after switching
 * agent/model the new process has no old context, so prior messages must be carried over. The
 * current user message itself is excluded to avoid duplicating it later.
 */
function priorHistoryFrom(
  messages: readonly { role: string; content: readonly unknown[] }[],
): string {
  let end = messages.length
  for (let i = messages.length - 1; i >= 0; i -= 1) {
    if (messages[i].role === 'user') {
      end = i
      break
    }
  }
  return historyFrom(messages.slice(0, end))
}

/**
 * Plain text of the last user message.
 * This is what gets sent to the model for the current turn.
 */
function lastUserText(messages: readonly { role: string; content: readonly unknown[] }[]): string {
  for (let i = messages.length - 1; i >= 0; i -= 1) {
    const m = messages[i]
    if (m.role !== 'user') continue
    return m.content
      .map((part) => {
        const p = part as { type?: string; text?: string }
        return p.type === 'text' && typeof p.text === 'string' ? p.text : ''
      })
      .join('')
  }
  return ''
}

/** Translates the block list into assistant-ui message parts. */
function toParts(blocks: readonly Block[], settled: boolean): ThreadAssistantMessagePart[] {
  const out: ThreadAssistantMessagePart[] = []

  for (const b of blocks) {
    if (b.kind === 'thinking') {
      out.push({
        type: 'reasoning',
        text: b.text,
        // Mark reasoning as complete when the turn ends, so the collapsed bar stops spinning.
        status: settled ? { type: 'complete' } : { type: 'running' },
      })
      continue
    }

    if (b.kind === 'text') {
      out.push({ type: 'text', text: b.text })
      continue
    }

    /* Tool call.
     *
     * args carries two items:
     *   activity — a human-readable phrase built on the Go side ("Reading main.go"),
     *              used in the tool card's title row because "Called: read" is
     *              meaningless to users; they want to know which file is being worked on.
     *   detail   — the raw parameter (path / command line), shown in the expanded panel.
     *
     * Do not use ACP's full rawInput: it can be several KB, and stuffing it into argsText
     * would turn the expanded panel into a wall of JSON.
     *
     * About status: a tool-call part has **no** status field (unlike reasoning).
     * assistant-ui infers it from whether there is a result:
     *
     *   no result → status follows the whole message; shows a spinner while the turn runs
     *   has result → treated as done
     *
     * So "still running" means not providing a result; do not stuff in status yourself —
     * it would be ignored, and TypeScript would error. */
    // The question tool itself is rendered by the QuestionFlow card (and restored as a card in
    // history), so do not draw an extra "called question" row in the Tool Timeline.
    const toolName = (b.tool.name || '').trim().toLowerCase()
    const toolTitle = (b.tool.title || '').trim().toLowerCase()
    if (
      toolName === 'question' ||
      toolName === 'askuserquestion' ||
      toolName === 'request_user_input' ||
      toolName === 'asking for your input' ||
      /^asked \d+ questions?$/.test(toolTitle) ||
      /^asking for your input$/.test(toolTitle)
    ) {
      continue
    }

    const diffArg = toolDiffArg(b.tool.diff)
    const args = {
      activity: b.tool.activity,
      detail: b.tool.detail,
      title: b.tool.title,
      ...(b.tool.output ? { output: b.tool.output } : {}),
      ...(typeof b.tool.linesAdded === 'number'
        ? { linesAdded: b.tool.linesAdded }
        : {}),
      ...(typeof b.tool.linesRemoved === 'number'
        ? { linesRemoved: b.tool.linesRemoved }
        : {}),
      ...(diffArg ? { diff: diffArg } : {}),
    }

    /* Tools that have not reached a terminal state when the turn wraps up (typically the user
     * clicked stop).
     *
     * They must get a result: a tool-call without a result is treated as "awaiting action", so
     * the whole message stays in requires-action and the UI shows a "continue" button — even
     * though the turn is actually over.
     * Add an explanatory result so it renders as interrupted rather than still running. */
    if (!b.tool.done) {
      out.push({
        type: 'tool-call',
        toolCallId: b.tool.id,
        toolName: b.tool.name,
        args,
        argsText: JSON.stringify(args),
        ...(settled ? { result: '已中断', isError: true } : {}),
      })
      continue
    }

    out.push({
      type: 'tool-call',
      toolCallId: b.tool.id,
      toolName: b.tool.name,
      args,
      argsText: JSON.stringify(args),
      result: b.tool.activity,
      // Mark isError on failure: the card shows a red cross instead of a check mark.
      ...(b.tool.ok ? {} : { isError: true }),
    })
  }

  return out
}

/** Full text of the answer (excluding reasoning and tools), used for Crew plan parsing at wrap-up. */
function answerText(blocks: readonly Block[]): string {
  return blocks
    .filter((b): b is { kind: 'text'; text: string } => b.kind === 'text')
    .map((b) => b.text)
    .join('')
}

export function createWailsChatAdapter(
  conversationID: string,
  getSource?: () => { agent?: string; model?: string },
  getQuestions?: () => ChatHistoryQuestion[],
  onRunStart?: () => void,
): ChatModelAdapter {
  return {
  async *run(options): AsyncGenerator<ChatModelRunResult, void> {
    const id = nextId()
    onRunStart?.()
    const text = lastUserText(options.messages)
    const history = priorHistoryFrom(options.messages)
    /* Record the agent / model actually used for this turn and write it into message metadata
     * with each streamed result. Later, if the user switches agent or model within the same
     * conversation, old answers still show who produced them at the time. */
    const source = getSource?.() ?? {}
    const startedAt = Date.now()
    // Blocks accumulated in arrival order. Every yield gives its latest snapshot.
    const blocks: Block[] = []
    const diffTotals = () => {
      let linesAdded = 0
      let linesRemoved = 0
      for (const b of blocks) {
        if (b.kind !== 'tool' || !b.tool.ok) continue
        linesAdded += b.tool.linesAdded ?? 0
        linesRemoved += b.tool.linesRemoved ?? 0
      }
      return { linesAdded, linesRemoved }
    }
    const buildMetadata = () => {
      const questions = getQuestions?.() ?? []
      const { linesAdded, linesRemoved } = diffTotals()
      return {
        custom: {
          sourceAgent: source.agent ?? '',
          sourceModel: source.model ?? '',
          sourceTime: startedAt,
          ...(questions.length > 0 ? { questions } : {}),
          ...(linesAdded > 0 || linesRemoved > 0
            ? { linesAdded, linesRemoved }
            : {}),
        },
      }
    }

    // A queue buffers events: event callbacks are synchronous while the generator is pulled
    // asynchronously, so a layer of buffering is needed or events arriving between yields are lost.
    const queue: Queued[] = []
    let finished = false
    let failure: string | null = null
    let wake: (() => void) | null = null

    const notify = () => {
      const w = wake
      wake = null
      w?.()
    }

    const offDelta = Events.On(DELTA, (ev) => {
      const d = ev.data as DeltaPayload
      if (d.id !== id || !d.text) return
      queue.push({ type: 'delta', text: d.text })
      notify()
    })
    const offThinking = Events.On(THINKING, (ev) => {
      const d = ev.data as DeltaPayload
      if (d.id !== id || !d.text) return
      queue.push({ type: 'thinking', text: d.text })
      notify()
    })
    const offTool = Events.On(TOOL, (ev) => {
      const d = ev.data as ToolPayload
      if (d.id !== id) return
      queue.push({ type: 'tool', tool: d })
      notify()
    })
    const offDone = Events.On(DONE, (ev) => {
      const d = ev.data as DeltaPayload
      if (d.id !== id) return
      queue.push({ type: 'done' })
      notify()
    })
    const offError = Events.On(ERROR, (ev) => {
      const d = ev.data as ErrorPayload
      if (d.id !== id) return
      queue.push({ type: 'error', message: d.message || '模型调用失败' })
      notify()
    })
    // After a question is answered, refresh the question record into the current assistant
    // message's metadata immediately, even if the agent has not resumed emitting text, so the
    // receipt card stays in the message flow instead of vanishing.
    const onQuestionsChanged = (ev: Event) => {
      const detail = (ev as CustomEvent<{ conversationID?: string }>).detail
      if (detail?.conversationID && detail.conversationID !== conversationID) {
        return
      }
      queue.push({ type: 'questions' })
      notify()
    }
    window.addEventListener(CHAT_QUESTIONS_CHANGED_EVENT, onQuestionsChanged)

    // Cancellation: assistant-ui aborts this signal when the user clicks "Stop".
    // Two things must happen here — tell Go to stop generating, and let this generator exit.
    const onAbort = () => {
      void ChatService.Cancel(id)
      finished = true
      notify()
    }
    options.abortSignal.addEventListener('abort', onAbort)

    /** Merges queued events into the block list. Returns whether anything changed. */
    const drain = (): boolean => {
      if (queue.length === 0) return false
      let changed = false

      for (const q of queue) {
        if (q.type === 'delta') {
          const last = blocks[blocks.length - 1]
          if (last?.kind === 'text') {
            blocks[blocks.length - 1] = { kind: 'text', text: last.text + q.text }
          } else {
            blocks.push({ kind: 'text', text: q.text })
          }
          changed = true
        } else if (q.type === 'thinking') {
          const last = blocks[blocks.length - 1]
          if (last?.kind === 'thinking') {
            blocks[blocks.length - 1] = { kind: 'thinking', text: last.text + q.text }
          } else {
            blocks.push({ kind: 'thinking', text: q.text })
          }
          changed = true
        } else if (q.type === 'tool') {
          // The same call arrives first as pending and then as completed; update in place by id,
          // otherwise the card appears twice.
          const idx = blocks.findIndex((b) => b.kind === 'tool' && b.tool.id === q.tool.id)
          if (idx >= 0) {
            const previous = blocks[idx]
            if (previous.kind === 'tool') {
              // Some agents omit rawInput in completion events and only include status;
              // overwriting directly would lose the path / command obtained at start. Keep the
              // earlier detail and the more complete activity so timeline labels do not fall back
              // to just the tool name.
              const prev = previous.tool
              const next = q.tool
              const detail = next.detail || prev.detail
              const activity = next.detail
                ? next.activity
                : prev.detail
                  ? prev.activity
                  : next.activity || prev.activity
              blocks[idx] = {
                kind: 'tool',
                tool: {
                  ...prev,
                  ...next,
                  name: next.name || prev.name,
                  title: next.title || prev.title,
                  detail,
                  activity,
                  output: next.output || prev.output,
                  diff: next.diff ?? prev.diff,
                  linesAdded: next.linesAdded ?? prev.linesAdded,
                  linesRemoved: next.linesRemoved ?? prev.linesRemoved,
                },
              }
            } else {
              blocks[idx] = { kind: 'tool', tool: q.tool }
            }
          } else {
            blocks.push({ kind: 'tool', tool: q.tool })
          }
          changed = true
        } else if (q.type === 'questions') {
          changed = true
        } else if (q.type === 'done') {
          finished = true
        } else {
          failure = q.message
          finished = true
        }
      }

      queue.length = 0
      return changed
    }

    try {
      // Start the request first, then enter the read loop.
      // No await: Send returns immediately; actual data is pushed through events.
      void ChatService.Send(id, text, history, conversationID)

      // Coalesce token deltas to ~20fps. Streaming events can arrive far faster than
      // React can render Markdown; batching keeps the UI responsive without making
      // the reply feel any less live.
      const STREAM_YIELD_MS = 50
      let lastYieldAt = 0
      const nowMs = () => (typeof performance !== 'undefined' ? performance.now() : Date.now())

      while (true) {
        // Merge all queued events at once.
        // Yielding per event would make React re-render on every character; batching is cheaper.
        if (drain()) {
          const elapsed = nowMs() - lastYieldAt
          if (elapsed < STREAM_YIELD_MS && !finished && !failure) {
            await new Promise<void>((resolve) => {
              window.setTimeout(resolve, STREAM_YIELD_MS - elapsed)
            })
            // Merge anything that arrived during the short throttle window.
            drain()
          }
          lastYieldAt = nowMs()
          yield { content: toParts(blocks, false), metadata: buildMetadata() }
          continue
        }

        if (failure) {
          // Throw the error message as an exception on failure:
          // assistant-ui renders it as an error block on the message, better than silently disappearing.
          throw new Error(failure)
        }

        if (finished) {
          /* Wrap up: yield once more to change reasoning and tool status from running
           * to complete — otherwise the collapsed bar keeps spinning.
           *
           * Yield even when blocks is empty: a complete empty message means
           * "this turn ended with nothing said", cleaner than leaving a message
           * that stays running forever. */
          yield { content: toParts(blocks, true), metadata: buildMetadata() }

          /* Notify the outer layer "this turn ended, this is the full text".
           *
           * Why this hook is needed: the Crew design pattern requires the main agent to append a
           * task graph JSON at the end of its reply. Parsing it must wait until the whole text
           * arrives — parsing while streaming would fail when the JSON is only half written.
           *
           * Only pass the text, not reasoning: JSON will not appear in reasoning, and mixing it in
           * could misclassify a sentence like "I plan to output a crew plan" as a plan.
           *
           * Use a window event instead of having the adapter return the plan directly:
           * the adapter's contract is "produce message content"; it should not know Crew exists.
           * The event lets the Chat component subscribe itself, keeping the boundary clear. */
          window.dispatchEvent(
            new CustomEvent('anser:chat-complete', { detail: { text: answerText(blocks) } }),
          )
          return
        }

        // No new data: suspend and wait for the next event to wake up.
        await new Promise<void>((resolve) => {
          wake = resolve
        })
      }
    } finally {
      offDelta()
      offThinking()
      offTool()
      offDone()
      offError()
      window.removeEventListener(CHAT_QUESTIONS_CHANGED_EVENT, onQuestionsChanged)
      options.abortSignal.removeEventListener('abort', onAbort)
    }
  },
  }
}
