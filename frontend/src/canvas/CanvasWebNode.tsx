import { memo, useEffect, useRef, useState, type PointerEvent as ReactPointerEvent } from 'react'
import {
  AlertCircle,
  ArrowRight,
  Bug,
  Check,
  ChevronLeft,
  ChevronRight,
  Copy,
  ExternalLink,
  Globe,
  Leaf,
  Link as LinkIcon,
  Loader2,
  MousePointer2,
  Pencil,
  Plus,
  RotateCw,
  Trash2,
  X,
} from 'lucide-react'
import { ArcTooltip, ArcTooltipProvider } from '../components/arc/tooltip/tooltip'
import { HoldToConfirmIconButton } from '../components/arc/hold-to-confirm/hold-to-confirm'
import CanvasDevToolsPanel, {
  CANVAS_DEVTOOLS_MIN_HEIGHT,
  CANVAS_DEVTOOLS_WIDTH,
  type CanvasDevToolsLabels,
  type CanvasDevToolsState,
} from './CanvasDevToolsPanel'
import { usePresence } from '../shared/use-presence'
import {
  CANVAS_BASE_ZOOM,
  DEFAULT_OBJECT_SCALE,
  WEB_DEFAULT_HEIGHT,
  WEB_MIN_WIDTH,
  buildSiteProxyUrl,
  newWebTab,
  normalizeWebNavigateUrl,
  type CanvasResizeDir,
  type CanvasWebNode as WebNode,
  type CanvasWebTab,
} from './canvas-nodes'

export interface CanvasWebLabels {
  edit: string
  copy: string
  copied: string
  delete: string
  deleteHint: string
  webPlaceholder: string
  webUrl: string
  webOpen: string
  webRetry: string
  webLoading: string
  webInteract: string
  webDoubleClickHint: string
  webNoEmbed: string
  webInteracting: string
  webTabs: string
  newTab: string
  refreshTab: string
  closeTab: string
  backTab: string
  forwardTab: string
  stopTab: string
  webSleeping: string
  webSleepingHint: string
  webDisableSleep: string
  webEnableSleep: string
}

interface Props {
  node: WebNode
  selected: boolean
  single: boolean
  editing: boolean
  selectAll: boolean
  resizing: boolean
  copySignal: number
  labels: CanvasWebLabels
  zIndex?: number
  /** Local reverse-proxy origin used to embed sites that forbid iframing. */
  proxyBase: string
  /** True when iframes load real upstream URLs through the local browser proxy. */
  networkProxy: boolean
  /** True when this web group is interactive (accepts pointer input). */
  interactive: boolean
  /** One of the few most recently used pages: kept live like Chrome's active tabs. */
  keepWarm: boolean
  onToggleDisableSleep: () => void
  onInteractChange: (active: boolean) => void
  onSelect: () => void
  onStartEdit: () => void
  onSubmitUrl: (url: string) => void
  onCancelEdit: () => void
  onOpen: () => void
  onDelete: () => void
  onSelectWebTab: (tabId: string) => void
  onAddWebTab: (url?: string) => void
  onCloseWebTab: (tabId: string) => void
  onWebNavigate: (url: string, tabId?: string) => void
  onWebMeta: (meta: { title?: string; favicon?: string }, tabId?: string) => void
  /** Open the in-canvas DevTools panel for this web node. */
  onOpenDevTools: () => void
  /** Open the Wails app-shell DevTools (F12 when not operating a web node). */
  onOpenAppDevTools: () => void
  /** Notify the canvas when a proxied tab page has (re)loaded so DevTools can re-attach. */
  onWebFrameReady: (tabId: string) => void
  /** Attached in-canvas DevTools state for this web node (bound to its lifetime). */
  devTools?: CanvasDevToolsState
  devToolsLabels: CanvasDevToolsLabels
  onRefreshDevTools: () => void
  onCloseDevTools: () => void
  onNodePointerDown: (e: ReactPointerEvent<HTMLDivElement>) => void
  onNodePointerMove: (e: ReactPointerEvent<HTMLDivElement>) => void
  onNodePointerUp: (e: ReactPointerEvent<HTMLDivElement>) => void
  onResizeStart: (e: ReactPointerEvent<HTMLDivElement>, dir: CanvasResizeDir) => void
}

const HANDLES: CanvasResizeDir[] = ['n', 's', 'e', 'w', 'ne', 'nw', 'se', 'sw']

/** Chrome-like idle hibernation: only pages untouched for a long time sleep. */
const HIBERNATE_IDLE_MS = 5 * 60_000
/** Old restored pages get a short grace to paint before freezing after launch. */
const COLD_START_GRACE_MS = 10_000

function hostOf(raw: string): string {
  try {
    return new URL(raw).hostname.replace(/^www\./, '')
  } catch {
    return raw
  }
}

function frameSrc(raw: string): string {
  return /^https?:\/\//i.test(raw) ? raw : `https://${raw}`
}

function proxyUrlFor(raw: string, base: string): string {
  return buildSiteProxyUrl(frameSrc(raw), base)
}

// Search-engine home pages refuse iframe framing (X-Frame-Options / CSP) and
// some stale nodes lack the embeddable flag, so always route them via the
// local proxy; results pages with a query keep the normal embeddable check.
const SEARCH_ENGINE_HOST_RE = /(^|\.)(bing\.com|google\.[a-z.]+|baidu\.com|duckduckgo\.com|sogou\.com|so\.com|yandex\.com|ya\.ru)$/i

function isSearchEngineUrl(raw: string): boolean {
  try {
    return SEARCH_ENGINE_HOST_RE.test(new URL(frameSrc(raw)).hostname)
  } catch {
    return false
  }
}

function isSearchEngineHome(raw: string): boolean {
  try {
    const u = new URL(frameSrc(raw))
    if (!SEARCH_ENGINE_HOST_RE.test(u.hostname)) return false
    const q =
      u.searchParams.get('q') ??
      u.searchParams.get('wd') ??
      u.searchParams.get('query') ??
      u.searchParams.get('text') ??
      ''
    if (q.trim()) return false
    const path = u.pathname.replace(/\/+$/, '') || '/'
    return (
      path === '/' ||
      path === '/search' ||
      path === '/s' ||
      path === '/web' ||
      path === '/html' ||
      path === '/lite'
    )
  } catch {
    return false
  }
}

function CanvasWebNode({
  node,
  selected,
  single,
  editing,
  selectAll,
  resizing,
  copySignal,
  labels,
  zIndex,
  proxyBase,
  networkProxy,
  interactive,
  keepWarm,
  onToggleDisableSleep,
  onInteractChange,
  onSelect,
  onStartEdit,
  onSubmitUrl,
  onCancelEdit,
  onOpen,
  onDelete,
  onSelectWebTab,
  onAddWebTab,
  onCloseWebTab,
  onWebNavigate,
  onWebMeta,
  onOpenDevTools,
  onOpenAppDevTools,
  onWebFrameReady,
  devTools,
  devToolsLabels,
  onRefreshDevTools,
  onCloseDevTools,
  onNodePointerDown,
  onNodePointerMove,
  onNodePointerUp,
  onResizeStart,
}: Props) {
  const [copied, setCopied] = useState(false)
  const copyTimer = useRef(0)
  const [draft, setDraft] = useState(node.url)
  const inputRef = useRef<HTMLInputElement>(null)
  const addressInputRef = useRef<HTMLInputElement>(null)
  const iframeElsRef = useRef<Map<string, HTMLIFrameElement>>(new Map())
  const doneRef = useRef(false)
  const [thumbFailed, setThumbFailed] = useState(false)
  const [editorFocused, setEditorFocused] = useState(false)
  const [reloadNonces, setReloadNonces] = useState<Record<string, number>>({})
  const [frameLoadingByTab, setFrameLoadingByTab] = useState<Record<string, boolean>>({})
  const [frameSrcByTab, setFrameSrcByTab] = useState<Record<string, string>>({})
  const bridgeReadyTabsRef = useRef<Set<string>>(new Set())
  const internalNavSrcByTabRef = useRef<Map<string, string>>(new Map())
  const activeFrameTabIdRef = useRef('')
  const tabUrlsRef = useRef<Map<string, string>>(new Map())
  const frameRefCallbacksRef = useRef<Map<string, (el: HTMLIFrameElement | null) => void>>(
    new Map(),
  )
  const rootRef = useRef<HTMLDivElement>(null)
  const [hibernated, setHibernated] = useState(false)
  const hibernatedRef = useRef(false)
  const lastActivityRef = useRef(
    performance.now() - (HIBERNATE_IDLE_MS - COLD_START_GRACE_MS),
  )
  const activityMountedRef = useRef(false)
  const setHibernatedSafe = (next: boolean) => {
    if (hibernatedRef.current === next) return
    hibernatedRef.current = next
    setHibernated(next)
  }
  const notePageActivity = () => {
    lastActivityRef.current = performance.now()
    setHibernatedSafe(false)
  }

  useEffect(() => () => window.clearTimeout(copyTimer.current), [])

  useEffect(() => {
    setThumbFailed(false)
  }, [node.image])

  // Proxied pages report navigations via postMessage; same-tab navigation
  // updates the active tab, while target=_blank opens a new tab.
  const onWebNavigateRef = useRef(onWebNavigate)
  onWebNavigateRef.current = onWebNavigate
  const onAddWebTabRef = useRef(onAddWebTab)
  onAddWebTabRef.current = onAddWebTab
  const onWebMetaRef = useRef(onWebMeta)
  onWebMetaRef.current = onWebMeta
  const onOpenDevToolsRef = useRef(onOpenDevTools)
  onOpenDevToolsRef.current = onOpenDevTools
  const onOpenAppDevToolsRef = useRef(onOpenAppDevTools)
  onOpenAppDevToolsRef.current = onOpenAppDevTools
  const onWebFrameReadyRef = useRef(onWebFrameReady)
  onWebFrameReadyRef.current = onWebFrameReady
  const onRefreshDevToolsRef = useRef(onRefreshDevTools)
  onRefreshDevToolsRef.current = onRefreshDevTools
  const onCloseDevToolsRef = useRef(onCloseDevTools)
  onCloseDevToolsRef.current = onCloseDevTools
  const onDeleteRef = useRef(onDelete)
  onDeleteRef.current = onDelete
  const interactiveRef = useRef(interactive)
  interactiveRef.current = interactive
  const [devToolsWidth, setDevToolsWidth] = useState<number | null>(null)
  const [devToolsHeight, setDevToolsHeight] = useState<number | null>(null)
  const devToolsResizeRef = useRef<{
    dir: 'e' | 's' | 'se'
    startX: number
    startY: number
    startW: number
    startH: number
    inv: number
  } | null>(null)
  const proxyBaseRef = useRef(proxyBase)
  proxyBaseRef.current = proxyBase
  const networkProxyRef = useRef(networkProxy)
  networkProxyRef.current = networkProxy
  const nodeUrlRef = useRef(node.url)
  nodeUrlRef.current = node.url
  // "Disable sleep" keeps the page live permanently; an open DevTools panel
  // also holds the page awake for debugging.
  const keepAwake = !!node.disableSleep || !!devTools
  const postToTab = (tabId: string, message: unknown) => {
    try {
      iframeElsRef.current.get(tabId)?.contentWindow?.postMessage(message, '*')
    } catch {
      // Ignore.
    }
  }
  const syncFrameState = (tabId?: string) => {
    const ids = tabId ? [tabId] : Array.from(iframeElsRef.current.keys())
    const activeId = activeFrameTabIdRef.current
    const dark = document.documentElement.classList.contains('dark')
    for (const id of ids) {
      postToTab(id, {
        type: 'anser-web-sleep',
        frozen: hibernatedRef.current || id !== activeId,
      })
      postToTab(id, { type: 'anser-web-theme', dark })
    }
  }
  useEffect(() => {
    const onMessage = (e: MessageEvent) => {
      let sourceTabId = ''
      for (const [tabId, el] of iframeElsRef.current) {
        if (el.contentWindow === e.source) {
          sourceTabId = tabId
          break
        }
      }
      if (!sourceTabId) return
      const data = e.data as {
        type?: string
        url?: string
        title?: string
        favicon?: string
        action?: string
        loaded?: boolean
      } | null
      if (!data || typeof data.type !== 'string') return
      if (data.type === 'anser-web-bridge-ready') {
        bridgeReadyTabsRef.current.add(sourceTabId)
        syncFrameState(sourceTabId)
        onWebFrameReadyRef.current(sourceTabId)
        return
      }
      if (data.type === 'anser-web-meta') {
        onWebMetaRef.current({ title: data.title, favicon: data.favicon }, sourceTabId)
        return
      }
      if (data.type === 'anser-web-hotkey') {
        if (sourceTabId !== activeFrameTabIdRef.current) return
        if (data.action === 'delete-node') {
          e.preventDefault()
          onDeleteRef.current()
        } else if (data.action === 'open-devtools') {
          e.preventDefault()
          if (interactiveRef.current) onOpenDevToolsRef.current()
          else onOpenAppDevToolsRef.current()
        }
        return
      }
      if (typeof data.url !== 'string') return
      if (data.type === 'anser-web-navigate' || data.type === 'anser-web-open-tab') {
        // Never let a reported URL point at the local proxy origin (127.0.0.1).
        const url = normalizeWebNavigateUrl(
          data.url,
          proxyBaseRef.current,
          tabUrlsRef.current.get(sourceTabId) || nodeUrlRef.current,
        )
        if (!url) return
        if (data.type === 'anser-web-navigate') {
          // Reports with loaded=true come from the bridge of the document that
          // actually loaded inside this tab's iframe (navigation, redirect,
          // form submit, SPA history). Keep the iframe's old src prop so React
          // does not reload it again; only update the tab URL/address bar.
          if (data.loaded === true) {
            const pageSrc = proxyBaseRef.current
              ? proxyUrlFor(url, proxyBaseRef.current)
              : networkProxyRef.current
                ? frameSrc(url)
                : ''
            if (pageSrc) internalNavSrcByTabRef.current.set(sourceTabId, pageSrc)
          }
          onWebNavigateRef.current(url, sourceTabId)
          if (typeof data.title === 'string' || typeof data.favicon === 'string') {
            onWebMetaRef.current({ title: data.title, favicon: data.favicon }, sourceTabId)
          }
        } else {
          onAddWebTabRef.current(url)
        }
      }
    }
    window.addEventListener('message', onMessage)
    return () => window.removeEventListener('message', onMessage)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])
  // Mirror the app's light/dark theme into all proxied tab iframes so scrollbars
  // and native form controls in embedded pages follow dark mode too.
  useEffect(() => {
    const root = document.documentElement
    const post = () => {
      const dark = root.classList.contains('dark')
      for (const el of iframeElsRef.current.values()) {
        try {
          el.contentWindow?.postMessage({ type: 'anser-web-theme', dark }, '*')
        } catch {
          // Ignore.
        }
      }
    }
    const observer = new MutationObserver(post)
    observer.observe(root, { attributes: true, attributeFilter: ['class'] })
    return () => observer.disconnect()
  }, [])
  // Presence keeps the "使用中" label mounted until its exit animation finishes.
  const interactingPresence = usePresence(interactive, 180)

  const flashCopied = () => {
    setCopied(true)
    window.clearTimeout(copyTimer.current)
    copyTimer.current = window.setTimeout(() => setCopied(false), 1500)
  }

  const lastCopySignalRef = useRef(copySignal)
  useEffect(() => {
    if (copySignal === lastCopySignalRef.current) return
    lastCopySignalRef.current = copySignal
    if (copySignal > 0) flashCopied()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [copySignal])

  const copyUrl = () => {
    const clip = navigator.clipboard
    if (!clip || !node.url) return
    void clip
      .writeText(node.url)
      .then(flashCopied)
      .catch(() => {})
  }

  // Empty web nodes stay in the URL input state until a link is entered.
  const effectiveEditing = editing || !node.url
  // Presence keeps the floating action pill mounted through its pop-out animation;
  // while editing, the same pill stays available with the actions that still apply.
  const toolPresence = usePresence(selected && single, 180)

  // Address editing is only available while operating the page; leaving
  // interactive mode drops focus so the bar cannot be typed into or submitted.
  useEffect(() => {
    if (interactive) return
    setEditorFocused(false)
    if (addressInputRef.current && document.activeElement === addressInputRef.current) {
      addressInputRef.current.blur()
    }
  }, [interactive])

  // Restore the original floating creation/editing bar above the header when
  // effectiveEditing is true (pencil button / newly created / empty web node).
  useEffect(() => {
    if (!effectiveEditing) return
    doneRef.current = false
    setDraft(node.url)
    const id = requestAnimationFrame(() => {
      const el = inputRef.current
      if (!el) return
      el.focus()
      if (selectAll) el.select()
    })
    return () => cancelAnimationFrame(id)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [effectiveEditing, node.id])

  // Follow tab switches, in-page navigation and preview URL normalization while
  // the user is not actively typing in either URL input.
  useEffect(() => {
    const active = document.activeElement
    if ((inputRef.current && active === inputRef.current) || (addressInputRef.current && active === addressInputRef.current)) {
      return
    }
    doneRef.current = false
    setDraft(node.url)
  }, [node.url])

  const submitDraft = () => {
    if (doneRef.current) return
    const value = draft.trim()
    if (!value) {
      doneRef.current = false
      setDraft(node.url)
      return
    }
    doneRef.current = true
    onSubmitUrl(value)
    inputRef.current?.blur()
    addressInputRef.current?.blur()
  }

  const cancelDraft = () => {
    doneRef.current = true
    setDraft(node.url)
    inputRef.current?.blur()
    addressInputRef.current?.blur()
    if (editing || !node.url) onCancelEdit()
  }

  const style = {
    transform: `translate(${node.x}px, ${node.y}px)`,
    width: `${node.w}px`,
    height: `${node.h ?? WEB_DEFAULT_HEIGHT}px`,
    minWidth: `${WEB_MIN_WIDTH}px`,
    zIndex,
  }

  const status = node.status ?? (node.url ? 'ready' : 'empty')
  const tabs: CanvasWebTab[] =
    node.tabs && node.tabs.length
      ? node.tabs
      : [
          newWebTab({
            id: node.activeTabId ?? 'active',
            url: node.url,
            status: node.status ?? (node.url ? 'ready' : 'empty'),
            ...(node.title ? { title: node.title } : {}),
            ...(node.favicon ? { favicon: node.favicon } : {}),
            ...(node.siteName ? { siteName: node.siteName } : {}),
          }),
        ]
  const activeTabId =
    node.activeTabId && tabs.some((tab) => tab.id === node.activeTabId)
      ? node.activeTabId
      : tabs[0]!.id
  // When adding a new tab, its URL is still empty. Keep the previous tab's
  // page mounted underneath the floating editor so the page stays continuously
  // visible while the new URL is being typed.
  const fallbackTab =
    !node.url && tabs.length > 1
      ? [...tabs].reverse().find((tab) => tab.id !== activeTabId && !!tab.url)
      : undefined
  const contentUrl = node.url || fallbackTab?.url || ''
  const contentTabId = node.url ? activeTabId : fallbackTab?.id ?? activeTabId
  const contentEmbeddable = node.url ? node.embeddable : fallbackTab?.embeddable
  const contentDescription = node.url ? node.description : fallbackTab?.description
  const contentImage = node.url ? node.image : fallbackTab?.image
  // With a local proxy available, route every page through it so links and
  // window.open stay inside the web card / tab group (the proxy injects a
  // head script that also redirects cross-origin fetch/XHR through itself).
  // Without a proxy (Vite browser preview), fall back to direct embeds.
  const wantsProxy =
    contentEmbeddable === false || isSearchEngineUrl(contentUrl) || isSearchEngineHome(contentUrl)
  const useProxy = !!proxyBase && !!contentUrl
  // In browser-proxy mode (real upstream origins) the local proxy strips
  // framing headers, so every http(s) page can be embedded directly.
  const canEmbed =
    networkProxy || useProxy || !wantsProxy || contentEmbeddable !== false

  // ---- Page hibernation ----------------------------------------------------
  // Chrome-style policy: the three most recently used pages always stay live;
  // only a web page that has not been touched for a long time is frozen in
  // place. Its iframe stays mounted and visible (same page, scroll position and
  // DOM state) while the injected handler pauses rAF, timers, CSS/Web
  // animations, media and transitions. Interacting wakes the exact same page
  // instantly without reloading. "Disable sleep" and an open DevTools panel
  // also keep a page fully live.
  // Note: on the next paint we keep any active interactive page awake; the
  // cold-start grace applies only to pages restored from a previous session.
  // (see below)
  useEffect(() => {
    if (!activityMountedRef.current) {
      activityMountedRef.current = true
      return
    }
    lastActivityRef.current = performance.now()
  }, [selected, interactive, editing, keepAwake])

  useEffect(() => {
    if (!selected) return
    if (!hibernatedRef.current) return
    lastActivityRef.current = performance.now()
    setHibernatedSafe(false)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selected])

  useEffect(() => {
    if (keepWarm || keepAwake || interactive || editing) {
      setHibernatedSafe(false)
      return
    }
    if (!contentUrl || !canEmbed) {
      setHibernatedSafe(false)
      return
    }
    if (hibernated) return
    let cancelled = false
    let timer = 0
    const schedule = (delay: number) => {
      if (cancelled) return
      timer = window.setTimeout(() => {
        if (cancelled) return
        // Pointer activity inside the page may have happened while this timer
        // was pending; re-check the idle window before actually freezing.
        const remaining = HIBERNATE_IDLE_MS - (performance.now() - lastActivityRef.current)
        if (remaining > 250) {
          schedule(remaining)
          return
        }
        setHibernatedSafe(true)
      }, Math.max(0, delay))
    }
    schedule(HIBERNATE_IDLE_MS - (performance.now() - lastActivityRef.current))
    return () => {
      cancelled = true
      window.clearTimeout(timer)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [
    keepWarm,
    keepAwake,
    interactive,
    editing,
    contentUrl,
    canEmbed,
    hibernated,
    selected,
  ])

  // Keep every tab's iframe mounted at the same time. Switching tabs only
  // toggles an is-active class instead of remounting/reloading the page.
  activeFrameTabIdRef.current = contentTabId
  const nextTabUrls = new Map<string, string>()
  for (const tab of tabs) nextTabUrls.set(tab.id, tab.url || '')
  tabUrlsRef.current = nextTabUrls

  const frameTabs = tabs
    .filter((tab) => !!tab.url)
    .map((tab) => {
      const tabUrl = tab.url || ''
      const tabWantsProxy =
        tab.embeddable === false || isSearchEngineUrl(tabUrl) || isSearchEngineHome(tabUrl)
      const tabUseProxy = !!proxyBase && !!tabUrl
      const tabCanEmbed =
        networkProxy || tabUseProxy || !tabWantsProxy || tab.embeddable !== false
      const baseSrc = tabUseProxy
        ? proxyUrlFor(tabUrl, proxyBase)
        : tabUrl
          ? frameSrc(tabUrl)
          : ''
      return {
        tab,
        useProxy: tabUseProxy,
        canEmbed: tabCanEmbed,
        baseSrc,
        src: frameSrcByTab[tab.id] ?? baseSrc,
        key: `${tab.id}-${reloadNonces[tab.id] ?? 0}`,
        title: tab.title || hostOf(tabUrl),
      }
    })
    .filter((frame) => frame.canEmbed && !!frame.baseSrc)

  // Per-tab iframe src state: internal same-site navigations keep the old src
  // (the iframe already navigated itself), external navigations update src.
  useEffect(() => {
    const desired: Record<string, string> = {}
    for (const tab of tabs) {
      if (!tab.url) continue
      const tabWantsProxy =
        tab.embeddable === false || isSearchEngineUrl(tab.url) || isSearchEngineHome(tab.url)
      const tabUseProxy = !!proxyBase && !!tab.url
      const tabCanEmbed =
        networkProxy || tabUseProxy || !tabWantsProxy || tab.embeddable !== false
      if (!tabCanEmbed) continue
      const src = tabUseProxy ? proxyUrlFor(tab.url, proxyBase) : frameSrc(tab.url)
      if (src) desired[tab.id] = src
    }
    setFrameSrcByTab((prev) => {
      const next: Record<string, string> = {}
      let changed = false
      for (const [id, src] of Object.entries(desired)) {
        const marker = internalNavSrcByTabRef.current.get(id)
        if (marker && marker === src) {
          // The iframe already navigated itself in-place. Keep the old src prop
          // until the node URL really changes externally; clearing the marker
          // after the first match would make the next metadata-driven render
          // write the same src prop and reload the page.
          const existing = prev[id]
          next[id] = existing ?? src
          if (existing === undefined) changed = true
          continue
        }
        if (marker) internalNavSrcByTabRef.current.delete(id)
        next[id] = src
        if (prev[id] !== src) changed = true
      }
      if (Object.keys(prev).some((id) => !(id in next))) changed = true
      return changed ? next : prev
    })
  }, [tabs, proxyBase, networkProxy])

  const prevFrameSrcRef = useRef<Record<string, string>>({})
  useEffect(() => {
    const previous = prevFrameSrcRef.current
    const changedIds: string[] = []
    for (const [id, src] of Object.entries(frameSrcByTab)) {
      if (previous[id] !== src) changedIds.push(id)
    }
    prevFrameSrcRef.current = frameSrcByTab
    if (!changedIds.length) return
    for (const id of changedIds) bridgeReadyTabsRef.current.delete(id)
    setFrameLoadingByTab((cur) => {
      let changed = false
      const next = { ...cur }
      for (const id of changedIds) {
        if (next[id] !== true) {
          next[id] = true
          changed = true
        }
      }
      return changed ? next : cur
    })
  }, [frameSrcByTab])

  const frameLoading = !!frameLoadingByTab[contentTabId]
  const getFrameRef = (tabId: string) => {
    let cb = frameRefCallbacksRef.current.get(tabId)
    if (!cb) {
      cb = (el: HTMLIFrameElement | null) => {
        if (el) {
          iframeElsRef.current.set(tabId, el)
        } else {
          iframeElsRef.current.delete(tabId)
          bridgeReadyTabsRef.current.delete(tabId)
        }
      }
      frameRefCallbacksRef.current.set(tabId, cb)
    }
    return cb
  }

  const handleFrameLoad = (tabId: string) => {
    setFrameLoadingByTab((cur) => (cur[tabId] ? { ...cur, [tabId]: false } : cur))
    syncFrameState(tabId)
  }

  const sendFrameCommand = (cmd: 'back' | 'forward' | 'reload' | 'stop', tabId?: string) => {
    try {
      iframeElsRef.current
        .get(tabId || contentTabId)
        ?.contentWindow?.postMessage({ type: 'anser-web-cmd', cmd }, '*')
    } catch {
      // Ignore.
    }
  }

  const goBackPage = () => {
    if (!node.url || !canEmbed || (!useProxy && !networkProxy)) return
    sendFrameCommand('back', contentTabId)
  }

  const goForwardPage = () => {
    if (!node.url || !canEmbed || (!useProxy && !networkProxy)) return
    sendFrameCommand('forward', contentTabId)
  }

  const stopPage = () => {
    sendFrameCommand('stop', contentTabId)
    setFrameLoadingByTab((cur) => (cur[contentTabId] ? { ...cur, [contentTabId]: false } : cur))
  }

  // Pause background tab iframes (and the active tab while this page is
  // hibernated) without unmounting them, so state is preserved and hidden tabs
  // don't keep playing audio/animations.
  useEffect(() => {
    for (const [id, el] of iframeElsRef.current) {
      try {
        el.contentWindow?.postMessage(
          {
            type: 'anser-web-sleep',
            frozen: hibernated || id !== contentTabId,
          },
          '*',
        )
      } catch {
        // Ignore.
      }
    }
  }, [hibernated, contentTabId, frameSrcByTab])

  const refreshPage = () => {
    if (!node.url) return
    if (!canEmbed) {
      onSubmitUrl(node.url)
      return
    }
    const tabId = contentTabId
    if (useProxy && bridgeReadyTabsRef.current.has(tabId)) {
      setFrameLoadingByTab((cur) => ({ ...cur, [tabId]: true }))
      sendFrameCommand('reload', tabId)
    } else {
      bridgeReadyTabsRef.current.delete(tabId)
      internalNavSrcByTabRef.current.delete(tabId)
      const baseSrc = useProxy ? proxyUrlFor(node.url, proxyBase) : frameSrc(node.url)
      setFrameSrcByTab((prev) => (prev[tabId] === baseSrc ? prev : { ...prev, [tabId]: baseSrc }))
      setFrameLoadingByTab((cur) => ({ ...cur, [tabId]: true }))
      setReloadNonces((prev) => ({ ...prev, [tabId]: (prev[tabId] ?? 0) + 1 }))
    }
  }

  const startDevToolsResize = (
    e: ReactPointerEvent<HTMLDivElement>,
    dir: 'e' | 's' | 'se',
  ) => {
    const handle = e.currentTarget as HTMLElement
    const panel = handle.closest('.canvas-devtools-node') as HTMLElement | null
    const root = handle.closest('.canvas-web') as HTMLElement | null
    if (!panel) return
    e.preventDefault()
    e.stopPropagation()
    const rect = panel.getBoundingClientRect()
    const rawInv = root ? getComputedStyle(root).getPropertyValue('--canvas-inv') : ''
    const inv = Number.parseFloat(rawInv) || 1
    devToolsResizeRef.current = {
      dir,
      startX: e.clientX,
      startY: e.clientY,
      startW: devToolsWidth ?? rect.width * inv,
      startH: devToolsHeight ?? rect.height * inv,
      inv,
    }
    try {
      handle.setPointerCapture(e.pointerId)
    } catch {
      // Ignore.
    }
  }

  const moveDevToolsResize = (e: ReactPointerEvent<HTMLDivElement>) => {
    const drag = devToolsResizeRef.current
    if (!drag) return
    e.preventDefault()
    e.stopPropagation()
    const dx = (e.clientX - drag.startX) * drag.inv
    const dy = (e.clientY - drag.startY) * drag.inv
    if (drag.dir !== 's') {
      setDevToolsWidth(Math.round(Math.max(360, drag.startW + dx)))
    }
    if (drag.dir !== 'e') {
      setDevToolsHeight(Math.round(Math.max(240, drag.startH + dy)))
    }
  }

  const endDevToolsResize = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (!devToolsResizeRef.current) return
    devToolsResizeRef.current = null
    try {
      e.currentTarget.releasePointerCapture(e.pointerId)
    } catch {
      // Ignore.
    }
  }

  const effectiveSleeping = hibernated
  const [interactGuard, setInteractGuard] = useState(false)
  const interactGuardTimerRef = useRef(0)
  useEffect(
    () => () => {
      window.clearTimeout(interactGuardTimerRef.current)
    },
    [],
  )
  const activateFromDoubleClick = () => {
    if (!interactive) {
      setInteractGuard(true)
      window.clearTimeout(interactGuardTimerRef.current)
      interactGuardTimerRef.current = window.setTimeout(() => {
        setInteractGuard(false)
      }, 350)
    }
    onInteractChange(!interactive)
  }

  return (
    <div
      ref={rootRef}
      className={`canvas-text canvas-web${selected ? ' selected' : ''}${effectiveEditing ? ' editing' : ''}${resizing ? ' resizing' : ''}${interactive ? ' canvas-web--interactive' : ''}${effectiveSleeping ? ' canvas-web--sleeping' : ''}${hibernated ? ' canvas-web--hibernated' : ''}${devTools ? ' canvas-web--devtools' : ''}`}
      style={style}
      data-node-id={node.id}
      onPointerDown={(e) => {
        notePageActivity()
        onNodePointerDown(e)
      }}
      onPointerMove={onNodePointerMove}
      onPointerUp={onNodePointerUp}
      onPointerCancel={onNodePointerUp}
      onDoubleClick={(e) => {
        e.stopPropagation()
        if (effectiveEditing) return
        if (!node.url) onStartEdit()
        else if (!canEmbed) onOpen()
        else activateFromDoubleClick()
      }}
    >
      {toolPresence.mounted && (
        <ArcTooltipProvider>
          <div
            className="canvas-tool"
            data-state={toolPresence.state}
            onPointerDown={(e) => {
              // Keep the URL input focused while clicking the pill's actions.
              e.preventDefault()
              e.stopPropagation()
            }}
            onDoubleClick={(e) => e.stopPropagation()}
          >
            <ArcTooltip content={labels.webOpen} side="top">
              <button
                type="button"
                className="canvas-size canvas-size--icon"
                aria-label={labels.webOpen}
                disabled={!node.url}
                onClick={onOpen}
              >
                <ExternalLink size={14} strokeWidth={2} />
              </button>
            </ArcTooltip>
            {!effectiveEditing && (
              <>
                <ArcTooltip content={labels.webInteract} side="top">
                  <button
                    type="button"
                    className={`canvas-size canvas-size--icon canvas-web__interact${interactive ? ' is-active' : ''}`}
                    aria-label={labels.webInteract}
                    aria-pressed={interactive}
                    disabled={!node.url || !canEmbed}
                    onClick={() => onInteractChange(!interactive)}
                  >
                    <MousePointer2 size={14} strokeWidth={2} />
                    {interactingPresence.mounted ? (
                      <span
                        className="canvas-web__interact-label"
                        data-state={interactingPresence.state}
                      >
                        {labels.webInteracting}
                      </span>
                    ) : null}
                  </button>
                </ArcTooltip>
                <ArcTooltip content={labels.edit} side="top">
                  <button
                    type="button"
                    className="canvas-size canvas-size--icon"
                    aria-label={labels.edit}
                    onClick={onStartEdit}
                  >
                    <Pencil size={14} strokeWidth={2} />
                  </button>
                </ArcTooltip>
              </>
            )}
            <ArcTooltip content={copied ? labels.copied : labels.copy} side="top">
              <button
                type="button"
                className={`canvas-size canvas-size--icon${copied ? ' copied' : ''}`}
                aria-label={copied ? labels.copied : labels.copy}
                disabled={!node.url}
                onClick={copyUrl}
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
        </ArcTooltipProvider>
      )}

      <div className="canvas-web__card">
          <ArcTooltipProvider>
            <div
              className="canvas-web__header"
              onDoubleClick={(e) => e.stopPropagation()}
            >
              <div className="canvas-web__tabs" role="tablist" aria-label={labels.webTabs}>
                {tabs.map((tab) => {
                  const active = tab.id === activeTabId
                  const tabLabel =
                    tab.title || (tab.url ? hostOf(tab.url) : labels.webPlaceholder)
                  return (
                    <div
                      key={tab.id}
                      className={`canvas-web__tab${active ? ' is-active' : ''}`}
                    >
                      <ArcTooltip content={tab.url || tabLabel} side="bottom">
                        <button
                          type="button"
                          role="tab"
                          aria-selected={active}
                          className="canvas-web__tab-btn"
                          onMouseDown={(e) => {
                            if (e.detail > 1) e.preventDefault()
                          }}
                          onDoubleClick={(e) => {
                            e.preventDefault()
                            e.stopPropagation()
                          }}
                          onClick={() => onSelectWebTab(tab.id)}
                        >
                          {tab.favicon ? (
                            <img
                              className="canvas-web__tab-favicon"
                              src={tab.favicon}
                              alt=""
                              onError={(e) => {
                                e.currentTarget.style.display = 'none'
                              }}
                            />
                          ) : (
                            <Globe
                              className="canvas-web__tab-favicon canvas-web__tab-favicon--fallback"
                              size={12}
                              strokeWidth={1.8}
                              aria-hidden="true"
                            />
                          )}
                          <span className="canvas-web__tab-title">{tabLabel}</span>
                        </button>
                      </ArcTooltip>
                      {tabs.length > 1 ? (
                        <ArcTooltip content={labels.closeTab} side="bottom">
                          <button
                            type="button"
                            className="canvas-web__tab-close"
                            aria-label={labels.closeTab}
                            onClick={() => onCloseWebTab(tab.id)}
                          >
                            <X size={11} strokeWidth={2.2} />
                          </button>
                        </ArcTooltip>
                      ) : null}
                    </div>
                  )
                })}
              </div>
              <div className="canvas-web__header-actions">
                {status === 'loading' ? (
                  <Loader2 className="canvas-web__spin" size={12} strokeWidth={2} aria-hidden="true" />
                ) : null}
                {status === 'error' ? (
                  <ArcTooltip content={node.error || labels.webRetry} side="top">
                    <span
                      className="canvas-web__warn"
                      aria-label={node.error || labels.webRetry}
                    >
                      <AlertCircle size={12} strokeWidth={2} aria-hidden="true" />
                    </span>
                  </ArcTooltip>
                ) : null}
                <ArcTooltip
                  content={node.disableSleep ? labels.webEnableSleep : labels.webDisableSleep}
                  side="bottom"
                >
                  <button
                    type="button"
                    className={`canvas-web__tab-add canvas-web__keep-awake${node.disableSleep ? ' is-active' : ''}`}
                    aria-label={
                      node.disableSleep ? labels.webEnableSleep : labels.webDisableSleep
                    }
                    aria-pressed={!!node.disableSleep}
                    disabled={!node.url}
                    onClick={onToggleDisableSleep}
                  >
                    {node.disableSleep ? (
                      <span className="canvas-web__keep-awake-icon">
                        <Leaf className="canvas-web__leaf" size={13} strokeWidth={2} />
                        <span className="canvas-web__leaf-slash" aria-hidden="true" />
                      </span>
                    ) : (
                      <Leaf className="canvas-web__leaf" size={13} strokeWidth={2} />
                    )}
                  </button>
                </ArcTooltip>
                <ArcTooltip content={devToolsLabels.webDevTools} side="bottom">
                  <button
                    type="button"
                    className={`canvas-web__tab-add canvas-web__tab-devtools${devTools ? ' is-active' : ''}`}
                    aria-label={devToolsLabels.webDevTools}
                    aria-pressed={!!devTools}
                    disabled={!node.url || !canEmbed || !(useProxy || networkProxy)}
                    onClick={() => onOpenDevTools()}
                  >
                    <Bug size={13} strokeWidth={2} />
                  </button>
                </ArcTooltip>
                <ArcTooltip content={labels.newTab} side="bottom">
                  <button
                    type="button"
                    className="canvas-web__tab-add"
                    aria-label={labels.newTab}
                    onClick={() => onAddWebTab()}
                  >
                    <Plus size={13} strokeWidth={2} />
                  </button>
                </ArcTooltip>
              </div>
            </div>
          </ArcTooltipProvider>
          {!effectiveEditing ? (
            <form
              className={`canvas-web__address${editorFocused ? ' is-focused' : ''}`}
              onDoubleClick={(e) => {
                if (interactive) e.stopPropagation()
              }}
              onSubmit={(e) => {
                e.preventDefault()
                if (!interactive) return
                submitDraft()
              }}
            >
              <button
                type="button"
                className="canvas-web__tab-refresh canvas-web__address-nav"
                aria-label={labels.backTab}
                title={labels.backTab}
                disabled={!node.url || !canEmbed || !(useProxy || networkProxy)}
                onClick={goBackPage}
              >
                <ChevronLeft size={14} strokeWidth={2} />
              </button>
              <button
                type="button"
                className="canvas-web__tab-refresh canvas-web__address-nav"
                aria-label={labels.forwardTab}
                title={labels.forwardTab}
                disabled={!node.url || !canEmbed || !(useProxy || networkProxy)}
                onClick={goForwardPage}
              >
                <ChevronRight size={14} strokeWidth={2} />
              </button>
              <button
                type="button"
                className="canvas-web__tab-refresh canvas-web__address-refresh"
                aria-label={frameLoading ? labels.stopTab : labels.refreshTab}
                title={frameLoading ? labels.stopTab : labels.refreshTab}
                disabled={!node.url}
                onClick={() => {
                  if (!canEmbed) {
                    onSubmitUrl(node.url)
                    return
                  }
                  if (frameLoading) stopPage()
                  else refreshPage()
                }}
              >
                {frameLoading ? (
                  <X size={13} strokeWidth={2.2} />
                ) : (
                  <RotateCw size={13} strokeWidth={2} />
                )}
              </button>
              <LinkIcon size={13} strokeWidth={1.8} aria-hidden="true" />
              <input
                ref={addressInputRef}
                className="canvas-web__address-input"
                value={draft}
                placeholder={labels.webPlaceholder}
                aria-label={labels.webUrl}
                spellCheck={false}
                readOnly={!interactive}
                tabIndex={interactive ? undefined : -1}
                aria-disabled={!interactive}
                onFocus={() => {
                  if (!interactive) {
                    addressInputRef.current?.blur()
                    return
                  }
                  doneRef.current = false
                  setEditorFocused(true)
                }}
                onChange={(e) => {
                  if (!interactive) return
                  doneRef.current = false
                  setDraft(e.target.value)
                }}
                onKeyDown={(e) => {
                  if (!interactive) return
                  if (e.key === 'Escape') {
                    e.preventDefault()
                    e.stopPropagation()
                    cancelDraft()
                  }
                }}
                onBlur={() => {
                  setEditorFocused(false)
                  if (!interactive) {
                    setDraft(node.url)
                    return
                  }
                  if (doneRef.current) return
                  const value = draft.trim()
                  if (!value) {
                    doneRef.current = false
                    setDraft(node.url)
                    if (editing) onCancelEdit()
                    return
                  }
                  if (value === node.url.trim()) {
                    setDraft(node.url)
                    return
                  }
                  submitDraft()
                }}
              />
            </form>
          ) : null}
          {!contentUrl ? (
            <div className="canvas-web__frame-wrap canvas-web__frame-wrap--empty" />
          ) : !canEmbed ? (
            <div className="canvas-web__bookmark">
              <div className="canvas-web__bookmark-main">
                {contentDescription ? (
                  <div className="canvas-web__desc">{contentDescription}</div>
                ) : null}
                <div className="canvas-web__url">{contentUrl}</div>
                <div className="canvas-web__noembed">{labels.webNoEmbed}</div>
              </div>
              {contentImage && !thumbFailed ? (
                <div className="canvas-web__thumb">
                  <img
                    src={contentImage}
                    alt=""
                    loading="lazy"
                    onError={() => setThumbFailed(true)}
                  />
                </div>
              ) : null}
            </div>
          ) : (
            <div className="canvas-web__frame-wrap">
              {/* The canvas stage scales world units by CANVAS_BASE_ZOOM at
                  100%. Keep the iframe's layout viewport in screen-equivalent
                  CSS pixels and scale it back up so web content stays 1:1
                  instead of shrinking with the canvas zoom baseline. */}
              <div
                className="canvas-web__frame-stage"
                style={{
                  width: `${CANVAS_BASE_ZOOM * 100}%`,
                  height: `${CANVAS_BASE_ZOOM * 100}%`,
                  transform: `scale(${DEFAULT_OBJECT_SCALE})`,
                }}
              >
                {frameTabs.map((frame) => {
                  const isActive = frame.tab.id === contentTabId
                  return (
                    <iframe
                      key={frame.key}
                      ref={getFrameRef(frame.tab.id)}
                      className={`canvas-web__frame${isActive ? ' is-active' : ''}`}
                      src={frame.src}
                      title={frame.title}
                      aria-hidden={!isActive}
                      tabIndex={isActive ? undefined : -1}
                      sandbox={
                        frame.useProxy
                          ? 'allow-scripts allow-same-origin allow-forms allow-presentation allow-downloads allow-modals allow-pointer-lock allow-orientation-lock allow-storage-access-by-user-activation'
                          : undefined
                      }
                      allow="autoplay; fullscreen; encrypted-media; picture-in-picture; clipboard-read; clipboard-write; geolocation; camera; microphone; payment; usb; serial; bluetooth; hid; midi; screen-wake-lock; web-share; display-capture; identity-credentials-get; publickey-credentials-get; local-fonts; window-management"
                      referrerPolicy={
                        frame.useProxy ? 'same-origin' : 'strict-origin-when-cross-origin'
                      }
                      allowFullScreen
                      onLoad={() => handleFrameLoad(frame.tab.id)}
                    />
                  )
                })}
              </div>
              {!interactive || interactGuard ? (
                <div className="canvas-web__veil" aria-hidden="true" />
              ) : null}
              {effectiveSleeping ? (
                <div
                  className="canvas-web__sleeping-badge"
                  role="status"
                  title={labels.webSleepingHint}
                >
                  <Leaf className="canvas-web__leaf" size={12} strokeWidth={2} aria-hidden="true" />
                  <span>{labels.webSleeping}</span>
                </div>
              ) : null}
            </div>
          )}
      </div>
      {effectiveEditing ? (
        <div
          className={`canvas-web__card canvas-web__card--editing${selected ? ' selected' : ''}`}
        >
          <form
            className="canvas-web__editor-row"
            onPointerDown={(e) => {
              e.stopPropagation()
              // Selecting the card (or clicking back into it) selects the node.
              if (!selected) onStartEdit()
            }}
            onSubmit={(e) => {
              e.preventDefault()
              submitDraft()
            }}
          >
            <LinkIcon size={16} strokeWidth={1.8} aria-hidden="true" />
            {/* Only the input + go button belong to the selected editor area. */}
            <div className={`canvas-web__editor${editorFocused ? ' selected' : ''}`}>
              <input
                ref={inputRef}
                className="canvas-web__input"
                value={draft}
                placeholder={labels.webPlaceholder}
                aria-label={labels.webUrl}
                spellCheck={false}
                onFocus={() => {
                  doneRef.current = false
                  setEditorFocused(true)
                }}
                onChange={(e) => {
                  doneRef.current = false
                  setDraft(e.target.value)
                }}
                onKeyDown={(e) => {
                  if (e.key === 'Escape') {
                    e.preventDefault()
                    e.stopPropagation()
                    cancelDraft()
                  }
                }}
                onBlur={() => {
                  setEditorFocused(false)
                  if (doneRef.current) return
                  const value = draft.trim()
                  if (!value) {
                    doneRef.current = false
                    setDraft(node.url)
                    if (editing) onCancelEdit()
                    return
                  }
                  if (value === node.url.trim()) {
                    setDraft(node.url)
                    return
                  }
                  submitDraft()
                }}
              />
              {draft.trim() ? (
                <button type="submit" className="canvas-web__go" aria-label={labels.webOpen}>
                  <ArrowRight size={15} strokeWidth={2} />
                </button>
              ) : null}
            </div>
          </form>
        </div>
      ) : null}

      {selected &&
      !interactive &&
      !effectiveSleeping &&
      !effectiveEditing &&
      !!node.url &&
      canEmbed ? (
        <div className="canvas-web__interact-hint" role="note">
          {labels.webDoubleClickHint}
        </div>
      ) : null}

      {devTools ? (
        <div
          className={`canvas-devtools-node${interactive ? ' is-interactive' : ''}`}
          data-canvas-ui="devtools"
          style={{
            width: `${devToolsWidth ?? CANVAS_DEVTOOLS_WIDTH}px`,
            height:
              devToolsHeight != null
                ? `${devToolsHeight}px`
                : `max(100%, ${CANVAS_DEVTOOLS_MIN_HEIGHT}px)`,
          }}
          onPointerDown={(e) => {
            if (interactive) e.stopPropagation()
          }}
          onDoubleClick={(e) => {
            e.stopPropagation()
            if (!interactive) {
              setInteractGuard(true)
              window.clearTimeout(interactGuardTimerRef.current)
              interactGuardTimerRef.current = window.setTimeout(() => {
                setInteractGuard(false)
              }, 350)
              onInteractChange(true)
            }
          }}
          onWheel={(e) => {
            if (interactive) e.stopPropagation()
          }}
        >
          <CanvasDevToolsPanel
            attached
            labels={devToolsLabels}
            pageTitle={devTools.title}
            pageUrl={devTools.pageUrl}
            devtoolsUrl={devTools.devtoolsUrl}
            loading={devTools.loading}
            error={devTools.error}
            onRefresh={() => onRefreshDevToolsRef.current()}
            onClose={() => onCloseDevToolsRef.current()}
          />
          {!interactive ? (
            <div className="canvas-devtools-node__veil" aria-hidden="true" />
          ) : null}
          <div
            className="canvas-devtools-node__resize canvas-devtools-node__resize--e"
            aria-hidden="true"
            onPointerDown={(e) => startDevToolsResize(e, 'e')}
            onPointerMove={moveDevToolsResize}
            onPointerUp={endDevToolsResize}
            onPointerCancel={endDevToolsResize}
            onDoubleClick={(e) => e.stopPropagation()}
          />
          <div
            className="canvas-devtools-node__resize canvas-devtools-node__resize--s"
            aria-hidden="true"
            onPointerDown={(e) => startDevToolsResize(e, 's')}
            onPointerMove={moveDevToolsResize}
            onPointerUp={endDevToolsResize}
            onPointerCancel={endDevToolsResize}
            onDoubleClick={(e) => e.stopPropagation()}
          />
          <div
            className="canvas-devtools-node__resize canvas-devtools-node__resize--se"
            aria-hidden="true"
            onPointerDown={(e) => startDevToolsResize(e, 'se')}
            onPointerMove={moveDevToolsResize}
            onPointerUp={endDevToolsResize}
            onPointerCancel={endDevToolsResize}
            onDoubleClick={(e) => e.stopPropagation()}
          />
        </div>
      ) : null}

      {selected &&
        single &&
        !effectiveEditing &&
        !interactive &&
        HANDLES.map((dir) => (
          <div
            key={dir}
            className={`canvas-title__handle canvas-note__handle canvas-title__handle--${dir}`}
            onPointerDown={(e) => onResizeStart(e, dir)}
          />
        ))}
    </div>
  )
}

export default memo(CanvasWebNode, (prev, next) => {
  return (
    prev.node === next.node &&
    prev.selected === next.selected &&
    prev.single === next.single &&
    prev.editing === next.editing &&
    prev.selectAll === next.selectAll &&
    prev.resizing === next.resizing &&
    prev.copySignal === next.copySignal &&
    prev.labels === next.labels &&
    prev.zIndex === next.zIndex &&
    prev.proxyBase === next.proxyBase &&
    prev.networkProxy === next.networkProxy &&
    prev.interactive === next.interactive &&
    prev.keepWarm === next.keepWarm &&
    prev.devTools === next.devTools &&
    prev.devToolsLabels === next.devToolsLabels
  )
})
