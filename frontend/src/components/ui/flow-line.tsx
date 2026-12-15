/* FlowLine — archify's Ambient Flow, ported to React.
   A drawn route with an optional dashed rail and arrowhead, and a travelling
   comet when live: wake · glow · halo · tail · head, a sparking tail, a
   landing ripple and a target-node glow. Recipe measured from the archify
   renderer (assets/template.html + renderers/shared/geometry.mjs):
     speed 280px/s · cubic-bezier(0.45, 0.05, 0.35, 1)
     peaks halo .17 / glow .5 / tail .42 / head .95 / wake .3 / ripple .65
     headLen = clamp(len·0.03, 7, 14) · haloLen = clamp(len·0.07, 12, 22)
     tail = sparking dashes (len≥120: "2.5 2 4 3 5.5 4.5 8 …")
   Animations are WAAPI on stroke-dashoffset + opacity — no per-frame JS. */
"use client";

import { useEffect, useId, useLayoutEffect, useRef, useState } from "react";

export interface FlowLineProps {
  /** the SVG path data */
  d: string;
  /** tone colour of the line (any CSS colour) */
  color?: string;
  /** base stroke width (default 1.75) */
  width?: number;
  /** draw the base as a dashed rail — lanes' flow curves */
  dashed?: boolean;
  /** base dash pattern when dashed (default "3 3") */
  dash?: string;
  /** put an arrowhead at the path's end */
  arrow?: boolean;
  /** run the comet: true loops with `rest` between passes, "once" fills and stops */
  live?: boolean | "once";
  /** travel from the path end backwards (crew's return hops) */
  backward?: boolean;
  /** ms for one pass; default derives from length at 280px/s (clamped) */
  duration?: number;
  /** ms of dark time between passes when live === true (default 900) */
  rest?: number;
  /** ms before the pass starts */
  delay?: number;
  /** stroke a mask-coloured underlay beneath the line (default false) */
  cut?: boolean;
  /** the page surface the line sits on — used by the mask underlay */
  maskColor?: string;
  className?: string;
  /** the layers' peak opacities (defaults are the measured archify values) */
  peaks?: Partial<Record<"halo" | "glow" | "tail" | "head" | "wake" | "ripple", number>>;
  /** show the landing ripple (default true) */
  ripple?: boolean;
  /** glow the element at the path's end while the comet lands (default false) */
  targetGlow?: boolean;
  /** id of the node to glow — looked up in the DOM by [data-agent-id] */
  targetId?: string;
  /** fire when the comet reaches the end (drives relay choreography) */
  onArrive?: () => void;
}

const PEAKS = { halo: 0.17, glow: 0.5, tail: 0.42, head: 0.95, wake: 0.3, ripple: 0.65 };

/** the sparking tail pattern, measured from archify's builder */
function tailPattern(len: number): { pattern: string; length: number } {
  if (len >= 120) {
    return { pattern: `2.5 2 4 3 5.5 4.5 8 ${(len - 30).toFixed(1)}`, length: 30 };
  }
  if (len >= 60) {
    return { pattern: `3 3 7 ${(len - 13).toFixed(1)}`, length: 13 };
  }
  return { pattern: `5 ${Math.max(4, len - 5).toFixed(1)}`, length: 5 };
}

export function FlowLine({
  d,
  color = "currentColor",
  width = 1.75,
  dashed = false,
  dash = "3 3",
  arrow = false,
  live = false,
  backward = false,
  duration,
  rest = 900,
  delay = 0,
  cut = false,
  maskColor = "#ffffff",
  className = "",
  peaks,
  ripple = true,
  targetGlow = false,
  targetId,
  onArrive,
}: FlowLineProps) {
  const uid = useId().replace(/[^a-zA-Z0-9_-]/g, "");
  const markerId = `flow-arrow-${uid}`;
  const pathRef = useRef<SVGPathElement>(null);
  const haloRef = useRef<SVGPathElement>(null);
  const glowRef = useRef<SVGPathElement>(null);
  const tailRef = useRef<SVGPathElement>(null);
  const headRef = useRef<SVGPathElement>(null);
  const wakeRef = useRef<SVGPathElement>(null);
  const rippleRef = useRef<SVGCircleElement>(null);
  const [len, setLen] = useState(0);
  const [endPt, setEndPt] = useState<{ x: number; y: number } | null>(null);

  const arriveRef = useRef(onArrive);
  arriveRef.current = onArrive;

  /* `peaks` is usually an inline object literal, so its identity changes on
     every parent render. Serialising it keeps that out of the effect's keys —
     otherwise the whole animation restarted for reasons the viewer cannot see. */
  const peaksKey = JSON.stringify(peaks ?? {});

  useLayoutEffect(() => {
    const el = pathRef.current;
    if (!el) return;
    const total = el.getTotalLength();
    setLen(total);
    try {
      const p = el.getPointAtLength(backward ? 0 : total);
      setEndPt({ x: p.x, y: p.y });
    } catch {
      setEndPt(null);
    }
  }, [d, backward]);

  useEffect(() => {
    if (!live || !len) return;
    /* reduced motion: keep the static rail, skip the comet */
    if (window.matchMedia("(prefers-reduced-motion: reduce)").matches) return;

    const peak = { ...PEAKS, ...peaks };
    const once = live === "once";
    const pass = duration ?? Math.min(1500, Math.max(420, (len / 280) * 1000));
    const cycle = once ? pass : pass + rest;
    const v = pass / cycle; /* the visible fraction of a looping cycle */

    const anims: Animation[] = [];
    const timers: number[] = [];

    /* --- the comet layers -------------------------------------------------
       Every layer carries a dash of its own length and glides from fully
       before the path to fully past it; `shift` trails it behind the head. */
    const layer = (
      el: SVGPathElement | null,
      dashLen: number,
      peakValue: number,
      shift = 0,
      easing = "cubic-bezier(0.45, 0.05, 0.35, 1)",
      dasharray?: string,
    ) => {
      if (!el) return;
      el.style.strokeDasharray = dasharray ?? `${dashLen} ${len + 2 * dashLen}`;
      const start = backward ? -len : dashLen + shift;
      const end = backward ? dashLen - shift : -len + shift;
      const offsetFrames: Keyframe[] = once
        ? [{ strokeDashoffset: start }, { strokeDashoffset: end }]
        : [
            { offset: 0, strokeDashoffset: start },
            { offset: v, strokeDashoffset: end },
            { offset: 1, strokeDashoffset: end },
          ];
      const opacityFrames: Keyframe[] = once
        ? [
            { opacity: 0 },
            { opacity: peakValue, offset: 0.1 },
            { opacity: peakValue, offset: 0.72 },
            { opacity: peakValue * 0.5, offset: 0.88 },
            { opacity: 0 },
          ]
        : [
            { offset: 0, opacity: 0 },
            { offset: v * 0.12, opacity: peakValue },
            { offset: v * 0.82, opacity: peakValue },
            { offset: v, opacity: 0 },
            { offset: 1, opacity: 0 },
          ];
      anims.push(
        el.animate(offsetFrames, {
          duration: cycle,
          delay,
          easing,
          iterations: once ? 1 : Infinity,
          fill: once ? "both" : "none",
        }),
      );
      anims.push(
        el.animate(opacityFrames, {
          duration: cycle,
          delay,
          easing: "ease",
          iterations: once ? 1 : Infinity,
          fill: once ? "both" : "none",
        }),
      );
    };

    /* the measured proportions: a slim head, a wider halo around it, and a
       sparking tail behind — all capped so long edges stay streaks */
    const headLen = Math.min(14, Math.max(7, len * 0.03));
    const haloLen = Math.min(22, Math.max(12, len * 0.07));
    const tail = tailPattern(len);

    layer(glowRef.current, haloLen, peak.glow, (haloLen - headLen) / 2);
    layer(haloRef.current, haloLen, peak.halo, (haloLen - headLen) / 2);
    layer(tailRef.current, tail.length, peak.tail, tail.length - headLen, undefined, tail.pattern);
    layer(headRef.current, headLen, peak.head, 0, "cubic-bezier(0.45, 0, 0.3, 1)");

    /* the wake: the travelled path lights softly behind the head, then fades */
    const wake = wakeRef.current;
    if (wake) {
      wake.style.strokeDasharray = dashed ? dash : "none";
      anims.push(
        wake.animate(
          once
            ? [
                { opacity: 0 },
                { opacity: peak.wake, offset: 0.3 },
                { opacity: peak.wake, offset: 0.9 },
                { opacity: 0 },
              ]
            : [
                { offset: 0, opacity: 0 },
                { offset: v * 0.3, opacity: peak.wake },
                { offset: v * 0.9, opacity: peak.wake },
                { offset: v, opacity: 0 },
                { offset: 1, opacity: 0 },
              ],
          {
            duration: cycle,
            delay,
            iterations: once ? 1 : Infinity,
            fill: once ? "both" : "none",
          },
        ),
      );
    }

    /* --- the landing ripple: r 2 → 20, fading out ----------------------- */
    const rip = rippleRef.current;
    if (ripple && rip) {
      anims.push(
        rip.animate(
          once
            ? [
                { r: 2, opacity: 0 },
                { r: 2, opacity: peak.ripple, offset: 0.72 },
                { r: 20, opacity: 0, offset: 1 },
              ]
            : [
                { offset: 0, r: 2, opacity: 0 },
                { offset: v * 0.78, r: 2, opacity: peak.ripple },
                { offset: v * 0.92, r: 11, opacity: peak.ripple * 0.6 },
                { offset: v, r: 20, opacity: 0 },
                { offset: 1, r: 20, opacity: 0 },
              ],
          {
            duration: cycle,
            delay,
            iterations: once ? 1 : Infinity,
            fill: once ? "both" : "none",
          },
        ),
      );
    }

    /* --- the target node glows while the comet lands --------------------
       This animation is deliberately NOT tracked in `anims`: the FlowLine
       unmounts the moment the hop lands, and cancelling the glow with it is
       what made the halo vanish instantly. It runs on its own timeline and
       fades out over ~1.1s after the landing. */
    let glowEl: HTMLElement | null = null;
    if (targetGlow && targetId) {
      glowEl = document.querySelector<HTMLElement>(`[data-agent-id="${targetId}"] .ui-crd`);
    }
    if (glowEl) {
      const landAt = delay + pass * 0.86;
      const tail = 1100; /* the halo's own fade, after the comet is gone */
      const glowFrames: Keyframe[] = [
        { filter: "none" },
        { filter: `drop-shadow(0 0 0px ${color})` },
        { filter: `drop-shadow(0 0 16px ${color})`, offset: 0.14 },
        { filter: `drop-shadow(0 0 16px ${color})`, offset: 0.42 },
        { filter: `drop-shadow(0 0 4px ${color})`, offset: 0.72 },
        { filter: "none" },
      ];
      glowEl.animate(glowFrames, {
        duration: tail + 220,
        delay: landAt - 140,
        easing: "ease-out",
        fill: "none",
      });
    }

    /* --- relay choreography: report the landing so the next hop may start */
    /* Read the callback through the ref, NOT the prop. A prop in the dependency
       list meant every parent render (the crew ticks its clock once a second)
       cancelled and rebuilt this whole animation: the comet restarted from zero
       before its 86% landing point, so `onArrive` never fired, the flow layer
       never unmounted, and the handoff appeared to loop forever. */
    if (arriveRef.current) {
      const at = delay + pass * 0.86;
      if (once) {
        timers.push(window.setTimeout(() => arriveRef.current?.(), at));
      } else {
        /* looping lines re-fire every cycle */
        let cancelled = false;
        const tick = () => {
          if (cancelled) return;
          arriveRef.current?.();
          timers.push(window.setTimeout(tick, cycle));
        };
        timers.push(window.setTimeout(tick, at));
        anims.push({ cancel: () => { cancelled = true; } } as unknown as Animation);
      }
    }

    return () => {
      timers.forEach((x) => window.clearTimeout(x));
      anims.forEach((a) => a.cancel());
    };
    /* Deliberately no `onArrive` / `peaks` here: the callback is read from the
       ref and the peaks are reduced to `peaksKey`, so an unrelated re-render of
       the parent cannot restart the comet. */
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [live, len, duration, rest, delay, backward, peaksKey, ripple, targetGlow, targetId, dashed, dash, color]);

  return (
    <g className={className} style={{ color }} aria-hidden="true">
      {arrow && (
        <defs>
          <marker
            id={markerId}
            markerWidth="10"
            markerHeight="7"
            refX="9"
            refY="3.5"
            orient="auto"
          >
            <polygon points="0 0, 10 3.5, 0 7" fill={color} />
          </marker>
        </defs>
      )}
      {/* a mask stroke punches a clean gap through whatever sits beneath */}
      {cut && (
        <path
          d={d}
          fill="none"
          stroke={maskColor}
          strokeWidth={width + 3.6}
          strokeLinecap="round"
          strokeLinejoin="round"
          pointerEvents="none"
        />
      )}
      {/* the static rail */}
      <path
        ref={pathRef}
        d={d}
        fill="none"
        stroke={color}
        strokeWidth={width}
        strokeLinecap="round"
        strokeLinejoin="round"
        strokeDasharray={dashed ? dash : undefined}
        markerEnd={arrow ? `url(#${markerId})` : undefined}
        pointerEvents="none"
      />
      {/* the comet layers — invisible until the effect lights them */}
      <path ref={wakeRef} d={d} className="flow-line-layer flow-line-wake" />
      <path ref={glowRef} d={d} className="flow-line-layer flow-line-glow" />
      <path ref={haloRef} d={d} className="flow-line-layer flow-line-halo" />
      <path ref={tailRef} d={d} className="flow-line-layer flow-line-tail" />
      <path ref={headRef} d={d} className="flow-line-layer flow-line-head" />
      {/* the landing ripple, parked at the path's end */}
      {ripple && endPt && (
        <circle
          ref={rippleRef}
          cx={endPt.x}
          cy={endPt.y}
          r={2}
          className="flow-line-ripple"
        />
      )}
    </g>
  );
}

export default FlowLine;
