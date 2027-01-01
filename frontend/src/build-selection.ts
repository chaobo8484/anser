import { Events } from '@wailsio/runtime'
import { useSyncExternalStore } from 'react'
import { ChatService } from '../bindings/anser'
import type {
  AgentEffortConfig,
  AgentInfo,
  ModelOption,
} from '../bindings/anser/models'
import type { BuildContextValue } from './build-context'

/**
 * Module-level store for the Build page's agent / model / effort selection.
 *
 * Why not keep it in Chat's component state: the Build input in the Crew sidebar shows
 * the same pickers. The two pages are siblings, so context cannot reach both, and Go has
 * only one selection (chat-selection.json); duplicating state would make them fight.
 * Chat and Crew both read this store through `useBuildSelection()`.
 */

export interface BuildSelectionValue extends BuildContextValue {
  /** Startup selection has been read from and synchronized with Go. When false, skip loading and writes. */
  ready: boolean
}

const AGENT_KEY = 'anser:build-agent'
const MODEL_KEY = 'anser:build-model'
const EFFORT_KEY = 'anser:build-effort'
const AGENT_MODELS_EVENT = 'anser:agent-models:updated'

/* Cache model catalogs per agent: codex-acp session/new can take 16 seconds
 * while fetching the remote catalog, so re-fetching on every page visit is unacceptable. */
const modelCache = new Map<string, Promise<ModelOption[]>>()
const effortCache = new Map<string, Promise<AgentEffortConfig | null>>()

export function loadAgentModels(agent: string): Promise<ModelOption[]> {
  const cached = modelCache.get(agent)
  if (cached) return cached

  const p = Promise.resolve()
    .then(() => ChatService.ListAgentModels(agent, false))
    .then((list) => {
      const out = (list ?? []) as unknown as ModelOption[]
      /* Do not cache empty results: when an agent just switched or Go discovery is not
         ready yet, caching an empty list would hide models forever. */
      if (out.length === 0) modelCache.delete(agent)
      return out
    })
    .catch((err: unknown) => {
      modelCache.delete(agent)
      console.warn(`读取 ${agent} 的模型列表失败:`, err)
      return []
    })
  modelCache.set(agent, p)
  return p
}

/* Effort is per-model config keyed by "agent\x00model"; empty results are not cached either. */
function loadModelEfforts(
  agent: string,
  model: string,
): Promise<AgentEffortConfig | null> {
  const key = `${agent}\u0000${model}`
  const cached = effortCache.get(key)
  if (cached) return cached

  const p = Promise.resolve()
    .then(() => ChatService.ListModelEfforts(model))
    .then((cfg) => {
      const out = (cfg ?? null) as unknown as AgentEffortConfig | null
      if (!out || !out.options || out.options.length === 0) {
        effortCache.delete(key)
      }
      return out
    })
    .catch((err: unknown) => {
      effortCache.delete(key)
      console.warn(`读取 ${model} 的推理强度配置失败:`, err)
      return null
    })
  effortCache.set(key, p)
  return p
}

function readStored(key: string, fallback = ''): string {
  try {
    return localStorage.getItem(key) ?? fallback
  } catch {
    return fallback
  }
}

function writeStored(key: string, value: string) {
  try {
    if (value) localStorage.setItem(key, value)
    else localStorage.removeItem(key)
  } catch {
    // If localStorage is unavailable, only persistence is affected; selection still works.
  }
}

let state: BuildSelectionValue = {
  agents: [],
  agent: readStored(AGENT_KEY),
  models: [],
  model: readStored(MODEL_KEY),
  modelsLoading: true,
  efforts: null,
  effort: readStored(EFFORT_KEY),
  effortLoading: false,
  onAgent: () => {},
  onModel: () => {},
  onEffort: () => {},
  ready: false,
}

const listeners = new Set<() => void>()

function emit() {
  for (const l of listeners) l()
}

function setState(patch: Partial<BuildSelectionValue>) {
  state = { ...state, ...patch }
  emit()
}

/* Last model / effort per agent, matching chat-selection.json on the Go side,
 * so switching back restores immediately without an empty flash. */
let agentSelections: Record<string, { model: string; effort: string }> = {}

/* Remembered selection only needs to sync to Go once after startup: calling SetAgent
 * again closes active ACP sessions, which is "switch" semantics, not "remount" semantics. */
let buildSynced = false
let booted = false
let eventsBound = false
let modelsReq = 0
let effortsReq = 0

async function loadModelsFor(agent: string) {
  const req = ++modelsReq
  setState({ models: [], modelsLoading: Boolean(agent) })
  if (!agent) return
  const list = await loadAgentModels(agent)
  if (req !== modelsReq) return
  setState({ models: list, modelsLoading: false })
  /* Clear a remembered model if it no longer exists locally; otherwise it fails only when sending. */
  if (state.model && list.length > 0 && !list.some((m) => m.id === state.model)) {
    applyModel('')
  }
}

async function loadEffortsFor(agent: string, model: string) {
  const req = ++effortsReq
  if (!model) {
    setState({ efforts: null, effortLoading: false })
    if (state.effort) {
      setState({ effort: '' })
      writeStored(EFFORT_KEY, '')
      void ChatService.SetEffort('').catch(() => {})
    }
    return
  }
  setState({ efforts: null, effortLoading: true })
  const cfg = await loadModelEfforts(agent, model)
  if (req !== effortsReq) return
  setState({ efforts: cfg, effortLoading: false })
  if (cfg?.current) {
    const cur = state.effort
    const ok = cfg.options?.some((o) => o.id === cur)
    if (!cur || !ok) {
      setState({ effort: cfg.current })
      writeStored(EFFORT_KEY, cfg.current)
      void ChatService.SetEffort(cfg.current).catch(() => {})
    }
  }
}

function applyAgent(id: string) {
  const current = state.agent || 'opencode'
  agentSelections = {
    ...agentSelections,
    [current]: { model: state.model, effort: state.effort },
  }
  const saved = agentSelections[id]
  const nextModel = saved?.model ?? ''
  const nextEffort = saved?.effort ?? ''

  setState({ agent: id, model: nextModel, effort: nextEffort })
  writeStored(AGENT_KEY, id)
  writeStored(MODEL_KEY, nextModel)
  writeStored(EFFORT_KEY, nextEffort)

  void ChatService.SetAgent(id)
    .catch(() => {
      setState({ model: '', effort: '' })
      writeStored(MODEL_KEY, '')
      writeStored(EFFORT_KEY, '')
    })
    .finally(() => {
      void loadModelsFor(id)
      void loadEffortsFor(id, nextModel)
    })
}

function applyModel(id: string) {
  setState({ model: id })
  writeStored(MODEL_KEY, id)
  void ChatService.SetModel(id).catch(() => {})
  void loadEffortsFor(state.agent, id)
}

function applyEffort(value: string) {
  setState({ effort: value })
  writeStored(EFFORT_KEY, value)
  void ChatService.SetEffort(value).catch((err: unknown) => {
    console.warn('设置推理强度失败:', err)
  })
}

setState({ onAgent: applyAgent, onModel: applyModel, onEffort: applyEffort })

function bindEvents() {
  if (eventsBound) return
  eventsBound = true
  /* At startup Go re-reads model catalogs from adapters and broadcasts an event.
     Clear caches and refresh the current agent's list so it does not stay on stale data. */
  Events.On(AGENT_MODELS_EVENT, (ev) => {
    const updated = String(
      (ev.data as { agent?: string } | null)?.agent ?? '',
    )
      .trim()
      .toLowerCase()
    if (!updated) return
    modelCache.delete(updated)
    for (const key of Array.from(effortCache.keys())) {
      if (key.toLowerCase().startsWith(`${updated}\u0000`)) {
        effortCache.delete(key)
      }
    }
    if ((state.agent || '').trim().toLowerCase() !== updated) return
    void loadAgentModels(updated).then((list) => {
      if ((state.agent || '').trim().toLowerCase() !== updated) return
      setState({ models: list, modelsLoading: false })
    })
  })
}

function bootstrap() {
  if (booted) return
  booted = true
  const preferPrimary = !buildSynced
  void Promise.all([
    ChatService.Selection().catch(() => null),
    ChatService.ListAgents().catch(() => [] as AgentInfo[]),
  ])
    .then(([saved, list]) => {
      const arr = (list ?? []) as unknown as AgentInfo[]
      const sel = (saved ?? null) as unknown as {
        agent?: string
        model?: string
        effort?: string
        agents?: Record<string, { model?: string; effort?: string }>
      } | null
      const map: Record<string, { model: string; effort: string }> = {}
      const savedAgent = sel?.agent ?? ''
      for (const [id, choice] of Object.entries(sel?.agents ?? {})) {
        map[id] = { model: choice?.model ?? '', effort: choice?.effort ?? '' }
      }
      if (savedAgent) {
        map[savedAgent] = {
          model: sel?.model ?? '',
          effort: sel?.effort ?? '',
        }
      }
      agentSelections = map
      const primary = preferPrimary
        ? (arr.find((a) => a.available)?.id ?? '')
        : ''
      const nextAgent = primary || savedAgent
      const chosen = map[nextAgent]
      const nextModel = chosen?.model ?? ''
      const nextEffort = chosen?.effort ?? ''

      setState({
        agents: arr,
        agent: nextAgent,
        model: nextModel,
        effort: nextEffort,
        ready: true,
      })
      writeStored(AGENT_KEY, nextAgent)
      writeStored(MODEL_KEY, nextModel)
      writeStored(EFFORT_KEY, nextEffort)

      if (!buildSynced) {
        buildSynced = true
        void (async () => {
          try {
            if (nextAgent) await ChatService.SetAgent(nextAgent)
            await ChatService.SetModel(nextModel)
            await ChatService.SetEffort(nextEffort)
          } catch {
            // If the remembered agent is unavailable, the availability check below falls back to an available agent.
          }
        })()
      }

      void loadModelsFor(nextAgent)
      void loadEffortsFor(nextAgent, nextModel)

      /* If the remembered agent is no longer available (bridge not installed), fall back to an available one. */
      if (arr.length > 0 && !arr.some((a) => a.id === nextAgent && a.available)) {
        const fallback = arr.find((a) => a.available) ?? arr[0]
        if (fallback && fallback.id !== nextAgent) applyAgent(fallback.id)
      }
    })
    .catch(() => {
      setState({ ready: true, modelsLoading: false })
    })
}

function subscribe(cb: () => void) {
  listeners.add(cb)
  bindEvents()
  queueMicrotask(bootstrap)
  return () => {
    listeners.delete(cb)
  }
}

function getSnapshot() {
  return state
}

/** Shared agent / model / effort selection for the Build page and Crew build input. */
export function useBuildSelection(): BuildSelectionValue {
  return useSyncExternalStore(subscribe, getSnapshot, getSnapshot)
}
