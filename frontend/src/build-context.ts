import { createContext } from 'react'
import type {
  AgentEffortConfig,
  AgentInfo,
  ModelOption,
} from '../bindings/anser/models'

/**
 * Build page state: the currently selected agent, model, and effort level.
 *
 * Kept in its own module so components inside assistant messages (such as
 * the Crew suggestion card) can also access the current Build selection
 * without importing from Chat and creating a circular dependency.
 */
export interface BuildContextValue {
  agents: AgentInfo[]
  agent: string
  onAgent: (id: string) => void
  models: ModelOption[]
  model: string
  onModel: (id: string) => void
  modelsLoading: boolean
  efforts: AgentEffortConfig | null
  effort: string
  onEffort: (value: string) => void
  effortLoading: boolean
}

export const BuildContext = createContext<BuildContextValue>({
  agents: [],
  agent: '',
  onAgent: () => {},
  models: [],
  model: '',
  onModel: () => {},
  modelsLoading: false,
  efforts: null,
  effort: '',
  onEffort: () => {},
  effortLoading: false,
})

/** Anser session id for the current Build conversation; the Crew suggestion card in assistant messages uses it to record the source session. */
export const ConversationContext = createContext('')
