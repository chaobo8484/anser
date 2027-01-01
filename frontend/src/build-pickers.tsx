import { useAui } from '@assistant-ui/react'
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode,
} from 'react'
import type { KeyboardEvent as ReactKeyboardEvent } from 'react'
import { createPortal } from 'react-dom'
import {
  ComposerModelItem,
  ComposerModelTrigger,
} from './components/assistant-ui/elements/composer'
import { floating } from './components/assistant-ui/elements/surfaces'
import { AgentIcon, type AgentIconName } from './components/ui/agent-icon'
import { ModelPicker } from './ModelPicker'
import { useBuildSelection } from './build-selection'
import { cn } from './lib/utils'

/**
 * Agent + model pickers on the right side of the composer.
 *
 * Both the Build page and the Crew sidebar's "build" composer show this group,
 * so it lives in its own file; both sides share one selection
 * (useBuildSelection), so switching in one immediately updates the other.
 */
export function BuildPickers({ compact = false }: { compact?: boolean }) {
  const {
    agent,
    models,
    model,
    onModel,
    modelsLoading,
    efforts,
    effort,
    onEffort,
    effortLoading,
  } = useBuildSelection()
  return (
    <div className="flex items-center gap-1.5">
      <AgentPicker compact={compact} />
      <ModelPicker
        agent={agent}
        models={models}
        value={model}
        onChange={onModel}
        compact={compact}
        loading={modelsLoading}
        efforts={efforts}
        effort={effort}
        effortLoading={effortLoading}
        onEffort={onEffort}
      />
    </div>
  )
}

/** Go-side agent ids map one-to-one to agent-icon names; unknown ids fall back to the opencode mark. */
const AGENT_ICON_BY_ID: Record<string, AgentIconName> = {
  opencode: 'opencode',
  claudecode: 'claudecode',
  codex: 'codex',
}

function agentIconOf(id: string): AgentIconName {
  return AGENT_ICON_BY_ID[id] ?? 'opencode'
}

/** A selectable agent: a local bridge process in Build, a team member in Crew. */
export interface AgentPickerOption {
  id: string
  name: string
  icon?: ReactNode
  /** Secondary info at the end of the row, e.g. "Not installed" or "Lead". */
  meta?: string
  disabled?: boolean
}

const AGENT_MENU_WIDTH = 232
const AGENT_MENU_MAX_HEIGHT = 320
/** Flip below when there is less room than this above — showing only one or two rows is pointless. */
const AGENT_MENU_MIN_HEIGHT = 140
const EDGE_GUTTER = 8
const TRIGGER_GAP = 6

/**
 * Generic agent menu picker: trigger + portal menu + keyboard navigation.
 *
 * The Build composer lists local agents, the Crew run composer lists team
 * members; both share the same positioning and interaction, only the data
 * source differs.
 *
 * The menu is portaled to body with fixed positioning so it is not clipped by
 * the scrollable Thread's `overflow-y: auto` — especially noticeable in the
 * narrow Crew sidebar.
 */
export function AgentMenuPicker({
  options,
  value,
  onChange,
  compact = false,
  ariaLabel,
  triggerLabel,
  menuLabel,
  emptyLabel,
}: {
  options: readonly AgentPickerOption[]
  value?: string | null
  onChange: (id: string) => void
  compact?: boolean
  ariaLabel: string
  triggerLabel: string
  menuLabel: string
  emptyLabel: string
}) {
  const [open, setOpen] = useState(false)
  const [highlighted, setHighlighted] = useState(0)
  const currentIndex = options.findIndex((option) => option.id === value)
  const current = currentIndex >= 0 ? options[currentIndex] : undefined

  const rootRef = useRef<HTMLDivElement | null>(null)
  const menuRef = useRef<HTMLDivElement | null>(null)

  const place = useCallback(() => {
    const root = rootRef.current
    const menu = menuRef.current
    if (!root || !menu) return

    const from = root.getBoundingClientRect()
    const width = Math.min(AGENT_MENU_WIDTH, window.innerWidth - EDGE_GUTTER * 2)
    // Align the right edge to the trigger first, then clamp inside the window.
    const left = Math.max(
      EDGE_GUTTER,
      Math.min(
        from.right - width,
        window.innerWidth - width - EDGE_GUTTER,
      ),
    )

    const roomAbove = from.top - TRIGGER_GAP - EDGE_GUTTER
    const roomBelow =
      window.innerHeight - from.bottom - TRIGGER_GAP - EDGE_GUTTER
    const openUp =
      roomAbove >= Math.min(AGENT_MENU_MAX_HEIGHT, AGENT_MENU_MIN_HEIGHT) ||
      roomAbove >= roomBelow
    const maxHeight = Math.min(
      window.innerHeight - EDGE_GUTTER * 2,
      Math.max(
        AGENT_MENU_MIN_HEIGHT,
        Math.min(AGENT_MENU_MAX_HEIGHT, openUp ? roomAbove : roomBelow),
      ),
    )

    /* Only write changed values: ResizeObserver observes the menu itself, so
     * repeatedly writing the same maxHeight wastes an extra layout pass. */
    const set = (prop: 'width' | 'maxHeight' | 'left' | 'top', next: string) => {
      if (menu.style[prop] !== next) menu.style[prop] = next
    }

    set('width', `${width}px`)
    set('maxHeight', `${maxHeight}px`)
    // Measure height after setting maxHeight: a synchronous offsetHeight read flushes layout.
    const height = menu.offsetHeight
    const top = openUp ? from.top - TRIGGER_GAP - height : from.bottom + TRIGGER_GAP

    set('left', `${Math.round(left)}px`)
    set('top', `${Math.round(Math.max(EDGE_GUTTER, top))}px`)
  }, [])

  /* Measure position before showing on open: useLayoutEffect runs before
   * paint, so the menu does not flash at the body origin and then jump. */
  useLayoutEffect(() => {
    if (!open) return undefined
    const menu = menuRef.current
    if (!menu) return undefined

    place()

    const observer = new ResizeObserver(() => place())
    observer.observe(menu)

    window.addEventListener('resize', place)
    /* capture is required: scrolling happens in descendant containers such as
     * Thread and does not bubble to window. Scrolling inside the menu's own
     * list should not trigger repositioning. */
    const onScroll = (event: Event) => {
      const target = event.target
      if (target instanceof Node && menu.contains(target)) return
      place()
    }
    window.addEventListener('scroll', onScroll, true)

    return () => {
      observer.disconnect()
      window.removeEventListener('resize', place)
      window.removeEventListener('scroll', onScroll, true)
    }
  }, [open, place])

  /* Close on outside click / Esc. The menu is portaled to body and is not in
   * rootRef's DOM subtree, so menuRef must be checked as well — without that
   * line, clicking a menu row counts as "outside", the menu closes and becomes
   * unclickable before the browser synthesizes click, and the selection is lost. */
  useEffect(() => {
    if (!open) return undefined

    const onPointerDown = (event: PointerEvent) => {
      const target = event.target as Node
      if (rootRef.current?.contains(target)) return
      if (menuRef.current?.contains(target)) return
      setOpen(false)
    }
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') setOpen(false)
    }

    document.addEventListener('pointerdown', onPointerDown, true)
    document.addEventListener('keydown', onKeyDown)
    return () => {
      document.removeEventListener('pointerdown', onPointerDown, true)
      document.removeEventListener('keydown', onKeyDown)
    }
  }, [open])

  const move = (delta: number) => {
    if (options.length === 0) return
    setHighlighted((index) => (index + delta + options.length) % options.length)
  }

  const choose = (index: number) => {
    const option = options[index]
    if (!option || option.disabled) return
    onChange(option.id)
    setOpen(false)
  }

  const onTriggerKeyDown = (event: ReactKeyboardEvent<HTMLButtonElement>) => {
    if (event.key === 'Escape') {
      setOpen(false)
      return
    }

    if (!open) {
      if (
        event.key === 'ArrowDown' ||
        event.key === 'ArrowUp' ||
        event.key === 'Enter'
      ) {
        event.preventDefault()
        setHighlighted(currentIndex < 0 ? 0 : currentIndex)
        setOpen(true)
      }
      return
    }

    if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      if (options.length === 0) return
      event.preventDefault()
      move(event.key === 'ArrowDown' ? 1 : -1)
      return
    }

    if (event.key === 'Enter') {
      if (options.length === 0) return
      event.preventDefault()
      choose(highlighted)
    }
  }

  const toggle = () => {
    if (open) {
      setOpen(false)
      return
    }
    // Put the cursor on the currently selected item, not always on the first row.
    setHighlighted(currentIndex < 0 ? 0 : currentIndex)
    setOpen(true)
  }

  return (
    <div ref={rootRef} className="chat-shell__agent">
      <ComposerModelTrigger
        model={current?.name ?? triggerLabel}
        compact={compact}
        /* Put the agent mark before the name, in the same position as menu rows and the model picker. */
        icon={current?.icon}
        open={open}
        onClick={toggle}
        onKeyDown={onTriggerKeyDown}
        disabled={options.length === 0}
        aria-label={ariaLabel}
        aria-haspopup="listbox"
        aria-expanded={open}
      />

      {createPortal(
        <div
          ref={menuRef}
          data-slot="composer-menu"
          data-open={open || undefined}
          role="listbox"
          aria-label={menuLabel}
          className={cn(floating, 'chat-shell__model-menu')}
          style={{ position: 'fixed', zIndex: 80 }}
        >
          <div className="quiet-scrollbar -mr-1.5 flex min-h-0 flex-1 flex-col gap-0.5 overflow-y-auto pr-1.5">
            {options.length === 0 ? (
              <div className="text-muted-foreground px-2.5 py-6 text-center text-[13px]">
                {emptyLabel}
              </div>
            ) : (
              options.map((option, index) => (
                <ComposerModelItem
                  key={option.id}
                  role="option"
                  aria-selected={option.id === value}
                  aria-disabled={option.disabled ? true : undefined}
                  active={index === highlighted}
                  entry={{
                    name: option.name,
                    icon: option.icon,
                    meta: option.meta,
                  }}
                  selected={option.id === value}
                  disabled={option.disabled}
                  onPointerEnter={() => setHighlighted(index)}
                  onClick={() => choose(index)}
                />
              ))
            )}
          </div>
        </div>,
        document.body,
      )}
    </div>
  )
}

/**
 * Agent picker inside the composer (Build page / Crew build mode).
 *
 * The list comes from Go's `ListAgents()`: only the backend knows which ACP
 * bridges are installed locally (`opencode acp` / `claude-agent-acp` /
 * `codex-acp`) and the command lines they actually execute. Uninstalled entries
 * are disabled instead of failing only after the user clicks them.
 *
 * The selection is sent directly to Go — previously it was only written to
 * assistant-ui's modelContext, so the backend never received it and always ran
 * opencode.
 */
function AgentPicker({ compact = false }: { compact?: boolean }) {
  const aui = useAui()
  const { agents, agent, onAgent } = useBuildSelection()

  /* Still registered in modelContext: assistant-ui's composer uses it to render
   * the trigger label. The actual switch goes through onAgent. */
  useEffect(() => {
    return aui.modelContext.register({
      getModelContext: () => ({ config: { modelName: agent } }),
    })
  }, [aui, agent])

  const options: AgentPickerOption[] = agents.map((entry) => ({
    id: entry.id,
    name: entry.name,
    icon: <AgentIcon name={agentIconOf(entry.id)} size={14} />,
    /* Missing-install status goes in meta; show no extra note when available normally. */
    meta: entry.available ? undefined : '未安装',
    disabled: !entry.available,
  }))

  return (
    <AgentMenuPicker
      options={options}
      value={agent}
      onChange={onAgent}
      compact={compact}
      ariaLabel="选择 agent"
      triggerLabel="Agent"
      menuLabel="可用 agent"
      emptyLabel="没有可用的 agent"
    />
  )
}
