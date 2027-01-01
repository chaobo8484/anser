import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type KeyboardEvent as ReactKeyboardEvent,
} from 'react'
import {
  Check,
  FolderClosed,
  FolderPlus,
  GitBranch,
  Laptop,
} from 'lucide-react'
import { Popover as PopoverPrimitive } from '@base-ui/react/popover'
import { WorkspaceService } from '../../../../bindings/anser'
import { ArcTooltip, ArcTooltipProvider } from '../../arc/tooltip/tooltip'
import type {
  WorkspaceGitBranch,
  WorkspaceGitInfo,
  WorkspaceItem,
} from '../../../../bindings/anser/models'
import {
  announceWorkspaceChanged,
  WORKSPACE_CHANGED_EVENT,
} from '../../../workspace-events'

/**
 * Workspace selector.
 *
 * The current workspace shows as a pill button above the composer (workspace-bar__item on);
 * clicking it opens a dropdown with previously selected workspaces and "Add workspace".
 * Other workspace tabs stay on the rail; click to switch directly.
 */
export function WorkspaceBar() {
  const [items, setItems] = useState<WorkspaceItem[]>([])
  const [gitInfo, setGitInfo] = useState<WorkspaceGitInfo | null>(null)
  const [busy, setBusy] = useState(false)
  const [open, setOpen] = useState(false)
  const popupRef = useRef<HTMLDivElement | null>(null)
  const [gitOpen, setGitOpen] = useState(false)
  const [gitBranches, setGitBranches] = useState<WorkspaceGitBranch[]>([])
  const [gitBusy, setGitBusy] = useState(false)
  const [gitError, setGitError] = useState('')

  const refresh = useCallback(() => {
    WorkspaceService.List()
      .then((list) => setItems((list ?? []) as unknown as WorkspaceItem[]))
      .catch(() => setItems([]))
  }, [])

  const refreshGit = useCallback(() => {
    WorkspaceService.GitInfo()
      .then((info) =>
        setGitInfo((info ?? null) as unknown as WorkspaceGitInfo | null),
      )
      .catch(() => setGitInfo(null))
  }, [])

  const refreshBranches = useCallback(() => {
    WorkspaceService.GitBranches()
      .then((list) =>
        setGitBranches((list ?? []) as unknown as WorkspaceGitBranch[]),
      )
      .catch(() => setGitBranches([]))
  }, [])

  useEffect(() => {
    refresh()
    refreshGit()
  }, [refresh, refreshGit])

  useEffect(() => {
    if (!gitOpen) return
    setGitError('')
    refreshBranches()
  }, [gitOpen, refreshBranches])

  // When another page switches workspace, sync-refresh the current item and history list here.
  useEffect(() => {
    const onChanged = () => {
      refresh()
      refreshGit()
    }
    window.addEventListener(WORKSPACE_CHANGED_EVENT, onChanged)
    return () => window.removeEventListener(WORKSPACE_CHANGED_EVENT, onChanged)
  }, [refresh, refreshGit])

  // Branch or dirty state may change outside Anser (terminal, git GUI); resync on focus.
  useEffect(() => {
    const onFocus = () => refreshGit()
    window.addEventListener('focus', onFocus)
    return () => window.removeEventListener('focus', onFocus)
  }, [refreshGit])

  useEffect(() => {
    if (!open) return
    // After opening, focus the first selectable item so keyboard can navigate up/down directly.
    const t = window.setTimeout(() => {
      const first = popupRef.current?.querySelector<HTMLButtonElement>(
        'button:not(:disabled)',
      )
      first?.focus()
    }, 0)
    return () => window.clearTimeout(t)
  }, [open])

  /** Pick a local directory and open it as a new workspace */
  const browse = useCallback(() => {
    if (busy) return
    setOpen(false)
    setBusy(true)
    WorkspaceService.PickDirectory()
      .then((path) => {
        // Cancel returns an empty string, not a failure — ignore silently.
        if (!path) return
        return WorkspaceService.Open(path).then(() =>
          announceWorkspaceChanged(path),
        )
      })
      // Silently handle failures: don't pop system errors in the UI.
      .catch(() => {})
      .finally(() => setBusy(false))
  }, [busy])

  /** Switch to the selected historical workspace */
  const switchTo = useCallback(
    (item: WorkspaceItem) => {
      if (busy || item.missing) return
      setOpen(false)
      if (item.current) return
      setBusy(true)
      WorkspaceService.Open(item.path)
        .then(() => {
          announceWorkspaceChanged(item.path)
        })
        .catch(() => {})
        .finally(() => setBusy(false))
    },
    [busy],
  )

  /** Switch the workspace to another local Git branch */
  const switchBranch = useCallback(
    (name: string) => {
      if (gitBusy) return
      setGitBusy(true)
      setGitError('')
      WorkspaceService.CheckoutGitBranch(name)
        .then(() => {
          setGitOpen(false)
          refreshGit()
        })
        .catch((err: unknown) => {
          setGitError(
            err instanceof Error && err.message
              ? err.message
              : '切换分支失败',
          )
          refreshBranches()
        })
        .finally(() => setGitBusy(false))
    },
    [gitBusy, refreshBranches, refreshGit],
  )

  const current = items.find((item) => item.current) ?? items[0] ?? null
  // The default workspace is pinned to the top of the switcher regardless of current/recent order.
  const orderedItems = [...items].sort(
    (a, b) =>
      Number(b.name === '默认工作区') - Number(a.name === '默认工作区'),
  )
  const gitBranch =
    gitInfo?.isGit && gitInfo.branch
      ? gitInfo.branch
      : gitInfo?.isGit && gitInfo.detached
        ? 'HEAD'
        : ''
  const gitTitle =
    gitInfo?.isGit && gitBranch
      ? `Git ${gitInfo.detached ? '提交' : '分支'}：${gitBranch}${
          gitInfo.dirty
            ? ` · ${gitInfo.changedFiles ?? 1} 处未提交更改`
            : ' · 工作区干净'
        }`
      : ''
  const workspaceTip = current ? (
    <span className="workspace-bar__tip">
      <span className="workspace-bar__tip-title">
        {current.missing ? '目录不存在' : current.name}
      </span>
      <span className="workspace-bar__tip-detail">{current.path}</span>
      {gitTitle ? (
        <span className="workspace-bar__tip-detail">{gitTitle}</span>
      ) : null}
      {!current.missing ? (
        <span className="workspace-bar__tip-hint">
          点击选择或新增工作区
        </span>
      ) : null}
    </span>
  ) : (
    '默认工作区'
  )

  const onPopupKeyDown = (e: ReactKeyboardEvent<HTMLDivElement>) => {
    if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return
    const buttons = Array.from(
      e.currentTarget.querySelectorAll<HTMLButtonElement>(
        '.workspace-select__item:not(:disabled)',
      ),
    )
    if (buttons.length === 0) return
    e.preventDefault()
    const index = buttons.indexOf(document.activeElement as HTMLButtonElement)
    const next =
      e.key === 'ArrowDown'
        ? (index + 1) % buttons.length
        : (index - 1 + buttons.length) % buttons.length
    buttons[next]?.focus()
  }

  const renderIcon = (item: WorkspaceItem) =>
    item.name === 'This computer' || item.name === '默认工作区' ? (
      <Laptop className="workspace-select__item-icon" aria-hidden="true" />
    ) : (
      <FolderClosed className="workspace-select__item-icon" aria-hidden="true" />
    )

  return (
    <ArcTooltipProvider>
    <div className="workspace-bar">
      <div className="workspace-bar__rail" aria-label="工作区">
        {current ? (
          <>
            <PopoverPrimitive.Root
              open={open}
              onOpenChange={(next) => {
                if (!busy) setOpen(next)
              }}
            >
              <ArcTooltip content={workspaceTip} side="top">
                <PopoverPrimitive.Trigger
                  render={
                    <button
                      type="button"
                      className={`workspace-bar__item on${
                        current.missing ? ' missing' : ''
                      }`}
                      aria-label={`当前工作区：${current.name}${
                        gitBranch
                          ? `，Git${gitInfo?.detached ? '提交' : '分支'} ${gitBranch}`
                          : ''
                      }，点击选择或新增工作区`}
                      disabled={busy || current.missing}
                    >
                      {renderIcon(current)}
                      <span className="workspace-bar__name">{current.name}</span>
                    </button>
                  }
                />
              </ArcTooltip>
              <PopoverPrimitive.Portal>
                <PopoverPrimitive.Positioner
                  side="top"
                  align="start"
                  sideOffset={10}
                  className="workspace-select__positioner"
                >
                  <PopoverPrimitive.Popup
                    ref={popupRef}
                    className="workspace-select__popup"
                    role="dialog"
                    aria-label="选择或新增工作区"
                    onKeyDown={onPopupKeyDown}
                  >
                    <div className="workspace-select__label">工作区</div>
                    <div className="workspace-select__list quiet-scrollbar">
                      {orderedItems.map((entry) => (
                        <ArcTooltip
                          key={entry.path}
                          content={entry.path}
                          side="top"
                        >
                          <button
                            type="button"
                            className={`workspace-select__item${
                              entry.current ? ' current' : ''
                            }${entry.missing ? ' missing' : ''}`}
                            aria-current={entry.current ? 'true' : undefined}
                            aria-selected={entry.current || undefined}
                            disabled={entry.missing || busy}
                            onClick={() => switchTo(entry)}
                          >
                            {renderIcon(entry)}
                            <span className="workspace-select__item-body">
                              <span className="workspace-select__item-name">
                                {entry.name}
                              </span>
                            </span>
                            {entry.current && (
                              <Check
                                className="workspace-select__check"
                                aria-hidden="true"
                              />
                            )}
                          </button>
                        </ArcTooltip>
                      ))}
                    </div>
                    <div className="workspace-select__separator" />
                    <ArcTooltip
                      content="选择一个本地目录作为工作区"
                      side="top"
                    >
                      <button
                        type="button"
                        className="workspace-select__item workspace-select__item--add"
                        disabled={busy}
                        onClick={browse}
                      >
                        <FolderPlus
                          className="workspace-select__item-icon workspace-select__add-icon"
                          aria-hidden="true"
                        />
                        <span className="workspace-select__item-body">
                          <span className="workspace-select__item-name">
                            新增工作区…
                          </span>
                        </span>
                      </button>
                    </ArcTooltip>
                  </PopoverPrimitive.Popup>
                </PopoverPrimitive.Positioner>
              </PopoverPrimitive.Portal>
            </PopoverPrimitive.Root>
            {gitBranch ? (
              <PopoverPrimitive.Root
                open={gitOpen}
                onOpenChange={(next) => {
                  if (!gitBusy) setGitOpen(next)
                }}
              >
                <ArcTooltip content={gitTitle} side="top">
                  <PopoverPrimitive.Trigger
                    render={
                      <button
                        type="button"
                        className="workspace-bar__item on workspace-bar__git"
                        aria-label={`Git ${gitInfo?.detached ? '提交' : '分支'}：${gitBranch}，点击查看分支`}
                        disabled={gitBusy}
                      >
                        <GitBranch
                          className="workspace-bar__git-icon"
                          aria-hidden="true"
                        />
                        <span className="workspace-bar__git-branch">
                          {gitBranch}
                        </span>
                        {gitInfo?.dirty ? (
                          <span
                            className="workspace-bar__git-dirty"
                            aria-hidden="true"
                          />
                        ) : null}
                      </button>
                    }
                  />
                </ArcTooltip>
                <PopoverPrimitive.Portal>
                  <PopoverPrimitive.Positioner
                    side="top"
                    align="start"
                    sideOffset={6}
                    className="workspace-select__positioner"
                  >
                    <PopoverPrimitive.Popup
                      className="workspace-select__popup"
                      role="dialog"
                      aria-label="Git 分支"
                    >
                      <div className="workspace-select__label">Git 分支</div>
                      <div className="workspace-select__list quiet-scrollbar">
                        {gitBranches.length === 0 ? (
                          <div className="workspace-git__empty">
                            没有本地分支
                          </div>
                        ) : (
                          gitBranches.map((branch) => (
                            <button
                              key={branch.name}
                              type="button"
                              className={`workspace-select__item${
                                branch.current ? ' current' : ''
                              }`}
                              aria-current={
                                branch.current ? 'true' : undefined
                              }
                              disabled={gitBusy}
                              onClick={() => {
                                if (branch.current) {
                                  setGitOpen(false)
                                  return
                                }
                                switchBranch(branch.name)
                              }}
                            >
                              <GitBranch
                                className="workspace-select__item-icon"
                                aria-hidden="true"
                              />
                              <span className="workspace-select__item-body">
                                <span className="workspace-select__item-name">
                                  {branch.name}
                                </span>
                              </span>
                              {branch.current && (
                                <Check
                                  className="workspace-select__check"
                                  aria-hidden="true"
                                />
                              )}
                            </button>
                          ))
                        )}
                      </div>
                      {gitError ? (
                        <div className="workspace-git__error" role="alert">
                          {gitError}
                        </div>
                      ) : null}
                    </PopoverPrimitive.Popup>
                  </PopoverPrimitive.Positioner>
                </PopoverPrimitive.Portal>
              </PopoverPrimitive.Root>
            ) : null}
          </>
        ) : (
          <ArcTooltip content={workspaceTip} side="top">
            <button
              type="button"
              className="workspace-bar__item on"
              onClick={browse}
              disabled={busy}
              aria-label="默认工作区，点击选择或新增工作区"
            >
              <Laptop className="workspace-bar__icon" aria-hidden="true" />
              <span className="workspace-bar__name">默认工作区</span>
            </button>
          </ArcTooltip>
        )}
      </div>
    </div>
    </ArcTooltipProvider>
  )
}
