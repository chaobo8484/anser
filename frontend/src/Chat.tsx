import { AssistantRuntimeProvider, useLocalRuntime } from '@assistant-ui/react'
import { Events } from '@wailsio/runtime'
import {
  CircleCheck,
  CircleSlash,
  CircleX,
  Loader2,
  Trash2,
} from 'lucide-react'
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react'
import { ChatService, WorkspaceService } from '../bindings/anser'
import type {
  ChatHistoryMessage,
  ChatSession as ChatSessionInfo,
} from '../bindings/anser/models'
import { BuildContext, ConversationContext } from './build-context'
import { AgentIcon, type AgentIconName } from './components/ui/agent-icon'
import { BuildPickers } from './build-pickers'
import { historyToInitialMessages } from './chat-history'
import { useBuildSelection } from './build-selection'
import { Thread } from './components/assistant-ui/elements/thread.aui'
import { ArcTooltip, ArcTooltipProvider } from './components/arc/tooltip/tooltip'
import { HoldToConfirmIconButton } from './components/arc/hold-to-confirm/hold-to-confirm'
import {
  CHAT_QUESTIONS_CHANGED_EVENT,
  createWailsChatAdapter,
} from './chat-runtime'
import {
  CHAT_QUESTION_EVENT,
  ChatQuestionCard,
  type ChatHistoryQuestion,
  type ChatQuestionPayload,
} from './chat-question'
import type { UiCopy } from './ui-copy'
import {
  announceWorkspaceChanged,
  WORKSPACE_CHANGED_EVENT,
} from './workspace-events'

/**
 * Build page.
 *
 * One input box serves two purposes, distinguished by two buttons:
 *
 *   Enter / Send button  -> normal chat (via ChatService, single ACP session)
 *   "Split into Crew"    -> treat the input as a goal and hand it to the planner to break down and run
 *
 * Why not have the input auto-detect intent: that would require the model to classify first,
 * adding a round trip and uncertainty, and the user could not undo it. Two buttons are an explicit
 * declaration -- whichever the user presses is what runs, with no guessing.
 *
 * Why the crew button is not in the title bar: it consumes the input box content,
 * so it belongs with the input box. Putting it elsewhere would suggest it reads something else.
 */

/** Selectable coding agent. */
export interface AgentChoice {
  id: string
  name: string
}

/* The agent list is no longer hardcoded in the frontend: it comes from Go's `ListAgents()`, because only
 * the backend knows which ACP bridges are installed (`opencode acp` / `claude-agent-acp` /
 * `codex-acp`) and which command lines they actually execute. If hardcoded, users could select
 * an agent that is not installed and then get an obscure ACP error. */

/**
 * Shared Build page state: agent + model.
 *
 * Why context instead of props: `ComposerExtra` is a component slot passed to assistant-ui's
 * `Thread`, and Thread decides where and when to render it -- we cannot inject props there.
 * Context is the only way to pass Chat's state in without breaking the Thread component table.
 *
 * Agent and model must live together: the model list **belongs to** a specific agent (Claude uses
 * `opus`, Codex uses `gpt-6-luna[high]`, opencode uses `magpie/...`), so switching agents must
 * switch the model too.
 */

/**
 * Generates a local Anser conversation id.
 *
 * A new chat has no backend record before the first send, but we generate the id up front and pass it to ChatRuntime:
 * otherwise activeID would only update after Send returns a session id, and changing the key midway would rebuild
 * the whole runtime that is streaming, making the answer disappear.
 */
function newConversationID(): string {
  const rand = Math.random().toString(36).slice(2, 10)
  return `conv-${Date.now().toString(36)}-${rand}`
}

/** Workspace path comparison: ignores separator direction and Windows case differences. */
function normalizeWorkspacePath(path: string): string {
  return path.trim().replace(/\\/g, '/').replace(/\/+$/, '').toLowerCase()
}

export default function Chat({
  copy,
  visible = true,
}: {
  copy: UiCopy
  /** Whether the Build page is in the foreground. Stays mounted while hidden; returning should show the latest messages. */
  visible?: boolean
}) {
  /* History session list.
   *
   * Data comes from OpenCode's own session store (`session/list`), but it only shows sessions that
   * Anser created itself -- records of sessions the user chatted in via the terminal with opencode,
   * temporary e2e test sessions, and crew node sessions must not mix in even if the working directory matches
   * (see Go's chatSessionStore).
   *
   * `activeID` is the currently open Anser conversation id. A new chat also generates a local
   * `conv-...` id up front (only persisted on the backend at first send), so switching agents or models
   * does not need to rebuild the runtime and one conversation's timeline stays continuous.
   */
  const [sessions, setSessions] = useState<ChatSessionInfo[]>([])
  const [activeID, setActiveID] = useState(() => newConversationID())
  /* Opened sessions stay mounted for the life of this run (hidden, not unmounted): when switching sessions
   * assistant-ui does not detach/abort the current runtime, so a streaming reply keeps receiving events in
   * the background; switching back shows the full process instead of a reload interrupted midway. */
  const [views, setViews] = useState<Array<{ id: string; fresh: boolean }>>(
    () => [{ id: activeID, fresh: true }],
  )
  const [listLoading, setListLoading] = useState(true)
  const [deletingID, setDeletingID] = useState<string | null>(null)
  // Incremented when clicking the current history session again so the conversation view scrolls back to the bottom.
  const [scrollRequest, setScrollRequest] = useState(0)

  /* The real agent / model / effort state lives in build-selection: the Crew sidebar's "build"
   * input also shows the same pickers, and both pages must read the same values. */
  const {
    agents,
    agent,
    onAgent: selectAgent,
    models,
    model,
    onModel: selectModel,
    modelsLoading,
    efforts,
    effort,
    onEffort: selectEffort,
    effortLoading,
    ready: selectionReady,
  } = useBuildSelection()

  // Refresh the list. Called once when the page opens; also after switching agents or sending a message.
  const sessionsRequestRef = useRef(0)
  const refreshSessions = useCallback(() => {
    const req = sessionsRequestRef.current + 1
    sessionsRequestRef.current = req
    setListLoading(true)
    ChatService.ListChatSessions()
      .then((list) => {
        if (sessionsRequestRef.current !== req) return
        setSessions((list ?? []) as unknown as ChatSessionInfo[])
      })
      .catch(() => {
        if (sessionsRequestRef.current === req) setSessions([])
      })
      .finally(() => {
        if (sessionsRequestRef.current === req) setListLoading(false)
      })
  }, [])

  /* The initial list must wait until the selection has been synced to Go: otherwise refreshing on an agent switch
   * would race with the async SetAgent and the UI would get the previous agent's session list. */
  const initialSessionsLoadedRef = useRef(false)
  useEffect(() => {
    if (!selectionReady || agents.length === 0) return
    if (initialSessionsLoadedRef.current) return
    if (!agent || !agents.some((a) => a.id === agent && a.available)) return
    initialSessionsLoadedRef.current = true
    refreshSessions()
  }, [agents, agent, refreshSessions, selectionReady])

  /* Refresh the session list once after switching agents -- this logic used to live in selectAgent;
   * now the picker state has moved to build-selection. */
  useEffect(() => {
    if (!initialSessionsLoadedRef.current) return
    refreshSessions()
  }, [agent, refreshSessions])

  // Refresh the history list whenever session run status changes (start / complete / fail / stop),
  // so each session's status hint on the left updates in real time.
  useEffect(() => {
    const off = Events.On('anser:chat:status', () => {
      refreshSessions()
    })
    return () => {
      off()
    }
  }, [refreshSessions])

  const buildValue = useMemo(
    () => ({
      agents,
      agent,
      onAgent: selectAgent,
      models,
      model,
      onModel: selectModel,
      modelsLoading,
      efforts,
      effort,
      onEffort: selectEffort,
      effortLoading,
    }),
    [
      agents,
      agent,
      selectAgent,
      models,
      model,
      selectModel,
      modelsLoading,
      efforts,
      effort,
      selectEffort,
      effortLoading,
    ],
  )

  /* Switch to a history session.
   *
   * The history list spans workspaces: if this session belongs to another workspace, switch to its
   * workspace first and then load the history; the switch from opening a session in the list is not treated as
   * a manual workspace switch that clears the current session.
   *
   * Show an overlay while loading. When clicking A->B quickly or clicking "New chat" during loading, an old
   * request may arrive late; use an incrementing request id to drop stale results, otherwise old session
   * messages could overwrite the current selection or even put history into an empty "New chat". */
  const historyRequestRef = useRef(0)
  const currentWorkspaceRef = useRef('')
  const pendingSessionWorkspaceRef = useRef(false)
  const statusTimersRef = useRef<Map<string, number>>(new Map())

  useEffect(() => {
    const timers = statusTimersRef.current
    return () => {
      for (const timer of timers.values()) window.clearTimeout(timer)
      timers.clear()
    }
  }, [])

  useEffect(() => {
    WorkspaceService.Current()
      .then((path) => {
        if (path) currentWorkspaceRef.current = path
      })
      .catch(() => {})
  }, [])

  const dismissSessionStatus = useCallback((id: string) => {
    setSessions((prev) =>
      prev.map((item) => (item.id === id ? { ...item, status: '' } : item)),
    )
    void ChatService.DismissChatStatus(id)
  }, [])

  const scheduleStatusDismiss = useCallback(
    (id: string) => {
      const timers = statusTimersRef.current
      const previous = timers.get(id)
      if (previous !== undefined) window.clearTimeout(previous)
      const timer = window.setTimeout(() => {
        timers.delete(id)
        dismissSessionStatus(id)
      }, 3000)
      timers.set(id, timer)
    },
    [dismissSessionStatus],
  )

  const openSession = useCallback(
    (id: string) => {
      if (!id) return
      const target = sessions.find((s) => s.id === id)
      // Any status marker (running / done / failed / stopped) fades away 3s after opening its session.
      if ((target?.status ?? '').trim()) {
        scheduleStatusDismiss(id)
      }
      if (id === activeID) {
        // When this session is already open, treat it as re-entering: scroll to the latest reply at the bottom.
        setScrollRequest((n) => n + 1)
        return
      }
      const req = historyRequestRef.current + 1
      historyRequestRef.current = req
      const sessionWorkdir = (target?.workdir ?? '').trim()

      void (async () => {
        if (
          sessionWorkdir &&
          normalizeWorkspacePath(sessionWorkdir) !==
            normalizeWorkspacePath(currentWorkspaceRef.current)
        ) {
          pendingSessionWorkspaceRef.current = true
          try {
            await WorkspaceService.Open(sessionWorkdir)
            currentWorkspaceRef.current = sessionWorkdir
            announceWorkspaceChanged(sessionWorkdir)
          } catch (err: unknown) {
            console.warn('切换会话工作区失败:', err)
          } finally {
            pendingSessionWorkspaceRef.current = false
          }
        }
        if (historyRequestRef.current !== req) return

        // Sessions opened before keep their original runtime (possibly still streaming); just bring them to the foreground.
        setViews((prev) =>
          prev.some((v) => v.id === id)
            ? prev
            : [...prev, { id, fresh: false }],
        )
        setActiveID(id)
      })()
    },
    [activeID, sessions, dismissSessionStatus, scheduleStatusDismiss],
  )

  /* New chat: clear the current view and return to the empty state.
   *
   * Do not create the session in advance -- OpenCode creates a session on the first prompt,
   * and creating an empty one ahead of time would leave a contentless record in the list. */
  const newChat = useCallback(() => {
    historyRequestRef.current += 1
    const id = newConversationID()
    setViews((prev) => [...prev, { id, fresh: true }])
    setActiveID(id)
  }, [])

  /* Refresh the session rail when this turn's reply completes. */
  useEffect(() => {
    const onComplete = () => {
      /* After this turn ends, Anser's own session has already landed in OpenCode and been
       * registered (see Go's chatSessionStore); refresh the list so the new session appears immediately.
       * Without a refresh the user would have to switch away and back to see it. */
      refreshSessions()
    }
    window.addEventListener('anser:chat-complete', onComplete)
    return () => window.removeEventListener('anser:chat-complete', onComplete)
  }, [refreshSessions])

  // Delete session: the backend deletes the Anser session record and the frontend cleans up the list; if the deleted
  // session is the currently open one, return to the empty new-chat state.
  const deleteSession = useCallback(
    async (id: string) => {
      if (deletingID) return
      setDeletingID(id)
      try {
        await ChatService.DeleteConversation(id)
        setSessions((previous) => previous.filter((s) => s.id !== id))
        setViews((previous) => previous.filter((v) => v.id !== id))
        if (id === activeID) {
          newChat()
        }
        refreshSessions()
      } catch (err: unknown) {
        console.warn('删除会话失败:', err)
      } finally {
        setDeletingID(null)
      }
    },
    [activeID, deletingID, newChat, refreshSessions],
  )

  /* Workspace switch.
   *
   * The history list is now cross-workspace (Go's ListChatSessions returns all conversations),
   * so on a manual workspace switch the list stays visible and just refreshes once; the current conversation view returns to
   * a new chat. If this switch was triggered by "opening a history session from another workspace",
   * skip the reset and let openSession open the target session. */
  useEffect(() => {
    const onWorkspaceChanged = (ev: Event) => {
      const path = (ev as CustomEvent<{ path?: string }>).detail?.path
      if (path) currentWorkspaceRef.current = path
      if (pendingSessionWorkspaceRef.current) return
      setViews([])
      newChat()
      refreshSessions()
    }
    window.addEventListener(WORKSPACE_CHANGED_EVENT, onWorkspaceChanged)
    return () =>
      window.removeEventListener(WORKSPACE_CHANGED_EVENT, onWorkspaceChanged)
  }, [newChat, refreshSessions])

  return (
    <div className="chat-shell chat-shell--with-history">
      <BuildContext.Provider value={buildValue}>
        <ChatHistoryRail
          sessions={sessions}
          activeID={activeID}
          loading={listLoading}
          onNew={newChat}
          onOpen={openSession}
          onDismissStatus={dismissSessionStatus}
          onDelete={deleteSession}
          deletingID={deletingID}
        />
        <div className="chat-shell__main">
          {views.map((view) => (
            <div
              key={view.id}
              className="chat-session"
              hidden={view.id !== activeID}
            >
              <ConversationContext.Provider value={view.id}>
                <ChatSession
                  conversationID={view.id}
                  freshlyCreated={view.fresh}
                  copy={copy}
                  sourceAgent={agent}
                  sourceModel={model}
                  visible={visible && view.id === activeID}
                  scrollRequest={view.id === activeID ? scrollRequest : 0}
                />
              </ConversationContext.Provider>
            </div>
          ))}
        </div>
      </BuildContext.Provider>
    </div>
  )
}

/**
 * Single conversation view: load history first, then mount ChatRuntime once loaded.
 *
 * Each opened conversation keeps its own view; switching conversations only shows/hides and does not unmount
 * a generating runtime. fresh means a locally created, not-yet-persisted conversation, which can mount
 * directly with empty history.
 */
function ChatSession({
  conversationID,
  freshlyCreated,
  copy,
  sourceAgent,
  sourceModel,
  visible,
  scrollRequest,
}: {
  conversationID: string
  freshlyCreated: boolean
  copy: UiCopy
  sourceAgent: string
  sourceModel: string
  visible: boolean
  scrollRequest: number
}) {
  const [history, setHistory] = useState<ChatHistoryMessage[] | null>(
    freshlyCreated ? [] : null,
  )

  useEffect(() => {
    if (freshlyCreated) return
    let alive = true
    setHistory(null)
    ChatService.LoadChatHistory(conversationID)
      .then((msgs) => {
        if (!alive) return
        setHistory((msgs ?? []) as unknown as ChatHistoryMessage[])
      })
      .catch((err: unknown) => {
        if (!alive) return
        console.warn('加载历史失败:', err)
        setHistory([])
      })
    return () => {
      alive = false
    }
  }, [conversationID, freshlyCreated])

  if (history === null) {
    return (
      <div className="chat-shell__thread">
        <div className="chat-shell__history-mask">
          <Loader2 className="size-5 animate-spin" />
          <span>正在加载历史…</span>
        </div>
      </div>
    )
  }

  return (
    <ChatRuntime
      conversationID={conversationID}
      history={history}
      copy={copy}
      sourceAgent={sourceAgent}
      sourceModel={sourceModel}
      visible={visible}
      scrollRequest={scrollRequest}
    />
  )
}

/**
 * Chat runtime.
 *
 * Each conversation view stays mounted for the life of this run; initialMessages is read only when the
 * runtime is first created. Switching back to an old conversation reuses its timeline and streaming state.
 */
function ChatRuntime({
  conversationID,
  history,
  copy,
  sourceAgent,
  sourceModel,
  visible,
  scrollRequest,
}: {
  conversationID: string
  history: ChatHistoryMessage[]
  copy: UiCopy
  sourceAgent: string
  sourceModel: string
  visible: boolean
  scrollRequest: number
}) {
  /* useLocalRuntime is a hook and must be called unconditionally at component top level.
   *
   * It used to be wrapped in useMemo, which made hooks disappear on the second render and threw
   * error #300, blanking the screen. useLocalRuntime itself already guarantees that repeated calls
   * return the same runtime, so useMemo is not needed here. */
  const sourceRef = useRef({ agent: sourceAgent, model: sourceModel })
  sourceRef.current = { agent: sourceAgent, model: sourceModel }
  /* Questions answered live in this turn: written into assistant message metadata so the receipt card stays in the message stream,
   * matching the "Asked N questions · Answered" seen when reopening a history conversation. */
  const liveQuestionsRef = useRef<ChatHistoryQuestion[]>([])
  const adapter = useMemo(
    () =>
      createWailsChatAdapter(
        conversationID,
        () => sourceRef.current,
        () => liveQuestionsRef.current,
        () => {
          liveQuestionsRef.current = []
        },
      ),
    [conversationID],
  )
  const runtime = useLocalRuntime(adapter, {
    initialMessages: useMemo(() => historyToInitialMessages(history), [history]),
  })

  /* Agent follow-up questions (ACP elicitation/create): opencode's question tool sends
   * questions first and waits for answers. The card lives in the message stream (below the timeline); after submission Go
   * passes the answer back to the agent to continue the current turn. When leaving the conversation, unanswered questions are
   * closed as canceled so the old agent does not keep waiting. */
  const [question, setQuestion] = useState<ChatQuestionPayload | null>(null)
  const questionRef = useRef<ChatQuestionPayload | null>(null)
  useEffect(() => {
    const off = Events.On(CHAT_QUESTION_EVENT, (ev) => {
      const d = ev.data as ChatQuestionPayload
      if (!d?.id || !Array.isArray(d.questions) || d.questions.length === 0) return
      if (d.conversationId && d.conversationId !== conversationID) return
      const prev = questionRef.current
      if (prev && prev.id !== d.id) {
        void ChatService.AnswerChatQuestion(prev.id, 'cancel', '{}').catch(() => {})
      }
      questionRef.current = d
      setQuestion(d)
    })
    return () => {
      off()
      const pending = questionRef.current
      questionRef.current = null
      if (pending) {
        void ChatService.AnswerChatQuestion(pending.id, 'cancel', '{}').catch(() => {})
      }
    }
  }, [conversationID])

  const answerQuestion = useCallback(
    async (
      action: 'accept' | 'cancel',
      answers?: Record<string, string | string[]>,
    ) => {
      const current = questionRef.current
      if (!current) return
      try {
        await ChatService.AnswerChatQuestion(
          current.id,
          action,
          action === 'accept' ? JSON.stringify(answers ?? {}) : '{}',
        )
      } catch (err: unknown) {
        console.warn('提交问题回答失败:', err)
        // On submit failure keep QuestionFlow open with the error; on skip failure just dismiss the card.
        if (action === 'accept') throw err
      }
      if (questionRef.current?.id === current.id) {
        questionRef.current = null
        setQuestion(null)
      }
      if (action !== 'accept') return

      // Write this question and its answers into the current assistant message metadata: the card stays below the message stream
      // as in history conversations (live receipt expanded), instead of vanishing after 2.6 seconds.
      const answerMap: Record<string, string[]> = {}
      const toValues = (raw: string | string[] | undefined): string[] => {
        const list = Array.isArray(raw) ? raw : typeof raw === 'string' ? [raw] : []
        return list.map((value) => value.trim()).filter(Boolean)
      }
      for (const q of current.questions) {
        const values = [
          ...toValues(answers?.[q.id]),
          ...toValues(q.customId ? answers?.[q.customId] : undefined),
        ]
        if (values.length > 0) answerMap[q.id] = values
      }
      const record: ChatHistoryQuestion = {
        id: current.id,
        questions: current.questions,
        answers: answerMap,
        live: true,
      }
      liveQuestionsRef.current = [...liveQuestionsRef.current, record]
      window.dispatchEvent(
        new CustomEvent(CHAT_QUESTIONS_CHANGED_EVENT, {
          detail: { conversationID },
        }),
      )
    },
    [conversationID],
  )

  const threadRef = useRef<HTMLDivElement>(null)

  // The question card appears at the end of the message stream (below the timeline); scroll to the bottom to keep it visible.
  useEffect(() => {
    if (!question || !visible) return
    const threadEl = threadRef.current
    const viewport = threadEl?.querySelector<HTMLElement>(
      '[data-slot="aui_thread-viewport"]',
    )
    if (!viewport) return
    let raf2 = 0
    const scrollToLatest = () => {
      viewport.scrollTop = viewport.scrollHeight
    }
    scrollToLatest()
    const raf1 = requestAnimationFrame(() => {
      scrollToLatest()
      raf2 = requestAnimationFrame(scrollToLatest)
    })
    const timer = window.setTimeout(scrollToLatest, 120)
    return () => {
      cancelAnimationFrame(raf1)
      cancelAnimationFrame(raf2)
      window.clearTimeout(timer)
    }
  }, [question?.id, visible])

  /* When entering a history conversation (or switching back from Crew to Build), show the latest reply at the very bottom.
   *
   * The viewport uses turnAnchor="top", so assistant-ui anchors the last user message at
   * the top, making loading history show that prompt rather than the final reply. Here we force scrolling to the bottom
   * after history renders; then add a few frames and short delays to wait for async content such as code highlighting / suggestion cards
   * to settle the height. Stop interfering as soon as the user interacts in the message area. */
  useEffect(() => {
    if (!visible) return
    const threadEl = threadRef.current
    if (!threadEl) return
    const viewport = threadEl.querySelector<HTMLElement>(
      '[data-slot="aui_thread-viewport"]',
    )
    if (!viewport) return
    let cancelled = false
    const frames: number[] = []
    const timers: number[] = []
    const cancel = () => {
      if (cancelled) return
      cancelled = true
      frames.forEach((id) => cancelAnimationFrame(id))
      timers.forEach((id) => window.clearTimeout(id))
    }
    const scrollToLatest = () => {
      if (cancelled) return
      viewport.scrollTop = viewport.scrollHeight
    }
    scrollToLatest()
    frames.push(
      requestAnimationFrame(() => {
        scrollToLatest()
        frames.push(requestAnimationFrame(scrollToLatest))
      }),
    )
    for (const delay of [40, 120, 260, 480]) {
      timers.push(window.setTimeout(scrollToLatest, delay))
    }
    viewport.addEventListener('wheel', cancel, { passive: true })
    viewport.addEventListener('pointerdown', cancel, { passive: true })
    viewport.addEventListener('touchstart', cancel, { passive: true })
    return () => {
      cancel()
      viewport.removeEventListener('wheel', cancel)
      viewport.removeEventListener('pointerdown', cancel)
      viewport.removeEventListener('touchstart', cancel)
    }
  }, [visible, conversationID, history, scrollRequest])

  const components = useMemo(
    () => ({
      ComposerExtra: BuildPickers,
    }),
    [],
  )

  return (
    <AssistantRuntimeProvider runtime={runtime}>
      <div className="chat-shell__thread" ref={threadRef}>
        <Thread
          components={components}
          sendDisabled={!sourceModel || question !== null}
          afterMessages={
            question ? (
              <ChatQuestionCard
                key={question.id}
                payload={question}
                onSubmit={(answers) => answerQuestion('accept', answers)}
                onCancel={() => answerQuestion('cancel')}
              />
            ) : null
          }
        />
      </div>
    </AssistantRuntimeProvider>
  )
}

/**
 * Left-side history session rail.
 *
 * Why it lives inside chat-shell instead of the app sidebar: history is "this feature's
 * own data" and is not on the same level as the global navigation (Crew / Build / Tasks). Putting it
 * in the global sidebar would make it disappear when navigation switches.
 */
function chatSessionStatusMeta(status: string | undefined) {
  switch ((status ?? '').trim().toLowerCase()) {
    case 'running':
      return {
        label: '正在运行',
        className: 'chat-history__status--running',
        Icon: Loader2,
        spin: true,
      }
    case 'failed':
      return {
        label: '失败',
        className: 'chat-history__status--failed',
        Icon: CircleX,
        spin: false,
      }
    case 'stopped':
      return {
        label: '已停止',
        className: 'chat-history__status--stopped',
        Icon: CircleSlash,
        spin: false,
      }
    case 'done':
      return {
        label: '已完成',
        className: 'chat-history__status--done',
        Icon: CircleCheck,
        spin: false,
      }
    default:
      return null
  }
}

const HISTORY_AGENT_ICON: Record<string, AgentIconName> = {
  opencode: 'opencode',
  claudecode: 'claudecode',
  codex: 'codex',
}

function historyAgentIcon(agentId: string | undefined): AgentIconName {
  return (
    HISTORY_AGENT_ICON[(agentId ?? '').trim().toLowerCase()] ?? 'opencode'
  )
}

function isDismissibleChatStatus(className: string): boolean {
  return (
    className === 'chat-history__status--done' ||
    className === 'chat-history__status--failed' ||
    className === 'chat-history__status--stopped'
  )
}

function ChatHistoryRail({
  sessions,
  activeID,
  loading,
  onNew,
  onOpen,
  onDismissStatus,
  onDelete,
  deletingID,
}: {
  sessions: ChatSessionInfo[]
  activeID: string
  loading: boolean
  onNew: () => void
  onOpen: (id: string) => void
  onDismissStatus: (id: string) => void
  onDelete: (id: string) => void
  deletingID: string | null
}) {
  return (
    <ArcTooltipProvider>
      <aside className="chat-history" aria-label="历史对话">
        <button type="button" className="chat-history__new" onClick={onNew}>
          <span className="chat-history__new-plus" aria-hidden="true">
            +
          </span>
          <span>新对话</span>
        </button>

        <div className="chat-history__list">
          {loading && sessions.length === 0 ? (
            <div className="chat-history__empty">正在读取…</div>
          ) : sessions.length === 0 ? (
            <div className="chat-history__empty">还没有历史对话</div>
          ) : (
            sessions.map((s) => {
              const statusMeta = chatSessionStatusMeta(s.status)
              const StatusIcon = statusMeta?.Icon
              return (
                <div
                  key={s.id}
                  className={`chat-history__item${s.id === activeID ? ' on' : ''}`}
                >
                  <button
                    type="button"
                    className="chat-history__item-main"
                    onClick={() => onOpen(s.id)}
                  >
                    <span className="chat-history__agent-icon" aria-hidden="true">
                      <AgentIcon
                        name={historyAgentIcon(s.agent)}
                        size={14}
                      />
                    </span>
                    <span className="chat-history__title">{s.title}</span>
                  </button>
                  {statusMeta && StatusIcon ? (
                    <ArcTooltip content={statusMeta.label} side="top">
                      <span
                        className={`chat-history__status ${statusMeta.className}`}
                        role={
                          isDismissibleChatStatus(statusMeta.className)
                            ? 'button'
                            : 'img'
                        }
                        tabIndex={
                          isDismissibleChatStatus(statusMeta.className)
                            ? 0
                            : undefined
                        }
                        aria-label={statusMeta.label}
                        onClick={(e) => {
                          if (!isDismissibleChatStatus(statusMeta.className)) {
                            return
                          }
                          e.stopPropagation()
                          onDismissStatus(s.id)
                        }}
                        onKeyDown={(e) => {
                          if (e.key !== 'Enter' && e.key !== ' ') {
                            return
                          }
                          if (!isDismissibleChatStatus(statusMeta.className)) {
                            return
                          }
                          e.preventDefault()
                          onDismissStatus(s.id)
                        }}
                      >
                        <StatusIcon
                          strokeWidth={1.8}
                          className={
                            statusMeta.spin
                              ? 'animate-spin motion-reduce:animate-none'
                              : undefined
                          }
                          aria-hidden="true"
                        />
                      </span>
                    </ArcTooltip>
                  ) : null}
                  <HoldToConfirmIconButton
                    className="chat-history__item-delete"
                    label={`长按删除会话：${s.title}`}
                    hint="长按 1 秒确认删除；键盘可按住空格或回车"
                    duration={1000}
                    icon={
                      <Trash2
                        className="size-3.5"
                        strokeWidth={1.7}
                        aria-hidden="true"
                      />
                    }
                    disabled={deletingID === s.id}
                    onConfirm={() => {
                      void onDelete(s.id)
                    }}
                  />
                </div>
              )
            })
          )}
        </div>
      </aside>
    </ArcTooltipProvider>
  )
}
