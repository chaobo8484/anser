/**
 * Remember the caret and scroll position of the textarea being edited before the window
 * loses focus, restore them when focus returns (for example via Alt+Tab), and refresh the
 * IME context once.
 *
 * After a window switch, WebView2 / Chromium may reset textarea selection/scroll and leave
 * the Chinese IME candidate window parked at its old screen position (or the top-left
 * corner). The DOM can still look focused, so on focus return we blur + focus once to force
 * Chromium to reattach the IME context, then restore the caret and scroll position.
 */

type SavedInput = {
  el: HTMLInputElement | HTMLTextAreaElement
  start: number
  end: number
  direction: "forward" | "backward" | "none" | null
  scrollTop: number
  scrollLeft: number
}

const TEXT_INPUT_TYPES = new Set([
  "",
  "text",
  "search",
  "url",
  "tel",
  "password",
  "email",
  "number",
])

function isTextControl(
  el: Element | null,
): el is HTMLInputElement | HTMLTextAreaElement {
  if (!el) return false
  if (el instanceof HTMLTextAreaElement) return true
  if (el instanceof HTMLInputElement) return TEXT_INPUT_TYPES.has(el.type)
  return false
}

export function installInputFocusMemory(): () => void {
  let saved: SavedInput | null = null

  const remember = () => {
    const el = document.activeElement
    if (!isTextControl(el)) {
      saved = null
      return
    }
    try {
      const valueLen = el.value.length
      const start = el.selectionStart ?? valueLen
      const end = el.selectionEnd ?? start
      saved = {
        el,
        start,
        end,
        direction: el.selectionDirection,
        scrollTop: el.scrollTop,
        scrollLeft: el.scrollLeft,
      }
    } catch {
      saved = null
    }
  }

  const restoreSelection = (el: HTMLInputElement | HTMLTextAreaElement) => {
    const s = saved
    if (!s) return
    try {
      if (typeof el.setSelectionRange === "function") {
        el.setSelectionRange(s.start, s.end, s.direction ?? undefined)
      }
    } catch {
      // Some input types do not support selection; ignore those errors.
    }
    el.scrollTop = s.scrollTop
    el.scrollLeft = s.scrollLeft
  }

  const restore = (refocus: boolean) => {
    const s = saved
    if (!s || !s.el.isConnected) return
    const el = s.el
    const active = document.activeElement
    if (active !== el) {
      // Only reattach focus when it fell back to body (the browser did not restore it);
      // if the user already focused another control, do not steal focus.
      if (active && active !== document.body) return
      if (refocus) el.focus({ preventScroll: true })
      restoreSelection(el)
      return
    }
    if (refocus) {
      // DOM focus looks intact, but WebView2's IME context may not have re-anchored after
      // a window switch. Blur and refocus to refresh the IME context.
      el.blur()
      el.focus({ preventScroll: true })
    }
    restoreSelection(el)
  }

  const onBlur = () => remember()
  const onFocus = () => {
    restore(true)
    requestAnimationFrame(() => restore(false))
  }

  window.addEventListener("blur", onBlur)
  window.addEventListener("focus", onFocus)
  return () => {
    window.removeEventListener("blur", onBlur)
    window.removeEventListener("focus", onFocus)
  }
}
