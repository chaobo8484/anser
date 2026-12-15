/**
 * 应用外壳的界面文案（侧边栏、标题栏、设置页、导航）。
 *
 * 为什么不复用 crew-copy.ts：
 * 那是 Agent Crew 组件自己的文案表，字段全部围绕代理状态（运行中 / 待你处理），
 * 和外壳的「折叠侧边栏」「最小化」没有交集。混在一起会让两个模块互相依赖，
 * 组件也很难单独复用。这里单独一份，边界清晰。
 *
 * 英文不是中文的逐字直译，而是按各自语言的习惯写：
 *   - 中文用「本地网关 · 已连接」，英文用「Local gateway · Connected」
 *   - 中文「小 / 标准 / 大」，英文用 Small / Default / Large
 */

export type UiLocale = 'zh' | 'en'

export interface UiCopy {
  /** 导航项名称，键与 SectionId 对应 */
  nav: {
    crew: string
    chat: string
    tasks: string
    settings: string
  }
  /** 侧边栏 */
  collapseSidebar: string
  expandSidebar: string
  resizeSidebar: string
  gatewayConnected: string
  /** 标题栏窗口按钮 */
  minimise: string
  maximise: string
  restore: string
  close: string
  /** 主导航的无障碍名称 */
  mainNav: string
  /** 加载与错误 */
  loadingCrew: string
  loadFailed: string
  retry: string
  steerFailed: string
  /** 尚未实现的占位 */
  notImplemented: (section: string) => string
  /** 对话视图 */
  chat: {
    emptyTitle: string
    emptyHint: string
    placeholder: string
    send: string
    stop: string
  }
  /** 设置页 */
  settings: {
    /** 左侧类别导航 */
    categories: {
      general: string
      agent: string
      shortcuts: string
      about: string
    }

    /* ---- 通用：语言 ---- */
    languageGroup: string
    languageName: string
    languageDesc: string

    /* ---- 通用：界面 ---- */
    interfaceGroup: string
    themeName: string
    themeDesc: string
    scaleName: string
    scaleDesc: string
    appearanceFootnote: string
    /** 主题选项 */
    themeLight: string
    themeDark: string
    themeSystem: string
    /** 字号选项 */
    scaleSmall: string
    scaleMedium: string
    scaleLarge: string

    /* ---- 通用：启动 ---- */
    startupGroup: string
    launchAtLoginName: string
    launchAtLoginDesc: string
    /** 尚未接入的开关统一用这句说明 */
    comingSoon: string

    /* ---- 代理 ---- */
    concurrencyGroup: string
    concurrencyName: string
    concurrencyDesc: string
    concurrencyValue: (n: number) => string
    modelGroup: string
    modelName: string
    modelDesc: string

    /* ---- 快捷键 ---- */
    shortcutGroup: string
    shortcutDevTools: string
    shortcutDevToolsDesc: string

    /* ---- 关于 ---- */
    aboutGroup: string
    aboutVersion: string
    aboutRuntime: string
    aboutPlatform: string
    aboutLoading: string
  }
}

const ZH: UiCopy = {
  nav: {
    crew: 'Crew',
    chat: '对话',
    tasks: '任务',
    settings: '设置',
  },
  collapseSidebar: '折叠侧边栏',
  expandSidebar: '展开侧边栏',
  resizeSidebar: '调整侧边栏宽度',
  gatewayConnected: '本地网关 · 已连接',
  minimise: '最小化',
  maximise: '最大化',
  restore: '还原',
  close: '关闭',
  mainNav: '主导航',
  loadingCrew: '正在读取 crew 数据…',
  loadFailed: '无法读取 crew 数据',
  retry: '重试',
  steerFailed: '操作失败',
  notImplemented: (section) => `${section}视图尚未实现`,
  chat: {
    emptyTitle: '开始对话',
    emptyHint: '消息会发给本地 Go 服务，逐字流式返回。',
    placeholder: '发送消息…',
    send: '发送',
    stop: '停止',
  },
  settings: {
    categories: {
      general: '通用',
      agent: '代理',
      shortcuts: '快捷键',
      about: '关于',
    },

    languageGroup: '语言',
    languageName: '界面语言',
    languageDesc: '切换应用外壳与代理视图的文案语言。',

    interfaceGroup: '界面',
    themeName: '主题',
    themeDesc: '深色模式会同时改变界面外观与代理视图的线条、卡片颜色。',
    scaleName: '界面字号',
    scaleDesc: '缩放侧边栏、标题栏和设置页。代理视图的内容保持原尺寸。',
    appearanceFootnote:
      '界面字号只影响应用外壳。代理视图（Crew）的排版是按固定尺寸设计的，强制缩放会让密集的卡片文字互相挤压，所以保持原样。',
    themeLight: '浅色',
    themeDark: '深色',
    themeSystem: '跟随系统',
    scaleSmall: '小',
    scaleMedium: '标准',
    scaleLarge: '大',

    startupGroup: '启动',
    launchAtLoginName: '开机时启动',
    launchAtLoginDesc: '登录系统后自动打开 Anser。',
    comingSoon: '即将支持',

    concurrencyGroup: '运行',
    concurrencyName: '并发代理数',
    concurrencyDesc: '同时运行的代理上限。超出时新任务会排队。',
    concurrencyValue: (n) => `${n} 个`,
    modelGroup: '默认模型',
    modelName: '新建代理使用的模型',
    modelDesc: '创建新代理时的默认选择，可在单个代理上覆盖。',

    shortcutGroup: '开发',
    shortcutDevTools: '开发者工具',
    shortcutDevToolsDesc: '打开 WebView 的 DevTools 面板。',

    aboutGroup: '应用信息',
    aboutVersion: '版本',
    aboutRuntime: '运行时',
    aboutPlatform: '平台',
    aboutLoading: '读取中…',
  },
}

const EN: UiCopy = {
  nav: {
    crew: 'Crew',
    chat: 'Chat',
    tasks: 'Tasks',
    settings: 'Settings',
  },
  collapseSidebar: 'Collapse sidebar',
  expandSidebar: 'Expand sidebar',
  resizeSidebar: 'Resize sidebar',
  gatewayConnected: 'Local gateway · Connected',
  minimise: 'Minimise',
  maximise: 'Maximise',
  restore: 'Restore',
  close: 'Close',
  mainNav: 'Main navigation',
  loadingCrew: 'Loading crew…',
  loadFailed: 'Could not load crew data',
  retry: 'Retry',
  steerFailed: 'Action failed',
  notImplemented: (section) => `${section} view is not implemented yet`,
  chat: {
    emptyTitle: 'Start a conversation',
    emptyHint: 'Messages go to the local Go service and stream back word by word.',
    placeholder: 'Send a message…',
    send: 'Send',
    stop: 'Stop',
  },
  settings: {
    categories: {
      general: 'General',
      agent: 'Agents',
      shortcuts: 'Shortcuts',
      about: 'About',
    },

    languageGroup: 'Language',
    languageName: 'Interface language',
    languageDesc: 'Switches the wording of the shell and the crew view.',

    interfaceGroup: 'Interface',
    themeName: 'Theme',
    themeDesc: 'Dark mode recolours both the shell and the crew view’s lines and cards.',
    scaleName: 'Interface scale',
    scaleDesc: 'Scales the sidebar, title bar and settings page. Crew content keeps its own size.',
    appearanceFootnote:
      'The interface scale only affects the app shell. The crew view is laid out at fixed sizes — scaling it would squeeze the dense card text into itself, so it stays as is.',
    themeLight: 'Light',
    themeDark: 'Dark',
    themeSystem: 'System',
    scaleSmall: 'Small',
    scaleMedium: 'Default',
    scaleLarge: 'Large',

    startupGroup: 'Startup',
    launchAtLoginName: 'Launch at login',
    launchAtLoginDesc: 'Open Anser automatically after signing in.',
    comingSoon: 'Coming soon',

    concurrencyGroup: 'Runtime',
    concurrencyName: 'Concurrent agents',
    concurrencyDesc: 'Upper bound on agents running at once. Extra work queues up.',
    concurrencyValue: (n) => `${n}`,
    modelGroup: 'Default model',
    modelName: 'Model for new agents',
    modelDesc: 'Used when creating an agent; can be overridden per agent.',

    shortcutGroup: 'Development',
    shortcutDevTools: 'Developer tools',
    shortcutDevToolsDesc: 'Opens the WebView DevTools panel.',

    aboutGroup: 'Application',
    aboutVersion: 'Version',
    aboutRuntime: 'Runtime',
    aboutPlatform: 'Platform',
    aboutLoading: 'Reading…',
  },
}

const TABLES: Record<UiLocale, UiCopy> = { zh: ZH, en: EN }

export function uiCopyFor(locale: UiLocale): UiCopy {
  return TABLES[locale] ?? ZH
}
