import { useCallback, useEffect, useState } from 'react'
import { flushSync } from 'react-dom'
import { AppService } from '../bindings/anser'
import { useAppearance } from './settings/appearance'
import CanvasPage from './canvas/CanvasPage'
import { installInputFocusMemory } from './shared/input-focus-memory'
import { navMorph } from './shell/navmorph'
import type { SectionId } from './shell/NavList'
import Settings from './settings/Settings'
import type { SettingsCategory } from './settings/settings-nav'
import Sidebar, { useSidebarCollapsed } from './shell/Sidebar'
import TitleBar from './shell/TitleBar'
import { applyCanvasColor, CANVAS_COLOR_EVENT, readCanvasColor } from './canvas/canvas-settings'
import { uiCopyFor } from './shared/ui-copy'

export default function App() {
  const [section, setSection] = useState<SectionId>('canvas')
  // Keep Canvas mounted after its first visit: switching to Settings only hides it,
  // so web iframes, terminals, camera and selection survive without reloading.
  const [canvasMounted, setCanvasMounted] = useState(true)
  // Settings category state lives here: the sidebar renders category nav, Settings
  // renders content, and both must read the same value, so it's lifted to the common parent.
  const [settingsCategory, setSettingsCategory] = useState<SettingsCategory>('general')
  // Whether the settings sub-items are expanded. Must be separate from section:
  //   - clicking "Settings" = enter settings and expand
  //   - clicking again = only collapse sub-items, stay on the settings page
  // Using section === 'settings' directly would make the second click unable to collapse.
  const [settingsOpen, setSettingsOpen] = useState(false)
  const [collapsed, toggleCollapsedRaw] = useSidebarCollapsed()
  const appearance = useAppearance()
  const copy = uiCopyFor(appearance.locale)

  // Restore caret position and inner scroll position in text boxes after Alt+Tab away and back.
  useEffect(() => installInputFocusMemory(), [])

  // Apply the persisted canvas background color and keep it in sync with settings changes.
  useEffect(() => {
    applyCanvasColor(readCanvasColor())
    const sync = () => applyCanvasColor(readCanvasColor())
    window.addEventListener(CANVAS_COLOR_EVENT, sync)
    window.addEventListener('storage', sync)
    return () => {
      window.removeEventListener(CANVAS_COLOR_EVENT, sync)
      window.removeEventListener('storage', sync)
    }
  }, [])

  // On startup, pre-check for a new version per the "auto check updates" setting (the result is cached in backend and reused by the About page).
  useEffect(() => {
    let alive = true
    AppService.AutoCheckUpdate()
      .then((on) => {
        if (alive && on) void AppService.CheckUpdate().catch(() => {})
      })
      .catch(() => {})
    return () => {
      alive = false
    }
  }, [])

  // F12 opens the Wails app DevTools when Canvas is not the active section.
  // On the Canvas page CanvasPage handles F12 itself so a web node in
  // interactive mode can route it to that page's attached DevTools instead.
  useEffect(() => {
    if (section === 'canvas') return
    const onDevToolsKey = (e: KeyboardEvent) => {
      if (e.repeat) return
      if (e.key !== 'F12' && e.code !== 'F12') return
      e.preventDefault()
      void AppService.OpenAppDevTools().catch(() => {})
    }
    window.addEventListener('keydown', onDevToolsKey, true)
    return () => window.removeEventListener('keydown', onDevToolsKey, true)
  }, [section])

  // Wrap sidebar expand/collapse in View Transition:
  // nav items fly from the left vertical list into the top tab bar (or the reverse).
  // startViewTransition's callback must finish DOM changes synchronously, while React's
  // setState is async, so flushSync forces a synchronous commit.
  //
  // Settings category expansion state must adjust with both modes:
  //   collapsed – categories become a popover from the top tab and cover content, so close first.
  //              If left open, a panel would pop up out of nowhere when the collapse animation ends.
  //   expanded – categories return to the sidebar permanently, covering nothing.
  //             If currently on the settings page, expand directly, saving a click.
  // Uses collapsed before the change: true means this is an expand.
  const toggleCollapsed = useCallback(() => {
    navMorph(() => {
      flushSync(() => {
        toggleCollapsedRaw()
        setSettingsOpen(collapsed && section === 'settings')
      })
    })
  }, [collapsed, section, toggleCollapsedRaw])

  // Main nav clicks. Clicking "Settings" also expands its sub-items – the user clicked
  // settings and would otherwise not see the category list, needing an extra arrow click.
  // Clicking another page collapses sub-items, avoiding leftover expansion in the sidebar after leaving.
  const selectSection = useCallback((id: SectionId) => {
    setSection(id)
    setSettingsOpen(id === 'settings')
  }, [])

  useEffect(() => {
    if (section === 'canvas') setCanvasMounted(true)
  }, [section])

  // In a borderless window the system title bar is removed, so TitleBar must always render,
  // otherwise the window can neither be dragged nor closed.
  //
  // The sidebar takes the full window height starting from the very top; the title bar only
  // covers the right content area, and the sidebar's own .side-top provides the left drag region.
  return (
    <div className="window">
      <Sidebar
        active={section}
        onSelect={selectSection}
        collapsed={collapsed}
        onToggleCollapse={toggleCollapsed}
        copy={copy}
        settingsCategory={settingsCategory}
        onSelectSettingsCategory={setSettingsCategory}
        settingsOpen={settingsOpen}
        onToggleSettings={() => setSettingsOpen((v) => !v)}
      />
      <div className="app-main">
        <TitleBar
          active={section}
          onSelect={selectSection}
          collapsed={collapsed}
          onToggleCollapse={toggleCollapsed}
          copy={copy}
          settingsCategory={settingsCategory}
          onSelectSettingsCategory={setSettingsCategory}
          settingsOpen={settingsOpen}
          onToggleSettings={() => setSettingsOpen((v) => !v)}
        />
        <div className="content">
          {(canvasMounted || section === 'canvas') && (
            <div
              className="crew-shell crew-shell--canvas"
              style={{ display: section === 'canvas' ? undefined : 'none' }}
            >
              <CanvasPage locale={appearance.locale} active={section === 'canvas'} />
            </div>
          )}
          {section === 'settings' && (
            <div className="crew-shell">
              <Settings appearance={appearance} category={settingsCategory} />
            </div>
          )}
        </div>
      </div>
    </div>
  )
}
