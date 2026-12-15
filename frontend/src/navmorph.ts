/**
 * 布局形变动画，移植自 yetone/magpie 的 navMorph。
 *
 * 侧边栏收起时，导航项从左侧的纵向列表飞进顶部的横向标签条。
 * 这不是「淡出一个、淡入另一个」，而是每个导航项作为一个独立元素
 * 从旧位置补间到新位置 —— 靠浏览器原生的 View Transitions API 实现：
 *
 *   1. 给每个导航项一个 view-transition-name
 *   2. 用 document.startViewTransition(change) 包住 DOM 变更
 *   3. 浏览器截图前后两帧，自动把同名元素从旧位置补间到新位置
 *
 * 为什么不用 CSS transition：导航项在两个布局里的父容器不同
 * （.side-scroll 和 .titlebar__lead），DOM 层级一变，CSS transition
 * 无从下手。View Transitions 是唯一能让元素「跨容器飞行」的原生手段。
 *
 * 参数取自 Magpie：
 *   --morph-t: .32s
 *   --morph-ease: cubic-bezier(.77, 0, .175, 1)   // Mac 侧边栏的 ease-in-ease-out
 */

/** 动画时长，与 CSS 的 --morph-t 一致。 */
const MORPH_MS = 320

/** 超过这个时间就强制结束，避免某些环境下动画卡死。 */
const MORPH_MAX = 1500

/**
 * 在 View Transition 中执行一次布局变更。
 *
 * change 必须是同步的 DOM 变更（React 的 setState 不是同步的，
 * 所以调用方要用 flushSync）。
 *
 * 不支持 View Transitions、或用户要求减少动效时，直接执行变更，
 * 不做动画 —— 功能不受影响。
 */
export function navMorph(change: () => void): void {
  // 不支持：直接变更
  if (typeof document.startViewTransition !== 'function') {
    change()
    return
  }

  // 减少动效：直接变更
  if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) {
    change()
    return
  }

  const root = document.documentElement
  // CSS 靠这个类决定给哪些元素命名 view-transition-name
  root.classList.add('nav-morph')

  let vt: ViewTransition
  try {
    vt = document.startViewTransition(change)
  } catch {
    // 上一次过渡还没结束就发起新的，会抛错。降级为直接变更。
    root.classList.remove('nav-morph')
    change()
    return
  }

  // 兜底：超时强制结束，防止动画卡住把界面留在中间态
  const stuck = window.setTimeout(() => {
    try {
      vt.skipTransition()
    } catch {
      // 已经结束，忽略
    }
  }, MORPH_MAX)

  vt.finished.finally(() => {
    clearTimeout(stuck)
    root.classList.remove('nav-morph')
  })
}

export { MORPH_MS }
