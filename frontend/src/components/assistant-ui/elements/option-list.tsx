"use client";

import { ArrowRight, Check, Loader2 } from "lucide-react";
import {
  useRef,
  useState,
  type ComponentProps,
} from "react";
import { cn } from "@/lib/utils";
import { ghostButton, inkButton, mono, paper } from "./surfaces";

export interface OptionListOption {
  id: string;
  label: string;
  description?: string;
  disabled?: boolean;
}

export interface OptionListCustom {
  /** Placeholder text for the "Other" free-form input. */
  placeholder?: string;
}

export interface OptionListProps extends Omit<ComponentProps<"div">, "onChange"> {
  options: readonly OptionListOption[];
  selectionMode?: "single" | "multiple";
  defaultValue?: readonly string[];
  minSelections?: number;
  maxSelections?: number;
  onConfirm?: (values: string[]) => void | Promise<void>;
  confirmLabel?: string;
  /** Allow entering a custom answer beyond the options (opencode question's "Other"). */
  custom?: OptionListCustom;
}

const ROW =
  "flex w-full items-start gap-2.5 rounded-xl px-2 py-2 text-start transition-colors outline-none focus-visible:ring-1 focus-visible:ring-foreground/20";

function OptionBody({ option }: { option: OptionListOption }) {
  return (
    <span className="flex min-w-0 flex-1 flex-col gap-0.5">
      <span className="text-[14px] leading-5 font-medium break-words">{option.label}</span>
      {option.description ? (
        <span className="text-muted-foreground text-[12px] leading-[17px] break-words">
          {option.description}
        </span>
      ) : null}
    </span>
  );
}

/**
 * OptionList.
 *
 * Single select: click to confirm; multi select: check items then confirm via Next/Submit at the bottom;
 * also supports entering a custom answer beyond the options (opencode question's qN_custom).
 */
export function OptionList({
  options,
  selectionMode = "single",
  defaultValue,
  minSelections = 1,
  maxSelections,
  onConfirm,
  confirmLabel = "Next",
  custom,
  className,
  ...rest
}: OptionListProps) {
  const multiple = selectionMode === "multiple";
  const optionIds = new Set(options.map((o) => o.id));
  const initial = (defaultValue ?? []).filter((id) => optionIds.has(id));
  const initialCustom =
    (custom
      ? (defaultValue ?? []).find((v) => !optionIds.has(v))
      : undefined) ?? "";

  const [selected, setSelected] = useState<string[]>(initial);
  const [customText, setCustomText] = useState(initialCustom);
  const [pending, setPending] = useState<string[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [confirmed, setConfirmed] = useState<string[] | null>(null);
  const rootRef = useRef<HTMLDivElement>(null);
  const busy = pending !== null;

  const customOnly = !!custom && options.length === 0;

  const runConfirm = async (values: string[]) => {
    if (!onConfirm || busy) return;
    setError(null);
    setPending(values);
    try {
      await onConfirm(values);
      setPending(null);
      setConfirmed(values);
    } catch (err) {
      setPending(null);
      setError(err instanceof Error ? err.message : String(err));
    }
  };

  const submitCustom = () => {
    const text = customText.trim();
    if (!text || busy) return;
    void runConfirm([text]);
  };

  if (!onConfirm) {
    return (
      <div
        ref={rootRef}
        data-slot="option-list"
        className={cn(
          paper,
          "flex w-full max-w-sm flex-col gap-1 rounded-2xl p-2",
          className,
        )}
        {...rest}
      >
        {options.map((option) => {
          // Even in read-only display, mark selected options: light background + check, to review what was chosen.
          const isSelected = initial.includes(option.id);
          return (
            <div
              key={option.id}
              data-selected={isSelected || undefined}
              className={cn(
                ROW,
                isSelected && "bg-foreground/[0.07]",
                option.disabled && "text-muted-foreground",
              )}
            >
              {isSelected ? (
                <span
                  aria-hidden="true"
                  className="flex h-5 w-3.5 shrink-0 items-center justify-center"
                >
                  <Check className="text-foreground/80 size-3.5" />
                </span>
              ) : multiple ? (
                <span
                  aria-hidden="true"
                  className="flex h-5 w-3.5 shrink-0 items-center justify-center"
                >
                  <span className="border-foreground/15 flex size-3.5 rounded-[5px] border" />
                </span>
              ) : null}
              <OptionBody option={option} />
            </div>
          );
        })}
      </div>
    );
  }

  const max = Math.max(
    0,
    Math.min(maxSelections ?? options.length, options.length),
  );
  const min = Math.max(0, Math.min(minSelections, max));
  const activeIds =
    pending ?? (multiple ? selected : (confirmed ?? selected));
  const canConfirm = !busy && selected.length >= min && selected.length <= max;

  return (
    <div
      ref={rootRef}
      role="group"
      data-slot="option-list"
      data-state={busy ? "pending" : "open"}
      aria-busy={busy || undefined}
      className={cn(
        paper,
        "flex w-full max-w-sm flex-col gap-1 rounded-2xl p-2",
        className,
      )}
      {...rest}
    >
      {options.map((option) => {
        const isSelected = activeIds.includes(option.id);
        const atMax = multiple && !isSelected && selected.length >= max;
        const disabled =
          option.disabled === true || atMax || busy;
        return (
          <button
            key={option.id}
            type="button"
            {...(multiple
              ? { role: "checkbox", "aria-checked": isSelected }
              : {})}
            aria-disabled={disabled || undefined}
            disabled={option.disabled}
            onClick={() => {
              if (disabled) return;
              if (multiple) {
                setSelected((cur) =>
                  cur.includes(option.id)
                    ? cur.filter((id) => id !== option.id)
                    : cur.length < max
                      ? [...cur, option.id]
                      : cur,
                );
              } else {
                void runConfirm([option.id]);
              }
            }}
            className={cn(
              ROW,
              isSelected
                ? "bg-foreground/[0.06]"
                : !disabled && !busy
                  ? "hover:bg-foreground/[0.035]"
                  : "",
              disabled ? "text-muted-foreground" : "text-foreground/90",
              (disabled || busy) && "cursor-default",
            )}
          >
            {multiple ? (
              <span
                aria-hidden="true"
                className="flex h-5 w-3.5 shrink-0 items-center justify-center"
              >
                <span
                  className={cn(
                    "flex size-3.5 items-center justify-center rounded-[5px] border transition-colors",
                    isSelected
                      ? "border-foreground bg-foreground"
                      : "border-foreground/15",
                  )}
                >
                  {isSelected ? (
                    <Check className="text-background animate-in fade-in zoom-in-90 size-2.5 duration-200 motion-reduce:animate-none" />
                  ) : null}
                </span>
              </span>
            ) : pending?.includes(option.id) ? (
              <span
                aria-hidden="true"
                className="flex h-5 w-3.5 shrink-0 items-center justify-center"
              >
                <Loader2 className="text-muted-foreground size-3.5 animate-spin motion-reduce:animate-none" />
              </span>
            ) : isSelected ? (
              /* In single-select review, also show what was picked earlier: check + light background. */
              <span
                aria-hidden="true"
                className="flex h-5 w-3.5 shrink-0 items-center justify-center"
              >
                <Check className="text-foreground/80 size-3.5" />
              </span>
            ) : null}
            <OptionBody option={option} />
          </button>
        );
      })}

      {custom ? (
        customOnly ? (
          <div className="flex flex-col gap-2 px-2 pt-1 pb-1">
            <input
              type="text"
              value={customText}
              disabled={busy}
              placeholder={custom.placeholder ?? "输入你的回答…"}
              aria-label={custom.placeholder ?? "输入你的回答"}
              onChange={(e) => setCustomText(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter") {
                  e.preventDefault();
                  submitCustom();
                }
              }}
              className="text-foreground placeholder:text-muted-foreground w-full bg-transparent text-[14px] leading-5 outline-none disabled:opacity-50"
            />
            <div className="flex justify-end">
              <button
                type="button"
                aria-disabled={!customText.trim() || busy || undefined}
                onClick={submitCustom}
                className={cn(
                  inkButton,
                  "flex h-8 items-center gap-1.5 rounded-full px-3.5 text-xs font-medium",
                  (!customText.trim() || busy) &&
                    "cursor-default opacity-40 hover:opacity-40",
                )}
              >
                {busy ? (
                  <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" />
                ) : null}
                {confirmLabel}
              </button>
            </div>
          </div>
        ) : (
          <div
            className={cn(
              ROW,
              customText.trim()
                ? "bg-foreground/[0.06]"
                : "hover:bg-foreground/[0.035]",
              "items-center",
            )}
          >
            <input
              type="text"
              value={customText}
              disabled={busy}
              placeholder={custom.placeholder ?? "其他回答…"}
              aria-label={custom.placeholder ?? "其他回答"}
              onChange={(e) => setCustomText(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter") {
                  e.preventDefault();
                  submitCustom();
                }
              }}
              className="text-foreground placeholder:text-muted-foreground min-w-0 flex-1 bg-transparent text-[14px] leading-5 outline-none disabled:opacity-50"
            />
            {customText.trim() ? (
              <button
                type="button"
                aria-label="确认其他回答"
                disabled={busy}
                onClick={(e) => {
                  e.stopPropagation();
                  submitCustom();
                }}
                className={cn(ghostButton, "size-7 shrink-0")}
              >
                {busy ? (
                  <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" />
                ) : (
                  <ArrowRight className="size-3.5" />
                )}
              </button>
            ) : null}
          </div>
        )
      ) : null}

      {error ? (
        <p
          role="alert"
          className="px-2 pb-1 text-xs break-words text-red-600 dark:text-red-400"
        >
          {error}
        </p>
      ) : null}

      {multiple ? (
        <div className="flex items-center justify-between gap-3 px-2 pt-1.5 pb-1">
          <span className={cn(mono, "text-muted-foreground tabular-nums")}>
            {selected.length} / {max}
          </span>
          <button
            type="button"
            aria-disabled={!canConfirm || undefined}
            onClick={() => {
              if (canConfirm) void runConfirm(selected);
            }}
            className={cn(
              inkButton,
              "flex h-8 items-center gap-1.5 rounded-full px-3.5 text-xs font-medium",
              !canConfirm && "cursor-default opacity-40 hover:opacity-40",
            )}
          >
            {busy ? (
              <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" />
            ) : null}
            {confirmLabel}
          </button>
        </div>
      ) : null}
    </div>
  );
}
