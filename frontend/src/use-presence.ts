import { useEffect, useRef, useState } from 'react'

/** Whether the system asks for reduced motion. When enabled, no exit frame is kept and elements unmount immediately. */
function reducedMotion(): boolean {
  return window.matchMedia('(prefers-reduced-motion: reduce)').matches
}

/**
 * Keeps an open/closed element mounted while it closes until the exit animation finishes.
 *
 * Why this is needed: CSS can only animate elements that exist. In React, `open && <div>`
 * unmounts the element in the same frame open becomes false, so the exit animation never
 * gets a chance to start — the result is an animated open but an instant close, and the
 * timing on the two sides does not match.
 *
 * Usage:
 *
 *   const presence = usePresence(open, 180)
 *   return presence.mounted
 *     ? <div data-state={presence.state}>…</div>
 *     : null
 *
 * Put `data-state="open" | "closed"` on the element and use it in CSS to pick the enter/exit animation:
 *
 *   [data-state='open']   { animation: in  180ms both }
 *   [data-state='closed'] { animation: out 140ms both }
 *
 * `duration` must be at least the CSS exit animation duration — computed styles are not read
 * here because animation may be disabled by `prefers-reduced-motion`, in which case the
 * duration reads as 0; we want immediate unmount in that case, so check the system preference directly.
 */
export function usePresence(
  open: boolean,
  duration = 160,
): { mounted: boolean; state: 'open' | 'closed' } {
  const [mounted, setMounted] = useState(open)
  /** First render starts closed: do not play the exit animation, or the page flashes on load */
  const everOpened = useRef(open)

  useEffect(() => {
    if (open) {
      everOpened.current = true
      setMounted(true)
      return
    }
    /* Never opened: no exit needed */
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
