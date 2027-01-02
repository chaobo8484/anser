/**
 * Layout morph animation.
 *
 * When the sidebar collapses, nav items fly from the vertical list on the left
 * into the horizontal tab strip at the top.
 * This is not "fade one out, fade another in": each nav item is an independent
 * element tweened from its old position to its new one — using the browser's
 * native View Transitions API:
 *
 *   1. Give each nav item a view-transition-name
 *   2. Wrap the DOM change in document.startViewTransition(change)
 *   3. The browser snapshots both frames and automatically tweens elements
 *      with the same name from old position to new position
 *
 * Why not CSS transition: nav items have different parent containers in the
 * two layouts (.side-scroll and .titlebar__lead); when the DOM hierarchy
 * changes, CSS transition cannot follow. View Transitions is the only native
 * way to let an element "fly across containers".
 *
 * Parameters:
 *   --morph-t: .32s
 *   --morph-ease: cubic-bezier(.77, 0, .175, 1)   // Mac sidebar ease-in-ease-out
 */

/** Animation duration, matching CSS --morph-t. */
const MORPH_MS = 320

/** Force-end after this time to avoid a stuck animation in some environments. */
const MORPH_MAX = 1500

/**
 * Run one layout change inside a View Transition.
 *
 * change must be a synchronous DOM change (React's setState is not synchronous,
 * so callers need flushSync).
 *
 * When View Transitions are unsupported or the user prefers reduced motion,
 * run the change directly without animation — functionality is unaffected.
 */
export function navMorph(change: () => void): void {
  // Unsupported: apply change directly
  if (typeof document.startViewTransition !== 'function') {
    change()
    return
  }

  // Reduced motion: apply change directly
  if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) {
    change()
    return
  }

  const root = document.documentElement
  // CSS uses this class to decide which elements get a view-transition-name
  root.classList.add('nav-morph')

  let vt: ViewTransition
  try {
    vt = document.startViewTransition(change)
  } catch {
    // Starting a new one before the previous transition ends throws; fall back
    // to applying the change directly.
    root.classList.remove('nav-morph')
    change()
    return
  }

  // Fallback: force-end on timeout so a stuck animation does not leave the UI
  // in an intermediate state
  const stuck = window.setTimeout(() => {
    try {
      vt.skipTransition()
    } catch {
      // Already finished; ignore
    }
  }, MORPH_MAX)

  vt.finished.finally(() => {
    clearTimeout(stuck)
    root.classList.remove('nav-morph')
  })
}

export { MORPH_MS }
