import {
  ExternalLink,
  GripVertical,
  Info,
  Monitor,
  Moon,
  Plus,
  Sun,
  Terminal,
  X as CloseIcon,
  type LucideProps,
} from 'lucide-react'
import {
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  useCallback,
  type ComponentType,
  type PointerEvent as ReactPointerEvent,
  type ReactNode,
} from 'react'
import { AppService, ChatService, WebPreviewService } from '../../bindings/anser'
import type {
  AgentInfo,
  ChromeCookieImportResult,
  ChromeProfile,
  WebCookieSummary,
} from '../../bindings/anser/models'
import {
  AgentIcon,
  type AgentIconName,
} from '../components/ui/agent-icon'
import {
  ArcTooltip,
  ArcTooltipProvider,
} from '../components/arc/tooltip/tooltip'
import { ArcButton } from '../components/arc/button/button'
import {
  LOCALE_LABEL,
  LOCALE_OPTIONS,
  SCALE_OPTIONS,
  THEME_OPTIONS,
  type Appearance,
  type FontScale,
  type ThemeMode,
} from './appearance'
import { MorphSelect } from '../components/arc/morph-select/morph-select'
import {
  readCanvasColor,
  readCanvasDblclickCreate,
  readCanvasDeleteHold,
  readCanvasDisableRadius,
  readCanvasGrid,
  readCanvasGuides,
  readCanvasInteractHint,
  readCanvasToolsPos,
  writeCanvasColor,
  writeCanvasDblclickCreate,
  writeCanvasDeleteHold,
  writeCanvasGrid,
  writeCanvasGuides,
  writeCanvasDisableRadius,
  writeCanvasInteractHint,
  writeCanvasToolsPos,
  type CanvasToolsPos,
} from '../canvas/canvas-settings'
import { Switch } from '../components/arc/switch/switch'
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '../components/ui/dialog'
import type { SettingsCategory } from './settings-nav'
import { uiCopyFor, type UiLocale } from '../shared/ui-copy'
import { GitHubIcon, XIcon } from '../components/ui/social-icons'
import BrandMark from '../shell/BrandMark'
import thirdPartyNotices from '../licenses/third-party-notices.txt?raw'
import apacheLicense from '../licenses/apache-2.0.txt?raw'

const BROWSER_COPY = {
  zh: {
    chromeGroup: 'Chrome 登录状态',
    experimentalBadge: '实验性',
    profileName: 'Chrome Profile',
    profileDesc:
      '选择本机 Chrome / Chromium / Edge Profile，手动点击同步把其中的 Cookie 导入到画布浏览器。登录状态不会自动同步；同步前建议完全退出浏览器，避免 Cookies 数据库被占用。',
    loadingProfiles: '正在检测本机浏览器 Profile…',
    noProfiles:
      '没有发现可导入的 Chrome Profile（需要本机安装过 Chrome/Chromium/Edge，并至少打开过一次）。',
    noProfilesShort: '未检测到 Profile',
    refreshAction: '重新检测',
    importAction: '同步登录状态',
    importing: '正在同步…',
    appBoundHintLabel: 'App-Bound Encryption',
    appBoundHint:
      '检测到 Chrome 已启用 App-Bound Encryption：新版 v20 Cookie 无法自动解密时会跳过，旧版 v10 Cookie 仍可导入。',
    cookiesGroup: '当前登录状态',
    summaryName: '已保存的 Cookie',
    summaryDesc: (total: number, domains: number) =>
      `已保存 ${total} 个 Cookie，来自 ${domains} 个站点`,
    clearAllAction: '清除全部 Cookie',
    clearing: '正在清除…',
    clearConfirm:
      '确定要清除画布浏览器保存的全部 Cookie 吗？这会退出相关网站并删除已导入的登录状态。',
    clearDone: (n: number) => `已清除 ${n} 个 Cookie`,
    importSummary: (r: ChromeCookieImportResult) =>
      `已同步 ${r.imported} 个 Cookie（总计 ${r.total}，跳过 ${r.skipped}，解密失败 ${r.failed}）`,
    importEmpty: '没有同步任何 Cookie',
    footnote:
      '所有 Cookie 仅保存在本机 Anser 配置目录中，用于画布网页节点保持登录状态；不会上传到网络，也不会自动同步，需要手动点击同步。',
  },
  en: {
    chromeGroup: 'Chrome login state',
    experimentalBadge: 'Experimental',
    profileName: 'Chrome profile',
    profileDesc:
      'Choose a local Chrome / Chromium / Edge profile and click Sync to copy its cookies into the canvas browser. Login state is never synced automatically; quit the browser completely before syncing so the Cookies database is not locked.',
    loadingProfiles: 'Detecting local browser profiles…',
    noProfiles:
      'No Chrome profile found. Install Chrome/Chromium/Edge and open it at least once first.',
    noProfilesShort: 'No profile found',
    refreshAction: 'Rescan',
    importAction: 'Sync login state',
    importing: 'Syncing…',
    appBoundHintLabel: 'App-Bound Encryption',
    appBoundHint:
      'Chrome has App-Bound Encryption enabled: newer v20 cookies that cannot be decrypted are skipped, while older v10 cookies can still be imported.',
    cookiesGroup: 'Current login state',
    summaryName: 'Stored cookies',
    summaryDesc: (total: number, domains: number) =>
      `${total} cookies stored across ${domains} sites`,
    clearAllAction: 'Clear all cookies',
    clearing: 'Clearing…',
    clearConfirm:
      'Clear all cookies saved by the canvas browser? This signs you out and removes imported login state.',
    clearDone: (n: number) => `Cleared ${n} cookies`,
    importSummary: (r: ChromeCookieImportResult) =>
      `Synced ${r.imported} cookies (total ${r.total}, skipped ${r.skipped}, failed ${r.failed})`,
    importEmpty: 'No cookies synced',
    footnote:
      'Cookies stay in the local Anser config directory for keeping canvas web nodes signed in. Nothing is uploaded, and nothing syncs automatically—click Sync manually.',
  },
} as const

const GITHUB_URL = 'https://github.com/chaobo8484/anser'

/** Community links (replace with the actual official account URLs if needed). */
const COMMUNITY_LINKS: ReadonlyArray<{
  id: 'github' | 'x'
  label: string
  url: string
}> = [
  { id: 'github', label: 'GitHub', url: GITHUB_URL },
  { id: 'x', label: 'X', url: 'https://x.com/Chaobo8484' },
]

/* Settings cache: when switching categories or leaving and returning to Settings,
 * render the previous result first to avoid showing "Checking..." across the whole
 * settings__card every time the Agent page opens. */
let cachedAgents: AgentInfo[] | null = null
let cachedAgentsAt = 0
/** Agents rarely change during one session; avoid re-probing on every category switch. */
const AGENTS_CACHE_TTL_MS = 5 * 60_000

/** Last confirmed Intelligent UI preference; prevents the switch from flashing the
 * wrong state when settings reopen, while also persisting in localStorage across restarts. */
const INTELLIGENT_UI_KEY = 'anser:intelligent-ui'
let cachedIntelligentUI: boolean | null = null

function readStoredFlag(key: string): boolean | null {
  try {
    const raw = localStorage.getItem(key)
    if (raw === '1') return true
    if (raw === '0') return false
  } catch {
    // Fall back to Go's stored value when localStorage is unavailable.
  }
  return null
}

function writeStoredFlag(key: string, value: boolean) {
  try {
    localStorage.setItem(key, value ? '1' : '0')
  } catch {
    // Ignore storage failures.
  }
}

function sameAgentList(a: AgentInfo[], b: AgentInfo[]): boolean {
  if (a.length !== b.length) return false
  for (let i = 0; i < a.length; i++) {
    const x = a[i]
    const y = b[i]
    if (
      x.id !== y.id ||
      x.name !== y.name ||
      x.available !== y.available ||
      x.version !== y.version ||
      x.command !== y.command
    ) {
      return false
    }
  }
  return true
}

/**
 * Settings page. Renders only the selected category; category navigation lives in the sidebar.
 *
 * Keeping category navigation in the sidebar avoids a second navigation layer inside settings,
 * so the window has only "main sidebar + content" instead of "main sidebar + settings nav + content".
 *
 * Visual rules:
 *   - Use a "Settings / Category" breadcrumb instead of a large title and description; settings is
 *     a tool, not a landing page, and a three-line header crowds the first screen.
 *   - Group rows in one card separated by 0.5px hairlines instead of one card per row, which
 *     looked fragmented and made scanning jump vertically.
 *   - Right-align compact controls: the row label is primary and the control is secondary.
 *
 * Controls use native elements; only the language picker uses Arc's MorphSelect.
 * No radix / headlessui dependency: selection is the only interaction here.
 */

const THEME_ICON: Record<ThemeMode, ComponentType<LucideProps>> = {
  light: Sun,
  dark: Moon,
  system: Monitor,
}

const AGENT_ICON: Record<string, AgentIconName> = {
  opencode: 'opencode',
  claudecode: 'claudecode',
  codex: 'codex',
}

/** One settings row: label and description on the left, control on the right. */
function Row({
  name,
  desc,
  badge,
  footer,
  control,
}: {
  name: string
  desc?: string
  badge?: string
  footer?: ReactNode
  control?: ReactNode
}) {
  return (
    <div className="settings__row">
      <div className="settings__label">
        <span className="settings__heading">
          <span className="settings__name">{name}</span>
          {badge && <span className="settings__badge">{badge}</span>}
        </span>
        {desc && <span className="settings__desc">{desc}</span>}
      </div>
      {control}
      {footer ? <div className="settings__row-footer">{footer}</div> : null}
    </div>
  )
}

/** One group: title outside the card, rows together inside with hairline separators. */
function Group({
  id,
  title,
  badge,
  children,
}: {
  id: string
  title: string
  badge?: string
  children: ReactNode
}) {
  return (
    <section className="settings__group" aria-labelledby={id}>
      <h2 id={id} className="settings__gl">
        <span>{title}</span>
        {badge ? (
          <span className="settings__badge settings__gl-badge">{badge}</span>
        ) : null}
      </h2>
      <div className="settings__card">{children}</div>
    </section>
  )
}

/** Mutually exclusive option group; the selected item gets a solid backdrop. */
function Seg<T extends string>({
  label,
  options,
  value,
  onChange,
  render,
}: {
  label: string
  options: readonly T[]
  value: T
  onChange: (next: T) => void
  render?: (v: T) => ReactNode
}) {
  return (
    <div className="settings__seg" role="radiogroup" aria-label={label}>
      {options.map((v) => {
        const on = v === value
        return (
          <button
            key={v}
            type="button"
            role="radio"
            aria-checked={on}
            className={`settings__seg-btn${on ? ' on' : ''}`}
            onClick={() => onChange(v)}
          >
            {render ? render(v) : v}
          </button>
        )
      })}
    </div>
  )
}

/** Row-major cells of the horizontal toolbar anchor picker: top / bottom / left / right. */
const TOOLS_POS_GRID: readonly (CanvasToolsPos | null)[] = [
  'top',
  'bottom',
  'left',
  'right',
]

/** 3x3 picker of where the canvas toolbar docks; each cell is a mini canvas. */
function PosPicker<T extends string>({
  label,
  cells,
  value,
  onChange,
  labelFor,
}: {
  label: string
  cells: readonly (T | null)[]
  value: T
  onChange: (next: T) => void
  labelFor: (v: T) => string
}) {
  return (
    <div className="settings__pos-grid" role="radiogroup" aria-label={label}>
      {cells.map((v, i) =>
        v === null ? (
          <span key={`spacer-${i}`} className="settings__pos-spacer" aria-hidden="true" />
        ) : (
          <button
            key={v}
            type="button"
            role="radio"
            aria-checked={v === value}
            aria-label={labelFor(v)}
            title={labelFor(v)}
            data-pos={v}
            className={`settings__pos-btn${v === value ? ' on' : ''}`}
            onClick={() => onChange(v)}
          >
            <span className="settings__pos-bar" aria-hidden="true" />
          </button>
        ),
      )}
    </div>
  )
}

export default function Settings({
  appearance,
  category,
}: {
  appearance: Appearance
  category: SettingsCategory
}) {
  const { theme, scale, locale, setTheme, setScale, setLocale, resolvedDark } = appearance
  const copy = uiCopyFor(locale)
  const t = copy.settings

  const [info, setInfo] = useState<{ version: string; platform: string } | null>(null)
  const [update, setUpdate] = useState<{ latest: string; url: string } | null>(null)
  const [autoCheckUpdate, setAutoCheckUpdate] = useState(true)
  const [autoCheckBusy, setAutoCheckBusy] = useState(false)
  const [licensesOpen, setLicensesOpen] = useState(false)
  const [licenseTab, setLicenseTab] = useState<'notices' | 'apache'>('notices')
  const paneRef = useRef<HTMLDivElement>(null)
  const bcopy = BROWSER_COPY[locale]
  const [browserProfiles, setBrowserProfiles] = useState<ChromeProfile[]>([])
  const [browserLoading, setBrowserLoading] = useState(false)
  const [browserSelectedId, setBrowserSelectedId] = useState('')
  const [browserImporting, setBrowserImporting] = useState(false)
  const [browserResult, setBrowserResult] = useState<ChromeCookieImportResult | null>(null)
  const [browserError, setBrowserError] = useState('')
  const [cookieSummary, setCookieSummary] = useState<WebCookieSummary>({ total: 0, domains: 0 })
  const [cookieClearing, setCookieClearing] = useState(false)
  const [cookieNotice, setCookieNotice] = useState('')

  const loadBrowserState = useCallback(async () => {
    setBrowserLoading(true)
    setBrowserError('')
    try {
      const [profilesResult, summary] = await Promise.all([
        WebPreviewService.ListChromeProfiles(),
        WebPreviewService.GetCookieSummary(),
      ])
      const list = ((profilesResult ?? []) as unknown as ChromeProfile[]).slice()
      setBrowserProfiles(list)
      setBrowserSelectedId((prev) =>
        prev && list.some((p) => p.id === prev) ? prev : (list[0]?.id ?? ''),
      )
      if (summary) {
        setCookieSummary({ total: summary.total, domains: summary.domains })
      }
    } catch (err: unknown) {
      setBrowserError(String(err).replace(/^Error:\s*/i, '') || bcopy.importEmpty)
    } finally {
      setBrowserLoading(false)
    }
  }, [bcopy.importEmpty])

  useEffect(() => {
    if (category === 'browser') void loadBrowserState()
  }, [category, loadBrowserState])

  const importChromeCookies = useCallback(async () => {
    if (!browserSelectedId || browserImporting) return
    setBrowserImporting(true)
    setBrowserError('')
    setBrowserResult(null)
    setCookieNotice('')
    try {
      // Sync is intentionally manual only — never import cookies automatically.
      const result = (await WebPreviewService.ImportChromeCookies(
        browserSelectedId,
        '',
      )) as unknown as ChromeCookieImportResult | null
      if (result) setBrowserResult(result)
      const summary = await WebPreviewService.GetCookieSummary()
      if (summary) setCookieSummary({ total: summary.total, domains: summary.domains })
    } catch (err: unknown) {
      setBrowserError(String(err).replace(/^Error:\s*/i, '') || 'Sync failed')
    } finally {
      setBrowserImporting(false)
    }
  }, [browserSelectedId, browserImporting])

  const clearAllWebCookies = useCallback(async () => {
    if (cookieClearing) return
    if (!window.confirm(bcopy.clearConfirm)) return
    setCookieClearing(true)
    setBrowserError('')
    try {
      const n = await WebPreviewService.ClearWebCookies('')
      setCookieSummary({ total: 0, domains: 0 })
      setBrowserResult(null)
      setCookieNotice(bcopy.clearDone(Number(n) || 0))
    } catch (err: unknown) {
      setBrowserError(String(err).replace(/^Error:\s*/i, '') || 'Clear failed')
    } finally {
      setCookieClearing(false)
    }
  }, [bcopy, cookieClearing])

  const selectedChromeProfile =
    browserProfiles.find((p) => p.id === browserSelectedId) ?? null

  // Panels stay mounted in the DOM; reset scroll to top when switching categories.
  useEffect(() => {
    if (paneRef.current) paneRef.current.scrollTop = 0
    if (category !== 'about') setLicensesOpen(false)
  }, [category])

  // Each time About opens, show the muted "anser" suffix after the name for 2s, then collapse it (hover still reveals it).
  const [aboutSuffixReveal, setAboutSuffixReveal] = useState(false)
  useEffect(() => {
    if (category !== 'about') {
      setAboutSuffixReveal(false)
      return
    }
    setAboutSuffixReveal(true)
    const timer = window.setTimeout(() => setAboutSuffixReveal(false), 2000)
    return () => window.clearTimeout(timer)
  }, [category])

  const [installedAgents, setInstalledAgents] = useState<AgentInfo[]>(
    () => cachedAgents ?? [],
  )
  const [agentsLoading, setAgentsLoading] = useState(() => cachedAgents === null)
  const agentListRef = useRef<HTMLDivElement>(null)
  const agentOrderRef = useRef<AgentInfo[]>(installedAgents)
  const agentDragStartRef = useRef<AgentInfo[]>([])
  const agentFlipRectsRef = useRef<Map<string, number> | null>(null)
  const [agentDrag, setAgentDrag] = useState<{
    id: string
    top: number
    left: number
    width: number
    height: number
    offsetY: number
  } | null>(null)
  const dragAgentId = agentDrag?.id ?? null

  useEffect(() => {
    agentOrderRef.current = installedAgents
  }, [installedAgents])

  // Apply a short FLIP transition when row positions swap so neighboring rows do not jump.
  useLayoutEffect(() => {
    const prev = agentFlipRectsRef.current
    if (!prev) return
    agentFlipRectsRef.current = null
    const container = agentListRef.current
    if (!container) return
    const rows = Array.from(
      container.querySelectorAll<HTMLElement>(
        '.settings__agent-row[data-agent-id]:not(.settings__agent-row--placeholder)',
      ),
    )
    const moved: HTMLElement[] = []
    for (const row of rows) {
      const id = row.dataset.agentId
      if (!id) continue
      const oldTop = prev.get(id)
      if (oldTop === undefined) continue
      const delta = oldTop - row.getBoundingClientRect().top
      if (Math.abs(delta) < 0.5) continue
      row.style.transition = 'none'
      row.style.transform = `translateY(${delta.toFixed(2)}px)`
      moved.push(row)
    }
    if (moved.length === 0) return
    container.getBoundingClientRect()
    for (const row of moved) {
      row.style.transition = ''
      row.style.transform = ''
    }
  }, [installedAgents])
  const [launchAtLogin, setLaunchAtLogin] = useState(false)
  const [launchBusy, setLaunchBusy] = useState(false)
  const [launchError, setLaunchError] = useState<string | null>(null)
  const [canvasGrid, setCanvasGrid] = useState(readCanvasGrid)
  const [canvasGuides, setCanvasGuides] = useState(readCanvasGuides)
  const [canvasDblclickCreate, setCanvasDblclickCreate] = useState(readCanvasDblclickCreate)
  const [canvasInteractHint, setCanvasInteractHint] = useState(readCanvasInteractHint)
  const [canvasDisableRadius, setCanvasDisableRadius] = useState(readCanvasDisableRadius)
  const [canvasDeleteHold, setCanvasDeleteHold] = useState(readCanvasDeleteHold)
  const [canvasColor, setCanvasColor] = useState(readCanvasColor)
  const [canvasToolsPos, setCanvasToolsPos] = useState(readCanvasToolsPos)
  const applyCanvasGrid = useCallback((next: boolean) => {
    setCanvasGrid(next)
    writeCanvasGrid(next)
  }, [])
  const applyCanvasGuides = useCallback((next: boolean) => {
    setCanvasGuides(next)
    writeCanvasGuides(next)
  }, [])
  const applyCanvasDblclickCreate = useCallback((next: boolean) => {
    setCanvasDblclickCreate(next)
    writeCanvasDblclickCreate(next)
  }, [])
  const applyCanvasInteractHint = useCallback((next: boolean) => {
    setCanvasInteractHint(next)
    writeCanvasInteractHint(next)
  }, [])
  const applyCanvasDisableRadius = useCallback((next: boolean) => {
    setCanvasDisableRadius(next)
    writeCanvasDisableRadius(next)
  }, [])
  const applyCanvasDeleteHold = useCallback((next: boolean) => {
    setCanvasDeleteHold(next)
    writeCanvasDeleteHold(next)
  }, [])
  const applyCanvasColor = useCallback((next: string) => {
    setCanvasColor(next)
    writeCanvasColor(next)
  }, [])
  const applyCanvasToolsPos = useCallback((next: CanvasToolsPos) => {
    setCanvasToolsPos(next)
    writeCanvasToolsPos(next)
  }, [])
  const [intelligentUI, setIntelligentUI] = useState(
    () => cachedIntelligentUI ?? readStoredFlag(INTELLIGENT_UI_KEY) ?? true,
  )
  const [intelligentLoaded, setIntelligentLoaded] = useState(
    () => (cachedIntelligentUI ?? readStoredFlag(INTELLIGENT_UI_KEY)) !== null,
  )
  const [intelligentBusy, setIntelligentBusy] = useState(false)
  const [intelligentError, setIntelligentError] = useState<string | null>(null)

  // Render cached data first and refresh silently in the background to avoid flashing the loading state.
  // Within the TTL, reuse the cached list without calling the backend again.
  useEffect(() => {
    if (category !== 'agent') return
    let alive = true
    const agentsFresh =
      cachedAgents !== null && Date.now() - cachedAgentsAt < AGENTS_CACHE_TTL_MS
    if (agentsFresh) {
      setAgentsLoading(false)
    } else {
      if (cachedAgents === null) setAgentsLoading(true)
      ChatService.ListAgents()
        .then((list) => {
          const arr = (list ?? []) as unknown as AgentInfo[]
          // Show only agents actually available on this machine, in backend-saved agentOrder.
          const available = arr.filter((a) => a.available)
          cachedAgents = available
          cachedAgentsAt = Date.now()
          if (!alive) return
          setInstalledAgents((prev) =>
            sameAgentList(prev, available) ? prev : available,
          )
        })
        .catch(() => {
          if (!alive) return
          if (cachedAgents === null) setInstalledAgents([])
        })
        .finally(() => {
          if (alive) setAgentsLoading(false)
        })
    }

    return () => {
      alive = false
    }
  }, [category])

  // Agent drag sorting: the dragged row becomes a floating card that follows the pointer,
  // the other rows shift in real time, and dropping commits the new order to Go.
  const beginAgentDrag = useCallback(
    (id: string, e: ReactPointerEvent<HTMLButtonElement>) => {
      if (e.button !== 0) return
      e.preventDefault()
      e.stopPropagation()
      const row = e.currentTarget.closest<HTMLElement>('.settings__agent-row')
      if (!row) return
      const rect = row.getBoundingClientRect()
      try {
        agentListRef.current?.setPointerCapture(e.pointerId)
      } catch {
        // Some environments do not support pointer capture; window listeners still work.
      }
      agentDragStartRef.current = agentOrderRef.current
      setAgentDrag({
        id,
        top: rect.top,
        left: rect.left,
        width: rect.width,
        height: rect.height,
        offsetY: e.clientY - rect.top,
      })
    },
    [],
  )

  useEffect(() => {
    if (!dragAgentId) return
    const onMove = (ev: PointerEvent) => {
      setAgentDrag((prev) =>
        prev ? { ...prev, top: ev.clientY - prev.offsetY } : prev,
      )
      const container = agentListRef.current
      if (!container) return
      const containerRect = container.getBoundingClientRect()
      const rows = Array.from(
        container.querySelectorAll<HTMLElement>('.settings__agent-row[data-agent-id]'),
      )
      let insertBeforeId: string | null = null
      for (const row of rows) {
        const id = row.dataset.agentId ?? ''
        if (!id || id === dragAgentId) continue
        // Use layout position rather than getBoundingClientRect: the latter includes the FLIP
        // transform, which makes hit positions drift during fast dragging.
        const top = containerRect.top + row.offsetTop
        const mid = top + row.offsetHeight / 2
        if (ev.clientY < mid) {
          insertBeforeId = id
          break
        }
      }
      const prev = agentOrderRef.current
      const from = prev.findIndex((a) => a.id === dragAgentId)
      if (from < 0) return
      const rest = prev.filter((a) => a.id !== dragAgentId)
      let to = insertBeforeId ? rest.findIndex((a) => a.id === insertBeforeId) : -1
      if (to < 0) to = rest.length
      const next = [...rest.slice(0, to), prev[from], ...rest.slice(to)]
      if (next.every((a, i) => a.id === prev[i]?.id)) return
      const flip = new Map<string, number>()
      for (const row of rows) {
        const id = row.dataset.agentId
        if (!id || id === dragAgentId) continue
        flip.set(id, containerRect.top + row.offsetTop)
      }
      agentFlipRectsRef.current = flip
      agentOrderRef.current = next
      setInstalledAgents(next)
    }
    const finish = () => {
      const start = agentDragStartRef.current
      const current = agentOrderRef.current
      const changed = current.some((a, i) => a.id !== start[i]?.id)
      setAgentDrag(null)
      if (changed) {
        void ChatService.SetAgentOrder(current.map((a) => a.id)).catch(() => {})
      }
    }
    const onKey = (ev: KeyboardEvent) => {
      if (ev.key !== 'Escape') return
      const start = agentDragStartRef.current
      agentOrderRef.current = start
      setInstalledAgents(start)
      setAgentDrag(null)
    }
    window.addEventListener('pointermove', onMove)
    window.addEventListener('pointerup', finish)
    window.addEventListener('pointercancel', finish)
    window.addEventListener('keydown', onKey)
    return () => {
      window.removeEventListener('pointermove', onMove)
      window.removeEventListener('pointerup', finish)
      window.removeEventListener('pointercancel', finish)
      window.removeEventListener('keydown', onKey)
    }
  }, [dragAgentId])

  // Launch-at-login comes from the OS registry/platform config; read it once when opening General.
  useEffect(() => {
    if (category !== 'general') return
    let alive = true
    setLaunchError(null)
    AppService.LaunchAtLogin()
      .then((on) => {
        if (alive) setLaunchAtLogin(!!on)
      })
      .catch((err: unknown) => {
        if (alive) {
          setLaunchAtLogin(false)
          setLaunchError(String(err))
        }
      })
    return () => {
      alive = false
    }
  }, [category])

  const applyLaunchAtLogin = useCallback(
    (enabled: boolean) => {
      if (launchBusy) return
      setLaunchBusy(true)
      setLaunchError(null)
      AppService.SetLaunchAtLogin(enabled)
        .then(() => setLaunchAtLogin(enabled))
        .catch((err: unknown) => setLaunchError(String(err)))
        .finally(() => setLaunchBusy(false))
    },
    [launchBusy],
  )

  // Intelligent UI preference lives in Go because the chat service also reads it when building prompts.
  useEffect(() => {
    if (category !== 'general') return
    let alive = true
    setIntelligentError(null)
    ChatService.IntelligentUI()
      .then((on) => {
        const next = !!on
        cachedIntelligentUI = next
        writeStoredFlag(INTELLIGENT_UI_KEY, next)
        if (alive) {
          setIntelligentUI(next)
          setIntelligentLoaded(true)
        }
      })
      .catch((err: unknown) => {
        if (alive) {
          setIntelligentLoaded(true)
          setIntelligentError(String(err))
        }
      })
    return () => {
      alive = false
    }
  }, [category])

  const applyIntelligentUI = useCallback(
    (enabled: boolean) => {
      if (intelligentBusy) return
      setIntelligentBusy(true)
      setIntelligentError(null)
      ChatService.SetIntelligentUI(enabled)
        .then(() => {
          cachedIntelligentUI = enabled
          writeStoredFlag(INTELLIGENT_UI_KEY, enabled)
          setIntelligentUI(enabled)
        })
        .catch((err: unknown) => setIntelligentError(String(err)))
        .finally(() => setIntelligentBusy(false))
    },
    [intelligentBusy],
  )

  // About version info comes from Go and is fetched only when opening this category,
  // avoiding one extra IPC call every time settings open.
  useEffect(() => {
    if (category !== 'about' || info) return
    AppService.GetInfo()
      .then((v) => {
        if (!v) return
        setInfo({
          version: v.appVersion ?? '—',
          platform: v.platform ?? '—',
        })
      })
      .catch(() => setInfo({ version: '—', platform: '—' }))
  }, [category, info])

  // Read the auto-update preference when opening About; check for a new version only when enabled,
  // and show the update button only beside the version number.
  useEffect(() => {
    if (category !== 'about') return
    let alive = true
    AppService.AutoCheckUpdate()
      .then(async (on) => {
        if (!alive) return
        setAutoCheckUpdate(!!on)
        if (!on) {
          setUpdate(null)
          return
        }
        const u = await AppService.CheckUpdate().catch(() => null)
        if (!alive) return
        if (u?.available && u.latest) {
          setUpdate({ latest: u.latest, url: u.url ?? '' })
        } else {
          setUpdate(null)
        }
      })
      .catch(() => {})
    return () => {
      alive = false
    }
  }, [category])

  const applyAutoCheckUpdate = useCallback(
    (enabled: boolean) => {
      if (autoCheckBusy) return
      setAutoCheckBusy(true)
      AppService.SetAutoCheckUpdate(enabled)
        .then(async () => {
          setAutoCheckUpdate(enabled)
          if (!enabled) {
            setUpdate(null)
            return
          }
          const u = await AppService.CheckUpdate().catch(() => null)
          if (u?.available && u.latest) {
            setUpdate({ latest: u.latest, url: u.url ?? '' })
          }
        })
        .catch(() => {})
        .finally(() => setAutoCheckBusy(false))
    },
    [autoCheckBusy],
  )

  const openUpdate = useCallback(async () => {
    if (!update?.url) return
    try {
      await AppService.OpenURL(update.url)
    } catch (err: unknown) {
      console.warn('打开更新页面失败:', err)
    }
  }, [update])

  const openCommunity = useCallback(async (url: string) => {
    try {
      await AppService.OpenURL(url)
    } catch (err: unknown) {
      console.warn('打开社区失败:', err)
    }
  }, [])

  const themeLabel: Record<ThemeMode, string> = {
    light: t.themeLight,
    dark: t.themeDark,
    system: t.themeSystem,
  }

  const scaleLabel: Record<FontScale, string> = {
    small: t.scaleSmall,
    medium: t.scaleMedium,
    large: t.scaleLarge,
  }

  const renderAgentRowBody = (entry: AgentInfo, index: number, interactive: boolean) => {
    const icon = AGENT_ICON[entry.id]
    const version = entry.version?.trim()
    const statusText = version || t.agentReady
    return (
      <>
        <button
          type="button"
          className="settings__agent-handle"
          aria-label={t.agentDragHint}
          title={t.agentDragHint}
          tabIndex={interactive ? undefined : -1}
          onPointerDown={interactive ? (e) => beginAgentDrag(entry.id, e) : undefined}
        >
          <GripVertical size={16} strokeWidth={1.7} aria-hidden="true" />
        </button>
        <span className="settings__agent-logo" aria-hidden="true">
          {icon ? (
            <AgentIcon name={icon} size={24} />
          ) : (
            <Terminal size={24} strokeWidth={1.7} />
          )}
        </span>
        <div className="settings__agent-info">
          <div className="settings__agent-name-row">
            <span className="settings__agent-name">{entry.name}</span>
            {index === 0 ? (
              <span className="settings__agent-primary">{t.agentPrimary}</span>
            ) : null}
          </div>
          <span className="settings__agent-status">
            <span className="settings__agent-dot" aria-hidden="true" />
            <ArcTooltip content={entry.command}>
              <span className="settings__agent-status-text">{statusText}</span>
            </ArcTooltip>
          </span>
        </div>
      </>
    )
  }

  const draggedAgentIndex = agentDrag
    ? installedAgents.findIndex((a) => a.id === agentDrag.id)
    : -1
  const draggedAgent =
    draggedAgentIndex >= 0 ? installedAgents[draggedAgentIndex] : null

  return (
    <ArcTooltipProvider>
      <div className="settings">
        <div ref={paneRef} className="settings__pane">
        <div className="settings__inner">
          {/* The category panels stay mounted in the DOM and only toggle hidden,
              so opening Agent settings does not remount and refresh settings__card. */}
          <div id="settings-panel-general" role="tabpanel" hidden={category !== 'general'}>
              {/* Language, interface, and startup are all "how the app looks and speaks",
                  so keeping them on one page avoids another navigation click when changing
                  theme and language together. */}
              <Group id="settings-language" title={t.languageGroup}>
                <Row
                  name={t.languageName}
                  desc={t.languageDesc}
                  control={
                    <MorphSelect
                      label={t.languageName}
                      hideLabel
                      items={LOCALE_OPTIONS.map((value: UiLocale) => ({
                        value,
                        label: LOCALE_LABEL[value],
                      }))}
                      value={locale}
                      onValueChange={(next) => setLocale(next as UiLocale)}
                      align="end"
                      panelWidth={180}
                    />
                  }
                />
              </Group>

              <Group id="settings-interface" title={t.interfaceGroup}>
                <Row
                  name={t.themeName}
                  desc={t.themeDesc}
                  control={
                    <Seg
                      label={t.themeName}
                      options={THEME_OPTIONS}
                      value={theme}
                      onChange={setTheme}
                      render={(v) => {
                        const Icon = THEME_ICON[v]
                        return (
                          <>
                            <Icon size={13} strokeWidth={1.7} aria-hidden="true" />
                            <span>{themeLabel[v]}</span>
                          </>
                        )
                      }}
                    />
                  }
                />

                <Row
                  name={t.scaleName}
                  desc={t.scaleDesc}
                  control={
                    <Seg
                      label={t.scaleName}
                      options={SCALE_OPTIONS}
                      value={scale}
                      onChange={setScale}
                      render={(v) => scaleLabel[v]}
                    />
                  }
                />

                <Row
                  name={t.intelligentUIName}
                  desc={t.intelligentUIDesc}
                  badge={t.intelligentUIBeta}
                  control={
                    <Switch
                      label={t.intelligentUIName}
                      checked={intelligentUI}
                      onCheckedChange={applyIntelligentUI}
                      disabled={intelligentBusy}
                      style={{
                        visibility: intelligentLoaded ? undefined : 'hidden',
                      }}
                    />
                  }
                />
                {intelligentError ? (
                  <Row
                    name=""
                    desc=""
                    control={<span className="settings__error">{intelligentError}</span>}
                  />
                ) : null}
              </Group>

              <p className="settings__foot">{t.appearanceFootnote}</p>

              <Group id="settings-startup" title={t.startupGroup}>
                <Row
                  name={t.launchAtLoginName}
                  desc={t.launchAtLoginDesc}
                  control={
                    <Switch
                      label={t.launchAtLoginName}
                      checked={launchAtLogin}
                      onCheckedChange={applyLaunchAtLogin}
                      disabled={launchBusy}
                    />
                  }
                />
                {launchError ? (
                  <Row
                    name=""
                    desc=""
                    control={<span className="settings__error">{launchError}</span>}
                  />
                ) : null}
              </Group>
            </div>

          <div id="settings-panel-canvas" role="tabpanel" hidden={category !== 'canvas'}>
              <Group id="settings-canvas" title={t.canvasGroup}>
                <Row
                  name={t.gridName}
                  desc={t.gridDesc}
                  control={
                    <Switch
                      label={t.gridName}
                      checked={canvasGrid}
                      onCheckedChange={applyCanvasGrid}
                    />
                  }
                />
                <Row
                  name={t.guidesName}
                  desc={t.guidesDesc}
                  control={
                    <Switch
                      label={t.guidesName}
                      checked={canvasGuides}
                      onCheckedChange={applyCanvasGuides}
                    />
                  }
                />
                <Row
                  name={t.dblclickCreateName}
                  desc={t.dblclickCreateDesc}
                  control={
                    <Switch
                      label={t.dblclickCreateName}
                      checked={canvasDblclickCreate}
                      onCheckedChange={applyCanvasDblclickCreate}
                    />
                  }
                />
                <Row
                  name={t.interactHintName}
                  desc={t.interactHintDesc}
                  control={
                    <Switch
                      label={t.interactHintName}
                      checked={canvasInteractHint}
                      onCheckedChange={applyCanvasInteractHint}
                    />
                  }
                />
                <Row
                  name={t.disableRadiusName}
                  desc={t.disableRadiusDesc}
                  control={
                    <Switch
                      label={t.disableRadiusName}
                      checked={canvasDisableRadius}
                      onCheckedChange={applyCanvasDisableRadius}
                    />
                  }
                />
                <Row
                  name={t.canvasColorName}
                  desc={t.canvasColorDesc}
                  control={
                    <div className="settings__color-control">
                      <input
                        type="color"
                        className="settings__color-input"
                        aria-label={t.canvasColorName}
                        value={canvasColor || (resolvedDark ? '#1c1c20' : '#ffffff')}
                        onChange={(e) => applyCanvasColor(e.target.value)}
                      />
                      <button
                        type="button"
                        className="settings__color-reset"
                        onClick={() => applyCanvasColor('')}
                        disabled={!canvasColor}
                      >
                        {t.canvasColorReset}
                      </button>
                    </div>
                  }
                />
                <Row
                  name={t.deleteHoldName}
                  desc={t.deleteHoldDesc}
                  control={
                    <Switch
                      label={t.deleteHoldName}
                      checked={canvasDeleteHold}
                      onCheckedChange={applyCanvasDeleteHold}
                    />
                  }
                />
                <Row
                  name={t.toolsPosName}
                  desc={t.toolsPosDesc}
                  control={
                    <PosPicker
                      label={t.toolsPosName}
                      cells={TOOLS_POS_GRID}
                      value={canvasToolsPos}
                      onChange={applyCanvasToolsPos}
                      labelFor={(v) =>
                        ({
                          top: t.toolsPosTop,
                          left: t.toolsPosLeft,
                          right: t.toolsPosRight,
                          bottom: t.toolsPosBottom,
                        })[v]
                      }
                    />
                  }
                />
              </Group>
            </div>

          <div id="settings-panel-agent" role="tabpanel" hidden={category !== 'agent'}>
              <Group id="settings-agents" title={t.agentsGroup}>
                {agentsLoading ? (
                  <div className="settings__agent-empty">{t.agentsLoading}</div>
                ) : installedAgents.length === 0 ? (
                  <div className="settings__agent-empty">{t.agentsEmpty}</div>
                ) : (
                  <>
                    <div ref={agentListRef} className="settings__agent-list">
                      {installedAgents.map((entry, index) => (
                        <div
                          key={entry.id}
                          data-agent-id={entry.id}
                          className={`settings__agent-row${
                            dragAgentId === entry.id
                              ? ' settings__agent-row--placeholder'
                              : ''
                          }`}
                        >
                          {renderAgentRowBody(entry, index, dragAgentId !== entry.id)}
                        </div>
                      ))}
                    </div>
                    <div className="settings__agent-add">
                      <ArcButton variant="primary" className="settings__add-agent">
                        <Plus size={14} strokeWidth={1.8} aria-hidden="true" />
                        <span>{t.addMoreAgents}</span>
                        <span className="settings__add-agent-soon">
                          {t.addMoreAgentsSoon}
                        </span>
                      </ArcButton>
                    </div>
                  </>
                )}
              </Group>
            </div>

          <div id="settings-panel-browser" role="tabpanel" hidden={category !== 'browser'}>
              <Group
                id="settings-browser-chrome"
                title={bcopy.chromeGroup}
                badge={bcopy.experimentalBadge}
              >
                <Row
                  name={bcopy.profileName}
                  desc={bcopy.profileDesc}
                  footer={
                    selectedChromeProfile?.hasAppBoundKey ? (
                      <ArcTooltip content={bcopy.appBoundHint} side="bottom">
                        <span className="settings__browser-info" tabIndex={0}>
                          <Info size={12} strokeWidth={1.8} aria-hidden="true" />
                          {bcopy.appBoundHintLabel}
                        </span>
                      </ArcTooltip>
                    ) : undefined
                  }
                  control={
                    <div className="settings__browser-profile">
                      {browserLoading && browserProfiles.length === 0 ? (
                        <span className="settings__desc">{bcopy.loadingProfiles}</span>
                      ) : browserProfiles.length > 0 ? (
                        <MorphSelect
                          label={bcopy.profileName}
                          hideLabel
                          items={browserProfiles.map((profile) => ({
                            value: profile.id,
                            label: `${profile.browser} · ${profile.name}`,
                          }))}
                          value={browserSelectedId}
                          onValueChange={(next) => setBrowserSelectedId(next)}
                          align="end"
                          panelWidth={280}
                        />
                      ) : (
                        <ArcTooltip content={bcopy.noProfiles} side="left">
                          <span
                            className="settings__browser-info"
                            tabIndex={0}
                            aria-label={bcopy.noProfiles}
                          >
                            <Info size={13} strokeWidth={1.8} aria-hidden="true" />
                            {bcopy.noProfilesShort}
                          </span>
                        </ArcTooltip>
                      )}
                    </div>
                  }
                />
                <Row
                  name=""
                  desc=""
                  control={
                    <div className="settings__browser-actions">
                      <ArcButton
                        variant="secondary"
                        onClick={() => void loadBrowserState()}
                        disabled={browserLoading}
                      >
                        {bcopy.refreshAction}
                      </ArcButton>
                      <ArcButton
                        variant="primary"
                        onClick={() => void importChromeCookies()}
                        disabled={!browserSelectedId || browserImporting}
                      >
                        {browserImporting ? bcopy.importing : bcopy.importAction}
                      </ArcButton>
                    </div>
                  }
                />
              </Group>

              {browserError ? (
                <div className="settings__browser-message settings__browser-message--error">
                  {browserError}
                </div>
              ) : null}
              {browserResult ? (
                <div className="settings__browser-message">
                  <div>
                    {browserResult.imported > 0
                      ? bcopy.importSummary(browserResult)
                      : bcopy.importEmpty}
                  </div>
                  {browserResult.warning ? (
                    <div className="settings__browser-warning">{browserResult.warning}</div>
                  ) : null}
                </div>
              ) : null}

              <Group id="settings-browser-cookies" title={bcopy.cookiesGroup}>
                <Row
                  name={bcopy.summaryName}
                  desc={bcopy.summaryDesc(cookieSummary.total, cookieSummary.domains)}
                  control={
                    <ArcButton
                      variant="secondary"
                      onClick={() => void clearAllWebCookies()}
                      disabled={cookieClearing || cookieSummary.total === 0}
                    >
                      {cookieClearing ? bcopy.clearing : bcopy.clearAllAction}
                    </ArcButton>
                  }
                />
              </Group>
              {cookieNotice ? (
                <div className="settings__browser-message">{cookieNotice}</div>
              ) : null}
              <p className="settings__foot">{bcopy.footnote}</p>
            </div>

          <div id="settings-panel-about" role="tabpanel" hidden={category !== 'about'}>
              <Group id="settings-about" title={t.aboutGroup}>
                <div className="settings__row settings__about-hero">
                  <div className="settings__about-brand">
                    <span className="settings__about-logo" aria-hidden="true">
                      <BrandMark />
                    </span>
                    <span className="settings__about-name">Anser<span
                        className="settings__about-name-suffix"
                        data-reveal={aboutSuffixReveal ? '' : undefined}
                      >anser</span></span>
                  </div>
                  <div className="settings__about-actions">
                    <span className="settings__about-version">
                      {info ? info.version : t.aboutLoading}
                    </span>
                    {update ? (
                      <ArcButton
                        variant="primary"
                        className="settings__update-btn"
                        onClick={() => void openUpdate()}
                        disabled={!update.url}
                        title={
                          update.url
                            ? `${t.aboutNewVersion(update.latest)}，点击前往下载`
                            : t.aboutNewVersion(update.latest)
                        }
                      >
                        {t.aboutNewVersion(update.latest)}
                      </ArcButton>
                    ) : null}
                  </div>
                </div>
                <Row
                  name={t.aboutAutoUpdate}
                  desc={t.aboutAutoUpdateDesc}
                  control={
                    <Switch
                      label={t.aboutAutoUpdate}
                      checked={autoCheckUpdate}
                      onCheckedChange={applyAutoCheckUpdate}
                      disabled={autoCheckBusy}
                    />
                  }
                />
              </Group>
              <p className="settings__foot settings__about-copyright">
                {t.aboutCopyright}
              </p>

              <Group id="settings-about-links" title={t.aboutLinksGroup}>
                <Row
                  name={t.aboutLicenses}
                  desc={t.aboutLicensesDesc}
                  control={
                    <ArcButton
                      variant="secondary"
                      className="settings__row-btn"
                      onClick={() => {
                        setLicenseTab('notices')
                        setLicensesOpen(true)
                      }}
                    >
                      {t.aboutView}
                    </ArcButton>
                  }
                />
                <Row
                  name={t.aboutCommunity}
                  desc={t.aboutCommunityDesc}
                  control={
                    <span className="settings__social-group">
                      {COMMUNITY_LINKS.map((link) => (
                        <ArcTooltip key={link.id} content={link.label} side="top">
                          <ArcButton
                            variant="secondary"
                            className="settings__row-btn settings__row-icon-btn"
                            onClick={() => void openCommunity(link.url)}
                            aria-label={link.label}
                          >
                            {link.id === 'github' ? (
                              <GitHubIcon className="settings__row-icon" />
                            ) : (
                              <XIcon className="settings__row-icon" />
                            )}
                          </ArcButton>
                        </ArcTooltip>
                      ))}
                    </span>
                  }
                />
              </Group>

              <Dialog
                open={licensesOpen}
                onOpenChange={(open) => {
                  setLicensesOpen(open)
                  if (!open) setLicenseTab('notices')
                }}
              >
                <DialogContent
                  className="settings__license-dialog"
                  showCloseButton={false}
                >
                  <DialogHeader className="settings__license-header">
                    <div className="settings__license-heading">
                      <DialogTitle className="settings__license-title">
                        {t.aboutLicensesTitle}
                      </DialogTitle>
                      <DialogDescription className="settings__license-subtitle">
                        {t.aboutLicensesSubtitle}
                      </DialogDescription>
                    </div>
                    <DialogClose
                      className="settings__license-close-x"
                      aria-label={t.aboutLicensesClose}
                    >
                      <CloseIcon size={16} strokeWidth={1.8} aria-hidden="true" />
                    </DialogClose>
                  </DialogHeader>

                  <div
                    className="settings__license-tabs"
                    role="tablist"
                    aria-label={t.aboutLicensesTitle}
                  >
                    <button
                      type="button"
                      role="tab"
                      id="settings-license-tab-notices"
                      className="settings__license-tab"
                      aria-selected={licenseTab === 'notices'}
                      aria-controls="settings-license-panel"
                      onClick={() => setLicenseTab('notices')}
                    >
                      {t.aboutLicensesTabNotices}
                    </button>
                    <button
                      type="button"
                      role="tab"
                      id="settings-license-tab-apache"
                      className="settings__license-tab"
                      aria-selected={licenseTab === 'apache'}
                      aria-controls="settings-license-panel"
                      onClick={() => setLicenseTab('apache')}
                    >
                      {t.aboutLicensesTabApache}
                    </button>
                  </div>

                  <div
                    id="settings-license-panel"
                    className="settings__license-body"
                    role="tabpanel"
                    aria-labelledby={`settings-license-tab-${licenseTab}`}
                    tabIndex={0}
                  >
                    <pre className="settings__license-text">
                      {licenseTab === 'apache'
                        ? apacheLicense.trim()
                        : thirdPartyNotices.trim()}
                    </pre>
                  </div>

                  <div className="settings__license-footer">
                    <button
                      type="button"
                      className="settings__license-link"
                      onClick={() => void openCommunity(GITHUB_URL)}
                    >
                      <ExternalLink
                        size={14}
                        strokeWidth={1.8}
                        aria-hidden="true"
                        className="settings__license-link-icon"
                      />
                      <span>{t.aboutLicensesViewGithub}</span>
                    </button>
                    <ArcButton
                      variant="primary"
                      className="settings__license-close"
                      onClick={() => setLicensesOpen(false)}
                    >
                      {t.aboutLicensesClose}
                    </ArcButton>
                  </div>
                </DialogContent>
              </Dialog>
            </div>
        </div>
      </div>
      {agentDrag && draggedAgent ? (
        <div
          className="settings__agent-drag-ghost"
          style={{
            top: `${agentDrag.top}px`,
            left: `${agentDrag.left}px`,
            width: `${agentDrag.width}px`,
          }}
        >
          {renderAgentRowBody(draggedAgent, draggedAgentIndex, false)}
        </div>
      ) : null}
      </div>
    </ArcTooltipProvider>
  )
}
