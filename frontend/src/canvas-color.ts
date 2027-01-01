import type { CSSProperties } from 'react'

/**
 * Canvas text colour tokens.
 *
 * Stored values stay in their light-theme form (so markdown/persistence does not
 * need theme-specific data). Rendering resolves each value to a light/dark pair
 * and exposes it through CSS variables, so switching themes adapts the colours
 * instantly without rewriting nodes — the same idea as Notion's colour tokens:
 * black text becomes light in dark mode, and each accent gets a readable dark
 * variant.
 */

export const TITLE_COLORS = [
  '#232323',
  '#ededf0',
  '#2479ff',
  '#16a34a',
  '#d97706',
  '#dc2626',
  '#9333ea',
  '#db2777',
] as const

export interface CanvasColorPair {
  light: string
  dark: string
}

const PRESET_DARK: Record<string, string> = {
  '#232323': '#ededf0',
  '#ededf0': '#ededf0',
  '#2479ff': '#7aa7ff',
  '#16a34a': '#4ade80',
  '#d97706': '#fbbf24',
  '#dc2626': '#f87171',
  '#9333ea': '#c084fc',
  '#db2777': '#f472b6',
}

const HEX_RE = /^#[0-9a-f]{6}$/

function normalizeHex(raw: string): string | null {
  let value = raw.trim().toLowerCase()
  const short = /^#([0-9a-f])([0-9a-f])([0-9a-f])$/.exec(value)
  if (short) {
    value = `#${short[1]}${short[1]}${short[2]}${short[2]}${short[3]}${short[3]}`
  }
  return HEX_RE.test(value) ? value : null
}

function rgbOf(hex: string): [number, number, number] {
  return [
    parseInt(hex.slice(1, 3), 16),
    parseInt(hex.slice(3, 5), 16),
    parseInt(hex.slice(5, 7), 16),
  ]
}

function relativeLuminance(hex: string): number {
  const [r, g, b] = rgbOf(hex).map((v) => {
    const c = v / 255
    return c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4
  }) as [number, number, number]
  return 0.2126 * r + 0.7152 * g + 0.0722 * b
}

function mixHex(from: string, to: string, amount: number): string {
  const a = rgbOf(from)
  const b = rgbOf(to)
  const t = Math.max(0, Math.min(1, amount))
  const mix = a.map((v, i) => Math.round(v + (b[i]! - v) * t))
  return `#${mix.map((v) => v.toString(16).padStart(2, '0')).join('')}`
}

export function resolveCanvasColor(raw: string | undefined): CanvasColorPair {
  const value = (raw ?? '').trim()
  const hex = normalizeHex(value)
  if (!hex) return { light: value, dark: value }
  const preset = PRESET_DARK[hex]
  if (preset) return { light: hex, dark: preset }

  const [r, g, b] = rgbOf(hex)
  const chroma = Math.max(r, g, b) - Math.min(r, g, b)
  const lum = relativeLuminance(hex)
  if (lum >= 0.42) return { light: hex, dark: hex }
  if (chroma <= 18) {
    if (lum < 0.06) return { light: hex, dark: '#ededf0' }
    if (lum < 0.24) return { light: hex, dark: '#d4d4d8' }
    return { light: hex, dark: hex }
  }
  const amount = Math.min(0.82, Math.max(0.28, (0.52 - lum) / 0.52))
  return { light: hex, dark: mixHex(hex, '#ffffff', amount) }
}

export function canvasColorVars(color: string): CSSProperties {
  const pair = resolveCanvasColor(color)
  return {
    '--canvas-color-light': pair.light,
    '--canvas-color-dark': pair.dark,
  } as CSSProperties
}

export function applyCanvasColorVars(el: HTMLElement, color: string): void {
  const pair = resolveCanvasColor(color)
  el.style.setProperty('--canvas-color-light', pair.light)
  el.style.setProperty('--canvas-color-dark', pair.dark)
}
