import { useCallback, useEffect, useState } from 'react'
import type { UiLocale } from '../shared/ui-copy'

/**
 * UI settings: theme + font scale + language.
 *
 * All three values live in localStorage and apply directly to <html>:
 *   - Theme writes class="dark" -- all crew component styles live under the .dark scope,
 *     while the app's own palette switches via CSS variables in :root / .dark; both take effect together.
 *   - Font scale writes --ui-scale -- shell dimensions are based on it, so one value scales everything.
 *   - Language only selects the copy table and changes no styles.
 *
 * Why font scale uses a CSS variable instead of changing font-size:
 * the shell has many hardcoded px values (line height 34, icons 18, buttons 26...);
 * changing only font-size gives "text grows but line height does not", clipping or crowding text.
 * Multiplying every dimension by --ui-scale scales text, line height, icons, and spacing together, preserving ratios.
 */

export type ThemeMode = 'light' | 'dark' | 'system'
export type FontScale = 'small' | 'medium' | 'large'

const THEME_KEY = 'anser.appearance.theme'
const SCALE_KEY = 'anser.appearance.scale'
const LOCALE_KEY = 'anser.appearance.locale'

/** Mapping from font scale level to scale factor. 1 is the default and changes nothing. */
export const SCALE_FACTOR: Record<FontScale, number> = {
  small: 0.9,
  medium: 1,
  large: 1.12,
}

export const SCALE_OPTIONS: FontScale[] = ['small', 'medium', 'large']
export const THEME_OPTIONS: ThemeMode[] = ['light', 'dark', 'system']
export const LOCALE_OPTIONS: UiLocale[] = ['zh', 'en']

/** Display name of each language option in the switcher. Uses each language's own endonym, not a translation. */
export const LOCALE_LABEL: Record<UiLocale, string> = {
  zh: '简体中文',
  en: 'English',
}

function readTheme(): ThemeMode {
  try {
    const v = localStorage.getItem(THEME_KEY)
    if (v === 'light' || v === 'dark' || v === 'system') return v
  } catch {
    // Storage unavailable; use the default
  }
  // On first launch, follow the system: the user's OS already expresses a light/dark preference,
  // and hardcoding light would flash a harsh white on a dark system.
  // Same principle as the language default -- when system info exists, listen to the system first.
  return 'system'
}

function readScale(): FontScale {
  try {
    const v = localStorage.getItem(SCALE_KEY)
    if (v === 'small' || v === 'medium' || v === 'large') return v
  } catch {
    // Storage unavailable; use the default
  }
  return 'medium'
}

function readLocale(): UiLocale {
  try {
    const v = localStorage.getItem(LOCALE_KEY)
    if (v === 'zh' || v === 'en') return v
  } catch {
    // Storage unavailable; use the default
  }
  // On first launch, follow the system language: Chinese locales use Chinese, others English.
  // navigator.language may be zh-CN / zh-Hans-CN etc.; only check the prefix.
  if (typeof navigator !== 'undefined' && /^zh/i.test(navigator.language)) return 'zh'
  return 'en'
}

/** Whether the system is currently in dark mode. Used to resolve the actual theme in system mode. */
function systemPrefersDark() {
  return typeof matchMedia === 'function' && matchMedia('(prefers-color-scheme: dark)').matches
}

/**
 * Applies the theme to the DOM.
 * Adds the class when resolved is 'dark', otherwise removes it -- crew styles only recognize the .dark class,
 * not prefers-color-scheme, so we must compute a definite value before writing the class name.
 */
function applyTheme(mode: ThemeMode) {
  const dark = mode === 'dark' || (mode === 'system' && systemPrefersDark())
  document.documentElement.classList.toggle('dark', dark)
  // Make native controls (scrollbars, inputs) switch palette as well
  document.documentElement.style.colorScheme = dark ? 'dark' : 'light'
}

function applyScale(scale: FontScale) {
  document.documentElement.style.setProperty('--ui-scale', String(SCALE_FACTOR[scale]))
}

export interface Appearance {
  theme: ThemeMode
  scale: FontScale
  locale: UiLocale
  setTheme: (t: ThemeMode) => void
  setScale: (s: FontScale) => void
  setLocale: (l: UiLocale) => void
  /** Whether dark or light is actually in effect. In system mode this is decided by the system. */
  resolvedDark: boolean
}

export function useAppearance(): Appearance {
  const [theme, setThemeState] = useState<ThemeMode>(readTheme)
  const [scale, setScaleState] = useState<FontScale>(readScale)
  const [locale, setLocaleState] = useState<UiLocale>(readLocale)
  const [resolvedDark, setResolvedDark] = useState(
    () => theme === 'dark' || (theme === 'system' && systemPrefersDark()),
  )

  // Write theme to the DOM on change and record the effective dark/light value
  useEffect(() => {
    applyTheme(theme)
    setResolvedDark(theme === 'dark' || (theme === 'system' && systemPrefersDark()))
  }, [theme])

  // In system mode, follow system changes; otherwise the app would not respond when the user switches the OS theme
  useEffect(() => {
    if (theme !== 'system') return
    if (typeof matchMedia !== 'function') return
    const mq = matchMedia('(prefers-color-scheme: dark)')
    const onChange = () => {
      applyTheme('system')
      setResolvedDark(systemPrefersDark())
    }
    mq.addEventListener('change', onChange)
    return () => mq.removeEventListener('change', onChange)
  }, [theme])

  useEffect(() => {
    applyScale(scale)
  }, [scale])

  const setTheme = useCallback((t: ThemeMode) => {
    setThemeState(t)
    try {
      localStorage.setItem(THEME_KEY, t)
    } catch {
      // Ignore
    }
  }, [])

  const setScale = useCallback((s: FontScale) => {
    setScaleState(s)
    try {
      localStorage.setItem(SCALE_KEY, s)
    } catch {
      // Ignore
    }
  }, [])

  const setLocale = useCallback((l: UiLocale) => {
    setLocaleState(l)
    try {
      localStorage.setItem(LOCALE_KEY, l)
    } catch {
      // Ignore
    }
  }, [])

  // Also write the locale to <html lang>: screen readers use it to choose pronunciation, and browsers use it for line breaking
  useEffect(() => {
    document.documentElement.lang = locale === 'zh' ? 'zh-CN' : 'en'
  }, [locale])

  return { theme, scale, locale, setTheme, setScale, setLocale, resolvedDark }
}
