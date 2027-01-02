import { Frame, Globe, Info, SlidersHorizontal, Terminal, type LucideProps } from 'lucide-react'
import type { ComponentType } from 'react'

/**
 * Metadata for settings categories.
 *
 * Extracted into its own module because categories are used in two places:
 *   - Sidebar renders the collapsible sub-item list under "Settings"
 *   - Settings renders the right-side content based on the selected category
 * Keeping it in Settings.tsx would make Sidebar depend on a view component
 * and easily create circular imports.
 *
 * Why no separate "Appearance" category:
 * Theme, font size, and language are all about "what the app looks like and
 * what language it speaks"; splitting them into two pages only makes users
 * jump back and forth. Categories are reserved for genuinely different
 * dimensions (agent, about).
 */

export type SettingsCategory = 'general' | 'agent' | 'canvas' | 'browser' | 'about'

export const SETTINGS_ORDER: SettingsCategory[] = ['general', 'agent', 'canvas', 'browser', 'about']

/** Category icons. Icons help users build positional memory. */
export const SETTINGS_ICON: Record<SettingsCategory, ComponentType<LucideProps>> = {
  general: SlidersHorizontal,
  agent: Terminal,
  canvas: Frame,
  browser: Globe,
  about: Info,
}
