import { useCallback, useEffect, useState } from 'react'
import { flushSync } from 'react-dom'
import { Events } from '@wailsio/runtime'
import { CrewService } from '../bindings/agent-team'
import { AgentCrew, type CrewAgent, type CrewProject, type CrewRunAction, type CrewSteerAction } from './components/ui/agent-crew'
import { useAppearance } from './appearance'
import Chat from './Chat'
import { navMorph } from './navmorph'
import type { SectionId } from './NavList'
import Settings from './Settings'
import type { SettingsCategory } from './settings-nav'
import Sidebar, { useSidebarCollapsed } from './Sidebar'
import TitleBar from './TitleBar'
import { uiCopyFor } from './ui-copy'

/** Go 侧在节点状态变化时广播的事件名，见 crewservice.go 的 emitUpdate。 */
const CREW_UPDATE = 'anser:crew:update'

export default function App() {
  const [section, setSection] = useState<SectionId>('crew')
  // 设置分类的状态放在这里：侧边栏负责渲染分类导航，Settings 负责渲染内容，
  // 两边都要读同一个值，所以只能提到共同的父级。
  const [settingsCategory, setSettingsCategory] = useState<SettingsCategory>('general')
  // 设置子项是否展开。必须和 section 分开：
  //   - 点「设置」= 进入设置并展开
  //   - 再点一次 = 只收起子项，仍留在设置页
  // 如果直接用 section === 'settings' 判断，第二次点击就没法收起了。
  const [settingsOpen, setSettingsOpen] = useState(false)
  const [collapsed, toggleCollapsedRaw] = useSidebarCollapsed()
  const [root, setRoot] = useState<CrewAgent | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [steerError, setSteerError] = useState<string | null>(null)
  const [projects, setProjects] = useState<CrewProject[]>([])
  const [project, setProject] = useState('')
  const appearance = useAppearance()
  const copy = uiCopyFor(appearance.locale)

  // 侧边栏的展开/收起用 View Transition 包住：
  // 导航项从左侧纵向列表飞进顶部标签条（或反向）。
  // startViewTransition 的回调必须同步完成 DOM 变更，
  // 而 React 的 setState 是异步的，所以用 flushSync 强制同步提交。
  //
  // 设置分类的展开状态要跟着两种形态调整：
  //   收起 → 分类变成从顶部标签弹出的浮层，会盖住内容，所以先关掉。
  //          留着的话收起动画一结束就会凭空弹出一个面板。
  //   展开 → 分类回到侧边栏里常驻显示，不遮挡任何东西。
  //          如果当前就在设置页，直接展开，省掉一次点击。
  // 判断用的是变更前的 collapsed：为 true 表示这次是展开。
  const toggleCollapsed = useCallback(() => {
    navMorph(() => {
      flushSync(() => {
        toggleCollapsedRaw()
        setSettingsOpen(collapsed && section === 'settings')
      })
    })
  }, [collapsed, section, toggleCollapsedRaw])

  // 主题由 useAppearance 统一管理：它把解析后的明暗写成 <html class="dark">，
  // 这里不再干预，否则会把手动选的深色覆盖掉。

  // 主导航的点击。点「设置」时顺带展开它的子项 ——
  // 用户点了设置却看不到分类列表，还得再点一次箭头，多一步。
  // 点其他页则收起子项，避免离开后侧边栏还留着展开的残留。
  const selectSection = useCallback((id: SectionId) => {
    setSection(id)
    setSettingsOpen(id === 'settings')
  }, [])

  // 从 Go 拉取 crew 树。CrewService.Snapshot 的返回类型由 bindings 生成，
  // 其字段与组件要求的 CrewAgent 一一对应，可直接交给 AgentCrew 渲染。
  // 传入项目 ID：不同项目返回不同的树，切换器才有实际意义。
  const load = useCallback((projectID?: string) => {
    CrewService.Snapshot(projectID ?? '')
      .then((tree) => {
        setRoot(tree as unknown as CrewAgent)
        setError(null)
      })
      .catch((err: unknown) => setError(String(err)))
  }, [])

  // 项目列表。启动时拉一次；新建运行之后要重拉，
  // 因为新的运行会作为一个项目出现。
  const refreshProjects = useCallback(() => {
    CrewService.Projects()
      .then((list) => {
        // 生成类型是 CrewProject[] | null，空值按空列表处理
        const items = (list ?? []) as unknown as CrewProject[]
        setProjects(items)
        // 默认选中第一个，与 Go 侧 NewCrewService 的 active 初值一致
        setProject((p) => p || (items[0]?.id ?? ''))
      })
      .catch((err: unknown) => setError(String(err)))
  }, [])

  useEffect(() => {
    refreshProjects()
  }, [refreshProjects])

  useEffect(() => {
    load(project || undefined)
  }, [load, project])

  // 订阅 crew 运行时的实时更新。
  //
  // Go 侧在每次节点状态变化时推一条 anser:crew:update，带着整棵树。
  // 这里只接收当前打开的那个项目 —— 其他项目的事件丢掉，
  // 否则后台跑着的运行会把用户正在看的树刷掉。
  //
  // 不轮询 Snapshot：一轮运行可能每秒变化十几次，
  // 轮询要么太慢（状态滞后）要么太费（空转 IPC）。
  useEffect(() => {
    const off = Events.On(CREW_UPDATE, (ev) => {
      const d = ev.data as { project?: string; tree?: CrewAgent }
      if (!d?.tree) return
      // project 为空时是首次加载，接受；否则只收当前项目的。
      if (d.project && project && d.project !== project) return
      setRoot(d.tree)
      setError(null)
    })
    return () => off()
  }, [project])

  // 切换项目：清掉旧树，避免新树到达前还显示上一个项目的内容
  const handleProjectChange = useCallback(
    (id: string) => {
      if (id === project) return
      setRoot(null)
      setProject(id)
    },
    [project],
  )

  // 前端操作回传给 Go。返回的 Promise 被拒绝时，组件会在面板里就地显示错误，
  // 所以这里把 Go 侧的失败转成 throw。
  const handleSteer = useCallback(
    async (agent: CrewAgent, action: CrewSteerAction, message?: string) => {
      setSteerError(null)
      try {
        await CrewService.Steer(agent.id, action, message ?? '')
        // 操作后重新拉取，让界面反映最新状态
        load(project || undefined)
      } catch (err: unknown) {
        const text = String(err)
        setSteerError(text)
        throw err
      }
    },
    [load, project],
  )

  // 接受 / 丢弃这次运行的合并结果。
  //
  // 这两个动作会改用户的仓库，所以不吞错误：Go 侧拒绝时
  // （工作区脏、detached HEAD 等）把原因原样抛给组件，
  // 显示在运行条旁边，而不是只在控制台留一行。
  const handleRunAction = useCallback(
    async (action: CrewRunAction) => {
      try {
        if (action === 'accept') {
          await CrewService.Accept(project || '')
        } else {
          await CrewService.Discard(project || '')
        }
        load(project || undefined)
      } catch (err: unknown) {
        // 重新拉一次：状态可能因为外部操作变了，界面应当跟上
        load(project || undefined)
        throw err
      }
    },
    [load, project],
  )

  // 各功能区的内容。目前 crew、chat 和 settings 已实现，其余是占位。
  const renderSection = () => {
    if (section === 'settings') {
      return <Settings appearance={appearance} category={settingsCategory} />
    }

    if (section === 'chat') {
      return <Chat copy={copy} />
    }

    if (section !== 'crew') {
      return (
        <div className="placeholder">
          {copy.notImplemented(copy.nav[section])}
        </div>
      )
    }

    if (error) {
      return (
        <div className="boot boot--error">
          <h1>{copy.loadFailed}</h1>
          <p>{error}</p>
          <button onClick={() => load(project || undefined)}>{copy.retry}</button>
        </div>
      )
    }

    if (!root) {
      return <div className="boot">{copy.loadingCrew}</div>
    }

    return (
      <>
        <AgentCrew
          root={root}
          locale={appearance.locale}
          title="Anser"
          projects={projects}
          project={project}
          onProjectChange={handleProjectChange}
          onSteer={handleSteer}
          onRunAction={handleRunAction}
        />
        {steerError && (
          <div className="crew-shell__error" role="alert">
            {copy.steerFailed}：{steerError}
          </div>
        )}
      </>
    )
  }

  // 无边框窗口下系统标题栏已移除，TitleBar 必须始终渲染，
  // 否则窗口既不能拖动也不能关闭。
  //
  // 布局参照 Magpie：侧边栏占满窗口高度，从最顶部开始，
  // 标题栏只覆盖右侧内容区；侧边栏自己的 .side-top 承担左侧拖动区。
  return (
    <div className="window">
      <Sidebar
        active={section}
        onSelect={selectSection}
        collapsed={collapsed}
        onToggleCollapse={toggleCollapsed}
        copy={copy}
        settingsCategory={settingsCategory}
        onSelectSettingsCategory={setSettingsCategory}
        settingsOpen={settingsOpen}
        onToggleSettings={() => setSettingsOpen((v) => !v)}
      />
      <div className="app-main">
        <TitleBar
          active={section}
          onSelect={selectSection}
          collapsed={collapsed}
          onToggleCollapse={toggleCollapsed}
          copy={copy}
          settingsCategory={settingsCategory}
          onSelectSettingsCategory={setSettingsCategory}
          settingsOpen={settingsOpen}
          onToggleSettings={() => setSettingsOpen((v) => !v)}
        />
        <div className="content">
          <div className="crew-shell">{renderSection()}</div>
        </div>
      </div>
    </div>
  )
}
