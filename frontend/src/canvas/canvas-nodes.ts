/** Canvas text node model and localStorage persistence. */

/** Canvas visual baseline: 100% zoom renders the world at 0.62 screen scale. */
export const CANVAS_BASE_ZOOM = 0.62
/** New canvas objects are sized in world units so they keep the same visual
 *  size at the new 100% baseline as the old defaults had at 100%. */
export const DEFAULT_OBJECT_SCALE = 1 / CANVAS_BASE_ZOOM

const scaledObject = (value: number) => Math.round(value * DEFAULT_OBJECT_SCALE * 100) / 100

export const TITLE_MIN_SIZE = Math.round(12 * DEFAULT_OBJECT_SCALE)
export const TITLE_MAX_SIZE = Math.round(1024 * DEFAULT_OBJECT_SCALE)
export const DEFAULT_TITLE_SIZE = Math.round(64 * DEFAULT_OBJECT_SCALE)

export const NOTE_MIN_WIDTH = Math.round(240 * DEFAULT_OBJECT_SCALE)
export const NOTE_DEFAULT_WIDTH = scaledObject(344.741)
export const NOTE_MIN_HEIGHT = Math.round(64 * DEFAULT_OBJECT_SCALE)
export const NOTE_DEFAULT_HEIGHT = scaledObject(191.448)
export const NOTE_MIN_SCALE = 0.3
export const NOTE_MAX_SCALE = 8

export function clampNoteScale(scale: number): number {
  if (!Number.isFinite(scale) || scale <= 0) return 1
  return Math.min(NOTE_MAX_SCALE, Math.max(NOTE_MIN_SCALE, Math.round(scale * 1000) / 1000))
}

/** Base font size for notes at scale 1 (matches --canvas-note-scale in CSS). */
export const NOTE_BASE_FONT_SIZE = 28
export const NOTE_MIN_FONT_SIZE = Math.round(NOTE_BASE_FONT_SIZE * NOTE_MIN_SCALE)
export const NOTE_MAX_FONT_SIZE = Math.round(NOTE_BASE_FONT_SIZE * NOTE_MAX_SCALE)
export const MEDIA_MIN_WIDTH = Math.round(80 * DEFAULT_OBJECT_SCALE)
export const MEDIA_MIN_HEIGHT = Math.round(60 * DEFAULT_OBJECT_SCALE)
export const MEDIA_DEFAULT_WIDTH = Math.round(360 * DEFAULT_OBJECT_SCALE)
export const MEDIA_DEFAULT_HEIGHT = Math.round(220 * DEFAULT_OBJECT_SCALE)
export const MEDIA_FIT_MAX_SIDE = Math.round(420 * DEFAULT_OBJECT_SCALE)
export const WEB_MIN_WIDTH = Math.round(280 * DEFAULT_OBJECT_SCALE)
export const WEB_DEFAULT_WIDTH = scaledObject(365.31)
export const WEB_MIN_HEIGHT = Math.round(140 * DEFAULT_OBJECT_SCALE)
export const WEB_DEFAULT_HEIGHT = scaledObject(223.493)
export const TERMINAL_MIN_WIDTH = Math.round(300 * DEFAULT_OBJECT_SCALE)
export const TERMINAL_DEFAULT_WIDTH = Math.round(520 * DEFAULT_OBJECT_SCALE)
export const TERMINAL_MIN_HEIGHT = Math.round(160 * DEFAULT_OBJECT_SCALE)
export const TERMINAL_DEFAULT_HEIGHT = Math.round(340 * DEFAULT_OBJECT_SCALE)
export const TERMINAL_FONT_SCALE_MIN = 0.5
export const TERMINAL_FONT_SCALE_MAX = 2.5
export const TERMINAL_FONT_SCALE_DEFAULT = 1

export function clampTerminalFontScale(scale: number): number {
  if (!Number.isFinite(scale) || scale <= 0) return TERMINAL_FONT_SCALE_DEFAULT
  const clamped = Math.min(TERMINAL_FONT_SCALE_MAX, Math.max(TERMINAL_FONT_SCALE_MIN, scale))
  return Math.round(clamped * 100) / 100
}
export const WORKSPACE_MIN_WIDTH = Math.round(360 * DEFAULT_OBJECT_SCALE)
export const WORKSPACE_MIN_HEIGHT = Math.round(260 * DEFAULT_OBJECT_SCALE)
export const WORKSPACE_DEFAULT_WIDTH = Math.round(980 * DEFAULT_OBJECT_SCALE)
export const WORKSPACE_DEFAULT_HEIGHT = Math.round(680 * DEFAULT_OBJECT_SCALE)

export interface CanvasTitleNode {
  id: string
  kind: 'title'
  x: number
  y: number
  text: string
  /** Font size in world pixels. */
  size: number
  /** Text colour; omitted means the theme's default text colour. */
  color?: string
}

export interface CanvasNoteNode {
  id: string
  kind: 'note'
  x: number
  y: number
  text: string
  w: number
  /** Minimum card height in world pixels; omitted means auto height from content. */
  h?: number
  /** Uniform scale for the note's text and padding; omitted means 1. */
  scale?: number
}

export interface CanvasMediaNode {
  id: string
  kind: 'media'
  mediaType: 'image' | 'video'
  x: number
  y: number
  w: number
  h: number
  /** Data URL for images, object URL for local videos, or a remote URL. */
  src: string
  /** IndexedDB key for local video blobs (object URLs cannot survive a restart). */
  mediaRef?: string
  /** Original file name shown in the media badge. */
  name?: string
  /** Natural pixel dimensions of the media. */
  naturalW?: number
  naturalH?: number
  /** Video duration in seconds. */
  duration?: number
}

export type CanvasWebStatus = 'empty' | 'loading' | 'ready' | 'error'

/** One page inside a web group's tab strip. */
export interface CanvasWebTab {
  id: string
  url: string
  status: CanvasWebStatus
  title?: string
  description?: string
  siteName?: string
  favicon?: string
  image?: string
  embeddable?: boolean
  error?: string
}

export function newWebTab(partial: Partial<CanvasWebTab> = {}): CanvasWebTab {
  return {
    id: `t_${Math.random().toString(36).slice(2, 8)}${Date.now().toString(36).slice(-3)}`,
    url: '',
    status: 'empty',
    ...partial,
  }
}

export interface CanvasWebNode {
  id: string
  kind: 'web'
  x: number
  y: number
  w: number
  h?: number
  url: string
  title?: string
  description?: string
  siteName?: string
  favicon?: string
  image?: string
  /** False when the target site forbids iframe embedding; shows a bookmark card instead. */
  embeddable?: boolean
  status?: CanvasWebStatus
  error?: string
  /** Tabs of the web group; top-level url/status/... mirror the active tab. */
  tabs?: CanvasWebTab[]
  activeTabId?: string
  /** Keep this page live and never hibernate it (useful for video/real-time pages). */
  disableSleep?: boolean
}

export interface CanvasTerminalNode {
  id: string
  kind: 'terminal'
  x: number
  y: number
  w: number
  h: number
  /** Local PTY session id from TerminalService; empty while creating. */
  sessionId?: string
  title?: string
  cwd?: string
  error?: string
  /** User font-size multiplier on top of the node-size-derived terminal scale. */
  fontScale?: number
}

export interface CanvasWorkspaceNode {
  id: string
  kind: 'workspace'
  x: number
  y: number
  w: number
  h: number
  /** Filesystem path bound to this region; terminals created inside use it as cwd. */
  path: string
}

export type CanvasNode =
  | CanvasTitleNode
  | CanvasNoteNode
  | CanvasMediaNode
  | CanvasWebNode
  | CanvasTerminalNode
  | CanvasWorkspaceNode

export type CanvasResizeDir = 'n' | 's' | 'e' | 'w' | 'ne' | 'nw' | 'se' | 'sw'

const STORAGE_KEY = 'anser:canvas.nodes.v1'

function isLoopbackHostname(hostname: string): boolean {
  return hostname === '127.0.0.1' || hostname === 'localhost' || hostname === '::1' || hostname === '[::1]'
}

const PROXY_B32_ALPHABET = 'abcdefghijklmnopqrstuvwxyz234567'

function base32EncodeLower(input: string): string {
  const bytes = new TextEncoder().encode(input)
  let bits = 0
  let value = 0
  let out = ''
  for (const byte of bytes) {
    value = (value << 8) | byte
    bits += 8
    while (bits >= 5) {
      out += PROXY_B32_ALPHABET[(value >>> (bits - 5)) & 31]
      bits -= 5
    }
  }
  if (bits > 0) out += PROXY_B32_ALPHABET[(value << (5 - bits)) & 31]
  return out
}

function base32DecodeLower(input: string): string {
  const clean = input.toLowerCase().replace(/[^a-z2-7]/g, '')
  let bits = 0
  let value = 0
  const out: number[] = []
  for (const ch of clean) {
    const idx = PROXY_B32_ALPHABET.indexOf(ch)
    if (idx < 0) continue
    value = (value << 5) | idx
    bits += 5
    if (bits >= 8) {
      out.push((value >>> (bits - 8)) & 255)
      bits -= 8
    }
  }
  try {
    return new TextDecoder().decode(new Uint8Array(out))
  } catch {
    return ''
  }
}

function decodeSiteProxyHost(hostport: string): string {
  const host = hostport.toLowerCase().replace(/\.$/, '')
  if (!host.endsWith('.localhost')) return ''
  const token = host.slice(0, -'.localhost'.length).replace(/\./g, '')
  if (!token) return ''
  const raw = base32DecodeLower(token)
  if (!/^https?:\/\/[^/]+$/i.test(raw)) return ''
  return raw
}

/** Build a per-site localhost proxy URL whose path mirrors the upstream path. */
export function buildSiteProxyUrl(raw: string, proxyBase: string): string {
  try {
    const source = /^https?:\/\//i.test(raw) ? raw : `https://${raw}`
    const u = new URL(source)
    if (u.protocol !== 'http:' && u.protocol !== 'https:') return ''
    const baseUrl = new URL(proxyBase)
    const encoded = base32EncodeLower(`${u.protocol}//${u.host}`)
    const labels: string[] = []
    for (let i = 0; i < encoded.length; i += 60) labels.push(encoded.slice(i, i + 60))
    const host = `${labels.join('.')}.localhost`
    const port = baseUrl.port ? `:${baseUrl.port}` : ''
    return `${baseUrl.protocol}//${host}${port}${u.pathname || '/'}${u.search}${u.hash}`
  } catch {
    return ''
  }
}

/** Recover the original upstream URL from a local proxy URL. */
export function unwrapLocalProxyUrl(raw: string): string {
  try {
    const u = new URL(raw)
    if (u.hostname.endsWith('.localhost')) {
      const upstreamOrigin = decodeSiteProxyHost(u.host)
      if (upstreamOrigin) return `${upstreamOrigin}${u.pathname}${u.search}${u.hash}`
      return raw
    }
    if (!isLoopbackHostname(u.hostname) || !u.pathname.startsWith('/p/')) return raw
    const rest = u.pathname.slice(3)
    const slash = rest.indexOf('/')
    if (slash <= 0) return raw
    const scheme = rest.slice(0, slash)
    if (scheme !== 'http' && scheme !== 'https') return raw
    const after = rest.slice(slash + 1)
    const hostEnd = after.indexOf('/')
    const host = hostEnd < 0 ? after : after.slice(0, hostEnd)
    const path = hostEnd < 0 ? '/' : after.slice(hostEnd)
    if (!host) return raw
    return `${scheme}://${host}${path}${u.search}${u.hash}`
  } catch {
    return raw
  }
}

/**
 * Normalize a URL reported by a proxied page so the canvas never stores or
 * navigates to the local 127.0.0.1 proxy origin itself. Stray proxy-origin paths
 * (which a relative page navigation would otherwise produce) are resolved
 * against the current upstream page.
 */
export function normalizeWebNavigateUrl(
  raw: string,
  proxyBase: string,
  fallbackUrl: string,
): string {
  const value = raw.trim()
  if (!value) return ''
  try {
    const u = new URL(value)
    if (u.protocol !== 'http:' && u.protocol !== 'https:') return ''
    const unwrapped = unwrapLocalProxyUrl(u.href)
    if (unwrapped !== u.href) return unwrapped
    let proxyOrigin = ''
    try {
      proxyOrigin = proxyBase ? new URL(proxyBase).origin : ''
    } catch {
      proxyOrigin = ''
    }
    if (proxyOrigin && u.origin === proxyOrigin) {
      if (u.pathname.startsWith('/p/')) return ''
      const fallback = unwrapLocalProxyUrl(fallbackUrl.trim())
      if (!fallback) return ''
      try {
        const base = new URL(/^https?:\/\//i.test(fallback) ? fallback : `https://${fallback}`)
        return new URL(u.pathname + u.search + u.hash, base.href).href
      } catch {
        return ''
      }
    }
    return u.href
  } catch {
    return ''
  }
}

/** Old preset names stored by earlier versions of the canvas. */
const LEGACY_TITLE_SIZES: Record<string, number> = {
  s: 32,
  m: 64,
  l: 128,
  xl: 256,
  xxl: 512,
}

export function clampTitleSize(size: number): number {
  return Math.min(TITLE_MAX_SIZE, Math.max(TITLE_MIN_SIZE, Math.round(size)))
}

export function loadCanvasNodes(): CanvasNode[] {
  try {
    const raw = localStorage.getItem(STORAGE_KEY)
    if (!raw) return []
    const parsed: unknown = JSON.parse(raw)
    if (!Array.isArray(parsed)) return []
    const nodes: CanvasNode[] = []
    for (const item of parsed) {
      if (!item || typeof item !== 'object') continue
      const rec = item as Record<string, unknown>
      const id = typeof rec.id === 'string' ? rec.id : ''
      if (!id) continue
      const x = Number.isFinite(Number(rec.x)) ? Number(rec.x) : 0
      const y = Number.isFinite(Number(rec.y)) ? Number(rec.y) : 0
      if (rec.kind === 'title' && typeof rec.text === 'string') {
        let size = DEFAULT_TITLE_SIZE
        if (typeof rec.size === 'number' && Number.isFinite(rec.size)) {
          size = clampTitleSize(rec.size)
        } else if (typeof rec.size === 'string' && rec.size in LEGACY_TITLE_SIZES) {
          size = LEGACY_TITLE_SIZES[rec.size]!
        }
        let color: string | undefined
        if (typeof rec.color === 'string' && /^#[0-9a-fA-F]{3,8}$/.test(rec.color)) {
          color = rec.color
        }
        nodes.push({ id, kind: 'title', x, y, text: rec.text, size, ...(color ? { color } : {}) })
      } else if (rec.kind === 'note' && typeof rec.text === 'string') {
        const w = Number(rec.w)
        const h = Number(rec.h)
        const rawScale = Number(rec.scale)
        const scale =
          Number.isFinite(rawScale) && rawScale > 0 ? clampNoteScale(rawScale) : undefined
        nodes.push({
          id,
          kind: 'note',
          x,
          y,
          text: rec.text,
          w: Math.max(NOTE_MIN_WIDTH, Number.isFinite(w) ? w : NOTE_DEFAULT_WIDTH),
          ...(Number.isFinite(h) && h >= NOTE_MIN_HEIGHT ? { h: Math.round(h) } : {}),
          ...(scale !== undefined && scale !== 1 ? { scale } : {}),
        })
      } else if (rec.kind === 'web') {
        const w = Number(rec.w)
        const hg = Number(rec.h)
        const str = (key: string) =>
          typeof rec[key] === 'string' && (rec[key] as string).trim()
            ? (rec[key] as string)
            : undefined
        const rawStatus = rec.status
        const status: CanvasWebStatus =
          rawStatus === 'loading' || rawStatus === 'ready' || rawStatus === 'error'
            ? rawStatus
            : str('url')
              ? 'ready'
              : 'empty'
        const webStatus: CanvasWebStatus = status === 'loading' ? 'ready' : status
        const node: CanvasWebNode = {
          id,
          kind: 'web',
          x,
          y,
          w: Math.max(WEB_MIN_WIDTH, Number.isFinite(w) ? w : WEB_DEFAULT_WIDTH),
          ...(Number.isFinite(hg) && hg >= WEB_MIN_HEIGHT
            ? { h: Math.round(hg * 1000) / 1000 }
            : {}),
          url: typeof rec.url === 'string' ? unwrapLocalProxyUrl(rec.url) : '',
          ...(str('title') ? { title: str('title') } : {}),
          ...(str('description') ? { description: str('description') } : {}),
          ...(str('siteName') ? { siteName: str('siteName') } : {}),
          ...(str('favicon') ? { favicon: str('favicon') } : {}),
          ...(str('image') ? { image: str('image') } : {}),
          ...(typeof rec.embeddable === 'boolean' ? { embeddable: rec.embeddable } : {}),
          ...(rec.disableSleep === true ? { disableSleep: true } : {}),
          status: webStatus,
          ...(str('error') ? { error: str('error') } : {}),
        }
        const rawTabs = Array.isArray(rec.tabs) ? rec.tabs : []
        const tabs: CanvasWebTab[] = []
        for (const rawTab of rawTabs) {
          if (!rawTab || typeof rawTab !== 'object') continue
          const tr = rawTab as Record<string, unknown>
          const tabId = typeof tr.id === 'string' && tr.id ? tr.id : ''
          if (!tabId) continue
          const tStatusRaw = tr.status
          const tStatus: CanvasWebStatus =
            tStatusRaw === 'loading' || tStatusRaw === 'ready' || tStatusRaw === 'error'
              ? tStatusRaw
              : typeof tr.url === 'string' && tr.url
                ? 'ready'
                : 'empty'
          const ts = (key: string) =>
            typeof tr[key] === 'string' && (tr[key] as string).trim()
              ? (tr[key] as string)
              : undefined
          tabs.push({
            id: tabId,
            url: typeof tr.url === 'string' ? unwrapLocalProxyUrl(tr.url) : '',
            status: tStatus === 'loading' ? 'ready' : tStatus,
            ...(ts('title') ? { title: ts('title') } : {}),
            ...(ts('description') ? { description: ts('description') } : {}),
            ...(ts('siteName') ? { siteName: ts('siteName') } : {}),
            ...(ts('favicon') ? { favicon: ts('favicon') } : {}),
            ...(ts('image') ? { image: ts('image') } : {}),
            ...(typeof tr.embeddable === 'boolean' ? { embeddable: tr.embeddable } : {}),
            ...(ts('error') ? { error: ts('error') } : {}),
          })
        }
        if (!tabs.length) {
          tabs.push(
            newWebTab({
              url: node.url,
              status: webStatus,
              ...(node.title ? { title: node.title } : {}),
              ...(node.description ? { description: node.description } : {}),
              ...(node.siteName ? { siteName: node.siteName } : {}),
              ...(node.favicon ? { favicon: node.favicon } : {}),
              ...(node.image ? { image: node.image } : {}),
              ...(node.embeddable !== undefined ? { embeddable: node.embeddable } : {}),
              ...(node.error ? { error: node.error } : {}),
            }),
          )
        }
        const wantedActive = typeof rec.activeTabId === 'string' ? rec.activeTabId : ''
        const activeTab = tabs.find((tab) => tab.id === wantedActive) ?? tabs[0]!
        node.tabs = tabs
        node.activeTabId = activeTab.id
        node.url = activeTab.url
        node.status = activeTab.status
        node.title = activeTab.title
        node.description = activeTab.description
        node.siteName = activeTab.siteName
        node.favicon = activeTab.favicon
        node.image = activeTab.image
        node.embeddable = activeTab.embeddable
        node.error = activeTab.error
        nodes.push(node)
      } else if (rec.kind === 'terminal') {
        const w = Number(rec.w)
        const h = Number(rec.h)
        const rawFontScale = Number(rec.fontScale)
        const str = (key: string) =>
          typeof rec[key] === 'string' && (rec[key] as string).trim()
            ? (rec[key] as string)
            : undefined
        nodes.push({
          id,
          kind: 'terminal',
          x,
          y,
          w: Math.max(TERMINAL_MIN_WIDTH, Number.isFinite(w) ? w : TERMINAL_DEFAULT_WIDTH),
          h: Math.max(TERMINAL_MIN_HEIGHT, Number.isFinite(h) ? h : TERMINAL_DEFAULT_HEIGHT),
          ...(str('sessionId') ? { sessionId: str('sessionId') } : {}),
          ...(str('title') ? { title: str('title') } : {}),
          ...(str('cwd') ? { cwd: str('cwd') } : {}),
          ...(str('error') ? { error: str('error') } : {}),
          ...(Number.isFinite(rawFontScale) && rawFontScale > 0
            ? { fontScale: clampTerminalFontScale(rawFontScale) }
            : {}),
        })
      } else if (rec.kind === 'workspace' && typeof rec.path === 'string') {
        const w = Number(rec.w)
        const h = Number(rec.h)
        nodes.push({
          id,
          kind: 'workspace',
          x,
          y,
          w: Math.max(WORKSPACE_MIN_WIDTH, Number.isFinite(w) ? w : WORKSPACE_DEFAULT_WIDTH),
          h: Math.max(WORKSPACE_MIN_HEIGHT, Number.isFinite(h) ? h : WORKSPACE_DEFAULT_HEIGHT),
          path: rec.path.trim(),
        })
      } else if (rec.kind === 'media') {
        const w = Number(rec.w)
        const h = Number(rec.h)
        const natW = Number(rec.naturalW)
        const natH = Number(rec.naturalH)
        const duration = Number(rec.duration)
        const mediaRef = typeof rec.mediaRef === 'string' && rec.mediaRef ? rec.mediaRef : undefined
        const rawSrc = typeof rec.src === 'string' ? rec.src : ''
        // Blob URLs are only valid for the session that created them; drop them
        // on load so Video.js never mounts with a dead URL (the page rehydrates
        // from IndexedDB using mediaRef instead).
        const src = rawSrc && !rawSrc.startsWith('blob:') ? rawSrc : ''
        nodes.push({
          id,
          kind: 'media',
          mediaType: rec.mediaType === 'video' ? 'video' : 'image',
          x,
          y,
          w: Math.max(MEDIA_MIN_WIDTH, Number.isFinite(w) ? w : MEDIA_DEFAULT_WIDTH),
          h: Math.max(MEDIA_MIN_HEIGHT, Number.isFinite(h) ? h : MEDIA_DEFAULT_HEIGHT),
          src,
          ...(mediaRef ? { mediaRef } : {}),
          ...(typeof rec.name === 'string' && rec.name ? { name: rec.name } : {}),
          ...(Number.isFinite(natW) && natW > 0 ? { naturalW: Math.round(natW) } : {}),
          ...(Number.isFinite(natH) && natH > 0 ? { naturalH: Math.round(natH) } : {}),
          ...(Number.isFinite(duration) && duration > 0 ? { duration } : {}),
        })
      }
    }
    return nodes
  } catch {
    return []
  }
}

export function saveCanvasNodes(nodes: CanvasNode[]): void {
  try {
    localStorage.setItem(STORAGE_KEY, JSON.stringify(nodes))
  } catch {
    // Storage unavailable or full: the in-memory canvas still works for this session.
  }
}

export function newCanvasNodeID(): string {
  return `n_${Math.random().toString(36).slice(2, 8)}${Date.now().toString(36).slice(-3)}`
}
