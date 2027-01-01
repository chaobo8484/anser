/**
 * UI copy for the application shell (sidebar, title bar, settings, navigation).
 *
 * Kept separate from crew-copy.ts, whose fields all revolve around agent states
 * (running / needs you) and do not overlap with shell labels such as collapse sidebar
 * or minimize. Merging them would couple the two modules and make components harder
 * to reuse.
 *
 * English copy is written naturally rather than translated word-for-word:
 *   - "Local gateway · Connected" is written naturally for each language
 *   - "Small / Default / Large" instead of literal translations
 */

export type UiLocale = 'zh' | 'en'

export interface UiCopy {
  /** Navigation item labels keyed by SectionId */
  nav: {
    canvas: string
    crew: string
    chat: string
    settings: string
  }
  /** Sidebar */
  collapseSidebar: string
  expandSidebar: string
  resizeSidebar: string
  gatewayConnected: string
  /** Title bar window buttons */
  minimise: string
  maximise: string
  restore: string
  close: string
  /** Main navigation accessible name */
  mainNav: string
  /** Loading and errors */
  loadingCrew: string
  loadFailed: string
  retry: string
  steerFailed: string
  /** Chat view */
  chat: {
    emptyTitle: string
    emptyHint: string
    placeholder: string
    send: string
    stop: string
  }
  /** Settings page */
  settings: {
    /** Left category navigation */
    categories: {
      general: string
      agent: string
      canvas: string
      browser: string
      about: string
    }

    /* ---- Canvas ---- */
    canvasGroup: string
    gridName: string
    gridDesc: string
    guidesName: string
    guidesDesc: string
    dblclickCreateName: string
    dblclickCreateDesc: string
    interactHintName: string
    interactHintDesc: string
    disableRadiusName: string
    disableRadiusDesc: string
    toolsPosName: string
    toolsPosDesc: string
    toolsPosTop: string
    toolsPosLeft: string
    toolsPosRight: string
    toolsPosBottom: string
    deleteHoldName: string
    deleteHoldDesc: string
    canvasColorName: string
    canvasColorDesc: string
    canvasColorReset: string

    /* ---- General: Language ---- */
    languageGroup: string
    languageName: string
    languageDesc: string

    /* ---- General: Interface ---- */
    interfaceGroup: string
    themeName: string
    themeDesc: string
    scaleName: string
    scaleDesc: string
    intelligentUIName: string
    intelligentUIDesc: string
    intelligentUIBeta: string
    appearanceFootnote: string
    /** Theme options */
    themeLight: string
    themeDark: string
    themeSystem: string
    /** Font size options */
    scaleSmall: string
    scaleMedium: string
    scaleLarge: string

    /* ---- General: Startup ---- */
    startupGroup: string
    startupPageName: string
    startupPageDesc: string
    startupPageCanvas: string
    startupPageCrew: string
    startupPageChat: string
    launchAtLoginName: string
    launchAtLoginDesc: string

    /* ---- Agent ---- */
    agentsGroup: string
    agentsLoading: string
    agentsEmpty: string
    agentReady: string
    /** Badge for the first agent: used by default on every startup */
    agentPrimary: string
    agentDragHint: string
    addMoreAgents: string
    addMoreAgentsSoon: string

    /* ---- Models ---- */
    modelGroup: string
    modelName: string
    modelDesc: string

    /* ---- About ---- */
    aboutGroup: string
    aboutVersion: string
    aboutPlatform: string
    aboutLoading: string
    /** Label of the right-side button when About finds a new version */
    aboutNewVersion: (version: string) => string
    aboutCopyright: string
    aboutAutoUpdate: string
    aboutAutoUpdateDesc: string
    aboutLinksGroup: string
    aboutLicenses: string
    aboutLicensesDesc: string
    aboutLicensesTitle: string
    aboutLicensesNote: string
    aboutLicensesSubtitle: string
    aboutLicensesTabNotices: string
    aboutLicensesTabApache: string
    aboutLicensesViewGithub: string
    aboutLicensesClose: string
    aboutView: string
    aboutCommunity: string
    aboutCommunityDesc: string
    aboutJoinCommunity: string
  }
}

const ZH: UiCopy = {
  nav: {
    canvas: '画布',
    crew: 'Crew',
    chat: '构建',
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
  steerFailed: '使用失败',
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
      agent: 'Agent',
      canvas: '画布',
      browser: '浏览器',
      about: '关于',
    },
    canvasGroup: '画布',
    gridName: '点阵背景',
    gridDesc: '在画布上显示点阵网格',
    guidesName: '对齐辅助线',
    guidesDesc: '拖动节点时显示对齐辅助线并自动吸附',
    dblclickCreateName: '双击快速新建',
    dblclickCreateDesc: '未选中节点时双击画布空白处快速新建标题',
    interactHintName: '双击使用提示',
    interactHintDesc: '选中网页或终端节点时，在下方显示“双击使用”提示',
    disableRadiusName: '禁用 R 角效果',
    disableRadiusDesc: '开启后，画布中的所有组件都不显示圆角',
    toolsPosName: '工具栏位置',
    toolsPosDesc: '选择画布新建工具栏停靠的位置',
    toolsPosTop: '顶部居中',
    toolsPosLeft: '左侧居中',
    toolsPosRight: '右侧居中',
    toolsPosBottom: '底部居中',
    deleteHoldName: '删除长按确认',
    deleteHoldDesc: '删除画布节点或会话时需要按住按钮确认；关闭后点击即可删除',
    canvasColorName: '画布颜色',
    canvasColorDesc: '自定义画布背景颜色；默认浅色为白色，深色为深色',
    canvasColorReset: '恢复默认',

    languageGroup: '语言',
    languageName: '界面语言',
    languageDesc: '切换应用外壳与 Agent 视图的文案语言',

    interfaceGroup: '界面',
    themeName: '主题',
    themeDesc: '深色模式会同时改变界面外观与 Agent 视图的线条、卡片颜色',
    scaleName: '界面字号',
    scaleDesc: '缩放侧边栏、标题栏和设置页，Agent 视图的内容保持原尺寸',
    intelligentUIName: 'Intelligent UI',
    intelligentUIDesc: '允许 Agent 在回答中生成可交互的Intelligent UI',
    intelligentUIBeta: '测试版',
    appearanceFootnote:
      '界面字号只影响应用外壳；Crew 的排版是按固定尺寸设计的，强制缩放会让密集的卡片文字互相挤压，所以保持原样',
    themeLight: '浅色',
    themeDark: '深色',
    themeSystem: '跟随系统',
    scaleSmall: '小',
    scaleMedium: '标准',
    scaleLarge: '大',

    startupGroup: '启动',
    startupPageName: '启动时打开的页面',
    startupPageDesc: '应用启动后默认显示的页面',
    startupPageCanvas: '画布',
    startupPageCrew: 'Crew',
    startupPageChat: '构建',
    launchAtLoginName: '开机时启动',
    launchAtLoginDesc: '登录系统后自动打开 Anser',

    agentsGroup: '本机 Agent',
    agentsLoading: '正在检测本机 Agent…',
    agentsEmpty: '当前设备没有可用 Agent',
    agentReady: '可用',
    agentPrimary: '首用',
    agentDragHint: '拖动调整 Agent 顺序，第一项为每次启动时默认显示的 Agent',
    addMoreAgents: '在插件市场中添加更多 Agent',
    addMoreAgentsSoon: '即将上线',

    modelGroup: '默认模型',
    modelName: '新建 Agent 使用的模型',
    modelDesc: '创建新 Agent 时的默认选择，可在单个 Agent 上覆盖',

    aboutGroup: '应用信息',
    aboutVersion: '版本',
    aboutPlatform: '平台',
    aboutLoading: '读取中…',
    aboutNewVersion: (version) => `新版本 ${version}`,
    aboutCopyright: '© 2027 StratosPheres Labs 保留部分权利',
    aboutAutoUpdate: '自动检查更新',
    aboutAutoUpdateDesc: '启动应用或打开关于页时自动检查是否有新版本',
    aboutLinksGroup: '开源与社区',
    aboutLicenses: '开源许可',
    aboutLicensesDesc: 'Anser 的诞生离不开其他第三方开源软件',
    aboutLicensesTitle: '开源许可与声明',
    aboutLicensesNote: 'Anser 使用了以下开源组件，完整许可文本随各依赖包分发。',
    aboutLicensesSubtitle: 'Apache-2.0 协议与第三方开源组件声明',
    aboutLicensesTabNotices: '第三方声明',
    aboutLicensesTabApache: 'Apache-2.0 协议',
    aboutLicensesViewGithub: '在 GitHub 查看',
    aboutLicensesClose: '关闭',
    aboutView: '查看',
    aboutCommunity: '社区',
    aboutCommunityDesc: '反馈问题、贡献或获取开发动态',
    aboutJoinCommunity: '访问社区',
  },
}

const EN: UiCopy = {
  nav: {
    canvas: 'Canvas',
    crew: 'Crew',
    chat: 'Build',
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
      agent: 'Agent',
      canvas: 'Canvas',
      browser: 'Browser',
      about: 'About',
    },
    canvasGroup: 'Canvas',
    gridName: 'Dot grid',
    gridDesc: 'Show the dotted grid on the canvas',
    guidesName: 'Alignment guides',
    guidesDesc: 'Show smart alignment guides and snap nodes while dragging',
    dblclickCreateName: 'Double-click to create',
    dblclickCreateDesc: 'Double-click empty canvas to quickly add a title when nothing is selected',
    interactHintName: 'Double-click hint',
    interactHintDesc: 'Show a "double-click to operate" hint below the selected web page or terminal node',
    disableRadiusName: 'Disable rounded corners',
    disableRadiusDesc: 'Remove rounded corners from all components on the canvas',
    toolsPosName: 'Toolbar position',
    toolsPosDesc: 'Where the canvas add-node toolbar docks',
    toolsPosTop: 'Top centre',
    toolsPosLeft: 'Left centre',
    toolsPosRight: 'Right centre',
    toolsPosBottom: 'Bottom centre',
    deleteHoldName: 'Hold to confirm delete',
    deleteHoldDesc: 'Hold a delete button to confirm removing canvas nodes or chats; turn off to delete with a click',
    canvasColorName: 'Canvas color',
    canvasColorDesc: 'Custom background color for the canvas; defaults to white in light mode and dark in dark mode',
    canvasColorReset: 'Reset',

    languageGroup: 'Language',
    languageName: 'Interface language',
    languageDesc: 'Switches the wording of the shell and the agent view',

    interfaceGroup: 'Interface',
    themeName: 'Theme',
    themeDesc: 'Dark mode recolours both the shell and the agent view’s lines and cards',
    scaleName: 'Interface scale',
    scaleDesc: 'Scales the sidebar, title bar and settings page; agent content keeps its own size',
    intelligentUIName: 'Intelligent UI',
    intelligentUIDesc: 'Let agents build interactive Intelligent UI inside answers',
    intelligentUIBeta: 'Beta',
    appearanceFootnote:
      'The interface scale only affects the app shell; Crew is laid out at fixed sizes — scaling it would squeeze the dense card text into itself, so it stays as is',
    themeLight: 'Light',
    themeDark: 'Dark',
    themeSystem: 'System',
    scaleSmall: 'Small',
    scaleMedium: 'Default',
    scaleLarge: 'Large',

    startupGroup: 'Startup',
    startupPageName: 'Page on startup',
    startupPageDesc: 'Page shown by default when the app starts',
    startupPageCanvas: 'Canvas',
    startupPageCrew: 'Crew',
    startupPageChat: 'Build',
    launchAtLoginName: 'Launch at login',
    launchAtLoginDesc: 'Open Anser automatically after signing in',

    agentsGroup: 'Installed agents',
    agentsLoading: 'Detecting agents…',
    agentsEmpty: 'No agents available on this device',
    agentReady: 'Ready',
    agentPrimary: 'Default',
    agentDragHint: 'Drag to reorder agents; the first agent is shown on every startup',
    addMoreAgents: 'Add more agents in the plugin marketplace',
    addMoreAgentsSoon: 'Coming soon',

    modelGroup: 'Default model',
    modelName: 'Model for new agents',
    modelDesc: 'Used when creating an agent; can be overridden per agent',

    aboutGroup: 'Application',
    aboutVersion: 'Version',
    aboutPlatform: 'Platform',
    aboutLoading: 'Reading…',
    aboutNewVersion: (version) => `New version ${version}`,
    aboutCopyright: '© 2027 StratosPheres Labs. Some rights reserved.',
    aboutAutoUpdate: 'Check for updates automatically',
    aboutAutoUpdateDesc: 'Check for a new version on startup or when opening About',
    aboutLinksGroup: 'Open source & community',
    aboutLicenses: 'Open source licenses',
    aboutLicensesDesc: 'Anser is built with other third-party open source software',
    aboutLicensesTitle: 'Open Source Licenses & Notices',
    aboutLicensesNote: 'Anser uses the following open source components. Full license texts ship with their packages.',
    aboutLicensesSubtitle: 'Apache-2.0 license and third-party open source notices',
    aboutLicensesTabNotices: 'Third-Party Notices',
    aboutLicensesTabApache: 'Apache-2.0 License',
    aboutLicensesViewGithub: 'View on GitHub',
    aboutLicensesClose: 'Close',
    aboutView: 'View',
    aboutCommunity: 'Community',
    aboutCommunityDesc: 'Report issues, contribute, or follow development',
    aboutJoinCommunity: 'Visit community',
  },
}

const TABLES: Record<UiLocale, UiCopy> = { zh: ZH, en: EN }

export function uiCopyFor(locale: UiLocale): UiCopy {
  return TABLES[locale] ?? ZH
}
