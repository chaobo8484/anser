/**
 * 弹簧动画，移植自 yetone/magpie 的 navTopStep。
 *
 * Magpie 用 SwiftUI 的术语描述弹簧：response 是周期（秒），
 * damping 是阻尼比。换算成刚度 k 和阻尼 c：
 *
 *   k = (2π / response)²
 *   c = 4π · damping / response
 *
 * 每帧把时间切成 4 小步积分，帧率高低都稳定。
 * 与 CSS transition 的关键区别：弹簧带速度和惯性，
 * 中途反向时会保留动量，而不是从头重来。
 */

export interface SpringConfig {
  /** 周期，秒。越小越快 */
  response: number
  /** 阻尼比。1 为临界阻尼，小于 1 会过冲 */
  damping: number
}

/** Magpie 的 NAV_SPRING：0.42 秒周期、0.84 阻尼，略带过冲。 */
export const NAV_SPRING: SpringConfig = { response: 0.42, damping: 0.84 }

interface SpringState {
  value: number
  velocity: number
}

/**
 * 驱动一个弹簧值从当前位置到目标。
 * 返回取消函数，组件卸载或目标变化时调用。
 */
export function springTo(
  from: number,
  to: number,
  config: SpringConfig,
  onFrame: (value: number) => void,
  /** 静止判定阈值；速度小于此值且距离小于 0.25 视为到位 */
  onRest?: () => void,
): () => void {
  const k = (2 * Math.PI / config.response) ** 2
  const c = (4 * Math.PI * config.damping) / config.response

  const state: SpringState = { value: from, velocity: 0 }
  let raf = 0
  let last = performance.now()
  let cancelled = false

  const step = (now: number) => {
    if (cancelled) return

    // 单帧最长按 1/30 秒算，避免后台标签页回来时一步跳过头
    const dt = Math.min(1 / 30, Math.max(0, (now - last) / 1000))
    last = now

    // 4 个小步，每步 dt/4，任意帧率下积分都稳定
    const d = dt / 4
    for (let i = 0; i < 4; i++) {
      state.velocity += (k * (to - state.value) - c * state.velocity) * d
      state.value += state.velocity * d
    }

    onFrame(state.value)

    const still =
      Math.abs(to - state.value) < 0.25 && Math.abs(state.velocity) < 4
    if (still) {
      onFrame(to)
      onRest?.()
      return
    }
    raf = requestAnimationFrame(step)
  }

  raf = requestAnimationFrame(step)

  return () => {
    cancelled = true
    cancelAnimationFrame(raf)
  }
}

/** 系统是否要求减少动效。开启时直接跳到终点。 */
export function prefersReducedMotion(): boolean {
  return window.matchMedia('(prefers-reduced-motion: reduce)').matches
}
