import { useEffect, useRef } from 'react'

/**
 * Sidebar "torch" highlight.
 *
 * When the pointer moves over the sidebar, row text lights up based on distance to the pointer:
 * text directly under the pointer is brightest, the rest of the same row lights up one step,
 * and other rows keep their original color.
 * Glow radius is 36px and follows the pointer with slight lag (interpolates 0.22 per frame).
 *
 * Implementation notes:
 *   - Only modifies CSS variables (--si brightness, --lx pointer x position); does not touch DOM structure
 *   - Text uses background-clip: text + radial-gradient for "local illumination"
 *   - Icons are computed separately: brightness takes the text's value at the icon center (--iw)
 *   - No lighting on touch, and with reduced motion it snaps directly with no interpolation
 *
 * Corresponding CSS lives in the .navlamp block of style.css.
 */

/** Glow radius, matching the 36px radial-gradient in CSS. */
const REACH = 36

/** Pointer-to-point distance as a fraction of the radius, converted to brightness 0-1. */
function heat(distance: number): number {
  const d = distance / REACH
  // Three gradient segments: full brightness within 12%, drops to 45% at 45%, 0 at the edge
  if (d <= 0.12) return 1
  if (d <= 0.45) return 1 - ((d - 0.12) / 0.33) * 0.55
  return Math.max(0, 0.45 * (1 - (d - 0.45) / 0.55))
}

interface LitRow {
  /** Text node of the row; brightness is written here */
  word: HTMLElement
  /** Icon node of the row; brightness computed separately */
  icon: SVGElement | null
  /** Current brightness 0-1 */
  value: number
}

export function useNavLamp(
  containerRef: React.RefObject<HTMLElement | null>,
  enabled: boolean,
): void {
  // Per-row brightness state. A Map instead of state so we do not trigger React re-renders every frame
  const litRef = useRef(new Map<HTMLElement, LitRow>())
  const pointerRef = useRef({ at: null as HTMLElement | null, x: 0, targetX: 0 })
  const rafRef = useRef(0)

  useEffect(() => {
    const container = containerRef.current
    if (!container || !enabled) return

    // CSS .navlamp scope, attached to html
    document.documentElement.classList.add('navlamp')

    const reduced = window.matchMedia('(prefers-reduced-motion: reduce)').matches
    const lit = litRef.current
    const pointer = pointerRef.current

    // Walk up from the event target to the nearest lightable row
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

      // Interpolation: snap directly with reduced motion, otherwise move 22% per frame
      const nextX = reduced ? targetX : x + (targetX - x) * 0.22
      pointer.x = nextX
      let busy = Math.abs(targetX - nextX) > 0.3

      for (const [word, entry] of lit) {
        const isActive = word === at
        const to = isActive ? 1 : 0
        const now = reduced
          ? to
          : entry.value + (to - entry.value) * (to > entry.value ? 0.22 : 0.1)

        // Fully off and removed: clear variables and stop tracking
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
        // --lx is the pointer's horizontal position within the text, the center of the radial gradient
        word.style.setProperty('--lx', `${(nextX - word.getBoundingClientRect().left).toFixed(1)}px`)

        if (entry.icon) {
          const box = entry.icon.getBoundingClientRect()
          const centre = box.left + box.width / 2
          entry.icon.classList.add('lit')
          entry.icon.style.setProperty('--si', now.toFixed(3))
          // Icon brightness takes "the brightness text should have at that point", so icons brighten and dim as the pointer slides across the text
          entry.icon.style.setProperty('--iw', heat(Math.abs(nextX - centre)).toFixed(3))
        }
      }

      if (busy) rafRef.current = requestAnimationFrame(frame)
    }

    const kick = () => {
      if (!rafRef.current) rafRef.current = requestAnimationFrame(frame)
    }

    const onPointerMove = (e: PointerEvent) => {
      // No lighting on touch: fingers have no "hover"
      if (e.pointerType === 'touch') return
      const hit = rowOf(e.target)
      const word = hit?.word ?? null

      if (word && !pointer.at) pointer.x = e.clientX
      pointer.targetX = e.clientX

      if (word !== pointer.at) {
        pointer.at = word
        if (word) {
          // Register this row the first time the pointer enters it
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
      // Clean up all remaining lit classes and variables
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
