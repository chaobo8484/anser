/**
 * Motion preference.
 *
 * This file used to be spring.ts, implementing a spring integrator to drive
 * the position and size of the navigation selection backdrop. Later the backdrop switched to a CSS
 * transition and the spring code was removed — it had two real problems:
 *
 *   1. Every frame read the DOM, integrated, and wrote styles back, occupying the main thread.
 *      Clicking several nav items in a row felt janky.
 *   2. A damping of 0.84 overshot and bounced back. On short moves that rebound looked like
 *      a twitch rather than springiness.
 *
 * Now only one decision remains: whether to skip animation. It is unrelated to springs — it is a
 * system-level accessibility preference (users with vestibular disorders can be made unwell by
 * motion), so keeping it in this file and renaming it motion.ts is more fitting.
 */

/** Whether the system requests reduced motion. When enabled, jump straight to the end without tweening. */
export function prefersReducedMotion(): boolean {
  return window.matchMedia('(prefers-reduced-motion: reduce)').matches
}
