"use client";

import {
  useEffect,
  useMemo,
  useRef,
  useState,
  type ComponentProps,
} from "react";
import { Check, ChevronLeft, ChevronRight } from "lucide-react";
import { cn } from "@/lib/utils";
import {
  OptionList,
  type OptionListCustom,
  type OptionListOption,
} from "./option-list";
import { ghostButton, mono, paper } from "./surfaces";

export interface QuestionFlowStep {
  id: string;
  question: string;
  description?: string;
  options: readonly OptionListOption[];
  selectionMode?: "single" | "multiple";
  minSelections?: number;
  maxSelections?: number;
  /** Allows a free-form answer outside the options (the "other" option of an opencode question). */
  custom?: OptionListCustom;
}

export interface QuestionFlowProps
  extends Omit<
    ComponentProps<"div">,
    "onComplete" | "defaultValue" | "ref"
  > {
  steps: readonly QuestionFlowStep[];
  defaultValue?: Record<string, string[]>;
  /** Fires after all steps are answered; when it returns a Promise, waits for it before showing the receipt. */
  onComplete?: (answers: Record<string, string[]>) => void | Promise<void>;
  completeLabel?: string;
  /** Answered choices; when provided, shows the receipt directly. */
  choice?: Record<string, string[]>;
  /** Skip the whole question group (returns cancel to the agent). */
  onCancel?: () => void | Promise<void>;
  cancelLabel?: string;
}

/* Previous / next question controls on the right of the prompt: only switch the currently
   displayed question within the card without changing recorded answers, so earlier choices
   can be reviewed. */
function StepNav({
  index,
  total,
  canNext,
  onChange,
}: {
  index: number;
  total: number;
  canNext: boolean;
  onChange: (next: number) => void;
}) {
  if (total <= 1) return null;
  const prevDisabled = index <= 0;
  const nextDisabled = !canNext;
  const disabledStyle =
    "cursor-default opacity-30 hover:bg-transparent hover:text-muted-foreground";
  return (
    <div className="flex flex-none items-center gap-0.5">
      <button
        type="button"
        aria-label="上一题"
        disabled={prevDisabled}
        onClick={() => onChange(index - 1)}
        className={cn(ghostButton, "size-6", prevDisabled && disabledStyle)}
      >
        <ChevronLeft className="size-3.5" />
      </button>
      <button
        type="button"
        aria-label="下一题"
        disabled={nextDisabled}
        onClick={() => onChange(index + 1)}
        className={cn(ghostButton, "size-6", nextDisabled && disabledStyle)}
      >
        <ChevronRight className="size-3.5" />
      </button>
    </div>
  );
}

/**
 * QuestionFlow.
 *
 * Asks one question at a time, using a top counter and progress bar to show the current step;
 * selecting a single-choice option advances immediately, while the previous / next controls on
 * the right let users review earlier answers. The last step hands all answers to onComplete
 * together. Without onComplete the same layout is a read-only display; when choice is passed it
 * shows a receipt, also one item at a time, so the card doesn't grow taller with more questions.
 */
export function QuestionFlow({
  steps,
  defaultValue,
  onComplete,
  completeLabel = "提交",
  choice,
  onCancel,
  cancelLabel = "跳过",
  className,
  ...props
}: QuestionFlowProps) {
  const [index, setIndex] = useState(0);
  const [answers, setAnswers] = useState<Record<string, string[]>>(() => {
    const initial: Record<string, string[]> = {};
    for (const [key, values] of Object.entries(defaultValue ?? {})) {
      initial[key] = [...values];
    }
    return initial;
  });
  const [confirmed, setConfirmed] = useState<Record<string, string[]> | null>(
    null,
  );
  /* Farthest step reached: "next" only pages forward up to an already answered position,
     never jumping the user straight to an unanswered question. */
  const [reached, setReached] = useState(0);
  const rootRef = useRef<HTMLDivElement>(null);
  const reactId = useMemo(
    () => `question-flow-${Math.random().toString(36).slice(2, 10)}`,
    [],
  );

  const resolvedChoice = choice ?? confirmed ?? undefined;
  const safeIndex = Math.min(index, Math.max(0, steps.length - 1));
  const step = steps[safeIndex];

  /* On each step change, move focus to that step's first actionable option (consistent with
     assistant-ui's QuestionFlow), so keyboard users don't have to Tab through the whole page. */
  useEffect(() => {
    if (!onComplete || !step) return;
    const first = rootRef.current?.querySelector<HTMLElement>(
      '[data-slot="option-list"] button:not([disabled]):not([aria-disabled="true"]), [data-slot="option-list"] input',
    );
    first?.focus({ preventScroll: true });
  }, [step?.id, onComplete]);

  // Answered: receipt. Shows one question and its answer at a time.
  if (resolvedChoice !== undefined) {
    const answered = steps.filter((item) => {
      const values = resolvedChoice[item.id];
      return !!values && values.length > 0;
    });
    if (answered.length === 0) return null;
    const receiptIndex = Math.min(index, answered.length - 1);
    const item = answered[receiptIndex];
    const chosen = resolvedChoice[item.id] ?? [];
    const optionIds = new Set(item.options.map((o) => o.id));
    // List only the options selected at the time, highlighted with a check; unselected ones aren't repeated, keeping the card shorter.
    const pickedOptions = item.options.filter((o) => chosen.includes(o.id));
    // Free-form answers aren't among the options, so show them on their own line.
    const customAnswer = chosen
      .filter((value) => !optionIds.has(value))
      .join("、");
    return (
      <div
        data-slot="question-flow"
        data-state="receipt"
        tabIndex={-1}
        className={cn(
          paper,
          "flex w-full max-w-sm flex-col gap-2 rounded-2xl p-2",
          className,
        )}
        {...props}
      >
        <div className="flex items-center justify-between gap-3 px-1">
          <span className={cn(mono, "text-muted-foreground tabular-nums")}>
            {receiptIndex + 1} / {answered.length}
          </span>
          <StepNav
            index={receiptIndex}
            total={answered.length}
            canNext={receiptIndex < answered.length - 1}
            onChange={(next) =>
              setIndex(Math.min(Math.max(next, 0), answered.length - 1))
            }
          />
        </div>
        <div className="flex flex-col gap-1 px-1">
          <p className="text-muted-foreground m-0 text-[12px] leading-[17px]">
            {item.question}
          </p>
          {item.description ? (
            <p className="text-muted-foreground/80 m-0 text-[12px] leading-[17px]">
              {item.description}
            </p>
          ) : null}
          {pickedOptions.map((option) => (
            <div
              key={option.id}
              className="bg-foreground/[0.06] flex items-start gap-2 rounded-xl px-2 py-1.5"
            >
              <span
                aria-hidden="true"
                className="flex h-5 shrink-0 items-center"
              >
                <Check className="text-foreground size-3.5" />
              </span>
              <span className="flex min-w-0 flex-col gap-0.5">
                <span className="text-foreground text-[14px] leading-5 font-medium break-words">
                  {option.label}
                </span>
                {option.description ? (
                  <span className="text-muted-foreground text-[12px] leading-[17px] break-words">
                    {option.description}
                  </span>
                ) : null}
              </span>
            </div>
          ))}
          {customAnswer ? (
            <p className="text-foreground m-0 text-[14px] leading-5 break-words">
              {customAnswer}
            </p>
          ) : null}
        </div>
      </div>
    );
  }

  if (!step) return null;

  const labelId = `${reactId}-${step.id}`;
  const initial = answers[step.id];
  const isLast = safeIndex === steps.length - 1;
  // Read-only display pages freely; while answering, can only page up to the furthest position reached.
  const canNext = onComplete
    ? safeIndex < reached
    : safeIndex < steps.length - 1;

  const goTo = (next: number) => {
    const clamped = Math.min(Math.max(next, 0), steps.length - 1);
    setIndex(clamped);
    setReached((cur) => Math.max(cur, clamped));
  };

  const handleConfirm = (values: string[]) => {
    const next = { ...answers, [step.id]: values };
    if (!isLast) {
      setAnswers(next);
      goTo(safeIndex + 1);
      return;
    }
    const valid = new Set(steps.map((s) => s.id));
    const completed = Object.fromEntries(
      Object.entries(next).filter(([id]) => valid.has(id)),
    );
    return Promise.resolve(onComplete!(completed)).then(() => {
      setAnswers(next);
      setConfirmed(completed);
    });
  };

  return (
    <div
      ref={rootRef}
      data-slot="question-flow"
      data-state="open"
      className={cn(
        paper,
        "flex w-full max-w-sm flex-col gap-3 rounded-2xl p-2",
        className,
      )}
      {...props}
    >
      <div className="flex items-center justify-between gap-3 px-2 pt-1">
        <span className={cn(mono, "text-muted-foreground tabular-nums")}>
          {safeIndex + 1} / {steps.length}
        </span>
        {onCancel ? (
          <button
            type="button"
            className={cn(ghostButton, "h-7 px-2.5 text-xs font-medium")}
            onClick={() => void onCancel()}
          >
            {cancelLabel}
          </button>
        ) : null}
      </div>

      <div
        role="progressbar"
        aria-valuenow={safeIndex + 1}
        aria-valuemin={1}
        aria-valuemax={steps.length}
        aria-valuetext={`第 ${safeIndex + 1} 个问题，共 ${steps.length} 个`}
        className="bg-foreground/[0.08] inset-ring-border mx-2 h-[3px] overflow-hidden rounded-full inset-ring forced-colors:outline"
      >
        <div
          style={{ width: `${((safeIndex + 1) / steps.length) * 100}%` }}
          className="bg-foreground/80 h-full transition-[width] duration-200 forced-color-adjust-none motion-reduce:transition-none"
        />
      </div>

      <div className="flex items-start justify-between gap-2 px-1">
        <div className="flex min-w-0 flex-col gap-0.5">
          <p id={labelId} className="m-0 text-[14px] leading-5 font-medium">
            {step.question}
          </p>
          {step.description ? (
            <p className="text-muted-foreground m-0 text-[12px] leading-[17px]">
              {step.description}
            </p>
          ) : null}
        </div>
        <StepNav
          index={safeIndex}
          total={steps.length}
          canNext={canNext}
          onChange={goTo}
        />
      </div>

      <OptionList
        key={step.id}
        aria-labelledby={labelId}
        options={step.options}
        selectionMode={step.selectionMode}
        defaultValue={initial}
        minSelections={step.minSelections}
        maxSelections={step.maxSelections}
        custom={step.custom}
        onConfirm={onComplete ? handleConfirm : undefined}
        confirmLabel={isLast ? completeLabel : "下一步"}
        className="max-w-none border-0 bg-transparent p-0 dark:bg-transparent"
      />
    </div>
  );
}
