import { useEffect, useRef, useState } from 'react'
import { PanelLeftClose } from 'lucide-react'
import BrandMark from './BrandMark'
import NavList, { NavRow, navItems, type SectionId } from './NavList'
import { SETTINGS_ICON, SETTINGS_ORDER, type SettingsCategory } from './settings-nav'
import type { UiCopy } from './ui-copy'
import { usePresence } from './use-presence'

/**
 * 侧边栏外壳，参照 yetone/magpie 的 .sidebar。
 *
 * 结构与 Magpie 一致：
 *   .side-top      标题栏左端（可拖动窗口）
 *   .side-scroll   分组 + 页面按钮（NavList variant="side"）
 *   .side-foot     底部的网关状态
 *   .side-edge     右边缘，可拖动改宽度
 *
 * 侧边栏收起时，导航由 TitleBar 以 variant="top" 渲染成横向标签，
 * 与 Magpie 把同一个 #nav 在侧边栏和标题栏之间搬移的做法一致。
 *
 * 关键数值取自 Magpie 的 app.css：
 *   - 宽度 212px（窄窗口 184px），可拖到 168–320px
 *   - 行高 30px、圆角 7px、间距 1px、内边距 0 8px
 *   - 分组标题 11px、字距 .04em
 */

const WIDTH_KEY = 'anser.sidebar.width'
const COLLAPSE_KEY = 'anser.sidebar.collapsed'
// 改名前的键（wg = Wild Goose）。只用于迁移，读到就搬到新键再删掉。
const LEGACY_WIDTH_KEY = 'wg.sidebar.width'
const LEGACY_COLLAPSE_KEY = 'wg.sidebar.collapsed'
const MIN_WIDTH = 180
const MAX_WIDTH = 340
const DEFAULT_WIDTH = 224

/**
 * 把改名前的存储值搬到新键。
 * 不迁移的话，用户已经调好的侧边栏宽度和展开状态会凭空丢失。
 * 只在首次读到新键为空时执行，之后就是一次普通读取。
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
    // 存储不可用时忽略，不影响功能
  }
}

migrateLegacyKeys()

interface SidebarProps {
  active: SectionId
  onSelect: (id: SectionId) => void
  collapsed: boolean
  onToggleCollapse: () => void
  /** 界面文案，随语言切换 */
  copy: UiCopy
  /** 当前选中的设置分类。仅当 active === 'settings' 时有意义。 */
  settingsCategory: SettingsCategory
  onSelectSettingsCategory: (id: SettingsCategory) => void
  /** 设置子项是否展开。与 active 分开，才能支持「再点一次收起」。 */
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

  // 设置分类的展开 / 收起。收起时要等退场动画播完再卸载，
  // 否则「展开有过渡、收起瞬间消失」，两边的节奏对不上。
  // 160 与 CSS 里 side-sub-out 的时长一致。
  const settingsSub = usePresence(settingsOpen, 160)

  // 宽度持久化：拖动结束后写一次，避免每帧都碰 localStorage
  useEffect(() => {
    if (dragging) return
    try {
      localStorage.setItem(WIDTH_KEY, String(width))
    } catch {
      // 存储不可用时忽略
    }
  }, [width, dragging])

  // 右边缘拖动改宽度，与 Magpie 的 sideDrag 一致：
  // 拖动期间给 body 加类，把光标固定成 col-resize 并禁掉选中
  useEffect(() => {
    if (!dragging) return
    document.body.classList.add('side-drag')
    const onMove = (e: PointerEvent) => {
      setWidth(clamp(e.clientX))
    }
    const onUp = () => setDragging(false)
    window.addEventListener('pointermove', onMove)
    window.addEventListener('pointerup', onUp)
    return () => {
      document.body.classList.remove('side-drag')
      window.removeEventListener('pointermove', onMove)
      window.removeEventListener('pointerup', onUp)
    }
  }, [dragging])

  // 滚动区上下溢出时淡出边缘，避免被裁的行看起来像压在分隔线上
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

  // 折叠时宽度收到 0，把整个面板让给内容区。
  // 宽度乘 --ui-scale：字号放大后侧边栏也要跟着变宽，
  // 否则「Wild Goose」这类长文本会被省略号截断。
  // 用 calc 而不是在 JS 里算具体像素，是为了让 CSS 变量一处生效。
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
          /* 侧边栏里不挂 title：图标按钮的语义已经由 aria-label 说明，
             悬停再弹一个系统气泡会盖住相邻内容，而且它指向的「收起侧边栏」
             动作在点击后立刻就能看到结果，不需要预告。 */
          aria-label={copy.collapseSidebar}
          onClick={onToggleCollapse}
        >
          <PanelLeftClose size={17} strokeWidth={1.6} aria-hidden="true" />
        </button>
      </div>

      <div className="side-scroll" ref={scrollRef}>
        {/* 收起时卸载导航：View Transition 的 view-transition-name
            在文档内必须唯一，而收起后 TitleBar 里会渲染同名的一份。 */}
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
        {/* 设置固定在底部。它同时是一个可展开的父项：
            展开后在它上方列出各分类，与 Magpie 一致。
            列表放在按钮之前，视觉上就从底部往上长，不会把设置项自己推走。 */}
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

/** 折叠状态持久化，重启应用后保持上次的选择。 */
export function useSidebarCollapsed(): [boolean, () => void] {
  const [collapsed, setCollapsed] = useState(() => {
    try {
      return localStorage.getItem(COLLAPSE_KEY) === '1'
    } catch {
      return false
    }
  })

  useEffect(() => {
    try {
      localStorage.setItem(COLLAPSE_KEY, collapsed ? '1' : '0')
    } catch {
      // 隐私模式或存储不可用时忽略，不影响功能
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
