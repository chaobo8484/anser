import {
  memo,
  useEffect,
  useRef,
  useState,
  type CSSProperties,
  type PointerEvent as ReactPointerEvent,
} from 'react'
import {
  AlertCircle,
  Check,
  Copy,
  Loader2,
  Minus,
  MousePointer2,
  Plus,
  RotateCw,
  Terminal as TerminalIcon,
  Trash2,
} from 'lucide-react'
import { Events } from '@wailsio/runtime'
import { Terminal, type IBuffer, type ILink } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import { WebglAddon } from '@xterm/addon-webgl'
import '@xterm/xterm/css/xterm.css'
import { TerminalService } from '../../bindings/anser'
import { ArcTooltip, ArcTooltipProvider } from '../components/arc/tooltip/tooltip'
import { HoldToConfirmIconButton } from '../components/arc/hold-to-confirm/hold-to-confirm'
import {
  AGENT_ICONS,
  AgentIcon,
  agentIconLabel,
  type AgentIconName,
} from '../components/ui/agent-icon'
import { usePresence } from '../shared/use-presence'
import {
  DEFAULT_OBJECT_SCALE,
  TERMINAL_DEFAULT_HEIGHT,
  TERMINAL_DEFAULT_WIDTH,
  TERMINAL_FONT_SCALE_DEFAULT,
  TERMINAL_FONT_SCALE_MAX,
  TERMINAL_FONT_SCALE_MIN,
  type CanvasResizeDir,
  type CanvasTerminalNode as TerminalNode,
} from './canvas-nodes'
import { clampTerminalFontScale } from './canvas-nodes'

export interface CanvasTerminalLabels {
  addTerminal: string
  webInteract: string
  webInteracting: string
  terminalDoubleClickHint: string
  copy: string
  copied: string
  delete: string
  deleteHint: string
  terminalConnecting: string
  terminalRetry: string
  terminalNew: string
  terminalFontSmaller: string
  terminalFontLarger: string
  terminalFontSize: string
}

interface Props {
  node: TerminalNode
  selected: boolean
  single: boolean
  resizing: boolean
  labels: CanvasTerminalLabels
  interactive: boolean
  zIndex?: number
  onInteractChange: (active: boolean) => void
  onRetryCreate: () => void
  onChangeFontScale: (scale: number) => void
  onBringToFront?: () => void
  onDelete: () => void
  /** Open an http(s) URL from terminal output as a canvas web node. */
  onOpenUrl: (url: string) => void
  onNodePointerDown: (e: ReactPointerEvent<HTMLDivElement>) => void
  onNodePointerMove: (e: ReactPointerEvent<HTMLDivElement>) => void
  onNodePointerUp: (e: ReactPointerEvent<HTMLDivElement>) => void
  onResizeStart: (e: ReactPointerEvent<HTMLDivElement>, dir: CanvasResizeDir) => void
}

const HANDLES: CanvasResizeDir[] = ['n', 's', 'e', 'w', 'ne', 'nw', 'se', 'sw']

const TERMINAL_DATA_EVENT = 'anser:terminal:data'
const TERMINAL_EXIT_EVENT = 'anser:terminal:exit'
const TERMINAL_AGENT_EVENT = 'anser:terminal:agent'
const TERMINAL_TITLE_EVENT = 'anser:terminal:title'

const TERMINAL_AGENT_ICONS = new Set<string>(AGENT_ICONS)

const TERMINAL_URL_RE = /https?:\/\/[^\s"'<>`]+/g

function trimTerminalUrl(raw: string): string {
  let url = raw
  while (/[.,;:!?]$/.test(url)) url = url.slice(0, -1)
  for (const [open, close] of [
    ['(', ')'],
    ['[', ']'],
    ['{', '}'],
  ] as const) {
    while (url.endsWith(close)) {
      const opens = url.split(open).length - 1
      const closes = url.split(close).length - 1
      if (closes > opens) url = url.slice(0, -1)
      else break
    }
  }
  return url
}

function findTerminalLinks(
  buffer: IBuffer,
  lineNumber: number,
  openUrl: (url: string) => void,
): ILink[] {
  const idx = lineNumber - 1
  if (idx < 0 || idx >= buffer.length) return []
  let startIdx = idx
  while (startIdx > 0 && buffer.getLine(startIdx)?.isWrapped) startIdx--
  let endIdx = idx
  while (endIdx + 1 < buffer.length && buffer.getLine(endIdx + 1)?.isWrapped) endIdx++
  const segments: Array<{ line: number; text: string; offset: number }> = []
  let combined = ''
  for (let i = startIdx; i <= endIdx; i++) {
    const line = buffer.getLine(i)
    if (!line) continue
    const text = line.translateToString(true)
    segments.push({ line: i + 1, text, offset: combined.length })
    combined += text
  }
  if (!combined) return []
  const locate = (offset: number) => {
    let last = segments[segments.length - 1]
    if (!last) return { x: 1, y: lineNumber }
    for (const seg of segments) {
      if (offset < seg.offset + seg.text.length) {
        return { x: offset - seg.offset + 1, y: seg.line }
      }
      last = seg
    }
    return { x: last.text.length + 1, y: last.line }
  }
  const links: ILink[] = []
  TERMINAL_URL_RE.lastIndex = 0
  let match: RegExpExecArray | null
  while ((match = TERMINAL_URL_RE.exec(combined)) !== null) {
    const url = trimTerminalUrl(match[0])
    if (!url) continue
    try {
      const parsed = new URL(url)
      if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') continue
    } catch {
      continue
    }
    const startOffset = match.index
    const endOffset = startOffset + url.length - 1
    const start = locate(startOffset)
    const end = locate(endOffset)
    if (start.y > lineNumber || end.y < lineNumber) continue
    links.push({
      range: { start, end },
      text: url,
      decorations: { pointerCursor: true, underline: true },
      activate: (event) => {
        event.preventDefault()
        openUrl(url)
      },
    })
  }
  return links
}

function terminalAgentIcon(agent: string | undefined): AgentIconName | null {
  const id = (agent ?? '').trim().toLowerCase()
  return TERMINAL_AGENT_ICONS.has(id) ? (id as AgentIconName) : null
}

// Hide generic shell titles (e.g. the full powershell.exe path ConPTY reports at
// startup) so the header either shows the agent's own title (opencode sets
// "OC | <session title>") or falls back to the agent name.
function meaningfulTerminalTitle(raw: string | undefined, fallback: string): string {
  const title = (raw ?? '').trim()
  if (!title) return ''
  const lower = title.toLowerCase()
  const fb = fallback.trim().toLowerCase()
  if (fb && lower === fb) return ''
  if (/(^|[\\/])(?:powershell|pwsh|cmd|bash|zsh|sh|fish|wsl)(?:\.exe)?$/i.test(title)) {
    return ''
  }
  if (
    lower === 'windows powershell' ||
    lower === 'command prompt' ||
    lower === '命令提示符' ||
    lower === '管理员: windows powershell'
  ) {
    return ''
  }
  return title
}

interface XtermMouseServiceLike {
  getCoords: (event: MouseEvent, element: HTMLElement, ...rest: unknown[]) => unknown
  getMouseReportCoords: (event: MouseEvent, element: HTMLElement) => unknown
  __anserMouseScaled?: boolean
}

/**
 * xterm.js computes mouse cell coordinates from clientX/Y minus the element's
 * getBoundingClientRect() and divides by the unscaled CSS cell size. The canvas
 * stage applies a CSS transform scale to every node, so without compensation
 * hover/selection/mouse-reporting coordinates drift away from the pointer.
 * Convert the event back to the element's pre-transform coordinate space.
 */
function scaleXtermMouseEvent(event: MouseEvent, element: HTMLElement | undefined): MouseEvent {
  if (!event || !element) return event
  const rect = element.getBoundingClientRect()
  if (!rect.width || !rect.height) return event
  const cs = window.getComputedStyle(element)
  const layoutW = parseFloat(cs.width) || element.offsetWidth
  const layoutH = parseFloat(cs.height) || element.offsetHeight
  if (!layoutW || !layoutH) return event
  const sx = rect.width / layoutW
  const sy = rect.height / layoutH
  if (Math.abs(sx - 1) < 0.0001 && Math.abs(sy - 1) < 0.0001) return event
  const shim = Object.create(event) as MouseEvent
  Object.defineProperty(shim, 'clientX', {
    value: rect.left + (event.clientX - rect.left) / sx,
  })
  Object.defineProperty(shim, 'clientY', {
    value: rect.top + (event.clientY - rect.top) / sy,
  })
  return shim
}

function patchXtermMouseScale(term: Terminal) {
  const core = (
    term as unknown as { _core?: { _mouseService?: Partial<XtermMouseServiceLike> } }
  )._core
  const svc = core?._mouseService as XtermMouseServiceLike | undefined
  if (
    !svc ||
    typeof svc.getCoords !== 'function' ||
    typeof svc.getMouseReportCoords !== 'function' ||
    svc.__anserMouseScaled
  ) {
    return
  }
  const getCoords = svc.getCoords.bind(svc)
  svc.getCoords = (event, element, ...rest) =>
    getCoords(scaleXtermMouseEvent(event, element), element, ...rest)
  const getMouseReportCoords = svc.getMouseReportCoords.bind(svc)
  svc.getMouseReportCoords = (event, element) =>
    getMouseReportCoords(scaleXtermMouseEvent(event, element), element)
  svc.__anserMouseScaled = true
}

type TerminalStatus = 'connecting' | 'ready' | 'exited' | 'error'

function base64ToBytes(b64: string): Uint8Array {
  const bin = atob(b64)
  const out = new Uint8Array(bin.length)
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i)
  return out
}

function errorText(err: unknown): string {
  const raw = String(err instanceof Error ? err.message : err)
  return raw.replace(/^Error:\s*/i, '').trim() || '终端使用失败'
}

function CanvasTerminalNode({
  node,
  selected,
  single,
  resizing,
  labels,
  interactive,
  zIndex,
  onInteractChange,
  onRetryCreate,
  onChangeFontScale,
  onBringToFront,
  onDelete,
  onOpenUrl,
  onNodePointerDown,
  onNodePointerMove,
  onNodePointerUp,
  onResizeStart,
}: Props) {
  const rootRef = useRef<HTMLDivElement>(null)
  const xtermHostRef = useRef<HTMLDivElement>(null)
  const termRef = useRef<Terminal | null>(null)
  const fitRef = useRef<FitAddon | null>(null)
  const activeIdRef = useRef<string | undefined>(undefined)
  const attachedRef = useRef(false)
  const nextSeqRef = useRef(0)
  const pendingEventsRef = useRef<Array<{ data: string; seq: number }>>([])
  const autoRetryRef = useRef<string | null>(null)
  const lastResizeRef = useRef('')
  const rafRef = useRef(0)

  const onRetryCreateRef = useRef(onRetryCreate)
  onRetryCreateRef.current = onRetryCreate
  const onOpenUrlRef = useRef(onOpenUrl)
  onOpenUrlRef.current = onOpenUrl
  const interactiveRef = useRef(interactive)
  interactiveRef.current = interactive
  const fontScale = node.fontScale ?? TERMINAL_FONT_SCALE_DEFAULT
  const fontScaleRef = useRef(fontScale)
  fontScaleRef.current = fontScale
  const onChangeFontScaleRef = useRef(onChangeFontScale)
  onChangeFontScaleRef.current = onChangeFontScale

  const [status, setStatus] = useState<TerminalStatus>('connecting')
  const [error, setError] = useState('')
  const [agent, setAgent] = useState('')
  const [termTitle, setTermTitle] = useState('')
  const [copied, setCopied] = useState(false)
  const copyTimerRef = useRef(0)

  const toolPresence = usePresence(selected && single, 180)
  const interactingPresence = usePresence(interactive, 180)

  // Create the real xterm emulator once per node mount.
  useEffect(() => {
    const host = xtermHostRef.current
    if (!host) return
    const isWindows =
      typeof navigator !== 'undefined' && /win/i.test(navigator.platform)
    const term = new Terminal({
      cursorBlink: false,
      cursorStyle: 'block',
      cursorInactiveStyle: 'block',
      allowTransparency: false,
      fontFamily: "'Cascadia Mono', 'Cascadia Code', Consolas, 'Courier New', monospace",
      fontSize: 13,
      fontWeight: '400',
      fontWeightBold: '700',
      letterSpacing: 0,
      lineHeight: 1,
      scrollback: 5000,
      customGlyphs: true,
      drawBoldTextInBrightColors: true,
      // ConPTY needs xterm's Windows heuristics for correct TUI/alternate-screen
      // redraws and scrollback behavior.
      windowsPty: isWindows
        ? { backend: 'conpty', buildNumber: 22631 }
        : undefined,
      linkHandler: {
        activate: (event, text) => {
          event.preventDefault()
          onOpenUrlRef.current(text)
        },
      },
      theme: {
        background: '#0b0d11',
        foreground: '#d7dde5',
        cursor: '#38bdf8',
        cursorAccent: '#071018',
        selectionBackground: '#264f78',
        black: '#1e2228',
        red: '#ff6b6b',
        green: '#7ee787',
        yellow: '#e3b341',
        blue: '#79b8ff',
        magenta: '#d2a8ff',
        cyan: '#76e3ea',
        white: '#d7dde5',
        brightBlack: '#6e7681',
        brightRed: '#ff8a8a',
        brightGreen: '#9be9a8',
        brightYellow: '#f0c674',
        brightBlue: '#a5d6ff',
        brightMagenta: '#e2c5ff',
        brightCyan: '#a1f0f5',
        brightWhite: '#ffffff',
      },
    })
    const fit = new FitAddon()
    term.loadAddon(fit)
    term.open(host)
    patchXtermMouseScale(term)
    const linkProviderDisposable = term.registerLinkProvider({
      provideLinks: (bufferLineNumber, callback) => {
        const links = findTerminalLinks(term.buffer.active, bufferLineNumber, (url) => {
          onOpenUrlRef.current(url)
        })
        callback(links.length ? links : undefined)
      },
    })
    // Prefer the WebGL renderer for full-screen TUI apps (opencode/Claude Code/
    // htop etc): far fewer DOM repaints and crisper cell/background rendering.
    // Fall back to xterm's DOM renderer when WebGL is unavailable.
    let webgl: WebglAddon | null = null
    try {
      webgl = new WebglAddon()
      webgl.onContextLoss(() => {
        try {
          webgl?.dispose()
        } catch {
          // Ignore.
        }
        webgl = null
      })
      term.loadAddon(webgl)
    } catch {
      webgl = null
    }
    termRef.current = term
    fitRef.current = fit
    const dataDisposable = term.onData((data) => {
      const id = activeIdRef.current
      if (!id) return
      void TerminalService.Write(id, data).catch(() => {})
    })
    return () => {
      dataDisposable.dispose()
      linkProviderDisposable.dispose()
      try {
        webgl?.dispose()
      } catch {
        // Ignore.
      }
      term.dispose()
      termRef.current = null
      fitRef.current = null
    }
  }, [])

  // Subscribe to backend PTY output / exit events once.
  useEffect(() => {
    const offData = Events.On(TERMINAL_DATA_EVENT, (ev) => {
      const payload = ev.data as { id?: string; data?: string; seq?: number } | null
      if (!payload || payload.id !== activeIdRef.current || !payload.data) return
      const seq = Number(payload.seq ?? 0)
      if (!attachedRef.current) {
        pendingEventsRef.current.push({ data: payload.data, seq })
        return
      }
      if (seq < nextSeqRef.current) return
      const bytes = base64ToBytes(payload.data)
      termRef.current?.write(bytes)
      nextSeqRef.current = seq + bytes.length
    })
    const offExit = Events.On(TERMINAL_EXIT_EVENT, (ev) => {
      const payload = ev.data as { id?: string; code?: number } | null
      if (!payload || payload.id !== activeIdRef.current) return
      if (attachedRef.current) {
        setStatus('exited')
        setError(`终端进程已退出${typeof payload.code === 'number' ? ` (${payload.code})` : ''}`)
      }
    })
    const offAgent = Events.On(TERMINAL_AGENT_EVENT, (ev) => {
      const payload = ev.data as { id?: string; agent?: string } | null
      if (!payload || payload.id !== activeIdRef.current) return
      setAgent(payload.agent || '')
    })
    const offTitle = Events.On(TERMINAL_TITLE_EVENT, (ev) => {
      const payload = ev.data as { id?: string; title?: string } | null
      if (!payload || payload.id !== activeIdRef.current) return
      setTermTitle(payload.title || '')
    })
    return () => {
      offData()
      offExit()
      offAgent()
      offTitle()
    }
  }, [])

  // Attach to the PTY session, replay buffered history and flush queued events.
  useEffect(() => {
    const term = termRef.current
    const sessionId = node.sessionId
    activeIdRef.current = sessionId
    attachedRef.current = false
    nextSeqRef.current = 0
    pendingEventsRef.current = []
    lastResizeRef.current = ''
    setAgent('')
    setTermTitle('')
    if (!sessionId) {
      term?.reset()
      if (node.error) {
        setStatus('error')
        setError(node.error)
      } else {
        setError('')
        setStatus('connecting')
      }
      return
    }
    if (node.error) {
      setStatus('error')
      setError(node.error)
      return
    }
    let alive = true
    setError('')
    setStatus('connecting')
    void TerminalService.Attach(sessionId)
      .then((snap) => {
        if (!alive || activeIdRef.current !== sessionId) return
        const el = termRef.current
        if (!el) return
        el.reset()
        setAgent(snap?.agent || '')
        setTermTitle(snap?.title || '')
        if (snap?.history) el.write(base64ToBytes(snap.history))
        nextSeqRef.current = Number(snap?.seq ?? 0)
        attachedRef.current = true
        const pending = pendingEventsRef.current
        pendingEventsRef.current = []
        pending.sort((a, b) => a.seq - b.seq)
        for (const item of pending) {
          if (item.seq < nextSeqRef.current) continue
          const bytes = base64ToBytes(item.data)
          el.write(bytes)
          nextSeqRef.current = item.seq + bytes.length
        }
        if (snap?.exited) {
          setStatus('exited')
          setError(
            `终端进程已退出${
              typeof snap.exitCode === 'number' && snap.exitCode !== 0
                ? ` (${snap.exitCode})`
                : ''
            }`,
          )
        } else {
          setStatus('ready')
        }
        // Initial fit + notify PTY of dimensions.
        requestAnimationFrame(() => {
          if (!alive) return
          try {
            fitRef.current?.fit()
          } catch {
            // Ignore.
          }
          const cols = el.cols
          const rows = el.rows
          if (cols > 0 && rows > 0) {
            lastResizeRef.current = `${cols}x${rows}`
            void TerminalService.Resize(sessionId, cols, rows).catch(() => {})
          }
          if (interactiveRef.current) el.focus()
        })
      })
      .catch((err: unknown) => {
        if (!alive || activeIdRef.current !== sessionId) return
        // A persisted session may not exist after an app restart: create a new
        // PTY once for this session id.
        if (autoRetryRef.current !== sessionId) {
          autoRetryRef.current = sessionId
          onRetryCreateRef.current()
          return
        }
        setStatus('error')
        setError(errorText(err))
      })
    return () => {
      alive = false
    }
  }, [node.sessionId, node.error])

  // Keep xterm fitted, and scale the header/font with the canvas node size.
  useEffect(() => {
    const root = rootRef.current
    if (!root) return
    const apply = () => {
      const w = root.offsetWidth || 1
      const h = root.offsetHeight || 1
      const scale =
        Math.min(
          2.4,
          Math.max(
            0.65,
            Math.sqrt((w * h) / (TERMINAL_DEFAULT_WIDTH * TERMINAL_DEFAULT_HEIGHT)),
          ),
        ) * DEFAULT_OBJECT_SCALE
      root.style.setProperty('--canvas-terminal-scale', String(scale))
      const term = termRef.current
      const fit = fitRef.current
      if (!term || !fit) return
      const fontSize = Math.max(
        6,
        Math.min(
          80,
          Math.round(13 * scale * (node.fontScale ?? TERMINAL_FONT_SCALE_DEFAULT)),
        ),
      )
      if ((term.options.fontSize ?? 13) !== fontSize) {
        term.options.fontSize = fontSize
      }
      try {
        fit.fit()
      } catch {
        // Ignore; host may be hidden.
      }
      const id = activeIdRef.current
      if (id && term.cols > 0 && term.rows > 0) {
        const key = `${term.cols}x${term.rows}`
        if (key !== lastResizeRef.current) {
          lastResizeRef.current = key
          void TerminalService.Resize(id, term.cols, term.rows).catch(() => {})
        }
      }
    }
    const schedule = () => {
      if (rafRef.current) return
      rafRef.current = requestAnimationFrame(() => {
        rafRef.current = 0
        apply()
      })
    }
    apply()
    if (typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(schedule)
    observer.observe(root)
    return () => {
      observer.disconnect()
      if (rafRef.current) {
        cancelAnimationFrame(rafRef.current)
        rafRef.current = 0
      }
    }
  }, [node.id, node.fontScale])

  // Ctrl +/- changes the terminal font size while the terminal is in input mode.
  useEffect(() => {
    if (!interactive) return
    const onKey = (ev: KeyboardEvent) => {
      if (!(ev.ctrlKey || ev.metaKey) || ev.altKey) return
      const key = ev.key
      let factor = 0
      if (key === '+' || key === '=' || ev.code === 'NumpadAdd') factor = 1.1
      else if (key === '-' || key === '_' || ev.code === 'NumpadSubtract') factor = 1 / 1.1
      if (!factor) return
      ev.preventDefault()
      ev.stopPropagation()
      const cur = fontScaleRef.current
      const next = clampTerminalFontScale(cur * factor)
      if (next !== cur) onChangeFontScaleRef.current(next)
    }
    window.addEventListener('keydown', onKey, true)
    return () => window.removeEventListener('keydown', onKey, true)
  }, [interactive])

  // Focus xterm only while the node is interactive; leaving interactive mode
  // drops focus so canvas keyboard shortcuts work again.
  useEffect(() => {
    const term = termRef.current
    if (!term) return
    if (interactive) {
      const raf = requestAnimationFrame(() => term.focus())
      return () => cancelAnimationFrame(raf)
    }
    term.blur()
  }, [interactive])

  // Let xterm scroll its own viewport while interactive instead of zooming the
  // canvas (the viewport wheel listener is native and bubble-phase).
  useEffect(() => {
    const root = rootRef.current
    if (!root || !interactive) return
    const onWheel = (ev: WheelEvent) => {
      const target = ev.target as HTMLElement | null
      if (target?.closest('.canvas-terminal__body')) ev.stopPropagation()
    }
    root.addEventListener('wheel', onWheel)
    return () => root.removeEventListener('wheel', onWheel)
  }, [interactive])

  useEffect(
    () => () => {
      window.clearTimeout(copyTimerRef.current)
    },
    [],
  )

  const toggleInteract = () => onInteractChange(!interactive)

  const onCopyOutput = () => {
    const term = termRef.current
    if (!term) return
    let text = term.getSelection()
    if (!text) {
      term.selectAll()
      text = term.getSelection()
      term.clearSelection()
    }
    if (!text) return
    void navigator.clipboard
      ?.writeText(text)
      .then(() => {
        setCopied(true)
        window.clearTimeout(copyTimerRef.current)
        copyTimerRef.current = window.setTimeout(() => setCopied(false), 1500)
      })
      .catch(() => {})
  }

  const initialScale =
    Math.min(
      2.4,
      Math.max(
        0.65,
        Math.sqrt(
          (Math.max(1, node.w) * Math.max(1, node.h)) /
            (TERMINAL_DEFAULT_WIDTH * TERMINAL_DEFAULT_HEIGHT),
        ),
      ),
    ) * DEFAULT_OBJECT_SCALE
  const fontSizePx = Math.max(
    6,
    Math.min(80, Math.round(13 * initialScale * fontScale)),
  )
  const adjustFontScale = (factor: number) => {
    const next = clampTerminalFontScale(fontScale * factor)
    if (next !== fontScale) onChangeFontScale(next)
  }
  const style = {
    transform: `translate(${node.x}px, ${node.y}px)`,
    width: `${node.w}px`,
    height: `${node.h}px`,
    zIndex,
    '--canvas-terminal-scale': initialScale,
  } as CSSProperties

  const dotState =
    status === 'error' || status === 'exited'
      ? 'error'
      : status === 'connecting'
        ? 'loading'
        : 'ready'
  const agentIcon = terminalAgentIcon(agent)
  const agentName = agentIcon ? agentIconLabel(agentIcon) : ''
  const agentTitle = agentIcon
    ? meaningfulTerminalTitle(termTitle, node.title || node.cwd || '')
    : ''
  const terminalHeaderTitle = agentIcon
    ? agentTitle || agentName
    : node.title || labels.addTerminal
  const showOverlay =
    !node.sessionId && status !== 'error'
      ? 'connecting'
      : status === 'error' && (!node.sessionId || node.error)
        ? 'error'
        : null

  return (
    <div
      ref={rootRef}
      className={`canvas-text canvas-terminal${selected ? ' selected' : ''}${resizing ? ' resizing' : ''}${interactive ? ' canvas-terminal--interactive' : ''}`}
      style={style}
      data-node-id={node.id}
      onPointerDown={(e) => {
        if (
          interactive &&
          (e.target as HTMLElement | null)?.closest?.('.canvas-terminal__body')
        ) {
          e.stopPropagation()
          onBringToFront?.()
          return
        }
        onNodePointerDown(e)
      }}
      onPointerMove={onNodePointerMove}
      onPointerUp={onNodePointerUp}
      onPointerCancel={onNodePointerUp}
      onDoubleClick={(e) => {
        e.stopPropagation()
        if (
          interactive &&
          (e.target as HTMLElement | null)?.closest?.('.canvas-terminal__body')
        ) {
          return
        }
        toggleInteract()
      }}
    >
      {toolPresence.mounted && (
        <ArcTooltipProvider>
          <div
            className="canvas-tool-shelf"
            data-state={toolPresence.state}
            onPointerDown={(e) => {
              e.preventDefault()
              e.stopPropagation()
            }}
          >
            {agentIcon ? (
              <div className="canvas-tool canvas-terminal__agent-tool">
                <ArcTooltip content={agentName} side="top">
                  <span className="canvas-terminal__agent-tool-icon">
                    <AgentIcon name={agentIcon} size={16} title={agentName} />
                  </span>
                </ArcTooltip>
              </div>
            ) : null}
            <div className="canvas-tool">
            <ArcTooltip content={labels.webInteract} side="top">
              <button
                type="button"
                className={`canvas-size canvas-size--icon canvas-terminal__interact${interactive ? ' is-active' : ''}`}
                aria-label={labels.webInteract}
                aria-pressed={interactive}
                onClick={toggleInteract}
              >
                <MousePointer2 size={14} strokeWidth={2} />
                {interactingPresence.mounted ? (
                  <span
                    className="canvas-terminal__interact-label"
                    data-state={interactingPresence.state}
                  >
                    {labels.webInteracting}
                  </span>
                ) : null}
              </button>
            </ArcTooltip>
            <ArcTooltip content={labels.terminalNew} side="top">
              <button
                type="button"
                className="canvas-size canvas-size--icon"
                aria-label={labels.terminalNew}
                onClick={onRetryCreate}
              >
                <RotateCw size={14} strokeWidth={2} />
              </button>
            </ArcTooltip>
            <ArcTooltip content={copied ? labels.copied : labels.copy} side="top">
              <button
                type="button"
                className={`canvas-size canvas-size--icon${copied ? ' copied' : ''}`}
                aria-label={copied ? labels.copied : labels.copy}
                onClick={onCopyOutput}
              >
                <span
                  key={copied ? 'check' : 'copy'}
                  className={`canvas-size__icon${copied ? ' canvas-size__icon--anim' : ''}`}
                >
                  {copied ? <Check size={14} strokeWidth={2} /> : <Copy size={14} strokeWidth={2} />}
                </span>
              </button>
            </ArcTooltip>
            <span className="canvas-size-sep" aria-hidden="true" />
            <ArcTooltip content={labels.deleteHint} side="top">
              <span className="canvas-hold-wrap">
                <HoldToConfirmIconButton
                  className="canvas-size canvas-size--icon canvas-size--danger canvas-hold"
                  label={labels.delete}
                  hint={labels.deleteHint}
                  duration={700}
                  icon={<Trash2 size={14} strokeWidth={2} aria-hidden="true" />}
                  onConfirm={onDelete}
                />
              </span>
            </ArcTooltip>
            </div>
          </div>
        </ArcTooltipProvider>
      )}

      <div
        className="canvas-terminal__card"
        onDoubleClick={(e) => {
          e.stopPropagation()
          if (
            interactive &&
            (e.target as HTMLElement | null)?.closest?.('.canvas-terminal__body')
          ) {
            return
          }
          toggleInteract()
        }}
      >
        <div
          className="canvas-terminal__header"
          onPointerDown={(e) => e.stopPropagation()}
        >
          {agentIcon ? (
            <AgentIcon
              name={agentIcon}
              size={14}
              className="canvas-terminal__agent-icon"
              title={terminalHeaderTitle}
            />
          ) : (
            <TerminalIcon size={13} strokeWidth={2} aria-hidden="true" />
          )}
          <span className="canvas-terminal__title" title={terminalHeaderTitle}>
            {terminalHeaderTitle}
          </span>
          {node.cwd ? (
            <span className="canvas-terminal__pane" title={node.cwd}>
              {node.cwd}
            </span>
          ) : null}
          <span
            className="canvas-terminal__font"
            onPointerDown={(e) => e.stopPropagation()}
            onDoubleClick={(e) => e.stopPropagation()}
          >
            <button
              type="button"
              className="canvas-terminal__font-btn"
              aria-label={labels.terminalFontSmaller}
              title={labels.terminalFontSmaller}
              disabled={fontScale <= TERMINAL_FONT_SCALE_MIN + 0.0001}
              onClick={() => adjustFontScale(1 / 1.1)}
            >
              <Minus size={11} strokeWidth={2} aria-hidden="true" />
            </button>
            <button
              type="button"
              className="canvas-terminal__font-btn"
              aria-label={labels.terminalFontLarger}
              title={labels.terminalFontLarger}
              disabled={fontScale >= TERMINAL_FONT_SCALE_MAX - 0.0001}
              onClick={() => adjustFontScale(1.1)}
            >
              <Plus size={11} strokeWidth={2} aria-hidden="true" />
            </button>
            <span
              className="canvas-terminal__font-size"
              title={labels.terminalFontSize}
              aria-live="polite"
            >
              Aa {fontSizePx}px
            </span>
          </span>
          <span
            className="canvas-terminal__dot"
            data-state={dotState}
            title={error || node.error || labels.addTerminal}
            aria-label={error || node.error || labels.addTerminal}
          />
        </div>
        <div className="canvas-terminal__body">
          <div ref={xtermHostRef} className="canvas-terminal__xterm" />
          {!interactive ? <div className="canvas-terminal__veil" aria-hidden="true" /> : null}
          {showOverlay ? (
            <div
              className="canvas-terminal__status"
              role={showOverlay === 'error' ? 'alert' : 'status'}
            >
              {showOverlay === 'error' ? (
                <>
                  <AlertCircle size={18} strokeWidth={1.8} aria-hidden="true" />
                  <span className="canvas-terminal__error">
                    {node.error || error || labels.terminalRetry}
                  </span>
                  <div className="canvas-terminal__actions">
                    <button
                      type="button"
                      className="canvas-terminal__btn"
                      onPointerDown={(e) => e.stopPropagation()}
                      onClick={onRetryCreate}
                    >
                      {labels.terminalNew}
                    </button>
                  </div>
                </>
              ) : (
                <>
                  <Loader2 className="canvas-terminal__spin" size={16} strokeWidth={2} />
                  <span>{labels.terminalConnecting}</span>
                </>
              )}
            </div>
          ) : null}
        </div>
      </div>

      {selected && !interactive ? (
        <div className="canvas-terminal__interact-hint" role="note">
          {labels.terminalDoubleClickHint}
        </div>
      ) : null}

      {selected &&
        single &&
        !interactive &&
        HANDLES.map((dir) => (
          <div
            key={dir}
            className={`canvas-title__handle canvas-terminal__handle canvas-title__handle--${dir}`}
            onPointerDown={(e) => onResizeStart(e, dir)}
          />
        ))}
    </div>
  )
}

export default memo(CanvasTerminalNode, (prev, next) => {
  return (
    prev.node === next.node &&
    prev.selected === next.selected &&
    prev.single === next.single &&
    prev.resizing === next.resizing &&
    prev.labels === next.labels &&
    prev.interactive === next.interactive &&
    prev.zIndex === next.zIndex
  )
})
