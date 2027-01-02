import {
  memo,
  useCallback,
  useEffect,
  useState,
  type CSSProperties,
  type PointerEvent as ReactPointerEvent,
} from 'react'
import { Check, FolderOpen, GitBranch, Pencil, Trash2 } from 'lucide-react'
import { Popover as PopoverPrimitive } from '@base-ui/react/popover'
import { WorkspaceService } from '../../bindings/anser'
import type { WorkspaceGitBranch, WorkspaceGitInfo } from '../../bindings/anser/models'
import { ArcTooltip, ArcTooltipProvider } from '../components/arc/tooltip/tooltip'
import { HoldToConfirmIconButton } from '../components/arc/hold-to-confirm/hold-to-confirm'
import { usePresence } from '../shared/use-presence'
import type {
  CanvasResizeDir,
  CanvasWorkspaceNode as WorkspaceNode,
} from './canvas-nodes'

export interface CanvasWorkspaceLabels {
  workspacePickPath: string
  workspaceChoosePath: string
  delete: string
  deleteHint: string
}

interface Props {
  node: WorkspaceNode
  selected: boolean
  single: boolean
  resizing: boolean
  labels: CanvasWorkspaceLabels
  onSelect: () => void
  onPickPath: () => void
  onDelete: () => void
  onNodePointerDown: (e: ReactPointerEvent<HTMLDivElement>) => void
  onNodePointerMove: (e: ReactPointerEvent<HTMLDivElement>) => void
  onNodePointerUp: (e: ReactPointerEvent<HTMLDivElement>) => void
  onResizeStart: (e: ReactPointerEvent<HTMLDivElement>, dir: CanvasResizeDir) => void
}

const HANDLES: CanvasResizeDir[] = ['n', 's', 'e', 'w', 'ne', 'nw', 'se', 'sw']

function workspaceName(path: string): string {
  const clean = path.replace(/[\\/]+$/, '')
  if (!clean) return path
  const idx = Math.max(clean.lastIndexOf('\\'), clean.lastIndexOf('/'))
  return idx >= 0 && idx < clean.length - 1 ? clean.slice(idx + 1) : clean
}

/**
 * A workspace is a labelled rectangle on the canvas bound to a filesystem path.
 * The interior is transparent to pointer events so nodes can still be placed,
 * selected and dragged inside it; the label, border strips and resize handles
 * are what select, drag and resize the workspace itself.
 */
function CanvasWorkspaceNode({
  node,
  selected,
  single,
  resizing,
  labels,
  onSelect,
  onPickPath,
  onDelete,
  onNodePointerDown,
  onNodePointerMove,
  onNodePointerUp,
  onResizeStart,
}: Props) {
  const toolPresence = usePresence(selected && single, 180)
  const [gitInfo, setGitInfo] = useState<WorkspaceGitInfo | null>(null)
  const [gitOpen, setGitOpen] = useState(false)
  const [gitBranches, setGitBranches] = useState<WorkspaceGitBranch[]>([])
  const [gitBusy, setGitBusy] = useState(false)
  const [gitError, setGitError] = useState('')

  const reloadGitInfo = useCallback(() => {
    const path = node.path.trim()
    if (!path) {
      setGitInfo(null)
      return
    }
    WorkspaceService.GitInfoFor(path)
      .then((info) => {
        const next = (info ?? null) as unknown as WorkspaceGitInfo | null
        setGitInfo(next && next.isGit ? next : null)
      })
      .catch(() => setGitInfo(null))
  }, [node.path])

  useEffect(() => {
    reloadGitInfo()
    const refresh = () => reloadGitInfo()
    window.addEventListener('focus', refresh)
    return () => window.removeEventListener('focus', refresh)
  }, [reloadGitInfo, selected])

  useEffect(() => {
    setGitOpen(false)
    setGitBranches([])
    setGitError('')
  }, [node.path])

  useEffect(() => {
    if (!gitOpen) return
    const path = node.path.trim()
    if (!path) return
    let alive = true
    setGitError('')
    WorkspaceService.GitBranchesFor(path)
      .then((list) => {
        if (!alive) return
        setGitBranches((list ?? []) as unknown as WorkspaceGitBranch[])
      })
      .catch(() => {
        if (alive) setGitBranches([])
      })
    return () => {
      alive = false
    }
  }, [gitOpen, node.path])

  const gitBranch = gitInfo?.isGit
    ? gitInfo.branch || (gitInfo.detached ? 'HEAD' : '')
    : ''
  const gitTitle =
    gitBranch && gitInfo
      ? `Git ${gitInfo.detached ? '提交' : '分支'}：${gitBranch}${
          gitInfo.dirty
            ? ` · ${gitInfo.changedFiles ?? 1} 处未提交更改`
            : ' · 工作区干净'
        }`
      : ''

  const switchBranch = useCallback(
    (name: string) => {
      if (gitBusy) return
      const path = node.path.trim()
      if (!path) return
      if (name === gitBranch) {
        setGitOpen(false)
        return
      }
      setGitBusy(true)
      setGitError('')
      WorkspaceService.CheckoutGitBranchFor(path, name)
        .then(() => {
          setGitOpen(false)
          reloadGitInfo()
        })
        .catch((err: unknown) => {
          setGitError(
            err instanceof Error && err.message ? err.message : '切换分支失败',
          )
        })
        .finally(() => setGitBusy(false))
    },
    [gitBranch, gitBusy, node.path, reloadGitInfo],
  )

  const style = {
    transform: `translate(${node.x}px, ${node.y}px)`,
    width: `${node.w}px`,
    height: `${node.h}px`,
  } as CSSProperties
  const pointerHandlers = {
    onPointerDown: onNodePointerDown,
    onPointerMove: onNodePointerMove,
    onPointerUp: onNodePointerUp,
    onPointerCancel: onNodePointerUp,
  }
  return (
    <div
      className={`canvas-workspace${selected ? ' selected' : ''}${resizing ? ' resizing' : ''}`}
      style={style}
      data-node-id={node.id}
      {...pointerHandlers}
    >
      <div className="canvas-workspace__frame" aria-hidden="true" />
      <div
        className="canvas-workspace__edge canvas-workspace__edge--n"
        onDoubleClick={(e) => e.stopPropagation()}
      />
      <div
        className="canvas-workspace__edge canvas-workspace__edge--s"
        onDoubleClick={(e) => e.stopPropagation()}
      />
      <div
        className="canvas-workspace__edge canvas-workspace__edge--e"
        onDoubleClick={(e) => e.stopPropagation()}
      />
      <div
        className="canvas-workspace__edge canvas-workspace__edge--w"
        onDoubleClick={(e) => e.stopPropagation()}
      />
      <div
        className={`canvas-workspace__label${node.path ? '' : ' canvas-workspace__label--choose'}`}
        onPointerDown={(e) => {
          if (node.path) return
          e.preventDefault()
          e.stopPropagation()
          onSelect()
          onPickPath()
        }}
        onDoubleClick={(e) => {
          e.stopPropagation()
          onPickPath()
        }}
      >
        <ArcTooltipProvider>
          <ArcTooltip
            content={node.path || labels.workspaceChoosePath}
            side="top"
          >
            <span className="canvas-workspace__title">
              <FolderOpen size={14} strokeWidth={2} aria-hidden="true" />
              <span className="canvas-workspace__name">
                {node.path ? workspaceName(node.path) : labels.workspaceChoosePath}
              </span>
            </span>
          </ArcTooltip>
        </ArcTooltipProvider>
        {gitBranch ? (
          <PopoverPrimitive.Root
            open={gitOpen}
            onOpenChange={(next) => {
              if (!gitBusy) setGitOpen(next)
            }}
          >
            <ArcTooltipProvider>
              <ArcTooltip content={gitTitle} side="top">
                <PopoverPrimitive.Trigger
                  render={
                    <button
                      type="button"
                      className="canvas-workspace__git"
                      aria-label={`Git ${gitInfo?.detached ? '提交' : '分支'}：${gitBranch}，点击切换分支`}
                      disabled={gitBusy}
                      onPointerDown={(e) => e.stopPropagation()}
                      onDoubleClick={(e) => e.stopPropagation()}
                    >
                      <GitBranch aria-hidden="true" />
                      <span className="canvas-workspace__git-branch">{gitBranch}</span>
                    </button>
                  }
                />
              </ArcTooltip>
            </ArcTooltipProvider>
            <PopoverPrimitive.Portal>
              <PopoverPrimitive.Positioner
                side="bottom"
                align="start"
                sideOffset={6}
                className="workspace-select__positioner"
              >
                <PopoverPrimitive.Popup
                  className="workspace-select__popup"
                  role="dialog"
                  aria-label="Git 分支"
                >
                  <div className="workspace-select__list">
                    {gitBranches.length === 0 ? (
                      <div className="workspace-git__empty">无本地分支</div>
                    ) : (
                      gitBranches.map((branch) => (
                        <button
                          key={branch.name}
                          type="button"
                          className={`workspace-select__item${
                            branch.current ? ' current' : ''
                          }`}
                          aria-current={branch.current ? 'true' : undefined}
                          disabled={gitBusy}
                          onClick={() => switchBranch(branch.name)}
                        >
                          <GitBranch className="workspace-select__item-icon" aria-hidden="true" />
                          <span className="workspace-select__item-body">
                            <span className="workspace-select__item-name">{branch.name}</span>
                          </span>
                          {branch.current ? (
                            <Check className="workspace-select__check" aria-hidden="true" />
                          ) : null}
                        </button>
                      ))
                    )}
                  </div>
                  {gitError ? <div className="workspace-git__error">{gitError}</div> : null}
                </PopoverPrimitive.Popup>
              </PopoverPrimitive.Positioner>
            </PopoverPrimitive.Portal>
          </PopoverPrimitive.Root>
        ) : null}
      </div>
      {toolPresence.mounted && (
        <ArcTooltipProvider>
          <div
            className="canvas-tool canvas-workspace__tool"
            data-state={toolPresence.state}
            onPointerDown={(e) => {
              e.preventDefault()
              e.stopPropagation()
            }}
            onDoubleClick={(e) => e.stopPropagation()}
          >
            <ArcTooltip content={labels.workspacePickPath} side="top">
              <button
                type="button"
                className="canvas-size canvas-size--icon"
                aria-label={labels.workspacePickPath}
                onClick={onPickPath}
              >
                <Pencil size={14} strokeWidth={2} />
              </button>
            </ArcTooltip>
            <span className="canvas-size-sep" aria-hidden="true" />
            <ArcTooltip content={labels.deleteHint} side="top">
              <span className="canvas-hold-wrap">
                <HoldToConfirmIconButton
                  className="canvas-size canvas-size--icon canvas-size--danger canvas-hold"
                  label={labels.delete}
                  hint={labels.deleteHint}
                  duration={700}
                  icon={<Trash2 size={14} strokeWidth={2} aria-hidden="true" />}
                  onConfirm={onDelete}
                />
              </span>
            </ArcTooltip>
          </div>
        </ArcTooltipProvider>
      )}
      {selected &&
        single &&
        HANDLES.map((dir) => (
          <div
            key={dir}
            className={`canvas-title__handle canvas-workspace__handle canvas-title__handle--${dir}`}
            onPointerDown={(e) => onResizeStart(e, dir)}
          />
        ))}
    </div>
  )
}

export default memo(CanvasWorkspaceNode, (prev, next) => {
  return (
    prev.node === next.node &&
    prev.selected === next.selected &&
    prev.single === next.single &&
    prev.resizing === next.resizing &&
    prev.labels === next.labels
  )
})
