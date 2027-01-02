import { useEffect, useState } from 'react'
import { Window } from '@wailsio/runtime'
import { PanelLeftOpen } from 'lucide-react'
import BrandMark from './BrandMark'
import NavList, { type SectionId } from './NavList'
import type { SettingsCategory } from '../settings/settings-nav'
import type { UiCopy } from '../shared/ui-copy'

/**
 * Title bar for the frameless window.
 *
 * With the window set to Frameless, the system title bar (icon + text + minimize/maximize/close)
 * disappears completely. This draws:
 *   Left: expand-sidebar button + brand (when the sidebar is collapsed)
 *   Center: horizontal tabs of the main navigation (when the sidebar is collapsed)
 *   Right: minimize / maximize / close
 *
 * When the sidebar is expanded, navigation lives in the sidebar and the left side of the title bar is left empty as a drag area.
 *
 * Button glyphs come from Windows' built-in icon fonts, matching native title bar buttons:
 *   Segoe Fluent Icons (Windows 11) / Segoe MDL2 Assets (Windows 10).
 *
 * Dragging relies on CSS app-region: drag, which requires enabling
 * WebviewWindowOptions.WindowsWindow.NonClientRegionSupport on the Go side.
 */

/** Private-use code points for Windows title bar buttons, shared by both fonts. */
const GLYPH = {
  minimise: '\uE921', // ChromeMinimize
  maximise: '\uE922', // ChromeMaximize
  restore: '\uE923', // ChromeRestore
  close: '\uE8BB', // ChromeClose
} as const

interface TitleBarProps {
  active: SectionId
  onSelect: (id: SectionId) => void
  collapsed: boolean
  onToggleCollapse: () => void
  /** UI copy, switches with language */
  copy: UiCopy
  /** Settings category. When the sidebar is collapsed, categories pop out from the top "Settings" tab. */
  settingsCategory: SettingsCategory
  onSelectSettingsCategory: (id: SettingsCategory) => void
  settingsOpen: boolean
  onToggleSettings: () => void
}

export default function TitleBar({
  active,
  onSelect,
  collapsed,
  onToggleCollapse,
  copy,
  settingsCategory,
  onSelectSettingsCategory,
  settingsOpen,
  onToggleSettings,
}: TitleBarProps) {
  const [maximised, setMaximised] = useState(false)

  // Maximized state must track window changes, otherwise the button glyph won't match the actual state
  useEffect(() => {
    const sync = () => {
      Window.IsMaximised().then(setMaximised).catch(() => {})
    }
    sync()
    const onResize = () => sync()
    window.addEventListener('resize', onResize)
    return () => window.removeEventListener('resize', onResize)
  }, [])

  return (
    <div className="titlebar">
      {/* Shown on the left of the title bar only when the sidebar is collapsed: brand + expand button + horizontal tabs.
          The button sits to the right of the brand, matching the order in the sidebar,
          so the button doesn't jump when toggling.
          When expanded this stays empty and the whole area is a drag region. */}
      {collapsed ? (
        <div className="titlebar__lead">
          <span className="titlebar__brand">
            <BrandMark />
            <span>Anser</span>
          </span>
          <button
            type="button"
            className="titlebar__toggle"
            aria-label={copy.expandSidebar}
            onClick={onToggleCollapse}
          >
            <PanelLeftOpen size={17} strokeWidth={1.6} aria-hidden="true" />
          </button>
          <NavList
            variant="top"
            active={active}
            onSelect={onSelect}
            nav={copy.nav}
            label={copy.mainNav}
            settingsCategory={settingsCategory}
            onSelectSettingsCategory={onSelectSettingsCategory}
            settingsOpen={settingsOpen}
            onToggleSettings={onToggleSettings}
            settingsLabels={copy.settings.categories}
          />
        </div>
      ) : (
        <div className="titlebar__drag" />
      )}

      <div className="titlebar__buttons">
        <button
          type="button"
          className="titlebar__btn"
          aria-label={copy.minimise}
          onClick={() => void Window.Minimise()}
        >
          <span className="titlebar__glyph" aria-hidden="true">
            {GLYPH.minimise}
          </span>
        </button>
        <button
          type="button"
          className="titlebar__btn"
          aria-label={maximised ? copy.restore : copy.maximise}
          onClick={() => void Window.ToggleMaximise()}
        >
          <span className="titlebar__glyph" aria-hidden="true">
            {maximised ? GLYPH.restore : GLYPH.maximise}
          </span>
        </button>
        <button
          type="button"
          className="titlebar__btn titlebar__btn--close"
          aria-label={copy.close}
          onClick={() => void Window.Close()}
        >
          <span className="titlebar__glyph" aria-hidden="true">
            {GLYPH.close}
          </span>
        </button>
      </div>
    </div>
  )
}
