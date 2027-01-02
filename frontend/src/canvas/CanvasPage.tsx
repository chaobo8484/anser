import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ChangeEvent,
  type MouseEvent as ReactMouseEvent,
  type PointerEvent as ReactPointerEvent,
} from 'react'
import {
  FolderOpen,
  Hand,
  Globe,
  Image as ImageIcon,
  Maximize2,
  Minus,
  MousePointer2,
  Plus,
  Redo2,
  ShoppingBag,
  Sparkles,
  StickyNote,
  Terminal,
  Type,
  Undo2,
} from 'lucide-react'
import { ArcTooltip, ArcTooltipProvider } from '../components/arc/tooltip/tooltip'
import { AgentIcon, agentIconLabel, type AgentIconName } from '../components/ui/agent-icon'
import CanvasTerminalNode from './CanvasTerminalNode'
import CanvasTextNode from './CanvasTextNode'
import CanvasWebNode from './CanvasWebNode'
import CanvasWorkspaceNode from './CanvasWorkspaceNode'
import {
  CANVAS_DEVTOOLS_GAP,
  CANVAS_DEVTOOLS_MIN_HEIGHT,
  CANVAS_DEVTOOLS_WIDTH,
  type CanvasDevToolsState,
} from './CanvasDevToolsPanel'
import { AppService, TerminalService, WebPreviewService, WorkspaceService } from '../../bindings/anser'
import type { WebPreview } from '../../bindings/anser/models'
import {
  CANVAS_BASE_ZOOM,
  DEFAULT_OBJECT_SCALE,
  DEFAULT_TITLE_SIZE,
  MEDIA_DEFAULT_HEIGHT,
  MEDIA_FIT_MAX_SIDE,
  buildSiteProxyUrl,
  MEDIA_DEFAULT_WIDTH,
  MEDIA_MIN_HEIGHT,
  MEDIA_MIN_WIDTH,
  NOTE_BASE_FONT_SIZE,
  NOTE_DEFAULT_HEIGHT,
  NOTE_DEFAULT_WIDTH,
  NOTE_MAX_FONT_SIZE,
  NOTE_MIN_FONT_SIZE,
  NOTE_MIN_HEIGHT,
  NOTE_MIN_WIDTH,
  TERMINAL_DEFAULT_HEIGHT,
  TERMINAL_DEFAULT_WIDTH,
  TERMINAL_MIN_HEIGHT,
  TERMINAL_MIN_WIDTH,
  WORKSPACE_DEFAULT_HEIGHT,
  WORKSPACE_DEFAULT_WIDTH,
  WORKSPACE_MIN_HEIGHT,
  WORKSPACE_MIN_WIDTH,
  WEB_DEFAULT_HEIGHT,
  WEB_DEFAULT_WIDTH,
  WEB_MIN_HEIGHT,
  WEB_MIN_WIDTH,
  clampNoteScale,
  clampTerminalFontScale,
  clampTitleSize,
  loadCanvasNodes,
  newCanvasNodeID,
  newWebTab,
  normalizeWebNavigateUrl,
  saveCanvasNodes,
  unwrapLocalProxyUrl,
  type CanvasMediaNode,
  type CanvasNode,
  type CanvasResizeDir,
  type CanvasWebNode as CanvasWebModel,
  type CanvasWebTab,
  type CanvasWorkspaceNode as CanvasWorkspaceModel,
} from './canvas-nodes'
import {
  CANVAS_DELETE_HOLD_EVENT,
  CANVAS_DBLCLICK_EVENT,
  CANVAS_GRID_EVENT,
  CANVAS_GUIDES_EVENT,
  CANVAS_DISABLE_RADIUS_EVENT,
  CANVAS_INTERACT_HINT_EVENT,
  CANVAS_TOOLS_POS_EVENT,
  readCanvasDeleteHold,
  readCanvasDisableRadius,
  readCanvasInteractHint,
  readCanvasDblclickCreate,
  readCanvasGrid,
  readCanvasGuides,
  readCanvasToolsPos,
} from './canvas-settings'
import { getMediaBlob, putMediaBlob } from './canvas-media-store'
import { usePresence } from '../shared/use-presence'
import type { UiLocale } from '../shared/ui-copy'

/**
 * Canvas page.
 *
 * An infinite canvas: the viewport is fixed and a world layer is moved with
 * `translate + scale`; the dot grid follows the same camera so panning and zooming
 * feel attached to one surface. Camera state lives in a ref and is written straight
 * to the DOM so dragging never re-renders React; only the zoom readout is state.
 *
 * Text nodes (freym-style titles and paper notes) live in world coordinates inside
 * the stage and are persisted to localStorage.
 *
 * Interactions:
 *   select mode   drag on empty canvas = marquee multi-select (Windows/Notion style)
 *   hand mode     drag = pan the canvas (middle mouse also pans in either mode)
 *   wheel         zoom around the pointer (animated)
 *   double-click  create a title at that point / edit an existing node
 *   toolbar       add title / note, select / hand tool, zoom controls
 */

type CanvasAgentCli = 'claudecode' | 'codex' | 'opencode'

const AGENT_TOOLBAR_ITEMS: readonly {
  id: CanvasAgentCli
  icon: AgentIconName
  command: string
}[] = [
  { id: 'claudecode', icon: 'claudecode', command: 'claude' },
  { id: 'codex', icon: 'codex', command: 'codex' },
  { id: 'opencode', icon: 'opencode', command: 'opencode' },
]

const GRID = 24
// Baseline scale treated as 100%. A normal desktop web page preview looks right
// around this visual scale, so default / reset view use it instead of CSS 1:1.
const DEFAULT_ZOOM = CANVAS_BASE_ZOOM
const MIN_ZOOM = 0.2 * DEFAULT_ZOOM
const MAX_ZOOM = 3 * DEFAULT_ZOOM
const INTERACTIVE_WEB_KEY = 'anser:canvas.interactive-web'
const INTERACTIVE_TERMINAL_KEY = 'anser:canvas.interactive-terminal'

function readStoredInteractiveWebId(): string | null {
  try {
    const raw = localStorage.getItem(INTERACTIVE_WEB_KEY)
    return raw && raw.trim() ? raw.trim() : null
  } catch {
    return null
  }
}

function readStoredInteractiveTerminalId(): string | null {
  try {
    const raw = localStorage.getItem(INTERACTIVE_TERMINAL_KEY)
    return raw && raw.trim() ? raw.trim() : null
  } catch {
    return null
  }
}

interface Camera {
  x: number
  y: number
  zoom: number
}

interface MarqueeRect {
  x: number
  y: number
  w: number
  h: number
}

interface WorldRect {
  left: number
  top: number
  right: number
  bottom: number
}

interface Guide {
  orientation: 'v' | 'h'
  pos: number
  from: number
  to: number
}

function clampZoom(z: number): number {
  return Math.min(MAX_ZOOM, Math.max(MIN_ZOOM, z))
}

/** Patch the active tab of a web group while keeping top-level fields in sync. */
function patchActiveWebTab(node: CanvasWebModel, patch: Partial<CanvasWebTab>): CanvasWebModel {
  const tabs =
    node.tabs && node.tabs.length
      ? node.tabs
      : [
          newWebTab({
            url: node.url,
            status: node.status ?? 'empty',
            ...(node.title ? { title: node.title } : {}),
            ...(node.description ? { description: node.description } : {}),
            ...(node.siteName ? { siteName: node.siteName } : {}),
            ...(node.favicon ? { favicon: node.favicon } : {}),
            ...(node.image ? { image: node.image } : {}),
            ...(node.embeddable !== undefined ? { embeddable: node.embeddable } : {}),
            ...(node.error ? { error: node.error } : {}),
          }),
        ]
  const activeId =
    node.activeTabId && tabs.some((tab) => tab.id === node.activeTabId)
      ? node.activeTabId
      : tabs[0]!.id
  return {
    ...node,
    ...patch,
    tabs: tabs.map((tab) => (tab.id === activeId ? { ...tab, ...patch } : tab)),
    activeTabId: activeId,
  }
}

/** URL key for tab lookup: ignores trailing slash and fragment differences. */
function comparableWebUrl(raw: string): string {
  try {
    const u = new URL(raw)
    const path = u.pathname.replace(/\/+$/, '') || '/'
    return `${u.origin}${path}${u.search}`
  } catch {
    return raw.trim()
  }
}

/** Make one web-group tab active and mirror its fields onto the node. */
function applyWebTab(node: CanvasWebModel, tab: CanvasWebTab): CanvasWebModel {
  return {
    ...node,
    url: tab.url,
    status: tab.status,
    title: tab.title,
    description: tab.description,
    siteName: tab.siteName,
    favicon: tab.favicon,
    image: tab.image,
    embeddable: tab.embeddable,
    error: tab.error,
    activeTabId: tab.id,
  }
}

function sameIds(a: string[], b: string[]): boolean {
  return a.length === b.length && a.every((id, i) => id === b[i])
}

/** Find the smallest workspace rectangle containing a world point. */
function workspaceAtPoint(
  nodes: CanvasNode[],
  x: number,
  y: number,
): CanvasWorkspaceModel | null {
  let best: CanvasWorkspaceModel | null = null
  let bestArea = Infinity
  for (const n of nodes) {
    if (n.kind !== 'workspace') continue
    if (x < n.x || y < n.y || x > n.x + n.w || y > n.y + n.h) continue
    const area = Math.max(1, n.w) * Math.max(1, n.h)
    if (area < bestArea) {
      best = n
      bestArea = area
    }
  }
  return best
}

function readFileDataURL(file: Blob): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(String(reader.result))
    reader.onerror = () => reject(reader.error)
    reader.readAsDataURL(file)
  })
}

function loadImageSize(src: string): Promise<{ w: number; h: number; el: HTMLImageElement }> {
  return new Promise((resolve, reject) => {
    const img = new Image()
    img.onload = () => resolve({ w: img.naturalWidth, h: img.naturalHeight, el: img })
    img.onerror = () => reject(new Error('image load failed'))
    img.src = src
  })
}

function imageHasAlpha(img: HTMLImageElement): boolean {
  try {
    const w0 = img.naturalWidth || img.width
    const h0 = img.naturalHeight || img.height
    if (w0 <= 0 || h0 <= 0) return false
    const max = 64
    const scale = Math.min(1, max / Math.max(w0, h0))
    const w = Math.max(1, Math.round(w0 * scale))
    const h = Math.max(1, Math.round(h0 * scale))
    const canvas = document.createElement('canvas')
    canvas.width = w
    canvas.height = h
    const ctx = canvas.getContext('2d', { willReadFrequently: true })
    if (!ctx) return false
    ctx.clearRect(0, 0, w, h)
    ctx.drawImage(img, 0, 0, w, h)
    const data = ctx.getImageData(0, 0, w, h).data
    for (let i = 3; i < data.length; i += 4) {
      if (data[i] < 250) return true
    }
  } catch {
    return false
  }
  return false
}

function loadVideoSize(src: string): Promise<{ w: number; h: number; duration: number }> {
  return new Promise((resolve, reject) => {
    const video = document.createElement('video')
    video.preload = 'metadata'
    video.onloadedmetadata = () =>
      resolve({
        w: video.videoWidth || 16,
        h: video.videoHeight || 9,
        duration: Number.isFinite(video.duration) ? video.duration : 0,
      })
    video.onerror = () => reject(new Error('video load failed'))
    video.src = src
  })
}

function clipboardMediaKind(file: File): 'image' | 'video' | null {
  const type = (file.type || '').toLowerCase()
  if (type.startsWith('image/')) return 'image'
  if (type.startsWith('video/')) return 'video'
  const name = (file.name || '').toLowerCase()
  if (/\.(png|jpe?g|gif|webp|bmp|avif|svg)$/.test(name)) return 'image'
  if (/\.(mp4|webm|mov|m4v|ogv)$/.test(name)) return 'video'
  return null
}

function clipboardMediaFiles(dt: DataTransfer): File[] {
  const files: File[] = []
  const add = (file: File | null) => {
    if (!file || !clipboardMediaKind(file)) return
    const duplicate = files.some(
      (f) =>
        f.name === file.name &&
        f.size === file.size &&
        f.type === file.type &&
        f.lastModified === file.lastModified,
    )
    if (!duplicate) files.push(file)
  }
  if (dt.items && dt.items.length) {
    for (const item of Array.from(dt.items)) {
      if (item.kind === 'file') add(item.getAsFile())
    }
  }
  if (dt.files) {
    for (const file of Array.from(dt.files)) add(file)
  }
  return files
}

function clipboardUrlFromText(raw: string): string | null {
  let text = raw.trim()
  if (!text || /[\r\n]/.test(text)) return null
  if (text.startsWith('<') && text.endsWith('>')) text = text.slice(1, -1).trim()
  if (/^https?:\/\//i.test(text)) {
    try {
      const u = new URL(text)
      return u.protocol === 'http:' || u.protocol === 'https:' ? text : null
    } catch {
      return null
    }
  }
  if (/^www\./i.test(text)) {
    try {
      const u = new URL(`https://${text}`)
      return u.hostname.includes('.') ? text : null
    } catch {
      return null
    }
  }
  return null
}

function normalizeClipboardMediaFile(file: File, kind: 'image' | 'video'): File {
  const type = (file.type || '').toLowerCase()
  if (type.startsWith('image/') || type.startsWith('video/')) return file
  const name = (file.name || '').toLowerCase()
  const mimeByExt: Record<string, string> = {
    png: 'image/png',
    jpg: 'image/jpeg',
    jpeg: 'image/jpeg',
    gif: 'image/gif',
    webp: 'image/webp',
    bmp: 'image/bmp',
    avif: 'image/avif',
    svg: 'image/svg+xml',
    mp4: 'video/mp4',
    m4v: 'video/mp4',
    webm: 'video/webm',
    mov: 'video/quicktime',
    ogv: 'video/ogg',
  }
  const ext = name.split('.').pop() ?? ''
  const fallbackName = file.name || (kind === 'video' ? 'video.mp4' : 'image.png')
  return new File([file], fallbackName, {
    type: mimeByExt[ext] ?? (kind === 'video' ? 'video/mp4' : 'image/png'),
    lastModified: file.lastModified,
  })
}

interface PreparedMediaFile {
  isVideo: boolean
  src: string
  /** IndexedDB media key when the source is persisted as a blob. */
  mediaRef?: string
  w: number
  h: number
  naturalW: number
  naturalH: number
  duration: number
}

function highResMediaFactor(): number {
  if (typeof window === 'undefined') return 1
  const dpr = Math.max(1, window.devicePixelRatio || 1)
  const longSide =
    Math.max(window.screen?.width || 0, window.screen?.height || 0) * dpr
  const screenFactor = longSide >= 3000 ? 2 : longSide >= 2200 ? 1.35 : 1
  return Math.min(2, Math.max(dpr, screenFactor))
}

function canvasToBlob(
  canvas: HTMLCanvasElement,
  type: string,
  quality: number,
): Promise<Blob | null> {
  return new Promise((resolve) => {
    try {
      canvas.toBlob((blob) => resolve(blob), type, quality)
    } catch {
      resolve(null)
    }
  })
}

interface LocalMediaFilePayload {
  name?: string
  mime?: string
  data?: string
}

function hasWailsNativeBridge(): boolean {
  if (typeof window === 'undefined') return false
  const w = window as unknown as {
    chrome?: { webview?: { postMessage?: unknown } }
    webkit?: { messageHandlers?: { external?: { postMessage?: unknown } } }
    wails?: { invoke?: unknown; invokeAsync?: unknown }
  }
  return !!(
    w.chrome?.webview?.postMessage ||
    w.webkit?.messageHandlers?.external?.postMessage ||
    w.wails?.invoke ||
    w.wails?.invokeAsync
  )
}

function fileFromLocalMediaPayload(payload: unknown): File | null {
  const data = payload as LocalMediaFilePayload | null
  if (!data || typeof data.data !== 'string' || !data.data) return null
  let binary = ''
  try {
    binary = atob(data.data)
  } catch {
    return null
  }
  const bytes = new Uint8Array(binary.length)
  for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i)
  const name = (data.name || '').trim() || 'media'
  const type = (data.mime || '').trim()
  return new File([bytes], name, { type })
}

async function prepareMediaFile(
  id: string,
  rawFile: File,
): Promise<PreparedMediaFile | null> {
  const kind = clipboardMediaKind(rawFile)
  if (!kind) return null
  const file = normalizeClipboardMediaFile(rawFile, kind)
  const isVideo = kind === 'video'
  let src = ''
  let mediaRef: string | undefined
  let w = MEDIA_DEFAULT_WIDTH
  let h = MEDIA_DEFAULT_HEIGHT
  let naturalW = 0
  let naturalH = 0
  let duration = 0
  try {
    if (isVideo) {
      src = URL.createObjectURL(file)
      // Persist the actual file blob so the video still works after restarting the app.
      try {
        await putMediaBlob(id, file)
        mediaRef = id
      } catch {
        mediaRef = undefined
      }
      const size = await loadVideoSize(src).catch(() => null)
      if (size) {
        naturalW = size.w
        naturalH = size.h
        duration = size.duration
        const scale = Math.min(1, MEDIA_FIT_MAX_SIDE / Math.max(size.w, size.h))
        w = Math.max(MEDIA_MIN_WIDTH, Math.round(size.w * scale))
        h = Math.max(MEDIA_MIN_HEIGHT, Math.round(size.h * scale))
      }
    } else {
      const highRes = highResMediaFactor()
      if (highRes > 1.01) {
        // High-resolution displays: keep enough image pixels for sharp results
        // and store the image as a Blob in IndexedDB instead of squeezing it
        // into localStorage as a data URL.
        const objectUrl = URL.createObjectURL(file)
        try {
          const info = await loadImageSize(objectUrl)
          const hasAlpha = imageHasAlpha(info.el)
          naturalW = info.w
          naturalH = info.h
          const maxSide = Math.round(1400 * highRes)
          const scale = Math.min(1, maxSide / Math.max(info.w, info.h))
          let blob: Blob | null = file
          if (scale < 1) {
            const canvas = document.createElement('canvas')
            canvas.width = Math.max(1, Math.round(info.w * scale))
            canvas.height = Math.max(1, Math.round(info.h * scale))
            const ctx = canvas.getContext('2d')
            if (ctx) {
              ctx.drawImage(info.el, 0, 0, canvas.width, canvas.height)
              const encoded = await canvasToBlob(
                canvas,
                hasAlpha ? 'image/webp' : 'image/jpeg',
                hasAlpha ? 0.92 : 0.88,
              )
              if (encoded) blob = encoded
            }
          }
          try {
            if (!blob) throw new Error('empty image blob')
            await putMediaBlob(id, blob)
            src = URL.createObjectURL(blob)
            mediaRef = id
          } catch {
            src = await readFileDataURL(blob ?? file)
          }
          const displayScale = Math.min(1, MEDIA_FIT_MAX_SIDE / Math.max(info.w, info.h))
          w = Math.max(MEDIA_MIN_WIDTH, Math.round(info.w * displayScale))
          h = Math.max(MEDIA_MIN_HEIGHT, Math.round(info.h * displayScale))
        } finally {
          URL.revokeObjectURL(objectUrl)
        }
      } else {
        const raw = await readFileDataURL(file)
        const info = await loadImageSize(raw)
        const hasAlpha = imageHasAlpha(info.el)
        naturalW = info.w
        naturalH = info.h
        let finalSrc = raw
        // Shrink large images so they fit in localStorage comfortably. Keep alpha
        // for transparent images instead of flattening them to JPEG.
        const maxSide = 1400
        const scale = Math.min(1, maxSide / Math.max(info.w, info.h))
        if (scale < 1 || raw.length > 400_000) {
          const canvas = document.createElement('canvas')
          canvas.width = Math.max(1, Math.round(info.w * scale))
          canvas.height = Math.max(1, Math.round(info.h * scale))
          const ctx = canvas.getContext('2d')
          if (ctx) {
            ctx.drawImage(info.el, 0, 0, canvas.width, canvas.height)
            finalSrc = hasAlpha
              ? canvas.toDataURL('image/webp', 0.92)
              : canvas.toDataURL('image/jpeg', 0.86)
          }
        }
        src = finalSrc
        const displayScale = Math.min(1, MEDIA_FIT_MAX_SIDE / Math.max(info.w, info.h))
        w = Math.max(MEDIA_MIN_WIDTH, Math.round(info.w * displayScale))
        h = Math.max(MEDIA_MIN_HEIGHT, Math.round(info.h * displayScale))
      }
    }
  } catch {
    return null
  }
  return {
    isVideo,
    src,
    ...(mediaRef ? { mediaRef } : {}),
    w,
    h,
    naturalW,
    naturalH,
    duration,
  }
}

const LABELS: Record<
  UiLocale,
  {
    zoomGroup: string
    toolsGroup: string
    plugins: string
    toHand: string
    toSelect: string
    zoomOut: string
    reset: string
    zoomIn: string
    fit: string
    historyGroup: string
    undo: string
    redo: string
    addTitle: string
    addNote: string
    addMedia: string
    addWeb: string
    addTerminal: string
    addWorkspace: string
    workspacePickPath: string
    workspaceChoosePath: string
    workspaceDeleteTitle: string
    workspaceDeleteMessage: (count: number) => string
    workspaceDeleteAll: string
    workspaceDeleteOnly: string
    workspaceDeleteCancel: string
    terminalConnecting: string
    terminalNoOutput: string
    terminalRetry: string
    terminalNew: string
    terminalFontSmaller: string
    terminalFontLarger: string
    terminalFontSize: string
    terminalDoubleClickHint: string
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
    webDevTools: string
    webDevToolsApp: string
    webDevToolsConnecting: string
    webDevToolsUnavailable: string
    webDevToolsRefresh: string
    webDevToolsClose: string
    webDevToolsMaximize: string
    webDevToolsRestore: string
    webDevToolsRetry: string
    edit: string
    copy: string
    copied: string
    delete: string
    deleteHint: string
    notePlaceholder: string
    mediaPlaceholder: string
    mediaPick: string
    play: string
    pause: string
    fontSize: string
    color: string
    customColor: string
    bold: string
    italic: string
    strikethrough: string
    underline: string
    highlight: string
    highlightClear: string
    emptyTitle: string
    emptyHint: string
  }
> = {
  zh: {
    zoomGroup: '画布缩放',
    toolsGroup: '画布工具',
    plugins: '插件',
    toHand: '切换到抓手模式',
    toSelect: '切换到光标模式',
    zoomOut: '缩小画布',
    reset: '重置为 100%',
    zoomIn: '放大画布',
    fit: '全览 (双击 Tab)',
    historyGroup: '历史记录',
    undo: '撤回 (Ctrl+Z)',
    redo: '重做 (Ctrl+Y)',
    addTitle: '文本',
    addNote: '便签',
    addMedia: '图片或视频',
    addWeb: '网页',
    addTerminal: '终端',
    addWorkspace: '工作区',
    workspacePickPath: '更换文件夹',
    workspaceChoosePath: '选择工作区',
    workspaceDeleteTitle: '删除工作区',
    workspaceDeleteMessage: (count: number) =>
      `该工作区内包含 ${count} 个内容（文本、图片、网页、终端等），是否一并删除？`,
    workspaceDeleteAll: '同时删除内容',
    workspaceDeleteOnly: '仅删除工作区',
    workspaceDeleteCancel: '取消',
    terminalConnecting: '正在启动终端…',
    terminalNoOutput: '等待终端输出…',
    terminalRetry: '重试',
    terminalNew: '新建终端',
    terminalFontSmaller: '缩小终端字体 (Ctrl+-)',
    terminalFontLarger: '放大终端字体 (Ctrl++)',
    terminalFontSize: '当前终端字体大小',
    terminalDoubleClickHint: '双击使用此终端',
    webPlaceholder: '输入网页链接…',
    webUrl: '网页地址',
    webOpen: '在默认浏览器中打开',
    webRetry: '重试',
    webLoading: '正在加载网页…',
    webInteract: '在画布中交互',
    webDoubleClickHint: '双击使用此网页',
    webNoEmbed: '该网站不允许内嵌预览，已显示书签预览',
    webInteracting: '使用中',
    webTabs: '网页标签页',
    newTab: '新建标签页',
    refreshTab: '刷新当前网页',
    closeTab: '关闭标签页',
    backTab: '后退',
    forwardTab: '前进',
    stopTab: '停止加载',
    webSleeping: '已休眠',
    webSleepingHint: '页面已冻结，点击或使用后恢复实时渲染',
    webDisableSleep: '禁用休眠（保持实时）',
    webEnableSleep: '已禁用休眠 · 点击恢复休眠',
    webDevTools: '开发者工具',
    webDevToolsApp: 'Anser 应用',
    webDevToolsConnecting: '正在连接网页 DevTools…',
    webDevToolsUnavailable: '无法定位当前网页的调试目标，请等待页面加载完成后重试。',
    webDevToolsRefresh: '重新连接',
    webDevToolsClose: '关闭',
    webDevToolsMaximize: '最大化',
    webDevToolsRestore: '还原',
    webDevToolsRetry: '重试',
    edit: '编辑',
    copy: '复制',
    copied: '已复制',
    delete: '删除',
    deleteHint: '按住确认删除',
    notePlaceholder: '# A heading\n- a list      - [ ] a task\n**bold**      > a question',
    mediaPlaceholder: '点击选择图片或视频',
    mediaPick: '更换图片或视频',
    play: '播放',
    pause: '暂停',
    fontSize: '字号',
    color: '文字颜色',
    customColor: '自定义',
    bold: '加粗 (Ctrl+B)',
    italic: '斜体 (Ctrl+I)',
    strikethrough: '删除线 (Ctrl+Shift+X)',
    underline: '下划线 (Ctrl+U)',
    highlight: '高亮 (Ctrl+Shift+H)',
    highlightClear: '清除高亮',
    emptyTitle: '画布还是空的',
    emptyHint: '双击空白处快速新建，或使用工具栏添加文本、便签、图片/视频和网页。',
  },
  en: {
    zoomGroup: 'Canvas zoom',
    toolsGroup: 'Canvas tools',
    plugins: 'Plugins',
    toHand: 'Switch to hand tool',
    toSelect: 'Switch to select tool',
    zoomOut: 'Zoom out',
    reset: 'Reset to 100%',
    zoomIn: 'Zoom in',
    fit: 'Overview (double-tap Tab)',
    historyGroup: 'History',
    undo: 'Undo (Ctrl+Z)',
    redo: 'Redo (Ctrl+Y)',
    addTitle: 'Text',
    addNote: 'Note',
    addMedia: 'Image or video',
    addWeb: 'Web page',
    addTerminal: 'Terminal',
    addWorkspace: 'Workspace',
    workspacePickPath: 'Change folder',
    workspaceChoosePath: 'Choose workspace',
    workspaceDeleteTitle: 'Delete workspace',
    workspaceDeleteMessage: (count: number) =>
      `This workspace contains ${count} item${count === 1 ? '' : 's'} (text, images, pages, terminals, etc.). Delete them too?`,
    workspaceDeleteAll: 'Delete workspace and contents',
    workspaceDeleteOnly: 'Delete workspace only',
    workspaceDeleteCancel: 'Cancel',
    terminalConnecting: 'Starting terminal…',
    terminalNoOutput: 'Waiting for terminal output…',
    terminalRetry: 'Retry',
    terminalNew: 'New terminal',
    terminalFontSmaller: 'Decrease terminal font (Ctrl+-)',
    terminalFontLarger: 'Increase terminal font (Ctrl++)',
    terminalFontSize: 'Current terminal font size',
    terminalDoubleClickHint: 'Double-click to operate this terminal',
    webPlaceholder: 'Paste a link…',
    webUrl: 'Web address',
    webOpen: 'Open in default browser',
    webRetry: 'Retry',
    webLoading: 'Loading page…',
    webInteract: 'Interact in canvas',
    webDoubleClickHint: 'Double-click to operate this page',
    webNoEmbed: 'This site blocks embedding — showing bookmark preview',
    webInteracting: 'Interacting',
    webTabs: 'Web tabs',
    newTab: 'New tab',
    refreshTab: 'Reload page',
    closeTab: 'Close tab',
    backTab: 'Back',
    forwardTab: 'Forward',
    stopTab: 'Stop loading',
    webSleeping: 'Sleeping',
    webSleepingHint: 'Page frozen; click or interact to resume live rendering',
    webDisableSleep: 'Disable sleep (keep live)',
    webEnableSleep: 'Sleep disabled · click to re-enable',
    webDevTools: 'DevTools',
    webDevToolsApp: 'Anser app',
    webDevToolsConnecting: 'Connecting to page DevTools…',
    webDevToolsUnavailable: 'Could not find this page’s debugging target. Wait for it to finish loading and try again.',
    webDevToolsRefresh: 'Reconnect',
    webDevToolsClose: 'Close',
    webDevToolsMaximize: 'Maximize',
    webDevToolsRestore: 'Restore',
    webDevToolsRetry: 'Retry',
    edit: 'Edit',
    copy: 'Copy',
    copied: 'Copied',
    delete: 'Delete',
    deleteHint: 'Hold to delete',
    notePlaceholder: '# A heading\n- a list      - [ ] a task\n**bold**      > a question',
    mediaPlaceholder: 'Click to choose an image or video',
    mediaPick: 'Replace image or video',
    play: 'Play',
    pause: 'Pause',
    fontSize: 'Font size',
    color: 'Text color',
    customColor: 'Custom',
    bold: 'Bold (Ctrl+B)',
    italic: 'Italic (Ctrl+I)',
    strikethrough: 'Strikethrough (Ctrl+Shift+X)',
    underline: 'Underline (Ctrl+U)',
    highlight: 'Highlight (Ctrl+Shift+H)',
    highlightClear: 'Clear highlight',
    emptyTitle: 'Your canvas is empty',
    emptyHint: 'Double-click anywhere to create text, or use the toolbar to add notes, media and web pages.',
  },
}

interface WebDevToolsTargetSpec {
  nodeId: string
  tabId: string
  pageUrl: string
  title: string
}

type WebDevToolsPanelState = CanvasDevToolsState

function activeWebTabId(node: CanvasWebModel): string {
  if (node.activeTabId && node.tabs?.some((tab) => tab.id === node.activeTabId)) {
    return node.activeTabId
  }
  return node.tabs?.[0]?.id ?? ''
}

function hostOfWebUrl(raw: string): string {
  try {
    return new URL(/^https?:\/\//i.test(raw) ? raw : `https://${raw}`).hostname.replace(/^www\./, '')
  } catch {
    return raw
  }
}

export default function CanvasPage({
  locale = 'zh',
  active = true,
}: {
  locale?: UiLocale
  /** False while the page is hidden behind Build/Settings; stays mounted but ignores global input. */
  active?: boolean
}) {
  const activeRef = useRef(active)
  activeRef.current = active
  const [deleteHoldOn, setDeleteHoldOn] = useState(readCanvasDeleteHold)
  const baseLabels = LABELS[locale]
  const t = useMemo(
    () =>
      deleteHoldOn
        ? baseLabels
        : {
            ...baseLabels,
            deleteHint: locale === 'zh' ? '点击删除' : 'Click to delete',
          },
    [baseLabels, deleteHoldOn, locale],
  )
  const viewportRef = useRef<HTMLDivElement>(null)
  const stageRef = useRef<HTMLDivElement>(null)
  const gridRef = useRef<HTMLDivElement>(null)
  const marqueeBoxRef = useRef<HTMLDivElement>(null)
  const cameraRef = useRef<Camera>({ x: 0, y: 0, zoom: DEFAULT_ZOOM })
  // Goal camera; the rendered camera eases toward it so every zoom change animates.
  const targetRef = useRef<Camera>({ x: 0, y: 0, zoom: DEFAULT_ZOOM })
  const rafRef = useRef(0)
  const lastFrameRef = useRef(0)
  const reducedMotionRef = useRef(false)
  const cameraStyleRef = useRef({
    inv: '',
    zoomText: '',
    gridSize: '',
    gridTransform: '',
    transform: '',
  })
  const cameraMovingRef = useRef(false)
  const dragRafRef = useRef(0)
  const panRafRef = useRef(0)
  const panRef = useRef<{
    pointerId: number
    startX: number
    startY: number
    lastClientX: number
    lastClientY: number
    camX: number
    camY: number
  } | null>(null)
  const marqueeRef = useRef<{
    pointerId: number
    startX: number
    startY: number
    base: string[]
    last: MarqueeRect
    rects: Array<{ id: string; left: number; top: number; right: number; bottom: number }>
  } | null>(null)
  const marqueeRafRef = useRef(0)
  const marqueePendingRef = useRef<MarqueeRect | null>(null)
  const paintMarquee = useCallback((rect: MarqueeRect | null) => {
    const el = marqueeBoxRef.current
    if (!el) return
    if (!rect) {
      el.style.display = 'none'
      return
    }
    el.style.display = 'block'
    el.style.transform = `translate(${rect.x.toFixed(2)}px, ${rect.y.toFixed(2)}px)`
    el.style.width = `${rect.w.toFixed(2)}px`
    el.style.height = `${rect.h.toFixed(2)}px`
  }, [])
  useEffect(
    () => () => {
      if (marqueeRafRef.current) cancelAnimationFrame(marqueeRafRef.current)
      if (dragRafRef.current) cancelAnimationFrame(dragRafRef.current)
      if (panRafRef.current) cancelAnimationFrame(panRafRef.current)
    },
    [],
  )

  // Track the OS reduced-motion setting without querying matchMedia on every
  // animation frame.
  useEffect(() => {
    const mq = window.matchMedia('(prefers-reduced-motion: reduce)')
    const sync = () => {
      reducedMotionRef.current = mq.matches
    }
    sync()
    mq.addEventListener?.('change', sync)
    return () => mq.removeEventListener?.('change', sync)
  }, [])

  // Zoom readout is written straight to the DOM so animating zoom never re-renders React.
  const zoomReadoutRef = useRef<HTMLButtonElement>(null)
  const [tool, setTool] = useState<'select' | 'pan'>('select')
  // Holding Space temporarily switches to hand mode; releasing returns to the current tool.
  const [spaceHeld, setSpaceHeld] = useState(false)
  const effectiveTool = spaceHeld ? 'pan' : tool
  const [panning, setPanning] = useState(false)
  const [gridOn, setGridOn] = useState(readCanvasGrid)
  const [guidesOn, setGuidesOn] = useState(readCanvasGuides)
  const [dblclickCreateOn, setDblclickCreateOn] = useState(readCanvasDblclickCreate)
  const dblclickCreateRef = useRef(dblclickCreateOn)
  dblclickCreateRef.current = dblclickCreateOn
  const [interactHintOn, setInteractHintOn] = useState(readCanvasInteractHint)
  const [proxyBase, setProxyBase] = useState('')
  const [networkProxyMode, setNetworkProxyMode] = useState(
    () => typeof navigator !== 'undefined' && /Windows/i.test(navigator.userAgent),
  )
  const [webDevTools, setWebDevTools] = useState<WebDevToolsPanelState | null>(null)
  const webDevToolsRef = useRef<WebDevToolsPanelState | null>(null)
  webDevToolsRef.current = webDevTools
  const webDevToolsRequestRef = useRef(0)
  const [interactiveWebId, setInteractiveWebId] = useState<string | null>(
    readStoredInteractiveWebId,
  )
  const [interactiveTerminalId, setInteractiveTerminalId] = useState<string | null>(
    readStoredInteractiveTerminalId,
  )
  const [interactiveMediaId, setInteractiveMediaId] = useState<string | null>(null)
  // Remembered for the initial camera framing on mount (restore vs overview).
  const initialInteractiveRef = useRef<string | null>(
    interactiveWebId ?? interactiveTerminalId,
  )
  // Memoized nodes ignore callback identity, so their pointerdown handlers read
  // the live interactive id through a ref instead of a stale closure.
  const interactiveWebIdRef = useRef<string | null>(null)
  interactiveWebIdRef.current = interactiveWebId
  const interactiveTerminalIdRef = useRef<string | null>(null)
  interactiveTerminalIdRef.current = interactiveTerminalId
  const interactiveMediaIdRef = useRef<string | null>(null)
  interactiveMediaIdRef.current = interactiveMediaId
  // Persist the interactive web node across refreshes and page switches.
  useEffect(() => {
    try {
      if (interactiveWebId) localStorage.setItem(INTERACTIVE_WEB_KEY, interactiveWebId)
      else localStorage.removeItem(INTERACTIVE_WEB_KEY)
    } catch {
      // Storage unavailable: interactive mode still works for this session.
    }
  }, [interactiveWebId])
  // Persist the interactive terminal so refreshes / view switches keep the same
  // "in use" state as the web nodes.
  useEffect(() => {
    try {
      if (interactiveTerminalId) {
        localStorage.setItem(INTERACTIVE_TERMINAL_KEY, interactiveTerminalId)
      } else {
        localStorage.removeItem(INTERACTIVE_TERMINAL_KEY)
      }
    } catch {
      // Storage unavailable: interactive mode still works for this session.
    }
  }, [interactiveTerminalId])
  useEffect(() => {
    if (interactiveWebId && interactiveTerminalId) setInteractiveTerminalId(null)
  }, [interactiveWebId, interactiveTerminalId])
  useEffect(() => {
    let alive = true
    void WebPreviewService.ProxyBase()
      .then((base) => {
        if (!alive || !base) return
        if (base === 'mitm') {
          // Windows browser-proxy mode: iframes load real upstream origins via
          // the local CONNECT proxy (real cookies, OAuth, service workers).
          setNetworkProxyMode(true)
          setProxyBase('')
          return
        }
        setNetworkProxyMode(false)
        setProxyBase(base)
      })
      .catch(() => {})
    return () => {
      alive = false
    }
  }, [])

  const [disableRadiusOn, setDisableRadiusOn] = useState(readCanvasDisableRadius)
  const [toolsPos, setToolsPos] = useState(readCanvasToolsPos)
  // Keep the add-node toolbar mounted through its slide-out toward the docked edge.
  const toolsPresence = usePresence(
    interactiveWebId === null && interactiveTerminalId === null && interactiveMediaId === null,
    220,
  )
  // Only animate after interaction has actually hidden the toolbar before; a fresh mount
  // (for example switching back from Crew) should appear directly in place.
  const toolsAnimateRef = useRef(false)
  if (
    interactiveWebId !== null ||
    interactiveTerminalId !== null ||
    interactiveMediaId !== null
  ) {
    toolsAnimateRef.current = true
  }
  const toolsAnimate = toolsAnimateRef.current
  // Tooltips open away from the edge the toolbar is docked to (side docks open sideways).
  const toolsTipSide: 'top' | 'bottom' | 'left' | 'right' =
    toolsPos === 'left'
      ? 'right'
      : toolsPos === 'right'
        ? 'left'
        : toolsPos.startsWith('bottom')
          ? 'top'
          : 'bottom'
  const guideVRef = useRef<HTMLDivElement>(null)
  const guideHRef = useRef<HTMLDivElement>(null)
  const guideVShownRef = useRef(false)
  const guideHShownRef = useRef(false)
  // Toolbar title/note/media buttons arm a placement tool: the next canvas click drops the node there.
  const [placing, setPlacing] = useState<
    'title' | 'note' | 'media' | 'web' | 'terminal' | 'workspace' | CanvasAgentCli | null
  >(null)
  const [workspaceDraft, setWorkspaceDraft] = useState<{
    x: number
    y: number
    w: number
    h: number
  } | null>(null)
  const workspaceDrawRef = useRef<{
    pointerId: number
    startWorldX: number
    startWorldY: number
    lastWorldX: number
    lastWorldY: number
  } | null>(null)
  // Double-click quick-create menu: lets the user pick title / note / media at that point.
  const [quickCreate, setQuickCreate] = useState<{
    x: number
    y: number
    worldX: number
    worldY: number
  } | null>(null)
  const quickCreateRef = useRef(quickCreate)
  quickCreateRef.current = quickCreate
  const lastEmptyClickRef = useRef<{ t: number; x: number; y: number } | null>(null)
  const placingRef = useRef(placing)
  placingRef.current = placing
  const placeTimeRef = useRef(0)
  const fileInputRef = useRef<HTMLInputElement>(null)
  const pendingMediaIdRef = useRef<string | null>(null)

  // Canvas settings (dot grid / guides) can change from the Settings page while this page is mounted.
  useEffect(() => {
    const sync = () => {
      setGridOn(readCanvasGrid())
      setGuidesOn(readCanvasGuides())
      setDblclickCreateOn(readCanvasDblclickCreate())
      setInteractHintOn(readCanvasInteractHint())
      setDisableRadiusOn(readCanvasDisableRadius())
      setToolsPos(readCanvasToolsPos())
      setDeleteHoldOn(readCanvasDeleteHold())
    }
    window.addEventListener(CANVAS_GRID_EVENT, sync)
    window.addEventListener(CANVAS_GUIDES_EVENT, sync)
    window.addEventListener(CANVAS_DBLCLICK_EVENT, sync)
    window.addEventListener(CANVAS_INTERACT_HINT_EVENT, sync)
    window.addEventListener(CANVAS_DISABLE_RADIUS_EVENT, sync)
    window.addEventListener(CANVAS_TOOLS_POS_EVENT, sync)
    window.addEventListener(CANVAS_DELETE_HOLD_EVENT, sync)
    window.addEventListener('storage', sync)
    return () => {
      window.removeEventListener(CANVAS_GRID_EVENT, sync)
      window.removeEventListener(CANVAS_GUIDES_EVENT, sync)
      window.removeEventListener(CANVAS_DBLCLICK_EVENT, sync)
      window.removeEventListener(CANVAS_INTERACT_HINT_EVENT, sync)
      window.removeEventListener(CANVAS_DISABLE_RADIUS_EVENT, sync)
      window.removeEventListener(CANVAS_TOOLS_POS_EVENT, sync)
      window.removeEventListener(CANVAS_DELETE_HOLD_EVENT, sync)
      window.removeEventListener('storage', sync)
    }
  }, [])

  // Portaled canvas overlays (git-branch popover, tooltips) live outside
  // .canvas-page, so mirror the setting onto <body> while the canvas is active.
  useEffect(() => {
    if (!active || !disableRadiusOn) return
    document.body.dataset.canvasDisableRadius = 'on'
    return () => {
      delete document.body.dataset.canvasDisableRadius
    }
  }, [active, disableRadiusOn])

  // Draw / hide the two smart-guide lines directly on the DOM (no React state per drag frame).
  // Guides are transformed (not positioned with left/top/width/height) so updating
  // them every drag frame stays on the compositor and never invalidates layout.
  const showGuides = useCallback((list: Guide[]) => {
    const v = guideVRef.current
    const h = guideHRef.current
    const zoom = cameraRef.current.zoom || 1
    const inv = 1 / zoom
    const gv = list.find((g) => g.orientation === 'v')
    if (v) {
      if (gv) {
        if (!guideVShownRef.current) {
          v.style.display = 'block'
          guideVShownRef.current = true
        }
        const len = Math.max(0.001, gv.to - gv.from)
        v.style.transform = `translate3d(${gv.pos.toFixed(2)}px, ${gv.from.toFixed(2)}px, 0) scale(${inv.toFixed(4)}, ${len.toFixed(2)})`
      } else if (guideVShownRef.current) {
        v.style.display = 'none'
        guideVShownRef.current = false
      }
    }
    const gh = list.find((g) => g.orientation === 'h')
    if (h) {
      if (gh) {
        if (!guideHShownRef.current) {
          h.style.display = 'block'
          guideHShownRef.current = true
        }
        const len = Math.max(0.001, gh.to - gh.from)
        h.style.transform = `translate3d(${gh.from.toFixed(2)}px, ${gh.pos.toFixed(2)}px, 0) scale(${len.toFixed(2)}, ${inv.toFixed(4)})`
      } else if (guideHShownRef.current) {
        h.style.display = 'none'
        guideHShownRef.current = false
      }
    }
  }, [])

  useEffect(() => {
    if (!guidesOn) showGuides([])
  }, [guidesOn, showGuides])

  // Hold Space for temporary hand mode.
  useEffect(() => {
    const isTyping = (target: EventTarget | null) =>
      target instanceof HTMLElement &&
      (target.tagName === 'INPUT' ||
        target.tagName === 'TEXTAREA' ||
        target.isContentEditable)
    const onDown = (e: KeyboardEvent) => {
      if (!activeRef.current) return
      if (e.code !== 'Space' || e.repeat) return
      if (e.metaKey || e.ctrlKey || e.altKey) return
      if (isTyping(e.target)) return
      e.preventDefault()
      setSpaceHeld(true)
    }
    const onUp = (e: KeyboardEvent) => {
      if (e.code === 'Space') setSpaceHeld(false)
    }
    const onBlur = () => setSpaceHeld(false)
    window.addEventListener('keydown', onDown)
    window.addEventListener('keyup', onUp)
    window.addEventListener('blur', onBlur)
    return () => {
      window.removeEventListener('keydown', onDown)
      window.removeEventListener('keyup', onUp)
      window.removeEventListener('blur', onBlur)
    }
  }, [])

  // Treat a rapid triple-click as a double-click: the double-click action
  // already ran on the second click, so swallow the stray third press/click
  // instead of letting it toggle state, re-open/close menus or land inside a
  // newly interactive web page.
  useEffect(() => {
    let last = { t: 0, x: 0, y: 0, count: 0 }
    const isEditable = (target: EventTarget | null) =>
      target instanceof HTMLElement &&
      (target.tagName === 'INPUT' ||
        target.tagName === 'TEXTAREA' ||
        target.isContentEditable ||
        !!target.closest?.('[contenteditable="true"]'))
    const inCanvas = (target: EventTarget | null) =>
      target instanceof Element && !!target.closest('.canvas-page')
    const onPointerDown = (e: PointerEvent) => {
      if (e.button !== 0 || !inCanvas(e.target) || isEditable(e.target)) {
        last = { t: 0, x: 0, y: 0, count: 0 }
        return
      }
      const now = performance.now()
      if (
        last.count > 0 &&
        now - last.t < 500 &&
        Math.hypot(e.clientX - last.x, e.clientY - last.y) < 10
      ) {
        last.count += 1
      } else {
        last.count = 1
      }
      last.t = now
      last.x = e.clientX
      last.y = e.clientY
      if (last.count >= 3) {
        e.preventDefault()
        e.stopImmediatePropagation()
      }
    }
    const suppressExtraClick = (e: MouseEvent) => {
      if (!inCanvas(e.target) || isEditable(e.target)) return
      if (e.detail >= 3) {
        e.preventDefault()
        e.stopImmediatePropagation()
      }
    }
    window.addEventListener('pointerdown', onPointerDown, true)
    window.addEventListener('click', suppressExtraClick, true)
    window.addEventListener('dblclick', suppressExtraClick, true)
    return () => {
      window.removeEventListener('pointerdown', onPointerDown, true)
      window.removeEventListener('click', suppressExtraClick, true)
      window.removeEventListener('dblclick', suppressExtraClick, true)
    }
  }, [])

  // ---- Text nodes --------------------------------------------------------
  const [nodes, setNodes] = useState<CanvasNode[]>(loadCanvasNodes)
  const nodesRef = useRef(nodes)
  nodesRef.current = nodes
  const [selectedIds, setSelectedIds] = useState<string[]>(() => {
    const restored =
      readStoredInteractiveWebId() ?? readStoredInteractiveTerminalId()
    return restored ? [restored] : []
  })
  // Chrome-like warm pool: the three most recently used web pages stay live.
  const [recentWebIds, setRecentWebIds] = useState<string[]>(() =>
    nodes
      .filter((n) => n.kind === 'web' && !!n.url)
      .slice(-3)
      .reverse()
      .map((n) => n.id),
  )
  const touchWebNode = useCallback((id: string) => {
    setRecentWebIds((prev) => {
      if (prev[0] === id) return prev
      return [id, ...prev.filter((x) => x !== id)].slice(0, 16)
    })
  }, [])
  const warmWebIds = useMemo(() => new Set(recentWebIds.slice(0, 3)), [recentWebIds])
  const selectedIdsRef = useRef(selectedIds)
  selectedIdsRef.current = selectedIds
  const [editingId, setEditingId] = useState<string | null>(null)
  const editingIdRef = useRef(editingId)
  editingIdRef.current = editingId

  // Drop a restored interactive id if its node no longer exists.
  useEffect(() => {
    if (!interactiveWebId) return
    const exists = nodesRef.current.some(
      (n) => n.id === interactiveWebId && n.kind === 'web',
    )
    if (!exists) {
      setInteractiveWebId(null)
      setSelectedIds((prev) => prev.filter((id) => id !== interactiveWebId))
    }
  }, [interactiveWebId])

  // Leaving the web node selection exits interactive mode.
  useEffect(() => {
    if (interactiveWebId && !selectedIds.includes(interactiveWebId)) {
      setInteractiveWebId(null)
    }
  }, [selectedIds, interactiveWebId])

  // Selecting or interacting with a web node promotes it into the warm pool.
  useEffect(() => {
    const ids: string[] = []
    for (const id of selectedIds) {
      if (nodesRef.current.some((n) => n.id === id && n.kind === 'web')) ids.push(id)
    }
    if (interactiveWebId && !ids.includes(interactiveWebId)) ids.unshift(interactiveWebId)
    if (!ids.length) return
    setRecentWebIds((prev) => {
      let next = prev
      for (const id of ids) {
        if (next[0] === id) continue
        next = [id, ...next.filter((x) => x !== id)].slice(0, 16)
      }
      return next
    })
  }, [selectedIds, interactiveWebId])

  // Drop a terminal interactive id if its node is deleted.
  useEffect(() => {
    if (!interactiveTerminalId) return
    const exists = nodesRef.current.some(
      (n) => n.id === interactiveTerminalId && n.kind === 'terminal',
    )
    if (!exists) {
      setInteractiveTerminalId(null)
      setSelectedIds((prev) => prev.filter((id) => id !== interactiveTerminalId))
    }
  }, [interactiveTerminalId, nodes])

  // Leaving the terminal selection exits interactive mode.
  useEffect(() => {
    if (interactiveTerminalId && !selectedIds.includes(interactiveTerminalId)) {
      setInteractiveTerminalId(null)
    }
  }, [selectedIds, interactiveTerminalId])

  // Drop an interactive media id if its node is deleted.
  useEffect(() => {
    if (!interactiveMediaId) return
    const exists = nodesRef.current.some(
      (n) => n.id === interactiveMediaId && n.kind === 'media',
    )
    if (!exists) {
      setInteractiveMediaId(null)
      setSelectedIds((prev) => prev.filter((id) => id !== interactiveMediaId))
    }
  }, [interactiveMediaId, nodes])

  // Leaving the media node selection exits interactive mode.
  useEffect(() => {
    if (interactiveMediaId && !selectedIds.includes(interactiveMediaId)) {
      setInteractiveMediaId(null)
    }
  }, [selectedIds, interactiveMediaId])
  const [editSelectAll, setEditSelectAll] = useState(false)
  const [resizingId, setResizingId] = useState<string | null>(null)
  const [copySignal, setCopySignal] = useState(0)
  const [pendingWorkspaceDelete, setPendingWorkspaceDelete] = useState<{
    ids: string[]
    contentIds: string[]
  } | null>(null)
  // Stacking order of canvas content nodes: the most recently interacted node
  // is moved to the end and painted above all earlier nodes. Workspaces stay
  // behind as background frames.
  const [nodeZOrder, setNodeZOrder] = useState<string[]>([])

  const bringNodeToFront = useCallback((id: string) => {
    setNodeZOrder((prev) => {
      if (prev[prev.length - 1] === id) return prev
      const next = prev.filter((x) => x !== id)
      next.push(id)
      return next
    })
  }, [])

  const zIndexForNode = (id: string) => {
    const index = nodeZOrder.indexOf(id)
    return index >= 0 ? 100 + index : undefined
  }

  useEffect(() => {
    // Debounce persistence and run the serialization during idle time so
    // saving large node lists never competes with gestures or typing.
    let idleId = 0
    const idleWindow = window as Window & {
      requestIdleCallback?: (cb: () => void, opts?: { timeout: number }) => number
      cancelIdleCallback?: (id: number) => void
    }
    const timer = window.setTimeout(() => {
      const save = () => saveCanvasNodes(nodesRef.current)
      if (idleWindow.requestIdleCallback) {
        idleId = idleWindow.requestIdleCallback(save, { timeout: 800 })
      } else {
        save()
      }
    }, 180)
    return () => {
      window.clearTimeout(timer)
      if (idleId && idleWindow.cancelIdleCallback) idleWindow.cancelIdleCallback(idleId)
    }
  }, [nodes])

  // Rehydrate local video files from IndexedDB (blob: URLs do not survive a restart).
  useEffect(() => {
    let alive = true
    const pending = nodesRef.current.filter(
      (n): n is CanvasMediaNode => n.kind === 'media' && !!n.mediaRef && !n.src,
    )
    if (!pending.length) return
    for (const node of pending) {
      void getMediaBlob(node.mediaRef!)
        .then((blob) => {
          if (!alive || !blob) return
          const url = URL.createObjectURL(blob)
          setNodes((prev) =>
            prev.map((n) =>
              n.id === node.id && n.kind === 'media' && !n.src
                ? {
                    ...n,
                    src: url,
                    mediaType: blob.type.startsWith('video') ? 'video' : 'image',
                  }
                : n,
            ),
          )
        })
        .catch(() => {})
    }
    return () => {
      alive = false
    }
  }, [])

  // ---- Undo / redo history ------------------------------------------------
  const pastRef = useRef<CanvasNode[][]>([])
  const futureRef = useRef<CanvasNode[][]>([])
  const [historyVersion, setHistoryVersion] = useState(0)

  const pushHistory = useCallback((snapshot: CanvasNode[], notify = true) => {
    pastRef.current.push(snapshot)
    if (pastRef.current.length > 60) pastRef.current.shift()
    futureRef.current = []
    if (notify) setHistoryVersion((v) => v + 1)
  }, [])

  const recordBefore = useCallback(() => {
    pushHistory(nodesRef.current)
  }, [pushHistory])

  const undo = useCallback(() => {
    const prev = pastRef.current.pop()
    if (!prev) return
    futureRef.current.push(nodesRef.current)
    setNodes(prev)
    setSelectedIds((ids) => ids.filter((id) => prev.some((n) => n.id === id)))
    setEditingId(null)
    showGuides([])
    setHistoryVersion((v) => v + 1)
  }, [showGuides])

  const redo = useCallback(() => {
    const next = futureRef.current.pop()
    if (!next) return
    pastRef.current.push(nodesRef.current)
    setNodes(next)
    setSelectedIds((ids) => ids.filter((id) => next.some((n) => n.id === id)))
    setEditingId(null)
    showGuides([])
    setHistoryVersion((v) => v + 1)
  }, [showGuides])

  const canUndo = pastRef.current.length > 0
  const canRedo = futureRef.current.length > 0
  void historyVersion

  // Esc cancels an armed placement tool or the quick-create menu.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (!activeRef.current) return
      if (e.key !== 'Escape') return
      if (placing && !editingId) setPlacing(null)
      setQuickCreate(null)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [placing, editingId])

  const creatingTerminalsRef = useRef<Set<string>>(new Set())
  const pendingTerminalCommandsRef = useRef<Map<string, string>>(new Map())
  const connectTerminal = useCallback(async (id: string, explicitCwd?: string) => {
    if (creatingTerminalsRef.current.has(id)) return
    creatingTerminalsRef.current.add(id)
    try {
      const existing = nodesRef.current.find((n) => n.id === id)
      const preferredCwd =
        (existing && existing.kind === 'terminal' ? existing.cwd : undefined) ||
        explicitCwd ||
        ''
      if (existing && existing.kind === 'terminal' && existing.sessionId) {
        void TerminalService.Close(existing.sessionId).catch(() => {})
      }
      setNodes((prev) =>
        prev.map((n) =>
          n.id === id && n.kind === 'terminal'
            ? { ...n, sessionId: undefined, error: undefined }
            : n,
        ),
      )
      try {
        const cwd =
          preferredCwd || (await WorkspaceService.Current().catch(() => ''))
        const session = await TerminalService.Create(cwd || '', 100, 30)
        const launchCommand = pendingTerminalCommandsRef.current.get(id)
        if (launchCommand && session?.id) {
          pendingTerminalCommandsRef.current.delete(id)
          window.setTimeout(() => {
            void TerminalService.Write(session.id, `${launchCommand}\r`).catch(() => {})
          }, 300)
        }
        setNodes((prev) =>
          prev.map((n) =>
            n.id === id && n.kind === 'terminal'
              ? {
                  ...n,
                  sessionId: session?.id || n.sessionId,
                  title: session?.shell || n.title,
                  cwd: session?.cwd || cwd || n.cwd,
                  error: undefined,
                }
              : n,
          ),
        )
      } catch (err: unknown) {
        const message =
          String(err instanceof Error ? err.message : err)
            .replace(/^Error:\s*/i, '')
            .trim() || '无法创建终端'
        setNodes((prev) =>
          prev.map((n) =>
            n.id === id && n.kind === 'terminal' ? { ...n, error: message } : n,
          ),
        )
      }
    } finally {
      creatingTerminalsRef.current.delete(id)
    }
  }, [])

  // Loaded/persisted terminal nodes have no live PTY after an app restart;
  // create one automatically when they mount without a session.
  useEffect(() => {
    for (const n of nodes) {
      if (
        n.kind === 'terminal' &&
        !n.sessionId &&
        !n.error &&
        !creatingTerminalsRef.current.has(n.id)
      ) {
        void connectTerminal(n.id)
      }
    }
  }, [nodes, connectTerminal])

  const addNodeAt = useCallback(
    (
      kind: 'title' | 'note' | 'media' | 'web' | 'terminal',
      worldX: number,
      worldY: number,
      launchAgent?: CanvasAgentCli,
    ) => {
      recordBefore()
      const id = newCanvasNodeID()
      const node: CanvasNode =
        kind === 'title'
          ? {
              id,
              kind: 'title',
              x: Math.round(worldX),
              y: Math.round(worldY),
              text: t.addTitle,
              size: DEFAULT_TITLE_SIZE,
            }
          : kind === 'note'
            ? {
                id,
                kind: 'note',
                x: Math.round(worldX),
                y: Math.round(worldY),
                text: '',
                w: NOTE_DEFAULT_WIDTH,
                h: NOTE_DEFAULT_HEIGHT,
                scale: DEFAULT_OBJECT_SCALE,
              }
            : kind === 'web'
              ? (() => {
                  const tab = newWebTab()
                  return {
                    id,
                    kind: 'web' as const,
                    x: Math.round(worldX),
                    y: Math.round(worldY),
                    w: WEB_DEFAULT_WIDTH,
                    h: WEB_DEFAULT_HEIGHT,
                    url: '',
                    status: 'empty' as const,
                    tabs: [tab],
                    activeTabId: tab.id,
                  }
                })()
              : kind === 'terminal'
                ? (() => {
                    // Terminals created inside a workspace frame inherit its path.
                    const workspace =
                      workspaceAtPoint(
                        nodesRef.current,
                        worldX + TERMINAL_DEFAULT_WIDTH / 2,
                        worldY + TERMINAL_DEFAULT_HEIGHT / 2,
                      ) ?? workspaceAtPoint(nodesRef.current, worldX, worldY)
                    return {
                      id,
                      kind: 'terminal' as const,
                      x: Math.round(worldX),
                      y: Math.round(worldY),
                      w: TERMINAL_DEFAULT_WIDTH,
                      h: TERMINAL_DEFAULT_HEIGHT,
                      sessionId: '',
                      ...(workspace ? { cwd: workspace.path } : {}),
                    }
                  })()
                : {
                    id,
                    kind: 'media',
                    mediaType: 'image',
                    x: Math.round(worldX),
                    y: Math.round(worldY),
                    w: MEDIA_DEFAULT_WIDTH,
                    h: MEDIA_DEFAULT_HEIGHT,
                    src: '',
                  }
      setNodes((prev) => [...prev, node])
      setSelectedIds([id])
      bringNodeToFront(id)
      if (kind === 'terminal' && launchAgent) {
        const item = AGENT_TOOLBAR_ITEMS.find((entry) => entry.id === launchAgent)
        if (item) pendingTerminalCommandsRef.current.set(id, item.command)
      }
      if (kind === 'media') {
        setEditingId(null)
        setEditSelectAll(false)
      } else if (kind === 'terminal') {
        setEditingId(null)
        setEditSelectAll(false)
        void connectTerminal(id, node.kind === 'terminal' ? node.cwd : undefined)
      } else {
        setEditingId(id)
        setEditSelectAll(true)
      }
    },
    [bringNodeToFront, connectTerminal, recordBefore, t.addTitle],
  )

  // Fetch OpenGraph / HTML metadata in Go (no CORS) and update the web card.
  const fetchWebPreview = useCallback(
    async (id: string, rawUrl: string) => {
      const trimmed = unwrapLocalProxyUrl(rawUrl.trim())
      if (!trimmed) return
      const url = /^https?:\/\//i.test(trimmed) ? trimmed : `https://${trimmed}`
      const current = nodesRef.current.find((n) => n.id === id)
      if (current && current.kind === 'web' && current.url) recordBefore()
      setNodes((prev) =>
        prev.map((n) => {
          if (n.id !== id || n.kind !== 'web') return n
          const patch: Partial<CanvasWebTab> = {
            url,
            status: 'loading',
            error: undefined,
            ...(n.url === url
              ? {}
              : {
                  title: undefined,
                  description: undefined,
                  siteName: undefined,
                  favicon: undefined,
                  image: undefined,
                  embeddable: undefined,
                }),
          }
          return patchActiveWebTab(n, patch)
        }),
      )
      try {
        const preview = (await WebPreviewService.Fetch(url)) as unknown as WebPreview | null
        if (!preview) throw new Error('empty preview')
        setNodes((prev) =>
          prev.map((n) => {
            if (n.id !== id || n.kind !== 'web') return n
            return patchActiveWebTab(n, {
              url: preview.url || url,
              status: 'ready',
              title: preview.title || undefined,
              description: preview.description || undefined,
              siteName: preview.siteName || undefined,
              favicon: preview.favicon || undefined,
              image: preview.image || undefined,
              embeddable: preview.embeddable !== false,
              error: undefined,
            })
          }),
        )
      } catch (err: unknown) {
        const raw = String(err)
        const message = raw.replace(/^Error:\s*/i, '') || '无法获取预览'
        setNodes((prev) =>
          prev.map((n) => {
            if (n.id !== id || n.kind !== 'web') return n
            return patchActiveWebTab(n, { status: 'error', error: message })
          }),
        )
      }
    },
    [recordBefore],
  )

  // ---- Web group tabs -----------------------------------------------------
  const selectWebTab = useCallback((nodeId: string, tabId: string) => {
    setSelectedIds([nodeId])
    setEditingId(null)
    setEditSelectAll(false)
    setNodes((prev) =>
      prev.map((n) => {
        if (n.id !== nodeId || n.kind !== 'web') return n
        const tab = n.tabs?.find((t) => t.id === tabId)
        return tab ? applyWebTab(n, tab) : n
      }),
    )
  }, [])

  const addWebTab = useCallback(
    (nodeId: string, rawUrl?: string) => {
      const url = rawUrl?.trim() ?? ''
      setSelectedIds([nodeId])
      setEditingId(null)
      setEditSelectAll(false)
      setNodes((prev) =>
        prev.map((n) => {
          if (n.id !== nodeId || n.kind !== 'web') return n
          const tab = url ? newWebTab({ url, status: 'loading' }) : newWebTab()
          const baseTabs =
            n.tabs && n.tabs.length
              ? n.tabs
              : [newWebTab({ url: n.url, status: n.status ?? 'empty' })]
          const tabs = [...baseTabs, tab].slice(-12)
          return { ...applyWebTab(n, tab), tabs }
        }),
      )
      if (url) void fetchWebPreview(nodeId, url)
    },
    [fetchWebPreview],
  )

  const closeWebTab = useCallback((nodeId: string, tabId: string) => {
    setNodes((prev) =>
      prev.map((n) => {
        if (n.id !== nodeId || n.kind !== 'web') return n
        const tabs = n.tabs ?? []
        if (tabs.length <= 1) return n
        const idx = tabs.findIndex((tab) => tab.id === tabId)
        if (idx < 0) return n
        const nextTabs = tabs.filter((tab) => tab.id !== tabId)
        if (n.activeTabId !== tabId) return { ...n, tabs: nextTabs }
        const nextTab = nextTabs[Math.min(idx, nextTabs.length - 1)]!
        return { ...applyWebTab(n, nextTab), tabs: nextTabs }
      }),
    )
  }, [])

  // A proxied page reports navigations via postMessage; like a browser, normal
  // navigation updates the active tab in place, while target=_blank links open
  // a new tab.
  const updateWebTabMeta = useCallback(
    (nodeId: string, meta: { title?: string; favicon?: string }, tabId?: string) => {
      const nextTitle = meta.title?.trim()
      const nextFavicon = meta.favicon?.trim()
      if (!nextTitle && !nextFavicon) return
      setNodes((prev) =>
        prev.map((n) => {
          if (n.id !== nodeId || n.kind !== 'web') return n
          const activeId =
            n.activeTabId && n.tabs?.some((t) => t.id === n.activeTabId)
              ? n.activeTabId
              : n.tabs?.[0]?.id
          const targetId =
            tabId && n.tabs?.some((t) => t.id === tabId) ? tabId : activeId
          const patch: Partial<CanvasWebTab> = {}
          if (nextTitle) patch.title = nextTitle
          if (nextFavicon) patch.favicon = nextFavicon
          const tabs = n.tabs?.map((t) =>
            t.id === targetId ? { ...t, ...patch } : t,
          )
          const mirrorToNode = !n.tabs?.length || targetId === activeId
          return {
            ...n,
            ...(mirrorToNode ? patch : {}),
            tabs: tabs ?? n.tabs,
            activeTabId: activeId,
          }
        }),
      )
    },
    [],
  )

  const navigateWebTab = useCallback(
    (nodeId: string, rawUrl: string, tabId?: string) => {
      const node = nodesRef.current.find((n) => n.id === nodeId)
      if (!node || node.kind !== 'web') return
      const activeId =
        node.activeTabId && node.tabs?.some((t) => t.id === node.activeTabId)
          ? node.activeTabId
          : node.tabs?.[0]?.id
      const targetTabId =
        tabId && node.tabs?.some((t) => t.id === tabId) ? tabId : activeId
      const targetTab = node.tabs?.find((t) => t.id === targetTabId)
      const currentUrl =
        targetTab?.url || (targetTabId === activeId ? node.url : '') || node.url
      const url = normalizeWebNavigateUrl(rawUrl, proxyBase, currentUrl)
      if (!url) return
      const key = comparableWebUrl(url)
      if (comparableWebUrl(currentUrl) === key) return
      let sameSite = false
      try {
        sameSite = !!currentUrl && new URL(currentUrl).origin === new URL(url).origin
      } catch {
        sameSite = false
      }
      const mirrorToNode =
        !node.tabs?.length || !targetTabId || targetTabId === activeId
      if (sameSite) {
        // Same-site in-page navigation: update that tab's URL/address bar only
        // and keep existing metadata until the injected bridge reports the new
        // title / favicon. Never touch iframe.src for same-site navigation.
        setNodes((prev) =>
          prev.map((n) => {
            if (n.id !== nodeId || n.kind !== 'web') return n
            const aId =
              n.activeTabId && n.tabs?.some((t) => t.id === n.activeTabId)
                ? n.activeTabId
                : n.tabs?.[0]?.id
            const tId =
              tabId && n.tabs?.some((t) => t.id === tabId) ? tabId : aId
            const tabs = n.tabs?.map((t) =>
              t.id === tId ? { ...t, url } : t,
            )
            const mirror = !n.tabs?.length || !tId || tId === aId
            return {
              ...n,
              ...(mirror ? { url } : {}),
              tabs: tabs ?? n.tabs,
              activeTabId: aId,
            }
          }),
        )
        return
      }
      if (!mirrorToNode) {
        // Background tab navigated cross-site: update only that tab's fields.
        setNodes((prev) =>
          prev.map((n) => {
            if (n.id !== nodeId || n.kind !== 'web') return n
            const patch: Partial<CanvasWebTab> = {
              url,
              status: 'loading',
              title: undefined,
              description: undefined,
              siteName: undefined,
              favicon: undefined,
              image: undefined,
              error: undefined,
            }
            const tabs = n.tabs?.map((t) =>
              t.id === tabId ? { ...t, ...patch } : t,
            )
            return { ...n, tabs: tabs ?? n.tabs }
          }),
        )
        return
      }
      setNodes((prev) =>
        prev.map((n) => {
          if (n.id !== nodeId || n.kind !== 'web') return n
          const aId =
            n.activeTabId && n.tabs?.some((t) => t.id === n.activeTabId)
              ? n.activeTabId
              : n.tabs?.[0]?.id
          const patch: Partial<CanvasWebTab> = {
            url,
            status: 'loading',
            title: undefined,
            description: undefined,
            siteName: undefined,
            favicon: undefined,
            image: undefined,
            error: undefined,
          }
          const tabs = n.tabs?.map((t) =>
            t.id === aId ? { ...t, ...patch } : t,
          )
          return { ...n, ...patch, tabs: tabs ?? n.tabs, activeTabId: aId }
        }),
      )
      void fetchWebPreview(nodeId, url)
    },
    [fetchWebPreview, proxyBase],
  )

  const applyMediaFile = useCallback(
    async (id: string, file: File) => {
      const prepared = await prepareMediaFile(id, file)
      if (!prepared) return
      const { isVideo, src, mediaRef, w, h, naturalW, naturalH, duration } = prepared
      const existing = nodesRef.current.find((n) => n.id === id)
      if (existing && existing.kind === 'media' && existing.src) recordBefore()
      setNodes((prev) =>
        prev.map((n) =>
          n.id === id && n.kind === 'media'
            ? {
                ...n,
                mediaType: isVideo ? 'video' : 'image',
                src,
                w,
                h,
                name: file.name,
                mediaRef,
                ...(naturalW && naturalH ? { naturalW, naturalH } : {}),
                ...(duration > 0 ? { duration } : {}),
              }
            : n,
        ),
      )
    },
    [recordBefore],
  )

  const pickMediaFor = useCallback(
    async (id: string) => {
      const node = nodesRef.current.find(
        (n): n is CanvasMediaNode => n.id === id && n.kind === 'media',
      )
      const workspace = node
        ? workspaceAtPoint(
            nodesRef.current,
            node.x + node.w / 2,
            node.y + node.h / 2,
          ) ?? workspaceAtPoint(nodesRef.current, node.x, node.y)
        : null
      const directory = workspace?.path?.trim() || ''
      if (hasWailsNativeBridge()) {
        try {
          const payload = await AppService.PickLocalMediaFile(directory)
          const file = fileFromLocalMediaPayload(payload)
          if (file) await applyMediaFile(id, file)
        } catch (err) {
          console.error('pick media failed', err)
        }
        return
      }
      pendingMediaIdRef.current = id
      const input = fileInputRef.current
      if (!input) return
      input.value = ''
      input.click()
    },
    [applyMediaFile],
  )

  // Keep existing media boxes fitted to the file's natural aspect ratio once it loads.
  const fitMediaAspect = useCallback(
    (
      id: string,
      ratio: number,
      naturalW: number,
      naturalH: number,
      duration?: number,
    ) => {
      if (!Number.isFinite(ratio) || ratio <= 0) return
      setNodes((prev) =>
        prev.map((n) => {
          if (n.id !== id || n.kind !== 'media') return n
          const w = Math.max(MEDIA_MIN_WIDTH, n.w)
          const h = Math.max(MEDIA_MIN_HEIGHT, Math.round(w / ratio))
          const nextNatW = Math.round(naturalW)
          const nextNatH = Math.round(naturalH)
          const nextDuration =
            typeof duration === 'number' && Number.isFinite(duration) && duration > 0
              ? duration
              : n.duration
          const sameBox = Math.abs(n.w - w) < 0.5 && Math.abs(n.h - h) < 0.5
          const sameNat = n.naturalW === nextNatW && n.naturalH === nextNatH
          const sameDuration = n.duration === nextDuration
          if (sameBox && sameNat && sameDuration) return n
          return {
            ...n,
            w,
            h,
            naturalW: nextNatW,
            naturalH: nextNatH,
            ...(nextDuration !== undefined ? { duration: nextDuration } : {}),
          }
        }),
      )
    },
    [],
  )

  const onPickMediaFile = useCallback(async (e: ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0]
    const id = pendingMediaIdRef.current
    pendingMediaIdRef.current = null
    e.target.value = ''
    if (!file || !id) return
    await applyMediaFile(id, file)
  }, [applyMediaFile])

  const addNodeAtViewportCenter = useCallback(
    (kind: 'title' | 'note' | 'media' | 'web' | 'terminal', launchAgent?: CanvasAgentCli) => {
      const el = viewportRef.current
      const cam = cameraRef.current
      const vw = el?.clientWidth ?? 0
      const vh = el?.clientHeight ?? 0
      const wx = (vw / 2 - cam.x) / cam.zoom
      const wy = (vh / 2 - cam.y) / cam.zoom
      if (kind === 'title') addNodeAt('title', wx - 160, wy - 48)
      else if (kind === 'note') addNodeAt('note', wx - NOTE_DEFAULT_WIDTH / 2, wy - NOTE_DEFAULT_HEIGHT / 2)
      else if (kind === 'web') addNodeAt('web', wx - WEB_DEFAULT_WIDTH / 2, wy - WEB_MIN_HEIGHT / 2)
      else if (kind === 'terminal')
        addNodeAt(
          'terminal',
          wx - TERMINAL_DEFAULT_WIDTH / 2,
          wy - TERMINAL_DEFAULT_HEIGHT / 2,
          launchAgent,
        )
      else addNodeAt('media', wx - MEDIA_DEFAULT_WIDTH / 2, wy - MEDIA_DEFAULT_HEIGHT / 2)
    },
    [addNodeAt],
  )

  // ---- Workspaces ---------------------------------------------------------
  const pickWorkspacePath = useCallback(async (startDir?: string): Promise<string> => {
    try {
      const start = (startDir ?? '').trim()
      const picked = start
        ? await WorkspaceService.PickDirectoryAt(start)
        : await WorkspaceService.PickDirectory()
      return (picked ?? '').trim()
    } catch {
      return ''
    }
  }, [])

  const changeWorkspacePath = useCallback(
    async (id: string) => {
      const current = nodesRef.current.find((n) => n.id === id)
      if (!current || current.kind !== 'workspace') return
      const path = await pickWorkspacePath(current.path)
      if (!path) return
      if (current.path === path) return
      recordBefore()
      setNodes((prev) =>
        prev.map((n) =>
          n.id === id && n.kind === 'workspace' ? { ...n, path } : n,
        ),
      )
    },
    [pickWorkspacePath, recordBefore],
  )

  const createWorkspaceInRect = useCallback(
    (x: number, y: number, w: number, h: number) => {
      recordBefore()
      const id = newCanvasNodeID()
      const node: CanvasNode = {
        id,
        kind: 'workspace',
        x: Math.round(x),
        y: Math.round(y),
        w: Math.round(Math.max(WORKSPACE_MIN_WIDTH, w)),
        h: Math.round(Math.max(WORKSPACE_MIN_HEIGHT, h)),
        path: '',
      }
      setNodes((prev) => [...prev, node])
      setSelectedIds([id])
      setEditingId(null)
      setEditSelectAll(false)
    },
    [recordBefore],
  )

  // Last pointer position in viewport coordinates lets pasted content land
  // where the cursor is instead of always at the centre of the viewport.
  const lastPointerRef = useRef<{ clientX: number; clientY: number } | null>(null)
  useEffect(() => {
    const track = (e: PointerEvent) => {
      lastPointerRef.current = { clientX: e.clientX, clientY: e.clientY }
    }
    window.addEventListener('pointermove', track, { passive: true })
    window.addEventListener('pointerdown', track, { passive: true })
    return () => {
      window.removeEventListener('pointermove', track)
      window.removeEventListener('pointerdown', track)
    }
  }, [])

  const pasteWorldPoint = useCallback(() => {
    const el = viewportRef.current
    const cam = cameraRef.current
    const rect = el?.getBoundingClientRect()
    if (!el || !rect || !rect.width || !rect.height) return { x: 0, y: 0 }
    const pointer = lastPointerRef.current
    const inside =
      pointer &&
      pointer.clientX >= rect.left &&
      pointer.clientX <= rect.right &&
      pointer.clientY >= rect.top &&
      pointer.clientY <= rect.bottom
    const sx = inside ? pointer.clientX - rect.left : rect.width / 2
    const sy = inside ? pointer.clientY - rect.top : rect.height / 2
    return {
      x: (sx - cam.x) / cam.zoom,
      y: (sy - cam.y) / cam.zoom,
    }
  }, [])

  const pasteMediaFiles = useCallback(
    async (files: File[]) => {
      const origin = pasteWorldPoint()
      const prepared = await Promise.all(
        files.map(async (file) => {
          const id = newCanvasNodeID()
          const media = await prepareMediaFile(id, file)
          return media ? { id, file, ...media } : null
        }),
      )
      const items = prepared.filter(
        (item): item is NonNullable<typeof item> => item !== null,
      )
      if (!items.length) return
      recordBefore()
      const nodes: CanvasMediaNode[] = items.map((item, index) => ({
        id: item.id,
        kind: 'media',
        mediaType: item.isVideo ? 'video' : 'image',
        x: Math.round(origin.x - item.w / 2 + index * 28),
        y: Math.round(origin.y - item.h / 2 + index * 28),
        w: item.w,
        h: item.h,
        src: item.src,
        name: item.file.name || undefined,
        mediaRef: item.mediaRef,
        ...(item.naturalW && item.naturalH
          ? { naturalW: item.naturalW, naturalH: item.naturalH }
          : {}),
        ...(item.duration > 0 ? { duration: item.duration } : {}),
      }))
      setNodes((prev) => [...prev, ...nodes])
      setSelectedIds(nodes.map((n) => n.id))
      for (const node of nodes) bringNodeToFront(node.id)
      setEditingId(null)
      setEditSelectAll(false)
    },
    [bringNodeToFront, pasteWorldPoint, recordBefore],
  )

  const pasteWebUrl = useCallback(
    (rawUrl: string) => {
      const url = /^https?:\/\//i.test(rawUrl) ? rawUrl : `https://${rawUrl}`
      const point = pasteWorldPoint()
      recordBefore()
      const id = newCanvasNodeID()
      const tab = newWebTab({ url, status: 'loading' })
      const node: CanvasWebModel = {
        id,
        kind: 'web',
        x: Math.round(point.x - WEB_DEFAULT_WIDTH / 2),
        y: Math.round(point.y - WEB_DEFAULT_HEIGHT / 2),
        w: WEB_DEFAULT_WIDTH,
        h: WEB_DEFAULT_HEIGHT,
        url,
        status: 'loading',
        tabs: [tab],
        activeTabId: tab.id,
      }
      setNodes((prev) => [...prev, node])
      setSelectedIds([id])
      bringNodeToFront(id)
      setEditingId(null)
      setEditSelectAll(false)
      void fetchWebPreview(id, url)
    },
    [bringNodeToFront, fetchWebPreview, pasteWorldPoint, recordBefore],
  )

  // Open an http(s) URL from terminal output as a web node in the current
  // project/canvas (inside its workspace when the terminal belongs to one).
  const openTerminalUrl = useCallback(
    (terminalId: string, rawUrl: string) => {
      const value = rawUrl.trim()
      if (!/^https?:\/\//i.test(value)) return
      let url = ''
      try {
        url = new URL(value).href
      } catch {
        return
      }
      const terminal = nodesRef.current.find((n) => n.id === terminalId)
      if (!terminal || terminal.kind !== 'terminal') return
      recordBefore()
      const id = newCanvasNodeID()
      const tab = newWebTab({ url, status: 'loading' })
      const workspace =
        workspaceAtPoint(
          nodesRef.current,
          terminal.x + terminal.w / 2,
          terminal.y + terminal.h / 2,
        ) ?? workspaceAtPoint(nodesRef.current, terminal.x, terminal.y)
      let x = terminal.x + terminal.w + 72
      let y = terminal.y
      if (workspace) {
        const pad = 28
        x = Math.max(workspace.x + pad, Math.min(x, workspace.x + workspace.w - WEB_DEFAULT_WIDTH - pad))
        y = Math.max(workspace.y + pad, Math.min(y, workspace.y + workspace.h - WEB_DEFAULT_HEIGHT - pad))
      }
      const node: CanvasWebModel = {
        id,
        kind: 'web',
        x: Math.round(x),
        y: Math.round(y),
        w: WEB_DEFAULT_WIDTH,
        h: WEB_DEFAULT_HEIGHT,
        url,
        status: 'loading',
        tabs: [tab],
        activeTabId: tab.id,
      }
      setNodes((prev) => [...prev, node])
      setSelectedIds([id])
      bringNodeToFront(id)
      setEditingId(null)
      setEditSelectAll(false)
      void fetchWebPreview(id, url)
    },
    [bringNodeToFront, fetchWebPreview, recordBefore],
  )

  const pasteNoteText = useCallback(
    (text: string) => {
      const point = pasteWorldPoint()
      recordBefore()
      const id = newCanvasNodeID()
      const node: CanvasNode = {
        id,
        kind: 'note',
        x: Math.round(point.x - NOTE_DEFAULT_WIDTH / 2),
        y: Math.round(point.y - NOTE_DEFAULT_HEIGHT / 2),
        text: text.replace(/\r\n?/g, '\n'),
        w: NOTE_DEFAULT_WIDTH,
        h: NOTE_DEFAULT_HEIGHT,
        scale: DEFAULT_OBJECT_SCALE,
      }
      setNodes((prev) => [...prev, node])
      setSelectedIds([id])
      bringNodeToFront(id)
      setEditingId(null)
      setEditSelectAll(false)
    },
    [bringNodeToFront, pasteWorldPoint, recordBefore],
  )

  useEffect(() => {
    const onPaste = (e: ClipboardEvent) => {
      if (!activeRef.current) return
      const target = e.target as HTMLElement | null
      if (
        target &&
        (target.isContentEditable ||
          target.closest(
            'input, textarea, select, [contenteditable]:not([contenteditable="false"]), [role="textbox"]',
          ))
      ) {
        return
      }
      if (editingIdRef.current) return
      const dt = e.clipboardData
      if (!dt) return

      // Images / videos copied from a browser, screenshot tool or file manager.
      const files = clipboardMediaFiles(dt)
      if (files.length) {
        e.preventDefault()
        void pasteMediaFiles(files)
        return
      }

      // A single URL text becomes a web node; other text becomes a note.
      const text = dt.getData('text/plain')
      const url = clipboardUrlFromText(text)
      if (url) {
        e.preventDefault()
        pasteWebUrl(url)
        return
      }
      if (text.trim()) {
        e.preventDefault()
        pasteNoteText(text)
      }
    }
    window.addEventListener('paste', onPaste)
    return () => window.removeEventListener('paste', onPaste)
  }, [pasteMediaFiles, pasteNoteText, pasteWebUrl])

  const commitEdit = useCallback(
    (id: string, text: string) => {
      const node = nodesRef.current.find((n) => n.id === id)
      setEditingId((cur) => (cur === id ? null : cur))
      setEditSelectAll(false)
      if (
        !node ||
        node.kind === 'media' ||
        node.kind === 'web' ||
        node.kind === 'terminal' ||
        node.kind === 'workspace'
      ) {
        return
      }
      const nextText = node.kind === 'title' ? text.trim() : text
      if (!nextText.trim()) {
        if (node.kind === 'note') {
          // Keep an empty note as a placeholder card instead of discarding it on blur.
          if (node.text !== '') {
            recordBefore()
            setNodes((prev) => prev.map((n) => (n.id === id ? { ...n, text: '' } : n)))
          }
          return
        }
        recordBefore()
        setNodes((prev) => prev.filter((n) => n.id !== id))
        setSelectedIds((prev) => prev.filter((x) => x !== id))
        return
      }
      if (nextText !== node.text) {
        recordBefore()
        setNodes((prev) => prev.map((n) => (n.id === id ? { ...n, text: nextText } : n)))
      }
    },
    [recordBefore],
  )

  const cancelEdit = useCallback(
    (id: string) => {
      setEditingId((cur) => (cur === id ? null : cur))
      setEditSelectAll(false)
      const node = nodesRef.current.find((n) => n.id === id)
      if (
        node &&
        node.kind !== 'media' &&
        node.kind !== 'web' &&
        node.kind !== 'terminal' &&
        node.kind !== 'workspace' &&
        !node.text.trim()
      ) {
        recordBefore()
        setNodes((prev) => prev.filter((n) => n.id !== id))
        setSelectedIds((prev) => prev.filter((x) => x !== id))
      }
    },
    [recordBefore],
  )

  const deleteNodes = useCallback(
    (ids: string[]) => {
      if (!ids.length) return
      recordBefore()
      const set = new Set(ids)
      for (const n of nodesRef.current) {
        if (set.has(n.id) && n.kind === 'terminal' && n.sessionId) {
          void TerminalService.Close(n.sessionId).catch(() => {})
        }
      }
      setNodes((prev) => prev.filter((n) => !set.has(n.id)))
      setSelectedIds((prev) => prev.filter((id) => !set.has(id)))
      setNodeZOrder((prev) => prev.filter((id) => !set.has(id)))
      setEditingId((cur) => (cur && set.has(cur) ? null : cur))
    },
    [recordBefore],
  )

  const deleteNode = useCallback((id: string) => deleteNodes([id]), [deleteNodes])

  const nodeCenterInWorld = useCallback((node: CanvasNode) => {
    const vp = viewportRef.current
    const el = stageRef.current?.querySelector<HTMLElement>(
      `[data-node-id="${node.id}"]`,
    )
    if (vp && el) {
      const r = el.getBoundingClientRect()
      const vpRect = vp.getBoundingClientRect()
      const cam = cameraRef.current
      if (r.width > 0 || r.height > 0) {
        return {
          x: ((r.left + r.right) / 2 - vpRect.left - cam.x) / cam.zoom,
          y: ((r.top + r.bottom) / 2 - vpRect.top - cam.y) / cam.zoom,
        }
      }
    }
    if (node.kind === 'title') return { x: node.x, y: node.y }
    if (node.kind === 'workspace') {
      return { x: node.x + node.w / 2, y: node.y + node.h / 2 }
    }
    const h =
      node.kind === 'note'
        ? node.h ?? NOTE_DEFAULT_HEIGHT
        : node.kind === 'web'
          ? node.h ?? WEB_DEFAULT_HEIGHT
          : node.h
    return { x: node.x + node.w / 2, y: node.y + h / 2 }
  }, [])

  const pointInWorkspace = useCallback(
    (ws: CanvasNode, point: { x: number; y: number }) =>
      ws.kind === 'workspace' &&
      point.x >= ws.x &&
      point.y >= ws.y &&
      point.x <= ws.x + ws.w &&
      point.y <= ws.y + ws.h,
    [],
  )

  const nodeBelongsToWorkspace = useCallback(
    (node: CanvasNode, ws: CanvasNode) => {
      if (node.kind === 'workspace' && node.id === ws.id) return false
      if (ws.kind !== 'workspace') return false
      const center = nodeCenterInWorld(node)
      if (pointInWorkspace(ws, center)) return true
      // Tolerate nodes clicked near the frame edge (top-left inside).
      return pointInWorkspace(ws, { x: node.x, y: node.y })
    },
    [nodeCenterInWorld, pointInWorkspace],
  )

  const requestDeleteNodes = useCallback(
    (ids: string[]) => {
      if (!ids.length) return
      const current = nodesRef.current
      const selected = new Set(ids)
      const workspaces = current.filter(
        (n) => selected.has(n.id) && n.kind === 'workspace',
      )
      if (!workspaces.length) {
        deleteNodes(ids)
        return
      }
      const contentIds = current
        .filter(
          (n) => !selected.has(n.id) && workspaces.some((ws) => nodeBelongsToWorkspace(n, ws)),
        )
        .map((n) => n.id)
      if (!contentIds.length) {
        deleteNodes(ids)
        return
      }
      setPendingWorkspaceDelete({ ids, contentIds })
    },
    [deleteNodes, nodeBelongsToWorkspace],
  )

  const changeTerminalFontScale = useCallback(
    (id: string, scale: number) => {
      const current = nodesRef.current.find((n) => n.id === id)
      if (!current || current.kind !== 'terminal') return
      const next = clampTerminalFontScale(scale)
      if ((current.fontScale ?? 1) === next) return
      recordBefore()
      setNodes((prev) =>
        prev.map((n) =>
          n.id === id && n.kind === 'terminal' ? { ...n, fontScale: next } : n,
        ),
      )
    },
    [recordBefore],
  )

  const toggleWebDisableSleep = useCallback(
    (id: string) => {
      const current = nodesRef.current.find((n) => n.id === id)
      if (!current || current.kind !== 'web') return
      recordBefore()
      setNodes((prev) =>
        prev.map((n) => {
          if (n.id !== id || n.kind !== 'web') return n
          return n.disableSleep
            ? { ...n, disableSleep: undefined }
            : { ...n, disableSleep: true }
        }),
      )
    },
    [recordBefore],
  )

  const changeTitleSize = useCallback(
    (id: string, size: number) => {
      const next = clampTitleSize(size)
      const current = nodesRef.current.find((n) => n.id === id)
      if (!current || current.kind !== 'title' || current.size === next) return
      recordBefore()
      setNodes((prev) =>
        prev.map((n) => (n.id === id && n.kind === 'title' ? { ...n, size: next } : n)),
      )
    },
    [recordBefore],
  )

  const changeNoteSize = useCallback(
    (id: string, size: number) => {
      const clamped = Math.max(NOTE_MIN_FONT_SIZE, Math.min(NOTE_MAX_FONT_SIZE, Math.round(size)))
      const nextScale = clampNoteScale(clamped / NOTE_BASE_FONT_SIZE)
      const current = nodesRef.current.find((n) => n.id === id)
      if (!current || current.kind !== 'note') return
      const currentScale = current.scale ?? 1
      if (Math.abs(currentScale - nextScale) < 0.001) return
      recordBefore()
      setNodes((prev) =>
        prev.map((n) =>
          n.id === id && n.kind === 'note' ? { ...n, scale: nextScale } : n,
        ),
      )
    },
    [recordBefore],
  )

  const changeTitleColor = useCallback(
    (id: string, color: string) => {
      const current = nodesRef.current.find((n) => n.id === id)
      if (!current || current.kind !== 'title' || current.color === color) return
      recordBefore()
      setNodes((prev) =>
        prev.map((n) => (n.id === id && n.kind === 'title' ? { ...n, color } : n)),
      )
    },
    [recordBefore],
  )

  // Keyboard shortcuts for selected nodes when not typing:
  //   Delete / Backspace / Ctrl/Cmd+D   remove all selected nodes
  //   Ctrl/Cmd + C                      copy selected nodes' text to the clipboard
  //   Ctrl/Cmd + Plus/Minus             scale (title font size / note width)
  //   Arrow keys                        nudge selected nodes (Shift = 10px)
  //   Escape                            clear selection
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (!activeRef.current) return
      if (pendingWorkspaceDelete) {
        if (e.key === 'Escape') {
          e.preventDefault()
          setPendingWorkspaceDelete(null)
        }
        return
      }
      const target = e.target as HTMLElement | null
      const mod = e.ctrlKey || e.metaKey
      const key = e.key.toLowerCase()

      // Ctrl/Cmd+D deletes the web node even while its URL editor has focus.
      if (
        mod &&
        key === 'd' &&
        target?.closest('.canvas-web__input, .canvas-web__address-input')
      ) {
        const host = target.closest<HTMLElement>('[data-node-id]')
        const id = host?.dataset.nodeId
        if (id) {
          e.preventDefault()
          requestDeleteNodes([id])
        }
        return
      }

      if (editingId || selectedIds.length === 0) return
      if (
        target &&
        (target.tagName === 'INPUT' ||
          target.tagName === 'TEXTAREA' ||
          target.isContentEditable)
      ) {
        return
      }

      if (mod && key === 'd') {
        e.preventDefault()
        requestDeleteNodes(selectedIds)
        return
      }
      if (mod && key === 'c') {
        // A real page text selection keeps native copy behaviour.
        if (window.getSelection()?.toString()) return
        const selected = nodesRef.current.filter((n) => selectedIds.includes(n.id))
        if (!selected.length) return
        e.preventDefault()
        setCopySignal((n) => n + 1)
        void navigator.clipboard
          ?.writeText(
            selected
              .map((n) =>
                n.kind === 'media' || n.kind === 'terminal' || n.kind === 'workspace'
                  ? ''
                  : n.kind === 'web'
                    ? n.url
                    : n.text,
              )
              .filter(Boolean)
              .join('\n\n'),
          )
          .catch(() => {})
        return
      }
      if (mod) {
        let dir = 0
        if (e.key === '+' || e.key === '=' || e.code === 'NumpadAdd') dir = 1
        else if (e.key === '-' || e.key === '_' || e.code === 'NumpadSubtract') dir = -1
        if (!dir) return
        e.preventDefault()
        recordBefore()
        const selected = new Set(selectedIds)
        setNodes((prev) =>
          prev.map((n) => {
            if (!selected.has(n.id)) return n
            const factor = dir > 0 ? 1.1 : 1 / 1.1
            if (n.kind === 'title') {
              let next = clampTitleSize(n.size * factor)
              // Small sizes may round to the same value; still step by 1px.
              if (next === n.size) next = clampTitleSize(n.size + dir)
              return { ...n, size: next }
            }
            if (n.kind === 'media') {
              const aspect = n.w / Math.max(1, n.h)
              let w = Math.max(MEDIA_MIN_WIDTH, Math.round(n.w * factor))
              let h = Math.max(MEDIA_MIN_HEIGHT, Math.round(w / aspect))
              w = Math.max(MEDIA_MIN_WIDTH, Math.round(h * aspect))
              h = Math.max(MEDIA_MIN_HEIGHT, Math.round(w / aspect))
              return { ...n, w, h }
            }
            if (n.kind === 'note') {
              const w = Math.min(2000, Math.max(NOTE_MIN_WIDTH, Math.round(n.w * factor)))
              const ratio = w / Math.max(1, n.w)
              const scale = clampNoteScale((n.scale ?? 1) * ratio)
              return {
                ...n,
                w,
                scale,
                ...(n.h ? { h: Math.max(NOTE_MIN_HEIGHT, Math.round(n.h * ratio)) } : {}),
              }
            }
            if (n.kind === 'workspace') {
              const w = Math.min(4000, Math.max(WORKSPACE_MIN_WIDTH, Math.round(n.w * factor)))
              const ratio = w / Math.max(1, n.w)
              const h = Math.max(WORKSPACE_MIN_HEIGHT, Math.round(n.h * ratio))
              return { ...n, w, h }
            }
            const isWeb = n.kind === 'web'
            const minW = isWeb ? WEB_MIN_WIDTH : TERMINAL_MIN_WIDTH
            const minH = isWeb ? WEB_MIN_HEIGHT : TERMINAL_MIN_HEIGHT
            const startH = n.h ?? (isWeb ? WEB_DEFAULT_HEIGHT : TERMINAL_DEFAULT_HEIGHT)
            const w = Math.min(2000, Math.max(minW, Math.round(n.w * factor)))
            const ratio = w / Math.max(1, n.w)
            const h = Math.max(minH, Math.round(startH * ratio))
            return { ...n, w, h }
          }),
        )
        return
      }
      if (
        !mod &&
        !e.altKey &&
        !interactiveWebId &&
        !interactiveTerminalId &&
        !interactiveMediaId &&
        (e.key === 'ArrowUp' ||
          e.key === 'ArrowDown' ||
          e.key === 'ArrowLeft' ||
          e.key === 'ArrowRight')
      ) {
        e.preventDefault()
        const step = e.shiftKey ? 10 : 1
        const dx = e.key === 'ArrowLeft' ? -step : e.key === 'ArrowRight' ? step : 0
        const dy = e.key === 'ArrowUp' ? -step : e.key === 'ArrowDown' ? step : 0
        const selected = new Set(selectedIds)
        recordBefore()
        setNodes((prev) =>
          prev.map((n) =>
            selected.has(n.id) ? { ...n, x: n.x + dx, y: n.y + dy } : n,
          ),
        )
        return
      }
      if (e.key === 'Escape') {
        if (interactiveWebId) {
          setInteractiveWebId(null)
          return
        }
        if (interactiveTerminalId) {
          setInteractiveTerminalId(null)
          return
        }
        if (interactiveMediaId) {
          setInteractiveMediaId(null)
          return
        }
        setSelectedIds([])
        return
      }
      if (e.key !== 'Delete' && e.key !== 'Backspace') return
      e.preventDefault()
      requestDeleteNodes(selectedIds)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [
    selectedIds,
    editingId,
    requestDeleteNodes,
    pendingWorkspaceDelete,
    recordBefore,
    interactiveWebId,
    interactiveTerminalId,
    interactiveMediaId,
  ])

  const resolveDevToolsTarget = useCallback(
    (target: WebDevToolsTargetSpec, mode: 'open' | 'refresh' | 'auto') => {
      const { nodeId, tabId, pageUrl, title } = target
      const requestId = ++webDevToolsRequestRef.current
      const prev = webDevToolsRef.current
      const samePanel = !!prev && prev.nodeId === nodeId
      if (mode === 'auto' && !samePanel) return
      if (mode === 'auto' && samePanel && prev) {
        if (prev.tabId !== tabId || prev.pageUrl !== pageUrl) {
          setWebDevTools({
            ...prev,
            nodeId,
            tabId,
            pageUrl,
            title,
            loading: true,
            error: false,
          })
        } else if (prev.title !== title) {
          setWebDevTools({ ...prev, title })
        }
      } else {
        setWebDevTools((cur) => ({
          nodeId,
          tabId,
          pageUrl,
          title,
          devtoolsUrl:
            mode === 'refresh' && cur && cur.nodeId === nodeId ? cur.devtoolsUrl : '',
          loading: true,
          error: false,
        }))
      }

      void (async () => {
        let resolvedUrl = ''
        for (let attempt = 0; attempt < 7; attempt++) {
          if (webDevToolsRequestRef.current !== requestId) return
          if (attempt > 0) {
            await new Promise((resolve) => window.setTimeout(resolve, 250))
            if (webDevToolsRequestRef.current !== requestId) return
          }
          try {
            const url = await AppService.WebDevToolsFrontendURL(pageUrl)
            if (webDevToolsRequestRef.current !== requestId) return
            if (url) {
              resolvedUrl = url
              break
            }
          } catch {
            // The target may not be listed yet right after navigation.
          }
        }
        if (webDevToolsRequestRef.current !== requestId) return
        if (resolvedUrl) {
          setWebDevTools((cur) => {
            if (!cur || cur.nodeId !== nodeId) return cur
            if (
              cur.devtoolsUrl === resolvedUrl &&
              cur.tabId === tabId &&
              cur.pageUrl === pageUrl &&
              cur.title === title &&
              !cur.loading &&
              !cur.error
            ) {
              return cur
            }
            return {
              ...cur,
              tabId,
              pageUrl,
              title,
              devtoolsUrl: resolvedUrl,
              loading: false,
              error: false,
            }
          })
          return
        }
        if (mode === 'auto') {
          // Keep a previously attached panel usable if a background re-attach
          // races with page loading; the user can still press Reconnect.
          setWebDevTools((cur) =>
            cur && cur.nodeId === nodeId && cur.tabId === tabId && cur.loading
              ? { ...cur, loading: false }
              : cur,
          )
          return
        }
        setWebDevTools((cur) =>
          cur && cur.nodeId === nodeId
            ? { ...cur, tabId, pageUrl, title, devtoolsUrl: '', loading: false, error: true }
            : cur,
        )
      })()
    },
    [],
  )

  const resolveWebDevTools = useCallback(
    (nodeId: string, mode: 'open' | 'refresh' | 'auto') => {
      if (!proxyBase && !networkProxyMode) return
      const node = nodesRef.current.find((n) => n.id === nodeId && n.kind === 'web')
      if (!node || node.kind !== 'web') return
      const activeId = activeWebTabId(node)
      const activeTab = node.tabs?.find((tab) => tab.id === activeId)
      const targetUrl = (node.url || activeTab?.url || '').trim()
      if (!targetUrl) return
      const pageProxyUrl = networkProxyMode
        ? targetUrl
        : buildSiteProxyUrl(targetUrl, proxyBase)
      if (!pageProxyUrl) return
      const title = (activeTab?.title || node.title || '').trim() || hostOfWebUrl(targetUrl)
      resolveDevToolsTarget(
        { nodeId, tabId: activeId, pageUrl: pageProxyUrl, title },
        mode,
      )
    },
    [networkProxyMode, proxyBase, resolveDevToolsTarget],
  )

  const toggleWebDevTools = useCallback(
    (nodeId: string) => {
      const current = webDevToolsRef.current
      if (current && current.nodeId === nodeId) {
        webDevToolsRequestRef.current++
        setWebDevTools(null)
        return
      }
      resolveWebDevTools(nodeId, 'open')
    },
    [resolveWebDevTools],
  )

  const closeWebDevTools = useCallback(() => {
    webDevToolsRequestRef.current++
    setWebDevTools(null)
  }, [])

  const openAppDevTools = useCallback(() => {
    void AppService.OpenAppDevTools().catch(() => {})
  }, [])

  // F12 toggles the attached page DevTools while a web node is in interactive
  // ("使用中") mode; elsewhere it opens Wails' default independent DevTools
  // window for the Anser app shell (Ctrl+Shift+I does the same globally via
  // the native accelerator). Key events inside a proxied iframe are forwarded
  // by the bridge script to CanvasWebNode.
  useEffect(() => {
    const onDevToolsKey = (e: KeyboardEvent) => {
      if (e.key !== 'F12' && e.code !== 'F12') return
      if (!activeRef.current) return
      e.preventDefault()
      const id = interactiveWebIdRef.current
      if (id) toggleWebDevTools(id)
      else openAppDevTools()
    }
    window.addEventListener('keydown', onDevToolsKey, true)
    return () => window.removeEventListener('keydown', onDevToolsKey, true)
  }, [toggleWebDevTools, openAppDevTools])

  // Keep the attached panel pointed at the active tab while open, and close it
  // if that web node is deleted.
  const webDevToolsNode = webDevTools
    ? nodes.find((n): n is CanvasWebModel => n.id === webDevTools.nodeId && n.kind === 'web')
    : undefined
  const webDevToolsActiveTab = webDevToolsNode ? activeWebTabId(webDevToolsNode) : ''
  useEffect(() => {
    if (!webDevTools) return
    if (!webDevToolsNode) {
      closeWebDevTools()
      return
    }
    if (webDevToolsActiveTab && webDevToolsActiveTab !== webDevTools.tabId) {
      resolveWebDevTools(webDevTools.nodeId, 'auto')
    }
  }, [webDevTools, webDevToolsNode, webDevToolsActiveTab, resolveWebDevTools, closeWebDevTools])

  // Canvas-level undo / redo shortcuts (text editors handle their own undo while editing).
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (!activeRef.current) return
      if (editingId) return
      const target = e.target as HTMLElement | null
      if (
        target &&
        (target.tagName === 'INPUT' ||
          target.tagName === 'TEXTAREA' ||
          target.isContentEditable)
      ) {
        return
      }
      const mod = e.ctrlKey || e.metaKey
      if (!mod) return
      const key = e.key.toLowerCase()
      if (key === 'z') {
        e.preventDefault()
        if (e.shiftKey) redo()
        else undo()
      } else if (key === 'y') {
        e.preventDefault()
        redo()
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [editingId, undo, redo])

  // Convert a node's screen rect into world coordinates (independent of camera pan/zoom).
  const nodeWorldRect = useCallback((el: HTMLElement): WorldRect | null => {
    const vp = viewportRef.current
    if (!vp) return null
    const r = el.getBoundingClientRect()
    const vpRect = vp.getBoundingClientRect()
    const cam = cameraRef.current
    return {
      left: (r.left - vpRect.left - cam.x) / cam.zoom,
      top: (r.top - vpRect.top - cam.y) / cam.zoom,
      right: (r.right - vpRect.left - cam.x) / cam.zoom,
      bottom: (r.bottom - vpRect.top - cam.y) / cam.zoom,
    }
  }, [])

  // Dragging moves every selected node together. During the drag we write the
  // transform straight to the DOM (no React renders, no Video.js / Markdown
  // re-renders); the final positions are committed to state on pointer up.
  const dragRef = useRef<{
    pointerId: number
    startX: number
    startY: number
    zoom: number
    starts: Array<{ id: string; x: number; y: number }>
    els: Map<string, HTMLElement>
    startBounds: WorldRect | null
    others: WorldRect[]
    startNodes: CanvasNode[]
    recorded: boolean
    last: { dx: number; dy: number } | null
    pendingX: number | null
    pendingY: number | null
  } | null>(null)

  const guidesOnRef = useRef(guidesOn)
  guidesOnRef.current = guidesOn

  const pendingDragRef = useRef<{ pointerId: number; cleanup: () => void } | null>(null)

  const clearPendingDrag = () => {
    const pending = pendingDragRef.current
    if (!pending) return
    pendingDragRef.current = null
    pending.cleanup()
  }

  useEffect(() => {
    return () => {
      pendingDragRef.current?.cleanup()
      pendingDragRef.current = null
    }
  }, [])

  const beginNodeDrag = (opts: {
    rootEl: HTMLElement
    pointerId: number
    startX: number
    startY: number
    node: CanvasNode
    starts: Array<{ id: string; x: number; y: number }>
  }) => {
    const { rootEl, pointerId, startX, startY, node, starts } = opts
    const idSet = new Set(starts.map((s) => s.id))
    const els = new Map<string, HTMLElement>()
    let startBounds: WorldRect | null = null
    const others: WorldRect[] = []
    // Measure world bounds of the dragged nodes and every other node for smart guides.
    stageRef.current?.querySelectorAll<HTMLElement>('[data-node-id]').forEach((el) => {
      const rect = nodeWorldRect(el)
      if (!rect) return
      const id = el.dataset.nodeId
      if (id && idSet.has(id)) {
        els.set(id, el)
        if (!startBounds) {
          startBounds = { ...rect }
        } else {
          startBounds.left = Math.min(startBounds.left, rect.left)
          startBounds.top = Math.min(startBounds.top, rect.top)
          startBounds.right = Math.max(startBounds.right, rect.right)
          startBounds.bottom = Math.max(startBounds.bottom, rect.bottom)
        }
      } else {
        others.push(rect)
      }
    })
    // Ensure the pointer target itself is included even if it renders late.
    if (!els.has(node.id)) {
      const wrapper = rootEl.closest('[data-node-id]')
      if (wrapper instanceof HTMLElement) els.set(node.id, wrapper)
    }
    try {
      rootEl.setPointerCapture(pointerId)
    } catch {
      // Ignore if the pointer is no longer active.
    }
    stageRef.current?.classList.add('is-dragging')
    for (const el of els.values()) el.style.willChange = 'transform'
    dragRef.current = {
      pointerId,
      startX,
      startY,
      zoom: cameraRef.current.zoom,
      starts,
      els,
      startBounds,
      others,
      startNodes: nodesRef.current,
      recorded: false,
      last: null,
      pendingX: null,
      pendingY: null,
    }
  }

  const onNodePointerDown = (e: ReactPointerEvent<HTMLDivElement>, node: CanvasNode) => {
    clearPendingDrag()
    e.stopPropagation()
    if (node.kind === 'web') touchWebNode(node.id)
    if (node.kind !== 'workspace') bringNodeToFront(node.id)
    // Stop any camera easing first: a moving camera during a drag makes the node
    // drift away from the pointer. Freeze it where it is now (snapping to the
    // target would shift the content under the pointer mid-gesture).
    if (rafRef.current) {
      cancelAnimationFrame(rafRef.current)
      rafRef.current = 0
      targetRef.current = { ...cameraRef.current }
      setCameraMoving(false)
      applyCamera()
    }
    if (placingRef.current) setPlacing(null)
    setQuickCreate(null)
    // While a web node is interactive, clicking another node only leaves that
    // mode first; the web node stays selected so its toolbar does not vanish.
    const activeWeb = interactiveWebIdRef.current
    if (activeWeb !== null && node.id !== activeWeb) {
      setInteractiveWebId(null)
      return
    }
    const activeTerminal = interactiveTerminalIdRef.current
    if (activeTerminal !== null && node.id !== activeTerminal) {
      setInteractiveTerminalId(null)
      return
    }
    const activeMedia = interactiveMediaIdRef.current
    if (activeMedia !== null) {
      if (node.id !== activeMedia) {
        setInteractiveMediaId(null)
        return
      }
      if (node.kind === 'media') return
    }
    if (e.button !== 0 || (editingIdRef.current === node.id && node.kind !== 'web')) return
    // Let Video.js skin controls (play, seek, volume, fullscreen, menus) handle their
    // own clicks instead of starting a node drag / pointer capture.
    if (node.kind === 'media') {
      const target = e.target as HTMLElement | null
      if (
        target?.closest(
          '.canvas-media__player button, .canvas-media__player .media-slider, .canvas-media__player input, .canvas-media__player [role="slider"], .canvas-media__player [role="menuitem"], .canvas-media__player [role="menuitemradio"], .canvas-media__player [role="menuitemcheckbox"]',
        )
      ) {
        setSelectedIds([node.id])
        return
      }
    }
    const current = selectedIdsRef.current

    if (e.shiftKey) {
      const next = current.includes(node.id)
        ? current.filter((id) => id !== node.id)
        : [...current, node.id]
      setSelectedIds(next)
      return
    }

    let ids = current
    if (!current.includes(node.id)) {
      ids = [node.id]
      setSelectedIds(ids)
    }
    const starts = nodesRef.current
      .filter((n) => ids.includes(n.id))
      .map((n) => ({ id: n.id, x: n.x, y: n.y }))
    if (!starts.some((s) => s.id === node.id)) {
      starts.push({ id: node.id, x: node.x, y: node.y })
    }
    // Moving a workspace carries every node geometrically inside it.
    const draggedWorkspaceIds = new Set(
      ids.filter(
        (id) => nodesRef.current.find((n) => n.id === id)?.kind === 'workspace',
      ),
    )
    if (draggedWorkspaceIds.size) {
      const draggedWorkspaces = nodesRef.current.filter(
        (n) => n.kind === 'workspace' && draggedWorkspaceIds.has(n.id),
      )
      const included = new Set(starts.map((s) => s.id))
      for (const candidate of nodesRef.current) {
        if (included.has(candidate.id)) continue
        if (
          draggedWorkspaces.some((ws) =>
            nodeBelongsToWorkspace(candidate, ws),
          )
        ) {
          starts.push({ id: candidate.id, x: candidate.x, y: candidate.y })
          included.add(candidate.id)
        }
      }
    }

    if (node.kind === 'web') {
      const targetEl = e.target as HTMLElement | null
      // Keep URL text editing/caret placement intact; the rest of the web card
      // (header, tabs, address bar, frame veil) can be dragged once movement
      // exceeds a small threshold, so clicks/buttons still work normally.
      if (targetEl?.closest('input, textarea, select, [contenteditable="true"]')) {
        return
      }
      const rootEl = e.currentTarget as HTMLElement
      const pointerId = e.pointerId
      const startX = e.clientX
      const startY = e.clientY
      const onMove = (ev: PointerEvent) => {
        if (ev.pointerId !== pointerId) return
        if (Math.hypot(ev.clientX - startX, ev.clientY - startY) < 4) return
        const pending = pendingDragRef.current
        if (!pending || pending.pointerId !== pointerId) return
        pendingDragRef.current = null
        pending.cleanup()
        beginNodeDrag({ rootEl, pointerId, startX, startY, node, starts })
        applyNodeDrag(ev.clientX, ev.clientY)
      }
      const onEnd = (ev: PointerEvent) => {
        if (ev.pointerId !== pointerId) return
        const pending = pendingDragRef.current
        if (pending && pending.pointerId === pointerId) clearPendingDrag()
      }
      window.addEventListener('pointermove', onMove, true)
      window.addEventListener('pointerup', onEnd, true)
      window.addEventListener('pointercancel', onEnd, true)
      pendingDragRef.current = {
        pointerId,
        cleanup: () => {
          window.removeEventListener('pointermove', onMove, true)
          window.removeEventListener('pointerup', onEnd, true)
          window.removeEventListener('pointercancel', onEnd, true)
        },
      }
      return
    }

    beginNodeDrag({
      rootEl: e.currentTarget as HTMLElement,
      pointerId: e.pointerId,
      startX: e.clientX,
      startY: e.clientY,
      node,
      starts,
    })
  }

  const applyNodeDrag = (clientX: number, clientY: number) => {
    const d = dragRef.current
    if (!d) return
    let dx = (clientX - d.startX) / d.zoom
    let dy = (clientY - d.startY) / d.zoom
    const nextGuides: Guide[] = []

    if (guidesOnRef.current && d.startBounds && d.others.length) {
      const b = d.startBounds
      const threshold = 6 / d.zoom
      const proposed: WorldRect = {
        left: b.left + dx,
        right: b.right + dx,
        top: b.top + dy,
        bottom: b.bottom + dy,
      }
      const pxs = [proposed.left, (proposed.left + proposed.right) / 2, proposed.right]
      const pys = [proposed.top, (proposed.top + proposed.bottom) / 2, proposed.bottom]
      let bestV: { delta: number; pos: number; other: WorldRect } | null = null
      let bestH: { delta: number; pos: number; other: WorldRect } | null = null

      for (const o of d.others) {
        const oxs = [o.left, (o.left + o.right) / 2, o.right]
        const oys = [o.top, (o.top + o.bottom) / 2, o.bottom]
        for (const px of pxs) {
          for (const ox of oxs) {
            const delta = ox - px
            if (Math.abs(delta) <= threshold && (!bestV || Math.abs(delta) < Math.abs(bestV.delta))) {
              bestV = { delta, pos: ox, other: o }
            }
          }
        }
        for (const py of pys) {
          for (const oy of oys) {
            const delta = oy - py
            if (Math.abs(delta) <= threshold && (!bestH || Math.abs(delta) < Math.abs(bestH.delta))) {
              bestH = { delta, pos: oy, other: o }
            }
          }
        }
      }

      if (bestV) {
        dx += bestV.delta
        const snapped = {
          top: proposed.top + dy,
          bottom: proposed.bottom + dy,
        }
        nextGuides.push({
          orientation: 'v',
          pos: bestV.pos,
          from: Math.min(snapped.top, bestV.other.top),
          to: Math.max(snapped.bottom, bestV.other.bottom),
        })
      }
      if (bestH) {
        dy += bestH.delta
        const snapped = {
          left: proposed.left + dx,
          right: proposed.right + dx,
        }
        nextGuides.push({
          orientation: 'h',
          pos: bestH.pos,
          from: Math.min(snapped.left, bestH.other.left),
          to: Math.max(snapped.right, bestH.other.right),
        })
      }
    }

    if (!d.recorded) {
      d.recorded = true
      // Keep the history snapshot but defer the React state update to pointerup
      // so starting a drag doesn't re-render the canvas mid-gesture.
      pushHistory(d.startNodes, false)
    }
    d.last = { dx, dy }
    for (const s of d.starts) {
      const el = d.els.get(s.id)
      if (!el) continue
      el.style.transform = `translate(${(s.x + dx).toFixed(2)}px, ${(s.y + dy).toFixed(2)}px)`
    }
    showGuides(guidesOnRef.current ? nextGuides : [])
    d.pendingX = null
    d.pendingY = null
  }

  // Coalesce drag DOM writes and guide calculations to one update per frame;
  // high-polling-rate mice otherwise fire several pointermove events per frame.
  const onNodePointerMove = (e: ReactPointerEvent<HTMLDivElement>) => {
    const d = dragRef.current
    if (!d || d.pointerId !== e.pointerId) return
    d.pendingX = e.clientX
    d.pendingY = e.clientY
    if (!dragRafRef.current) {
      dragRafRef.current = requestAnimationFrame(() => {
        dragRafRef.current = 0
        const cur = dragRef.current
        if (!cur || cur.pendingX == null || cur.pendingY == null) return
        applyNodeDrag(cur.pendingX, cur.pendingY)
      })
    }
  }

  const onNodePointerUp = (e: ReactPointerEvent<HTMLDivElement>) => {
    const d = dragRef.current
    if (!d || d.pointerId !== e.pointerId) return
    if (dragRafRef.current) {
      cancelAnimationFrame(dragRafRef.current)
      dragRafRef.current = 0
    }
    if (d.pendingX != null && d.pendingY != null) {
      const px = d.pendingX
      const py = d.pendingY
      applyNodeDrag(px, py)
    }
    const last = d.last
    if (last) {
      if (!d.recorded) {
        d.recorded = true
        pushHistory(d.startNodes, false)
      }
      const byId = new Map(d.starts.map((s) => [s.id, s]))
      setNodes((prev) =>
        prev.map((n) => {
          const start = byId.get(n.id)
          return start
            ? {
                ...n,
                x: Math.round(start.x + last.dx),
                y: Math.round(start.y + last.dy),
              }
            : n
        }),
      )
      setHistoryVersion((v) => v + 1)
    }
    dragRef.current = null
    stageRef.current?.classList.remove('is-dragging')
    for (const el of d.els.values()) el.style.willChange = ''
    showGuides([])
    if (e.currentTarget.hasPointerCapture(e.pointerId)) {
      e.currentTarget.releasePointerCapture(e.pointerId)
    }
  }

  // Resizing from the node edge / corner handles.
  // Titles scale their font size (anchoring the opposite corner); notes resize width/height.
  const resizeCleanupRef = useRef<(() => void) | null>(null)
  useEffect(() => () => resizeCleanupRef.current?.(), [])

  const startResize = (
    e: ReactPointerEvent<HTMLDivElement>,
    node: CanvasNode,
    dir: CanvasResizeDir,
  ) => {
    e.stopPropagation()
    e.preventDefault()
    if (node.kind !== 'workspace') bringNodeToFront(node.id)
    // Same as dragging: freeze camera easing so resize deltas match the pointer.
    if (rafRef.current) {
      cancelAnimationFrame(rafRef.current)
      rafRef.current = 0
      targetRef.current = { ...cameraRef.current }
      setCameraMoving(false)
      applyCamera()
    }
    const zoomNow = cameraRef.current.zoom
    resizeCleanupRef.current?.()
    recordBefore()
    setResizingId(node.id)
    const el = (e.currentTarget as HTMLElement).closest(
      '.canvas-text, .canvas-workspace',
    ) as HTMLElement | null
    let applyResizeMove!: (ev: PointerEvent) => void
    let lastPatch: Record<string, number> | null = null
    let committed = false

    if (node.kind === 'title') {
      const rect = el?.getBoundingClientRect()
      const startW = Math.max(1, (rect?.width ?? 1) / zoomNow)
      const startH = Math.max(1, (rect?.height ?? 1) / zoomNow)
      const startSize = node.size
      const startNodeX = node.x
      const startNodeY = node.y
      const startClientX = e.clientX
      const startClientY = e.clientY
      applyResizeMove = (ev: PointerEvent) => {
        const dx = (ev.clientX - startClientX) / zoomNow
        const dy = (ev.clientY - startClientY) / zoomNow
        const fx = dir.includes('e')
          ? (startW + dx) / startW
          : dir.includes('w')
            ? (startW - dx) / startW
            : null
        const fy = dir.includes('s')
          ? (startH + dy) / startH
          : dir.includes('n')
            ? (startH - dy) / startH
            : null
        const factor = fx != null && fy != null ? (fx + fy) / 2 : (fx ?? fy ?? 1)
        const nextSize = clampTitleSize(startSize * factor)
        const ratio = nextSize / startSize
        const x = Math.round(dir.includes('w') ? startNodeX + startW * (1 - ratio) : startNodeX)
        const y = Math.round(dir.includes('n') ? startNodeY + startH * (1 - ratio) : startNodeY)
        lastPatch = { size: nextSize, x, y }
        if (el) {
          el.style.transform = `translate(${x}px, ${y}px)`
          el.style.fontSize = `${nextSize}px`
        }
      }
    } else if (node.kind === 'media') {
      const startClientX = e.clientX
      const startClientY = e.clientY
      const startW = node.w
      const startH = node.h
      const startNodeX = node.x
      const startNodeY = node.y
      const aspect = startW / Math.max(1, startH)
      const fromLeft = dir.includes('w')
      const fromRight = dir.includes('e')
      const fromTop = dir.includes('n')
      applyResizeMove = (ev: PointerEvent) => {
        const dx = (ev.clientX - startClientX) / zoomNow
        const dy = (ev.clientY - startClientY) / zoomNow
        let w = startW
        let h = startH
        let x = startNodeX
        let y = startNodeY
        if (fromLeft || fromRight) {
          // Horizontal edge / corner: width leads, height follows the natural aspect ratio.
          w = Math.max(MEDIA_MIN_WIDTH, Math.round(fromLeft ? startW - dx : startW + dx))
          h = Math.max(MEDIA_MIN_HEIGHT, Math.round(w / aspect))
          w = Math.max(MEDIA_MIN_WIDTH, Math.round(h * aspect))
          if (fromLeft) x = Math.round(startNodeX + (startW - w))
          if (fromTop) y = Math.round(startNodeY + (startH - h))
        } else {
          // Vertical edge only: height leads, width follows.
          h = Math.max(MEDIA_MIN_HEIGHT, Math.round(fromTop ? startH - dy : startH + dy))
          w = Math.max(MEDIA_MIN_WIDTH, Math.round(h * aspect))
          h = Math.max(MEDIA_MIN_HEIGHT, Math.round(w / aspect))
          if (fromTop) y = Math.round(startNodeY + (startH - h))
        }
        lastPatch = { w, h, x, y }
        if (el) {
          el.style.transform = `translate(${x}px, ${y}px)`
          el.style.width = `${w}px`
          el.style.height = `${h}px`
        }
      }
    } else {
      const isWorkspace = node.kind === 'workspace'
      const isWeb = node.kind === 'web'
      const isSized = isWeb || node.kind === 'terminal' || isWorkspace
      const minW = isWorkspace
        ? WORKSPACE_MIN_WIDTH
        : isWeb
          ? WEB_MIN_WIDTH
          : node.kind === 'terminal'
            ? TERMINAL_MIN_WIDTH
            : NOTE_MIN_WIDTH
      const minH = isWorkspace
        ? WORKSPACE_MIN_HEIGHT
        : isWeb
          ? WEB_MIN_HEIGHT
          : node.kind === 'terminal'
            ? TERMINAL_MIN_HEIGHT
            : NOTE_MIN_HEIGHT
      const rect = el?.getBoundingClientRect()
      const startClientX = e.clientX
      const startClientY = e.clientY
      const startW = node.w
      const fallbackH = isWorkspace
        ? WORKSPACE_DEFAULT_HEIGHT
        : node.kind === 'terminal'
          ? TERMINAL_DEFAULT_HEIGHT
          : isWeb
            ? WEB_DEFAULT_HEIGHT
            : NOTE_MIN_HEIGHT
      const startH = node.h ?? Math.max(fallbackH, (rect?.height ?? fallbackH) / zoomNow)
      const startNodeX = node.x
      const startNodeY = node.y
      const fromLeft = dir.includes('w')
      const fromRight = dir.includes('e')
      const fromTop = dir.includes('n')
      const fromBottom = dir.includes('s')
      applyResizeMove = (ev: PointerEvent) => {
        const dx = (ev.clientX - startClientX) / zoomNow
        const dy = (ev.clientY - startClientY) / zoomNow
        let w = startW
        let x = startNodeX
        let h = startH
        let y = startNodeY
        if (fromLeft) {
          w = Math.max(minW, Math.round(startW - dx))
          x = Math.round(startNodeX + (startW - w))
        } else if (fromRight) {
          w = Math.max(minW, Math.round(startW + dx))
        }
        if (fromTop) {
          h = Math.max(minH, Math.round(startH - dy))
          y = Math.round(startNodeY + (startH - h))
        } else if (fromBottom) {
          h = Math.max(minH, Math.round(startH + dy))
        }
        lastPatch = { w, h, x, y }
        if (el) {
          el.style.transform = `translate(${x}px, ${y}px)`
          el.style.width = `${w}px`
          if (isSized) el.style.height = `${h}px`
          else el.style.minHeight = `${h}px`
        }
      }
    }

    let resizeRaf = 0
    let pendingResize: PointerEvent | null = null
    const flushResizeMove = () => {
      resizeRaf = 0
      const ev = pendingResize
      pendingResize = null
      if (ev) applyResizeMove(ev)
    }
    const onMove = (ev: PointerEvent) => {
      pendingResize = ev
      if (!resizeRaf) resizeRaf = requestAnimationFrame(flushResizeMove)
    }
    const onUp = () => {
      if (resizeRaf) {
        cancelAnimationFrame(resizeRaf)
        resizeRaf = 0
      }
      const ev = pendingResize
      pendingResize = null
      if (ev) applyResizeMove(ev)
      cleanup()
    }
    const cleanup = () => {
      if (resizeRaf) {
        cancelAnimationFrame(resizeRaf)
        resizeRaf = 0
      }
      pendingResize = null
      window.removeEventListener('pointermove', onMove)
      window.removeEventListener('pointerup', onUp)
      window.removeEventListener('pointercancel', onUp)
      resizeCleanupRef.current = null
      if (lastPatch && !committed) {
        committed = true
        const patch = lastPatch
        setNodes((prev) =>
          prev.map((n) => (n.id === node.id ? ({ ...n, ...patch } as CanvasNode) : n)),
        )
      }
      setResizingId((cur) => (cur === node.id ? null : cur))
    }
    resizeCleanupRef.current = cleanup
    window.addEventListener('pointermove', onMove)
    window.addEventListener('pointerup', onUp)
    window.addEventListener('pointercancel', onUp)
  }

  // ---- Camera ------------------------------------------------------------
  const setCameraMoving = useCallback((moving: boolean) => {
    if (cameraMovingRef.current === moving) return
    cameraMovingRef.current = moving
    stageRef.current?.classList.toggle('is-camera-moving', moving)
  }, [])

  // Keep the inverse-zoom CSS variable in sync every frame so screen-constant
  // chrome (floating tools, handles, selection rings) scales smoothly while
  // zooming, matching the original canvas-tool behavior.
  const applyCamera = useCallback(() => {
    const cam = cameraRef.current
    const stage = stageRef.current
    const grid = gridRef.current
    const cached = cameraStyleRef.current
    // High-DPI screens: align camera/grid snap points to physical pixels so
    // text and 1px grid dots stay crisp instead of shimmering on half pixels.
    const dpr = Math.max(1, window.devicePixelRatio || 1)
    const snap = (value: number) => Math.round(value * dpr) / dpr
    const snapText = (value: number) => (Number.isInteger(value) ? value.toFixed(0) : value.toFixed(3))
    const camX = snap(cam.x)
    const camY = snap(cam.y)
    if (stage) {
      const tf = `translate(${snapText(camX)}px, ${snapText(camY)}px) scale(${cam.zoom.toFixed(4)})`
      if (cached.transform !== tf) {
        stage.style.transform = tf
        cached.transform = tf
      }
      // Screen-constant chrome inside the scaled stage (selection ring, toolbars, resize handles).
      const inv = String(1 / cam.zoom)
      if (cached.inv !== inv) {
        stage.style.setProperty('--canvas-inv', inv)
        cached.inv = inv
      }
    }
    if (grid) {
      const size = Math.max(1, snap(GRID * cam.zoom))
      const sizeText = `${snapText(size)}px ${snapText(size)}px`
      if (cached.gridSize !== sizeText) {
        grid.style.backgroundSize = sizeText
        cached.gridSize = sizeText
      }
      // Translate the repeating grid by the camera offset modulo one tile;
      // this is a compositor-only update during pan/zoom.
      const offX = snap(((camX % size) + size) % size)
      const offY = snap(((camY % size) + size) % size)
      const gt = `translate3d(${snapText(offX)}px, ${snapText(offY)}px, 0)`
      if (cached.gridTransform !== gt) {
        grid.style.transform = gt
        cached.gridTransform = gt
      }
    }
    if (zoomReadoutRef.current) {
      const text = `${Math.round((cam.zoom / DEFAULT_ZOOM) * 100)}%`
      if (cached.zoomText !== text) {
        zoomReadoutRef.current.textContent = text
        cached.zoomText = text
      }
    }
  }, [])

  // Ease the rendered camera toward the target camera.
  // Exponential smoothing is interruptible: a new wheel tick or button click
  // only moves the target, and the camera keeps its momentum toward it.
  const runFrame = useCallback(
    (now: number) => {
      rafRef.current = 0
      const cur = cameraRef.current
      const tgt = targetRef.current
      const reduced = reducedMotionRef.current
      const dt = Math.min(64, Math.max(1, now - lastFrameRef.current))
      lastFrameRef.current = now
      const k = reduced ? 1 : 1 - Math.exp(-dt / 70)
      cur.x += (tgt.x - cur.x) * k
      cur.y += (tgt.y - cur.y) * k
      cur.zoom += (tgt.zoom - cur.zoom) * k

      const settled =
        Math.abs(tgt.x - cur.x) < 0.05 &&
        Math.abs(tgt.y - cur.y) < 0.05 &&
        Math.abs(tgt.zoom - cur.zoom) < 0.0005
      if (settled) {
        cur.x = tgt.x
        cur.y = tgt.y
        cur.zoom = tgt.zoom
      }
      applyCamera()
      if (!settled) {
        rafRef.current = requestAnimationFrame(runFrame)
      } else {
        setCameraMoving(false)
      }
    },
    [applyCamera, setCameraMoving],
  )

  const scheduleFrame = useCallback(() => {
    if (rafRef.current) return
    lastFrameRef.current = performance.now()
    setCameraMoving(true)
    rafRef.current = requestAnimationFrame(runFrame)
  }, [runFrame, setCameraMoving])

  useEffect(
    () => () => {
      if (rafRef.current) cancelAnimationFrame(rafRef.current)
    },
    [],
  )

  // Initialise the stage transform and CSS variables on mount.
  useEffect(() => {
    applyCamera()
  }, [applyCamera])

  // DPI / monitor scaling changes (moving the window between a high-DPI
  // display and a standard display): re-align the camera and grid immediately.
  useEffect(() => {
    let mql: MediaQueryList | null = null
    const onDprChange = () => {
      applyCamera()
      bind()
    }
    const bind = () => {
      if (mql) mql.removeEventListener('change', onDprChange)
      if (typeof window.matchMedia !== 'function') return
      mql = window.matchMedia(`(resolution: ${window.devicePixelRatio || 1}dppx)`)
      mql.addEventListener('change', onDprChange)
    }
    bind()
    window.addEventListener('resize', onDprChange)
    return () => {
      if (mql) mql.removeEventListener('change', onDprChange)
      window.removeEventListener('resize', onDprChange)
    }
  }, [applyCamera])

  // Wheel zoom anchored at the pointer. Native listener so preventDefault works (passive: false).
  useEffect(() => {
    const el = viewportRef.current
    if (!el) return
    const onWheel = (e: WheelEvent) => {
      const target = e.target as HTMLElement | null
      if (target?.closest?.('[data-canvas-ui="devtools"]')) return
      e.preventDefault()
      const cam = targetRef.current
      const rect = el.getBoundingClientRect()
      const px = e.clientX - rect.left
      const py = e.clientY - rect.top
      const next = clampZoom(cam.zoom * Math.exp(-e.deltaY * 0.0015))
      if (next === cam.zoom) return
      // Keep the world point under the pointer fixed.
      const wx = (px - cam.x) / cam.zoom
      const wy = (py - cam.y) / cam.zoom
      cam.zoom = next
      cam.x = px - wx * next
      cam.y = py - wy * next
      scheduleFrame()
    }
    el.addEventListener('wheel', onWheel, { passive: false })
    return () => el.removeEventListener('wheel', onWheel)
  }, [scheduleFrame])

  const zoomBy = useCallback(
    (factor: number) => {
      const el = viewportRef.current
      if (!el) return
      const cam = targetRef.current
      const px = el.clientWidth / 2
      const py = el.clientHeight / 2
      const next = clampZoom(cam.zoom * factor)
      if (next === cam.zoom) return
      const wx = (px - cam.x) / cam.zoom
      const wy = (py - cam.y) / cam.zoom
      cam.zoom = next
      cam.x = px - wx * next
      cam.y = py - wy * next
      scheduleFrame()
    },
    [scheduleFrame],
  )

  // Fit a web or terminal node into the viewport with comfortable margins when
  // entering its interactive mode.
  const focusWebNode = useCallback(
    (id: string, immediate = false) => {
      const node = nodesRef.current.find((n) => n.id === id)
      const el = viewportRef.current
      if (!node || (node.kind !== 'web' && node.kind !== 'terminal' && node.kind !== 'media') || !el) return
      const vw = el.clientWidth
      const vh = el.clientHeight
      if (!vw || !vh) return
      const w = Math.max(1, node.w)
      const h = Math.max(
        1,
        node.h ??
          (node.kind === 'web'
            ? WEB_DEFAULT_HEIGHT
            : node.kind === 'terminal'
              ? TERMINAL_DEFAULT_HEIGHT
              : MEDIA_DEFAULT_HEIGHT),
      )
      const pad = 72
      const zoom = clampZoom(Math.min((vw - pad * 2) / w, (vh - pad * 2) / h, 1.5 * DEFAULT_ZOOM))
      targetRef.current = {
        zoom,
        x: vw / 2 - (node.x + w / 2) * zoom,
        y: vh / 2 - (node.y + h / 2) * zoom,
      }
      if (immediate) {
        if (rafRef.current) {
          cancelAnimationFrame(rafRef.current)
          rafRef.current = 0
        }
        setCameraMoving(false)
        cameraRef.current = { ...targetRef.current }
        applyCamera()
        return
      }
      scheduleFrame()
    },
    [scheduleFrame, applyCamera, setCameraMoving],
  )

  // Frame a text/note node in the viewport (used by double-click to edit).
  const focusNodeInView = useCallback(
    (id: string, immediate = false) => {
      const el = viewportRef.current
      const nodeEl = stageRef.current?.querySelector<HTMLElement>(
        `[data-node-id="${id}"]`,
      )
      if (!el || !nodeEl) return
      const vw = el.clientWidth
      const vh = el.clientHeight
      if (!vw || !vh) return
      const rect = nodeWorldRect(nodeEl)
      if (!rect) return
      const w = Math.max(1, rect.right - rect.left)
      const h = Math.max(1, rect.bottom - rect.top)
      const pad = 72
      const zoom = clampZoom(
        Math.min((vw - pad * 2) / w, (vh - pad * 2) / h, 1.5 * DEFAULT_ZOOM),
      )
      targetRef.current = {
        zoom,
        x: vw / 2 - ((rect.left + rect.right) / 2) * zoom,
        y: vh / 2 - ((rect.top + rect.bottom) / 2) * zoom,
      }
      if (immediate) {
        if (rafRef.current) {
          cancelAnimationFrame(rafRef.current)
          rafRef.current = 0
        }
        setCameraMoving(false)
        cameraRef.current = { ...targetRef.current }
        applyCamera()
        return
      }
      scheduleFrame()
    },
    [nodeWorldRect, scheduleFrame, applyCamera, setCameraMoving],
  )

  // Fit a web node plus its attached DevTools panel into the viewport when the
  // panel opens, so the canvas shows both the page and DevTools side by side.
  const focusWebNodeWithDevTools = useCallback(
    (id: string, immediate = false) => {
      const node = nodesRef.current.find((n) => n.id === id && n.kind === 'web')
      const el = viewportRef.current
      if (!node || node.kind !== 'web' || !el) return
      const vw = el.clientWidth
      const vh = el.clientHeight
      if (!vw || !vh) return
      const nodeH = Math.max(1, node.h ?? WEB_DEFAULT_HEIGHT)
      const w = Math.max(1, node.w) + CANVAS_DEVTOOLS_GAP + CANVAS_DEVTOOLS_WIDTH
      const h = Math.max(nodeH, CANVAS_DEVTOOLS_MIN_HEIGHT)
      const pad = 48
      const zoom = clampZoom(Math.min((vw - pad * 2) / w, (vh - pad * 2) / h, 1.5 * DEFAULT_ZOOM))
      targetRef.current = {
        zoom,
        x: vw / 2 - (node.x + w / 2) * zoom,
        y: vh / 2 - (node.y + h / 2) * zoom,
      }
      if (immediate) {
        if (rafRef.current) {
          cancelAnimationFrame(rafRef.current)
          rafRef.current = 0
        }
        setCameraMoving(false)
        cameraRef.current = { ...targetRef.current }
        applyCamera()
        return
      }
      scheduleFrame()
    },
    [scheduleFrame, applyCamera, setCameraMoving],
  )

  const lastDevToolsFocusKeyRef = useRef('')
  useEffect(() => {
    if (!webDevTools) {
      lastDevToolsFocusKeyRef.current = ''
      return
    }
    const key = webDevTools.nodeId
    if (lastDevToolsFocusKeyRef.current === key) return
    lastDevToolsFocusKeyRef.current = key
    focusWebNodeWithDevTools(webDevTools.nodeId)
  }, [webDevTools, focusWebNodeWithDevTools])

  const resetView = useCallback(() => {
    targetRef.current = { x: 0, y: 0, zoom: DEFAULT_ZOOM }
    scheduleFrame()
  }, [scheduleFrame])

  // Overview: frame every node in the viewport. Fits the real rendered bounds
  // (titles, auto-height notes, media, web cards) with a margin, but never
  // zooms in past 100% and never collapses to the minimum zoom just because
  // the content is small.
  const fitAll = useCallback((immediate = false) => {
    const el = viewportRef.current
    const stage = stageRef.current
    if (!el || !stage) return
    const vw = el.clientWidth
    const vh = el.clientHeight
    if (!vw || !vh) return
    let left = Infinity
    let top = Infinity
    let right = -Infinity
    let bottom = -Infinity
    stage.querySelectorAll<HTMLElement>('[data-node-id]').forEach((nodeEl) => {
      const rect = nodeWorldRect(nodeEl)
      if (!rect) return
      left = Math.min(left, rect.left)
      top = Math.min(top, rect.top)
      right = Math.max(right, rect.right)
      bottom = Math.max(bottom, rect.bottom)
    })
    if (!Number.isFinite(left) || !Number.isFinite(top) || !Number.isFinite(right) || !Number.isFinite(bottom)) {
      resetView()
      return
    }
    const w = Math.max(1, right - left)
    const h = Math.max(1, bottom - top)
    const pad = 72
    // Never zoom in past 100%, but allow going below the wheel minimum when the
    // nodes are spread far apart so the overview really shows every component.
    const zoom = Math.max(
      MIN_ZOOM * 0.1,
      Math.min((vw - pad * 2) / w, (vh - pad * 2) / h, DEFAULT_ZOOM),
    )
    targetRef.current = {
      zoom,
      x: vw / 2 - ((left + right) / 2) * zoom,
      y: vh / 2 - ((top + bottom) / 2) * zoom,
    }
    if (immediate) {
      if (rafRef.current) {
        cancelAnimationFrame(rafRef.current)
        rafRef.current = 0
      }
      setCameraMoving(false)
      cameraRef.current = { ...targetRef.current }
      applyCamera()
      return
    }
    scheduleFrame()
  }, [nodeWorldRect, resetView, scheduleFrame, applyCamera, setCameraMoving])

  // On opening the canvas, restore the interactive web node's framing when one
  // is remembered; otherwise frame every existing node before first paint so
  // content created after panning/zooming never lands off-screen or jumps.
  useLayoutEffect(() => {
    const restoreId = initialInteractiveRef.current
    if (
      restoreId &&
      nodesRef.current.some(
        (n) =>
          n.id === restoreId && (n.kind === 'web' || n.kind === 'terminal'),
      )
    ) {
      focusWebNode(restoreId, true)
      return
    }
    if (!nodesRef.current.length) return
    fitAll(true)
  }, [fitAll, focusWebNode])

  // Double-tap Tab (within 400ms): overview — frame every node in the viewport.
  const lastTabRef = useRef(0)
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (!activeRef.current) return
      if (e.key !== 'Tab' || e.ctrlKey || e.metaKey || e.altKey) return
      // Keep native Tab behaviour for editing surfaces and for embedded web
      // pages (which are handled inside the iframe and never reach this window).
      if (editingId || interactiveWebId || interactiveTerminalId) return
      const target = e.target as HTMLElement | null
      if (
        target &&
        (target.tagName === 'INPUT' ||
          target.tagName === 'TEXTAREA' ||
          target.isContentEditable)
      ) {
        return
      }
      // Canvas UI does not take keyboard focus via Tab, so no focus ring or
      // "selected" state flashes across canvas controls.
      e.preventDefault()
      if (e.repeat || e.shiftKey) return
      const now = performance.now()
      if (now - lastTabRef.current <= 400) {
        lastTabRef.current = 0
        fitAll()
        return
      }
      lastTabRef.current = now
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [editingId, interactiveWebId, interactiveTerminalId, fitAll])

  // Nodes whose screen rect intersects the marquee rectangle. Uses the node
  // rects snapshotted at gesture start so no layout reads happen per frame.
  const hitTestMarquee = useCallback(
    (
      rect: MarqueeRect,
      base: string[],
      rects: Array<{ id: string; left: number; top: number; right: number; bottom: number }>,
    ): string[] => {
      const left = rect.x
      const top = rect.y
      const right = left + rect.w
      const bottom = top + rect.h
      const hits = new Set(base)
      for (const r of rects) {
        if (r.right < left || r.left > right || r.bottom < top || r.top > bottom) continue
        hits.add(r.id)
      }
      return Array.from(hits)
    },
    [],
  )

  const onPointerDown = (e: ReactPointerEvent<HTMLDivElement>) => {
    const el = viewportRef.current
    if (!el) return
    if (quickCreate) setQuickCreate(null)

    // Hand tool (and middle-mouse pan) always pans from wherever the pointer
    // is, even over nodes/workspaces/embedded pages, without triggering them.
    const wantsPan = e.button === 1 || (e.button === 0 && effectiveTool === 'pan')
    if (wantsPan) {
      if (rafRef.current) {
        cancelAnimationFrame(rafRef.current)
        rafRef.current = 0
        targetRef.current = { ...cameraRef.current }
        setCameraMoving(false)
        applyCamera()
      }
      e.preventDefault()
      el.setPointerCapture(e.pointerId)
      const cam = cameraRef.current
      panRef.current = {
        pointerId: e.pointerId,
        startX: e.clientX,
        startY: e.clientY,
        lastClientX: e.clientX,
        lastClientY: e.clientY,
        camX: cam.x,
        camY: cam.y,
      }
      setCameraMoving(true)
      setPanning(true)
      return
    }

    // While a web node is interactive, the first click on the canvas outside it
    // only leaves that mode: keep the selection so the node toolbar stays open.
    if (interactiveWebIdRef.current !== null) {
      setInteractiveWebId(null)
      return
    }
    if (interactiveTerminalIdRef.current !== null) {
      setInteractiveTerminalId(null)
      return
    }
    if (interactiveMediaIdRef.current !== null) {
      setInteractiveMediaId(null)
      return
    }

    // Placement tool: the next click on the canvas drops the armed node under the cursor.
    if (placing && e.button === 0) {
      // Prevent the browser from moving focus after the node mounts, otherwise the
      // freshly focused editor blurs immediately (an empty note would be discarded).
      e.preventDefault()
      const rect = el.getBoundingClientRect()
      const cam = cameraRef.current
      const wx = (e.clientX - rect.left - cam.x) / cam.zoom
      const wy = (e.clientY - rect.top - cam.y) / cam.zoom
      placeTimeRef.current = performance.now()
      const kind = placing
      if (kind === 'workspace') {
        // Draw the frame first; the folder picker opens when the rectangle is released.
        if (rafRef.current) {
          cancelAnimationFrame(rafRef.current)
          rafRef.current = 0
          targetRef.current = { ...cameraRef.current }
          setCameraMoving(false)
          applyCamera()
        }
        el.setPointerCapture(e.pointerId)
        workspaceDrawRef.current = {
          pointerId: e.pointerId,
          startWorldX: wx,
          startWorldY: wy,
          lastWorldX: wx,
          lastWorldY: wy,
        }
        setWorkspaceDraft({ x: wx, y: wy, w: 0, h: 0 })
        return
      }
      setPlacing(null)
      if (kind === 'claudecode' || kind === 'codex' || kind === 'opencode') {
        addNodeAt('terminal', wx, wy, kind)
      } else {
        addNodeAt(kind, wx, wy)
      }
      return
    }

    if (e.button !== 0) return

    // Manual double-click detection on empty canvas: works reliably even when
    // pointer capture / WebView2 suppresses the native dblclick event.
    const targetEl = e.target as HTMLElement | null
    const onEmptyCanvas =
      !targetEl?.closest(
        '.canvas-text, .canvas-tools, .sz-zoom, .canvas-quick-menu',
      )
    if (e.button === 0 && onEmptyCanvas) {
      const now = performance.now()
      const last = lastEmptyClickRef.current
      lastEmptyClickRef.current = { t: now, x: e.clientX, y: e.clientY }
      if (
        last &&
        now - last.t < 380 &&
        Math.hypot(e.clientX - last.x, e.clientY - last.y) < 8 &&
        dblclickCreateRef.current &&
        performance.now() - placeTimeRef.current >= 500
      ) {
        lastEmptyClickRef.current = null
        e.preventDefault()
        openQuickCreate(e.clientX, e.clientY)
        return
      }
    } else {
      lastEmptyClickRef.current = null
    }

    // Clicking empty canvas clears the selection (Shift keeps the base selection for marquee).
    if (!e.shiftKey) setSelectedIds([])

    // Dragging takes over immediately: freeze any running camera easing where it
    // currently is so the content under the pointer does not jump at gesture start.
    if (rafRef.current) {
      cancelAnimationFrame(rafRef.current)
      rafRef.current = 0
      targetRef.current = { ...cameraRef.current }
      setCameraMoving(false)
      applyCamera()
    }
    el.setPointerCapture(e.pointerId)

    const rect = el.getBoundingClientRect()
    const sx = e.clientX - rect.left
    const sy = e.clientY - rect.top
    const snapRects: Array<{ id: string; left: number; top: number; right: number; bottom: number }> =
      []
    stageRef.current?.querySelectorAll<HTMLElement>('[data-node-id]').forEach((nodeEl) => {
      const r = nodeEl.getBoundingClientRect()
      const id = nodeEl.dataset.nodeId
      if (!id) return
      snapRects.push({
        id,
        left: r.left - rect.left,
        top: r.top - rect.top,
        right: r.right - rect.left,
        bottom: r.bottom - rect.top,
      })
    })
    marqueeRef.current = {
      pointerId: e.pointerId,
      startX: sx,
      startY: sy,
      base: e.shiftKey ? selectedIdsRef.current : [],
      last: { x: sx, y: sy, w: 0, h: 0 },
      rects: snapRects,
    }
    paintMarquee({ x: sx, y: sy, w: 0, h: 0 })
  }

  const onPointerMove = (e: ReactPointerEvent<HTMLDivElement>) => {
    const wd = workspaceDrawRef.current
    if (wd && wd.pointerId === e.pointerId) {
      const el = viewportRef.current
      if (!el) return
      const rect = el.getBoundingClientRect()
      const cam = cameraRef.current
      const wx = (e.clientX - rect.left - cam.x) / cam.zoom
      const wy = (e.clientY - rect.top - cam.y) / cam.zoom
      wd.lastWorldX = wx
      wd.lastWorldY = wy
      setWorkspaceDraft({
        x: Math.min(wd.startWorldX, wx),
        y: Math.min(wd.startWorldY, wy),
        w: Math.abs(wx - wd.startWorldX),
        h: Math.abs(wy - wd.startWorldY),
      })
      return
    }
    const p = panRef.current
    if (p && p.pointerId === e.pointerId) {
      p.lastClientX = e.clientX
      p.lastClientY = e.clientY
      // Coalesce panning to one camera/DOM update per frame.
      if (!panRafRef.current) {
        panRafRef.current = requestAnimationFrame(() => {
          panRafRef.current = 0
          const cur = panRef.current
          if (!cur) return
          const cam = cameraRef.current
          cam.x = cur.camX + (cur.lastClientX - cur.startX)
          cam.y = cur.camY + (cur.lastClientY - cur.startY)
          targetRef.current = { ...cam }
          applyCamera()
        })
      }
      return
    }
    const m = marqueeRef.current
    if (!m || m.pointerId !== e.pointerId) return
    const el = viewportRef.current
    if (!el) return
    const rect = el.getBoundingClientRect()
    const cx = e.clientX - rect.left
    const cy = e.clientY - rect.top
    const next: MarqueeRect = {
      x: Math.min(m.startX, cx),
      y: Math.min(m.startY, cy),
      w: Math.abs(cx - m.startX),
      h: Math.abs(cy - m.startY),
    }
    m.last = next
    // Coalesce marquee painting / hit-testing to one update per frame.
    marqueePendingRef.current = next
    if (!marqueeRafRef.current) {
      marqueeRafRef.current = requestAnimationFrame(() => {
        marqueeRafRef.current = 0
        const rect = marqueePendingRef.current
        const active = marqueeRef.current
        if (!rect || !active) return
        paintMarquee(rect)
        if (rect.w > 2 || rect.h > 2) {
          const hits = hitTestMarquee(rect, active.base, active.rects)
          setSelectedIds((prev) => (sameIds(prev, hits) ? prev : hits))
        }
      })
    }
  }

  const endGesture = (e: ReactPointerEvent<HTMLDivElement>) => {
    let ended = false
    const wd = workspaceDrawRef.current
    if (wd && wd.pointerId === e.pointerId) {
      const el = viewportRef.current
      if (el) {
        const rect = el.getBoundingClientRect()
        const cam = cameraRef.current
        wd.lastWorldX = (e.clientX - rect.left - cam.x) / cam.zoom
        wd.lastWorldY = (e.clientY - rect.top - cam.y) / cam.zoom
      }
      workspaceDrawRef.current = null
      setWorkspaceDraft(null)
      setPlacing(null)
      if (e.type !== 'pointercancel') {
        const dx = Math.abs(wd.lastWorldX - wd.startWorldX)
        const dy = Math.abs(wd.lastWorldY - wd.startWorldY)
        if (dx < 8 || dy < 8) {
          // A plain click still produces a default-sized frame centred on the click.
          void createWorkspaceInRect(
            wd.startWorldX - WORKSPACE_DEFAULT_WIDTH / 2,
            wd.startWorldY - WORKSPACE_DEFAULT_HEIGHT / 2,
            WORKSPACE_DEFAULT_WIDTH,
            WORKSPACE_DEFAULT_HEIGHT,
          )
        } else {
          void createWorkspaceInRect(
            Math.min(wd.startWorldX, wd.lastWorldX),
            Math.min(wd.startWorldY, wd.lastWorldY),
            dx,
            dy,
          )
        }
      }
      ended = true
    }
    const p = panRef.current
    if (p && p.pointerId === e.pointerId) {
      if (panRafRef.current) {
        cancelAnimationFrame(panRafRef.current)
        panRafRef.current = 0
      }
      // Flush the final pointer position synchronously before ending the pan.
      const cam = cameraRef.current
      cam.x = p.camX + (p.lastClientX - p.startX)
      cam.y = p.camY + (p.lastClientY - p.startY)
      targetRef.current = { ...cam }
      applyCamera()
      setCameraMoving(false)
      panRef.current = null
      setPanning(false)
      ended = true
    }
    const m = marqueeRef.current
    if (m && m.pointerId === e.pointerId) {
      if (marqueeRafRef.current) {
        cancelAnimationFrame(marqueeRafRef.current)
        marqueeRafRef.current = 0
      }
      marqueePendingRef.current = null
      // Final hit test on release covers fast drags where the last move event
      // arrived before React flushed the previous state.
      if (m.last.w > 2 || m.last.h > 2) {
        const hits = hitTestMarquee(m.last, m.base, m.rects)
        setSelectedIds((prev) => (sameIds(prev, hits) ? prev : hits))
      }
      marqueeRef.current = null
      paintMarquee(null)
      ended = true
    }
    if (ended && viewportRef.current?.hasPointerCapture(e.pointerId)) {
      viewportRef.current.releasePointerCapture(e.pointerId)
    }
  }

  // Double-click empty canvas: drop a new title at that world point.
  const openQuickCreate = useCallback((clientX: number, clientY: number) => {
    const el = viewportRef.current
    if (!el) return
    const rect = el.getBoundingClientRect()
    const cam = cameraRef.current
    const worldX = (clientX - rect.left - cam.x) / cam.zoom
    const worldY = (clientY - rect.top - cam.y) / cam.zoom
    const localX = clientX - rect.left
    const localY = clientY - rect.top
    setQuickCreate({
      x: Math.max(8, Math.min(localX, el.clientWidth - 176)),
      y: Math.max(8, Math.min(localY, el.clientHeight - 126)),
      worldX,
      worldY,
    })
  }, [])

  const onViewportDoubleClick = (e: ReactMouseEvent<HTMLDivElement>) => {
    if (!dblclickCreateRef.current) return
    if (effectiveTool === 'pan') return
    // The second click of a double-click that just placed a node must not open the menu.
    if (performance.now() - placeTimeRef.current < 500) return
    // Already opened by the pointerdown double-click detector below.
    if (quickCreateRef.current) return
    const target = e.target as HTMLElement
    if (target.closest('.canvas-text') || target.closest('.canvas-tools') || target.closest('.sz-zoom') || target.closest('.canvas-quick-menu')) {
      return
    }
    openQuickCreate(e.clientX, e.clientY)
  }

  const selectedSet = new Set(selectedIds)
  const singleSelection = selectedIds.length === 1
  // Workspaces are background frames: render them before all other nodes so
  // cards created inside them always paint above and receive pointer events.
  const renderNodes = [
    ...nodes.filter((n) => n.kind === 'workspace'),
    ...nodes.filter((n) => n.kind !== 'workspace'),
  ]

  return (
    <div
      ref={viewportRef}
      className="canvas-page"
      data-tool={effectiveTool}
      data-grid={gridOn ? 'on' : 'off'}
      data-disable-radius={disableRadiusOn ? 'on' : 'off'}
      data-interact-hint={interactHintOn ? 'on' : 'off'}
      data-placing={placing ?? undefined}
      data-panning={panning ? '' : undefined}
      onPointerDown={onPointerDown}
      onPointerMove={onPointerMove}
      onPointerUp={endGesture}
      onPointerCancel={endGesture}
      onDoubleClick={onViewportDoubleClick}
    >
      <div ref={gridRef} className="canvas-page__grid" aria-hidden="true" />
      <div ref={stageRef} className="canvas-page__stage">
        {renderNodes.map((node) => {
          const selected = selectedSet.has(node.id)
          if (node.kind === 'workspace') {
            return (
              <CanvasWorkspaceNode
                key={node.id}
                node={node}
                selected={selected}
                single={singleSelection}
                resizing={resizingId === node.id}
                labels={t}
                onSelect={() => setSelectedIds([node.id])}
                onPickPath={() => void changeWorkspacePath(node.id)}
                onDelete={() => requestDeleteNodes([node.id])}
                onNodePointerDown={(e) => onNodePointerDown(e, node)}
                onNodePointerMove={onNodePointerMove}
                onNodePointerUp={onNodePointerUp}
                onResizeStart={(e, dir) => startResize(e, node, dir)}
              />
            )
          }
          if (node.kind === 'terminal') {
            return (
              <CanvasTerminalNode
                key={node.id}
                node={node}
                selected={selected}
                single={singleSelection}
                resizing={resizingId === node.id}
                labels={t}
                interactive={interactiveTerminalId === node.id}
                zIndex={zIndexForNode(node.id)}
                onInteractChange={(active) => {
                  if (active) {
                    setSelectedIds([node.id])
                    setEditingId(null)
                    setInteractiveWebId(null)
                    setInteractiveMediaId(null)
                    setInteractiveTerminalId(node.id)
                    focusWebNode(node.id)
                  } else {
                    setInteractiveTerminalId((cur) => (cur === node.id ? null : cur))
                  }
                }}
                onRetryCreate={() => void connectTerminal(node.id)}
                onChangeFontScale={(scale) => changeTerminalFontScale(node.id, scale)}
                onBringToFront={() => bringNodeToFront(node.id)}
                onDelete={() => deleteNode(node.id)}
                onOpenUrl={(url) => openTerminalUrl(node.id, url)}
                onNodePointerDown={(e) => onNodePointerDown(e, node)}
                onNodePointerMove={onNodePointerMove}
                onNodePointerUp={onNodePointerUp}
                onResizeStart={(e, dir) => startResize(e, node, dir)}
              />
            )
          }
          if (node.kind === 'web') {
            return (
              <CanvasWebNode
                key={node.id}
                node={node}
                selected={selected}
                single={singleSelection}
                editing={editingId === node.id}
                selectAll={editSelectAll}
                resizing={resizingId === node.id}
                copySignal={copySignal}
                labels={t}
                proxyBase={proxyBase}
                networkProxy={networkProxyMode}
                zIndex={zIndexForNode(node.id)}
                interactive={interactiveWebId === node.id}
                keepWarm={warmWebIds.has(node.id)}
                onToggleDisableSleep={() => toggleWebDisableSleep(node.id)}
                onInteractChange={(active) => {
                  if (active) {
                    setSelectedIds([node.id])
                    setInteractiveWebId(node.id)
                    setInteractiveTerminalId(null)
                    setInteractiveMediaId(null)
                    if (webDevToolsRef.current?.nodeId === node.id) {
                      focusWebNodeWithDevTools(node.id)
                    } else {
                      focusWebNode(node.id)
                    }
                  } else {
                    setInteractiveWebId((cur) => (cur === node.id ? null : cur))
                  }
                }}
                onSelect={() => {
                  setSelectedIds([node.id])
                  setEditingId((cur) => (cur === node.id ? cur : null))
                  setEditSelectAll(false)
                }}
                onStartEdit={() => {
                  setSelectedIds([node.id])
                  setEditingId(node.id)
                  setEditSelectAll(true)
                }}
                onSubmitUrl={(url) => {
                  setEditingId((cur) => (cur === node.id ? null : cur))
                  setEditSelectAll(false)
                  void fetchWebPreview(node.id, url)
                }}
                onCancelEdit={() => {
                  setEditingId((cur) => (cur === node.id ? null : cur))
                  setEditSelectAll(false)
                }}
                onOpen={() => {
                  const url = node.url
                  if (!url) return
                  // Wails opens the system default browser; fall back to a new tab in a plain browser.
                  AppService.OpenURL(url).catch(() => {
                    window.open(url, '_blank', 'noopener,noreferrer')
                  })
                }}
                onDelete={() => deleteNode(node.id)}
                onSelectWebTab={(tabId) => selectWebTab(node.id, tabId)}
                onAddWebTab={(url) => addWebTab(node.id, url)}
                onCloseWebTab={(tabId) => closeWebTab(node.id, tabId)}
                onWebNavigate={(url, tabId) => navigateWebTab(node.id, url, tabId)}
                onWebMeta={(meta, tabId) => updateWebTabMeta(node.id, meta, tabId)}
                onOpenDevTools={() => toggleWebDevTools(node.id)}
                onOpenAppDevTools={openAppDevTools}
                devTools={
                  webDevTools && webDevTools.nodeId === node.id ? webDevTools : undefined
                }
                devToolsLabels={t}
                onRefreshDevTools={() => resolveWebDevTools(node.id, 'refresh')}
                onCloseDevTools={closeWebDevTools}
                onWebFrameReady={(tabId) => {
                  const panel = webDevToolsRef.current
                  if (!panel || panel.nodeId !== node.id) return
                  const live = nodesRef.current.find(
                    (n) => n.id === node.id && n.kind === 'web',
                  )
                  if (!live || live.kind !== 'web') return
                  const activeId = activeWebTabId(live)
                  if (tabId && activeId && tabId !== activeId) return
                  resolveWebDevTools(node.id, 'auto')
                }}
                onNodePointerDown={(e) => onNodePointerDown(e, node)}
                onNodePointerMove={onNodePointerMove}
                onNodePointerUp={onNodePointerUp}
                onResizeStart={(e, dir) => startResize(e, node, dir)}
              />
            )
          }
          return (
            <CanvasTextNode
              key={node.id}
              node={node}
              selected={selected}
              single={singleSelection}
              editing={editingId === node.id}
              interactive={interactiveMediaId === node.id}
              zIndex={zIndexForNode(node.id)}
              onInteractChange={(active) => {
                if (active) {
                  if (node.kind !== 'media') return
                  setSelectedIds([node.id])
                  setEditingId(null)
                  setInteractiveWebId(null)
                  setInteractiveTerminalId(null)
                  setInteractiveMediaId(node.id)
                  focusWebNode(node.id)
                } else {
                  setInteractiveMediaId((cur) => (cur === node.id ? null : cur))
                }
              }}
              selectAll={editSelectAll}
              resizing={resizingId === node.id}
              copySignal={copySignal}
              labels={t}
              onStartEdit={() => {
                setSelectedIds([node.id])
                setEditingId(node.id)
                setEditSelectAll(false)
              }}
              onFocus={() => focusNodeInView(node.id)}
              onCommit={(text) => commitEdit(node.id, text)}
              onCancel={() => cancelEdit(node.id)}
              onChangeSize={(size) =>
                node.kind === 'note'
                  ? changeNoteSize(node.id, size)
                  : changeTitleSize(node.id, size)
              }
              onChangeColor={(color) => changeTitleColor(node.id, color)}
              onPickMedia={() => pickMediaFor(node.id)}
              onMediaAspect={(ratio, natW, natH, duration) =>
                fitMediaAspect(node.id, ratio, natW, natH, duration)
              }
              onDelete={() => deleteNode(node.id)}
              onNodePointerDown={(e) => onNodePointerDown(e, node)}
              onNodePointerMove={onNodePointerMove}
              onNodePointerUp={onNodePointerUp}
              onResizeStart={(e, dir) => startResize(e, node, dir)}
            />
          )
        })}
        {workspaceDraft && (
          <div
            className="canvas-workspace canvas-workspace--draft"
            style={{
              transform: `translate(${workspaceDraft.x}px, ${workspaceDraft.y}px)`,
              width: `${Math.max(1, workspaceDraft.w)}px`,
              height: `${Math.max(1, workspaceDraft.h)}px`,
            }}
            aria-hidden="true"
          >
            <div className="canvas-workspace__frame" />
          </div>
        )}
        <div ref={guideVRef} className="canvas-guide canvas-guide--v" />
        <div ref={guideHRef} className="canvas-guide canvas-guide--h" />
      </div>

      {nodes.length === 0 && (
        <div className="canvas-empty" aria-live="polite">
          <div className="canvas-empty__icon" aria-hidden="true">
            <Sparkles size={20} strokeWidth={1.8} />
          </div>
          <h2 className="canvas-empty__title">{t.emptyTitle}</h2>
          <p className="canvas-empty__hint">{t.emptyHint}</p>
          <div className="canvas-empty__actions">
            {(
              [
                { kind: 'title', label: t.addTitle, Icon: Type },
                { kind: 'media', label: t.addMedia, Icon: ImageIcon },
                { kind: 'note', label: t.addNote, Icon: StickyNote },
                { kind: 'web', label: t.addWeb, Icon: Globe },
                { kind: 'terminal', label: t.addTerminal, Icon: Terminal },
                { kind: 'workspace', label: t.addWorkspace, Icon: FolderOpen },
              ] as const
            ).map(({ kind, label, Icon }) => (
              <button
                key={kind}
                type="button"
                className="canvas-empty__btn"
                onPointerDown={(e) => e.stopPropagation()}
                onClick={() => {
                  if (kind === 'workspace') setPlacing('workspace')
                  else addNodeAtViewportCenter(kind)
                }}
              >
                <Icon size={14} strokeWidth={2} aria-hidden="true" />
                <span>{label}</span>
              </button>
            ))}
          </div>
        </div>
      )}

      <div
        ref={marqueeBoxRef}
        className="canvas-marquee"
        style={{ display: 'none' }}
        aria-hidden="true"
      />

      {quickCreate && (
        <div
          className="canvas-quick-menu"
          role="menu"
          aria-label={t.addTitle}
          style={{ left: `${quickCreate.x}px`, top: `${quickCreate.y}px` }}
          onPointerDown={(e) => e.stopPropagation()}
        >
          {(
            [
              { kind: 'title', label: t.addTitle, Icon: Type },
              { kind: 'media', label: t.addMedia, Icon: ImageIcon },
              { kind: 'note', label: t.addNote, Icon: StickyNote },
              { kind: 'web', label: t.addWeb, Icon: Globe },
              { kind: 'terminal', label: t.addTerminal, Icon: Terminal },
              { kind: 'workspace', label: t.addWorkspace, Icon: FolderOpen },
            ] as const
          ).map(({ kind, label, Icon }) => (
            <button
              key={kind}
              type="button"
              role="menuitem"
              className="canvas-quick-menu__item"
              onClick={() => {
                const point = quickCreate
                setQuickCreate(null)
                if (kind === 'workspace') setPlacing('workspace')
                else addNodeAt(kind, point.worldX, point.worldY)
              }}
            >
              <Icon size={15} strokeWidth={1.8} aria-hidden="true" />
              <span>{label}</span>
            </button>
          ))}
          <span className="canvas-quick-menu__sep" role="separator" aria-hidden="true" />
          {AGENT_TOOLBAR_ITEMS.map((item) => {
            const label = agentIconLabel(item.icon)
            return (
              <button
                key={item.id}
                type="button"
                role="menuitem"
                className="canvas-quick-menu__item"
                onClick={() => {
                  const point = quickCreate
                  setQuickCreate(null)
                  addNodeAt('terminal', point.worldX, point.worldY, item.id)
                }}
              >
                <AgentIcon name={item.icon} size={15} />
                <span>{label}</span>
              </button>
            )
          })}
        </div>
      )}

      <input
        ref={fileInputRef}
        type="file"
        accept="image/*,video/*"
        style={{ display: 'none' }}
        onChange={onPickMediaFile}
      />

      {toolsPresence.mounted && (
        <ArcTooltipProvider>
          <div
            className={`canvas-tools-group canvas-tools-group--${toolsPos}`}
            data-state={toolsPresence.state}
            data-animate={toolsAnimate ? 'true' : undefined}
            onPointerDown={(e) => e.stopPropagation()}
          >
          <div
            className={`sz-zoom canvas-tools canvas-tools--${toolsPos}`}
            role="group"
            aria-label={t.toolsGroup}
          >
          <ArcTooltip content={t.addTitle} side={toolsTipSide}>
            <button
              type="button"
              className={`sz-icon-btn${placing === 'title' ? ' is-active' : ''}`}
              onClick={() => setPlacing((prev) => (prev === 'title' ? null : 'title'))}
              onDoubleClick={(e) => {
                e.stopPropagation()
                setPlacing(null)
                addNodeAtViewportCenter('title')
              }}
              aria-label={t.addTitle}
              aria-pressed={placing === 'title'}
            >
              <Type size={14} strokeWidth={2} />
            </button>
          </ArcTooltip>
          <ArcTooltip content={t.addMedia} side={toolsTipSide}>
            <button
              type="button"
              className={`sz-icon-btn${placing === 'media' ? ' is-active' : ''}`}
              onClick={() => setPlacing((prev) => (prev === 'media' ? null : 'media'))}
              onDoubleClick={(e) => {
                e.stopPropagation()
                setPlacing(null)
                addNodeAtViewportCenter('media')
              }}
              aria-label={t.addMedia}
              aria-pressed={placing === 'media'}
            >
              <ImageIcon size={14} strokeWidth={2} />
            </button>
          </ArcTooltip>
          <ArcTooltip content={t.addNote} side={toolsTipSide}>
            <button
              type="button"
              className={`sz-icon-btn${placing === 'note' ? ' is-active' : ''}`}
              onClick={() => setPlacing((prev) => (prev === 'note' ? null : 'note'))}
              onDoubleClick={(e) => {
                e.stopPropagation()
                setPlacing(null)
                addNodeAtViewportCenter('note')
              }}
              aria-label={t.addNote}
              aria-pressed={placing === 'note'}
            >
              <StickyNote size={14} strokeWidth={2} />
            </button>
          </ArcTooltip>
          <ArcTooltip content={t.addWeb} side={toolsTipSide}>
            <button
              type="button"
              className={`sz-icon-btn${placing === 'web' ? ' is-active' : ''}`}
              onClick={() => setPlacing((prev) => (prev === 'web' ? null : 'web'))}
              onDoubleClick={(e) => {
                e.stopPropagation()
                setPlacing(null)
                addNodeAtViewportCenter('web')
              }}
              aria-label={t.addWeb}
              aria-pressed={placing === 'web'}
            >
              <Globe size={14} strokeWidth={2} />
            </button>
          </ArcTooltip>
          <ArcTooltip content={t.addTerminal} side={toolsTipSide}>
            <button
              type="button"
              className={`sz-icon-btn${placing === 'terminal' ? ' is-active' : ''}`}
              onClick={() => setPlacing((prev) => (prev === 'terminal' ? null : 'terminal'))}
              onDoubleClick={(e) => {
                e.stopPropagation()
                setPlacing(null)
                addNodeAtViewportCenter('terminal')
              }}
              aria-label={t.addTerminal}
              aria-pressed={placing === 'terminal'}
            >
              <Terminal size={14} strokeWidth={2} />
            </button>
          </ArcTooltip>
          <ArcTooltip content={t.addWorkspace} side={toolsTipSide}>
            <button
              type="button"
              className={`sz-icon-btn${placing === 'workspace' ? ' is-active' : ''}`}
              onClick={() =>
                setPlacing((prev) => (prev === 'workspace' ? null : 'workspace'))
              }
              onDoubleClick={(e) => {
                e.stopPropagation()
                setPlacing('workspace')
              }}
              aria-label={t.addWorkspace}
              aria-pressed={placing === 'workspace'}
            >
              <FolderOpen size={14} strokeWidth={2} />
            </button>
          </ArcTooltip>
          </div>
          <div
            className={`sz-zoom canvas-tools canvas-tools--${toolsPos}`}
            role="group"
            aria-label="Agents"
          >
            {AGENT_TOOLBAR_ITEMS.map((item) => {
              const label = agentIconLabel(item.icon)
              return (
                <ArcTooltip key={item.id} content={label} side={toolsTipSide}>
                  <button
                    type="button"
                    className={`sz-icon-btn${placing === item.id ? ' is-active' : ''}`}
                    aria-label={label}
                    aria-pressed={placing === item.id}
                    onClick={() => setPlacing((prev) => (prev === item.id ? null : item.id))}
                    onDoubleClick={(e) => {
                      e.stopPropagation()
                      setPlacing(null)
                      addNodeAtViewportCenter('terminal', item.id)
                    }}
                  >
                    <AgentIcon name={item.icon} size={16} />
                  </button>
                </ArcTooltip>
              )
            })}
          </div>
          </div>
        </ArcTooltipProvider>
      )}

      <div className="canvas-plugin-dock">
        <ArcTooltipProvider>
          <div
            className="sz-zoom canvas-plugin-entry"
            role="group"
            aria-label={t.plugins}
            onPointerDown={(e) => e.stopPropagation()}
          >
            <ArcTooltip content={t.plugins} side="left">
              <button
                type="button"
                className="sz-icon-btn"
                aria-label={t.plugins}
              >
                <ShoppingBag size={15} strokeWidth={2} />
              </button>
            </ArcTooltip>
          </div>
        </ArcTooltipProvider>
      </div>

      <div className="canvas-zoombar">
        <ArcTooltipProvider>
          <div
            className="sz-zoom"
            role="group"
            aria-label={t.zoomGroup}
            // Keep toolbar clicks from starting a pan gesture on the viewport.
            onPointerDown={(e) => e.stopPropagation()}
          >
            <ArcTooltip content={tool === 'pan' ? t.toSelect : t.toHand} side="top">
              <button
                type="button"
                className={`sz-icon-btn${tool === 'pan' ? ' is-active' : ''}`}
                onClick={() => setTool((prev) => (prev === 'pan' ? 'select' : 'pan'))}
                aria-label={tool === 'pan' ? t.toSelect : t.toHand}
              >
                {tool === 'pan' ? (
                  <Hand size={14} strokeWidth={2} />
                ) : (
                  <MousePointer2 size={14} strokeWidth={2} />
                )}
              </button>
            </ArcTooltip>
            <ArcTooltip content={t.zoomOut} side="top">
              <button
                type="button"
                className="sz-icon-btn"
                onClick={() => zoomBy(1 / 1.2)}
                aria-label={t.zoomOut}
              >
                <Minus size={14} strokeWidth={2} />
              </button>
            </ArcTooltip>
            <ArcTooltip content={t.reset} side="top">
              <button
                type="button"
                ref={zoomReadoutRef}
                className="sz-readout"
                onClick={resetView}
                aria-label={t.reset}
              >
                100%
              </button>
            </ArcTooltip>
            <ArcTooltip content={t.zoomIn} side="top">
              <button
                type="button"
                className="sz-icon-btn"
                onClick={() => zoomBy(1.2)}
                aria-label={t.zoomIn}
              >
                <Plus size={14} strokeWidth={2} />
              </button>
            </ArcTooltip>
            <ArcTooltip content={t.fit} side="top">
              <button
                type="button"
                className="sz-icon-btn"
                onClick={() => fitAll()}
                aria-label={t.fit}
              >
                <Maximize2 size={13} strokeWidth={2} />
              </button>
            </ArcTooltip>
          </div>
        </ArcTooltipProvider>

        <ArcTooltipProvider>
          <div
            className="sz-zoom canvas-history"
            role="group"
            aria-label={t.historyGroup}
            onPointerDown={(e) => e.stopPropagation()}
          >
            <ArcTooltip content={t.undo} side="top">
              <button
                type="button"
                className="sz-icon-btn"
                onClick={undo}
                disabled={!canUndo}
                aria-label={t.undo}
              >
                <Undo2 size={14} strokeWidth={2} />
              </button>
            </ArcTooltip>
            <ArcTooltip content={t.redo} side="top">
              <button
                type="button"
                className="sz-icon-btn"
                onClick={redo}
                disabled={!canRedo}
                aria-label={t.redo}
              >
                <Redo2 size={14} strokeWidth={2} />
              </button>
            </ArcTooltip>
          </div>
        </ArcTooltipProvider>
      </div>

      {pendingWorkspaceDelete && (
        <div
          className="canvas-confirm-backdrop"
          onPointerDown={(e) => {
            e.stopPropagation()
            if (e.target === e.currentTarget) setPendingWorkspaceDelete(null)
          }}
          onDoubleClick={(e) => e.stopPropagation()}
        >
          <div
            className="canvas-confirm"
            role="dialog"
            aria-modal="true"
            aria-label={t.workspaceDeleteTitle}
          >
            <div className="canvas-confirm__title">{t.workspaceDeleteTitle}</div>
            <div className="canvas-confirm__desc">
              {t.workspaceDeleteMessage(pendingWorkspaceDelete.contentIds.length)}
            </div>
            <div className="canvas-confirm__actions">
              <button
                type="button"
                className="canvas-confirm__btn"
                onClick={() => setPendingWorkspaceDelete(null)}
              >
                {t.workspaceDeleteCancel}
              </button>
              <button
                type="button"
                className="canvas-confirm__btn"
                onClick={() => {
                  const ids = pendingWorkspaceDelete.ids
                  setPendingWorkspaceDelete(null)
                  deleteNodes(ids)
                }}
              >
                {t.workspaceDeleteOnly}
              </button>
              <button
                type="button"
                className="canvas-confirm__btn canvas-confirm__btn--danger"
                onClick={() => {
                  const { ids, contentIds } = pendingWorkspaceDelete
                  setPendingWorkspaceDelete(null)
                  deleteNodes([...ids, ...contentIds])
                }}
              >
                {t.workspaceDeleteAll}
              </button>
            </div>
          </div>
        </div>
      )}

    </div>
  )
}
