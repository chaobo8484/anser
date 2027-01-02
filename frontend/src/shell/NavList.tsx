import { useEffect, useLayoutEffect, useRef, useState, type ComponentType } from 'react'
import { createPortal } from 'react-dom'
import { ChevronDown, Frame, Settings, type LucideProps } from 'lucide-react'
import { SETTINGS_ICON, SETTINGS_ORDER, type SettingsCategory } from '../settings/settings-nav'
import { prefersReducedMotion } from '../shared/motion'
import { useNavLamp } from './navlamp'
import { usePresence } from '../shared/use-presence'

/**
 * Main navigation, shared by both forms:
 *
 *   variant="side"  vertical list in the sidebar: 34px rows, no group titles
 *   variant="top"   horizontal tabs in the title bar: 28px pills, selected item marked by a sliding backdrop
 *
 * "Settings" is fixed at the bottom in the sidebar (rendered by Sidebar's .side-foot),
 * and stays inline at the end in the top tab row, keeping it one line.
 *
 * Icons use lucide-react. Size and stroke width are controlled uniformly via CSS (.nav-ic);
 * the component only draws paths and does not hardcode width/height.
 */

export type SectionId = 'canvas' | 'settings'

export interface NavItem {
  id: SectionId
  label: string
  icon: ComponentType<LucideProps>
  /** Class name added to the icon, for per-item tweaks (e.g. flip, rotate) */
  iconClass?: string
}

/** Navigation item structure. Labels are filled at render time for the current language, see navItems(). */
const NAV_DEFS: { id: SectionId; icon: ComponentType<LucideProps>; iconClass?: string }[] = [
  // Canvas sits first, to the left of the existing items in the horizontal top-tab form.
  { id: 'canvas', icon: Frame },
]

const SETTINGS_DEF = { id: 'settings' as const, icon: Settings }

/**
 * Build navigation items for the current language.
 * Labels come from ui-copy.ts; switching language regenerates the whole list,
 * so the top-tab backdrop remeasures for changed text width and follows automatically.
 */
export function navItems(nav: Record<SectionId, string>): {
  items: NavItem[]
  settings: NavItem
} {
  return {
    items: NAV_DEFS.map((d) => ({ ...d, label: nav[d.id] })),
    settings: { ...SETTINGS_DEF, label: nav.settings },
  }
}

interface NavListProps {
  variant: 'side' | 'top'
  active: SectionId
  onSelect: (id: SectionId) => void
  /** Navigation item names, keyed by SectionId */
  nav: Record<SectionId, string>
  /** Accessible name for the main navigation */
  label: string
  /**
   * The next three are used only when variant="top".
   *
   * When the sidebar is collapsed, Settings category children have nowhere to go -- they live in
   * .side-foot, while the whole sidebar is unmounted. In top form they become a popover dropping
   * below the Settings tab, the same metaphor as children growing out of the parent in the sidebar, only downward.
   */
  settingsCategory?: SettingsCategory
  onSelectSettingsCategory?: (id: SettingsCategory) => void
  settingsOpen?: boolean
  onToggleSettings?: () => void
  /** Settings category copy, shared with Sidebar */
  settingsLabels?: Record<SettingsCategory, string>
}

export default function NavList({
  variant,
  active,
  onSelect,
  nav,
  label,
  settingsCategory,
  onSelectSettingsCategory,
  settingsOpen = false,
  onToggleSettings,
  settingsLabels,
}: NavListProps) {
  const { items: navItemsList, settings } = navItems(nav)
  const navRef = useRef<HTMLElement>(null)
  const thumbRef = useRef<HTMLElement>(null)
  const menuRef = useRef<HTMLDivElement>(null)
  /* Backdrop position, size, and opacity are all written imperatively to the DOM by the effect.
   *
   * thumbReady uses a ref instead of state: it only affects the "snap into place on first load"
   * decision and does not participate in rendering. Using state would introduce two problems --
   *   1. Stale closure: the effect deps do not include it (doing so would loop forever),
   *      so the effect always reads the value from the first render;
   *   2. Extra render: setState re-runs the component, interrupting the in-progress spring.
   *
   * A ref always reads the latest value and does not trigger rendering. */
  const thumbReadyRef = useRef(false)

  // Pointer highlight is enabled only in sidebar form
  useNavLamp(navRef, variant === 'side')

  /* Selected backdrop: a spring moves a backdrop to the current selected item.
   *
   * Both forms share this logic; only the axis differs:
   *
   *   Top tabs (.seg)  slide horizontally, measure offsetLeft / offsetWidth
   *   Sidebar (.nav)   slide vertically, measure offsetTop / offsetHeight
   *
   * Position is measured, so window resizing, label text changes, and font-size steps all keep up.
   *
   * Uses a spring instead of a CSS transition: on reversal mid-way the spring keeps momentum,
   * while a transition restarts from zero. The difference is obvious when clicking several items in a row. */
  useEffect(() => {
    const nav = navRef.current
    const thumb = thumbRef.current
    if (!nav || !thumb) return

    const target = nav.querySelector<HTMLElement>('.nav-row.on')
    if (!target) {
      /* The current selected item is not in this container.
       *
       * Happens in sidebar form: when "Settings" is selected, that row is rendered by .side-foot,
       * not inside .nav. The backdrop should be **hidden** then, but thumbReady must not be reset to
       * false -- resetting would mean when the user switches from Settings back to any main nav item,
       * the backdrop is treated as "first appearance" and jumps directly to the target with no slide animation.
       *
       * So only drop opacity to 0 here, keeping the ready state. */
      thumb.style.opacity = '0'
      return
    }

    const isTop = variant === 'top'
    // Top slides horizontally, sidebar vertically
    const targetPos = isTop ? target.offsetLeft : target.offsetTop
    const targetSize = isTop ? target.offsetWidth : target.offsetHeight

    /* Snap into place without animation on first appearance or reduced motion.
     *
     * First appearance must snap: the backdrop has not been measured yet; springing from 0
     * would show a block flying in from the top-left, which is jarring.
     *
     * But "backdrop is currently hidden" does not mean first appearance -- when switching back from Settings
     * (in .side-foot) to a main nav item, the backdrop is hidden but has been ready before. In that case
     * it should animate over, so the user sees it slide from the previous position.
     *
     * Read the ref rather than a closure state: the effect deps do not include it (doing so would loop),
     * the state version would always read false from the first render. */
    const instant = !thumbReadyRef.current || prefersReducedMotion()

    const write = (pos: number, size: number) => {
      thumb.style.transform = isTop
        ? `translateX(${pos.toFixed(2)}px)`
        : `translateY(${pos.toFixed(2)}px)`
      // Restoring from the hidden state (selected item not in this container), raise opacity back here
      thumb.style.opacity = '1'
      /* Size is also written directly to the DOM, not via state.
       *
       * The cost of state: setState triggers a re-render, and on re-render
       * React reapplies attributes from JSX -- even when JSX has no width,
       * a component rerun can complicate the effect's write ordering.
       * The backdrop is purely decorative and need not join React's render loop. */
      if (isTop) thumb.style.width = `${size.toFixed(2)}px`
      else thumb.style.height = `${size.toFixed(2)}px`
    }

    if (instant) {
      write(targetPos, targetSize)
      // Show on the next frame, ensuring size is written in, avoiding a flash of narrow/short
      requestAnimationFrame(() => {
        thumbReadyRef.current = true
      })
      return
    }

    /* When restoring from the hidden state (selected item in .side-foot), opacity must be raised first --
       otherwise the entire slide is transparent and looks like nothing moved. */
    thumb.style.opacity = '1'

    /* Position and size are both left to CSS transitions (see .nav-thumb / .seg-thumb).
     *
     * This only writes target values into the DOM; the browser does interpolation. Compared
     * with the previous frame-by-frame spring, two benefits:
     *   1. Does not occupy the main thread -- a spring reads DOM, integrates, and writes back every frame,
     *      which feels noticeably janky when clicking several nav items in a row;
     *   2. No overshoot. A spring with damping 0.84 slightly crosses and bounces back,
     *      which looks like a "jitter" on short moves.
     *
     * Duration and curve are defined in CSS (--nav-thumb-t / --nav-thumb-ease),
     * keeping the same rhythm as other UI transitions. */
    write(targetPos, targetSize)
    return
    // thumbReady is intentionally not in deps: it only decides "snap on first appearance", not rerun on selection change
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [variant, active, settingsCategory])

  /* On window resize, align the backdrop directly without animation.
   *
   * Resize is not "user switched selection"; animating along looks laggy.
   * Both forms must be handled: top tab widths reflow with window resize,
   * sidebar height changes with font-size steps. */
  useLayoutEffect(() => {
    const nav = navRef.current
    const thumb = thumbRef.current
    if (!nav || !thumb) return

    const isTop = variant === 'top'

    /* Top tabs center by the width "excluding the settings category": when the category text grows longer,
       the left edge of the row stays put and only expands right, instead of pushing the whole row left. */
    const pinSeg = () => {
      if (!isTop) return
      const row = nav.querySelector<HTMLElement>('.nav-row[data-view="settings"]')
      const cat = row?.querySelector<HTMLElement>('.nav-row__cat')
      if (!row || !cat) {
        nav.style.transform = ''
        return
      }
      const rowStyle = window.getComputedStyle(row)
      const catStyle = window.getComputedStyle(cat)
      const gap = Number.parseFloat(rowStyle.columnGap || rowStyle.gap || '0') || 0
      const ml = Number.parseFloat(catStyle.marginLeft) || 0
      const mr = Number.parseFloat(catStyle.marginRight) || 0
      const navW = nav.getBoundingClientRect().width
      const catW = cat.getBoundingClientRect().width
      const base = navW - catW - ml - mr - gap * 2
      if (base > 0) {
        nav.style.transform = `translate(${(-base / 2).toFixed(2)}px, -50%)`
      } else {
        nav.style.transform = ''
      }
    }

    const sync = () => {
      pinSeg()
      const target = nav.querySelector<HTMLElement>('.nav-row.on')
      if (!target) return
      if (isTop) {
        thumb.style.transform = `translateX(${target.offsetLeft}px)`
        thumb.style.width = `${target.offsetWidth}px`
      } else {
        thumb.style.transform = `translateY(${target.offsetTop}px)`
        thumb.style.height = `${target.offsetHeight}px`
      }
    }

    sync()
    const ro = new ResizeObserver(sync)
    ro.observe(nav)
    return () => ro.disconnect()
  }, [variant])

  /* During the width transition caused by settings category text switching, let the backdrop follow each
     frame's width directly instead of adding another CSS transition, otherwise the backdrop lags visibly. */
  useLayoutEffect(() => {
    if (variant !== 'top') return
    const nav = navRef.current
    if (!nav) return
    nav.dataset.catAnim = ''
    const timer = window.setTimeout(() => {
      delete nav.dataset.catAnim
    }, 260)
    return () => {
      window.clearTimeout(timer)
      delete nav.dataset.catAnim
    }
  }, [settingsCategory, variant])

  // Settings popover menu in top form:
  // once the sidebar is collapsed, category children have nowhere to go, so drop them down from the Settings tab.
  //
  // Mounted on body via portal instead of staying inside .seg:
  //   1. .seg has a transform (translate for centering), which becomes the containing block for position: fixed,
  //      so the popover could only position relative to the tab and could not escape;
  //   2. .app-main has overflow: hidden and the title bar is only 46px tall,
  //      anything extending downward from the title bar would be clipped entirely.
  // Mounted on body, neither restriction exists and the popover can freely overlay the content area.
  const topMenuOpen = variant === 'top' && active === 'settings' && settingsOpen && !!settingsLabels
  const [menuBox, setMenuBox] = useState<{ top: number; left: number; width: number } | null>(null)

  // Popover enter / exit. On close, play the exit animation before unmounting,
  // keeping the same rhythm as .side-sub in the sidebar.
  // 130 matches seg-menu-out duration in CSS.
  const menuPresence = usePresence(topMenuOpen, 130)
  /* During exit topMenuOpen is already false, but the popover is still on screen --
     position must keep the last measured value, otherwise menuBox clears and the popover jumps to the top-left. */
  const menuVisible = menuPresence.mounted && !!menuBox

  useLayoutEffect(() => {
    if (!topMenuOpen) return
    const row = navRef.current?.querySelector<HTMLElement>('.nav-row[data-view="settings"]')
    if (!row) return

    // The popover keeps a fixed width equal to the widest category label and
    // centers on the middle of the current Settings tab, so switching
    // categories never resizes it while its center follows the tab.
    const place = () => {
      const b = row.getBoundingClientRect()
      const cat = row.querySelector<HTMLElement>('.nav-row__cat')
      const catText = row.querySelector<HTMLElement>('.nav-row__cat-text')
      let baseWidth = b.width
      let maxWidth = b.width
      if (cat && catText && settingsLabels) {
        const catRectWidth = cat.getBoundingClientRect().width
        baseWidth = Math.max(0, b.width - catRectWidth)
        const previous = catText.textContent
        let maxTextWidth = catText.getBoundingClientRect().width
        for (const label of Object.values(settingsLabels)) {
          catText.textContent = `· ${label}`
          maxTextWidth = Math.max(maxTextWidth, catText.getBoundingClientRect().width)
        }
        catText.textContent = previous
        maxWidth = Math.max(b.width, baseWidth + maxTextWidth)
      }
      const width = Math.ceil(maxWidth)
      const centerX = b.left + b.width / 2
      const maxLeft = Math.max(8, window.innerWidth - width - 8)
      const left = Math.max(8, Math.min(Math.round(centerX - width / 2), maxLeft))
      setMenuBox({ top: Math.round(b.bottom + 6), left, width })
    }
    place()
    const ro = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(place)
    ro?.observe(row)
    window.addEventListener('resize', place)
    return () => {
      ro?.disconnect()
      window.removeEventListener('resize', place)
    }
  }, [topMenuOpen, nav, settingsLabels])

  // Click outside or press Esc to close. Clicks on the nav tab itself are handled by NavRow's onToggleExpanded,
  // otherwise pointerdown would close first and click would reopen, making the menu flash and open again.
  useEffect(() => {
    if (!topMenuOpen || !onToggleSettings) return
    const onDown = (e: PointerEvent) => {
      const t = e.target as Node
      if (menuRef.current?.contains(t)) return
      if (navRef.current?.contains(t)) return
      onToggleSettings()
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onToggleSettings()
    }
    document.addEventListener('pointerdown', onDown, true)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('pointerdown', onDown, true)
      document.removeEventListener('keydown', onKey)
    }
  }, [topMenuOpen, onToggleSettings])

  return (
    <nav
      ref={navRef}
      className={variant === 'side' ? 'nav' : 'seg'}
      aria-label={label}
      data-variant={variant}
    >
      {/* Selected backdrop. Present in both forms, but on different axes:
          top slides horizontally, sidebar slides vertically.

          Position, size, and opacity are all written imperatively by the effect below.
          **Do not** write opacity / transform in JSX: inline style on every React
          re-render overwrites the direct DOM assignment and resets the backdrop to 0. */}
      <i
        ref={thumbRef}
        className={variant === 'top' ? 'seg-thumb' : 'nav-thumb'}
        aria-hidden="true"
      />
      {/* Main navigation items. In sidebar form "Settings" is at the end, rendered by Sidebar's .side-foot;
          top tab form is a single inline row, so it must be included here too. */}
      {[...navItemsList, ...(variant === 'top' ? [settings] : [])].map((item) =>
        item.id === 'settings' && variant === 'top' ? (
          <NavRow
            key={item.id}
            item={item}
            active={active}
            onSelect={onSelect}
            expandable
            expanded={settingsOpen}
            onToggleExpanded={onToggleSettings}
            categoryLabel={
              variant === 'top' && settingsCategory && settingsLabels
                ? settingsLabels[settingsCategory]
                : undefined
            }
          />
        ) : (
          <NavRow key={item.id} item={item} active={active} onSelect={onSelect} />
        ),
      )}

      {/* Category popover: same metaphor as "children grow out of the parent" in the sidebar,
          just reversed -- the top tab expands downward.
          Render only after measurement, otherwise the first frame flashes at the viewport's top-left. */}
      {menuVisible &&
        settingsLabels &&
        createPortal(
          <div
            ref={menuRef}
            className="seg-menu"
            data-state={menuPresence.state}
            role="menu"
            aria-label={nav.settings}
            style={{
              top: `${menuBox!.top}px`,
              left: `${menuBox!.left}px`,
              width: `${menuBox!.width}px`,
            }}
          >
            {SETTINGS_ORDER.map((id) => {
              const Icon = SETTINGS_ICON[id]
              const on = settingsCategory === id
              return (
                <button
                  key={id}
                  type="button"
                  role="menuitemradio"
                  aria-checked={on}
                  className={`seg-menu__row${on ? ' on' : ''}`}
                  onClick={() => {
                  onSelectSettingsCategory?.(id)
                  // Close the menu after selecting: the popover overlays content, and leaving it would cover the page just switched to.
                  // It does not close in the sidebar because the sub-items are persistently shown there and cover nothing.
                  onToggleSettings?.()
                }}
                >
                  <Icon className="nav-ic" size={16} strokeWidth={1.6} aria-hidden="true" />
                  <span>{settingsLabels[id]}</span>
                </button>
              )
            })}
          </div>,
          document.body,
        )}
    </nav>
  )
}

/** Single navigation button, shared by both forms. */
export function NavRow({
  item,
  active,
  onSelect,
  expandable,
  expanded,
  onToggleExpanded,
  categoryLabel,
}: {
  item: NavItem
  active: SectionId
  onSelect: (id: SectionId) => void
  /** This row has expandable sub-items (currently only Settings). */
  expandable?: boolean
  /** Whether sub-items are currently expanded. */
  expanded?: boolean
  /**
   * Called when clicking an expanded parent again, to collapse sub-items.
   * If omitted, falls back to normal behavior (click only selects, never collapses).
   */
  onToggleExpanded?: () => void
  /** When the top tab is selected, append the current settings category on the right (e.g. "·About"). */
  categoryLabel?: string
}) {
  const on = active === item.id
  const Icon = item.icon
  const catTextRef = useRef<HTMLSpanElement>(null)
  const [catWidth, setCatWidth] = useState(0)
  const showCat = on && Boolean(categoryLabel)
  const widthLabel = categoryLabel ?? ''

  /* Measure the category label's actual width from the DOM: write the outer width in pixels so CSS
     can transition width. */
  useLayoutEffect(() => {
    const el = catTextRef.current
    if (!el) return
    const measure = () => {
      const previous = el.textContent
      el.textContent = widthLabel ? `· ${widthLabel}` : ''
      const next = Math.ceil(el.getBoundingClientRect().width)
      el.textContent = previous
      setCatWidth(next)
    }
    measure()
    const ro = new ResizeObserver(measure)
    ro.observe(el)
    return () => ro.disconnect()
  }, [categoryLabel, widthLabel])

  return (
    <button
      type="button"
      className={`nav-row${on ? ' on' : ''}${expandable ? ' nav-row--exp' : ''}`}
      data-view={item.id}
      aria-current={on ? 'page' : undefined}
      aria-expanded={expandable ? expanded : undefined}
      /* No title: both forms (sidebar / top tabs) have their text in the DOM,
         so popping a system tooltip with the same content on hover is just noise. When the window narrows it is
         truncated with an ellipsis, but the full text remains in the DOM and screen readers read that --
         no title or aria-label fallback needed. */
      onClick={() => {
        // Clicking an already expanded parent collapses it, rather than "re-selecting".
        // The criterion is expanded, not on: after switching category on is still true,
        // and clicking the parent then should keep it expanded.
        if (expandable && expanded && onToggleExpanded) {
          onToggleExpanded()
          return
        }
        onSelect(item.id)
      }}
    >
      {/* Size is controlled by CSS .nav-ic.
          Do not use absoluteStrokeWidth: it scales stroke width by viewBox ratio
          (24/18 × 1.6 = 2.13), thicker than the original 1.6.
          iconClass is for per-item tweaks, e.g. Crew's flip. */}
      <Icon
        className={`nav-ic${item.iconClass ? ` ${item.iconClass}` : ''}`}
        size={18}
        strokeWidth={1.6}
        aria-hidden="true"
      />
      <span>{item.label}</span>
      {expandable ? (
        <span
          className="nav-row__cat"
          data-open={showCat ? '' : undefined}
          aria-hidden={!showCat || undefined}
          style={{ width: showCat ? `${catWidth}px` : '0px' }}
        >
          <span ref={catTextRef} className="nav-row__cat-text">
            {categoryLabel ? `· ${categoryLabel}` : ''}
          </span>
        </span>
      ) : null}
      {/* Expand indicator: points down when collapsed (grows upward when opened), up when expanded.
          Visual hint only; clicking is handled by the whole row. */}
      {expandable && (
        <ChevronDown className="nav-chev" size={14} strokeWidth={1.8} aria-hidden="true" />
      )}
    </button>
  )
}
