/** Canvas preferences shared between the Settings page and the canvas page. */

export const CANVAS_GRID_KEY = 'anser:canvas.grid'
export const CANVAS_GRID_EVENT = 'anser:canvas-grid-change'
export const CANVAS_GUIDES_KEY = 'anser:canvas.guides'
export const CANVAS_GUIDES_EVENT = 'anser:canvas-guides-change'
export const CANVAS_DBLCLICK_KEY = 'anser:canvas.dblclick-create'
export const CANVAS_DBLCLICK_EVENT = 'anser:canvas-dblclick-create-change'
export const CANVAS_INTERACT_HINT_KEY = 'anser:canvas.interact-hint'
export const CANVAS_INTERACT_HINT_EVENT = 'anser:canvas-interact-hint-change'
export const CANVAS_DISABLE_RADIUS_KEY = 'anser:canvas.disable-radius'
export const CANVAS_DISABLE_RADIUS_EVENT = 'anser:canvas-disable-radius-change'
export const CANVAS_TOOLS_POS_KEY = 'anser:canvas.tools-pos'
export const CANVAS_TOOLS_POS_EVENT = 'anser:canvas-tools-pos-change'
export const CANVAS_DELETE_HOLD_KEY = 'anser:canvas.delete-hold'
export const CANVAS_DELETE_HOLD_EVENT = 'anser:canvas-delete-hold-change'
export const CANVAS_COLOR_KEY = 'anser:canvas.bg-color'
export const CANVAS_COLOR_EVENT = 'anser:canvas-color-change'
export const CANVAS_RECENT_COLORS_KEY = 'anser:canvas.recent-colors'

/** Where the add-node toolbar docks: top, bottom, left or right edge of the viewport. */
export type CanvasToolsPos = 'top' | 'right' | 'bottom' | 'left'

const TOOLS_POSITIONS: readonly CanvasToolsPos[] = [
  'top',
  'right',
  'bottom',
  'left',
]

export function readCanvasGrid(): boolean {
  try {
    return localStorage.getItem(CANVAS_GRID_KEY) !== '0'
  } catch {
    return true
  }
}

export function writeCanvasGrid(on: boolean): void {
  try {
    localStorage.setItem(CANVAS_GRID_KEY, on ? '1' : '0')
  } catch {
    // Storage unavailable: still apply for the current session via the event.
  }
  window.dispatchEvent(new CustomEvent(CANVAS_GRID_EVENT, { detail: { on } }))
}

export function readCanvasGuides(): boolean {
  try {
    return localStorage.getItem(CANVAS_GUIDES_KEY) !== '0'
  } catch {
    return true
  }
}

export function writeCanvasGuides(on: boolean): void {
  try {
    localStorage.setItem(CANVAS_GUIDES_KEY, on ? '1' : '0')
  } catch {
    // Storage unavailable: still apply for the current session via the event.
  }
  window.dispatchEvent(new CustomEvent(CANVAS_GUIDES_EVENT, { detail: { on } }))
}

export function readCanvasDblclickCreate(): boolean {
  try {
    return localStorage.getItem(CANVAS_DBLCLICK_KEY) !== '0'
  } catch {
    return true
  }
}

export function writeCanvasDblclickCreate(on: boolean): void {
  try {
    localStorage.setItem(CANVAS_DBLCLICK_KEY, on ? '1' : '0')
  } catch {
    // Storage unavailable: still apply for the current session via the event.
  }
  window.dispatchEvent(new CustomEvent(CANVAS_DBLCLICK_EVENT, { detail: { on } }))
}

export function readCanvasInteractHint(): boolean {
  try {
    return localStorage.getItem(CANVAS_INTERACT_HINT_KEY) !== '0'
  } catch {
    return true
  }
}

export function writeCanvasInteractHint(on: boolean): void {
  try {
    localStorage.setItem(CANVAS_INTERACT_HINT_KEY, on ? '1' : '0')
  } catch {
    // Storage unavailable: still apply for the current session via the event.
  }
  window.dispatchEvent(new CustomEvent(CANVAS_INTERACT_HINT_EVENT, { detail: { on } }))
}

export function readCanvasDisableRadius(): boolean {
  try {
    return localStorage.getItem(CANVAS_DISABLE_RADIUS_KEY) === '1'
  } catch {
    return false
  }
}

export function writeCanvasDisableRadius(on: boolean): void {
  try {
    localStorage.setItem(CANVAS_DISABLE_RADIUS_KEY, on ? '1' : '0')
  } catch {
    // Storage unavailable: still apply for the current session via the event.
  }
  window.dispatchEvent(new CustomEvent(CANVAS_DISABLE_RADIUS_EVENT, { detail: { on } }))
}

export function readCanvasToolsPos(): CanvasToolsPos {
  try {
    const raw = localStorage.getItem(CANVAS_TOOLS_POS_KEY)
    // Legacy values from older versions: centre or corner anchors fold to the
    // nearest remaining edge so existing settings keep working.
    if (raw === 'center' || raw === 'top-left' || raw === 'top-right') return 'top'
    if (raw === 'bottom-left' || raw === 'bottom-right') return 'bottom'
    return TOOLS_POSITIONS.includes(raw as CanvasToolsPos) ? (raw as CanvasToolsPos) : 'right'
  } catch {
    return 'right'
  }
}

export function writeCanvasToolsPos(pos: CanvasToolsPos): void {
  try {
    localStorage.setItem(CANVAS_TOOLS_POS_KEY, pos)
  } catch {
    // Storage unavailable: still apply for the current session via the event.
  }
  window.dispatchEvent(new CustomEvent(CANVAS_TOOLS_POS_EVENT, { detail: { pos } }))
}

export function readCanvasDeleteHold(): boolean {
  try {
    return localStorage.getItem(CANVAS_DELETE_HOLD_KEY) !== '0'
  } catch {
    return true
  }
}

export function writeCanvasDeleteHold(on: boolean): void {
  try {
    localStorage.setItem(CANVAS_DELETE_HOLD_KEY, on ? '1' : '0')
  } catch {
    // Storage unavailable: still apply for the current session via the event.
  }
  window.dispatchEvent(new CustomEvent(CANVAS_DELETE_HOLD_EVENT, { detail: { on } }))
}

const HEX_COLOR_RE = /^#[0-9a-fA-F]{6}$/

export function readCanvasColor(): string {
  try {
    const raw = (localStorage.getItem(CANVAS_COLOR_KEY) ?? '').trim()
    return HEX_COLOR_RE.test(raw) ? raw.toLowerCase() : ''
  } catch {
    return ''
  }
}

export function applyCanvasColor(color: string = readCanvasColor()): void {
  const root = document.documentElement
  const valid = HEX_COLOR_RE.test(color) ? color.toLowerCase() : ''
  if (valid) root.style.setProperty('--canvas-custom-bg', valid)
  else root.style.removeProperty('--canvas-custom-bg')
}

export function writeCanvasColor(color: string): void {
  const valid = HEX_COLOR_RE.test(color) ? color.toLowerCase() : ''
  try {
    if (valid) localStorage.setItem(CANVAS_COLOR_KEY, valid)
    else localStorage.removeItem(CANVAS_COLOR_KEY)
  } catch {
    // Storage unavailable: still apply for the current session.
  }
  applyCanvasColor(valid)
  window.dispatchEvent(new CustomEvent(CANVAS_COLOR_EVENT, { detail: { color: valid } }))
}

export function readRecentColors(): string[] {
  try {
    const raw = localStorage.getItem(CANVAS_RECENT_COLORS_KEY)
    if (!raw) return []
    const parsed: unknown = JSON.parse(raw)
    if (!Array.isArray(parsed)) return []
    return parsed
      .filter((c): c is string => typeof c === 'string' && /^#[0-9a-fA-F]{6}$/.test(c))
      .slice(0, 2)
  } catch {
    return []
  }
}

export function writeRecentColors(colors: string[]): void {
  try {
    localStorage.setItem(CANVAS_RECENT_COLORS_KEY, JSON.stringify(colors.slice(0, 2)))
  } catch {
    // Ignore storage failures; recent colours still work for this session.
  }
}
