import { Monitor, Moon, Sun, type LucideProps } from 'lucide-react'
import { useEffect, useState, useCallback, type ComponentType, type ReactNode } from 'react'
import { AppService, CrewService } from '../bindings/agent-team'
import {
  LOCALE_LABEL,
  LOCALE_OPTIONS,
  SCALE_OPTIONS,
  THEME_OPTIONS,
  type Appearance,
  type FontScale,
  type ThemeMode,
} from './appearance'
import { MorphSelect } from './components/arc/morph-select/morph-select'
import type { SettingsCategory } from './settings-nav'
import { uiCopyFor, type UiLocale } from './ui-copy'

/**
 * 设置页。只负责渲染选中分类的内容，分类导航在侧边栏里。
 *
 * 为什么分类导航放在侧边栏而不是页面内：
 *   Magpie 的做法是把设置项展开在侧边栏的「设置」下面，子项就是分类。
 *   这样设置页内部不需要再开一栏导航 —— 窗口里只有「主侧边栏 + 内容」
 *   两级结构，而不是「主侧边栏 + 设置内导航 + 内容」三级。
 *   导航集中在同一处，用户也不必在两层导航之间来回找。
 *
 * 视觉参照 Magpie 的设置页：
 *   - 顶部用面包屑「设置 / 类别」，不用大标题 + 说明段；
 *     设置页是工具而不是落地页，标题占掉三行高度只会让首屏更挤。
 *   - 一个分组是一张卡片，行与行之间用 0.5px 细线分隔。
 *     之前每行一张独立卡片，视觉上碎成一片，扫读时眼睛要不停跳。
 *   - 控件贴右对齐、尺寸紧凑：设置项的名字是主体，控件是配角。
 *
 * 控件都用原生元素实现，只有语言用了 Arc 的 MorphSelect。
 * 不引入 radix / headlessui：这里的交互只有选中，原生足够。
 */

const THEME_ICON: Record<ThemeMode, ComponentType<LucideProps>> = {
  light: Sun,
  dark: Moon,
  system: Monitor,
}

/** 一行设置：左侧名称 + 说明，右侧控件。 */
function Row({
  name,
  desc,
  control,
}: {
  name: string
  desc?: string
  control?: ReactNode
}) {
  return (
    <div className="settings__row">
      <div className="settings__label">
        <span className="settings__name">{name}</span>
        {desc && <span className="settings__desc">{desc}</span>}
      </div>
      {control}
    </div>
  )
}

/** 一个分组：标题在卡片外，行都在同一张卡片里，靠细线分隔。 */
function Group({ id, title, children }: { id: string; title: string; children: ReactNode }) {
  return (
    <section className="settings__group" aria-labelledby={id}>
      <h2 id={id} className="settings__gl">
        {title}
      </h2>
      <div className="settings__card">{children}</div>
    </section>
  )
}

/** 一组互斥选项，选中项用一块底衬标记。 */
function Seg<T extends string>({
  label,
  options,
  value,
  onChange,
  render,
}: {
  label: string
  options: readonly T[]
  value: T
  onChange: (next: T) => void
  render?: (v: T) => ReactNode
}) {
  return (
    <div className="settings__seg" role="radiogroup" aria-label={label}>
      {options.map((v) => {
        const on = v === value
        return (
          <button
            key={v}
            type="button"
            role="radio"
            aria-checked={on}
            className={`settings__seg-btn${on ? ' on' : ''}`}
            onClick={() => onChange(v)}
          >
            {render ? render(v) : v}
          </button>
        )
      })}
    </div>
  )
}

export default function Settings({
  appearance,
  category,
}: {
  appearance: Appearance
  category: SettingsCategory
}) {
  const { theme, scale, locale, setTheme, setScale, setLocale } = appearance
  const copy = uiCopyFor(locale)
  const t = copy.settings

  const [info, setInfo] = useState<{ version: string; runtime: string; platform: string } | null>(
    null,
  )

  /* ---------- crew 运行时设置 ---------- */
  // 这些值来自 Go 侧，改动立刻回写。不做「保存」按钮：
  // 三个都是即时生效的开关，多一步确认只会让人忘了点。
  const [workdir, setWorkdir] = useState('')
  const [workdirDraft, setWorkdirDraft] = useState('')
  const [workdirError, setWorkdirError] = useState<string | null>(null)
  const [maxParallel, setMaxParallel] = useState(1)
  const [resolveConflicts, setResolveConflicts] = useState(true)
  const [gwUrl, setGwUrl] = useState('')
  const [gwExample, setGwExample] = useState('')

  // 进入 agent 分类时读一次当前值。
  useEffect(() => {
    if (category !== 'agent') return
    CrewService.Env()
      .then((e) => {
        // 生成的类型用 Go 的字段名（大写），这里转成前端习惯的小写。
        const dir = (e as unknown as { Dir?: string })?.Dir ?? ''
        setWorkdir(dir)
        setWorkdirDraft(dir)
      })
      .catch(() => {})
    CrewService.Gateway()
      .then((g) => {
        const info = g as unknown as { URL?: string; Example?: string }
        setGwUrl(info?.URL ?? '')
        setGwExample(info?.Example ?? '')
      })
      .catch(() => {})
  }, [category])

  const applyWorkdir = useCallback(() => {
    const next = workdirDraft.trim()
    if (!next || next === workdir) return
    setWorkdirError(null)
    CrewService.SetWorkDir(next)
      .then(() => {
        setWorkdir(next)
      })
      .catch((err: unknown) => {
        // 目录不存在时保留草稿，让用户改，而不是把它重置掉 ——
        // 重置会让人以为自己没输入过。
        setWorkdirError(String(err))
      })
  }, [workdir, workdirDraft])

  // 关于页的版本信息来自 Go 侧，进入该分类时才拉取，避免每次打开设置都多一次 IPC
  useEffect(() => {
    if (category !== 'about' || info) return
    AppService.GetInfo()
      .then((v) => {
        if (!v) return
        setInfo({
          version: v.appVersion ?? '—',
          runtime: `${v.wails ?? '—'} · ${v.goVersion ?? '—'}`,
          platform: v.platform ?? '—',
        })
      })
      .catch(() => setInfo({ version: '—', runtime: '—', platform: '—' }))
  }, [category, info])

  const themeLabel: Record<ThemeMode, string> = {
    light: t.themeLight,
    dark: t.themeDark,
    system: t.themeSystem,
  }

  const scaleLabel: Record<FontScale, string> = {
    small: t.scaleSmall,
    medium: t.scaleMedium,
    large: t.scaleLarge,
  }

  return (
    <div className="settings">
      <div className="settings__pane">
        <div className="settings__inner">
          {/* 面包屑：告诉用户「在设置的哪一层」，比大标题省两行高度 */}
          <div className="settings__crumb">
            <span>{copy.nav.settings}</span>
            <span className="settings__crumb-sep" aria-hidden="true">
              /
            </span>
            <span className="settings__crumb-cur">{t.categories[category]}</span>
          </div>

          {category === 'general' && (
            <div id="settings-panel-general" role="tabpanel">
              {/* 语言、界面、启动都是「应用长什么样、说什么话」，
                  放在同一页比拆成两页更省事 —— 用户调完主题想改语言，
                  不用再切一次导航。 */}
              <Group id="settings-language" title={t.languageGroup}>
                <Row
                  name={t.languageName}
                  desc={t.languageDesc}
                  control={
                    <MorphSelect
                      label={t.languageName}
                      hideLabel
                      items={LOCALE_OPTIONS.map((value: UiLocale) => ({
                        value,
                        label: LOCALE_LABEL[value],
                      }))}
                      value={locale}
                      onValueChange={(next) => setLocale(next as UiLocale)}
                      align="end"
                      panelWidth={180}
                    />
                  }
                />
              </Group>

              <Group id="settings-interface" title={t.interfaceGroup}>
                <Row
                  name={t.themeName}
                  desc={t.themeDesc}
                  control={
                    <Seg
                      label={t.themeName}
                      options={THEME_OPTIONS}
                      value={theme}
                      onChange={setTheme}
                      render={(v) => {
                        const Icon = THEME_ICON[v]
                        return (
                          <>
                            <Icon size={13} strokeWidth={1.7} aria-hidden="true" />
                            <span>{themeLabel[v]}</span>
                          </>
                        )
                      }}
                    />
                  }
                />

                <Row
                  name={t.scaleName}
                  desc={t.scaleDesc}
                  control={
                    <Seg
                      label={t.scaleName}
                      options={SCALE_OPTIONS}
                      value={scale}
                      onChange={setScale}
                      render={(v) => scaleLabel[v]}
                    />
                  }
                />
              </Group>

              <p className="settings__foot">{t.appearanceFootnote}</p>

              <Group id="settings-startup" title={t.startupGroup}>
                <Row
                  name={t.launchAtLoginName}
                  desc={t.launchAtLoginDesc}
                  control={<span className="settings__pending">{t.comingSoon}</span>}
                />
              </Group>
            </div>
          )}

          {category === 'agent' && (
            <div id="settings-panel-agent" role="tabpanel">
              <Group id="settings-workdir" title="工作目录">
                <Row
                  name="项目目录"
                  desc="crew 在这个目录里跑。每个节点会在它下面建独立的工作区。"
                  control={
                    <span className="settings__value settings__value--path" title={workdir}>
                      {workdir || '—'}
                    </span>
                  }
                />
                <Row
                  name="切换目录"
                  desc="填写一个已存在的目录路径。改动会在下一次新建运行时生效。"
                  control={
                    <input
                      className="settings__input"
                      value={workdirDraft}
                      onChange={(e) => setWorkdirDraft(e.target.value)}
                      onBlur={applyWorkdir}
                      onKeyDown={(e) => {
                        if (e.key === 'Enter') applyWorkdir()
                      }}
                      placeholder="D:\path\to\your\project"
                    />
                  }
                />
                {workdirError ? (
                  <Row
                    name=""
                    desc=""
                    control={<span className="settings__error">{workdirError}</span>}
                  />
                ) : null}
              </Group>

              <Group id="settings-gateway" title="外部发起">
                <Row
                  name="网关地址"
                  desc="从终端、脚本或编辑器发起运行。给了 tasks 就直接跑，没给就让 planner 拆解。"
                  control={
                    <span className="settings__value settings__value--path" title={gwUrl}>
                      {gwUrl || '未启动'}
                    </span>
                  }
                />
                {gwExample ? (
                  <Row
                    name="示例"
                    desc=""
                    control={<code className="settings__code">{gwExample}</code>}
                  />
                ) : null}
              </Group>

              <Group id="settings-concurrency" title={t.concurrencyGroup}>
                <Row
                  name={t.concurrencyName}
                  desc="同时执行的节点数上限。并行只在写集不相交时安全，所以默认串行。"
                  control={
                    <Seg
                      label={t.concurrencyName}
                      value={String(maxParallel)}
                      options={['1', '2', '3', '4']}
                      onChange={(v) => {
                        const n = Number(v)
                        setMaxParallel(n)
                        CrewService.SetMaxParallel(n).catch(() => {})
                      }}
                      render={(v) => (v === '1' ? '串行' : v)}
                    />
                  }
                />
              </Group>

              <Group id="settings-conflict" title="冲突处理">
                <Row
                  name="让 agent 试解冲突"
                  desc="合并冲突时先让 agent 试一次。结果必须通过「两侧内容存活」和「验证命令」两道检查，否则退回人工。"
                  control={
                    <Seg
                      label="让 agent 试解冲突"
                      value={resolveConflicts ? 'on' : 'off'}
                      options={['on', 'off'] as const}
                      onChange={(v) => {
                        const on = v === 'on'
                        setResolveConflicts(on)
                        CrewService.SetResolveConflicts(on).catch(() => {})
                      }}
                      render={(v) => (v === 'on' ? '开启' : '关闭')}
                    />
                  }
                />
              </Group>
            </div>
          )}

          {category === 'shortcuts' && (
            <div id="settings-panel-shortcuts" role="tabpanel">
              <Group id="settings-shortcut-dev" title={t.shortcutGroup}>
                <Row
                  name={t.shortcutDevTools}
                  desc={t.shortcutDevToolsDesc}
                  control={
                    <span className="settings__keys">
                      <kbd className="settings__kbd">F12</kbd>
                      <span className="settings__kbd-sep">/</span>
                      <kbd className="settings__kbd">Ctrl</kbd>
                      <span className="settings__kbd-sep">+</span>
                      <kbd className="settings__kbd">Shift</kbd>
                      <span className="settings__kbd-sep">+</span>
                      <kbd className="settings__kbd">I</kbd>
                    </span>
                  }
                />
              </Group>
            </div>
          )}

          {category === 'about' && (
            <div id="settings-panel-about" role="tabpanel">
              <Group id="settings-about" title={t.aboutGroup}>
                <Row
                  name={t.aboutVersion}
                  control={<span className="settings__value">{info?.version ?? t.aboutLoading}</span>}
                />
                <Row
                  name={t.aboutRuntime}
                  control={<span className="settings__value">{info?.runtime ?? t.aboutLoading}</span>}
                />
                <Row
                  name={t.aboutPlatform}
                  control={
                    <span className="settings__value">{info?.platform ?? t.aboutLoading}</span>
                  }
                />
              </Group>
            </div>
          )}
        </div>
      </div>
    </div>
  )
}
