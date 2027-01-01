import { useMemo } from 'react'
import type { CrewRunRecord } from '../../../bindings/anser/models'
import { MorphSelect, type MorphSelectItem } from '../arc/morph-select/morph-select'

/**
 * Run history selector shown to the left of the Run button.
 *
 * Uses the same MorphSelect component and visual treatment as the project switcher.
 * Options are numbered chronologically (第1次运行 / 第2次运行 ...) so old rounds stay
 * selectable even while a newer round is running or archived.
 */
export function CrewRunSwitcher({
  runs = [],
  activeRunID = '',
  locale,
  onSelectRun,
  onAddRun,
  addRunDisabled = false,
}: {
  runs?: readonly CrewRunRecord[]
  activeRunID?: string
  locale: string
  onSelectRun?: (runID: string) => void | Promise<void>
  onAddRun?: () => void | Promise<void>
  addRunDisabled?: boolean
}) {
  const zh = locale === 'zh'

  const { items, selected } = useMemo(() => {
    const orderedByTime = [...runs].sort(
      (a, b) =>
        (a.started ?? 0) - (b.started ?? 0) ||
        String(a.id).localeCompare(String(b.id)),
    )
    const ordinalById = new Map(
      orderedByTime.map((run, index) => [run.id, index + 1]),
    )
    const list: MorphSelectItem[] = runs.map((run) => {
      const ordinal = ordinalById.get(run.id) ?? 0
      const status = (run.status ?? '').trim()
      return {
        value: run.id,
        label: ordinal > 0
          ? zh
            ? `第${ordinal}次运行`
            : `Run ${ordinal}`
          : run.id,
        icon: (
          <span
            className="crew-run-dot"
            data-status={status || 'idle'}
            aria-hidden="true"
          />
        ),
        keywords: `${run.id} ${run.goal ?? ''} ${run.status ?? ''}`,
      }
    })
    const active =
      runs.find((run) => run.id === activeRunID)?.id ?? runs[0]?.id ?? ''
    return { items: list, selected: active }
  }, [runs, activeRunID, zh])

  if (!onSelectRun || items.length === 0) return null

  return (
    <div className="crew-switch crew-run-switch">
      <MorphSelect
        label={zh ? '运行记录' : 'Run history'}
        hideLabel
        items={items}
        value={selected}
        onValueChange={(next) => {
          if (!next || next === selected) return
          void Promise.resolve(onSelectRun(next)).catch(() => {})
        }}
        panelWidth={232}
        maxListHeight={296}
        closedRadius={8}
        openRadius={12}
        footerAction={
          onAddRun
            ? {
                label: zh ? '新增运行' : 'New run',
                disabled: addRunDisabled,
                onClick: () => {
                  void Promise.resolve(onAddRun()).catch(() => {})
                },
              }
            : undefined
        }
      />
    </div>
  )
}
