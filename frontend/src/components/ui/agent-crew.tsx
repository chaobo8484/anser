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
import type {
  KeyboardEvent,
  MouseEvent as ReactMouseEvent,
  PointerEvent as ReactPointerEvent,
  ReactNode,
} from "react";
import { Avatar } from "./avatar";
import { Badge } from "./badge";
import type { BadgeTone } from "./badge";
import { Card, CardHeader, CardContent, CardFooter } from "./card";
import { ModelIcon, agentBrand, brandOf, brandLabel, modelOriginOf, modelShortName } from "./model-icon";
import { PluginIcon, pluginOf, type PluginBrand } from "./plugin-icon";
import { AgentIcon, type AgentIconName } from "./agent-icon";
import BrandMark from "../../BrandMark";
import { copyFor, formatElapsed, type CrewCopy, type CrewLocale } from "./crew-copy";
import { Spinner } from "./spinner";
import { roundedPath, pointsAttr, type Pt2 } from "./rounded-path";
import { FlowLine } from "./flow-line";
import {
  CREW_CANVAS_FOCUS_ZOOM,
  CREW_CANVAS_PAN_BAND,
  crewBandOffset,
  crewCanvasGeometry,
  crewCanvasOffsetRange,
  crewClamp,
  crewEaseInOut,
  crewRubberBand,
  crewZoomPath,
  type CrewCanvasCamera,
} from "./crew-canvas-camera";
import { MorphSelect, type MorphSelectItem } from "../arc/morph-select/morph-select";
import { CrewRunSwitcher } from "./crew-run-history";
import type { CrewRunRecord } from "../../../bindings/anser/models";
import { HoldToConfirmIconButton } from "../arc/hold-to-confirm/hold-to-confirm";
import { ArcButton } from "../arc/button/button";
import { ArcTooltip, ArcTooltipProvider } from "../arc/tooltip/tooltip";
import { Hand, Loader2, Maximize2, Minus, MousePointer2, Pause, Play, Plus, Square, Trash2 } from "lucide-react";

/* ------------------------------------------------------------------ */
/* Types                                                              */
/* ------------------------------------------------------------------ */

export type CrewStatus =
  | "active"
  | "idle"
  | "paused"
  | "waiting"
  /** Waiting for upstream to finish; not its turn to run yet.
      The backend sets all nodes to pending when building the graph, then advances in
      topological order. Omitting it would crash the first frame of a real run — the card reads
      STATUS_META[status].cardRing, and a missing entry is undefined. */
  | "pending"
  | "done"
  | "failed"
  /** Node stopped by the user from the panel; distinct from failed, retryable */
  | "stopped"
  /** Upstream is incomplete, so this node did not execute.
      Kept separate from failed: nothing went wrong, it just did not need to run.
      Merging it into failed would make the whole chain look red and hide the fact
      that "only one thing is actually wrong". */
  | "skipped"
  /** Merge hit a conflict: all changes are present, only a decision is missing.
      Kept separate from failed: the code may be correct, the two changes just touched the same spot.
      Marking it failed would suggest the node is broken, when all that is needed is picking a side. */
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
  /** Non-empty means this is an MCP server / plugin capability called by the agent. */
  source?: string;
}

/** Tool call records of an agent in this run, used for the full tool timeline of handoff messages. */
export interface CrewTimelineStep {
  id?: string;
  tool?: string;
  activity: string;
  detail?: string;
  time?: number;
  done?: boolean;
  ok?: boolean;
  output?: string;
  diff?: {
    file?: string;
    additions: number;
    deletions: number;
    lines: { kind: string; text: string }[];
  };
}

export interface CrewLastHandoff {
  from: string;
  text: string;
}

export interface CrewBoardPost {
  id: string;
  nodeId?: string;
  nodeName?: string;
  kind: string;
  text: string;
  toNodeId?: string;
  toNodeName?: string;
  createdAt?: number;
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
  /** Display name of the model in Build / the model picker (resolved by the Go side from the model catalog). */
  modelLabel?: string;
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
  /** How full the context window is, 0–1. */
  context?: number;
  /** Number of tokens used in the current context window (exact or live estimate). */
  contextUsed?: number;
  contextLimit?: number;
  /** Consumption is still a local live estimate (false after exact usage is reported). */
  contextEstimated?: boolean;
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
  /** Most recent report text back to the lead (for members), or the lead's final summary to the user */
  report?: string;
  /** Start timestamp (ms). */
  started?: number;
  /** End timestamp (ms). */
  ended?: number;
  cost?: number;
  /** Which branch this node committed to, and its commit hash. Empty means no commit. */
  branch?: string;
  commit?: string;
  /** This run has a merge result waiting to be accepted. Only shown on the lead. */
  acceptable?: boolean;
  /** Has already been accepted. */
  accepted?: boolean;
  /** This is a model-derived subagent node (generated by the backend from an ACP sub-session or a task tool call). */
  subagent?: boolean;
  /** Native subagents can be stopped individually (tool-call-style subagents have no independent session). */
  cancelable?: boolean;
  /** Tool call records across this agent's full run. */
  timeline?: CrewTimelineStep[];
  /** Messages on this run's team shared board. */
  board?: CrewBoardPost[];
  children?: CrewAgent[];
}

export interface CrewHandoff {
  id: string;
  from: string;
  to: string;
  label?: string;
  /** Time the event reached the frontend (ms epoch); the sidebar sorts it together with reports. */
  time?: number;
}

/** What a waiting agent asks to have approved — renders on the card tray
    (one line) and structured in the details panel */
export interface CrewApproval {
  /** One-line summary, e.g. "run rm -rf dist && npm run build" */
  summary: string;
  /** Optional detail lines: files touched, budget, command output so far */
  detail?: string[];
  /** The current permission request offers an allow_always option. */
  allowAlways?: boolean;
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
  /** Whether deletion from the switcher is allowed (demo items cannot be deleted) */
  deletable?: boolean;
  /** Whether running is allowed (demo items cannot run) */
  runnable?: boolean;
}

export type CrewSteerAction =
  | "message"
  | "pause"
  | "stop"
  | "resume"
  | "approve"
  | "approve_always"
  | "decline"
  | "retry";

/** Accept or discard the merge result of a run.
    Separate from steer: these are run-level actions applying to the whole run,
    not an agent on a single card. */
export type CrewRunAction = "accept" | "discard";

export interface AgentCrewProps {
  /** The lead — its children sit side by side below it. */
  root: CrewAgent;
  handoffs?: CrewHandoff[];
  title?: string;
  projects?: CrewProject[];
  project?: string;
  runs?: readonly CrewRunRecord[];
  activeRunID?: string;
  onSelectRun?: (runID: string) => void | Promise<void>;
  onProjectChange?: (id: string) => void;
  /** Long-press to delete a crew (real crews only; demo cannot be deleted) */
  onProjectDelete?: (id: string) => void | Promise<void>;
  /** Creates a new run entry without executing it yet (resumes only when the user starts it). */
  onCreateRun?: (id: string) => void | Promise<void>;
  /** Run the current crew directly (the parent uses the crew description as this run's goal) */
  onRunCrew?: (id: string) => void | Promise<void>;
  /** Whether the current crew is running */
  runActive?: boolean;
  /** Whether the current run is paused */
  runPaused?: boolean;
  /** Pause / resume the whole run */
  onPauseCrew?: (paused: boolean) => void | Promise<void>;
  /** End the entire crew run immediately */
  onStopCrew?: () => void | Promise<void>;
  /** Whether the right-hand return panel is open: when open the canvas returns to 100% centered. */
  sidebarOpen?: boolean;
  /** UI copy language. Defaults to English. */
  locale?: CrewLocale;
  /** Steering a card's agent. Return a promise that rejects to surface the
      failure inline on the panel (the button recovers, the error shows) */
  onSteer?: (
    agent: CrewAgent,
    action: CrewSteerAction,
    message?: string,
  ) => void | Promise<void>;
  /** Accept or discard this run's merge result. If omitted these two buttons are not shown. */
  onRunAction?: (action: CrewRunAction) => void | Promise<void>;
  /** Clicking a report/summary in the panel: open the right sidebar and locate the corresponding message. */
  onOpenReport?: (messageId: string) => void;
  onSelect?: (agent: CrewAgent) => void;
  formatCost?: (amount: number) => string;
  className?: string;
}

/* ------------------------------------------------------------------ */
/* Helpers                                                            */
/* ------------------------------------------------------------------ */

/* The accent, and the only accent. Every agent gets the same blue — the tree is read by shape
   and status, not by hue, so a per-agent palette (indigo / green / purple / cyan) turned the
   crew into a rainbow and made the status colours harder to spot. */
const ACCENT = "#2479ff";

/* Crew canvas camera dynamics: spring zoom, elastic bounds, inertia pan and logarithmic focus
   flights. */
const CREW_ZOOM_SPRING = { stiffness: 190, damping: 24 };
const CREW_PAN_SPRING = { stiffness: 70, damping: 18 };
const CREW_FLIGHT_MS = 620;
const CREW_WHEEL_RELEASE_MS = 170;
const CREW_WHEEL_STRETCH = 0.35;
const CREW_WHEEL_ZOOM_STEP = 0.002;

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
  if (n >= 1000) {
    return `${(n / 1000).toFixed(1).replace(/\.0$/, "")}k`;
  }
  return `${Math.round(n)}`;
}

/** Number of tokens used in the current context: prefer the raw value from the backend; old data falls back to ratio × window size. */
function usedContextTokens(agent: Pick<CrewAgent, "context" | "contextUsed" | "contextLimit">): number {
  if (typeof agent.contextUsed === "number" && agent.contextUsed > 0) {
    return agent.contextUsed;
  }
  if (typeof agent.contextLimit === "number" && agent.contextLimit > 0) {
    return Math.round(clampContext(agent.context) * agent.contextLimit);
  }
  return 0;
}

const dollars = (amount: number): string => {
  if (!Number.isFinite(amount)) return "-";
  if (amount <= 0) return "$0.00";
  if (amount < 0.01) return "<$0.01";
  return `$${amount.toFixed(2)}`;
};

const STATUS_META: Record<
  CrewStatus,
  { dot: string; cardRing: string }
> = {
  active: { dot: "#10b981", cardRing: "" },
  idle: { dot: "#a1a1aa", cardRing: "" },
  paused: { dot: "#a1a1aa", cardRing: "" },
  waiting: { dot: "#f59e0b", cardRing: "" },
  // pending: queued, not its turn yet. Same gray dot as idle —
  // both mean "not moving" to the user; distinguishing by colour would only add noise.
  pending: { dot: "#a1a1aa", cardRing: "" },
  done: { dot: "#64748b", cardRing: "" },
  failed: { dot: "#ef4444", cardRing: "" },
  stopped: { dot: "#a1a1aa", cardRing: "" },
  // skipped gets no ring: it should not compete with failed for attention.
  skipped: { dot: "#a1a1aa", cardRing: "" },
  // merge conflict uses an amber ring: the same visual language as waiting ("needs you"),
  // not red ("broken").
  needs_review: { dot: "#f59e0b", cardRing: "" },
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
  // pending uses the same tier as idle: both mean "not moving", no extra emphasis needed.
  pending: { tone: "neutral", dot: true },
  done: { tone: "success", check: true, pop: true },
  failed: { tone: "danger", x: true, pop: true },
  stopped: { tone: "neutral", dot: true },
  // skipped uses neutral gray: it was "not done", not "done badly".
  skipped: { tone: "neutral" },
  // merge conflict uses warning: like waiting it is "waiting for you",
  // not danger ("broken").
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

/** 11px/500 label in a 20px pill; the grand cards get a bare 20×20 icon pill */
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
function modelBrandOf(agent: Pick<CrewAgent, "model" | "icon">) {
  return (
    brandOf(agent.model) ??
    ((agent.model ?? "").trim().toLowerCase() === "default"
      ? agentBrand(agent.icon)
      : null)
  );
}

/** The model chip's mark: a custom logo if the caller supplied one, the brand
    glyph when the model name names a known family, else its initial. */
function ModelMark({ agent }: { agent: CrewAgent }) {
  if (agent.modelLogo) return <>{agent.modelLogo}</>;
  const brand = modelBrandOf(agent);
  if (brand) return <ModelIcon brand={brand} size={13} title={brandLabel(brand)} />;
  return (
    <span className="crew-chip__glyph--letter" aria-hidden="true">
      {agent.model!.slice(0, 1)}
    </span>
  );
}

/** Short model name shown in crew: prefer the display name from the model catalog to stay
    consistent with Build; fall back to the last segment of the id when absent. */
function modelDisplayName(agent: Pick<CrewAgent, "model" | "modelLabel">): string {
  const label = (agent.modelLabel ?? "").trim();
  if (label) return label;
  return modelShortName(agent.model);
}

/** Hover details for the model chip: which provider this model comes from, whether it is routed
    through an aggregation gateway, plus brand and context window. */
function ModelChipTip({ agent, copy }: { agent: CrewAgent; copy: CrewCopy }) {
  const origin = modelOriginOf(agent.model);
  const brand = modelBrandOf(agent);
  const rows: Array<[string, string]> = [];
  if (origin.provider) rows.push([copy.modelInfo.provider, origin.provider]);
  if (origin.gateway) rows.push([copy.modelInfo.gateway, origin.gateway]);
  if (brand) rows.push([copy.modelInfo.brand, brandLabel(brand)]);
  if (typeof agent.contextLimit === "number" && agent.contextLimit > 0) {
    rows.push([copy.modelInfo.contextWindow, fmtTokens(agent.contextLimit)]);
  }
  const full = (agent.model ?? "").trim();
  const short = modelDisplayName(agent);
  return (
    <div className="crew-model-tip">
      <div className="crew-model-tip__name">{short}</div>
      {rows.length > 0 && (
        <dl className="crew-model-tip__rows">
          {rows.map(([label, value]) => (
            <div key={label} className="crew-model-tip__row">
              <dt>{label}</dt>
              <dd>{value}</dd>
            </div>
          ))}
        </dl>
      )}
      {full && full !== short && <div className="crew-model-tip__id">{full}</div>}
    </div>
  );
}

/** A plugin chip's mark: the caller's logo, else the brand glyph. A plugin with
    neither is not a chip at all — see `hasMark`. */
function pluginBrandForTool(tool: CrewTool): PluginBrand | null {
  const brand = pluginOf(tool.name);
  if (brand) return brand;
  return tool.source ? "modelcontextprotocol" : null;
}

function isAnserTool(name?: string): boolean {
  return !!name && /anser/i.test(name);
}

function PluginMark({ tool }: { tool: CrewTool }) {
  if (tool.logo) return <>{tool.logo}</>;
  if (isAnserTool(tool.name)) return <BrandMark className="crew-chip__anser-mark" />;
  const brand = pluginBrandForTool(tool);
  return brand ? <PluginIcon brand={brand} size={13} title={tool.name} /> : null;
}

/** Whether this plugin earns a chip. A built-in tool like `shell` or `read` has
    no brand mark, so its chip would be a bare letter sitting between real
    logos — which reads as a stray character rather than as a plugin. The row is
    for MCP servers and plugins, so anything we cannot draw a mark for is left
    out of it. */
function hasMark(tool: CrewTool): boolean {
  return !!tool.logo || isAnserTool(tool.name) || pluginBrandForTool(tool) !== null;
}

/* How full the context window is, as a colour. Blue while there is room, yellow
   by 80%, red by 90%, interpolated between — a hard threshold made the bar jump
   colour for a one-percent change, which reads as a glitch rather than as a
   warning. The two warm tones are the ones the crew already uses for "needs you"
   and "failed", so a full bar speaks the same vocabulary as the status dot. */
const CTX_RAMP: { at: number; rgb: [number, number, number] }[] = [
  { at: 0.0, rgb: [36, 121, 255] }, /* #2479ff — the crew accent */
  { at: 0.76, rgb: [36, 121, 255] },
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
  // A merge conflict also "needs a person": all changes are present, only a decision is missing.
  // Use amber rather than red — it is not broken.
  if (status === "needs_review") return { rgb: "245 158 11" };
  return null;
}

function ContextBar({ agent }: { agent: CrewAgent }) {
  const copy = useCopy();
  const ctx = clampContext(agent.context);
  const hasLimit = typeof agent.contextLimit === "number" && agent.contextLimit > 0;
  const used = usedContextTokens(agent);
  /* While the window is being summarised the bar stops being a measurement: the
     figure it would show is already out of date. So the fill leaves its pressure
     colour for neutral grey, the glow (which asks for a person) drops, and the
     readout says what is happening instead of a number nobody can act on. The
     fill holds its position — the drop comes afterwards, as its own event. */
  const compacting = typeof agent.compactingSince === "number";
  const color = compacting
    ? "rgb(113 113 122)"
    : hasLimit
      ? contextColor(ctx)
      : "rgb(36 121 255)";
  /* When the window size is unknown, do not draw a progress bar, only show the used token count;
     fill proportionally only once a real limit is known. */
  const barCtx = hasLimit ? ctx : 0;
  /* A nearly-full window is the one number worth colouring: the figure turns the
     same tone as the bar, so the warning survives even at 11px. */
  const critical = !compacting && hasLimit && ctx >= 0.8;
  /* which warning band the bar is in — the track breathes in that tone */
  const tone =
    compacting || !hasLimit
      ? undefined
      : ctx >= 0.9
        ? "danger"
        : ctx >= 0.8
          ? "warn"
          : undefined;
  const readout = hasLimit
    ? `${fmtTokens(used)} / ${fmtTokens(agent.contextLimit!)}`
    : `${fmtTokens(used)}`;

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
                left: `${Math.max(barCtx, 0) * 100}%`,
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
              transform: `scaleX(${Math.max(barCtx, 0.001)})`,
              backgroundColor: color,
              ["--ctx-to" as string]: Math.max(barCtx, 0.001),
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
            style={{ width: `${Math.max(barCtx, 0.001) * 100}%` }}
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
          <span>{hasLimit ? `${fmtTokens(agent.contextLimit!)} / ${fmtTokens(agent.contextLimit!)}` : "0"}</span>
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
        const brand = t.logo ? null : pluginBrandForTool(t);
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
            {t.logo ? (
              t.logo
            ) : isAnserTool(t.name) ? (
              <BrandMark className="crew-tile__anser-mark" />
            ) : brand ? (
              <PluginIcon brand={brand} size={compact ? 9 : 11} />
            ) : null}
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
      <span className="crew-note__text" title={`${last.from}: ${last.text}`}>{last.text}</span>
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
      <span className="crew-note__text" title={approval.summary}>{approval.summary}</span>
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
      <span className="crew-note__text" title={error}>{error}</span>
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
  /* Status metadata. **A fallback is required.**
   *
   * The backend is the source of truth for status values, so this frontend mapping can always lag
   * behind — if a new status (like pending this time) is added without syncing the frontend, direct
   * index access throws a TypeError and blanks the whole crew page. That crash is far worse than a
   * wrong colour, and the only trace is a line `reading 'cardRing'` that gives no hint the cause is
   * a status value.
   *
   * Fall back to idle styling: an unknown status at least renders normally — the user sees a card
   * with a gray dot instead of a blank page. */
  const meta = STATUS_META[agent.status] ?? STATUS_META.idle;
  const color = colorFor(agent.id);
  const compact = size === "grand";
  const activity = agent.activity ?? copy.status[agent.status] ?? "";
  const hasContextLimit =
    typeof agent.contextLimit === "number" && agent.contextLimit > 0;
  const usedCtx = usedContextTokens(agent);
  const contextAria = hasContextLimit
    ? `, context ${fmtTokens(usedCtx)} / ${fmtTokens(agent.contextLimit!)}`
    : usedCtx > 0
      ? `, context ${agent.contextEstimated ? "~" : ""}${fmtTokens(usedCtx)}`
      : "";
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
    (agent.status === "failed" || agent.status === "needs_review") && agent.error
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
            onClick={(e) => {
              e.stopPropagation();
              onOpen(agent);
            }}
            aria-label={`${agent.name}: ${copy.status[agent.status]}${activity ? `, ${activity}` : ""}${contextAria}`}
            aria-haspopup="dialog"
            aria-expanded={open}
            tabIndex={tabbable ? 0 : -1}
          >
            {agent.name}
          </button>
        }
        description={agent.model && !compact ? modelDisplayName(agent) : undefined}
        action={crewStatusBadge(agent.status, copy, compact)}
      />
      <CardContent>
        <ArcTooltip content={activity || undefined} side="top">
          <div
            className="crew-act-row"
            onClick={(e) => {
              e.stopPropagation();
              onOpen(agent);
            }}
          >
            <span className="crew-act" data-live={agent.status === "active" ? "" : undefined}>
              {activity}
            </span>
          </div>
        </ArcTooltip>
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

/* Distills one line of primary work from the full task description for the panel header; the full
   description stays in the tooltip. Rules: prefer content after "Responsibilities:",
   strip role preambles, repo paths and parenthetical notes, then take the first short clause; if still
   wider than one line, cut before a coordinating conjunction rather than truncating with an ellipsis. */
function taskMainWork(task: string): string {
  let text = (task ?? "").replace(/\r\n?/g, "\n").trim();
  if (!text) return "";
  const duty = text.match(/职责[：:]\s*([\s\S]+)/);
  if (duty?.[1]) {
    text = duty[1];
  } else {
    text = text.replace(/^你是[^，,。\n]*[，,]\s*/, "");
  }
  const firstLine =
    text
      .split("\n")
      .map((s) => s.trim())
      .find(Boolean) ?? "";
  text = firstLine
    .replace(/^[-*•·\d.、)\s]+/, "")
    .replace(/^(?:请|帮我|帮忙|麻烦|负责)+[，,\s]*/, "")
    .replace(/^对仓库\s+\S+\s+中的\s*/, "")
    .replace(/[（(][^）)]*[）)]/g, "");
  text = text.split(/[，,。；;：:！!？?\n]/)[0]?.trim() ?? "";
  if (!text) return "";

  const units = (s: string) =>
    Array.from(s).reduce(
      (n, ch) => n + (ch.charCodeAt(0) >= 0x2e80 ? 1 : 0.56),
      0,
    );
  const maxUnits = 17;
  if (units(text) > maxUnits) {
    for (const c of ["以及", "同时", "并且", "并", "且", "和", "与", "及", "、", " "]) {
      let idx = text.lastIndexOf(c);
      while (idx > 0) {
        const head = text.slice(0, idx).trim();
        if (units(head) > 0 && units(head) <= maxUnits) {
          text = head;
          break;
        }
        idx = text.lastIndexOf(c, idx - 1);
      }
      if (units(text) <= maxUnits) break;
    }
  }
  if (units(text) > maxUnits) {
    let clipped = "";
    for (const ch of Array.from(text)) {
      if (units(clipped + ch) > maxUnits) break;
      clipped += ch;
    }
    text = clipped.trim();
  }
  return text;
}

function plainReportText(text: string): string {
  return (text ?? "")
    .replace(/\r\n?/g, "\n")
    .replace(/```[^\n]*\n?([\s\S]*?)```/g, "$1")
    .replace(/`([^`]+)`/g, "$1")
    .replace(/!\[([^\]]*)\]\([^)]*\)/g, "$1")
    .replace(/\[([^\]]+)\]\([^)]*\)/g, "$1")
    .replace(/^#{1,6}\s*/gm, "")
    .replace(/^>\s?/gm, "")
    .replace(/^\s*[-*+]\s+/gm, "• ")
    .replace(/^\s*---+\s*$/gm, "")
    .replace(/\*\*(.*?)\*\*/g, "$1")
    .replace(/__(.*?)__/g, "$1")
    .replace(/~~(.*?)~~/g, "$1")
    .replace(/(?<!\*)\*([^*\n]+)\*(?!\*)/g, "$1")
    .replace(/\n{3,}/g, "\n\n")
    .trim();
}

/** Panel sections that appear/disappear with status (approval request, error notice) collapse
    using height + fade so switching between "needs you / failed → normal" does not jump a whole
    block away instantly. */
function PanelCollapse({
  open,
  children,
}: {
  open: boolean;
  children: ReactNode;
}) {
  const [mounted, setMounted] = useState(open);
  const [expanded, setExpanded] = useState(open);
  const lastChildren = useRef<ReactNode>(children);
  if (open) lastChildren.current = children;
  useLayoutEffect(() => {
    if (open) {
      setMounted(true);
      let raf2 = 0;
      const raf1 = requestAnimationFrame(() => {
        raf2 = requestAnimationFrame(() => setExpanded(true));
      });
      return () => {
        cancelAnimationFrame(raf1);
        cancelAnimationFrame(raf2);
      };
    }
    setExpanded(false);
    const timer = window.setTimeout(() => setMounted(false), 320);
    return () => window.clearTimeout(timer);
  }, [open]);
  if (!mounted) return null;
  return (
    <div
      className="crew-panel__collapse"
      data-open={expanded ? "" : undefined}
      aria-hidden={expanded ? undefined : true}
    >
      <div className="crew-panel__collapse-inner">
        {open ? children : lastChildren.current}
      </div>
    </div>
  );
}

function DetailsDialog({
  agent,
  now,
  defaultCostFormat,
  onSteer,
  onClose,
  dispatch,
  onOpenReport,
}: {
  agent: CrewAgent;
  now: number;
  defaultCostFormat: (amount: number) => string;
  onSteer?: (agent: CrewAgent, action: CrewSteerAction, message?: string) => void | Promise<void>;
  onClose: () => void;
  /** who this agent handed work to — the panel mirrors the card's plate */
  dispatch?: CrewDispatch;
  /** Clicking the report/summary block jumps to the corresponding message in the right sidebar. */
  onOpenReport?: () => void;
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

  const usedTokens = usedContextTokens(agent);
  const hasLimit =
    typeof agent.contextLimit === "number" && agent.contextLimit > 0;
  const tokens =
    hasLimit || usedTokens > 0 ? fmtTokens(usedTokens) : null;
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

  const cost =
    typeof agent.cost === "number" && Number.isFinite(agent.cost)
      ? agent.cost
      : 0;
  const stats: Array<[string, ReactNode]> = [
    [copy.status[agent.status], formatElapsed(agent.started, agent.ended, now, copy.units, locale)],
    [copy.cost, defaultCostFormat(cost)],
    [copy.tokens, tokensValue],
  ];

  return (
    <ArcTooltipProvider>
      <div
        role="dialog"
        aria-label={agent.name}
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

      {/* the main work, one line at most; full text stays in the tooltip */}
      {agent.task && (
        <ArcTooltip content={agent.task}>
          <p className="crew-panel__task">{taskMainWork(agent.task)}</p>
        </ArcTooltip>
      )}

      {/* Most recent report (member → lead) or the lead's final summary;
          if the node already has an error, show the error first instead of the old report. */}
      {agent.report && !agent.error ? (
        <div
          className="crew-panel__report"
          role={onOpenReport ? "button" : undefined}
          tabIndex={onOpenReport ? 0 : undefined}
          title={onOpenReport ? "在右侧栏查看对应消息" : undefined}
          onClick={() => onOpenReport?.()}
          onKeyDown={(e) => {
            if (!onOpenReport) return;
            if (e.key === "Enter" || e.key === " ") {
              e.preventDefault();
              onOpenReport();
            }
          }}
        >
          <span className="crew-panel__report-label">
            {agent.id.endsWith("-lead") ? "总结" : "回报"}
          </span>
          <p className="crew-panel__report-text">{plainReportText(agent.report)}</p>
        </div>
      ) : null}

      {/* the failure, in full: soft red plate so it reads as an incident, not body text */}
      <PanelCollapse
        open={
          (agent.status === "failed" || agent.status === "needs_review") &&
          !!agent.error
        }
      >
        {agent.error ? (
          <p className="crew-panel__error">{agent.error}</p>
        ) : null}
      </PanelCollapse>

      {/* the model as a chip; hovering reveals which provider it comes from */}
      {agent.model && (
        <div className="crew-panel__chips">
          <ArcTooltip content={<ModelChipTip agent={agent} copy={copy} />}>
            <span className="crew-chip">
              <span className="crew-chip__glyph">
                <ModelMark agent={agent} />
              </span>
              <span className="crew-chip__label">{modelDisplayName(agent)}</span>
            </span>
          </ArcTooltip>
        </div>
      )}

      {/* what this agent wants approved, structured: the request + its detail
          lines (files, budget, command) so Approve is an informed click */}
      <PanelCollapse open={agent.status === "waiting" && !!agent.approval}>
        {agent.approval ? (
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
      </PanelCollapse>

      {/* usage band between hairlines. The first column takes the extra space:
          the running time is the one value that grows without bound ("1h23m",
          "12d23h"), and an even three-way split left it 66px — enough for the
          minutes but a truncation risk on a narrow panel, and the first thing to
          be cut. Cost and tokens are short by nature and stay equal, so the band
          keeps its rhythm while the time column is never the one that clips. */}
      {/* Nodes that have never run (idle / initial standby) have no usage to show: duration, cost
          and context are all empty, and three "-" cells would only take up space. Show after the
          first run. */}
      {agent.status !== "idle" ? (
        <div
          className="crew-panel__stats"
          style={{
            gridTemplateColumns: agent.subagent
              ? "minmax(0, 1fr)"
              : "minmax(0, 1.45fr) minmax(0, 1fr) minmax(0, 1fr)",
          }}
        >
          {(agent.subagent ? [stats[0]] : stats).map(([label, value]) => (
            <div key={label} className="crew-panel__stat">
              <div className="crew-panel__stat-label">{label}</div>
              <div className="crew-panel__stat-value">{value}</div>
            </div>
          ))}
        </div>
      ) : null}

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
          so the panel says the same thing rather than going quiet about it.
          Once the run is over nothing is being handed over any more, so the
          same row turns into the finished note instead of keeping a stale
          "handed to <member>" that reads as if work were still moving. */}
      {dispatch ? (
        <p
          className="crew-panel__line"
          title={`${copy.handedToLabel} ${dispatch.to}`}
        >
          <svg viewBox="0 0 12 12" className="crew-panel__line-glyph" fill="none" aria-hidden="true">
            <path d="M2 6h7M6.5 2.5 10 6l-3.5 3.5" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
          </svg>
          <span>
            {copy.handedToLabel} <b>{dispatch.to}</b>
          </span>
        </p>
      ) : null}

      {/* steering: equal-fill white hairline buttons on one row; a rejected
          onSteer promise surfaces here as an inline error and the button
          recovers (pending state dims the row while awaiting the result) */}
      {onSteer && (
        <>
          <div className="crew-panel__actions" data-pending={pending ? "" : undefined}>
            <div className="crew-panel__actions-group" key={agent.status}>
            {!agent.subagent && agent.status === "active" && (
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
            {!agent.subagent && agent.status === "paused" && (
              <SteerButton label={copy.action.resume} pending={pending === "resume"} onClick={() => runSteer("resume")} />
            )}
            {!agent.subagent && agent.status === "waiting" && (
              <>
                {agent.approval?.allowAlways ? (
                  <ApprovalSelect
                    pending={pending}
                    onSelect={(action) => runSteer(action)}
                  />
                ) : (
                  <SteerButton
                    label={copy.action.approve}
                    pending={pending === "approve"}
                    onClick={() => runSteer("approve")}
                  />
                )}
                <SteerButton label={copy.action.decline} pending={pending === "decline"} onClick={() => runSteer("decline")} />
              </>
            )}
            {!agent.subagent && (agent.status === "failed" || agent.status === "stopped") && (
              <SteerButton label={copy.action.retry} pending={pending === "retry"} onClick={() => runSteer("retry")} />
            )}
            {agent.subagent && agent.cancelable && agent.status === "active" && (
              <SteerButton label={copy.action.stop} pending={pending === "stop"} onClick={() => runSteer("stop")} />
            )}
            </div>
          </div>
          {steerError && (
            <p role="alert" className="crew-panel__error">
              {steerError}
            </p>
          )}
        </>
      )}
      {onSteer && !agent.subagent ? (
        <PanelCollapse open={msgOpen}>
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
              disabled={!draft.trim() || pending !== null}
            >
              <svg viewBox="0 0 16 16" className="crew-panel__send-glyph" fill="none" aria-hidden="true">
                <path d="M8 13V3M4 7l4-4 4 4" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" />
              </svg>
            </button>
          </form>
        </PanelCollapse>
      ) : null}
      </div>
    </ArcTooltipProvider>
  );
}

/* white hairline button, 30px tall, equal fill on the row — as measured on the panel.
   Type: 13/18, no tracking. The old 12.5/500 with -0.075px tracking was tuned
   for Latin: at 12.5px a CJK glyph is only ~12px wide, so medium weight fills
   the counters and the negative tracking pulls strokes into each other — e.g. the
   Approve label rendered as a smudge. CJK text needs the extra pixel and lighter weight.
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

/** Approval button: click approves this time (allow_once), long-press 0.8 seconds switches to
    always allow (allow_always). Releasing after holding only rewinds the progress and does not
    trigger approval; hover shows a tooltip hint. */
const CREW_APPROVE_HOLD_MS = 800;
/** Releasing after holding longer than this counts as "long-press cancel", not a normal click. */
const CREW_APPROVE_CLICK_MS = 180;

function ApprovalSelect({
  pending,
  onSelect,
}: {
  pending: CrewSteerAction | null;
  onSelect: (action: CrewSteerAction) => void;
}) {
  const copy = useCopy();
  const locale = useLocale();
  const disabled = pending !== null;
  const [holding, setHolding] = useState(false);
  const fillRef = useRef<HTMLSpanElement>(null);
  const rafRef = useRef<number | null>(null);
  const downAtRef = useRef(0);
  const holdingRef = useRef(false);
  const longPressRef = useRef(false);
  const cancelClickRef = useRef(false);

  const cancelAnimation = useCallback(() => {
    if (rafRef.current !== null) {
      cancelAnimationFrame(rafRef.current);
      rafRef.current = null;
    }
  }, []);

  const rewindFill = useCallback(() => {
    const fill = fillRef.current;
    if (!fill) return;
    fill.style.transition = "transform 180ms cubic-bezier(0.22, 1, 0.36, 1)";
    fill.style.transform = "scaleX(0)";
  }, []);

  const endHold = useCallback((suppressClick = false) => {
    holdingRef.current = false;
    setHolding(false);
    cancelAnimation();
    if (suppressClick) cancelClickRef.current = true;
    rewindFill();
  }, [cancelAnimation, rewindFill]);

  const startFill = () => {
    const fill = fillRef.current;
    if (!fill) return;
    cancelAnimation();
    fill.style.transition = "none";
    fill.style.transform = "scaleX(0)";
    const started = performance.now();
    const tick = (now: number) => {
      const elapsed = now - started;
      const progress = Math.min(1, elapsed / CREW_APPROVE_HOLD_MS);
      fill.style.transform = `scaleX(${progress})`;
      if (progress >= 1) {
        rafRef.current = null;
        holdingRef.current = false;
        setHolding(false);
        longPressRef.current = true;
        onSelect("approve_always");
        return;
      }
      rafRef.current = requestAnimationFrame(tick);
    };
    rafRef.current = requestAnimationFrame(tick);
  };

  useEffect(() => {
    if (disabled) endHold();
  }, [disabled, endHold]);
  useEffect(
    () => () => {
      cancelAnimation();
    },
    [cancelAnimation],
  );

  const onPointerDown = (e: ReactPointerEvent<HTMLButtonElement>) => {
    if (disabled || !e.isPrimary || e.button !== 0) return;
    longPressRef.current = false;
    cancelClickRef.current = false;
    downAtRef.current = performance.now();
    holdingRef.current = true;
    setHolding(true);
    e.currentTarget.setPointerCapture(e.pointerId);
    startFill();
  };

  const onPointerMove = (e: ReactPointerEvent<HTMLButtonElement>) => {
    if (!holdingRef.current) return;
    const box = e.currentTarget.getBoundingClientRect();
    const slack = 24;
    if (
      e.clientX < box.left - slack ||
      e.clientX > box.right + slack ||
      e.clientY < box.top - slack ||
      e.clientY > box.bottom + slack
    ) {
      endHold(true);
    }
  };

  const onPointerUp = () => {
    const wasHolding = holdingRef.current;
    const heldMs = performance.now() - downAtRef.current;
    endHold(false);
    // Held for a while before release: treat as cancelling the long press, progress rewinds, and
    // do not fire an extra click approval.
    if (wasHolding && heldMs >= CREW_APPROVE_CLICK_MS) {
      cancelClickRef.current = true;
    }
  };

  const onClick = () => {
    if (longPressRef.current || cancelClickRef.current) {
      longPressRef.current = false;
      cancelClickRef.current = false;
      return;
    }
    if (!disabled) onSelect("approve");
  };

  return (
    <ArcTooltipProvider delay={0} closeDelay={0}>
      <ArcTooltip content={copy.approveHoldHint} side="top">
        <button
          type="button"
          className="crew-btn crew-btn--select crew-approve-hold"
          data-locale={locale}
          data-holding={holding ? "" : undefined}
          disabled={disabled}
          aria-label={copy.approveHoldHint}
          onPointerDown={onPointerDown}
          onPointerMove={onPointerMove}
          onPointerUp={onPointerUp}
          onPointerCancel={() => endHold(true)}
          onLostPointerCapture={() => {
            if (holdingRef.current) endHold(true);
          }}
          onContextMenu={(e) => e.preventDefault()}
          onClick={onClick}
        >
          <span ref={fillRef} className="crew-approve-hold__fill" aria-hidden="true" />
          <span className="crew-approve-hold__label">
            {pending ? <Spinner size={12} /> : copy.action.approve}
          </span>
        </button>
      </ArcTooltip>
    </ArcTooltipProvider>
  );
}

/* ------------------------------------------------------------------ */
/* Project switcher                                                   */
/* ------------------------------------------------------------------ */

function ProjectSwitcher({
  projects,
  project,
  onProjectChange,
  onDelete,
}: {
  projects: CrewProject[];
  project: string;
  onProjectChange: (id: string) => void;
  onDelete?: (id: string) => void | Promise<void>;
}) {
  const copy = useCopy();
  const [deletingID, setDeletingID] = useState<string | null>(null);

  const handleDelete = useCallback(
    async (id: string) => {
      if (!onDelete || deletingID) return;
      setDeletingID(id);
      try {
        await onDelete(id);
      } catch {
        // The failure reason is already shown by the parent in the crew page error bar; swallow it
        // here to avoid an unhandled rejection.
      } finally {
        setDeletingID(null);
      }
    },
    [deletingID, onDelete],
  );

  /* MorphSelect instead of a hand-rolled listbox.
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
    // trailing renders only in the open dropdown: real crews place a long-press delete button to
    // the left of the check mark; count meta has been removed and is not shown in the list or trigger.
    trailing:
      p.deletable && onDelete ? (
        <HoldToConfirmIconButton
          className="chat-history__item-delete"
          label={`长按删除 Crew：${p.name}`}
          hint="长按 1 秒确认删除；键盘可按住空格或回车"
          duration={1000}
          icon={
            <Trash2
              className="size-3.5"
              strokeWidth={1.7}
              aria-hidden="true"
            />
          }
          disabled={deletingID === p.id}
          onConfirm={() => {
            void handleDelete(p.id)
          }}
        />
      ) : undefined,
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

/* ------------------------------------------------------------------ */
/* Run button                                                         */
/* ------------------------------------------------------------------ */

function RunCrewButton({
  crewId,
  runnable,
  runActive,
  runPaused,
  onRun,
}: {
  crewId: string;
  runnable: boolean;
  runActive: boolean;
  runPaused: boolean;
  onRun: (id: string) => void | Promise<void>;
}) {
  const [starting, setStarting] = useState(false);
  const disabled = !runnable || runActive || starting;
  const busy = runActive || starting;

  const handleClick = async () => {
    if (disabled) return;
    setStarting(true);
    try {
      await onRun(crewId);
    } catch {
      // The failure reason is shown by the parent in the crew page error bar.
    } finally {
      setStarting(false);
    }
  };

  return (
    <ArcButton
      variant="primary"
      className="crew-run-trigger"
      disabled={disabled}
      onClick={() => void handleClick()}
      title={
        !runnable
          ? "Demo 仅用于演示，不能运行"
          : busy
            ? "Crew 正在运行"
            : "运行 Crew"
      }
      aria-label="运行 Crew"
      aria-busy={busy}
    >
      {runPaused ? (
        <Pause className="crew-run-trigger__icon" aria-hidden="true" />
      ) : busy ? (
        <Loader2 className="crew-run-trigger__icon is-spinning" aria-hidden="true" />
      ) : (
        <Play className="crew-run-trigger__icon" aria-hidden="true" />
      )}
      <span>
        {starting
          ? "启动中…"
          : runPaused
            ? "已暂停"
            : runActive
              ? "运行中"
              : "运行"}
      </span>
    </ArcButton>
  );
}

function CrewPauseButton({
  paused,
  active,
  onToggle,
}: {
  paused: boolean;
  active: boolean;
  onToggle: (paused: boolean) => void | Promise<void>;
}) {
  const [pending, setPending] = useState(false);
  const disabled = !active || pending;
  const handleClick = async () => {
    if (disabled) return;
    setPending(true);
    try {
      await onToggle(!paused);
    } catch {
      // The failure reason is shown by the parent in the crew page error bar.
    } finally {
      setPending(false);
    }
  };
  const label = paused ? "继续 Crew" : "暂停 Crew";
  return (
    <ArcButton
      variant="secondary"
      className="crew-pause-trigger"
      disabled={disabled}
      onClick={() => void handleClick()}
      title={label}
      aria-label={label}
    >
      {paused ? (
        <Play className="crew-run-trigger__icon" aria-hidden="true" />
      ) : (
        <Pause className="crew-run-trigger__icon" aria-hidden="true" />
      )}
    </ArcButton>
  );
}

function CrewStopButton({
  active,
  onStop,
}: {
  active: boolean;
  onStop: () => void | Promise<void>;
}) {
  const [pending, setPending] = useState(false);
  const disabled = !active || pending;
  const handleClick = async () => {
    if (disabled) return;
    setPending(true);
    try {
      await onStop();
    } catch {
      // The failure reason is shown by the parent in the crew page error bar.
    } finally {
      setPending(false);
    }
  };
  const label = "结束 Crew";
  return (
    <ArcButton
      variant="secondary"
      className="crew-stop-trigger"
      disabled={disabled}
      onClick={() => void handleClick()}
      title={label}
      aria-label={label}
    >
      {pending ? (
        <Loader2 className="crew-run-trigger__icon is-spinning" aria-hidden="true" />
      ) : (
        <Square
          className="crew-run-trigger__icon crew-stop-trigger__icon"
          fill="currentColor"
          aria-hidden="true"
        />
      )}
    </ArcButton>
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
  runs = [],
  activeRunID = "",
  onSelectRun,
  onProjectChange,
  onProjectDelete,
  onCreateRun,
  onRunCrew,
  runActive = false,
  runPaused = false,
  onPauseCrew,
  onStopCrew,
  sidebarOpen = false,
  locale = "en",
  onSteer,
  onRunAction,
  onOpenReport,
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
  const entryById = useMemo(
    () => new Map(entries.map((e) => [e.agent.id, e])),
    [entries],
  );
  const rootRef = useRef(root);
  rootRef.current = root;
  // Connector geometry only depends on node structure; live context/tool/duration changes should not trigger remeasurement.
  const routeLayoutKey = useMemo(() => {
    const ids: string[] = [];
    const walk = (a: CrewAgent) => {
      ids.push(a.id);
      for (const c of a.children ?? []) walk(c);
    };
    walk(root);
    return ids.join("\u0001");
  }, [root]);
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
  const canvasRef = useRef<HTMLDivElement>(null);
  const [openId, setOpenId] = useState<string | null>(null);
  const pendingFocusRef = useRef<string | null>(null);
  /* Canvas-style viewport: the whole tree sits on a pannable, zoomable stage; toolbar and blank
     drag do not change the card DOM layout, only transform, avoiding reflow. */
  const reduceMotion = useMediaQuery("(prefers-reduced-motion: reduce)");
  const reduceMotionRef = useRef(reduceMotion);
  reduceMotionRef.current = reduceMotion;

  /* Canvas-style viewport: the whole crew tree sits on a pannable, zoomable stage; camera state
     advances frame by frame in refs (spring/inertia/flight), while React state only draws the
     transform. Minimum zoom is the ratio where the whole tree just fits the viewport, so it never
     shrinks into a tiny clump. */
  const [zoom, setZoom] = useState(1);
  const [offset, setOffset] = useState({ x: 0, y: 0 });
  const cameraRef = useRef<CrewCanvasCamera>({ zoom: 1, x: 0, y: 0 });
  const applyCamera = useCallback(
    (nextZoom: number, nextOffset: { x: number; y: number }) => {
      const prev = cameraRef.current;
      cameraRef.current = { zoom: nextZoom, x: nextOffset.x, y: nextOffset.y };
      if (
        Math.abs(nextZoom - prev.zoom) < 0.00001 &&
        Math.abs(nextOffset.x - prev.x) < 0.01 &&
        Math.abs(nextOffset.y - prev.y) < 0.01
      ) {
        return;
      }
      setZoom(nextZoom);
      setOffset(nextOffset);
    },
    [],
  );
  const geometryNow = useCallback(
    () => crewCanvasGeometry(canvasRef.current, treeRef.current),
    [],
  );
  const zoomTargetRef = useRef(0); // log zoom target, chased by the spring
  const zoomVelRef = useRef(0);
  const zoomAnchorRef = useRef<{ x: number; y: number } | null>(null);
  const lastWheelAtRef = useRef(0);
  const wheelTimerRef = useRef<number | null>(null);
  const panVelRef = useRef({ x: 0, y: 0 });
  const flightRef = useRef<{
    t0: number;
    dur: number;
    at: (t: number) => [number, number, number];
    vw: number;
    vh: number;
    end: CrewCanvasCamera;
    done?: () => void;
  } | null>(null);
  const cameraRafRef = useRef<number | null>(null);
  const lastStepAtRef = useRef(0);
  const stepCameraRef = useRef<(now: number, dt: number) => boolean>(() => false);
  const [panning, setPanning] = useState(false);
  /** Canvas tool: select mode clicks cards/selects, hand mode drags to pan the canvas. */
  const [canvasTool, setCanvasTool] = useState<"select" | "pan">("select");
  /** In select mode, holding Ctrl temporarily switches to hand mode and restores on release. */
  const [ctrlHeld, setCtrlHeld] = useState(false);
  const effectiveCanvasTool: "select" | "pan" =
    canvasTool === "pan" || ctrlHeld ? "pan" : "select";
  const suppressNextClickRef = useRef(false);
  const panStateRef = useRef<{
    id: number;
    startX: number;
    startY: number;
    origX: number;
    origY: number;
    samples: { x: number; y: number; t: number }[];
  } | null>(null);
  const userAdjustedRef = useRef(false);
  const canvasSizeRef = useRef<{ w: number; h: number } | null>(null);
  const prevSidebarOpenRef = useRef(sidebarOpen);
  const clearWheelTimer = useCallback(() => {
    if (wheelTimerRef.current !== null) {
      window.clearTimeout(wheelTimerRef.current);
      wheelTimerRef.current = null;
    }
  }, []);
  useEffect(
    () => () => {
      clearWheelTimer();
      if (cameraRafRef.current !== null) {
        cancelAnimationFrame(cameraRafRef.current);
        cameraRafRef.current = null;
      }
    },
    [clearWheelTimer],
  );
  const wakeCamera = useCallback(() => {
    if (cameraRafRef.current !== null) return;
    const tick = (now: number) => {
      cameraRafRef.current = null;
      const prev = lastStepAtRef.current;
      const dt = prev > 0 && now > prev ? (now - prev) / 1000 : 1 / 60;
      lastStepAtRef.current = now;
      if (stepCameraRef.current(now, dt)) wakeCamera();
    };
    cameraRafRef.current = window.requestAnimationFrame(tick);
  }, []);
  const haltCamera = useCallback(
    (keepTarget = false) => {
      clearWheelTimer();
      flightRef.current = null;
      panVelRef.current = { x: 0, y: 0 };
      if (!keepTarget) {
        zoomTargetRef.current = Math.log(cameraRef.current.zoom);
        zoomVelRef.current = 0;
        zoomAnchorRef.current = null;
      }
    },
    [clearWheelTimer],
  );
  const stepCamera = useCallback(
    (now: number, rawDt: number) => {
      const g = geometryNow();
      const flight = flightRef.current;
      if (flight) {
        const p = crewClamp((now - flight.t0) / flight.dur, 0, 1);
        if (p >= 1) {
          flightRef.current = null;
          zoomTargetRef.current = Math.log(flight.end.zoom);
          zoomVelRef.current = 0;
          zoomAnchorRef.current = null;
          panVelRef.current = { x: 0, y: 0 };
          applyCamera(flight.end.zoom, { x: flight.end.x, y: flight.end.y });
          flight.done?.();
          return false;
        }
        const [cx, cy, w] = flight.at(crewEaseInOut(p));
        const z = flight.vw / w;
        applyCamera(z, {
          x: flight.vw / 2 - cx * z,
          y: flight.vh / 2 - cy * z,
        });
        zoomTargetRef.current = Math.log(z);
        return true;
      }
      if (g.vw <= 2 || g.vh <= 2 || g.tw <= 0 || g.th <= 0) return false;

      const dt = rawDt > 0 && rawDt < 0.1 ? rawDt : 1 / 60;
      const minLog = Math.log(g.minZoom);
      const maxLog = Math.log(g.maxZoom);
      let targetLog = zoomTargetRef.current;
      if (now - lastWheelAtRef.current > CREW_WHEEL_RELEASE_MS) {
        const clamped = crewClamp(targetLog, minLog, maxLog);
        if (Math.abs(clamped - targetLog) > 1e-7) {
          zoomTargetRef.current = clamped;
          targetLog = clamped;
        }
      }
      const effTargetLog =
        targetLog > maxLog
          ? maxLog + crewRubberBand(targetLog - maxLog, CREW_WHEEL_STRETCH)
          : targetLog < minLog
            ? minLog - crewRubberBand(minLog - targetLog, CREW_WHEEL_STRETCH)
            : targetLog;

      const cur = cameraRef.current;
      let x = cur.x;
      let y = cur.y;
      let z = cur.zoom;
      let zVel = zoomVelRef.current;
      let pvx = panVelRef.current.x;
      let pvy = panVelRef.current.y;
      const sub = Math.max(1, Math.ceil(dt / (1 / 120)));
      const h = dt / sub;
      const settleAxis = (
        pos: number,
        vel: number,
        range: [number, number],
      ): { pos: number; vel: number } => {
        let np = pos;
        let nv = vel;
        if (reduceMotionRef.current) {
          return { pos: crewClamp(np, range[0], range[1]), vel: 0 };
        }
        const over =
          np < range[0] ? np - range[0] : np > range[1] ? np - range[1] : 0;
        if (over !== 0) {
          nv +=
            (-CREW_PAN_SPRING.stiffness * over - CREW_PAN_SPRING.damping * nv) *
            h;
          np += nv * h;
          if (Math.abs(over) < 0.25 && Math.abs(nv) < 4) {
            np = crewClamp(np, range[0], range[1]);
            nv = 0;
          }
        } else if (nv !== 0) {
          nv *= Math.exp(-3.6 * h);
          np += nv * h;
          if (Math.abs(nv) < 3) nv = 0;
        }
        return { pos: np, vel: nv };
      };

      for (let i = 0; i < sub; i++) {
        const curLog = Math.log(z);
        if (Math.abs(effTargetLog - curLog) > 1e-4 || Math.abs(zVel) > 0.001) {
          let nextLog = effTargetLog;
          if (!reduceMotionRef.current) {
            zVel +=
              (CREW_ZOOM_SPRING.stiffness * (effTargetLog - curLog) -
                CREW_ZOOM_SPRING.damping * zVel) *
              h;
            nextLog = curLog + zVel * h;
          } else {
            zVel = 0;
          }
          const nextZoom = Math.exp(nextLog);
          const anchor = zoomAnchorRef.current;
          if (anchor) {
            x = anchor.x - (anchor.x - x) * (nextZoom / z);
            y = anchor.y - (anchor.y - y) * (nextZoom / z);
          }
          z = nextZoom;
        } else if (zVel !== 0 || Math.abs(curLog - effTargetLog) > 1e-6) {
          const nextZoom = Math.exp(effTargetLog);
          const anchor = zoomAnchorRef.current;
          if (anchor) {
            x = anchor.x - (anchor.x - x) * (nextZoom / z);
            y = anchor.y - (anchor.y - y) * (nextZoom / z);
          }
          z = nextZoom;
          zVel = 0;
        }
        const range = crewCanvasOffsetRange(g, z);
        const nextX = settleAxis(x, pvx, range.x);
        x = nextX.pos;
        pvx = nextX.vel;
        const nextY = settleAxis(y, pvy, range.y);
        y = nextY.pos;
        pvy = nextY.vel;
      }

      zoomVelRef.current = zVel;
      panVelRef.current = { x: pvx, y: pvy };
      applyCamera(z, { x, y });

      const finalRange = crewCanvasOffsetRange(g, z);
      const zoomMoving =
        Math.abs(effTargetLog - Math.log(z)) > 1e-4 || Math.abs(zVel) > 0.001;
      const panMoving =
        Math.abs(pvx) > 0.5 ||
        Math.abs(pvy) > 0.5 ||
        x < finalRange.x[0] - 0.05 ||
        x > finalRange.x[1] + 0.05 ||
        y < finalRange.y[0] - 0.05 ||
        y > finalRange.y[1] + 0.05;
      if (!zoomMoving && !panMoving) {
        const snappedX = crewClamp(x, finalRange.x[0], finalRange.x[1]);
        const snappedY = crewClamp(y, finalRange.y[0], finalRange.y[1]);
        if (Math.abs(snappedX - x) > 0.001 || Math.abs(snappedY - y) > 0.001) {
          applyCamera(z, { x: snappedX, y: snappedY });
        }
        panVelRef.current = { x: 0, y: 0 };
        zoomVelRef.current = 0;
        return false;
      }
      return true;
    },
    [applyCamera, geometryNow],
  );
  stepCameraRef.current = stepCamera;

  const flyToCamera = useCallback(
    (target: CrewCanvasCamera, done?: () => void) => {
      const canvas = canvasRef.current;
      if (!canvas) return;
      const vw = canvas.clientWidth;
      const vh = canvas.clientHeight;
      clearWheelTimer();
      zoomVelRef.current = 0;
      panVelRef.current = { x: 0, y: 0 };
      zoomAnchorRef.current = null;
      const cur = cameraRef.current;
      const same =
        Math.abs(target.x - cur.x) * target.zoom < 0.5 &&
        Math.abs(target.y - cur.y) * target.zoom < 0.5 &&
        Math.abs(Math.log(cur.zoom / target.zoom)) < 0.002;
      if (reduceMotionRef.current || same || vw <= 0 || vh <= 0) {
        flightRef.current = null;
        zoomTargetRef.current = Math.log(target.zoom);
        zoomVelRef.current = 0;
        applyCamera(target.zoom, { x: target.x, y: target.y });
        done?.();
        return;
      }
      const from: [number, number, number] = [
        (vw / 2 - cur.x) / cur.zoom,
        (vh / 2 - cur.y) / cur.zoom,
        vw / cur.zoom,
      ];
      const to: [number, number, number] = [
        (vw / 2 - target.x) / target.zoom,
        (vh / 2 - target.y) / target.zoom,
        vw / target.zoom,
      ];
      flightRef.current = {
        t0: performance.now(),
        dur: CREW_FLIGHT_MS,
        at: crewZoomPath(from, to),
        vw,
        vh,
        end: target,
        done,
      };
      zoomTargetRef.current = Math.log(target.zoom);
      wakeCamera();
    },
    [applyCamera, clearWheelTimer, wakeCamera],
  );

  const fitView = useCallback(
    (animate = false) => {
      const g = geometryNow();
      if (g.vw <= 0 || g.vh <= 0 || g.tw <= 0 || g.th <= 0) return;
      const z = g.fit;
      const target: CrewCanvasCamera = {
        zoom: z,
        x: (g.vw - g.tw * z) / 2,
        y: (g.vh - g.th * z) / 2,
      };
      if (animate) {
        flyToCamera(target);
        return;
      }
      haltCamera(false);
      zoomTargetRef.current = Math.log(z);
      applyCamera(z, { x: target.x, y: target.y });
    },
    [applyCamera, flyToCamera, geometryNow, haltCamera],
  );

  /** After closing the details panel, smoothly fit the canvas back to the whole crew tree (1.0×). */
  const closeCard = useCallback(() => {
    pendingFocusRef.current = null;
    setOpenId(null);
    userAdjustedRef.current = false;
    fitView(true);
  }, [fitView]);

  /** Clicking a card: pans "card + details panel" as a whole to the canvas center.
     Which side and how tall the panel is are measured by CrewPanel and passed back here to compute the target. */
  const focusCard = useCallback(
    (id: string, animate = true, panelHeight = 0) => {
      const canvas = canvasRef.current;
      const tree = treeRef.current;
      const el = rectRefs.current.get(id);
      if (!canvas || !tree || !el) return;
      const g = geometryNow();
      if (g.vw <= 0 || g.vh <= 0) return;
      const treeRect = tree.getBoundingClientRect();
      const screenScale =
        tree.offsetWidth > 0 ? treeRect.width / tree.offsetWidth : 1;
      const inv = screenScale > 0 ? 1 / screenScale : 1;
      const r = el.getBoundingClientRect();
      const cardW = r.width * inv;
      const cardH = r.height * inv;
      const wx = (r.left - treeRect.left + r.width / 2) * inv;
      const wy = (r.top - treeRect.top + r.height / 2) * inv;
      const cur = cameraRef.current;
      const gap = 6;
      const panelH = Math.max(0, panelHeight);
      const unionW = Math.max(cardW, 180);
      const unionH = cardH + gap + panelH;
      // Ensure the card and panel together fit in the viewport (with margin around them), then decide focus zoom.
      const edgePad = 32;
      const fitUnion = Math.min(
        g.maxZoom,
        (g.vw - edgePad) / Math.max(unionW, 1),
        panelH > 0 ? (g.vh - edgePad) / Math.max(unionH, 1) : g.maxZoom,
      );
      const desired = Math.max(cur.zoom, CREW_CANVAS_FOCUS_ZOOM);
      const targetZoom = crewClamp(
        Math.min(desired, fitUnion),
        g.minZoom,
        g.maxZoom,
      );
      // The panel hangs below the card by default: anchor at the card center and shift the union
      // center down by (gap + panelHeight) / 2, so after vertical centering the card is above and
      // the panel below.
      const centerY = wy + (panelH > 0 ? (gap + panelH) / 2 : 0);
      const range = crewCanvasOffsetRange(g, targetZoom);
      const target: CrewCanvasCamera = {
        zoom: targetZoom,
        x: crewClamp(g.vw / 2 - wx * targetZoom, range.x[0], range.x[1]),
        y: crewClamp(g.vh / 2 - centerY * targetZoom, range.y[0], range.y[1]),
      };
      if (animate) {
        flyToCamera(target);
        return;
      }
      haltCamera(false);
      zoomTargetRef.current = Math.log(targetZoom);
      applyCamera(targetZoom, { x: target.x, y: target.y });
    },
    [applyCamera, flyToCamera, geometryNow, haltCamera],
  );
  const handlePanelMeasure = useCallback(
    (height: number) => {
      const id = pendingFocusRef.current;
      if (!id) return;
      pendingFocusRef.current = null;
      focusCard(id, true, height);
    },
    [focusCard],
  );
  const getRect = useCallback(
    (id: string): DOMRect | null => rectRefs.current.get(id)?.getBoundingClientRect() ?? null,
    // Recompute the panel's centering geometry after zoom/pan.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [zoom, offset.x, offset.y],
  );

  /* ---------- connector routes (measured) ---------- */
  /* Each connection is one orthogonal polyline between two card edges, with
     12px rounded corners and a 24px transparent hit rail. Geometry is
     measured from the rendered cards, so it follows any layout. */
  const [routes, setRoutes] = useState<
    { id: string; points: Pt2[]; d: string; from: string; to: string }[]
  >([]);
  const [hoverRoute, setHoverRoute] = useState<string | null>(null);
  const routesSigRef = useRef("");

  useLayoutEffect(() => {
    if (!wide) {
      routesSigRef.current = "";
      setRoutes((prev) => (prev.length ? [] : prev));
      return;
    }
    const measure = () => {
      const tree = treeRef.current;
      if (!tree) return;
      const treeRoot = rootRef.current;
      const origin = tree.getBoundingClientRect();
      /* After canvas zoom, getBoundingClientRect returns screen dimensions; SVG paths are in the
         stage's unscaled coordinate system, so convert back to tree layout coordinates first. */
      const screenScale =
        tree.offsetWidth > 0 ? origin.width / tree.offsetWidth : 1;
      const inv = screenScale > 0 ? 1 / screenScale : 1;
      const cache = new Map<
        string,
        {
          cx: number;
          top: number;
          bottom: number;
          left: number;
          right: number;
        } | null
      >();
      const rel = (id: string) => {
        if (cache.has(id)) return cache.get(id) ?? null;
        const el = rectRefs.current.get(id);
        if (!el) {
          cache.set(id, null);
          return null;
        }
        const r = el.getBoundingClientRect();
        const box = {
          cx: (r.left - origin.left + r.width / 2) * inv,
          top: (r.top - origin.top) * inv,
          bottom: (r.bottom - origin.top) * inv,
          left: (r.left - origin.left) * inv,
          right: (r.right - origin.left) * inv,
        };
        cache.set(id, box);
        return box;
      };
      const lead = rel(treeRoot.id);
      if (!lead) return;

      const next: { id: string; points: Pt2[]; d: string; from: string; to: string }[] = [];
      const push = (from: string, to: string, points: Pt2[]) => {
        const d = roundedPath(points, ROUTE_R);
        if (d) next.push({ id: `${from}->${to}`, points, d, from, to });
      };

      /* lead → each child: down from the lead's bottom edge, across the gap,
         down into the child's top edge */
      for (const c of treeRoot.children ?? []) {
        const t = rel(c.id);
        if (!t) continue;
        const y = lead.bottom + BUS_H / 2 - 4; /* the trunk sits in the gap */
        push(treeRoot.id, c.id, [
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
      for (const c of treeRoot.children ?? []) {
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
      const sig = next
        .map(
          (r) =>
            `${r.id}:${r.points
              .map((p) => `${p[0].toFixed(1)},${p[1].toFixed(1)}`)
              .join(";")}`,
        )
        .join("|");
      if (sig === routesSigRef.current) return;
      routesSigRef.current = sig;
      setRoutes(next);
    };

    /* measure after layout settles: a frame later covers font loading and
       the grid's first paint, which otherwise leaves the routes stale */
    let raf = 0;
    const scheduleMeasure = () => {
      if (raf) return;
      raf = requestAnimationFrame(() => {
        raf = 0;
        measure();
      });
    };
    let raf2 = 0;
    const raf1 = requestAnimationFrame(() => {
      measure();
      raf2 = requestAnimationFrame(measure);
    });

    /* watch every card, not just the tree: the tree's own width is fixed, so
       a card resize (panel open, font swap) must still re-route */
    const ro = new ResizeObserver(scheduleMeasure);
    for (const el of rectRefs.current.values()) ro.observe(el);
    if (treeRef.current) ro.observe(treeRef.current);
    window.addEventListener("resize", scheduleMeasure);

    return () => {
      cancelAnimationFrame(raf1);
      cancelAnimationFrame(raf2);
      cancelAnimationFrame(raf);
      ro.disconnect();
      window.removeEventListener("resize", scheduleMeasure);
    };
  }, [wide, routeLayoutKey]);

  /* When switching crews or when the run tree changes, fit the canvas to the viewport again:
     when there are few cards keep 100% centered; when there are too many members to fit, shrink
     automatically so all are visible. */
  useLayoutEffect(() => {
    userAdjustedRef.current = false;
    let raf2 = 0;
    const raf1 = requestAnimationFrame(() => {
      fitView();
      raf2 = requestAnimationFrame(() => fitView());
    });
    return () => {
      cancelAnimationFrame(raf1);
      cancelAnimationFrame(raf2);
    };
  }, [root.id, wide, fitView]);

  // In select mode, holding Ctrl temporarily switches to hand mode; releasing (or window blur)
  // restores select mode. Ctrl inside inputs is not intercepted, to avoid conflicting with text
  // selection/shortcuts.
  useEffect(() => {
    const isEditable = (target: EventTarget | null) => {
      const el = target as HTMLElement | null;
      if (!el) return false;
      const tag = el.tagName;
      return tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT" || el.isContentEditable;
    };
    const onKeyDown = (e: globalThis.KeyboardEvent) => {
      if (e.key !== "Control" || isEditable(e.target)) return;
      setCtrlHeld(true);
    };
    const onKeyUp = (e: globalThis.KeyboardEvent) => {
      if (e.key === "Control") setCtrlHeld(false);
    };
    const reset = () => setCtrlHeld(false);
    window.addEventListener("keydown", onKeyDown);
    window.addEventListener("keyup", onKeyUp);
    window.addEventListener("blur", reset);
    document.addEventListener("visibilitychange", reset);
    return () => {
      window.removeEventListener("keydown", onKeyDown);
      window.removeEventListener("keyup", onKeyUp);
      window.removeEventListener("blur", reset);
      document.removeEventListener("visibilitychange", reset);
    };
  }, []);

  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas) return;
    let raf = 0;
    let treeChanged = false;
    const onResize = () => {
      const w = canvas.clientWidth;
      const h = canvas.clientHeight;
      if (w <= 0 || h <= 0) return;
      const prev = canvasSizeRef.current;
      canvasSizeRef.current = { w, h };
      if (!userAdjustedRef.current || !prev) {
        // The user has not manually adjusted the view: keep fitting the canvas, and re-center/rescale automatically when the sidebar toggles.
        cancelAnimationFrame(raf);
        raf = requestAnimationFrame(() => fitView());
        return;
      }
      // The user has adjusted zoom/pan: when canvas size changes, keep the world point at the old
      // viewport center fixed, then clamp zoom to the new [fit, max] range and position bounds so
      // cards are not pushed offscreen.
      if (w === prev.w && h === prev.h && !treeChanged) return;
      const g = geometryNow();
      const cur = cameraRef.current;
      const worldCx = (prev.w / 2 - cur.x) / cur.zoom;
      const worldCy = (prev.h / 2 - cur.y) / cur.zoom;
      const z = crewClamp(cur.zoom, g.minZoom, g.maxZoom);
      const range = crewCanvasOffsetRange(g, z);
      const x = crewClamp(w / 2 - worldCx * z, range.x[0], range.x[1]);
      const y = crewClamp(h / 2 - worldCy * z, range.y[0], range.y[1]);
      applyCamera(z, { x, y });
      zoomTargetRef.current = Math.log(z);
      zoomVelRef.current = 0;
      panVelRef.current = { x: 0, y: 0 };
      zoomAnchorRef.current = null;
    };
    const ro = new ResizeObserver((entries) => {
      treeChanged = entries.some((entry) => entry.target === treeRef.current);
      onResize();
      treeChanged = false;
    });
    ro.observe(canvas);
    if (treeRef.current) ro.observe(treeRef.current);
    return () => {
      cancelAnimationFrame(raf);
      ro.disconnect();
    };
  }, [applyCamera, fitView, geometryNow]);

  // When the right-hand return panel opens, fit the crew canvas smoothly to the new width and center.
  // The panel itself has a 320ms expand transition; wait for the width to settle before flying back
  // to the fitted view, avoiding target drift from both sides animating at once.
  useEffect(() => {
    const wasOpen = prevSidebarOpenRef.current;
    prevSidebarOpenRef.current = sidebarOpen;
    if (!sidebarOpen || wasOpen) return;
    userAdjustedRef.current = true;
    const timer = window.setTimeout(() => {
      setOpenId(null);
      fitView(true);
    }, 340);
    return () => window.clearTimeout(timer);
  }, [sidebarOpen, fitView]);

  // Wheel zoom (centered on the pointer, spring easing with elastic bounds): in select and hand
  // modes the plain wheel behaves the same — zooming directly; Ctrl/Cmd + wheel also zooms.
  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas) return;
    const onWheel = (e: WheelEvent) => {
      e.preventDefault();
      userAdjustedRef.current = true;
      if (flightRef.current) haltCamera(false);
      clearWheelTimer();
      const g = geometryNow();
      const minLog = Math.log(g.minZoom);
      const maxLog = Math.log(g.maxZoom);
      const rect = canvas.getBoundingClientRect();
      zoomAnchorRef.current = {
        x: e.clientX - rect.left,
        y: e.clientY - rect.top,
      };
      zoomTargetRef.current = crewClamp(
        zoomTargetRef.current - e.deltaY * CREW_WHEEL_ZOOM_STEP,
        minLog - 0.7,
        maxLog + 0.7,
      );
      lastWheelAtRef.current = performance.now();
      panVelRef.current = { x: 0, y: 0 };
      wheelTimerRef.current = window.setTimeout(() => {
        wheelTimerRef.current = null;
        const next = geometryNow();
        zoomTargetRef.current = crewClamp(
          zoomTargetRef.current,
          Math.log(next.minZoom),
          Math.log(next.maxZoom),
        );
        wakeCamera();
      }, CREW_WHEEL_RELEASE_MS);
      if (reduceMotionRef.current) {
        clearWheelTimer();
        zoomTargetRef.current = crewClamp(
          zoomTargetRef.current,
          minLog,
          maxLog,
        );
        zoomVelRef.current = 0;
      }
      wakeCamera();
    };
    canvas.addEventListener("wheel", onWheel, { passive: false });
    return () => canvas.removeEventListener("wheel", onWheel);
  }, [clearWheelTimer, geometryNow, haltCamera, wakeCamera]);

  const zoomBy = (factor: number) => {
    const canvas = canvasRef.current;
    if (!canvas) return;
    userAdjustedRef.current = true;
    if (flightRef.current) haltCamera(false);
    const g = geometryNow();
    const lo = Math.log(g.minZoom);
    const hi = Math.log(g.maxZoom);
    zoomAnchorRef.current = {
      x: canvas.clientWidth / 2,
      y: canvas.clientHeight / 2,
    };
    clearWheelTimer();
    zoomTargetRef.current = crewClamp(
      zoomTargetRef.current + Math.log(factor),
      lo,
      hi,
    );
    lastWheelAtRef.current = 0;
    panVelRef.current = { x: 0, y: 0 };
    if (reduceMotionRef.current) zoomVelRef.current = 0;
    wakeCamera();
  };

  const handleCanvasPointerDown = (e: ReactPointerEvent<HTMLDivElement>) => {
    // Middle button pans in any mode; left button pans in hand mode (including holding Ctrl).
    const canPan =
      e.button === 1 || (e.button === 0 && effectiveCanvasTool === "pan");
    if (!canPan) return;
    // The toolbar lives inside the canvas node, but its own buttons must not be intercepted by hand mode.
    const target = e.target as Element | null;
    if (target?.closest(".sz-zoom")) return;
    const canvas = canvasRef.current;
    if (!canvas) return;
    e.preventDefault();
    e.stopPropagation();
    suppressNextClickRef.current = true;
    userAdjustedRef.current = true;
    haltCamera(false);
    canvas.setPointerCapture(e.pointerId);
    const cur = cameraRef.current;
    panStateRef.current = {
      id: e.pointerId,
      startX: e.clientX,
      startY: e.clientY,
      origX: cur.x,
      origY: cur.y,
      samples: [{ x: e.clientX, y: e.clientY, t: performance.now() }],
    };
    setPanning(true);
  };

  // Dragging in hand mode must not trigger card clicks/buttons; clicks are intercepted during capture.
  const handleCanvasClickCapture = (e: ReactMouseEvent<HTMLDivElement>) => {
    if (effectiveCanvasTool !== "pan" && !suppressNextClickRef.current) return;
    const target = e.target as Element | null;
    if (target?.closest(".sz-zoom")) return;
    e.preventDefault();
    e.stopPropagation();
    suppressNextClickRef.current = false;
  };

  const handleCanvasPointerMove = (e: ReactPointerEvent<HTMLDivElement>) => {
    const pan = panStateRef.current;
    if (!pan || pan.id !== e.pointerId) return;
    if (flightRef.current) haltCamera(false);
    const g = geometryNow();
    const zoom = cameraRef.current.zoom;
    const range = crewCanvasOffsetRange(g, zoom);
    const rawX = pan.origX + (e.clientX - pan.startX);
    const rawY = pan.origY + (e.clientY - pan.startY);
    applyCamera(zoom, {
      x: crewBandOffset(rawX, range.x, CREW_CANVAS_PAN_BAND),
      y: crewBandOffset(rawY, range.y, CREW_CANVAS_PAN_BAND),
    });
    const now = performance.now();
    pan.samples.push({ x: e.clientX, y: e.clientY, t: now });
    while (pan.samples.length > 2 && now - pan.samples[0].t > 90) {
      pan.samples.shift();
    }
  };

  const endCanvasPan = (e: ReactPointerEvent<HTMLDivElement>) => {
    const pan = panStateRef.current;
    if (!pan || pan.id !== e.pointerId) return;
    panStateRef.current = null;
    setPanning(false);
    if (!reduceMotionRef.current && pan.samples.length >= 2) {
      const first = pan.samples[0];
      const last = pan.samples[pan.samples.length - 1];
      if (last.t > first.t && performance.now() - last.t < 70) {
        const rate = 1000 / (last.t - first.t);
        panVelRef.current = {
          x: crewClamp((last.x - first.x) * rate, -5000, 5000),
          y: crewClamp((last.y - first.y) * rate, -5000, 5000),
        };
      }
    }
    window.setTimeout(() => {
      suppressNextClickRef.current = false;
    }, 200);
    try {
      e.currentTarget.releasePointerCapture(e.pointerId);
    } catch {
      // Ignore if the pointer was already released.
    }
    wakeCamera();
  };

  /* ---------- details ---------- */
  const openAgent = openId === root.id ? root : entries.find((e) => e.agent.id === openId)?.agent;

  const openCard = (agent: CrewAgent) => {
    setFocusId(agent.id);
    onSelect?.(agent);
    if (openId === agent.id) {
      closeCard();
      return;
    }
    pendingFocusRef.current = agent.id;
    setOpenId(agent.id);
    userAdjustedRef.current = true;
  };

  /* Live ticking only matters while the details panel is open; the panel now owns
     its own ticker so the whole crew canvas is not re-rendered every second. */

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
      const card = t.closest("[data-agent-id], .crew-branch__card") as HTMLElement | null;
      if (!card) closeCard();
    };
    window.addEventListener("pointerdown", onDown);
    return () => window.removeEventListener("pointerdown", onDown);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [openId, closeCard]);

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

  /* ---------- run-level actions (accept / discard) ---------- */
  /* Separate state rather than reusing steer's: these two actions apply to the whole run,
     and their failure message should appear beside the run bar, not inside a card's details panel. */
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
    /* A dispatch is a live fact, not a historical one: once the sender has
       finished there is nothing being handed over any more. Without this the
       lead kept pointing at its last receiver long after the run was done. */
    const live = new Set<string>();
    const note = (a: CrewAgent) => {
      known.set(a.id, a.name);
      if (
        a.status === "active" ||
        a.status === "pending" ||
        a.status === "waiting" ||
        a.status === "paused"
      ) {
        live.add(a.id);
      }
    };
    note(root);
    entries.forEach((e) => note(e.agent));

    const out = new Map<string, CrewDispatch>();
    /* a seeded dispatch on the tree is the baseline … */
    const seed = (a: CrewAgent) => {
      if (a.dispatch && live.has(a.id) && known.has(a.dispatch)) {
        out.set(a.id, { to: known.get(a.dispatch)!, label: a.dispatchLabel });
      }
      a.children?.forEach(seed);
    };
    seed(root);
    /* … and a live event for the same sender replaces it */
    for (const h of handoffs) {
      if (!live.has(h.from) || !known.has(h.to)) continue;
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
  const fitScale = crewCanvasGeometry(canvasRef.current, treeRef.current).fit;
  const zoomRatio = zoom / (fitScale > 0 ? fitScale : 1);
  const zoomReadout = `${zoomRatio < 9.95 ? zoomRatio.toFixed(1) : Math.round(zoomRatio)}×`;

  const slotProps = (a: CrewAgent) => {
    const entry = entryById.get(a.id)
    return {
      agent: a,
      depth: a.id === root.id ? 0 : (entry?.depth ?? 1),
      col: a.id === root.id ? 0 : (entry?.col ?? 0),
      open: openId === a.id,
      tabbable: a.id === root.id,
      onOpen: openCard,
      registerFocus,
      registerRect,
      dispatch: dispatches.get(a.id),
    }
  }

  return (
    <ArcTooltipProvider>
    <LocaleContext.Provider value={locale}>
      <CopyContext.Provider value={copy}>
        <section
          className={`usr-crew${className ? ` ${className}` : ""}`}
          onKeyDown={onKeyDownCrew}
        >
          {/* header */}
          <header className="crew-header">
            {showSwitcher ? (
              <div className="crew-header__switcher-row">
                <ProjectSwitcher
                  projects={liveProjects!}
                  project={project!}
                  onProjectChange={onProjectChange}
                  onDelete={onProjectDelete}
                />
                <CrewRunSwitcher
                  runs={runs}
                  activeRunID={activeRunID}
                  locale={locale}
                  onSelectRun={onSelectRun}
                  onAddRun={
                    onCreateRun && project
                      ? () => onCreateRun(project)
                      : undefined
                  }
                  addRunDisabled={
                    runActive ||
                    liveProjects?.find((p) => p.id === project)?.runnable ===
                      false
                  }
                />
                {onRunCrew ? (
                  <RunCrewButton
                    crewId={project!}
                    runnable={
                      liveProjects?.find((p) => p.id === project)?.runnable !==
                      false
                    }
                    runActive={runActive}
                    runPaused={runPaused}
                    onRun={onRunCrew}
                  />
                ) : null}
                {onPauseCrew && runActive ? (
                  <CrewPauseButton
                    paused={runPaused}
                    active={runActive}
                    onToggle={onPauseCrew}
                  />
                ) : null}
                {onStopCrew && runActive ? (
                  <CrewStopButton active={runActive} onStop={onStopCrew} />
                ) : null}
              </div>
            ) : title ? (
              <div className="crew-header__title">
                <h2 className="crew-header__heading">{title}</h2>
              </div>
            ) : null}
          </header>

      {/* tree: placed on a zoomable/pannable canvas stage, with the toolbar floating at the bottom right */}
      <div
        ref={canvasRef}
        className="crew-canvas"
        data-tool={effectiveCanvasTool}
        data-panning={panning ? "" : undefined}
        onPointerDownCapture={handleCanvasPointerDown}
        onClickCapture={handleCanvasClickCapture}
        onPointerMove={handleCanvasPointerMove}
        onPointerUp={endCanvasPan}
        onPointerCancel={endCanvasPan}
      >
        <div
          className="crew-canvas__stage"
          style={{
            transform: `translate(${offset.x}px, ${offset.y}px) scale(${zoom})`,
          }}
        >
          <div ref={treeRef} role="tree" aria-label={title ?? copy.projects} className="crew-tree">
        {/* connector routes: one orthogonal polyline per connection, drawn
            under the cards with 12px rounded corners. A live handoff runs a flow along them:
            the first hop departs at once, each following hop waits for the previous comet to
            land (relay choreography). */}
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

        {/* Accept / discard this run's merge result.
            Shown only when these actions are meaningful: a merge result is waiting to be accepted
            (acceptable), or it has already been accepted (accepted, showing only the state and no
            buttons).

            Positioned **above** the lead card: it is the run's "conclusion", and reading the
            conclusion before the cards below is the natural reading order. When placed below the
            cards, the user had to scan the whole tree before seeing the buttons, by which point
            attention had dispersed. */}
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

        {/* lead */}
        <div className="crew-lead">
          <CardSlot {...slotProps(root)} size="lead" />
        </div>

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
        </div>

        <ArcTooltipProvider>
          <div className="sz-zoom" role="group" aria-label="画布缩放">
            <ArcTooltip
              content={canvasTool === "pan" ? "切换到光标模式" : "切换到抓手模式"}
              side="top"
            >
              <button
                type="button"
                className={`sz-icon-btn${canvasTool === "pan" ? " is-active" : ""}`}
                onClick={() =>
                  setCanvasTool((prev) => (prev === "pan" ? "select" : "pan"))
                }
                aria-label={canvasTool === "pan" ? "切换到光标模式" : "切换到抓手模式"}
              >
                {canvasTool === "pan" ? (
                  <Hand size={14} strokeWidth={2} />
                ) : (
                  <MousePointer2 size={14} strokeWidth={2} />
                )}
              </button>
            </ArcTooltip>
            <ArcTooltip content="缩小画布" side="top">
              <button
                type="button"
                className="sz-icon-btn"
                onClick={() => zoomBy(1 / 1.2)}
                aria-label="缩小画布"
              >
                <Minus size={14} strokeWidth={2} />
              </button>
            </ArcTooltip>
            <ArcTooltip content="重置为 1.0×" side="top">
              <button
                type="button"
                className="sz-readout"
                onClick={() => {
                  userAdjustedRef.current = false;
                  setOpenId(null);
                  fitView(true);
                }}
                aria-label="重置缩放为 1.0×"
              >
                {zoomReadout}
              </button>
            </ArcTooltip>
            <ArcTooltip content="放大画布" side="top">
              <button
                type="button"
                className="sz-icon-btn"
                onClick={() => zoomBy(1.2)}
                aria-label="放大画布"
              >
                <Plus size={14} strokeWidth={2} />
              </button>
            </ArcTooltip>
            <ArcTooltip content="适应画布" side="top">
              <button
                type="button"
                className="sz-icon-btn"
                onClick={() => {
                  userAdjustedRef.current = false;
                  setOpenId(null);
                  fitView(true);
                }}
                aria-label="适应画布"
              >
                <Maximize2 size={13} strokeWidth={2} />
              </button>
            </ArcTooltip>
          </div>
        </ArcTooltipProvider>
      </div>

        {/* the single details panel — anchored to the one open card, never two */}
        <CrewPanel
          agent={openAgent ?? null}
          anchorId={openId}
          costFmt={costFmt}
          onSteer={handleSteer}
          onClose={closeCard}
          getRect={getRect}
          zoom={zoom}
          onPanelMeasure={handlePanelMeasure}
          onOpenReport={
            openAgent && onOpenReport
              ? () =>
                  onOpenReport(
                    openAgent.id === root.id
                      ? `${root.id}:summary`
                      : `${openAgent.id}:report`,
                  )
              : undefined
          }
          dispatch={openId ? dispatches.get(openId) : undefined}
        />

        {/* Screen-reader live region: handoffs and steering actions are written here.
            Inline styles instead of a class name — the class was never defined in this project, so
            this div previously rendered as a normal block element and the text showed on the page. */}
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
    </ArcTooltipProvider>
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
      {/* the card box is fixed 244px wide — centered in its grid column so connectors drawn at the
          column centers still meet the card */}
      <div
        className="crew-branch__card"
        onClick={(e) => {
          const target = e.target as Element | null;
          if (target?.closest(".crew-slot")) return;
          childProps.onOpen(agent);
        }}
      >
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

/* card only — the details panel is a single crew-level instance (CrewPanel) */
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
      data-subagent={agent.subagent ? "" : undefined}
      className="crew-slot"
      onClick={() => onOpen(agent)}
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

/* the details panel — ONE instance for the whole crew, anchored to whichever
   card is open, so no two panels can ever exist at the same time */
export function CrewPanel({
  agent,
  anchorId,
  costFmt,
  onSteer,
  onClose,
  getRect,
  zoom,
  onPanelMeasure,
  onOpenReport,
  dispatch,
}: {
  agent: CrewAgent | null;
  anchorId: string | null;
  costFmt: (n: number) => string;
  onSteer?: AgentCrewProps["onSteer"];
  onClose: () => void;
  getRect: (id: string) => DOMRect | null;
  /** Current canvas zoom: card rects are screen-sized, so the panel scales by the same factor
      to keep its width consistent with the card (.crew-slot). */
  zoom: number;
  /** The panel reports its real height after laying out at the target width, so the canvas can center "card + panel". */
  onPanelMeasure?: (height: number) => void;
  /** Clicking a report/summary in the panel: jump to the corresponding message in the right sidebar. */
  onOpenReport?: () => void;
  /** the same dispatch the card shows, so the panel tells the same story */
  dispatch?: CrewDispatch;
}) {
  const dlgRef = useRef<HTMLDivElement>(null);
  const [pos, setPos] = useState<{
    left: number;
    top: number;
    width: number;
    scale: number;
  } | null>(null);

  /* The details panel owns its elapsed-time ticker so only the panel re-renders
     each second, never the whole crew canvas. */
  const [now, setNow] = useState(Date.now());
  useEffect(() => {
    setNow(Date.now());
    if (!agent || agent.status !== "active") return;
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [agent?.id, agent?.status, agent?.started, agent?.ended]);

  /* Keep the panel the card's full width and scale it with the canvas camera,
     so it visually matches the card (.crew-slot) while focused or zoomed. */
  useLayoutEffect(() => {
    if (!agent || !anchorId) {
      setPos(null);
      return;
    }
    let disposed = false;
    const update = () => {
      if (disposed) return;
      const r = getRect(anchorId);
      if (!r) return;
      const scale = zoom > 0 ? zoom : 1;
      const naturalWidth = r.width / scale;
      const width = Math.max(180, naturalWidth);
      const visualWidth = width * scale;
      const visualLeft = Math.min(
        Math.max(r.left + (r.width - visualWidth) / 2, 12),
        window.innerWidth - visualWidth - 12,
      );
      const left = visualLeft + (visualWidth - width) / 2;

      const dh = dlgRef.current?.offsetHeight ?? 220;
      const gap = 6 * scale;
      // The details panel always opens downward from the bottom of the card, never flipping above
      // the card for lack of space below.
      const top = r.bottom + gap;
      setPos((prev) =>
        prev &&
        Math.abs(prev.left - left) < 0.01 &&
        Math.abs(prev.top - top) < 0.01 &&
        Math.abs(prev.width - width) < 0.01 &&
        Math.abs(prev.scale - scale) < 0.0001
          ? prev
          : { left, top, width, scale },
      );
      // Only after the width is applied to the DOM does the measured height match the final line
      // wrapping; then report it to the canvas to center the card and panel together.
      const appliedWidth = dlgRef.current?.offsetWidth ?? 0;
      if (onPanelMeasure && Math.abs(appliedWidth - width) <= 1) {
        onPanelMeasure(dh);
      }
    };
    update();
    window.addEventListener("resize", update);
    window.addEventListener("scroll", update, true);
    let ro: ResizeObserver | null = null;
    if (dlgRef.current) {
      ro = new ResizeObserver(update);
      ro.observe(dlgRef.current);
    }
    return () => {
      disposed = true;
      window.removeEventListener("resize", update);
      window.removeEventListener("scroll", update, true);
      ro?.disconnect();
    };
  }, [agent, anchorId, getRect, zoom, pos?.width, onPanelMeasure]);

  if (!agent) return null;
  return createPortal(
    <div
      ref={dlgRef}
      style={{
        position: "fixed",
        left: pos?.left,
        top: pos?.top,
        width: pos?.width,
        transform: pos ? `scale(${pos.scale})` : undefined,
        transformOrigin: "top center",
        willChange: "transform",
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
        onOpenReport={onOpenReport}
        dispatch={dispatch}
      />
    </div>,
    document.body,
  );
}

export default AgentCrew;
