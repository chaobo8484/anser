import { useEffect, useRef } from 'react'

/**
 * 侧边栏的「火炬」高亮，移植自 yetone/magpie 的 navlamp.js。
 *
 * 指针在侧边栏移动时，行文字按到指针的距离被点亮：
 * 指针正下方的字最亮，同行的其余部分亮一档，其他行保持原色。
 * 光晕半径 36px，跟随指针带一点延迟（每帧插值 0.22）。
 *
 * 实现要点：
 *   - 只改 CSS 变量（--si 亮度、--lx 指针横向位置），不碰 DOM 结构
 *   - 文字用 background-clip: text + 径向渐变实现「局部点亮」
 *   - 图标单独计算：亮度取文字在图标中心处的值（--iw）
 *   - 触屏不点亮，减少动效时直接定位不插值
 *
 * 对应 CSS 在 style.css 的 .navlamp 区块。
 */

/** 光晕半径，与 CSS 的 radial-gradient 36px 一致。 */
const REACH = 36

/** 指针到某点的距离占半径的比例，换算成亮度 0–1。 */
function heat(distance: number): number {
  const d = distance / REACH
  // 渐变的三段：12% 内全亮，45% 处降到 45%，边缘为 0
  if (d <= 0.12) return 1
  if (d <= 0.45) return 1 - ((d - 0.12) / 0.33) * 0.55
  return Math.max(0, 0.45 * (1 - (d - 0.45) / 0.55))
}

interface LitRow {
  /** 行的文字节点，亮度写在这里 */
  word: HTMLElement
  /** 行的图标节点，单独算亮度 */
  icon: SVGElement | null
  /** 当前亮度 0–1 */
  value: number
}

export function useNavLamp(
  containerRef: React.RefObject<HTMLElement | null>,
  enabled: boolean,
): void {
  // 每行的亮度状态。用 Map 而不是 state，避免每帧触发 React 重渲染
  const litRef = useRef(new Map<HTMLElement, LitRow>())
  const pointerRef = useRef({ at: null as HTMLElement | null, x: 0, targetX: 0 })
  const rafRef = useRef(0)

  useEffect(() => {
    const container = containerRef.current
    if (!container || !enabled) return

    // CSS 的 .navlamp 作用域，与 Magpie 一样挂在 html 上
    document.documentElement.classList.add('navlamp')

    const reduced = window.matchMedia('(prefers-reduced-motion: reduce)').matches
    const lit = litRef.current
    const pointer = pointerRef.current

    // 从事件目标往上找最近的可点亮行
    const rowOf = (target: EventTarget | null): { row: HTMLElement; word: HTMLElement } | null => {
      if (!(target instanceof Element)) return null
      const row = target.closest<HTMLElement>('.nav-row')
      if (!row || !container.contains(row)) return null
      const word = row.querySelector<HTMLElement>(':scope > span')
      if (!word) return null
      return { row, word }
    }

    const frame = () => {
      rafRef.current = 0
      const { at, x, targetX } = pointer

      // 插值：减少动效时直接到位，否则每帧走 22%
      const nextX = reduced ? targetX : x + (targetX - x) * 0.22
      pointer.x = nextX
      let busy = Math.abs(targetX - nextX) > 0.3

      for (const [word, entry] of lit) {
        const isActive = word === at
        const to = isActive ? 1 : 0
        const now = reduced
          ? to
          : entry.value + (to - entry.value) * (to > entry.value ? 0.22 : 0.1)

        // 完全熄灭且已移除：清掉变量，不再占用
        if (!to && (now < 0.01 || !word.isConnected)) {
          lit.delete(word)
          for (const el of [word, entry.icon]) {
            if (!el) continue
            el.classList.remove('lit')
            el.style.removeProperty('--si')
            el.style.removeProperty('--lx')
            el.style.removeProperty('--iw')
          }
          continue
        }

        if (Math.abs(to - now) > 0.002) busy = true
        entry.value = now

        word.classList.add('lit')
        word.style.setProperty('--si', now.toFixed(3))
        // --lx 是指针在文字内的横向位置，径向渐变的圆心
        word.style.setProperty('--lx', `${(nextX - word.getBoundingClientRect().left).toFixed(1)}px`)

        if (entry.icon) {
          const box = entry.icon.getBoundingClientRect()
          const centre = box.left + box.width / 2
          entry.icon.classList.add('lit')
          entry.icon.style.setProperty('--si', now.toFixed(3))
          // 图标亮度取「文字在该点处应有的亮度」，所以指针滑过文字时图标会跟着明暗
          entry.icon.style.setProperty('--iw', heat(Math.abs(nextX - centre)).toFixed(3))
        }
      }

      if (busy) rafRef.current = requestAnimationFrame(frame)
    }

    const kick = () => {
      if (!rafRef.current) rafRef.current = requestAnimationFrame(frame)
    }

    const onPointerMove = (e: PointerEvent) => {
      // 触屏不点亮：手指没有「悬停」这回事
      if (e.pointerType === 'touch') return
      const hit = rowOf(e.target)
      const word = hit?.word ?? null

      if (word && !pointer.at) pointer.x = e.clientX
      pointer.targetX = e.clientX

      if (word !== pointer.at) {
        pointer.at = word
        if (word) {
          // 第一次进入时登记这一行
          if (!lit.has(word)) {
            const row = word.parentElement
            const icon = row?.querySelector<SVGElement>(':scope > svg') ?? null
            lit.set(word, { word, icon, value: 0 })
          }
        }
      }
      if (pointer.at || lit.size) kick()
    }

    const onLeave = () => {
      pointer.at = null
      kick()
    }

    container.addEventListener('pointermove', onPointerMove, { passive: true })
    container.addEventListener('pointerleave', onLeave)

    return () => {
      container.removeEventListener('pointermove', onPointerMove)
      container.removeEventListener('pointerleave', onLeave)
      cancelAnimationFrame(rafRef.current)
      rafRef.current = 0
      // 清理所有残留的 lit 类与变量
      for (const [word, entry] of lit) {
        for (const el of [word, entry.icon]) {
          if (!el) continue
          el.classList.remove('lit')
          el.style.removeProperty('--si')
          el.style.removeProperty('--lx')
          el.style.removeProperty('--iw')
        }
      }
      lit.clear()
      pointer.at = null
      document.documentElement.classList.remove('navlamp')
    }
  }, [containerRef, enabled])
}
