import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { createPortal } from "react-dom";
import type { KeyboardEvent, ReactNode } from "react";
import { Avatar } from "./avatar";
import { Badge } from "./badge";
import type { BadgeTone } from "./badge";
import { Card, CardHeader, CardContent, CardFooter } from "./card";
import { ModelIcon, brandOf, brandLabel } from "./model-icon";
import { PluginIcon, pluginOf, pluginLabel } from "./plugin-icon";
import { AgentIcon, type AgentIconName } from "./agent-icon";
import { copyFor, formatElapsed, type CrewCopy, type CrewLocale } from "./crew-copy";
import { Spinner } from "./spinner";
import { roundedPath, pointsAttr, type Pt2 } from "./rounded-path";
import { FlowLine } from "./flow-line";
import { MorphSelect, type MorphSelectItem } from "../arc/morph-select/morph-select";

/* ------------------------------------------------------------------ */
/* Types                                                              */
/* ------------------------------------------------------------------ */

export type CrewStatus =
  | "active"
  | "idle"
  | "paused"
  | "waiting"
  | "done"
  | "failed"
  /** 上游未完成，这一节点没有执行。
      和 failed 分开：它没有出错，只是不需要跑。
      合并成 failed 会让整条链看起来全是红的，
      掩盖「真正出问题的只有一个」这个事实。 */
  | "skipped"
  /** 合并遇到冲突，改动都在，只差一个决定。
      和 failed 分开：代码可能是对的，只是两条改动碰到了同一处。
      标成 failed 会让人以为节点坏了，而实际要做的只是选一边。 */
  | "needs_review";

/** A tool this agent is calling, or has just called. `name` is what the chip
    says and the brand mark is looked up from it, unless `logo` overrides.

    This is not the agent's configuration — it is what the run is doing right
    now, read off the tool calls in the transcript. A caller that knows the
    truth can pass the tools a running agent is using; one that does not should
    leave it out and let the live tray (`toolsInUse`) report them instead. */
export interface CrewTool {
  logo?: ReactNode;
  name: string;
  /** The call is in flight: the chip is marked and its mark pulses. */
  active?: boolean;
}

export interface CrewLastHandoff {
  from: string;
  text: string;
}

/** A live dispatch: this agent has just handed its work to `to`. Resolved from
    the `handoffs` event stream against the tree currently on screen, so a
    handoff from another project never leaks into this one's plate. */
export interface CrewDispatch {
  /** the receiving agent's name, already resolved for display */
  to: string;
  label?: string;
}

export interface CrewAgent {
  id: string;
  name: string;
  model?: string;
  modelLogo?: ReactNode;
  logo?: ReactNode;
  /** The card's header mark: a lobehub agent icon name. Overrides `logo` and
      the generated pixel mark, so a run that is plainly "Claude Code" can wear
      Claude Code's mark instead of a pattern derived from its id. */
  icon?: AgentIconName;
  status: CrewStatus;
  activity?: string;
  /** Why the agent failed — shown on failed cards (one line) and in the panel */
  error?: string;
  /** How full the context window is, 0鈥?. */
  context?: number;
  contextLimit?: number;
  /** When this run last compacted its history (ms epoch). Changing it replays the
      bar's retract animation, which is how the reset is made to read as an event
      instead of as a value that quietly changed. */
  compactedAt?: number;
  /** The context value just before that compaction, so the bar can retract from
      where it actually was instead of from a guess. */
  compactedFrom?: number;
  /** When this run started summarising its history (ms epoch). While it is set
      the bar stops reporting: the fill goes neutral and the readout says the
      window is being compacted, because the number on screen is already
      history. Cleared when the summary lands, together with `compactedAt`. */
  compactingSince?: number;
  tools?: CrewTool[];
  last?: CrewLastHandoff;
  task?: string;
  /** What the agent needs approved — shown on waiting cards (needs-you states) */
  approval?: CrewApproval;
  /** The agent this one most recently handed work to. Seeds the sending card's
      foot plate ("Handed to Coder"); a live `handoffs` event for the same
      sender overrides it. Use this when the tree is loaded mid-run. */
  dispatch?: string;
  /** Optional note that travels with `dispatch` */
  dispatchLabel?: string;
  /** Start timestamp (ms). */
  started?: number;
  /** End timestamp (ms). */
  ended?: number;
  cost?: number;
  /** 这个节点提交到哪条分支、提交号是什么。空表示没提交。 */
  branch?: string;
  commit?: string;
  /** 这次运行有合并结果等着被接受。只在主控上出现。 */
  acceptable?: boolean;
  /** 已经被接受过了。 */
  accepted?: boolean;
  children?: CrewAgent[];
}

export interface CrewHandoff {
  id: string;
  from: string;
  to: string;
  label?: string;
}

/** What a waiting agent asks to have approved — renders on the card tray
    (one line) and structured in the details panel */
export interface CrewApproval {
  /** One-line summary, e.g. "run rm -rf dist && npm run build" */
  summary: string;
  /** Optional detail lines: files touched, budget, command output so far */
  detail?: string[];
}

export interface CrewProject {
  id: string;
  name: string;
  working?: number;
  needsYou?: number;
  /** how many agents in this project are in a failed state */
  failed?: number;
  /** how many are finished. Distinguishes "all done" from "nothing started":
      both are zero working / waiting / failed, and without this a completed
      project would look empty in the switcher. */
  done?: number;
}

export type CrewSteerAction =
  | "message"
  | "pause"
  | "stop"
  | "resume"
  | "approve"
  | "decline"
  | "retry";

/** 接受或丢弃一次运行的合并结果。
    和 steer 分开：它们是运行级的动作，作用于整次运行，
    而不是某一张卡片上的 agent。 */
export type CrewRunAction = "accept" | "discard";

export interface AgentCrewProps {
  /** The lead — its children sit side by side below it. */
  root: CrewAgent;
  handoffs?: CrewHandoff[];
  title?: string;
  projects?: CrewProject[];
  project?: string;
  onProjectChange?: (id: string) => void;
  /** UI copy language. Defaults to English. */
  locale?: CrewLocale;
  /** Steering a card's agent. Return a promise that rejects to surface the
      failure inline on the panel (the button recovers, the error shows) */
  onSteer?: (
    agent: CrewAgent,
    action: CrewSteerAction,
    message?: string,
  ) => void | Promise<void>;
  /** 接受或丢弃这次运行的合并结果。不传则不显示这两个按钮。 */
  onRunAction?: (action: CrewRunAction) => void | Promise<void>;
  onSelect?: (agent: CrewAgent) => void;
  formatCost?: (amount: number) => string;
  className?: string;
}

/* ------------------------------------------------------------------ */
/* Helpers                                                            */
/* ------------------------------------------------------------------ */

/* The accent, and the only accent. The reference gives every agent the same
   blue — the tree is read by shape and status, not by hue, so a per-agent
   palette (indigo / green / purple / cyan) turned the crew into a rainbow and
   made the status colours harder to spot. The value is the reference's own. */
const ACCENT = "#0190fe";

/** Stable colour per agent id. Kept as a function so call sites do not change;
    it returns the one accent now that the crew is monochrome by design. */
function colorFor(_id: string): string {
  return ACCENT;
}

function clampContext(c?: number): number {
  if (typeof c !== "number" || Number.isNaN(c)) return 0;
  return Math.min(1, Math.max(0, c));
}

function fmtTokens(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return "0";
  if (n >= 1000) return `${Math.round(n / 1000)}k`;
  return `${Math.round(n)}`;
}

const dollars = (amount: number): string => {
  if (!Number.isFinite(amount)) return "";
  if (amount <= 0) return "<$0.01";
  return `$${amount.toFixed(2)}`;
};

const STATUS_META: Record<
  CrewStatus,
  { dot: string; cardRing: string }
> = {
  active: { dot: "#10b981", cardRing: "" },
  idle: { dot: "#a1a1aa", cardRing: "" },
  paused: { dot: "#a1a1aa", cardRing: "" },
  waiting: { dot: "#f59e0b", cardRing: "ring-2 ring-amber-400/70" },
  done: { dot: "#64748b", cardRing: "" },
  failed: { dot: "#ef4444", cardRing: "ring-2 ring-red-400/70" },
  // 跳过不戴环：它不该和失败抢注意力。
  skipped: { dot: "#a1a1aa", cardRing: "" },
  // 合并冲突用琥珀环：和 waiting 同一个视觉语言（「需要你」），
  // 而不是红色（「坏了」）。
  needs_review: { dot: "#f59e0b", cardRing: "ring-2 ring-amber-400/70" },
};

/* The copy table is read from context rather than threaded through props: the
   card, its tray, the panel and the live region all need it, and a locale is
   ambient to the whole crew. */
const CopyContext = createContext<CrewCopy>(copyFor("en"));
const useCopy = () => useContext(CopyContext);
const LocaleContext = createContext<CrewLocale>("en");
const useLocale = () => useContext(LocaleContext);

function useMediaQuery(query: string): boolean {
  const [match, setMatch] = useState(
    () => typeof window !== "undefined" && window.matchMedia(query).matches,
  );
  useEffect(() => {
    const mq = window.matchMedia(query);
    const onChange = () => setMatch(mq.matches);
    mq.addEventListener("change", onChange);
    return () => mq.removeEventListener("change", onChange);
  }, [query]);
  return match;
}

/* ------------------------------------------------------------------ */
/* Geometry                                                           */
/* ------------------------------------------------------------------ */
const BUS_H = 44; // the gap between the lead and the children row
const ROUTE_R = 12; // corner radius of the orthogonal routes (measured family)

/* ------------------------------------------------------------------ */
/* Small pieces                                                       */
/* ------------------------------------------------------------------ */

/* status → Badge tone mapping (per the Badge component's tones); `pop` marks
   the states that fade in when they appear. Done pops too: an agent finishing
   is the one transition worth noticing, and without it the loader simply
   swaps for a check with no acknowledgement. */
const STATUS_BADGE: Record<CrewStatus, { tone: BadgeTone; dot?: boolean; live?: boolean; check?: boolean; x?: boolean; pop?: boolean }> = {
  active: { tone: "info", live: true },
  idle: { tone: "neutral", dot: true },
  paused: { tone: "neutral" },
  waiting: { tone: "warning", dot: true, pop: true },
  done: { tone: "success", check: true, pop: true },
  failed: { tone: "danger", x: true, pop: true },
  // 跳过用中性灰：它是「没做」，不是「做坏了」。
  skipped: { tone: "neutral" },
  // 合并冲突用 warning：和 waiting 一样是「等你处理」，
  // 而不是 danger（「坏了」）。
  needs_review: { tone: "warning", dot: true, pop: true },
};

/* the checkmark for done states, drawn at the badge's stroke */
const checkIcon = (
  <svg viewBox="0 0 24 24" fill="none">
    <path
      d="M5 12.5l4.5 4.5L19 7"
      stroke="currentColor"
      strokeWidth="2.5"
      strokeLinecap="round"
      strokeLinejoin="round"
    />
  </svg>
);

/* the cross for failed states, same stroke as the done check */
const xIcon = (
  <svg viewBox="0 0 24 24" fill="none">
    <path
      d="M6.5 6.5l11 11M17.5 6.5l-11 11"
      stroke="currentColor"
      strokeWidth="2.5"
      strokeLinecap="round"
    />
  </svg>
);

/** 11px/500 label in a 20px pill; the grand cards get a bare 20脳20 icon pill */
function crewStatusBadge(status: CrewStatus, copy: CrewCopy, compact?: boolean) {
  const m = STATUS_BADGE[status];
  /* A key change remounts the badge, which replays its fade-in. Each state
     needs its OWN key: done and failed used to share "2", so going straight
     from one to the other kept the key and skipped the animation. */
  const POP_KEY: Partial<Record<CrewStatus, number>> = { waiting: 1, done: 3, failed: 2 };
  const pop = m.pop ? POP_KEY[status] : undefined;
  if (compact) {
    /* bare icon pill: the turning loader for working, the check for done,
       the cross for failed */
    return (
      <Badge
        tone={m.tone}
        popIn={pop}
        icon={
          m.live ? <Spinner size={12} />
          : m.check ? checkIcon
          : m.x ? xIcon
          : (
            <svg viewBox="0 0 24 24" fill="none">
              <circle cx="12" cy="12" r="9" stroke="currentColor" strokeWidth="2" />
              <path d="M12 7.5V12l3 2" stroke="currentColor" strokeWidth="2" strokeLinecap="round" />
            </svg>
          )
        }
        style={{ padding: 0 }}
        /* a bare 20x20 pill: the glyph is centred by the badge itself, which
           no longer renders an empty label span for it to be pushed off by */
        className="crew-status-pill"
        aria-label={copy.status[status]}
      />
    );
  }
  /* the working badge trades its pulsing dot for a turning loader */
  if (m.live) {
    return (
      <Badge tone={m.tone} size="sm" icon={<Spinner size={12} />}>
        {copy.status[status]}
      </Badge>
    );
  }
  return (
    <Badge tone={m.tone} dot={m.dot} icon={m.check ? checkIcon : m.x ? xIcon : undefined} size="sm" popIn={pop}>
      {copy.status[status]}
    </Badge>
  );
}

/** The model chip's mark: a custom logo if the caller supplied one, the brand
    glyph when the model name names a known family, else its initial. */
function ModelMark({ agent }: { agent: CrewAgent }) {
  if (agent.modelLogo) return <>{agent.modelLogo}</>;
  const brand = brandOf(agent.model);
  if (brand) return <ModelIcon brand={brand} size={13} title={brandLabel(brand)} />;
  return (
    <span className="crew-chip__glyph--letter" aria-hidden="true">
      {agent.model!.slice(0, 1)}
    </span>
  );
}

/** A plugin chip's mark: the caller's logo, else the brand glyph. A plugin with
    neither is not a chip at all — see `hasMark`. */
function PluginMark({ tool }: { tool: CrewTool }) {
  if (tool.logo) return <>{tool.logo}</>;
  const brand = pluginOf(tool.name);
  return brand ? <PluginIcon brand={brand} size={13} title={pluginLabel(brand)} /> : null;
}

/** Whether this plugin earns a chip. A built-in tool like `shell` or `read` has
    no brand mark, so its chip would be a bare letter sitting between real
    logos — which reads as a stray character rather than as a plugin. The row is
    for MCP servers and plugins, so anything we cannot draw a mark for is left
    out of it. */
function hasMark(tool: CrewTool): boolean {
  return !!tool.logo || pluginOf(tool.name) !== null;
}

/* How full the context window is, as a colour. Blue while there is room, yellow
   by 80%, red by 90%, interpolated between — a hard threshold made the bar jump
   colour for a one-percent change, which reads as a glitch rather than as a
   warning. The two warm tones are the ones the crew already uses for "needs you"
   and "failed", so a full bar speaks the same vocabulary as the status dot. */
const CTX_RAMP: { at: number; rgb: [number, number, number] }[] = [
  { at: 0.0, rgb: [1, 144, 254] }, /* #0190fe — the crew accent */
  { at: 0.76, rgb: [1, 144, 254] },
  { at: 0.8, rgb: [245, 158, 11] }, /* #f59e0b — yellow, "needs you" */
  { at: 0.9, rgb: [239, 68, 68] }, /* #ef4444 — red, "failed" */
];

/** The ramp as bare channels ("245 158 11"), so a caller can add its own alpha. */
function contextRgb(ctx: number): string {
  const t = Math.min(1, Math.max(0, ctx));
  for (let i = 1; i < CTX_RAMP.length; i++) {
    const a = CTX_RAMP[i - 1];
    const b = CTX_RAMP[i];
    if (t <= b.at) {
      const k = (t - a.at) / (b.at - a.at);
      const mix = (j: 0 | 1 | 2) => Math.round(a.rgb[j] + (b.rgb[j] - a.rgb[j]) * k);
      return `${mix(0)} ${mix(1)} ${mix(2)}`;
    }
  }
  return "239 68 68";
}

function contextColor(ctx: number): string {
  return `rgb(${contextRgb(ctx)})`;
}

/* The halo is for the states that put a person in the loop — a run waiting
   on an approval, one that failed, and a merge that hit a conflict. All wear the
   handoff's landing glow, held still. A running agent above 80% context
   deliberately gets no halo: that pressure is already said by its bar, and a
   halo means "someone has to act". */
function attentionOf(status: CrewStatus): { rgb: string } | null {
  if (status === "failed") return { rgb: "239 68 68" };
  if (status === "waiting") return { rgb: "245 158 11" };
  // 合并冲突也是「有人要处理」：改动都在，只差一个决定。
  // 用琥珀而不是红色 —— 它不是坏了。
  if (status === "needs_review") return { rgb: "245 158 11" };
  return null;
}

function ContextBar({ agent }: { agent: CrewAgent }) {
  const copy = useCopy();
  const ctx = clampContext(agent.context);
  const hasLimit = typeof agent.contextLimit === "number" && agent.contextLimit > 0;
  const used = hasLimit ? agent.contextLimit! * ctx : 0;
  /* While the window is being summarised the bar stops being a measurement: the
     figure it would show is already out of date. So the fill leaves its pressure
     colour for neutral grey, the glow (which asks for a person) drops, and the
     readout says what is happening instead of a number nobody can act on. The
     fill holds its position — the drop comes afterwards, as its own event. */
  const compacting = typeof agent.compactingSince === "number";
  const color = compacting ? "rgb(113 113 122)" : contextColor(ctx);
  /* A nearly-full window is the one number worth colouring: the figure turns the
     same tone as the bar, so the warning survives even at 11px. */
  const critical = !compacting && ctx >= 0.8;
  /* which warning band the bar is in — the track breathes in that tone */
  const tone = compacting ? undefined : ctx >= 0.9 ? "danger" : ctx >= 0.8 ? "warn" : undefined;
  const readout = hasLimit
    ? `${fmtTokens(used)} / ${fmtTokens(agent.contextLimit!)}`
    : `${Math.round(ctx * 100)}%`;

  /* ---- how long the step should take -------------------------------------
     A burst is not a fixed distance: the demo adds 0.5%–8% of the window at a
     time, and a single 420ms duration made the small steps snap (they finished
     before the eye caught the movement) while the big ones lurched (they covered
     a tenth of the bar at the same speed as a hair's breadth). Duration has to
     follow distance for the motion to read as one gesture at any size.

     The curve is sub-linear — a step twice as far takes about 1.5× as long, not
     2× — because a long move already has more to look at. The floor keeps a
     tiny nudge visible; the ceiling keeps a full-window jump from crawling.

     The result is held in a ref and only recomputed when the value actually
     changes. Everything on this card re-renders on the 200ms tools tick, and
     recomputing the duration there would rewrite `--ctx-step` mid-transition:
     the browser restarts the timing function from the current position with the
     new (shorter) duration, and the step finishes with a lurch. */
  const prev = useRef(ctx);
  const stepRef = useRef(420);
  if (ctx !== prev.current) {
    const delta = Math.abs(ctx - prev.current);
    prev.current = ctx;
    stepRef.current = compacting
      ? 420
      : Math.round(Math.min(760, Math.max(240, 240 + Math.sqrt(delta / 0.02) * 190)));
  }
  const stepMs = stepRef.current;

  /* ---- the retract is a one-shot ----------------------------------------
     When a compaction lands, the fill pulls back from where it was to the new
     value, with a brief lift in brightness. That is a single event, not a state
     the bar lives in — so the class is added for the length of the animation and
     then taken off again.

     It used to stay on for as long as `compactedAt` was set, which is forever.
     A finished animation with `fill-mode: both` keeps its last keyframe applied,
     and an animated property is not subject to CSS transitions — so after the
     FIRST compaction the fill stopped transitioning altogether and every later
     step jumped. That is the "the animation disappears and the bar goes stiff"
     bug: it only ever showed up on a card that had compacted once. */
  const [retracting, setRetracting] = useState(false);
  useEffect(() => {
    if (!agent.compactedAt) return;
    setRetracting(true);
    const t = window.setTimeout(() => setRetracting(false), 820);
    return () => window.clearTimeout(t);
  }, [agent.compactedAt]);

  return (
    <div className="crew-ctx-row">
      <div
        className="crew-ctx-track"
        data-tone={tone}
        data-compacting={compacting ? "" : undefined}
        style={{ ["--ctx-step" as string]: `${stepMs}ms` }}
      >
        {/* The rail is what clips: the fill and the ghost have rounded ends and
            must not spill past the track. It is a separate element from the
            track because the glow has to spread OUTSIDE that clip — a glow
            painted inside an overflow-hidden box is cut off at the edge and
            reads as a coloured stripe, not as light. */}
        <div className="crew-ctx-rail">
          {/* the stretch compaction discarded, painted under the fill so the fill
              uncovers it as it retracts */}
          {!compacting && agent.compactedAt && agent.compactedFrom ? (
            <span
              key={`ghost-${agent.compactedAt}`}
              className="crew-ctx-ghost"
              style={{
                left: `${Math.max(ctx, 0) * 100}%`,
                right: `${Math.max(1 - agent.compactedFrom, 0) * 100}%`,
                /* tinted from the bar's CURRENT colour, not the one it had before:
                   the discarded tail then reads as "let go" rather than as a second
                   red bar still claiming the limit */
                ["--ctx-ghost" as string]: contextRgb(ctx),
              }}
              aria-hidden="true"
            />
          ) : null}
          {/* scaleX (GPU) instead of width (layout) – origin left so it fills from the start.
              Re-keyed on each compaction: the remount is what replays the retract
              animation, and it saves a timer that would have to clear a flag. */}
          <div
            key={agent.compactedAt ?? "fill"}
            className={`crew-ctx-fill${retracting ? " crew-ctx-retract" : ""}`}
            data-steady={agent.status === "active" && !compacting ? undefined : ""}
            style={{
              transform: `scaleX(${Math.max(ctx, 0.001)})`,
              backgroundColor: color,
              ["--ctx-to" as string]: Math.max(ctx, 0.001),
              ["--ctx-from" as string]: agent.compactedFrom ?? 1,
            }}
          />
          {/* a slow sheen, so "grey and still" reads as work rather than as a
              stalled bar */}
          {compacting ? <span className="crew-ctx-sheen" aria-hidden="true" /> : null}
        </div>

        {/* The pressure glow belongs to the part that has been spent, not to the
            whole track: an empty window has nothing to warn about, and lighting
            the untravelled stretch would be the bar glowing about its own
            emptiness. Width follows the fill, on the same linear curve, so the
            light advances with the fill instead of chasing it. */}
        {tone ? (
          <span
            className="crew-ctx-glow"
            style={{ width: `${Math.max(ctx, 0.001) * 100}%` }}
            aria-hidden="true"
          />
        ) : null}
      </div>
      {/* The count reserves the width of its widest possible value and then
          right-aligns the live figure on top of it. Without that, the bar beside
          it changed length the moment the number gained a digit (74k → 100k is
          one extra character, and a flex row pays for it out of the track) — a
          visible snap every time the window crossed a hundred. The compacting
          line is measured in the same cell, so swapping to it does not resize
          the row either. */}
      <span
        className="crew-ctx-readout"
        data-critical={critical ? "" : undefined}
        style={critical ? { color } : undefined}
      >
        <span className="crew-ctx-sizer" aria-hidden="true">
          <span>{hasLimit ? `${fmtTokens(agent.contextLimit!)} / ${fmtTokens(agent.contextLimit!)}` : "100%"}</span>
          <span>{copy.compacting}</span>
        </span>
        <span className={`crew-ctx-live${compacting ? " crew-ctx-compacting" : ""}`}>
          {compacting ? copy.compacting : readout}
        </span>
      </span>
    </div>
  );
}

/* The card's tray: the tools this run has called as overlapping marks, then a
   count. A mark here is a 17px tile, so the brand glyph goes in at 11px.
   Anything without a mark is not counted either — a "+1" for a tool that never
   drew a tile would promise something the tray does not show.

   The stack runs the other way from the DOM: each tile tucks UNDER the one to
   its left, so the leftmost is whole and the rightmost sits at the bottom. That
   is what makes the row read as a pile — a stack where the last mark covers the
   first shows the newest tool clipped by an older one.

   The tool in flight takes the front of the row, so the mark that matters right
   now is the one read first and the one on top of the pile. When the call moves
   on, the tiles swap: the live one slides forward, the rest slide back to make
   room (FLIP, measured before and after the reorder). Two rules keep that from
   reading as flicker — the entrance only ever plays for a mark the tray has
   never drawn, and the slide is the only thing that repeats. */
function ToolTiles({ agent, compact = false }: { agent: CrewAgent; compact?: boolean }) {
  const tools = (agent.tools ?? []).filter(hasMark);
  const rowRef = useRef<HTMLDivElement>(null);
  /* where each mark sat last frame, so it can be animated from there */
  const lastX = useRef(new Map<string, number>());
  /* every mark this tray has ever drawn: a tile pushed out of the row and back
     is not a new tile, so it must not replay its entrance */
  const entered = useRef(new Set<string>());

  /* the live one first; the rest keep the order the run reached them */
  const ordered = [...tools].sort((a, b) => Number(!!b.active) - Number(!!a.active));
  const shown = ordered.slice(0, 3);
  const rest = tools.length - shown.length;
  const order = shown.map((t) => t.name).join("|");

  useLayoutEffect(() => {
    const row = rowRef.current;
    if (!row) return;
    const reduced = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    const prev = lastX.current;
    const next = new Map<string, number>();
    for (const el of Array.from(row.querySelectorAll<HTMLElement>("[data-tool]"))) {
      const name = el.dataset.tool!;
      const x = el.offsetLeft;
      next.set(name, x);
      const known = entered.current.has(name);
      entered.current.add(name);
      if (reduced) continue;
      /* a mark the tray has never drawn fades and scales in; a mark that only
         changed slot slides to its new place. Both go through the Web
         Animations API rather than a CSS `animation`: the row reorders on every
         beat, and Chrome replays a CSS animation on any node React moves in the
         DOM — which is what made the marks flicker several times a second. */
      if (!known) {
        el.animate(
          [
            { opacity: 0, transform: "scale(0.6)" },
            { opacity: 1, transform: "none" },
          ],
          { duration: 220, easing: "cubic-bezier(0.22, 1, 0.36, 1)" },
        );
        continue;
      }
      const from = prev.get(name);
      if (from === undefined || from === x) continue;
      el.animate(
        [{ transform: `translateX(${from - x}px)` }, { transform: "translateX(0)" }],
        { duration: 340, easing: "cubic-bezier(0.22, 1, 0.36, 1)" },
      );
    }
    lastX.current = next;
    // the order is what changed; the tools themselves are read through it
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [order, compact]);

  if (tools.length === 0) return null;
  return (
    <div ref={rowRef} className="crew-tiles">
      {shown.map((t, i) => {
        const brand = t.logo ? null : pluginOf(t.name);
        return (
          <span
            key={t.name}
            data-tool={t.name}
            title={t.name}
            data-active={t.active ? "" : undefined}
            data-compact={compact ? "" : undefined}
            /* flex items take z-index without being positioned, so the first
               tile paints over the second and the rightmost ends up underneath */
            style={{ zIndex: shown.length - i }}
            className="crew-tile"
          >
            {t.logo ? t.logo : brand ? <PluginIcon brand={brand} size={compact ? 9 : 11} /> : null}
          </span>
        );
      })}
      {rest > 0 && <span className="crew-tiles__more">+{rest}</span>}
    </div>
  );
}

/** plain handoff note on the tray: elbow arrow · source in medium ink · the note itself */
function LastHandoffChip({ last, compact = false }: { last?: CrewLastHandoff; compact?: boolean }) {
  if (!last) return null;
  return (
    <span className="crew-note" data-compact={compact ? "" : undefined} title={`${last.from}: ${last.text}`}>
      <svg viewBox="0 0 12 12" className="crew-note__glyph" fill="none" aria-hidden="true">
        <path
          d="M2 2v5a2 2 0 0 0 2 2h6M7.5 6 10 9l-2.5 3"
          stroke="currentColor"
          strokeWidth="1.4"
          strokeLinecap="round"
          strokeLinejoin="round"
        />
      </svg>
      <span className="crew-note__from">{last.from}</span>
      <span className="crew-note__text">{last.text}</span>
    </span>
  );
}

/** what a waiting agent needs approved: a shield glyph + the request itself,
    in the warning ink so it reads as an open question, not history */
function ApprovalChip({ approval }: { approval: CrewApproval }) {
  return (
    <span className="crew-note crew-note--ask" title={approval.summary}>
      {/* The old shield had a spike at the crown, straight sides and a 1.3px
          stroke: at 11px it closed up into a blob. This one carries shoulders
          that meet the top edge, fills its 12-unit box, and uses a 1.2 stroke
          so the counter (the hollow) survives the raster. */}
      <svg viewBox="0 0 12 12" className="crew-note__glyph" fill="none" aria-hidden="true">
        <path
          d="M6 .95C7.95 1.7 9.4 2.35 10.45 2.65v3.7c0 3-2 4.75-4.45 5.45C3.55 11.1 1.55 9.35 1.55 6.35v-3.7C2.6 2.35 4.05 1.7 6 .95Z"
          stroke="currentColor"
          strokeWidth="1.2"
          strokeLinejoin="round"
          strokeLinecap="round"
        />
      </svg>
      <span className="crew-note__text">{approval.summary}</span>
    </span>
  );
}

/** why a run stopped: an alert glyph + the reason, in the failure ink. The same
    plate as the approval note, so "this needs reading" is one shape on the card
    rather than two unrelated ones. */
function ErrorChip({ error }: { error: string }) {
  return (
    <span className="crew-note crew-note--error" title={error}>
      <svg viewBox="0 0 12 12" className="crew-note__glyph" fill="none" aria-hidden="true">
        <circle cx="6" cy="6" r="5" stroke="currentColor" strokeWidth="1.2" />
        <path d="M6 3.4v3.1M6 8.55v.05" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" />
      </svg>
      <span className="crew-note__text">{error}</span>
    </span>
  );
}

/* ------------------------------------------------------------------ */
/* Card + details                                                     */
/* ------------------------------------------------------------------ */

/* A dispatch note: the sending card says who it handed the work to. This is
   the counterpart of the receiving card's handoff note — the lead's plate used
   to read "Working · 12s", which told you nothing about the one thing a lead
   actually does. */
function DispatchChip({ dispatch }: { dispatch: CrewDispatch }) {
  const copy = useCopy();
  return (
    <span
      className="crew-note"
      title={`${copy.handedToLabel} ${dispatch.to}${dispatch.label ? `: ${dispatch.label}` : ""}`}
    >
      {/* the same arrow as the handoff note, mirrored: this one points out */}
      <svg viewBox="0 0 12 12" className="crew-note__glyph" fill="none" aria-hidden="true">
        <path
          d="M2 6h7M6.5 2.5 10 6l-3.5 3.5"
          stroke="currentColor"
          strokeWidth="1.4"
          strokeLinecap="round"
          strokeLinejoin="round"
        />
      </svg>
      <span className="crew-note__from">{copy.handedToLabel}</span>
      <span className="crew-note__to">{dispatch.to}</span>
    </span>
  );
}

interface CardProps {
  agent: CrewAgent;
  size: "lead" | "child" | "grand";
  /** depth (0 lead, 1 child, 2 grand) and column index – drive the entrance stagger */
  depth: number;
  col: number;
  open: boolean;
  tabbable: boolean;
  onOpen: (agent: CrewAgent) => void;
  registerFocus: (id: string, el: HTMLButtonElement | null) => void;
  /** who this agent handed work to, when it is the sender in a live dispatch */
  dispatch?: CrewDispatch;
}

/* The header mark is 32px — one step up from the Avatar's 24. At 24 the mark
   sat shorter than the two lines of type beside it (13px title + 11.5px model
   ≈ 32px), so the header read as top-heavy and the mark looked like a bullet
   rather than an identity. 32 matches the text block's height, which is the
   size the Avatar's own 32 step was drawn for. */
const ICON_SIZE = 32;

/* classic style: a white card on a soft gray tray, built from the Card primitive */
function AgentCard({ agent, size, depth, col, open, tabbable, onOpen, registerFocus, dispatch }: CardProps) {
  const copy = useCopy();
  const locale = useLocale();
  const meta = STATUS_META[agent.status];
  const color = colorFor(agent.id);
  const compact = size === "grand";
  const activity = agent.activity ?? copy.status[agent.status];
  const ctxPct = Math.round(clampContext(agent.context) * 100);
  /* does this card need a person? then it wears the amber/red halo */
  const attn = attentionOf(agent.status);

  /* What the foot plate says, in priority order: the failure (the reason the run
     stopped is the one thing you can act on), then an approval request, then the
     note that connects this run to another card (a handoff in, or a dispatch
     out). Cards with none of the three get no plate.

     This is one object rather than four branches in the JSX, because the plate
     is one element whose content is swapped — not four elements chosen by a
     ternary. The background has to interpolate between the neutral, warning and
     failure tints when the state changes, and a replaced element cannot
     transition: React would unmount the old plate and mount a new one, and the
     colour would jump. Keeping the plate and re-keying only its contents gives
     the tint a 220ms fade and the note a 200ms rise.

     `key` names the thing being said, not the state that says it: two different
     failures are two different messages, and both should animate. */
  const foot =
    agent.status === "failed" && agent.error
      ? { tone: "error" as const, id: `error|${agent.error}`, node: <ErrorChip error={agent.error} /> }
      : agent.status === "waiting" && agent.approval
        ? { tone: "ask" as const, id: `ask|${agent.approval.summary}`, node: <ApprovalChip approval={agent.approval} /> }
        : dispatch
          ? {
              tone: "neutral" as const,
              id: `dispatch|${dispatch.to}|${dispatch.label ?? ""}`,
              node: <DispatchChip dispatch={dispatch} />,
            }
          : agent.last
            ? {
                tone: "neutral" as const,
                id: `last|${agent.last.from}|${agent.last.text}`,
                node: <LastHandoffChip last={agent.last} compact={compact} />,
              }
            : null;

  return (
    <Card
      interactive
      selected={open}
      data-locale={locale}
      /* the halo's colour is per state, so it travels as a variable rather than
         as one of a handful of status classes */
      data-attn={attn ? "" : undefined}
      /* crew-card: a fixed floor on the white card (see .crew-card rules in index.css) —
         titles, models and tray notes truncate to a single line, so every card keeps the same height */
      className={`crew-card crew-rise ${meta.cardRing} [--aui-radius-lg:12px] [--ui-crd-pad:10px]`}
      /* stagger follows the tree: the lead first, then each column left to
         right, then the hanging cards below (60ms per depth level, 40ms per
         column - inside the 30-80ms band) */
      style={{
        animationDelay: `${size === "lead" ? 0 : Math.min(depth, 2) * 60 + Math.min(col, 4) * 40}ms`,
        ...(attn ? { ["--crew-halo" as string]: attn.rgb } : {}),
      }}
    >
      <CardHeader
        icon={
          agent.logo ?? (
            agent.icon ? (
              /* a named brand mark: it carries its own colour, so no tint and no
                 pixel pattern — the same box the Avatar fills */
              <span className="crew-mark">
                <AgentIcon name={agent.icon} size={ICON_SIZE} />
              </span>
            ) : (
              <Avatar
                kind="agent"
                seed={agent.id}
                name={agent.name}
                color={color}
                working={agent.status === "active"}
                size={ICON_SIZE}
                aria-hidden={true}
              />
            )
          )
        }
        title={
          <button
            ref={(el) => registerFocus(agent.id, el)}
            onClick={() => onOpen(agent)}
            aria-label={`${agent.name}: ${copy.status[agent.status]}${activity ? `, ${activity}` : ""}${agent.context != null ? `, context ${ctxPct}%` : ""}`}
            aria-haspopup="dialog"
            aria-expanded={open}
            tabIndex={tabbable ? 0 : -1}
          >
            {agent.name}
          </button>
        }
        description={agent.model && !compact ? agent.model : undefined}
        action={crewStatusBadge(agent.status, copy, compact)}
      />
      <CardContent>
        <div className="crew-act-row" title={activity}>
          <span className="crew-act" data-live={agent.status === "active" ? "" : undefined}>
            {activity}
          </span>
        </div>
        <div className="crew-ctx-slot">
          <ContextBar agent={agent} />
        </div>
      </CardContent>

      {/* One foot plate per card — but only when it says something the card
          does not already say. Its content is chosen by priority: the failure
          (the reason the run stopped is the one thing you can act on), then an
          approval request, then the note that connects this run to another card
          (a handoff in, or a dispatch out). Cards with none of the three get NO
          plate: a "Running · 8s" plate repeated the badge at the top edge and the
          activity line right above it, so it was a third restatement of the same
          fact taking 21px at the bottom.

          The failure used to sit in the card body, above the bar, as a red line
          clamped to one line. That gave the most important line on a failed card
          the least room, and it made a failure look like a different kind of
          object from an approval — which is the same kind of thing: a note at the
          foot of the card asking to be read. It is the same plate now, tinted
          red. */}
      {foot ? (
        <div
          className={`crew-handoff${
            foot.tone === "ask" ? " crew-handoff--ask" : foot.tone === "error" ? " crew-handoff--error" : ""
          }`}
        >
          {/* Re-keyed per message so the note re-mounts and replays its rise.
              The plate around it does not re-mount, which is what lets its
              background fade between tints instead of snapping. */}
          <span key={foot.id} className="crew-handoff__swap">
            {foot.node}
          </span>
        </div>
      ) : null}

      {/* tray: the plugins this agent can reach.

          Only when the agent actually has tools — an empty tray is a 27px grey
          band that says nothing.

          The card's OUTER box does not change, though: the row's cards share
          one height through subgrid, and `.crew-slot` stretches to it, so a
          card without a tray grows its white body into the space instead. That
          keeps every card's outline — and the connectors measured against it —
          exactly where they were. See `.crew-branch__card > .crew-slot`. */}
      {!compact && agent.tools?.some(hasMark) ? (
        <CardFooter data-tray="">
          <ToolTiles agent={agent} />
        </CardFooter>
      ) : null}
    </Card>
  );
}

function DetailsDialog({
  agent,
  now,
  defaultCostFormat,
  onSteer,
  onClose,
  up = false,
  dispatch,
}: {
  agent: CrewAgent;
  now: number;
  defaultCostFormat: (amount: number) => string;
  onSteer?: (agent: CrewAgent, action: CrewSteerAction, message?: string) => void | Promise<void>;
  onClose: () => void;
  /** true when the panel is flipped above the card 鈥?the entrance rises instead of dropping */
  up?: boolean;
  /** who this agent handed work to — the panel mirrors the card's plate */
  dispatch?: CrewDispatch;
}) {
  const [draft, setDraft] = useState("");
  const [msgOpen, setMsgOpen] = useState(false);
  /* steering feedback: which action is in flight, and the error it came back with */
  const [pending, setPending] = useState<CrewSteerAction | null>(null);
  const [steerError, setSteerError] = useState<string | null>(null);
  const closeRef = useRef<HTMLButtonElement>(null);
  const copy = useCopy();
  const locale = useLocale();

  useEffect(() => {
    closeRef.current?.focus();
  }, []);

  const handleEsc = (e: KeyboardEvent) => {
    if (e.key !== "Escape") return;
    e.stopPropagation();
    if (draft) {
      setDraft("");
    } else {
      onClose();
    }
  };

  /* fire a steering action; a rejected promise shows the reason inline and
     the row recovers for another try */
  const runSteer = (action: CrewSteerAction, message?: string) => {
    if (!onSteer) return;
    setSteerError(null);
    setPending(action);
    try {
      const r = onSteer(agent, action, message);
      Promise.resolve(r)
        .then(() => {
          if (action === "message") {
            setDraft("");
            setMsgOpen(false);
          }
        })
        .catch((err: unknown) => {
          setSteerError(copy.actionFailed(copy.action[action], err instanceof Error ? err.message : ""));
        })
        .finally(() => setPending(null));
    } catch (err) {
      setSteerError(copy.actionFailed(copy.action[action], err instanceof Error ? err.message : ""));
      setPending(null);
    }
  };

  const tokens =
    typeof agent.contextLimit === "number" && agent.contextLimit > 0
      ? fmtTokens(clampContext(agent.context) * agent.contextLimit)
      : null;
  /* Mid-summary the count is not a count any more — the history it describes is
     being rewritten — so the cell says what is happening instead of a number
     that will be stale by the time it is read. Same state, same pulse as the
     card's readout; a shorter word, because this cell is a third of a 240px
     panel. */
  const tokensValue =
    typeof agent.compactingSince === "number" ? (
      <span className="crew-ctx-compacting">{copy.compactingShort}</span>
    ) : (
      tokens ?? "-"
    );

  const stats: Array<[string, ReactNode]> = [
    [copy.status[agent.status], formatElapsed(agent.started, agent.ended, now, copy.units, locale)],
    [copy.cost, Number.isFinite(agent.cost) ? defaultCostFormat(agent.cost!) : "-"],
    [copy.tokens, tokensValue],
  ];

  return (
    <div
      role="dialog"
      aria-label={agent.name}
      data-up={up ? "" : undefined}
      data-locale={locale}
      onKeyDown={handleEsc}
      className="crew-dialog crew-panel"
    >
      {/* head: name · 20px close, nudged out to the padding edge */}
      <div className="crew-panel__head">
        <span className="crew-panel__name">
          {agent.name}
        </span>
        <button
          ref={closeRef}
          type="button"
          onClick={onClose}
          aria-label={copy.close}
          className="crew-panel__close"
        >
          <svg viewBox="0 0 12 12" className="crew-panel__close-glyph" fill="none" aria-hidden="true">
            <path d="M3 3l6 6M9 3l-6 6" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
          </svg>
        </button>
      </div>

      {/* the task, three lines at most */}
      {agent.task && <p className="crew-panel__task">{agent.task}</p>}

      {/* the failure, in full: soft red plate so it reads as an incident, not body text */}
      {agent.status === "failed" && agent.error ? (
        <p className="crew-panel__error">{agent.error}</p>
      ) : null}

      {/* the model as a chip */}
      {agent.model && (
        <div className="crew-panel__chips">
          <span className="crew-chip">
            <span className="crew-chip__glyph">
              <ModelMark agent={agent} />
            </span>
            <span className="crew-chip__label">{agent.model}</span>
          </span>
        </div>
      )}

      {/* what this agent wants approved, structured: the request + its detail
          lines (files, budget, command) so Approve is an informed click */}
      {agent.status === "waiting" && agent.approval ? (
        <div className="crew-panel__ask">
          <p className="crew-panel__ask-summary">{agent.approval.summary}</p>
          {agent.approval.detail?.length ? (
            <ul className="crew-panel__ask-list">
              {agent.approval.detail.map((line) => (
                <li key={line}>
                  <span className="crew-panel__ask-bullet" aria-hidden="true">·</span>
                  <span>{line}</span>
                </li>
              ))}
            </ul>
          ) : null}
        </div>
      ) : null}

      {/* usage band between hairlines. The first column takes the extra space:
          the running time is the one value that grows without bound ("1时23分",
          "12天23时"), and an even three-way split left it 66px — enough for the
          minutes but a truncation risk on a narrow panel, and the first thing to
          be cut. Cost and tokens are short by nature and stay equal, so the band
          keeps its rhythm while the time column is never the one that clips. */}
      <div
        className="crew-panel__stats"
        style={{ gridTemplateColumns: "minmax(0, 1.45fr) minmax(0, 1fr) minmax(0, 1fr)" }}
      >
        {stats.map(([label, value]) => (
          <div key={label} className="crew-panel__stat">
            <div className="crew-panel__stat-label">{label}</div>
            <div className="crew-panel__stat-value">{value}</div>
          </div>
        ))}
      </div>

      {/* the tools this run is calling, as chips. A built-in tool has no brand
          mark, so it gets no chip: the row is a list of integrations, and a bare
          letter in it would read as a rendering mistake. The call in flight is
          the marked one, so the row says what is happening now rather than what
          the agent is configured with. */}
      {agent.tools?.some(hasMark) ? (
        <div className="crew-panel__chips">
          {agent.tools.filter(hasMark).map((t) => (
            /* the chip's own label already names the plugin, so a tooltip that
               repeated the brand would say the same word twice */
            <span
              key={t.name}
              title={t.name}
              className="crew-chip"
              data-active={t.active ? "" : undefined}
            >
              <span className="crew-chip__glyph crew-chip__glyph--tool">
                <PluginMark tool={t} />
              </span>
              <span className="crew-chip__label">{t.name}</span>
            </span>
          ))}
        </div>
      ) : null}

      {agent.last && (
        <p className="crew-panel__line" title={`${agent.last.from}: ${agent.last.text}`}>
          <svg viewBox="0 0 12 12" className="crew-panel__line-glyph" fill="none" aria-hidden="true">
            <path d="M2 2v5a2 2 0 0 0 2 2h6M7.5 6 10 9l-2.5 3" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
          </svg>
          <span>
            <b>{agent.last.from}</b> {agent.last.text}
          </span>
        </p>
      )}

      {/* the outgoing side of a handoff: the card's plate names the receiver,
          so the panel says the same thing rather than going quiet about it */}
      {dispatch && (
        <p
          className="crew-panel__line"
          title={`${copy.handedToLabel} ${dispatch.to}${dispatch.label ? `: ${dispatch.label}` : ""}`}
        >
          <svg viewBox="0 0 12 12" className="crew-panel__line-glyph" fill="none" aria-hidden="true">
            <path d="M2 6h7M6.5 2.5 10 6l-3.5 3.5" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
          </svg>
          <span>
            {copy.handedToLabel}{" "}
            <b>{dispatch.to}</b>
            {dispatch.label ? ` · ${dispatch.label}` : ""}
          </span>
        </p>
      )}

      {/* steering: equal-fill white hairline buttons on one row; a rejected
          onSteer promise surfaces here as an inline error and the button
          recovers (pending state dims the row while awaiting the result) */}
      {onSteer && (
        <>
          <div className="crew-panel__actions" data-pending={pending ? "" : undefined}>
            {agent.status === "active" && (
              <>
                <SteerButton
                  label={copy.action.message}
                  onClick={() => {
                    setSteerError(null);
                    setMsgOpen((o) => !o);
                  }}
                />
                <SteerButton label={copy.action.pause} pending={pending === "pause"} onClick={() => runSteer("pause")} />
                <SteerButton label={copy.action.stop} pending={pending === "stop"} onClick={() => runSteer("stop")} />
              </>
            )}
            {agent.status === "paused" && (
              <SteerButton label={copy.action.resume} pending={pending === "resume"} onClick={() => runSteer("resume")} />
            )}
            {agent.status === "waiting" && (
              <>
                <SteerButton label={copy.action.approve} pending={pending === "approve"} onClick={() => runSteer("approve")} />
                <SteerButton label={copy.action.decline} pending={pending === "decline"} onClick={() => runSteer("decline")} />
              </>
            )}
            {agent.status === "failed" && (
              <SteerButton label={copy.action.retry} pending={pending === "retry"} onClick={() => runSteer("retry")} />
            )}
          </div>
          {steerError && (
            <p role="alert" className="crew-panel__error">
              {steerError}
            </p>
          )}
        </>
      )}
      {onSteer && msgOpen && (
        <form
          /* min-w-0 on the form and the grid track: the panel is a grid whose
             default `auto` column is sized by its content, so the input's
             intrinsic width (~165px) plus the send button pushed the column to
             201px inside a 180px panel and the button hung 33px past the edge. */
          className="crew-panel__composer"
          onSubmit={(e) => {
            e.preventDefault();
            if (!draft.trim() || pending) return;
            runSteer("message", draft.trim());
          }}
        >
          <input
            value={draft}
            onChange={(e) => setDraft(e.target.value)}
            placeholder={copy.messageTo(agent.name)}
            aria-label={copy.messageTo(agent.name)}
            autoFocus
            className="crew-panel__input"
          />
          <button
            type="submit"
            aria-label="Send message"
            className="crew-panel__send"
          >
            <svg viewBox="0 0 16 16" className="crew-panel__send-glyph" fill="none" aria-hidden="true">
              <path d="M8 13V3M4 7l4-4 4 4" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" />
            </svg>
          </button>
        </form>
      )}
    </div>
  );
}

/* white hairline button, 30px tall, equal fill on the row — as measured on the panel.
   Type: 13/18, no tracking. The old 12.5/500 with -0.075px tracking was tuned
   for Latin: at 12.5px a CJK glyph is only ~12px wide, so medium weight fills
   the counters and the negative tracking pulls strokes into each other — 批准
   rendered as a smudge. Chinese needs the extra pixel and the lighter weight.
   Latin keeps medium: at the same size, a Latin 400 stem is visibly thinner
   than a CJK 400 stroke, so the two scripts need different weights to match.

   The label must never be cut: "Message" is 51.7px at 13px, but an equal-fill
   third of a 227px panel leaves only 43.7px inside the padding, so it spilled
   past the edge. flex-1 still distributes the row evenly, min-w-max lets a
   button refuse to shrink below its own word, and the row wraps when the
   labels genuinely cannot share one line. */
function SteerButton({ label, onClick, pending = false }: { label: string; onClick: () => void; pending?: boolean }) {
  const locale = useLocale();
  return (
    <button
      type="button"
      onClick={onClick}
      aria-busy={pending || undefined}
      className="crew-btn"
      data-locale={locale}
    >
      {pending ? <Spinner size={12} /> : label}
    </button>
  );
}

/* ------------------------------------------------------------------ */
/* Project switcher                                                   */
/* ------------------------------------------------------------------ */

function ProjectSwitcher({
  projects,
  project,
  onProjectChange,
}: {
  projects: CrewProject[];
  project: string;
  onProjectChange: (id: string) => void;
}) {
  const copy = useCopy();

  /* Arc's MorphSelect instead of a hand-rolled listbox.
     The whole point of that component is the trigger *becoming* the list:
     it grows into the options surface, the highlight glides, and the chosen
     label lifts out of the list into the trigger. The old switcher swapped
     one element for another, so opening read as "a panel appeared" rather
     than "this control opened".

     What it replaces: ~250 lines of focus management, type-ahead and
     outside-click handling that all had to be maintained here. */
  const items: MorphSelectItem[] = projects.map((p) => ({
    value: p.id,
    label: p.name,
    /* Counts ride as meta rather than as part of the label, so the trigger
       can keep the name at full weight and the numbers stay quiet. */
    meta: <ProjectCounts project={p} />,
    /* Searching is off for a short list, but keywords keep the counts
       findable if a project is ever added that makes the list long. */
    keywords: `${p.working ?? 0} ${p.needsYou ?? 0} ${p.failed ?? 0}`,
  }));

  return (
    <div
      className="crew-switch"
      /* Arrow keys belong to the list. Without this they bubble to the crew's
         card navigation on the section above, which yanks focus onto a card
         the moment someone presses a key inside the open menu. */
      onKeyDown={(e) => {
        if (
          e.key === "ArrowUp" ||
          e.key === "ArrowDown" ||
          e.key === "PageUp" ||
          e.key === "PageDown" ||
          e.key === "Home" ||
          e.key === "End" ||
          e.key === "Enter" ||
          e.key === " " ||
          e.key === "Escape"
        ) {
          e.stopPropagation();
        }
      }}
    >
      <MorphSelect
        label={copy.projects}
        hideLabel
        items={items}
        value={project}
        onValueChange={(next) => onProjectChange(next)}
        placeholder={project}
        /* The menu was a 244px panel; the trigger stays as narrow as its name. */
        panelWidth={244}
        maxListHeight={296}
        /* 8px when closed — the same radius as the crew's own plates (the
           handoff note, the menu rows) — so the switcher reads as part of the
           crew rather than a pill dropped in from another app. The open
           surface eases to 12px, which is the radius the project menu always
           had. */
        closedRadius={8}
        openRadius={12}
      />
    </div>
  );
}

/** working / needs-you / failed / done, each hidden when zero. */
function ProjectCounts({ project }: { project: CrewProject }) {
  return (
    <span className="crew-switch__counts">
      {project.working ? (
        <span className="crew-switch__count">
          <span className="crew-switch__dot" data-tone="ok" aria-hidden="true" />
          {project.working}
        </span>
      ) : null}
      {project.needsYou ? (
        <span className="crew-switch__count crew-switch__count--warn">
          <span className="crew-switch__dot" data-tone="warn" aria-hidden="true" />
          {project.needsYou}
        </span>
      ) : null}
      {project.failed ? (
        <span className="crew-switch__count crew-switch__count--bad">
          <span className="crew-switch__dot" data-tone="bad" aria-hidden="true" />
          {project.failed}
        </span>
      ) : null}
      {/* Done sits last and is the quietest of the four: it is a past fact,
          not something asking for attention. Without it, a fully finished
          crew showed no counts at all and read as "nothing loaded". */}
      {project.done ? (
        <span className="crew-switch__count crew-switch__count--done">
          <span className="crew-switch__dot" data-tone="done" aria-hidden="true" />
          {project.done}
        </span>
      ) : null}
    </span>
  );
}

/* ------------------------------------------------------------------ */
/* Main component                                                     */
/* ------------------------------------------------------------------ */

interface CrewEntry {
  agent: CrewAgent;
  depth: number;
  /** Column index at depth 1, inherited by descendants. */
  col: number;
}

export function AgentCrew({
  root,
  handoffs = [],
  title,
  projects,
  project,
  onProjectChange,
  locale = "en",
  onSteer,
  onRunAction,
  onSelect,
  formatCost,
  className = "",
}: AgentCrewProps) {
  const copy = copyFor(locale);
  const costFmt = formatCost ?? dollars;
  const wide = useMediaQuery("(min-width: 768px)");

  /* ---------- tree index ---------- */
  const entries = useMemo<CrewEntry[]>(() => {
    const list: CrewEntry[] = [];
    const walk = (a: CrewAgent, depth: number, col: number) => {
      list.push({ agent: a, depth, col });
      a.children?.forEach((c) => walk(c, depth + 1, col));
    };
    root.children?.forEach((c, i) => walk(c, 1, i));
    return list;
  }, [root]);

  const childCount = root.children?.length ?? 0;

  /* ---------- focus: the whole tree is one tab stop ---------- */
  const focusRefs = useRef(new Map<string, HTMLButtonElement>());
  const registerFocus = useCallback((id: string, el: HTMLButtonElement | null) => {
    if (el) focusRefs.current.set(id, el);
    else focusRefs.current.delete(id);
  }, []);
  /* wrapper elements, for measuring card rects (lights + dialog placement) */
  const rectRefs = useRef(new Map<string, HTMLElement>());
  const registerRect = useCallback((id: string, el: HTMLElement | null) => {
    if (el) rectRefs.current.set(id, el);
    else rectRefs.current.delete(id);
  }, []);

  const order = useMemo(() => [root.id, ...entries.map((e) => e.agent.id)], [root.id, entries]);
  const [focusId, setFocusId] = useState<string | null>(null);

  const onKeyDownCrew = (e: KeyboardEvent) => {
    const keys = ["ArrowRight", "ArrowDown", "ArrowLeft", "ArrowUp", "Home", "End"];
    if (!keys.includes(e.key)) return;
    e.preventDefault();
    const idx = focusId ? order.indexOf(focusId) : -1;
    let next: number;
    if (e.key === "Home") next = 0;
    else if (e.key === "End") next = order.length - 1;
    else if (e.key === "ArrowRight" || e.key === "ArrowDown") next = Math.min(idx + 1, order.length - 1);
    else next = Math.max(idx - 1, 0);
    next = Math.max(0, next);
    const id = order[next];
    setFocusId(id);
    focusRefs.current.get(id)?.focus();
  };

  /* ---------- card rects (for the top-layer dialog and the drawn routes) ---------- */
  const treeRef = useRef<HTMLDivElement>(null);
  const getRect = useCallback(
    (id: string): DOMRect | null => rectRefs.current.get(id)?.getBoundingClientRect() ?? null,
    [],
  );

  /* ---------- connector routes (measured, archify-style) ---------- */
  /* Each connection is one orthogonal polyline between two card edges, with
     12px rounded corners and a 24px transparent hit rail. Geometry is
     measured from the rendered cards, so it follows any layout. */
  const [routes, setRoutes] = useState<
    { id: string; points: Pt2[]; d: string; from: string; to: string }[]
  >([]);
  const [hoverRoute, setHoverRoute] = useState<string | null>(null);

  useLayoutEffect(() => {
    if (!wide) {
      setRoutes([]);
      return;
    }
    const measure = () => {
      const tree = treeRef.current;
      if (!tree) return;
      const origin = tree.getBoundingClientRect();
      /* The routes live inside the tree, whose coordinate space is the tree's
         own layout box. Every getBoundingClientRect below is relative to the
         viewport, so the origin subtraction is all that is needed. */
      const rel = (id: string) => {
        const el = rectRefs.current.get(id);
        if (!el) return null;
        const r = el.getBoundingClientRect();
        return {
          cx: r.left - origin.left + r.width / 2,
          top: r.top - origin.top,
          bottom: r.bottom - origin.top,
          left: r.left - origin.left,
          right: r.right - origin.left,
        };
      };
      const lead = rel(root.id);
      if (!lead) return;

      const next: { id: string; points: Pt2[]; d: string; from: string; to: string }[] = [];
      const push = (from: string, to: string, points: Pt2[]) => {
        const d = roundedPath(points, ROUTE_R);
        if (d) next.push({ id: `${from}->${to}`, points, d, from, to });
      };

      /* lead → each child: down from the lead's bottom edge, across the gap,
         down into the child's top edge */
      for (const c of root.children ?? []) {
        const t = rel(c.id);
        if (!t) continue;
        const y = lead.bottom + BUS_H / 2 - 4; /* the trunk sits in the gap */
        push(root.id, c.id, [
          [lead.cx, lead.bottom - 2],
          [lead.cx, y],
          [t.cx, y],
          [t.cx, t.top + 2],
        ]);
      }

      /* child → each of its grandchildren: the drop leaves the parent's bottom
         edge already on the gutter line (just left of the grand card), runs
         down, then bends right into the card's left edge — the pendant shape
         the original draws, with no horizontal run over the parent's tray */
      for (const c of root.children ?? []) {
        const p = rel(c.id);
        if (!p || !c.children?.length) continue;
        for (const g of c.children) {
          const t = rel(g.id);
          if (!t) continue;
          const gutter = t.left - 6; /* the gutter runs just left of the card */
          const elbowY = t.top + 22;
          push(c.id, g.id, [
            [gutter, p.bottom - 2],
            [gutter, elbowY],
            [t.left, elbowY],
          ]);
        }
      }
      setRoutes(next);
    };

    /* measure after layout settles: a frame later covers font loading and
       the grid's first paint, which otherwise leaves the routes stale */
    let raf2 = 0;
    const raf1 = requestAnimationFrame(() => {
      measure();
      raf2 = requestAnimationFrame(measure);
    });

    /* watch every card, not just the tree: the tree's own width is fixed, so
       a card resize (panel open, font swap) must still re-route */
    const ro = new ResizeObserver(measure);
    for (const el of rectRefs.current.values()) ro.observe(el);
    if (treeRef.current) ro.observe(treeRef.current);
    window.addEventListener("resize", measure);

    return () => {
      cancelAnimationFrame(raf1);
      cancelAnimationFrame(raf2);
      ro.disconnect();
      window.removeEventListener("resize", measure);
    };
  }, [wide, root, entries]);


  /* ---------- details ---------- */
  const [openId, setOpenId] = useState<string | null>(null);
  const openAgent = openId === root.id ? root : entries.find((e) => e.agent.id === openId)?.agent;

  const openCard = (agent: CrewAgent) => {
    setFocusId(agent.id);
    setOpenId((prev) => (prev === agent.id ? null : agent.id));
    onSelect?.(agent);
  };

  /* Live ticking. It used to run only while a panel was open, because the
     elapsed time appeared nowhere else. Now every card's foot plate carries
     its own duration, so the clock has to run whenever ANY agent is working —
     otherwise a running card's timer would sit frozen until you opened it. */
  const [now, setNow] = useState(Date.now());
  const anyWorking = useMemo(
    () => [root, ...entries.map((e) => e.agent)].some((a) => a.status === "active"),
    [root, entries],
  );
  useEffect(() => {
    if (!anyWorking) return;
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(t);
  }, [anyWorking]);

  /* pointerdown anywhere outside the open panel closes it, unless it lands on
     another card — whose own click switches the panel, so closing first would
     flicker.

     A pointerdown INSIDE the panel is left alone, whatever it hit. This used to
     treat everything that was not a button as dead space and look for a card
     underneath, to "see through" the panel to a card it happens to cover. That
     made the panel unusable: clicking a tool chip, the model chip, the task
     text or the usage band either closed the panel or switched it to whichever
     card lay beneath, so nothing in the panel could be clicked or selected.
     The panel is a dialog — its content belongs to it. */
  useEffect(() => {
    if (!openId) return;
    const onDown = (e: PointerEvent) => {
      const t = e.target as Element | null;
      if (!t) return;
      if (t.closest(".crew-dialog")) return;
      /* outside the panel: a card under the pointer takes over (its click
         switches the panel); anything else closes it */
      const card = t.closest("[data-agent-id]") as HTMLElement | null;
      if (!card) setOpenId(null);
    };
    window.addEventListener("pointerdown", onDown);
    return () => window.removeEventListener("pointerdown", onDown);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [openId, root, entries]);

  /* return focus to the card when its details close */
  useEffect(() => {
    if (!openId && focusId) focusRefs.current.get(focusId)?.focus();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [openId]);

  /* ---------- steering (with live-region announcement) ---------- */
  const handleSteer = (agent: CrewAgent, action: CrewSteerAction, message?: string) => {
    setAnnouncement(`${copy.actionPast[action]} ${agent.name}${message ? `: ${message}` : ""}`);
    /* pass the caller's result through — a rejected promise drives the
       panel's inline error feedback */
    return onSteer?.(agent, action, message);
  };

  /* ---------- 运行级动作（接受 / 丢弃） ---------- */
  /* 单独的状态而不是复用 steer 的：这两个动作作用在整次运行上，
     失败信息也该显示在运行条旁边，而不是某张卡片的详情面板里。 */
  const [runBusy, setRunBusy] = useState<CrewRunAction | null>(null);
  const [runError, setRunError] = useState<string | null>(null);

  /* ---------- handoff announcements + ambient-flow relay ---------- */
  const [announcement, setAnnouncement] = useState("");
  const seenHandoffs = useRef<Set<string>>(new Set(handoffs.map((h) => h.id)));

  /* the hop currently running: one route at a time, chained by onArrive so a
     downstream edge only departs once the upstream comet has landed.
     `run` increments on every hop so the FlowLine remounts even when the same
     route is asked for twice — otherwise clicking the same handoff button again
     would keep the old (finished) element and silently replay nothing. */
  const hopRun = useRef(0);
  const [activeHop, setActiveHop] = useState<
    { routeId: string; to: string; color: string; queue: string[]; run: number } | null
  >(null);

  /* advance the relay: the finished hop hands over to the next one in queue.
     The last hop lingers briefly so the comet's own fade-out can finish
     instead of vanishing on the same frame as the arrival. */
  const onHopArrive = useCallback((hop: { queue: string[] }) => {
    const [nextId, ...rest] = hop.queue;
    if (!nextId) {
      window.setTimeout(() => setActiveHop(null), 420);
      return;
    }
    setActiveHop((cur) => {
      const route = routesRef.current.find((r) => r.id === nextId);
      if (!route) return null;
      return {
        routeId: nextId,
        to: route.to,
        color: cur?.color ?? ACCENT,
        queue: rest,
        run: ++hopRun.current,
      };
    });
  }, []);

  /* routes are measured in an effect; keep a ref so the relay can read them */
  const routesRef = useRef<{ id: string; to: string }[]>([]);
  routesRef.current = routes;

  /* a handoff that arrives before the routes are measured waits for them:
     the chain can only be built once the drawn routes exist */
  const pendingHandoff = useRef<{ from: string; to: string; color: string } | null>(null);

  const startRelay = useCallback((from: string, to: string, color: string) => {
    const chain = hopChain(from, to);
    if (!chain.length) return false;
    const [first, ...rest] = chain;
    const firstRoute = routesRef.current.find((r) => r.id === first);
    setActiveHop({
      routeId: first,
      to: firstRoute?.to ?? to,
      color,
      queue: rest,
      run: ++hopRun.current,
    });
    return true;
    /* hopChain reads routesRef, which is assigned from `routes` each render */
  }, [routes]);

  useEffect(() => {
    for (const h of handoffs) {
      if (seenHandoffs.current.has(h.id)) continue;
      seenHandoffs.current.add(h.id);

      const infoOf = (id: string): { entry?: CrewEntry; name: string; isRoot: boolean } => {
        if (id === root.id) return { name: root.name, isRoot: true };
        const e = entries.find((x) => x.agent.id === id);
        return { entry: e, name: e?.agent.name ?? id, isRoot: false };
      };
      const target = infoOf(h.to);
      const source = infoOf(h.from);

      /* build the hop chain strictly along the tree: lead→linter becomes
         lead→coder then coder→linter, so each leg rides a drawn route */
      if (wide) {
        const started = startRelay(h.from, h.to, colorFor(h.to));
        if (!started) pendingHandoff.current = { from: h.from, to: h.to, color: colorFor(h.to) };
      }

      setAnnouncement(copy.handedTo(source.name, target.name, h.label));
    }
  }, [handoffs, wide, root, entries, startRelay]);

  /* if the routes were still being measured, run the queued handoff now */
  useEffect(() => {
    if (!routes.length || !pendingHandoff.current) return;
    const p = pendingHandoff.current;
    pendingHandoff.current = null;
    startRelay(p.from, p.to, p.color);
  }, [routes, startRelay]);

  /* the routes a handoff rides: from→to split at every card it passes through,
     expressed as route ids the drawn layer already owns */
  const hopChain = (from: string, to: string): string[] => {
    if (from === to) return [];
    /* the ancestor chain of a card, root first */
    const ancestors = (id: string): string[] => {
      const out: string[] = [];
      const walk = (node: CrewAgent, trail: string[]): boolean => {
        if (node.id === id) {
          out.push(...trail, node.id);
          return true;
        }
        for (const c of node.children ?? []) {
          if (walk(c, [...trail, node.id])) return true;
        }
        return false;
      };
      walk(root, []);
      return out;
    };
    const upA = ancestors(from); /* [lead, …, from] */
    const upB = ancestors(to); /* [lead, …, to] */
    if (!upA.length || !upB.length) return [];
    /* the deepest shared ancestor */
    let i = 0;
    while (i < upA.length && i < upB.length && upA[i] === upB[i]) i += 1;
    const lca = upA[i - 1];
    if (!lca) return [];
    /* up from `from` to the LCA, then down to `to` */
    const climb = upA.slice(upA.indexOf(lca)).reverse(); /* lca … from */
    const descend = upB.slice(upB.indexOf(lca) + 1); /* child … to */
    const stops = [...climb, ...descend];
    const ids = stops.slice(0, -1).map((id, k) => `${id}->${stops[k + 1]}`);
    return ids.filter((id) => routesRef.current.some((r) => r.id === id));
  };

  /* ---------- who handed to whom, as it stands right now ---------- */
  /* The lead's plate used to read "Working · 12s" — true, but it said nothing
     about the one thing a lead does. A dispatch is the mirror of the receiving
     card's handoff note, so both ends of a transfer are readable from the tree
     without opening anything. Only handoffs whose *both* ends exist in the tree
     on screen count, so switching projects can't leave a note pointing at an
     agent that isn't there. The last event per sender wins. */
  const dispatches = useMemo(() => {
    const known = new Map<string, string>([[root.id, root.name]]);
    entries.forEach((e) => known.set(e.agent.id, e.agent.name));

    const out = new Map<string, CrewDispatch>();
    /* a seeded dispatch on the tree is the baseline … */
    const seed = (a: CrewAgent) => {
      if (a.dispatch && known.has(a.dispatch)) {
        out.set(a.id, { to: known.get(a.dispatch)!, label: a.dispatchLabel });
      }
      a.children?.forEach(seed);
    };
    seed(root);
    /* … and a live event for the same sender replaces it */
    for (const h of handoffs) {
      if (!known.has(h.from) || !known.has(h.to)) continue;
      out.set(h.from, { to: known.get(h.to)!, label: h.label });
    }
    return out;
  }, [root, entries, handoffs]);

  /* ---------- header counts ---------- */
  const all = useMemo(() => [root, ...entries.map((e) => e.agent)], [root, entries]);
  const workingCount = all.filter((a) => a.status === "active").length;
  const needsYouCount = all.filter((a) => a.status === "waiting").length;
  const failedCount = all.filter((a) => a.status === "failed").length;
  const doneCount = all.filter((a) => a.status === "done").length;

  /* The switcher shows live numbers for the ACTIVE project, because those can
     be read off the tree that is already rendered — no extra round trip, and
     they cannot drift from the cards below. Every other project carries the
     counts the backend computed when it built the list, so each row still
     shows its own crew's state instead of going blank.

     Why not compute all of them here: the frontend only ever holds one tree.
     Counting the others would mean fetching every project's snapshot up front
     just to draw a menu. */
  const liveProjects = useMemo(
    () =>
      projects?.map((p) =>
        p.id === project
          ? {
              ...p,
              working: workingCount,
              needsYou: needsYouCount,
              failed: failedCount,
              done: doneCount,
            }
          : p,
      ),
    [projects, project, workingCount, needsYouCount, failedCount, doneCount],
  );

  /* ---------- render ---------- */
  const showSwitcher = projects && projects.length > 0 && onProjectChange;

  const slotProps = (a: CrewAgent) => ({
    agent: a,
    now,
    depth: a.id === root.id ? 0 : entries.find((e) => e.agent.id === a.id)?.depth ?? 1,
    col: a.id === root.id ? 0 : entries.find((e) => e.agent.id === a.id)?.col ?? 0,
    open: openId === a.id,
    tabbable: a.id === root.id,
    onOpen: openCard,
    registerFocus,
    registerRect,
    dispatch: dispatches.get(a.id),
  });

  return (
    <LocaleContext.Provider value={locale}>
      <CopyContext.Provider value={copy}>
        <section
          className={`usr-crew${className ? ` ${className}` : ""}`}
          onKeyDown={onKeyDownCrew}
        >
          {/* header */}
          <header className="crew-header">
            <div className="crew-header__title">
              {showSwitcher ? (
                <ProjectSwitcher projects={liveProjects!} project={project!} onProjectChange={onProjectChange} />
              ) : (
                title && <h2 className="crew-header__heading">{title}</h2>
              )}
            </div>
          </header>

      {/* tree */}
      <div ref={treeRef} role="tree" aria-label={title ?? copy.projects} className="crew-tree">
        {/* connector routes: one orthogonal polyline per connection, drawn
            under the cards with 12px rounded corners (archify's language).
            A live handoff runs archify's Ambient Flow along them: the first
            hop departs at once, each following hop waits for the previous
            comet to land (relay choreography). */}
        {wide && routes.length > 0 && (
          <svg
            className="crew-routes"
            data-hop={activeHop?.routeId ?? ""}
            aria-hidden="true"
          >
            {routes.map((r) => {
              return (
                <g key={r.id}>
                  {/* the 24px transparent rail: forgiving pointer geometry, the
                      visible stroke stays untouched */}
                  <path
                    d={r.d}
                    className="crew-route-hit"
                    data-composition-points={pointsAttr(r.points)}
                    onPointerEnter={() => setHoverRoute(r.id)}
                    onPointerLeave={() => setHoverRoute((h) => (h === r.id ? null : h))}
                  />
                  <path
                    d={r.d}
                    className="crew-route"
                    data-active={hoverRoute === r.id ? "" : undefined}
                    data-composition-points={pointsAttr(r.points)}
                  />
                </g>
              );
            })}
          </svg>
        )}

        {/* the ambient-flow layer: on top of the cards so the comet is never
            clipped by a card's white surface */}
        {wide && activeHop && (
          <svg
            className="crew-flow"
            aria-hidden="true"
          >
            {(() => {
              const r = routes.find((x) => x.id === activeHop.routeId);
              if (!r) return null;
              return (
                <FlowLine
                  key={`${activeHop.routeId}#${activeHop.run}`}
                  d={r.d}
                  color={activeHop.color}
                  width={0}
                  live="once"
                  ripple
                  targetGlow
                  targetId={activeHop.to}
                  onArrive={() => onHopArrive(activeHop)}
                />
              );
            })()}
          </svg>
        )}

        {/* lead */}
        <div className="crew-lead">
          <CardSlot {...slotProps(root)} size="lead" />
        </div>

        {/* 接受 / 丢弃这次运行的合并结果。
            只在这两个动作有意义时出现：有合并结果等着接受（acceptable），
            或者已经接受过（accepted，此时只显示状态，不再给按钮）。 */}
        {onRunAction && (root.acceptable || root.accepted) ? (
          <div className="crew-runbar">
            {root.accepted ? (
              <span className="crew-runbar__note">{copy.run.accepted}</span>
            ) : (
              <>
                <span className="crew-runbar__note">{copy.run.pending}</span>
                <button
                  type="button"
                  className="crew-runbar__btn crew-runbar__btn--primary"
                  disabled={runBusy !== null}
                  onClick={() => {
                    setRunBusy("accept");
                    setRunError(null);
                    Promise.resolve(onRunAction("accept"))
                      .catch((err: unknown) => setRunError(String(err)))
                      .finally(() => setRunBusy(null));
                  }}
                >
                  {runBusy === "accept" ? copy.run.accepting : copy.run.accept}
                </button>
                <button
                  type="button"
                  className="crew-runbar__btn"
                  disabled={runBusy !== null}
                  onClick={() => {
                    setRunBusy("discard");
                    setRunError(null);
                    Promise.resolve(onRunAction("discard"))
                      .catch((err: unknown) => setRunError(String(err)))
                      .finally(() => setRunBusy(null));
                  }}
                >
                  {runBusy === "discard" ? copy.run.discarding : copy.run.discard}
                </button>
              </>
            )}
            {runError ? <span className="crew-runbar__err">{runError}</span> : null}
          </div>
        ) : null}

        {childCount === 0 ? null : wide ? (
          /* ---- wide: children side by side ---- */
          <>
            {/* the gap between the lead and the children row, where the trunk runs.
                flex: none so the fixed height is kept inside the flex column —
                without it the spacer would be shrunk to zero by the flex algorithm. */}
            <div style={{ height: BUS_H, flex: 'none' }} aria-hidden="true" />
            <div
              className="crew-children"
              /* Columns are a fixed 244px — the card's own width — not a share
                 of the row. With `1fr` every added agent squeezed the existing
                 columns (243 → 192 → 158px), and since the cards stay 244px
                 wide they spilled past their column edges, so the connectors
                 no longer met the card centres. A fixed column keeps every card
                 exactly under its own line however many are added. */
              style={{
                gridTemplateColumns: `repeat(${childCount}, 244px)`,
              }}
            >
              {root.children!.map((c) => (
                <Branch
                  key={c.id}
                  childProps={slotProps(c)}
                  openOf={(id) => openId === id}
                  dispatchOf={(id) => dispatches.get(id)}
                />
              ))}
            </div>
          </>
        ) : (
          /* ---- narrow: every level indented ---- */
          <ul className="crew-narrow crew-narrow--1">
            {(root.children ?? []).map((c) => (
              <li key={c.id}>
                <CardSlot {...slotProps(c)} size="child" />
                {c.children?.length ? (
                  <ul className="crew-narrow crew-narrow--2">
                    {c.children.map((g) => (
                      <li key={g.id}>
                        <CardSlot {...slotProps(g)} size="grand" />
                      </li>
                    ))}
                  </ul>
                ) : null}
              </li>
            ))}
          </ul>
        )}
      </div>

        {/* the single details panel — anchored to the one open card, never two */}
        <CrewPanel
          agent={openAgent ?? null}
          anchorId={openId}
          now={now}
          costFmt={costFmt}
          onSteer={handleSteer}
          onClose={() => setOpenId(null)}
          getRect={getRect}
          dispatch={openId ? dispatches.get(openId) : undefined}
        />

        {/* 屏幕阅读器实时播报区：交接和干预动作会写进这里。
            用内联样式而不是类名 —— 这个类名项目里从未定义过，
            这个 div 之前是按普通块级元素渲染的，文字直接显示在页面上。 */}
        <div
          role="status"
          aria-live="polite"
          style={{
            position: 'absolute',
            width: 1,
            height: 1,
            padding: 0,
            margin: -1,
            overflow: 'hidden',
            clip: 'rect(0 0 0 0)',
            whiteSpace: 'nowrap',
            border: 0,
          }}
        >
          {announcement}
        </div>
        </section>
      </CopyContext.Provider>
    </LocaleContext.Provider>
  );
}

/* level-1 branch: card + its children hanging under it as smaller cards */
function Branch({
  childProps,
  openOf,
  dispatchOf,
}: {
  childProps: Omit<Parameters<typeof CardSlot>[0], "size">;
  openOf: (id: string) => boolean;
  /** a grand card's own dispatch — never the parent's */
  dispatchOf: (id: string) => CrewDispatch | undefined;
}) {
  const { agent } = childProps;
  const kids = agent.children ?? [];
  /* grand cards compute their own selected state, not their parent's — and
     their own dispatch: spreading the parent's props used to hand the linter a
     "handed to researcher" note that belonged to the coder above it */
  const base = { ...childProps, open: false, dispatch: undefined };
  return (
    <div className="crew-branch">
      {/* the card box is fixed 244px wide 鈥?centered in its grid column so
          connectors drawn at the column centers still meet the card */}
      <div className="crew-branch__card">
        <CardSlot {...childProps} size="child" />
      </div>
      {kids.length ? (
        <div className="crew-branch__kids">
          {kids.map((g) => (
            <div key={g.id}>
              <CardSlot
                {...base}
                agent={g}
                size="grand"
                open={openOf(g.id)}
                dispatch={dispatchOf(g.id)}
              />
            </div>
          ))}
        </div>
      ) : null}
    </div>
  );
}

/* card only 鈥?the details panel is a single crew-level instance (CrewPanel) */
export function CardSlot({
  agent,
  size,
  depth = 1,
  col = 0,
  open,
  tabbable,
  onOpen,
  registerFocus,
  registerRect,
  dispatch,
}: {
  agent: CrewAgent;
  size: "lead" | "child" | "grand";
  depth?: number;
  col?: number;
  open: boolean;
  tabbable: boolean;
  onOpen: (a: CrewAgent) => void;
  registerFocus: (id: string, el: HTMLButtonElement | null) => void;
  registerRect: (id: string, el: HTMLElement | null) => void;
  dispatch?: CrewDispatch;
}) {
  return (
    <div
      ref={(el) => registerRect(agent.id, el)}
      data-agent-id={agent.id}
      className="crew-slot"
    >
      <AgentCard
        agent={agent}
        size={size}
        depth={depth}
        col={col}
        open={open}
        tabbable={tabbable}
        onOpen={onOpen}
        registerFocus={registerFocus}
        dispatch={dispatch}
      />
    </div>
  );
}

/* the details panel 鈥?ONE instance for the whole crew, anchored to whichever
   card is open, so no two panels can ever exist at the same time */
export function CrewPanel({
  agent,
  anchorId,
  now,
  costFmt,
  onSteer,
  onClose,
  getRect,
  dispatch,
}: {
  agent: CrewAgent | null;
  anchorId: string | null;
  now: number;
  costFmt: (n: number) => string;
  onSteer?: AgentCrewProps["onSteer"];
  onClose: () => void;
  getRect: (id: string) => DOMRect | null;
  /** the same dispatch the card shows, so the panel tells the same story */
  dispatch?: CrewDispatch;
}) {
  const dlgRef = useRef<HTMLDivElement>(null);
  const [pos, setPos] = useState<{ left: number; top: number; width: number; up: boolean } | null>(null);

  /* keep the panel the card's width minus 4, centred on it, under the card (or above, flipped) */
  useLayoutEffect(() => {
    if (!agent || !anchorId) {
      setPos(null);
      return;
    }
    const update = () => {
      const r = getRect(anchorId);
      if (!r) return;
      /* the panel is the card's width minus 4, centred on it, 6px below 鈥?as measured */
      const width = Math.max(180, r.width - 4);
      let left = r.left + (r.width - width) / 2;
      left = Math.min(Math.max(left, 12), window.innerWidth - width - 12);
      const dh = dlgRef.current?.offsetHeight ?? 220;
      const spaceBelow = window.innerHeight - r.bottom;
      const up = spaceBelow < dh + 12 && r.top > dh + 12;
      const top = up ? r.top - dh - 6 : r.bottom + 6;
      setPos({ left, top: Math.max(top, 12), width, up });
    };
    update();
    window.addEventListener("resize", update);
    window.addEventListener("scroll", update, true);
    return () => {
      window.removeEventListener("resize", update);
      window.removeEventListener("scroll", update, true);
    };
  }, [agent, anchorId, getRect]);

  if (!agent) return null;
  return createPortal(
    <div
      ref={dlgRef}
      style={{
        position: "fixed",
        left: pos?.left,
        top: pos?.top,
        width: pos?.width,
        visibility: pos ? "visible" : "hidden",
      }}
      className="crew-panel-anchor"
    >
      <DetailsDialog
        /* Keyed by agent: the panel is one instance reused across cards, so
           without a key React kept its local state — the message composer
           opened on card A stayed open when you clicked card B, and a draft
           typed for one agent would have followed you to the next. */
        key={agent.id}
        agent={agent}
        now={now}
        defaultCostFormat={costFmt}
        onSteer={onSteer}
        onClose={onClose}
        up={pos?.up ?? false}
        dispatch={dispatch}
      />
    </div>,
    document.body,
  );
}

export default AgentCrew;
