"use client";

import {
  useEffect,
  useId,
  useRef,
  useState,
  type ButtonHTMLAttributes,
  type KeyboardEvent as ReactKeyboardEvent,
  type MouseEvent as ReactMouseEvent,
  type PointerEvent as ReactPointerEvent,
  type ReactNode,
} from "react";
import {
  animate,
  motion,
  useMotionValue,
  useReducedMotion,
  useTransform,
  type AnimationPlaybackControls,
} from "motion/react";
import { motionTokens } from "../lib/motion-tokens";
import {
  CANVAS_DELETE_HOLD_EVENT,
  readCanvasDeleteHold,
} from "../../../canvas/canvas-settings";

/**
 * Compact icon button that commits only after a deliberate hold. The fill
 * runs on a linear timeline via clip-path so each frame stays on the
 * compositor; an early release rewinds it with a spring, and the fill can
 * resume from wherever it stopped on a quick re-press. Space and Enter can
 * be held too. The fill is a second copy of the icon, so it changes colour
 * exactly at the fill edge without a separate colour animation.
 */
export interface HoldToConfirmIconButtonProps
  extends Omit<
    ButtonHTMLAttributes<HTMLButtonElement>,
    | "children"
    | "onClick"
    | "onDrag"
    | "onDragEnd"
    | "onDragStart"
    | "onAnimationStart"
    | "onAnimationEnd"
  > {
  /** Accessible instruction and action, for example "Hold to delete conversation". */
  label: string;
  /** Hidden keyboard/touch hint announced through aria-describedby. */
  hint: string;
  /** The decorative icon drawn on both the surface and the fill. */
  icon: ReactNode;
  /** Called once when the hold completes. */
  onConfirm: () => void;
  /** Hold length in milliseconds. */
  duration?: number;
  /** Reports when a hold starts and ends, for surrounding hints. */
  onHoldChange?: (holding: boolean) => void;
  className?: string;
  style?: ButtonHTMLAttributes<HTMLButtonElement>["style"];
}

export function HoldToConfirmIconButton({
  label,
  hint,
  icon,
  onConfirm,
  duration = 1200,
  onHoldChange,
  className,
  style,
  disabled = false,
  ...props
}: HoldToConfirmIconButtonProps) {
  const reduced = useReducedMotion() ?? false;
  const hintId = useId();
  const [requireHold, setRequireHold] = useState(readCanvasDeleteHold);
  const [holding, setHolding] = useState(false);
  const progress = useMotionValue(0);
  const scale = useMotionValue(1);
  const clipPath = useTransform(progress, (value) => {
    const clamped = Math.min(1, Math.max(0, value));
    return `inset(0 ${((1 - clamped) * 100).toFixed(3)}% 0 0)`;
  });
  const source = useRef<"pointer" | "key" | null>(null);
  const pointerType = useRef("mouse");
  const fill = useRef<AnimationPlaybackControls | null>(null);
  const press = useRef<AnimationPlaybackControls | null>(null);
  const button = useRef<HTMLButtonElement>(null);
  const wasDisabled = useRef(disabled);

  function pressTo(pressed: boolean) {
    press.current?.stop();
    if (reduced) {
      scale.jump(1);
      return;
    }
    press.current = animate(scale, pressed ? 0.94 : 1, motionTokens.spring.snappy);
  }

  function rewind() {
    fill.current?.stop();
    if (reduced) progress.jump(0);
    else
      fill.current = animate(progress, 0, {
        ...motionTokens.spring.smooth,
        velocity: 0,
      });
  }

  function stopHolding() {
    source.current = null;
    setHolding(false);
    onHoldChange?.(false);
    pressTo(false);
  }

  function complete() {
    if (!source.current) return;
    stopHolding();
    if (pointerType.current === "touch") navigator.vibrate?.(12);
    onConfirm();
  }

  function begin(from: "pointer" | "key") {
    if (disabled || source.current) return;
    // A completed hold that stayed mounted (e.g. the delete failed) must not
    // make the next press finish instantly.
    if (progress.get() >= 0.999) progress.jump(0);
    source.current = from;
    setHolding(true);
    onHoldChange?.(true);
    pressTo(true);
    fill.current?.stop();
    fill.current = animate(progress, 1, {
      duration: ((1 - progress.get()) * duration) / 1000,
      ease: "linear",
      onComplete: complete,
    });
  }

  function release() {
    if (!source.current) return;
    stopHolding();
    rewind();
  }

  useEffect(() => {
    const sync = () => setRequireHold(readCanvasDeleteHold());
    window.addEventListener(CANVAS_DELETE_HOLD_EVENT, sync);
    window.addEventListener("storage", sync);
    return () => {
      window.removeEventListener(CANVAS_DELETE_HOLD_EVENT, sync);
      window.removeEventListener("storage", sync);
    };
  }, []);

  useEffect(
    () => () => {
      fill.current?.stop();
      press.current?.stop();
    },
    [],
  );

  // If a completed hold comes back enabled (for example after a failed
  // request), drain the fill so the next attempt starts from rest.
  useEffect(() => {
    if (wasDisabled.current && !disabled && !source.current && progress.get() > 0) {
      rewind();
    }
    wasDisabled.current = disabled;
  }, [disabled, progress]);

  function onPointerDown(event: ReactPointerEvent<HTMLButtonElement>) {
    if (!event.isPrimary || event.button !== 0) return;
    pointerType.current = event.pointerType;
    if (!requireHold) return;
    event.currentTarget.setPointerCapture(event.pointerId);
    begin("pointer");
  }

  function onPointerMove(event: ReactPointerEvent<HTMLButtonElement>) {
    if (source.current !== "pointer") return;
    // Sliding well off the button cancels, the way a native press does.
    const box = event.currentTarget.getBoundingClientRect();
    const slack = 24;
    if (
      event.clientX < box.left - slack ||
      event.clientX > box.right + slack ||
      event.clientY < box.top - slack ||
      event.clientY > box.bottom + slack
    ) {
      release();
    }
  }

  function onKeyDown(event: ReactKeyboardEvent<HTMLButtonElement>) {
    if (!requireHold) return;
    if (event.key !== " " && event.key !== "Enter") return;
    event.preventDefault();
    if (!event.repeat) begin("key");
  }

  function onKeyUp(event: ReactKeyboardEvent<HTMLButtonElement>) {
    if (!requireHold) return;
    if (event.key !== " " && event.key !== "Enter") return;
    event.preventDefault();
    if (source.current === "key") release();
  }

  function onClick(event: ReactMouseEvent<HTMLButtonElement>) {
    event.stopPropagation();
    if (!requireHold && !disabled) {
      if (pointerType.current === "touch") navigator.vibrate?.(12);
      onConfirm();
    }
  }

  return (
    <>
      <motion.button
        {...props}
        ref={button}
        type="button"
        className={className}
        style={style ? { ...style, scale } : { scale }}
        disabled={disabled}
        data-state={holding ? "holding" : "idle"}
        aria-label={label}
        aria-describedby={requireHold ? hintId : undefined}
        onPointerDown={onPointerDown}
        onPointerMove={onPointerMove}
        onPointerUp={release}
        onPointerCancel={release}
        onLostPointerCapture={release}
        onKeyDown={onKeyDown}
        onKeyUp={onKeyUp}
        onBlur={release}
        onContextMenu={(event) => event.preventDefault()}
        onClick={onClick}
      >
        <span className="hold-confirm__surface" aria-hidden="true">
          {icon}
        </span>
        <motion.span
          className="hold-confirm__fill"
          style={{ clipPath }}
          aria-hidden="true"
        >
          {icon}
        </motion.span>
      </motion.button>
      <span id={hintId} className="sr-only">
        {hint}
      </span>
    </>
  );
}
