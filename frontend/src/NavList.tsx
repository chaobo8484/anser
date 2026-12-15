import { useEffect, useLayoutEffect, useRef, useState, type ComponentType } from 'react'
import { createPortal } from 'react-dom'
import { ChevronDown, GitFork, ListTodo, MessageSquare, Settings, type LucideProps } from 'lucide-react'
import { SETTINGS_ICON, SETTINGS_ORDER, type SettingsCategory } from './settings-nav'
import { NAV_SPRING, prefersReducedMotion, springTo } from './spring'
import { useNavLamp } from './navlamp'
import { usePresence } from './use-presence'

/**
 * 主导航，两种形态共用一份实现（参照 yetone/magpie 的 #nav）：
 *
 *   variant="side"  侧边栏里的纵向列表：34px 行，无分组标题
 *   variant="top"   标题栏里的横向标签：28px 胶囊，选中项由一块滑动的底衬标记
 *
 * 「设置」在侧边栏里固定到底部（由 Sidebar 的 .side-foot 渲染），
 * 在顶部标签里仍平铺在末尾，保持单行。
 *
 * 图标用 lucide-react。尺寸与线宽通过 CSS（.nav-ic）统一控制，
 * 组件本身只负责画路径，不写死 width/height。
 */

export type SectionId = 'crew' | 'chat' | 'tasks' | 'settings'

export interface NavItem {
  id: SectionId
  label: string
  icon: ComponentType<LucideProps>
  /** 附加到图标上的类名，用于按项微调（如翻转、旋转） */
  iconClass?: string
}

/** 导航项的结构。文案在渲染时按当前语言填入，见 navItems()。 */
const NAV_DEFS: { id: SectionId; icon: ComponentType<LucideProps>; iconClass?: string }[] = [
  // Crew 用倒转的 git-fork：原图标是上方两个圆汇入下方一个圆，
  // 翻转后变成上方一个圆分成下方两个，更贴近「一个主代理派生出多个子代理」。
  { id: 'crew', icon: GitFork, iconClass: 'nav-ic--flip-y' },
  { id: 'chat', icon: MessageSquare },
  { id: 'tasks', icon: ListTodo },
]

const SETTINGS_DEF = { id: 'settings' as const, icon: Settings }

/**
 * 按语言生成导航项。
 * 标签来自 ui-copy.ts，切换语言时整份列表重新生成，
 * 顶部标签的底衬会因文字宽度变化重新测量，位置自动跟上。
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
  /** 导航项名称，键与 SectionId 对应 */
  nav: Record<SectionId, string>
  /** 主导航的无障碍名称 */
  label: string
  /**
   * 以下三项只在 variant="top" 时使用。
   *
   * 侧边栏收起后，「设置」的分类子项原本无处可去 —— 它们在 .side-foot 里，
   * 而整个侧边栏此时是卸载状态。顶部形态下改成从「设置」标签向下弹出的浮层，
   * 与侧边栏里「子项从父项长出来」是同一个隐喻，只是方向从向上变成向下。
   */
  settingsCategory?: SettingsCategory
  onSelectSettingsCategory?: (id: SettingsCategory) => void
  settingsOpen?: boolean
  onToggleSettings?: () => void
  /** 设置分类的文案，与 Sidebar 用的是同一份 */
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
  /* 底衬的位置、尺寸、透明度全部由 effect 命令式写入 DOM。
   *
   * thumbReady 用 ref 而不是 state：它只影响「首次是否直接到位」这个
   * 判断，不参与渲染。用 state 会引入两个问题 ——
   *   1. 闭包陷阱：effect 的依赖里没有它（写了会无限循环），
   *      于是 effect 内读到的永远是首次渲染时的值；
   *   2. 多余的渲染：setState 会让组件重跑，打断正在进行的弹簧。
   *
   * 用 ref 则每次读到的都是最新值，且不触发渲染。 */
  const thumbReadyRef = useRef(false)

  // 指针高亮只在侧边栏形态启用
  useNavLamp(navRef, variant === 'side')

  /* 选中底衬：用弹簧把一块底衬送到当前选中项的位置。
   *
   * 两种形态共用这段逻辑，只是走的轴不同：
   *
   *   顶部标签（.seg）  横向滑动，量 offsetLeft / offsetWidth
   *   侧边栏（.nav）    纵向滑动，量 offsetTop / offsetHeight
   *
   * 位置靠测量得出，所以窗口缩放、标签文字变化、字号档位切换都能跟上。
   *
   * 用弹簧而不是 CSS transition：中途反向时弹簧会保留动量，
   * 而 transition 会从头重来。连续点几个不同项时差别很明显。 */
  useEffect(() => {
    const nav = navRef.current
    const thumb = thumbRef.current
    if (!nav || !thumb) return

    const target = nav.querySelector<HTMLElement>('.nav-row.on')
    if (!target) {
      /* 当前选中项不在这个容器里。
       *
       * 侧边栏形态下会发生：选中「设置」时，那一行由 .side-foot 渲染，
       * 不在 .nav 内。这时底衬应该**隐藏**，但不能把 thumbReady 重置成
       * false —— 重置的后果是：用户从「设置」切回任一主导航项时，
       * 底衬被当成「首次出现」，直接跳到目标位置，没有滑动动画。
       *
       * 所以这里只把透明度降到 0，保留 ready 状态。 */
      thumb.style.opacity = '0'
      return
    }

    const isTop = variant === 'top'
    // 顶部走横向，侧边栏走纵向
    const targetPos = isTop ? target.offsetLeft : target.offsetTop
    const targetSize = isTop ? target.offsetWidth : target.offsetHeight

    /* 首次出现、减少动效时直接到位，不做动画。
     *
     * 首次必须直接到位：那时底衬还没量过，从 0 弹过去会看到一个
     * 从左上角飞过来的块，很突兀。
     *
     * 但「底衬当前是隐藏的」不等于首次 —— 从「设置」（在 .side-foot
     * 里）切回主导航项时，底衬是 hidden 但已经 ready 过。那种情况
     * 应该动画过去，让用户看到它是从上一处滑来的。
     *
     * 读 ref 而不是闭包里的 state：effect 依赖里没有它（写了会循环），
     * state 版本读到的永远是首次渲染的 false。 */
    const instant = !thumbReadyRef.current || prefersReducedMotion()

    const write = (pos: number, size: number) => {
      thumb.style.transform = isTop
        ? `translateX(${pos.toFixed(2)}px)`
        : `translateY(${pos.toFixed(2)}px)`
      // 从「选中项不在本容器」的隐藏态恢复时，这里把透明度提回来
      thumb.style.opacity = '1'
      /* 尺寸也直接写 DOM，不走 state。
       *
       * 走 state 的代价是：setState 触发重渲染，而重渲染时
       * React 会重新应用 JSX 里的属性 —— 即使 JSX 里没写 width，
       * 也可能因为组件重跑而让 effect 的写入时序变复杂。
       * 底衬是纯装饰，不需要参与 React 的渲染循环。 */
      if (isTop) thumb.style.width = `${size.toFixed(2)}px`
      else thumb.style.height = `${size.toFixed(2)}px`
    }

    if (instant) {
      write(targetPos, targetSize)
      // 下一帧再显示，确保尺寸已经写进去，不会闪一下窄/矮的
      requestAnimationFrame(() => {
        thumbReadyRef.current = true
      })
      return
    }

    /* 从隐藏态（选中项在 .side-foot 里）恢复时，起点是当前位置，
       但透明度必须先提上来 —— 否则整段滑动都是透明的，看起来像没动。 */
    thumb.style.opacity = '1'

    // 从当前位置出发，弹簧送到目标
    const currentPos = isTop ? readTranslateX(thumb) : readTranslateY(thumb)
    const currentSize = isTop ? thumb.offsetWidth || targetSize : thumb.offsetHeight || targetSize

    const cancelPos = springTo(currentPos, targetPos, NAV_SPRING, (v) => {
      thumb.style.transform = isTop
        ? `translateX(${v.toFixed(2)}px)`
        : `translateY(${v.toFixed(2)}px)`
    })
    const cancelSize = springTo(currentSize, targetSize, NAV_SPRING, (v) => {
      if (isTop) thumb.style.width = `${v.toFixed(2)}px`
      else thumb.style.height = `${v.toFixed(2)}px`
    })

    return () => {
      cancelPos()
      cancelSize()
    }
    // thumbReady 故意不进依赖：它只决定「首次直接到位」，选中变化时不重跑
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [variant, active])

  /* 窗口尺寸变化时把底衬直接对齐，不做动画。
   *
   * 尺寸变化不是「用户切换了选中项」，跟着弹一下只会显得卡。
   * 两种形态都要处理：顶部标签的宽度会随窗口缩放重排，
   * 侧边栏的高度会随字号档位变化。 */
  useEffect(() => {
    const nav = navRef.current
    const thumb = thumbRef.current
    if (!nav || !thumb) return

    const isTop = variant === 'top'
    const ro = new ResizeObserver(() => {
      const target = nav.querySelector<HTMLElement>('.nav-row.on')
      if (!target) return
      if (isTop) {
        thumb.style.transform = `translateX(${target.offsetLeft}px)`
        thumb.style.width = `${target.offsetWidth}px`
      } else {
        thumb.style.transform = `translateY(${target.offsetTop}px)`
        thumb.style.height = `${target.offsetHeight}px`
      }
    })
    ro.observe(nav)
    return () => ro.disconnect()
  }, [variant])

  // 顶部形态下「设置」的弹出菜单：
  // 侧边栏收起后分类子项无处可去，改为从「设置」标签向下弹出。
  //
  // 用 portal 挂到 body 上，而不是留在 .seg 里：
  //   1. .seg 有 transform（居中用的 translate），它会成为 position: fixed 的包含块，
  //      浮层就只能相对标签定位，飞不出去；
  //   2. .app-main 有 overflow: hidden，标题栏只有 46px 高，
  //      任何从标题栏向下延伸的东西都会被整块裁掉。
  // 挂到 body 上，这两层限制都不存在，浮层可以自由地盖在内容区之上。
  const topMenuOpen = variant === 'top' && active === 'settings' && settingsOpen && !!settingsLabels
  const [menuBox, setMenuBox] = useState<{ top: number; right: number } | null>(null)

  // 浮层的进场 / 退场。收起时先播完退场动画再卸载，
  // 与侧边栏里的 .side-sub 保持同一套节奏。
  // 130 与 CSS 里 seg-menu-out 的时长一致。
  const menuPresence = usePresence(topMenuOpen, 130)
  /* 退场期间 topMenuOpen 已经是 false，但浮层还在屏幕上 ——
     位置必须沿用上一帧量到的值，否则 menuBox 被清空，浮层会跳到左上角。 */
  const menuVisible = menuPresence.mounted && !!menuBox

  useLayoutEffect(() => {
    if (!topMenuOpen) return
    const row = navRef.current?.querySelector<HTMLElement>('.nav-row[data-view="settings"]')
    if (!row) return

    // 右边缘与「设置」标签对齐，下边缘贴着标题栏往下 6px。
    // 用视口坐标（fixed），窗口缩放时重算。
    const place = () => {
      const b = row.getBoundingClientRect()
      setMenuBox({
        top: Math.round(b.bottom + 6),
        right: Math.round(window.innerWidth - b.right),
      })
    }
    place()
    window.addEventListener('resize', place)
    return () => window.removeEventListener('resize', place)
  }, [topMenuOpen, nav])

  // 点外部或按 Esc 收起。点导航标签本身交给 NavRow 的 onToggleExpanded 处理，
  // 否则 pointerdown 先收起、click 又展开，菜单会闪一下又打开。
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
      {/* 选中底衬。两种形态都有，但走的轴不同：
          顶部是横向滑动，侧边栏是纵向滑动。

          位置、尺寸、透明度全部由下面那段 effect 命令式写入。
          JSX 里**不写** opacity / transform：内联 style 每次 React
          重渲染都会覆盖 DOM 上的直接赋值，那样底衬会被打回 0。 */}
      <i
        ref={thumbRef}
        className={variant === 'top' ? 'seg-thumb' : 'nav-thumb'}
        aria-hidden="true"
      />
      {/* 主导航项。侧边栏形态下「设置」在末尾，由 Sidebar 的 .side-foot 渲染；
          顶部标签形态是单行平铺，所以这里也要带上它。 */}
      {[...navItemsList, ...(variant === 'top' ? [settings] : [])].map((item) =>
        item.id === 'settings' && variant === 'top' ? (
          <NavRow
            key={item.id}
            item={item}
            active={active}
            onSelect={onSelect}
            variant="top"
            expandable
            expanded={settingsOpen}
            onToggleExpanded={onToggleSettings}
          />
        ) : (
          <NavRow key={item.id} item={item} active={active} onSelect={onSelect} variant={variant} />
        ),
      )}

      {/* 分类浮层：与侧边栏里「子项从父项长出来」是同一个隐喻，
          只是方向反过来 —— 顶部标签向下展开。
          位置要等测量出来才渲染，否则第一帧会闪在视口左上角。 */}
      {menuVisible &&
        settingsLabels &&
        createPortal(
          <div
            ref={menuRef}
            className="seg-menu"
            data-state={menuPresence.state}
            role="menu"
            aria-label={nav.settings}
            style={{ top: `${menuBox!.top}px`, right: `${menuBox!.right}px` }}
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
                  // 菜单选完就收起：浮层盖在内容上，留着会挡住刚切换过去的那一页。
                  // 侧边栏里不收起，因为那边子项常驻、不遮挡任何东西。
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

/** 单个导航按钮，两种形态共用。 */
export function NavRow({
  item,
  active,
  onSelect,
  variant = 'side',
  expandable,
  expanded,
  onToggleExpanded,
}: {
  item: NavItem
  active: SectionId
  onSelect: (id: SectionId) => void
  /** 渲染形态。决定是否挂 title：侧边栏里不挂，顶部标签里挂。 */
  variant?: 'side' | 'top'
  /** 该行有可展开的子项（目前只有「设置」）。 */
  expandable?: boolean
  /** 子项当前是否展开。 */
  expanded?: boolean
  /**
   * 再次点击已展开的父项时调用，用来收起子项。
   * 不传就退回普通行为（点击只会选中，不会收起）。
   */
  onToggleExpanded?: () => void
}) {
  const on = active === item.id
  const Icon = item.icon
  return (
    <button
      type="button"
      className={`nav-row${on ? ' on' : ''}${expandable ? ' nav-row--exp' : ''}`}
      data-view={item.id}
      aria-current={on ? 'page' : undefined}
      aria-expanded={expandable ? expanded : undefined}
      /* 侧边栏里不挂 title：导航项的文字始终完整可见，悬停再弹一个
         内容相同的系统气泡只是噪音。窗口拉窄时文字会被省略号截断，
         但完整文字仍在 DOM 里，读屏软件读到的就是它 —— 不需要 aria-label 兜底。
         顶部标签形态（收起态）保留 title：那里标签更窄、截断的概率高得多，
         悬停补全信息是有用的。 */
      title={variant === 'top' ? item.label : undefined}
      onClick={() => {
        // 已展开时再点一次是「收起」，不是「重新选中」。
        // 判断依据是 expanded 而不是 on：分类切换后 on 仍为 true，
        // 那时点父项应该保持展开。
        if (expandable && expanded && onToggleExpanded) {
          onToggleExpanded()
          return
        }
        onSelect(item.id)
      }}
    >
      {/* 尺寸由 CSS 的 .nav-ic 控制。
          不用 absoluteStrokeWidth：它会按 viewBox 比例放大线宽
          （24/18 × 1.6 = 2.13），比原来的 1.6 粗。
          iconClass 用于按项微调，比如 Crew 的翻转。 */}
      <Icon
        className={`nav-ic${item.iconClass ? ` ${item.iconClass}` : ''}`}
        size={18}
        strokeWidth={1.6}
        aria-hidden="true"
      />
      <span>{item.label}</span>
      {/* 展开指示：收起时朝下（点开向上生长），展开时朝上。
          只是视觉提示，点击由整行承担。 */}
      {expandable && (
        <ChevronDown className="nav-chev" size={14} strokeWidth={1.8} aria-hidden="true" />
      )}
    </button>
  )
}

/** 读取元素当前的 translateX，用于弹簧的起始位置。 */
function readTranslateX(el: HTMLElement): number {
  const t = getComputedStyle(el).transform
  if (!t || t === 'none') return el.offsetLeft
  // matrix(a, b, c, d, tx, ty)
  const m = t.match(/matrix\(([^)]+)\)/)
  if (!m) return el.offsetLeft
  const parts = m[1].split(',').map((s) => parseFloat(s.trim()))
  return parts.length >= 6 ? parts[4] : el.offsetLeft
}

/** 读取元素当前的 translateY，用于纵向弹簧的起始位置（侧边栏形态）。 */
function readTranslateY(el: HTMLElement): number {
  const t = getComputedStyle(el).transform
  if (!t || t === 'none') return el.offsetTop
  const m = t.match(/matrix\(([^)]+)\)/)
  if (!m) return el.offsetTop
  const parts = m[1].split(',').map((s) => parseFloat(s.trim()))
  return parts.length >= 6 ? parts[5] : el.offsetTop
}
