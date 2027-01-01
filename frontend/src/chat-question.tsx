import { useMemo, useState } from "react";
import { ChevronDown } from "lucide-react";
import {
  QuestionFlow,
  type QuestionFlowStep,
} from "./components/assistant-ui/elements/question-flow";

export const CHAT_QUESTION_EVENT = "anser:chat:question";

export interface ChatQuestionOption {
  label: string
  value?: string
  description?: string
}

export interface ChatQuestion {
  id: string
  customId?: string
  header?: string
  question: string
  options?: ChatQuestionOption[]
  multiple?: boolean
  customTitle?: string
  customDescription?: string
}

export interface ChatQuestionPayload {
  id: string
  conversationId?: string
  toolCallId?: string
  message?: string
  questions: ChatQuestion[]
}

/** Snapshot of a question asked in history (mirror of backend ChatHistoryQuestion). */
export interface ChatHistoryQuestion {
  id?: string
  questions: ChatQuestion[]
  answers?: Record<string, string[]>
  /** Questions just answered in this session: show the receipt inline instead of collapsing into a history pill. */
  live?: boolean
}

function questionFlowSteps(questions: ChatQuestion[]): QuestionFlowStep[] {
  return questions.map((q) => {
    const hasOptions = !!q.options && q.options.length > 0
    const custom = q.customId || !hasOptions
    return {
      id: q.id,
      question: q.header || q.question,
      description:
        q.header && q.question && q.question !== q.header
          ? q.question
          : undefined,
      options: (q.options ?? []).map((o) => ({
        id: o.value ?? o.label,
        label: o.label,
        description: o.description,
      })),
      selectionMode: q.multiple ? 'multiple' : undefined,
      custom: custom
        ? { placeholder: hasOptions ? "其他回答…" : "输入你的回答…" }
        : undefined,
    }
  })
}

/**
 * Adapter for the agent question card on the Build page.
 *
 * Presentation and interaction reuse the QuestionFlow component: it shows one question at
 * a time with a counter and progress bar, supports selection/backtracking, and returns all
 * answers together on the last step. The "Other" input from opencode questions maps to the
 * QuestionFlow custom input.
 */
export function ChatQuestionCard({
  payload,
  onSubmit,
  onCancel,
}: {
  payload: ChatQuestionPayload
  onSubmit: (answers: Record<string, string | string[]>) => void | Promise<void>
  onCancel: () => void | Promise<void>
}) {
  const steps = useMemo<QuestionFlowStep[]>(
    () => questionFlowSteps(payload.questions),
    [payload.questions],
  )

  const handleComplete = async (flowAnswers: Record<string, string[]>) => {
    const content: Record<string, string | string[]> = {}
    for (const q of payload.questions) {
      const values = (flowAnswers[q.id] ?? [])
        .map((value) => value.trim())
        .filter(Boolean)
      if (values.length === 0) continue
      const optionIds = new Set(
        (q.options ?? []).map((o) => (o.value ?? o.label).trim()),
      )
      const optionValues = values.filter((value) => optionIds.has(value))
      const customValues = values.filter((value) => !optionIds.has(value))
      if (q.multiple) {
        if (optionValues.length > 0) content[q.id] = optionValues
        if (q.customId && customValues.length > 0) {
          content[q.customId] = customValues.join(' ')
        }
        continue
      }
      if (q.customId && customValues.length > 0 && optionValues.length === 0) {
        content[q.customId] = customValues.join(', ')
      } else if (optionValues.length > 0) {
        content[q.id] = optionValues[0]
      } else if (q.customId) {
        content[q.customId] = customValues.join(', ')
      } else {
        content[q.id] = values[0]
      }
    }
    await onSubmit(content)
  }

  return (
    <QuestionFlow
      className="chat-question-flow"
      steps={steps}
      completeLabel="提交回答"
      cancelLabel="跳过"
      onComplete={handleComplete}
      onCancel={onCancel}
    />
  );
}

/**
 * Questions already asked in a historical session, replayed with the same QuestionFlow
 * component. Answered questions show a receipt (question + chosen answers); unanswered
 * questions show the question and options read-only.
 *
 * Collapsed by default: the collapsed state is a single "Asked N questions" pill that
 * expands to the receipt. History often contains several question groups, and expanding
 * all of them would push the answer text far down the page.
 */
export function ChatHistoryQuestionCard({
  question,
  live = false,
}: {
  question: ChatHistoryQuestion
  /** Card for a just-answered live question: show the receipt expanded instead of appearing to vanish. */
  live?: boolean
}) {
  const [open, setOpen] = useState(false)
  const steps = useMemo<QuestionFlowStep[]>(
    () => questionFlowSteps(question.questions ?? []),
    [question.questions],
  )
  const answers = question.answers
  const hasAnswers =
    !!answers && Object.values(answers).some((v) => v && v.length > 0)
  if (steps.length === 0) return null
  if (live && hasAnswers) {
    return (
      <QuestionFlow
        className="chat-question-flow"
        steps={steps}
        choice={answers}
      />
    )
  }
  const total = steps.length
  return (
    <div className="chat-history-question" data-open={open ? '' : undefined}>
      <button
        type="button"
        className="chat-history-question__trigger"
        aria-expanded={open}
        onClick={() => setOpen((cur) => !cur)}
      >
        <span className="chat-history-question__label">
          询问了 {total} 个问题
        </span>
        {hasAnswers ? (
          <span className="chat-history-question__meta">已答</span>
        ) : null}
        <ChevronDown
          className="chat-history-question__chevron"
          size={13}
          strokeWidth={2}
          aria-hidden="true"
        />
      </button>
      <div className="chat-history-question__body">
        <div className="chat-history-question__inner">
          <QuestionFlow
            className="chat-question-flow"
            steps={steps}
            {...(hasAnswers ? { choice: answers } : {})}
          />
        </div>
      </div>
    </div>
  )
}
