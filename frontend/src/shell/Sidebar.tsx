import { useEffect, useRef, useState } from 'react'
import { PanelLeftClose } from 'lucide-react'
import BrandMark from './BrandMark'
import NavList, { NavRow, navItems, type SectionId } from './NavList'
import { SETTINGS_ICON, SETTINGS_ORDER, type SettingsCategory } from '../settings/settings-nav'
import type { UiCopy } from '../shared/ui-copy'
import { usePresence } from '../shared/use-presence'

/**
 * Sidebar shell.
 *
 * Structure:
 *   .side-top      left end of title bar (window drag region)
 *   .side-scroll   groups + page buttons (NavList variant="side")
 *   .side-foot     gateway status at the bottom
 *   .side-edge     right edge, drag to resize width
 *
 * When the sidebar is collapsed, navigation is rendered by TitleBar as horizontal tabs with variant="top",
 * moving the same navigation between sidebar and title bar.
 *
 * Key values:
 *   - width 212px (184px in narrow windows), draggable 168–320px
 *   - row height 30px, radius 7px, gap 1px, padding 0 8px
 *   - group title 11px, letter-spacing .04em
 */

const WIDTH_KEY = 'anser.sidebar.width'
const COLLAPSE_KEY = 'anser.sidebar.collapsed'
// Key before the rename (wg = Wild Goose). Used only for migration: if read, move it to the new key then delete.
const LEGACY_WIDTH_KEY = 'wg.sidebar.width'
const LEGACY_COLLAPSE_KEY = 'wg.sidebar.collapsed'
const MIN_WIDTH = 180
const MAX_WIDTH = 340
const DEFAULT_WIDTH = 224

/**
 * Move storage values from before the rename to the new keys.
 * Without migration, the user's adjusted sidebar width and expanded state would be lost.
 * Runs only when the new key is empty on first read; afterwards it is a normal read.
 */
function migrateLegacyKeys() {
  try {
    for (const [oldKey, newKey] of [
      [LEGACY_WIDTH_KEY, WIDTH_KEY],
      [LEGACY_COLLAPSE_KEY, COLLAPSE_KEY],
    ]) {
      const old = localStorage.getItem(oldKey)
      if (old !== null) {
        if (localStorage.getItem(newKey) === null) localStorage.setItem(newKey, old)
        localStorage.removeItem(oldKey)
      }
    }
  } catch {
    // Ignore when storage is unavailable; does not affect functionality
  }
}

migrateLegacyKeys()

interface SidebarProps {
  active: SectionId
  onSelect: (id: SectionId) => void
  collapsed: boolean
  onToggleCollapse: () => void
  /** UI copy, switches with language */
  copy: UiCopy
  /** Currently selected settings category. Meaningful only when active === 'settings'. */
  settingsCategory: SettingsCategory
  onSelectSettingsCategory: (id: SettingsCategory) => void
  /** Whether settings sub-items are expanded. Separate from active so clicking again to collapse works. */
  settingsOpen: boolean
  onToggleSettings: () => void
}

export default function Sidebar({
  active,
  onSelect,
  collapsed,
  onToggleCollapse,
  copy,
  settingsCategory,
  onSelectSettingsCategory,
  settingsOpen,
  onToggleSettings,
}: SidebarProps) {
  const [width, setWidth] = useState(readWidth)
  const [dragging, setDragging] = useState(false)
  const scrollRef = useRef<HTMLDivElement>(null)
  const { settings } = navItems(copy.nav)

  // Settings category expand / collapse. On collapse, wait for the exit animation to finish before unmounting,
  // otherwise "expand has a transition, collapse disappears instantly" and the timing does not match.
  // 160 matches side-sub-out duration in CSS.
  const settingsSub = usePresence(settingsOpen, 160)

  // Width persistence: write once after drag ends, avoiding touching localStorage every frame
  useEffect(() => {
    if (dragging) return
    try {
      localStorage.setItem(WIDTH_KEY, String(width))
    } catch {
      // Ignore when storage is unavailable
    }
  }, [width, dragging])

  // Drag the right edge to resize width:
  // add a class to body during drag to lock cursor to col-resize and disable selection.
  // Pointer moves are coalesced to one state update per animation frame.
  useEffect(() => {
    if (!dragging) return
    document.body.classList.add('side-drag')
    let frame = 0
    let nextWidth = width
    const flush = () => {
      frame = 0
      setWidth(nextWidth)
    }
    const onMove = (e: PointerEvent) => {
      nextWidth = clamp(e.clientX)
      if (!frame) frame = window.requestAnimationFrame(flush)
    }
    const onUp = () => {
      if (frame) {
        window.cancelAnimationFrame(frame)
        frame = 0
      }
      setWidth(nextWidth)
      setDragging(false)
    }
    window.addEventListener('pointermove', onMove)
    window.addEventListener('pointerup', onUp)
    window.addEventListener('pointercancel', onUp)
    return () => {
      document.body.classList.remove('side-drag')
      if (frame) window.cancelAnimationFrame(frame)
      window.removeEventListener('pointermove', onMove)
      window.removeEventListener('pointerup', onUp)
      window.removeEventListener('pointercancel', onUp)
    }
  }, [dragging])

  // Fade edges when the scroll area overflows vertically, so clipped rows do not look pressed onto the divider
  useEffect(() => {
    const el = scrollRef.current
    if (!el) return
    const sync = () => {
      const more = el.scrollHeight - el.clientHeight > 1
      el.classList.toggle('more-above', more && el.scrollTop > 1)
      el.classList.toggle('more-below', more && el.scrollTop + el.clientHeight < el.scrollHeight - 1)
    }
    sync()
    el.addEventListener('scroll', sync, { passive: true })
    const ro = new ResizeObserver(sync)
    ro.observe(el)
    return () => {
      el.removeEventListener('scroll', sync)
      ro.disconnect()
    }
  }, [])

  // When collapsed, width shrinks to 0, giving the whole panel to the content area.
  // Width is multiplied by --ui-scale: when font size grows, the sidebar must widen too,
  // otherwise long text like "Wild Goose" gets truncated with an ellipsis.
  // Use calc instead of computing pixels in JS so the CSS variable takes effect in one place.
  const style = collapsed ? undefined : { width: `calc(${width}px * var(--ui-scale))` }

  return (
    <aside className={`sidebar${collapsed ? ' sidebar--collapsed' : ''}`} style={style}>
      <div className="side-top">
        <span className="side-brand">
          <span className="side-logo" aria-hidden="true">
            <BrandMark />
          </span>
          <span className="side-name">Anser</span>
        </span>
        <button
          type="button"
          className="side-toggle"
          /* No title in the sidebar: the icon button's meaning is already given by aria-label,
             and a system tooltip on hover would cover adjacent content; the "collapse sidebar"
             action it points to has an immediately visible result on click, no preview needed. */
          aria-label={copy.collapseSidebar}
          onClick={onToggleCollapse}
        >
          <PanelLeftClose size={17} strokeWidth={1.6} aria-hidden="true" />
        </button>
      </div>

      <div className="side-scroll" ref={scrollRef}>
        {/* Unmount navigation when collapsed: View Transition's view-transition-name
            must be unique within the document, and TitleBar renders another copy with the same name when collapsed. */}
        {!collapsed && (
          <NavList
            variant="side"
            active={active}
            onSelect={onSelect}
            nav={copy.nav}
            label={copy.mainNav}
          />
        )}
      </div>

      <div className="side-foot">
        {/* Settings is fixed at the bottom. It is also an expandable parent:
            when expanded, categories are listed above it.
            The list comes before the button, so visually it grows upward from the bottom without pushing the settings item itself away. */}
        {!collapsed && (
          <>
            {settingsSub.mounted && (
              <div className="side-sub" data-state={settingsSub.state}>
                <div className="side-sub-inner" role="group" aria-label={copy.nav.settings}>
                  {SETTINGS_ORDER.map((id) => {
                    const Icon = SETTINGS_ICON[id]
                    const on = settingsCategory === id
                    return (
                      <button
                        key={id}
                        type="button"
                        className={`side-sub-row${on ? ' on' : ''}`}
                        aria-current={on ? 'true' : undefined}
                        onClick={() => onSelectSettingsCategory(id)}
                      >
                        <Icon className="nav-ic" size={16} strokeWidth={1.6} aria-hidden="true" />
                        <span>{copy.settings.categories[id]}</span>
                      </button>
                    )
                  })}
                </div>
              </div>
            )}
            <NavRow
              item={settings}
              active={active}
              onSelect={onSelect}
              expandable
              expanded={settingsOpen}
              onToggleExpanded={onToggleSettings}
            />
          </>
        )}
      </div>

      <div
        className="side-edge"
        role="separator"
        aria-orientation="vertical"
        aria-label={copy.resizeSidebar}
        tabIndex={-1}
        onPointerDown={(e) => {
          e.preventDefault()
          setDragging(true)
        }}
      />
    </aside>
  )
}

/** Persist collapsed state, keeping the last choice after restart. */
export function useSidebarCollapsed(): [boolean, () => void] {
  const [collapsed, setCollapsed] = useState(() => {
    try {
      const stored = localStorage.getItem(COLLAPSE_KEY)
      // Default to the compact top-tab layout (.seg) on first launch.
      return stored === null ? true : stored === '1'
    } catch {
      return true
    }
  })

  useEffect(() => {
    try {
      localStorage.setItem(COLLAPSE_KEY, collapsed ? '1' : '0')
    } catch {
      // Ignore in private mode or when storage is unavailable; does not affect functionality
    }
  }, [collapsed])

  return [collapsed, () => setCollapsed((v) => !v)]
}

function readWidth(): number {
  try {
    return clamp(Number(localStorage.getItem(WIDTH_KEY)) || DEFAULT_WIDTH)
  } catch {
    return DEFAULT_WIDTH
  }
}

function clamp(v: number): number {
  return Math.min(MAX_WIDTH, Math.max(MIN_WIDTH, v))
}
