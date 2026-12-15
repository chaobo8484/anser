import {
  AssistantRuntimeProvider,
  useAui,
  useLocalRuntime,
} from '@assistant-ui/react'
import { useEffect, useMemo, useRef, useState } from 'react'
import {
  ComposerMenu,
  ComposerModelItem,
  ComposerModelTrigger,
} from './components/assistant-ui/elements/composer'
import { Thread } from './components/assistant-ui/elements/thread.aui'
import { wailsChatAdapter } from './chat-runtime'
import type { UiCopy } from './ui-copy'

/**
 * 对话视图。
 *
 * 骨架来自 assistant-ui 的 Thread（`assistant-ui add thread` 生成的
 * 那套组件），它把消息区、输入区、附件、工具调用折叠、推理过程、
 * 错误重试都做好了。样式是 Tailwind，和项目原有的 styles/*.css 并存：
 * 后者服务 crew 那部分界面，前者服务这里。
 *
 * 我们只做两件事：
 *   1. 接运行时（wailsChatAdapter，把 Go 的事件流接到 assistant-ui）
 *   2. 用 ComposerExtra 往输入框里塞一个 agent 选择器
 *
 * 为什么选择器放在输入框而不是顶部工具栏：它决定的是「这条消息
 * 谁来处理」，和输入框是同一件事。放到顶部会让人以为是全局设置。
 */

/** 可选的 coding agent。 */
export interface AgentChoice {
  id: string
  name: string
  /** 一句话说明它擅长什么，显示在选择器里。 */
  hint?: string
}

/* 目前是静态列表。
 *
 * 之后这些应该来自 Go 侧（装了哪些 agent、各自配了哪个模型）。
 * 现在写死是为了先把界面跑起来 —— 而「选哪个 agent」这个交互本身
 * 值得先看到效果再决定数据怎么来。 */
const AGENTS: AgentChoice[] = [
  { id: 'opencode', name: 'OpenCode', hint: '通用，支持任意 provider' },
  { id: 'claudecode', name: 'Claude Code', hint: '长上下文，适合大范围改动' },
  { id: 'codex', name: 'Codex', hint: '快，适合小改动' },
  { id: 'cursor', name: 'Cursor', hint: '编辑体验好' },
]

export default function Chat({ copy }: { copy: UiCopy }) {
  /* useLocalRuntime 是 hook，必须在组件顶层无条件调用。
   *
   * 它之前被包在 useMemo 里：
   *
   *     const runtime = useMemo(() => useLocalRuntime(...), [])
   *
   * 第一次渲染时 useMemo 执行回调，useLocalRuntime 内部的 hooks 被
   * 注册进这条组件链；第二次渲染时 useMemo 直接返回缓存，**回调不再
   * 执行**，那些 hooks 就凭空消失了。React 数到的 hook 数量比上一次
   * 少，直接抛 error #300（Rendered fewer hooks than expected）并
   * 卸载整棵树 —— 表现就是点一下侧边栏折叠按钮，整个窗口变白。
   *
   * 而「只创建一次 runtime」这个需求，useLocalRuntime 本身就已经满足：
   * 它内部用 useState/useRef 持有会话状态，重复调用返回的是同一个
   * runtime 实例。所以这里的 useMemo 既没必要，也是错的。 */
  const runtime = useLocalRuntime(wailsChatAdapter, {
    initialMessages: [],
  })

  /* components 对象提到外面用 useMemo 固定引用。
   *
   * Thread 内部会把它塞进 Context.Provider 的 value。每次渲染都新建
   * 一个对象字面量，会让所有消费这个 context 的组件（消息列表、
   * 输入区、空态）在父组件每次重渲染时跟着重渲染。 */
  /* 只保留 ComposerExtra。
   *
   * Welcome 去掉了 —— 空态不再显示欢迎文案，输入框自己就是提示。
   * 传了也不会渲染，但留着就是死代码，容易让人以为它还在生效。 */
  const components = useMemo(
    () => ({
      ComposerExtra: AgentPicker,
    }),
    [],
  )

  return (
    <AssistantRuntimeProvider runtime={runtime}>
      <div className="chat-shell">
        <Thread components={components} />
      </div>
    </AssistantRuntimeProvider>
  )
}

/**
 * 输入框里的 agent 选择器。
 *
 * 用 assistant-ui 官方的 composer 模型选择积木（`ComposerModelTrigger`
 * + `ComposerMenu` + `ComposerModelItem`），而不是原生 `<select>`。
 *
 * 官方文档把这类东西叫「composer rail 里的 model picker」：
 * 一个胶囊显示当前选中的名字，点开是一个短列表。三块积木都在
 * `elements/composer.tsx` 里，和 Slash 命令、@ 提及共用同一个菜单壳
 * —— 所以改菜单样式时三处会一起变，这是有意的。
 *
 * 为什么不用官方的 `ModelSelector` 元素：那套是给「真有一堆 LLM 模型、
 * 带价格和推理强度」的场景设计的，还会往 `config.modelName` 里塞
 * 模型 id。这里的选项是**编码 agent**（OpenCode / Claude Code / …），
 * 语义不同 —— 而且 `ComposerModelTrigger` 这套更轻，样式已经和项目
 * 对齐了。
 *
 * 选中项仍然注册进 `modelContext`：这样以后接真实后端时，agent 的
 * 选择能顺着 `context.config.modelName` 传到 Go 侧，不用再改一遍。
 */
function AgentPicker() {
  const aui = useAui()
  const [agent, setAgent] = useState(AGENTS[0]?.id ?? '')
  const [open, setOpen] = useState(false)
  const current = AGENTS.find((a) => a.id === agent)

  /* 注册当前选择。
   *
   * `register` 返回一个取消函数，effect 的 cleanup 直接返回它 ——
   * 这是官方文档给的写法。每次 `agent` 变化都重新注册一次，
   * 旧的自动注销，不会累积。 */
  useEffect(() => {
    return aui.modelContext.register({
      getModelContext: () => ({ config: { modelName: agent } }),
    })
  }, [aui, agent])

  /* 点外面和 Esc 关闭。
   *
   * `ComposerMenu` 只管动画和 pointer-events，不监听这两个 ——
   * 官方文档明确说了「Close it yourself」。所以这里自己加。
   *
   * 只在打开时才挂监听，避免菜单关着的时候无谓地监听全局事件。 */
  const wrapRef = useRef<HTMLDivElement | null>(null)

  useEffect(() => {
    if (!open) return

    const onPointerDown = (e: PointerEvent) => {
      if (wrapRef.current?.contains(e.target as Node)) return
      setOpen(false)
    }
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setOpen(false)
    }

    /* 用 capture 阶段监听 pointerdown：菜单项自己的 click 在
       pointerdown 之后才触发，capture 保证先判断「是不是点在外面」，
       而不是等菜单已经处理完点击才关。 */
    document.addEventListener('pointerdown', onPointerDown, true)
    document.addEventListener('keydown', onKeyDown)
    return () => {
      document.removeEventListener('pointerdown', onPointerDown, true)
      document.removeEventListener('keydown', onKeyDown)
    }
  }, [open])

  return (
    <div ref={wrapRef} className="chat-shell__agent">
      <ComposerModelTrigger
        model={current?.name ?? ''}
        open={open}
        onClick={() => setOpen((v) => !v)}
        title={current?.hint}
        aria-label="选择 agent"
        aria-haspopup="listbox"
      />

      <ComposerMenu open={open} align="end" role="listbox" aria-label="可用 agent">
        {AGENTS.map((entry) => (
          <ComposerModelItem
            key={entry.id}
            role="option"
            aria-selected={entry.id === agent}
            /* 只传 name，不传 meta：那一列原本显示的是 agent 的一句话
               说明，但菜单只有 288px 宽，说明文字几乎必然被截断成
               「通用，支持任意 provi…」，读起来比不显示更费劲。
               
               agent 的说明仍然保留在 AGENTS 的 hint 里，作为触发器的
               title 提示 —— 悬停就能看到完整内容，不占菜单空间。 */
            entry={{ name: entry.name }}
            selected={entry.id === agent}
            onClick={() => {
              setAgent(entry.id)
              setOpen(false)
            }}
          />
        ))}
      </ComposerMenu>
    </div>
  )
}
