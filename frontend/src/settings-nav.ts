import { Info, Keyboard, SlidersHorizontal, Terminal, type LucideProps } from 'lucide-react'
import type { ComponentType } from 'react'

/**
 * 设置分类的元数据。
 *
 * 单独抽一个模块，是因为分类同时被两处用到：
 *   - Sidebar 在「设置」下面渲染折叠的子项列表
 *   - Settings 根据选中的分类渲染右侧内容
 * 放在 Settings.tsx 里会让 Sidebar 反过来依赖视图组件，
 * 也容易形成循环引用。
 *
 * 为什么没有独立的「外观」分类：
 * 主题、字号、语言都属于「应用长什么样、说什么话」，
 * 拆成两页只会让用户在两个页面之间来回跳。Magpie 也是把它们
 * 全放在「常规」里。分类留给真正不同维度的东西（代理、快捷键、关于）。
 */

export type SettingsCategory = 'general' | 'agent' | 'shortcuts' | 'about'

export const SETTINGS_ORDER: SettingsCategory[] = ['general', 'agent', 'shortcuts', 'about']

/** 分类图标。与 Magpie 一致，用图标帮用户建立位置记忆。 */
export const SETTINGS_ICON: Record<SettingsCategory, ComponentType<LucideProps>> = {
  general: SlidersHorizontal,
  agent: Terminal,
  shortcuts: Keyboard,
  about: Info,
}
