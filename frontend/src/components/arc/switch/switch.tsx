"use client";

import { forwardRef, useState } from "react";
import type { ComponentProps, MouseEvent, PointerEvent, KeyboardEvent, FocusEvent } from "react";
import { motion, useReducedMotion } from "motion/react";
import type { Transition } from "motion/react";
import { motionTokens } from "../lib/motion-tokens";
import styles from "./switch.module.css";

export interface SwitchProps
  extends Omit<ComponentProps<"button">, "children" | "onChange"> {
  /** Current on/off value. */
  checked: boolean;
  onCheckedChange: (checked: boolean) => void;
  /** Accessible name; the visible row label lives beside the switch. */
  label: string;
  disabled?: boolean;
  className?: string;
}

/** Track inner width (42 - 6 padding) minus the 18px thumb; keep in sync with switch.module.css. */
const size = 18;
const travel = 18;
/** How far the thumb widens toward the other side while pressed. */
const stretch = 5;
/** Critically damped: the thumb lands on its end without overshooting the state it reports. */
const glide: Transition = { ...motionTokens.spring.snappy };

function readUiScale(): number {
  try {
    const raw = getComputedStyle(document.documentElement).getPropertyValue("--ui-scale");
    const parsed = parseFloat(raw);
    return Number.isFinite(parsed) && parsed > 0 ? parsed : 1;
  } catch {
    return 1;
  }
}

/**
 * Arc UI switch.
 *
 * A compact pill track with one sliding thumb. The thumb widens toward the
 * other side while held (like a held finger) and travels on a spring when
 * released. The whole control is a single native button with role="switch".
 */
export const Switch = forwardRef<HTMLButtonElement, SwitchProps>(function Switch(
  {
    checked,
    onCheckedChange,
    label,
    disabled = false,
    className,
    onClick,
    onPointerDown,
    onPointerUp,
    onPointerLeave,
    onPointerCancel,
    onKeyDown,
    onKeyUp,
    onBlur,
    ...props
  },
  ref,
) {
  const reduceMotion = useReducedMotion();
  const [pressed, setPressed] = useState(false);
  const scale = readUiScale();
  const extra = pressed && !reduceMotion && !disabled ? stretch * scale : 0;
  const thumbWidth = size * scale + extra;
  const thumbX = checked ? travel * scale - extra : 0;

  const handleClick = (event: MouseEvent<HTMLButtonElement>) => {
    onClick?.(event);
    if (!event.defaultPrevented) onCheckedChange(!checked);
  };
  const handlePointerDown = (event: PointerEvent<HTMLButtonElement>) => {
    onPointerDown?.(event);
    if (event.button === 0) setPressed(true);
  };
  const handlePointerUp = (event: PointerEvent<HTMLButtonElement>) => {
    onPointerUp?.(event);
    setPressed(false);
  };
  const handlePointerLeave = (event: PointerEvent<HTMLButtonElement>) => {
    onPointerLeave?.(event);
    setPressed(false);
  };
  const handlePointerCancel = (event: PointerEvent<HTMLButtonElement>) => {
    onPointerCancel?.(event);
    setPressed(false);
  };
  const handleKeyDown = (event: KeyboardEvent<HTMLButtonElement>) => {
    onKeyDown?.(event);
    if (event.key === " ") setPressed(true);
  };
  const handleKeyUp = (event: KeyboardEvent<HTMLButtonElement>) => {
    onKeyUp?.(event);
    if (event.key === " ") setPressed(false);
  };
  const handleBlur = (event: FocusEvent<HTMLButtonElement>) => {
    onBlur?.(event);
    setPressed(false);
  };

  return (
    <button
      {...props}
      ref={ref}
      type="button"
      role="switch"
      aria-label={label}
      aria-checked={checked}
      disabled={disabled}
      data-checked={checked || undefined}
      data-pressed={pressed || undefined}
      data-disabled={disabled || undefined}
      className={[styles.root, className].filter(Boolean).join(" ")}
      onClick={handleClick}
      onPointerDown={handlePointerDown}
      onPointerUp={handlePointerUp}
      onPointerLeave={handlePointerLeave}
      onPointerCancel={handlePointerCancel}
      onKeyDown={handleKeyDown}
      onKeyUp={handleKeyUp}
      onBlur={handleBlur}
    >
      <motion.span
        className={styles.thumb}
        aria-hidden="true"
        initial={false}
        animate={{ x: thumbX, width: thumbWidth }}
        transition={
          reduceMotion
            ? { duration: 0 }
            : { x: glide, width: motionTokens.spring.snappy }
        }
      />
    </button>
  );
});

export default Switch;
