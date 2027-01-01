import {
  useEffect,
  useRef,
  useState,
  type PointerEvent as ReactPointerEvent,
} from 'react'
import { AlertCircle, Bug, Loader2, Maximize2, Minimize2, RotateCw, X } from 'lucide-react'

export const CANVAS_DEVTOOLS_WIDTH = 560
export const CANVAS_DEVTOOLS_MIN_HEIGHT = 420
export const CANVAS_DEVTOOLS_GAP = 12

export interface CanvasDevToolsState {
  nodeId: string
  tabId: string
  pageUrl: string
  devtoolsUrl: string
  title: string
  loading: boolean
  error: boolean
}

export interface CanvasDevToolsLabels {
  webDevTools: string
  webDevToolsConnecting: string
  webDevToolsUnavailable: string
  webDevToolsRefresh: string
  webDevToolsClose: string
  webDevToolsMaximize: string
  webDevToolsRestore: string
  webDevToolsRetry: string
}

interface Props {
  labels: CanvasDevToolsLabels
  pageTitle: string
  pageUrl: string
  devtoolsUrl: string
  loading: boolean
  error: boolean
  /** Rendered as a canvas node attached to a web page (no fixed sizing/maximize). */
  attached?: boolean
  onRefresh: () => void
  onClose: () => void
}

const DEFAULT_WIDTH = 760
const DEFAULT_HEIGHT = 480

function hostOf(raw: string): string {
  try {
    return new URL(raw).host
  } catch {
    return raw
  }
}

export default function CanvasDevToolsPanel({
  labels,
  pageTitle,
  pageUrl,
  devtoolsUrl,
  loading,
  error,
  attached = false,
  onRefresh,
  onClose,
}: Props) {
  const [maximized, setMaximized] = useState(false)
  const [frameLoaded, setFrameLoaded] = useState(false)
  const [reloadNonce, setReloadNonce] = useState(0)
  const [size, setSize] = useState({ w: DEFAULT_WIDTH, h: DEFAULT_HEIGHT })
  const panelRef = useRef<HTMLDivElement>(null)
  const resizeRef = useRef<{ x: number; y: number; w: number; h: number } | null>(null)

  useEffect(() => {
    setFrameLoaded(false)
  }, [devtoolsUrl])

  useEffect(() => {
    if (loading) setReloadNonce((n) => n + 1)
  }, [loading])

  const startResize = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (attached || maximized) return
    e.preventDefault()
    e.stopPropagation()
    const panel = panelRef.current
    if (!panel) return
    resizeRef.current = {
      x: e.clientX,
      y: e.clientY,
      w: panel.offsetWidth,
      h: panel.offsetHeight,
    }
    try {
      e.currentTarget.setPointerCapture(e.pointerId)
    } catch {
      // Ignore.
    }
  }

  const moveResize = (e: ReactPointerEvent<HTMLDivElement>) => {
    const drag = resizeRef.current
    if (!drag) return
    const parent = panelRef.current?.parentElement
    const maxW = parent ? parent.clientWidth - 28 : 1600
    const maxH = parent ? parent.clientHeight - 28 : 1200
    const w = Math.max(380, Math.min(maxW, drag.w - (e.clientX - drag.x)))
    const h = Math.max(240, Math.min(maxH, drag.h - (e.clientY - drag.y)))
    setSize({ w, h })
  }

  const endResize = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (!resizeRef.current) return
    resizeRef.current = null
    try {
      e.currentTarget.releasePointerCapture(e.pointerId)
    } catch {
      // Ignore.
    }
  }

  const stop = (e: ReactPointerEvent<HTMLDivElement>) => {
    e.stopPropagation()
  }

  const title = pageTitle.trim() || hostOf(pageUrl)
  const showLoading = loading || (!error && !!devtoolsUrl && !frameLoaded)

  return (
    <div
      ref={panelRef}
      className={`canvas-devtools${attached ? ' canvas-devtools--attached' : ''}${!attached && maximized ? ' is-maximized' : ''}`}
      style={attached || maximized ? undefined : { width: `${size.w}px`, height: `${size.h}px` }}
      data-canvas-ui="devtools"
      onPointerDown={stop}
      onDoubleClick={(e) => e.stopPropagation()}
      onWheel={(e) => e.stopPropagation()}
      onKeyDown={(e) => e.stopPropagation()}
    >
      <div className="canvas-devtools__header" onPointerDown={stop}>
        <div className="canvas-devtools__title">
          <Bug size={13} strokeWidth={2} aria-hidden="true" />
          <span className="canvas-devtools__heading">{labels.webDevTools}</span>
          <span className="canvas-devtools__page" title={pageUrl}>
            {title}
          </span>
        </div>
        <div className="canvas-devtools__actions">
          <button
            type="button"
            className="canvas-devtools__icon-btn"
            title={labels.webDevToolsRefresh}
            aria-label={labels.webDevToolsRefresh}
            onClick={onRefresh}
          >
            <RotateCw size={13} strokeWidth={2} />
          </button>
          {!attached ? (
            <button
              type="button"
              className="canvas-devtools__icon-btn"
              title={maximized ? labels.webDevToolsRestore : labels.webDevToolsMaximize}
              aria-label={maximized ? labels.webDevToolsRestore : labels.webDevToolsMaximize}
              onClick={() => setMaximized((v) => !v)}
            >
              {maximized ? (
                <Minimize2 size={13} strokeWidth={2} />
              ) : (
                <Maximize2 size={13} strokeWidth={2} />
              )}
            </button>
          ) : null}
          <button
            type="button"
            className="canvas-devtools__icon-btn canvas-devtools__close"
            title={labels.webDevToolsClose}
            aria-label={labels.webDevToolsClose}
            onClick={onClose}
          >
            <X size={14} strokeWidth={2} />
          </button>
        </div>
      </div>
      <div className="canvas-devtools__stage">
        {devtoolsUrl ? (
          <iframe
            key={`${devtoolsUrl}-${reloadNonce}`}
            className="canvas-devtools__frame"
            src={devtoolsUrl}
            title={labels.webDevTools}
            allow="clipboard-read; clipboard-write"
            onLoad={() => setFrameLoaded(true)}
          />
        ) : null}
        {showLoading ? (
          <div className="canvas-devtools__overlay" role="status">
            <Loader2 className="canvas-devtools__spinner" size={18} strokeWidth={2} aria-hidden="true" />
            <span>{labels.webDevToolsConnecting}</span>
          </div>
        ) : null}
        {error && !loading ? (
          <div className="canvas-devtools__overlay canvas-devtools__overlay--error" role="alert">
            <AlertCircle size={18} strokeWidth={2} aria-hidden="true" />
            <span>{labels.webDevToolsUnavailable}</span>
            <button
              type="button"
              className="canvas-devtools__retry"
              onClick={onRefresh}
            >
              {labels.webDevToolsRetry}
            </button>
          </div>
        ) : null}
      </div>
      {!attached && !maximized ? (
        <div
          className="canvas-devtools__resize"
          aria-hidden="true"
          onPointerDown={startResize}
          onPointerMove={moveResize}
          onPointerUp={endResize}
          onPointerCancel={endResize}
        />
      ) : null}
    </div>
  )
}
