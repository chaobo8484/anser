import { useEffect, useRef, useState } from 'react'

/** 系统是否要求减少动效。开启时不保留退场帧，元素立刻卸载。 */
function reducedMotion(): boolean {
  return window.matchMedia('(prefers-reduced-motion: reduce)').matches
}

/**
 * 让一个「开 / 关」元素在关闭时继续挂载，直到退场动画播完。
 *
 * 为什么需要它：CSS 只能给「存在」的元素播动画。React 里 `open && <div>` 这种写法
 * 在 open 变 false 的同一帧就把元素卸载了，退场动画根本没有机会开始 ——
 * 结果就是展开有动画、收起瞬间消失，两边的节奏对不上。
 *
 * 用法：
 *
 *   const presence = usePresence(open, 180)
 *   return presence.mounted
 *     ? <div data-state={presence.state}>…</div>
 *     : null
 *
 * 元素上写 `data-state="open" | "closed"`，CSS 里据此选进入 / 退出动画：
 *
 *   [data-state='open']   { animation: in  180ms both }
 *   [data-state='closed'] { animation: out 140ms both }
 *
 * `duration` 必须不小于 CSS 里的退场动画时长 —— 这里不读计算样式，
 * 因为动画可能被 `prefers-reduced-motion` 关掉，那时读到的时长是 0，
 * 而那种情况下我们要的正是「立刻卸载」，所以直接判定系统偏好。
 */
export function usePresence(
  open: boolean,
  duration = 160,
): { mounted: boolean; state: 'open' | 'closed' } {
  const [mounted, setMounted] = useState(open)
  /** 首次渲染就是关的：不要播退场动画，否则页面一加载就会闪一下 */
  const everOpened = useRef(open)

  useEffect(() => {
    if (open) {
      everOpened.current = true
      setMounted(true)
      return
    }
    /* 从未打开过：不需要退场 */
    if (!everOpened.current) {
      setMounted(false)
      return
    }
    const wait = reducedMotion() ? 0 : duration
    if (wait === 0) {
      setMounted(false)
      return
    }
    const t = window.setTimeout(() => setMounted(false), wait)
    return () => window.clearTimeout(t)
  }, [open, duration])

  return { mounted, state: open ? 'open' : 'closed' }
}
