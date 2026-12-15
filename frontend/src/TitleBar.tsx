import { useEffect, useState } from 'react'
import { Window } from '@wailsio/runtime'
import { PanelLeftOpen } from 'lucide-react'
import BrandMark from './BrandMark'
import NavList, { type SectionId } from './NavList'
import type { SettingsCategory } from './settings-nav'
import type { UiCopy } from './ui-copy'

/**
 * 无边框窗口的标题栏。
 *
 * 窗口设为 Frameless 后，系统标题栏（图标 + 文字 + 最小化/最大化/关闭）
 * 整体消失。这里画：
 *   左：展开侧边栏的按钮 + 品牌（侧边栏收起时）
 *   中：主导航的横向标签（侧边栏收起时）
 *   右：最小化 / 最大化 / 关闭
 *
 * 侧边栏展开时，导航在侧边栏里，标题栏左侧留空作为拖动区。
 * 这与 Magpie 的做法一致：同一份导航在侧边栏和标题栏之间搬移。
 *
 * 按钮字形取自 Windows 自带的图标字体，与系统原生标题栏按钮一致：
 *   Segoe Fluent Icons（Windows 11）/ Segoe MDL2 Assets（Windows 10）。
 *
 * 拖动依赖 CSS 的 app-region: drag，需要 Go 侧开启
 * WebviewWindowOptions.WindowsWindow.NonClientRegionSupport。
 */

/** Windows 标题栏按钮的私有区码位，两套字体通用。 */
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
  /** 界面文案，随语言切换 */
  copy: UiCopy
  /** 设置分类。侧边栏收起时，分类从顶部的「设置」标签弹出。 */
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

  // 最大化状态要跟随窗口变化，否则按钮字形会和实际状态不符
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
      {/* 侧边栏收起时才在标题栏左侧显示：品牌 + 展开按钮 + 横向标签。
          按钮放在品牌右侧，与侧边栏里的顺序一致，
          这样切换时按钮位置不会跳。
          展开时这里留空，整块是拖动区。 */}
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
