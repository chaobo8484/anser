export const HIGHLIGHT_COLORS = [
  { key: 'yellow', value: '#fde047' },
  { key: 'green', value: '#86efac' },
  { key: 'blue', value: '#7dd3fc' },
  { key: 'pink', value: '#f9a8d4' },
  { key: 'purple', value: '#d8b4fe' },
  { key: 'orange', value: '#fdba74' },
  { key: 'red', value: '#fca5a5' },
  { key: 'gray', value: '#cbd5e1' },
] as const

export type HighlightColorKey = (typeof HIGHLIGHT_COLORS)[number]['key']

export const DEFAULT_HIGHLIGHT_COLOR: HighlightColorKey = 'yellow'

const VALID_KEYS = new Set<string>(HIGHLIGHT_COLORS.map((c) => c.key))

export function isHighlightColorKey(value: unknown): value is HighlightColorKey {
  return typeof value === 'string' && VALID_KEYS.has(value)
}

export function highlightColorValue(key: HighlightColorKey): string {
  return HIGHLIGHT_COLORS.find((c) => c.key === key)?.value ?? HIGHLIGHT_COLORS[0].value
}
