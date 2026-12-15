import { useCallback, useEffect, useState } from 'react'
import type { UiLocale } from './ui-copy'

/**
 * 界面设置：主题 + 字号 + 语言。
 *
 * 三套值都落在 localStorage，并直接作用到 <html> 上：
 *   - 主题写 class="dark"  —— crew 组件的样式全部挂在 .dark 作用域下，
 *     应用自己的配色则靠 :root / .dark 里的 CSS 变量切换，两者同步生效。
 *   - 字号写 --ui-scale —— 外壳的尺寸都以它为单位，改一个值整体缩放。
 *   - 语言只影响文案表的选择，不改任何样式。
 *
 * 为什么字号用 CSS 变量而不是改 font-size：
 * 外壳里有大量写死的 px（行高 34、图标 18、按钮 26……），
 * 只改 font-size 会变成「字变大但行高不动」，文字被裁或挤在一起。
 * 用 --ui-scale 乘进每个尺寸，字、行高、图标、间距一起缩放，比例才不变。
 */

export type ThemeMode = 'light' | 'dark' | 'system'
export type FontScale = 'small' | 'medium' | 'large'

const THEME_KEY = 'anser.appearance.theme'
const SCALE_KEY = 'anser.appearance.scale'
const LOCALE_KEY = 'anser.appearance.locale'

/** 字号档位到缩放系数的映射。1 是默认值，不改任何东西。 */
export const SCALE_FACTOR: Record<FontScale, number> = {
  small: 0.9,
  medium: 1,
  large: 1.12,
}

export const SCALE_OPTIONS: FontScale[] = ['small', 'medium', 'large']
export const THEME_OPTIONS: ThemeMode[] = ['light', 'dark', 'system']
export const LOCALE_OPTIONS: UiLocale[] = ['zh', 'en']

/** 语言选项自身在切换器里的显示名。用各语言的自称，而不是翻译。 */
export const LOCALE_LABEL: Record<UiLocale, string> = {
  zh: '简体中文',
  en: 'English',
}

function readTheme(): ThemeMode {
  try {
    const v = localStorage.getItem(THEME_KEY)
    if (v === 'light' || v === 'dark' || v === 'system') return v
  } catch {
    // 存储不可用，用默认值
  }
  // 首次启动跟随系统：用户的操作系统已经表达过明暗偏好，
  // 硬编码成浅色会在深色系统上开出一块刺眼的白。
  // 与语言的默认值同一个原则 —— 有系统信息就先听系统的。
  return 'system'
}

function readScale(): FontScale {
  try {
    const v = localStorage.getItem(SCALE_KEY)
    if (v === 'small' || v === 'medium' || v === 'large') return v
  } catch {
    // 存储不可用，用默认值
  }
  return 'medium'
}

function readLocale(): UiLocale {
  try {
    const v = localStorage.getItem(LOCALE_KEY)
    if (v === 'zh' || v === 'en') return v
  } catch {
    // 存储不可用，用默认值
  }
  // 首次启动跟随系统语言：中文环境用中文，其余用英文。
  // navigator.language 可能是 zh-CN / zh-Hans-CN 等形式，只判断前缀。
  if (typeof navigator !== 'undefined' && /^zh/i.test(navigator.language)) return 'zh'
  return 'en'
}

/** 系统当前是否处于深色。system 模式下用它决定实际主题。 */
function systemPrefersDark() {
  return typeof matchMedia === 'function' && matchMedia('(prefers-color-scheme: dark)').matches
}

/**
 * 把主题落到 DOM 上。
 * resolved 为 'dark' 时加 class，否则移除 —— crew 的样式只认 .dark 类，
 * 不认 prefers-color-scheme，所以这里必须算出确定值再写类名。
 */
function applyTheme(mode: ThemeMode) {
  const dark = mode === 'dark' || (mode === 'system' && systemPrefersDark())
  document.documentElement.classList.toggle('dark', dark)
  // 让原生控件（滚动条、输入框）也跟着切换配色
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
  /** 当前实际生效的是深色还是浅色。system 模式下由系统决定。 */
  resolvedDark: boolean
}

export function useAppearance(): Appearance {
  const [theme, setThemeState] = useState<ThemeMode>(readTheme)
  const [scale, setScaleState] = useState<FontScale>(readScale)
  const [locale, setLocaleState] = useState<UiLocale>(readLocale)
  const [resolvedDark, setResolvedDark] = useState(
    () => theme === 'dark' || (theme === 'system' && systemPrefersDark()),
  )

  // 主题变化时写 DOM，并记录实际生效的明暗
  useEffect(() => {
    applyTheme(theme)
    setResolvedDark(theme === 'dark' || (theme === 'system' && systemPrefersDark()))
  }, [theme])

  // system 模式下要跟随系统变化，否则用户切系统主题时应用不响应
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
      // 忽略
    }
  }, [])

  const setScale = useCallback((s: FontScale) => {
    setScaleState(s)
    try {
      localStorage.setItem(SCALE_KEY, s)
    } catch {
      // 忽略
    }
  }, [])

  const setLocale = useCallback((l: UiLocale) => {
    setLocaleState(l)
    try {
      localStorage.setItem(LOCALE_KEY, l)
    } catch {
      // 忽略
    }
  }, [])

  // 语言同时写进 <html lang>：读屏软件靠它选择发音，浏览器也据此断行
  useEffect(() => {
    document.documentElement.lang = locale === 'zh' ? 'zh-CN' : 'en'
  }, [locale])

  return { theme, scale, locale, setTheme, setScale, setLocale, resolvedDark }
}
