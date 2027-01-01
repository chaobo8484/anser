import { Check, ChevronDown, LayoutGrid, Search } from 'lucide-react'
import {
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from 'react'
import type { KeyboardEvent as ReactKeyboardEvent, ReactNode } from 'react'
import { createPortal } from 'react-dom'
import type { AgentEffortConfig, ModelOption } from '../bindings/anser/models'
import {
  ComposerMenuItem,
  ComposerModelTrigger,
} from './components/assistant-ui/elements/composer'
import { floating } from './components/assistant-ui/elements/surfaces'
import { cn } from './lib/utils'
import {
  ModelIcon,
  agentBrand,
  brandOf,
  modelOriginOf,
  type ModelBrand,
} from './components/ui/model-icon'

/**
 * Model picker.
 *
 * There are 80+ local models, so a flat list is unusable — it needs search,
 * grouping by provider, and arrow-key selection:
 *
 *   - Menu is portaled to body: the composer lives in a scrollable container,
 *     where an absolute menu would be clipped.
 *   - Manual fixed positioning: align to the trigger's right edge first, then
 *     clamp inside the window; flip below when there is not enough room above,
 *     shrinking max-height accordingly.
 *   - Recompute position from three event sources: ResizeObserver (row count
 *     changes after filtering), window resize, and scroll (must capture —
 *     scrolling happens in descendant containers and does not bubble to window).
 *   - Keyboard cursor is an **index**, not focus: highlight ≠ selection.
 *     Selection is the ✓ on the right, highlight is the row background, and
 *     Enter commits the highlighted row.
 *
 * The component is fully controlled: the value lives in the parent (to pass to
 * Go's SetModel), and this component only calls back.
 */

/** One row in the menu. */
interface MenuEntry {
  id: string
  name: string
  /** Provider heading; an empty string means ungrouped (Claude's default / opus aliases, etc.). */
  provider: string
  free: boolean
  /** For search: the full label from ACP, easier to match than the id (e.g. DeepSeek V4.1 Flash). */
  keywords: string
  /** Brand icon. Models with an unrecognized vendor are treated as OpenCode's
      own models and use the OpenCode mark as fallback — every row starts with
      an icon, so they do not look ragged. */
  brand: ModelBrand
}

interface MenuGroup {
  provider: string
  /** index is a **flat index**: headings are not selectable, the cursor only counts rows. */
  items: Array<{ entry: MenuEntry; index: number }>
}

interface GroupedEntries {
  groups: MenuGroup[]
  /** ordered expands in visual order (ungrouped first, providers alphabetically); keyboard navigation only walks it. */
  ordered: MenuEntry[]
}

/** Placeholder on the trigger when no model has been selected yet, not a menu
 * option: the menu only lists real models. */
const PLACEHOLDER_NAME = '选择模型'
/** The trigger cannot fit the full name, so truncate manually (truncate has no
 * box to act on for bare text nodes). Claude multi-provider ids include a
 * `provider/` prefix, and 26 chars would cut off the model name suffix
 * (important context markers like `[1m]`); 34 covers most combinations. */
const TRIGGER_MAX = 34
const EDGE_GUTTER = 8
const TRIGGER_GAP = 6
const MENU_WIDTH = 320
const MENU_MAX_HEIGHT = 360
/** Flip below when there is less room than this above — showing only three or four rows is pointless. */
const MENU_MIN_HEIGHT = 200

/**
 * Compute a **group name** and **display name** for each model.
 *
 * The group is the first segment (`nvidia`, `magpie`, `opencode`): that is the
 * real vendor / account boundary. Later segments are subdirectories within a
 * provider (`thinkingmachines`, `commandcode-plan`, `trae-cn`) and carry no
 * grouping meaning for users — grouping by them would split one vendor into a
 * dozen headings and make scanning harder.
 *
 * By default the display name keeps only the last segment
 * (`nvidia/thinkingmachines/inkling-2-mini` → `inkling-2-mini`); the middle
 * layer is the upstream vendor, not what the user is choosing.
 *
 * Only duplicate names are lengthened, and they take the **shortest unique
 * suffix** rather than "the first unused in this group": the latter assigns by
 * iteration order, so `deepseek/deepseek-v4-pro` grabs the two-segment form
 * and forces `commandcode-plan/deepseek/deepseek-v4-pro` into a `(2)` fallback.
 * First check whether each suffix is unique among all same-name peer items in
 * the group; if so use it directly, giving `commandcode-plan/deepseek/deepseek-v4-pro`
 * and `deepseek/deepseek-v4-pro` their own fully distinguishing forms.
 */
function disambiguateNames(
  models: readonly ModelOption[],
): Array<{ provider: string; name: string }> {
  const parsed = models.map((m) => {
    const rawSegments = m.id.split('/')
    const { provider } = modelOriginOf(m.id)
    let tail = m.id
    let displayBase = ''

    if (rawSegments.length > 1 && rawSegments[0].toLowerCase() === 'magpie') {
      /* magpie is an aggregation gateway; the first segment after it is the
       * real upstream provider: magpie/workbuddy/... → workbuddy,
       * magpie/commandcode-plan/... → commandcode-plan. Grouping by provider
       * keeps rows with same-name models from piling under one big magpie heading.
       *
       * Model names prefer the label from ACP (e.g. DeepSeek V4.1 Flash · WorkBuddy),
       * stripping the provider suffix and the magpie/ prefix; it is more readable
       * than the last id segment and preserves casing and version dots. */
      const rest = rawSegments.slice(2)
      tail = rest.join('/') || rawSegments[rawSegments.length - 1]
      const segments = rest.length > 0 ? rest : [rawSegments[rawSegments.length - 1]]
      let label = (m.label ?? '').trim()
      const dot = label.lastIndexOf(' · ')
      if (dot > 0) label = label.slice(0, dot).trim()
      if (label.toLowerCase().startsWith('magpie/')) {
        label = label.slice('magpie/'.length).trim()
      }
      if (label.includes('/')) {
        label = label.slice(label.lastIndexOf('/') + 1)
      }
      return {
        id: m.id,
        provider,
        tail,
        segments,
        base: label || segments[segments.length - 1],
      }
    }

    const cut = m.id.indexOf('/')
    // All segments after provider, for progressive lengthening.
    tail = cut <= 0 ? m.id : m.id.slice(cut + 1)
    const segments = tail.split('/')
    displayBase = segments[segments.length - 1]

    /* Display names prefer the label from ACP (e.g. DeepSeek V4.1 Flash · WorkBuddy,
     * Claude Opus 5.6 · Command Code Plan, GPT-6 Luna), stripping the provider
     * suffix and path prefix; fall back to the id tail only when there is no
     * label. Claude Code / Codex adapters also return readable labels; using
     * only raw ids would show values like `commandcode-plan/claude-opus-5-6[1m]`
     * or `gpt-6-luna`. */
    let base = displayBase
    let label = (m.label ?? '').trim()
    if (label) {
      const dot = label.lastIndexOf(' · ')
      if (dot > 0) label = label.slice(0, dot).trim()
      if (provider) {
        const prefix = `${provider.toLowerCase()}/`
        if (label.toLowerCase().startsWith(prefix)) {
          label = label.slice(prefix.length).trim()
        }
      }
      if (label.includes('/')) {
        label = label.slice(label.lastIndexOf('/') + 1).trim()
      }
      if (label) base = label
    }
    return { id: m.id, provider, tail, segments, base }
  })

  // Within each group, which full paths each short name maps to.
  const byBase = new Map<string, typeof parsed>()
  for (const p of parsed) {
    const key = `${p.provider}\u0000${p.base}`
    const bucket = byBase.get(key)
    if (bucket) bucket.push(p)
    else byBase.set(key, [p])
  }

  return parsed.map((p) => {
    const siblings = byBase.get(`${p.provider}\u0000${p.base}`) ?? []
    if (siblings.length <= 1) return { provider: p.provider, name: p.base }

    // From shortest to longest, find the first suffix belonging only to this
    // item and not shared with any sibling.
    for (let take = 2; take <= p.segments.length; take += 1) {
      const candidate = p.segments.slice(-take).join('/')
      const clashes = siblings.filter((s) => {
        if (s === p) return false
        // Whether a sibling's suffix also ends with this segment.
        const sTail = s.segments.slice(-take).join('/')
        return sTail === candidate
      })
      if (clashes.length === 0) {
        return { provider: p.provider, name: candidate }
      }
    }

    // When even the full path is identical (true duplicate ids), only ordinals
    // remain; distinguish direct and magpie routes to the same model by route name.
    const same = siblings.filter((s) => s.tail === p.tail)
    if (same.length <= 1) return { provider: p.provider, name: p.base }
    const isMagpie = (item: (typeof parsed)[number]) =>
      item.id.toLowerCase().startsWith('magpie/')
    const sameRoute = same.filter((s) => isMagpie(s) === isMagpie(p))
    if (sameRoute.length <= 1) {
      return {
        provider: p.provider,
        name: isMagpie(p) ? `${p.base} (magpie)` : p.base,
      }
    }
    const ordinal = sameRoute.indexOf(p) + 1
    return {
      provider: p.provider,
      name: isMagpie(p)
        ? `${p.base} (magpie ${ordinal})`
        : `${p.base} (${ordinal})`,
    }
  })
}

/**
 * Filter first, then group.
 *
 * Order must not be reversed: grouping before filtering leaves several empty
 * headings when a search matches one provider.
 */
function groupEntries(entries: readonly MenuEntry[]): GroupedEntries {
  const ungrouped: Array<{ entry: MenuEntry; index: number }> = []
  const byProvider = new Map<
    string,
    Array<{ entry: MenuEntry; index: number }>
  >()

  for (const entry of entries) {
    if (entry.provider) {
      const bucket = byProvider.get(entry.provider)
      if (bucket) bucket.push({ entry, index: -1 })
      else byProvider.set(entry.provider, [{ entry, index: -1 }])
    } else {
      ungrouped.push({ entry, index: -1 })
    }
  }

  const groups: MenuGroup[] = []
  if (ungrouped.length > 0) groups.push({ provider: '', items: ungrouped })
  // Sort providers alphabetically, not by first appearance: rows must not swap in front of the user when the list refreshes.
  for (const provider of [...byProvider.keys()].sort((a, b) =>
    a.localeCompare(b),
  )) {
    groups.push({ provider, items: byProvider.get(provider)! })
  }

  /* index must be reassigned in visual order, not raw models order.
   *
   * After the menu groups and sorts by provider, DOM order differs from the
   * original catalog; if the keyboard cursor still follows raw order, ↓ jumps
   * erratically between groups and Enter commits something other than the
   * highlighted row. Claude Code has 7 providers / 60+ models, where this
   * mismatch is very noticeable. */
  const ordered: MenuEntry[] = []
  let flat = 0
  for (const group of groups) {
    for (const item of group.items) {
      item.index = flat
      flat += 1
      ordered.push(item.entry)
    }
  }
  return { groups, ordered }
}

/** Search matches name, full id, provider, and label. Plain substring, no reranking. */
function matchesQuery(entry: MenuEntry, query: string): boolean {
  if (!query) return true
  return (
    entry.name.toLowerCase().includes(query) ||
    entry.id.toLowerCase().includes(query) ||
    entry.provider.toLowerCase().includes(query) ||
    entry.keywords.toLowerCase().includes(query)
  )
}

/** "Overview" at the top of the run-mode model menu: lists each Crew agent's current model. */
export interface ModelOverviewEntry {
  id: string
  name: string
  model: string
  icon?: ReactNode
  modelIcon?: ReactNode
}

export function ModelPicker({
  models,
  value,
  onChange,
  agent = '',
  disabled = false,
  loading = false,
  efforts = null,
  effort = '',
  onEffort,
  effortLoading = false,
  compact = false,
  fallbackLabel,
  fallbackIcon,
  overview,
  overviewSelectedId,
  onOverviewSelect,
}: {
  models: ModelOption[]
  /** Currently selected id; empty string hands control to the agent's default model. */
  value: string
  onChange: (id: string) => void
  /** Current agent id; fallback icon when the model name does not reveal a brand (e.g. Claude Code's default). */
  agent?: string
  /** Disable when the catalog is not loaded yet (or failed to load): an empty menu is pointless. */
  disabled?: boolean
  /** Querying the agent's model catalog. codex-acp takes a dozen seconds in practice, so feedback is required. */
  loading?: boolean
  /** Reasoning effort config; null means this agent has no effort concept, and the bottom row is not shown. */
  efforts?: AgentEffortConfig | null
  /** Current effort value; empty string means the agent's default tier. */
  effort?: string
  onEffort?: (value: string) => void
  /** Re-querying effort tiers for the current model. The effort row stays visible but cannot expand while loading. */
  effortLoading?: boolean
  /** In narrow containers show only the icon (name goes in the title tooltip). */
  compact?: boolean
  /** Still show this name on the trigger when the catalog is not loaded or the current model is not listed. */
  fallbackLabel?: string
  /** Still show this icon on the trigger when the catalog is not loaded or the current model's brand is unknown. */
  fallbackIcon?: ReactNode
  /** Crew model overview entries; passed only in run mode, adding an "Overview" entry at the top of the menu. */
  overview?: readonly ModelOverviewEntry[]
  /** Currently selected Crew agent id in the overview. */
  overviewSelectedId?: string
  /** Switch to an agent when its row is clicked in the overview. */
  onOverviewSelect?: (id: string) => void
}) {
  const [open, setOpen] = useState(false)
  const [query, setQuery] = useState('')
  const [highlighted, setHighlighted] = useState(0)
  const [overviewOpen, setOverviewOpen] = useState(false)
  /* Effort is a separate submenu: the main menu shows only one "Effort  High ⌄"
   * row and expands the tiers on click. Tiers are a secondary property of the
   * model, and laying them out as a row of pills would make the main list noisy. */
  const [effortOpen, setEffortOpen] = useState(false)

  const rootRef = useRef<HTMLDivElement | null>(null)
  const menuRef = useRef<HTMLDivElement | null>(null)
  const listRef = useRef<HTMLDivElement | null>(null)
  const uid = useId()

  // After the menu closes, "Overview" returns to the default model list so no subview lingers on the next open.
  useEffect(() => {
    if (!open) setOverviewOpen(false)
  }, [open])

  /* entries' identity is the payload problem: creating a new array on every
   * render recomputes all of visible / groups, and highlight resets on every
   * keypress — silently breaking keyboard navigation. So depend only on models. */
  const entries = useMemo<MenuEntry[]>(() => {
    const names = disambiguateNames(models)
    const fallbackBrand = agentBrand(agent)
    return models.map((m, i) => ({
      id: m.id,
      name: names[i].name || m.label || m.id,
      provider: names[i].provider,
      free: m.free,
      keywords: m.label ?? '',
      /* Icons use the model itself, not the group name: magpie/workbuddy/hy4-preview-f
       * must resolve to Hunyuan rather than a generic provider image.
       * Models whose vendor is unknown (e.g. Claude Code's default) fall back to the current agent. */
      brand: brandOf(`${m.id} ${m.label ?? ''}`) ?? fallbackBrand,
    }))
  }, [models, agent])

  const visible = useMemo(() => {
    const q = query.trim().toLowerCase()
    return entries.filter((entry) => matchesQuery(entry, q))
  }, [entries, query])

  const { groups, ordered } = useMemo(
    () => groupEntries(visible),
    [visible],
  )

  /* The catalog may refresh in the background and the selected model may
   * disappear while the menu is open — a bare index would go out of range,
   * making Enter silently do nothing. Clamp before use. */
  const activeIndex = Math.min(highlighted, Math.max(ordered.length - 1, 0))

  const selected = entries.find((entry) => entry.id === value)
  /* The trigger shows only the model name; provider appears only in expanded menu group headings. */
  const triggerLabel = selected
    ? selected.name
    : fallbackLabel || PLACEHOLDER_NAME
  const shownLabel =
    triggerLabel.length > TRIGGER_MAX
      ? `${triggerLabel.slice(0, TRIGGER_MAX - 1)}…`
      : triggerLabel

  /* Display value of the effort row. Empty string means the agent's default
   * tier; show "Default" rather than blank — a row with only a label and no
   * value looks broken. */
  const effortOptions = efforts?.options ?? []
  const effortCurrent = effortOptions.find((o) => o.id === effort)
  const effortLabel = effortCurrent?.label ?? '默认'
  /* Do not show effort before any model has been selected (first use): at that
   * point effort comes from the agent's default config and has nothing to do
   * with the model the user is choosing; showing it next to "Select model"
   * would read like "Select model High" and mislead. Show it as usual once a
   * model has been selected. */
  const showEffortRow =
    Boolean(selected) && (effortOptions.length > 0 || effortLoading)

  const place = useCallback(() => {
    const root = rootRef.current
    const menu = menuRef.current
    if (!root || !menu) return

    const from = root.getBoundingClientRect()
    const width = Math.min(MENU_WIDTH, window.innerWidth - EDGE_GUTTER * 2)
    // Align first, then clamp: exact alignment when there is room, pushed back only near the edge.
    const preferred = from.right - width
    const left = Math.max(
      EDGE_GUTTER,
      Math.min(preferred, window.innerWidth - width - EDGE_GUTTER),
    )

    const roomAbove = from.top - TRIGGER_GAP - EDGE_GUTTER
    const roomBelow =
      window.innerHeight - from.bottom - TRIGGER_GAP - EDGE_GUTTER
    const openUp =
      roomAbove >= Math.min(MENU_MAX_HEIGHT, MENU_MIN_HEIGHT) ||
      roomAbove >= roomBelow
    /* Take available space by direction first, then cap by window height: in a
     * very short window MENU_MIN_HEIGHT may exceed available space, and forcing
     * it would overflow the viewport. */
    const maxHeight = Math.min(
      window.innerHeight - EDGE_GUTTER * 2,
      Math.max(
        MENU_MIN_HEIGHT,
        Math.min(MENU_MAX_HEIGHT, openUp ? roomAbove : roomBelow),
      ),
    )

    /* Only write changed values: ResizeObserver observes the menu itself, and
     * repeatedly writing the same maxHeight wastes a layout pass — in extreme
     * cases it can even oscillate. */
    const set = (prop: 'width' | 'maxHeight' | 'left' | 'top', next: string) => {
      if (menu.style[prop] !== next) menu.style[prop] = next
    }

    set('width', `${width}px`)
    set('maxHeight', `${maxHeight}px`)
    // Measure height after setting maxHeight: a synchronous offsetHeight read flushes layout.
    const height = menu.offsetHeight
    const top = openUp ? from.top - TRIGGER_GAP - height : from.bottom + TRIGGER_GAP

    set('left', `${Math.round(left)}px`)
    set('top', `${Math.round(Math.max(EDGE_GUTTER, top))}px`)
  }, [])

  /* Measure position before showing on open.
   *
   * Use useLayoutEffect rather than effect + requestAnimationFrame: the former
   * runs before the browser paints, when the DOM has already been laid out, so
   * it can measure directly — the menu does not flash at the body origin and
   * then jump into place. */
  useLayoutEffect(() => {
    if (!open) return undefined
    const menu = menuRef.current
    if (!menu) return undefined

    place()

    // Row count changes after filtering → height changes → top must be recomputed, or the growing menu covers the trigger.
    const observer = new ResizeObserver(() => place())
    observer.observe(menu)

    window.addEventListener('resize', place)
    /* capture is required: scrolling happens in descendant containers such as
     * the transcript and does not bubble to window. But scrolling inside the
     * menu's own list is also captured — that should not trigger repositioning
     * (position has not changed, and rewriting style during scrolling would
     * interrupt momentum). */
    const onScroll = (event: Event) => {
      const target = event.target
      if (target instanceof Node && menu.contains(target)) return
      place()
    }
    window.addEventListener('scroll', onScroll, true)

    return () => {
      observer.disconnect()
      window.removeEventListener('resize', place)
      window.removeEventListener('scroll', onScroll, true)
    }
  }, [open, place])

  /* Close on outside click.
   *
   * The menu is portaled to body and is not in rootRef's DOM subtree, so
   * menuRef must be checked as well — without that line, clicking a menu row
   * counts as "outside", the menu closes and becomes unclickable before the
   * browser synthesizes click, and the selection is lost. */
  useEffect(() => {
    if (!open) return undefined

    const onPointerDown = (event: PointerEvent) => {
      const target = event.target as Node
      if (rootRef.current?.contains(target)) return
      if (menuRef.current?.contains(target)) return
      setOpen(false)
      setEffortOpen(false)
    }

    document.addEventListener('pointerdown', onPointerDown, true)
    return () => document.removeEventListener('pointerdown', onPointerDown, true)
  }, [open])

  /* Keep highlight scrolled into view.
   *
   * Use offsetTop / offsetHeight rather than getBoundingClientRect: menu entry
   * has a 140ms scale animation and rect includes the transform — geometry
   * measured at open time is scaled down, so scrolling falls short (observed
   * 80px off, leaving the selected row below the viewport).
   * offset* are layout values, independent of transform.
   *
   * Set scrollTop manually rather than scrollIntoView: the latter also scrolls
   * all ancestors, and the menu is portaled under body, whose ancestor chain
   * includes document.
   *
   * query must be in the dependencies: typing resets highlight to 0, and if it
   * was already 0 the effect would not rerun, leaving scroll position on the
   * previous result set. */
  useEffect(() => {
    if (!open) return undefined
    const frame = requestAnimationFrame(() => {
      const box = listRef.current
      const row = document.getElementById(`${uid}-${activeIndex}`)
      if (!box || !row) return

      // Row offsetTop is relative to offsetParent (the fixed-position menu);
      // subtract the list's own offsetTop to get "position within scrolled content".
      const top = row.offsetTop - box.offsetTop
      const bottom = top + row.offsetHeight
      // Leave room for the sticky provider heading when scrolling up, or the row is covered by the heading.
      const pad = 22
      if (top - pad < box.scrollTop) {
        box.scrollTop = Math.max(0, top - pad)
      } else if (bottom > box.scrollTop + box.clientHeight) {
        box.scrollTop = bottom - box.clientHeight
      }
    })
    return () => cancelAnimationFrame(frame)
  }, [open, activeIndex, query, uid])

  const toggle = useCallback(() => {
    if (open) {
      setOpen(false)
      return
    }
    // Clear search on open: keeping the last query would show a list the user did not ask for.
    setQuery('')
    // Also collapse submenus; otherwise they hang open on the next open.
    setEffortOpen(false)
    // Put the cursor on the currently selected row, not always on the first row.
    const at = ordered.findIndex((entry) => entry.id === value)
    setHighlighted(at < 0 ? 0 : at)
    setOpen(true)
  }, [open, ordered, value])

  /* Selecting a model does **not** close the menu.
   *
   * Why: model and effort are configured together — after changing the model
   * you often still adjust effort (tiers differ per model, and the tier list
   * changes with it). Closing immediately would force users to click the
   * trigger again just to see the new tiers.
   *
   * Closing is handled by three places instead:
   *   - selecting an effort (see the onEffort handler below)
   *   - clicking outside the menu (see the outside-click effect)
   *   - pressing Esc
   */
  const commit = useCallback(
    (entry: MenuEntry | undefined) => {
      if (!entry) return
      onChange(entry.id)
    },
    [onChange],
  )

  /* Escape must work from any focused element in the menu: rows, effort
   * button, and search box are all inside the dialog in the portal. The input /
   * trigger handle it first and bubbling to the menu container would run it
   * twice, so route everything through one helper that stops propagation. */
  const handleMenuEscape = (event: ReactKeyboardEvent<HTMLElement>) => {
    if (event.key !== 'Escape' || !open) return
    event.preventDefault()
    event.stopPropagation()
    /* When a submenu is open, Esc closes it first — the user intends to "exit
     * this layer", not "close the whole model menu". */
    if (overviewOpen) {
      setOverviewOpen(false)
      return
    }
    if (effortOpen) {
      setEffortOpen(false)
      return
    }
    /* When the search box has content, clear it first and close only on the
     * next press — closing immediately would swallow the keypress from a user
     * who just wanted to search again. */
    if (query) {
      setQuery('')
      setHighlighted(0)
      return
    }
    setOpen(false)
    rootRef.current?.querySelector('button')?.focus()
  }

  /* Bound to the trigger; rows are <button>, where Enter activates natively,
   * so binding there too would commit twice. */
  const onMenuKeyDown = (event: ReactKeyboardEvent<HTMLElement>) => {
    if (event.key === 'Escape') {
      handleMenuEscape(event)
      return
    }

    if (!open) {
      if (
        event.key === 'ArrowDown' ||
        event.key === 'ArrowUp' ||
        event.key === 'Enter'
      ) {
        event.preventDefault()
        toggle()
      }
      return
    }

    if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      if (ordered.length === 0) return
      event.preventDefault()
      const delta = event.key === 'ArrowDown' ? 1 : -1
      // Wrap: pressing down past the end returns to the top.
      setHighlighted((activeIndex + delta + ordered.length) % ordered.length)
      return
    }

    if (event.key === 'Enter') {
      if (ordered.length === 0) return
      event.preventDefault()
      commit(ordered[activeIndex])
    }
  }

  return (
    <div ref={rootRef} className="chat-shell__model">
      <ComposerModelTrigger
        model={shownLabel}
        compact={compact}
        /* Put the brand icon before the name, in the same position as menu rows.
           Before a model is selected there is no selected entry, so no icon is shown. */
        icon={
          selected?.brand ? (
            <ModelIcon brand={selected.brand} size={14} />
          ) : (
            fallbackIcon
          )
        }
        /* Show the current effort after the model name — these two are one
         * thing ("which model, how deep"), and splitting them across places
         * makes effort look like a separate setting.
         * Do not show effort on first use before a model is selected (only
         * "Select model" remains); do not show the default tier either: the
         * agent decides that itself, and writing it is just noise. */
        hint={selected && effortLabel !== '默认' ? effortLabel : undefined}
        open={open}
        onClick={toggle}
        onKeyDown={onMenuKeyDown}
        disabled={disabled}
        aria-label="选择模型"
        aria-haspopup="listbox"
        aria-expanded={open}
      />

      {createPortal(
        <div
          ref={menuRef}
          data-slot="composer-menu"
          data-open={open || undefined}
          role="dialog"
          aria-label="选择模型"
          className={cn(floating, 'chat-shell__model-menu')}
          onKeyDown={handleMenuEscape}
          style={{
            position: 'fixed',
            zIndex: 80,
            width: MENU_WIDTH,
          }}
        >
            {overview && overview.length > 0 ? (
              <ComposerMenuItem
                className="chat-shell__model-overview-toggle"
                active={overviewOpen}
                onClick={() => setOverviewOpen((value) => !value)}
                aria-expanded={overviewOpen}
              >
                <span className="flex size-4 shrink-0 items-center justify-center">
                  <LayoutGrid aria-hidden className="size-3.5" />
                </span>
                <span className="min-w-0 flex-1 truncate text-start">总览</span>
                <span className="text-muted-foreground shrink-0 text-[11px]">
                  {overview.length}
                </span>
                <ChevronDown
                  aria-hidden
                  className="size-3 shrink-0 opacity-60 transition-transform duration-200"
                  style={{
                    transform: overviewOpen ? 'rotate(180deg)' : undefined,
                  }}
                />
              </ComposerMenuItem>
            ) : null}

            {overviewOpen && overview ? (
              <div
                role="listbox"
                aria-label="Crew 模型总览"
                className="quiet-scrollbar -mr-1.5 mt-1 flex min-h-0 flex-1 flex-col gap-0.5 overflow-y-auto pr-1.5"
              >
                {overview.map((entry) => {
                  const isCurrent = entry.id === overviewSelectedId
                  return (
                    <ComposerMenuItem
                      key={entry.id}
                      role="option"
                      aria-selected={isCurrent}
                      active={isCurrent}
                      onClick={() => {
                        onOverviewSelect?.(entry.id)
                        setOverviewOpen(false)
                        setOpen(false)
                      }}
                    >
                      <span className="flex size-4 shrink-0 items-center justify-center">
                        {entry.icon}
                      </span>
                      <span className="min-w-0 flex-1 truncate text-start">
                        {entry.name}
                      </span>
                      <span className="text-muted-foreground flex min-w-0 max-w-[46%] items-center gap-1 text-[11px]">
                        {entry.modelIcon ? (
                          <span className="flex size-3.5 shrink-0 items-center justify-center">
                            {entry.modelIcon}
                          </span>
                        ) : null}
                        <span className="truncate">{entry.model}</span>
                      </span>
                      <span className="flex w-4 shrink-0 justify-end">
                        {isCurrent ? (
                          <Check aria-hidden className="text-primary size-3.5" />
                        ) : null}
                      </span>
                    </ComposerMenuItem>
                  )
                })}
              </div>
            ) : null}

            <div
              className={cn('relative shrink-0', overviewOpen && 'hidden')}
            >
              <Search
                aria-hidden
                className="text-muted-foreground pointer-events-none absolute start-2.5 top-1/2 size-3.5 -translate-y-1/2"
              />
              <input
                type="search"
                value={query}
                onChange={(event) => {
                  setQuery(event.target.value)
                  // Typing puts the cursor back at the top.
                  setHighlighted(0)
                }}
                onKeyDown={onMenuKeyDown}
                placeholder="搜索模型…"
                aria-label="搜索模型"
                autoComplete="off"
                spellCheck={false}
                className={cn(
                  'text-foreground h-8 w-full rounded-[10px] bg-foreground/[0.04] ps-8 pe-2.5 text-[13px] outline-none',
                  'placeholder:text-muted-foreground focus-visible:ring-1 focus-visible:ring-foreground/20',
                  'dark:bg-foreground/[0.06] [&::-webkit-search-cancel-button]:appearance-none',
                )}
              />
            </div>

            <div
              ref={listRef}
              role="listbox"
              aria-label="可用模型"
              className={cn(
                "quiet-scrollbar -mr-1.5 mt-1 min-h-0 flex-1 overflow-y-auto pr-1.5",
                overviewOpen && 'hidden',
              )}
            >
              {visible.length === 0 ? (
                <div className="text-muted-foreground px-2.5 py-6 text-center text-[13px]">
                  {loading ? '正在读取模型列表…' : '没有匹配的模型'}
                </div>
              ) : (
                groups.map((group) => (
                  <div key={group.provider || '__ungrouped'}>
                    {group.provider ? (
                      // aria-hidden: if a heading announced itself, it would be read as an option unreachable by arrow keys.
                      <div aria-hidden className="chat-shell__model-heading">
                        {group.provider}
                      </div>
                    ) : null}

                    {group.items.map(({ entry, index }) => {
                      const isSelected = entry.id === value
                      return (
                        <ComposerMenuItem
                          key={entry.id || '__default'}
                          id={`${uid}-${index}`}
                          role="option"
                          aria-selected={isSelected}
                          active={index === activeIndex}
                          onClick={() => commit(entry)}
                          onPointerEnter={() => setHighlighted(index)}
                        >
                          {/* Brand icon. When unrecognized, leave an empty slot of the same width: row starts
                               must stay aligned even if "this model has no logo". */}
                          <span className="flex size-4 shrink-0 items-center justify-center">
                            {entry.brand ? (
                              <ModelIcon brand={entry.brand} size={14} />
                            ) : null}
                          </span>
                          <span className="min-w-0 flex-1 truncate text-start">
                            {entry.name}
                          </span>
                          {entry.free ? (
                            <span className="chat-shell__model-free shrink-0 rounded-[3px] px-1 py-px font-mono text-[10px]">
                              free
                            </span>
                          ) : null}
                          {/* Fixed-width slot: empty when unselected, otherwise selecting changes row width and the whole column jitters. */}
                          <span className="flex w-4 shrink-0 justify-end">
                            <Check
                              aria-hidden
                              className={cn(
                                'text-primary size-3.5 transition-[opacity,transform] duration-150 motion-reduce:transition-none',
                                isSelected
                                  ? 'scale-100 opacity-100'
                                  : 'scale-90 opacity-0',
                              )}
                            />
                          </span>
                        </ComposerMenuItem>
                      )
                    })}
                  </div>
                ))
              )}
            </div>

            {/* Reasoning effort: one "Effort  High ⌄" row at the bottom of the menu.
             *
             * Tiers are not laid out inline; clicking this row expands a
             * submenu. A row of pills would make the main list noisy, and
             * effort is a secondary model property most users do not change
             * every time they open the menu.
             *
             * Rendered only when the agent actually provides an effort config
             * (opencode 4 tiers, Claude 6, Codex 5; the values come entirely from
             * ACP). */}
            {showEffortRow && onEffort ? (
              <div
                className={cn(
                  'chat-shell__model-effort',
                  overviewOpen && 'hidden',
                )}
              >
                <button
                  type="button"
                  className={cn(
                    'chat-shell__model-effort-row',
                    effortOpen && 'open',
                  )}
                  onClick={() => {
                    // Tiers are still loading: clicking is pointless; do not make it look broken.
                    if (effortLoading) return
                    setEffortOpen((v) => !v)
                  }}
                  disabled={effortLoading}
                  aria-haspopup="menu"
                  aria-expanded={effortOpen}
                >
                  <span>强度</span>
                  <span className="chat-shell__model-effort-value">
                    {effortLoading ? '读取中…' : effortLabel}
                    <ChevronDown
                      aria-hidden
                      className={cn(
                        'chat-shell__model-effort-chev',
                        effortOpen && 'open',
                      )}
                    />
                  </span>
                </button>

                {/* Submenu: expands upward above the effort row.
                 *
                 * Why upward: the effort row is already at the bottom of the
                 * main menu, so expanding down would overflow the window;
                 * upward covers the model list, which the user is not looking
                 * at while choosing a tier. */}
                {effortOpen ? (
                  <div
                    role="menu"
                    aria-label="推理强度"
                    className={cn(
                      floating,
                      'chat-shell__model-effort-menu',
                    )}
                  >
                    {effortOptions.map((opt) => {
                      const active = effort === opt.id
                      return (
                        <button
                          key={opt.id}
                          type="button"
                          role="menuitemradio"
                          aria-checked={active}
                          className="chat-shell__model-effort-item"
                          onClick={() => {
                            onEffort(opt.id)
                            /* Selecting effort closes the whole menu — it signals
                             * "configuration is done", unlike selecting only a
                             * model (where effort may still be adjusted next,
                             * see the commit comment). */
                            setEffortOpen(false)
                            setOpen(false)
                          }}
                        >
                          <span className="min-w-0 flex-1 truncate text-start">
                            {opt.label}
                          </span>
                          <span className="flex w-4 shrink-0 justify-end">
                            {active ? (
                              <Check aria-hidden className="size-3.5" />
                            ) : null}
                          </span>
                        </button>
                      )
                    })}
                  </div>
                ) : null}
              </div>
            ) : null}
          </div>,
          document.body,
        )}
    </div>
  )
}
