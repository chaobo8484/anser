"use client";

import {
  forwardRef,
  useEffect,
  useState,
  type ChangeEvent,
  type FocusEvent,
  type KeyboardEvent,
} from "react";
import { Minus, Plus } from "lucide-react";
import { ArcButton } from "../button/button";
import styles from "./number-input.module.css";

export interface ArcNumberInputProps {
  /** Accessible name of the field. */
  label: string;
  /** Current committed value. `null` renders an empty, loading field. */
  value: number | null;
  onValueChange: (value: number) => void;
  min?: number;
  max?: number;
  /** Step used by the stepper buttons and ArrowUp / ArrowDown. */
  step?: number;
  /** Decimal places kept when committing; 0 means integers. */
  precision?: number;
  /** Leading unit or currency symbol, e.g. `$`. */
  prefix?: string;
  /** Trailing unit, e.g. `min`. */
  suffix?: string;
  /** Custom display formatter for the committed value (e.g. 3M / 500K). */
  formatValue?: (value: number | null) => string;
  /** Custom parser for the draft text. Return null when it is invalid. */
  parseValue?: (raw: string) => number | null;
  /** Tooltip / hover hint explaining accepted formats. */
  inputTitle?: string;
  placeholder?: string;
  disabled?: boolean;
  className?: string;
}

function formatNumber(value: number | null, precision: number): string {
  if (value === null || !Number.isFinite(value)) return "";
  if (precision > 0) {
    return String(Number(value.toFixed(precision)));
  }
  return String(Math.round(value));
}

function clampNumber(value: number, min: number, max: number | undefined, precision: number): number {
  let next = Math.max(min, max === undefined ? value : Math.min(max, value));
  if (precision > 0) next = Number(next.toFixed(precision));
  else next = Math.round(next);
  return next;
}

function parseDraft(raw: string): number | null {
  const normalized = raw.trim().replace(/,/g, "");
  if (normalized === "") return 0;
  const parsed = Number(normalized);
  if (!Number.isFinite(parsed) || parsed < 0) return null;
  return parsed;
}

/**
 * Compact number field.
 *
 * A compact surface with a tabular input and quiet minus / plus steppers.
 * It commits on blur, Enter, or a stepper click, so callers only see valid
 * non-negative numbers. ArrowUp / ArrowDown work like the native number input
 * without showing the browser's unstyled spin buttons.
 */
export const ArcNumberInput = forwardRef<HTMLInputElement, ArcNumberInputProps>(
  function ArcNumberInput(
    {
      label,
      value,
      onValueChange,
      min = 0,
      max,
      step = 1,
      precision = 0,
      prefix,
      suffix,
      formatValue,
      parseValue,
      inputTitle,
      placeholder,
      disabled = false,
      className,
    },
    forwardedRef,
  ) {
    const [focused, setFocused] = useState(false);
    const format = (next: number | null) =>
      formatValue ? formatValue(next) : formatNumber(next, precision);
    const parse = (raw: string) => (parseValue ? parseValue(raw) : parseDraft(raw));
    const [draft, setDraft] = useState(() => format(value));

    useEffect(() => {
      if (!focused) setDraft(formatValue ? formatValue(value) : formatNumber(value, precision));
    }, [focused, formatValue, precision, value]);

    const setRef = (node: HTMLInputElement | null) => {
      if (typeof forwardedRef === "function") forwardedRef(node);
      else if (forwardedRef) forwardedRef.current = node;
    };

    const commit = (raw: string) => {
      const parsed = parse(raw);
      if (parsed === null) {
        setDraft(format(value));
        return;
      }
      const next = clampNumber(parsed, min, max, precision);
      setDraft(format(next));
      if (next !== value) onValueChange(next);
    };

    const nudge = (direction: 1 | -1) => {
      if (disabled) return;
      const base = parse(draft) ?? value ?? min;
      const next = clampNumber(base + direction * step, min, max, precision);
      setDraft(format(next));
      if (next !== value) onValueChange(next);
    };

    const handleChange = (event: ChangeEvent<HTMLInputElement>) => {
      const next = event.target.value.replace(/，/g, ",");
      const allowed = parseValue ? /^[\d.,\s]*[kKmM]?$/ : /^\d*[.,]?\d*$/;
      if (!allowed.test(next)) return;
      setDraft(next);
    };

    const handleFocus = (event: FocusEvent<HTMLInputElement>) => {
      setFocused(true);
      event.currentTarget.select();
    };

    const handleBlur = (event: FocusEvent<HTMLInputElement>) => {
      setFocused(false);
      commit(event.currentTarget.value);
    };

    const handleKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
      if (event.key === "Enter") {
        event.preventDefault();
        event.currentTarget.blur();
        return;
      }
      if (event.key === "ArrowUp") {
        event.preventDefault();
        nudge(1);
        return;
      }
      if (event.key === "ArrowDown") {
        event.preventDefault();
        nudge(-1);
      }
    };

    const current = parse(draft) ?? value ?? min;
    const atMin = current <= min;
    const atMax = max !== undefined && current >= max;

    return (
      <div
        className={[styles.root, className].filter(Boolean).join(" ")}
        data-disabled={disabled || undefined}
      >
        {prefix ? <span className={styles.affix}>{prefix}</span> : null}
        <input
          ref={setRef}
          type="text"
          inputMode={precision > 0 ? "decimal" : "numeric"}
          className={styles.input}
          value={draft}
          aria-label={label}
          title={inputTitle}
          placeholder={placeholder}
          disabled={disabled}
          autoComplete="off"
          spellCheck={false}
          onChange={handleChange}
          onFocus={handleFocus}
          onBlur={handleBlur}
          onKeyDown={handleKeyDown}
        />
        {suffix ? <span className={styles.affix}>{suffix}</span> : null}
        <span className={styles.steps}>
          <ArcButton
            variant="ghost"
            className={styles.step}
            aria-label={`减少${label}`}
            disabled={disabled || atMin}
            tabIndex={-1}
            onPointerDown={(event) => event.preventDefault()}
            onClick={() => nudge(-1)}
          >
            <Minus size={13} strokeWidth={2} aria-hidden="true" />
          </ArcButton>
          <ArcButton
            variant="ghost"
            className={styles.step}
            aria-label={`增加${label}`}
            disabled={disabled || atMax}
            tabIndex={-1}
            onPointerDown={(event) => event.preventDefault()}
            onClick={() => nudge(1)}
          >
            <Plus size={13} strokeWidth={2} aria-hidden="true" />
          </ArcButton>
        </span>
      </div>
    );
  },
);

export default ArcNumberInput;
