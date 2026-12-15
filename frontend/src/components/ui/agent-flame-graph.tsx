/* AgentFlameGraph — a multi-agent run's call stack as a flame graph.
 *
 * Written from the published API and measured geometry rather than from the Pro
 * source: the blocks, the axis, the packing, the mark and the card are rebuilt
 * here. A run is a tree of timed spans — agents containing LLM calls and tool
 * calls — and every block is as wide as it took.
 *
 * Three ways to size a block, because they answer different questions:
 *   time   — where the wall clock went (spans nest, so blocks overlap in x)
 *   tokens — what the context budget went to (leaves pack left to right)
 *   cost   — what the money went to (same packing)
 * Time is the only metric where a child can start before its sibling ends, so
 * it positions by timestamp; the other two cannot overlap and are packed.
 */

import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { ModelIcon, brandOf } from "./model-icon";
import type { CrewLocale } from "./crew-copy";

/* ------------------------------------------------------------------ */
/* Types                                                              */
/* ------------------------------------------------------------------ */

export type FlameKind = "agent" | "llm" | "tool";
export type FlameStatus = "running" | "done" | "failed";
export type FlameMetric = "time" | "tokens" | "cost";

export interface FlameNode {
  id: string;
  name: string;
  kind: FlameKind;
  /** ms from the start of the run */
  start: number;
  /** ms from the start; leave out while it runs */
  end?: number;
  /** "running" makes the right edge grow to `now` and adds the sweep */
  status?: FlameStatus;
  /** this block's OWN tokens — children are added on top */
  tokens?: number;
  /** this block's OWN cost */
  cost?: number;
  model?: string;
  tool?: string;
  detail?: string;
  error?: string;
  icon?: ReactNode;
  children?: FlameNode[];
}

export interface AgentFlameGraphProps {
  root: FlameNode;
  title?: string;
  /** first crumb of the breadcrumb */
  rootLabel?: string;
  /** the clock, in ms from the run's start */
  now?: number;
  /** or when the run started (epoch ms) — the component keeps its own clock */
  startedAt?: number;
  /** Visible time window for a LIVE run, in ms. A live run keeps a fixed scale
      and slides this window to the right, so a block's width is its real
      duration and old work scrolls out to the left. A finished run (or a zoom
      into a finished subtree) ignores this and fits its whole span instead.
      Defaults to 60s. */
  windowMs?: number;
  /** How often the window advances, in ms — the transition duration matches it,
      which is what turns discrete ticks into continuous scrolling. Defaults to
      100ms (10 updates a second, interpolated). */
  tickMs?: number;
  metric?: FlameMetric;
  defaultMetric?: FlameMetric;
  onMetricChange?: (m: FlameMetric) => void;
  zoomId?: string | null;
  defaultZoomId?: string | null;
  onZoomChange?: (id: string | null) => void;
  query?: string;
  defaultQuery?: string;
  onQueryChange?: (q: string) => void;
  onRetry?: (block: FlameNode) => void;
  formatCost?: (amount: number) => string;
  locale?: CrewLocale;
  className?: string;
}

/* ------------------------------------------------------------------ */
/* Copy                                                               */
/* ------------------------------------------------------------------ */

interface FlameCopy {
  live: string;
  running: string;
  done: string;
  failed: string;
  time: string;
  tokens: string;
  cost: string;
  search: string;
  clear: string;
  zoomHint: string;
  total: string;
  self: string;
  run: string;
  noMatch: string;
  retry: string;
  retryHint: string;
  matches: (n: number, pct: number) => string;
  agent: string;
  llm: string;
  tool: string;
}

const COPY: Record<CrewLocale, FlameCopy> = {
  en: {
    live: "Live",
    running: "Running",
    done: "Done",
    failed: "Failed",
    time: "Time",
    tokens: "Tokens",
    cost: "Cost",
    search: "Search",
    clear: "Clear search",
    zoomHint: "Click a block to zoom in",
    total: "Total",
    self: "Self",
    run: "Run",
    noMatch: "No blocks match",
    retry: "Retry",
    retryHint: "R",
    matches: (n, pct) => `${n} ${n === 1 ? "match" : "matches"} · ${pct}% of time`,
    agent: "Agent",
    llm: "LLM call",
    tool: "Tool call",
  },
  zh: {
    live: "实时",
    running: "运行中",
    done: "已完成",
    failed: "失败",
    time: "时间",
    tokens: "上下文",
    cost: "花费",
    search: "搜索",
    clear: "清除搜索",
    zoomHint: "点击方块放大",
    total: "总计",
    self: "自身",
    run: "运行",
    noMatch: "没有匹配的方块",
    retry: "重试",
    retryHint: "R",
    matches: (n, pct) => `${n} 个匹配 · 占 ${pct}% 时间`,
    agent: "智能体",
    llm: "模型调用",
    tool: "工具调用",
  },
};

/* ------------------------------------------------------------------ */
/* Geometry                                                           */
/* ------------------------------------------------------------------ */

/* Measured from the reference: 20px block on a 22px row, 4px radius, 1px of
   air above each block so neighbouring rows never touch. */
const ROW_H = 22;
const BLOCK_TOP = 1;
/* packed layouts keep 1px between siblings so two blocks never read as one */
const PACK_GAP = 1;
/* fixed height: 10 rows, deeper trees scroll inside (the published spec) */
const ROWS = 10;
/* below 40px there is no room for a name; from 150px the value pill fits */
const LABEL_MIN = 40;
const VALUE_MIN = 150;
/* the container below which the header re-flows into its narrow layout */
const NARROW_AT = 520;

interface Span {
  node: FlameNode;
  depth: number;
  /** resolved end — the node's own, or `now` while it runs */
  end: number;
  self: number;
  totalTokens: number;
  totalCost: number;
  /** ms of this block's span not covered by its children */
  selfTime: number;
}

/* A run can be deep; a shallow tree still keeps the fixed 10 rows.
 *
 * `walk` reads the tree's DECLARED shape and is independent of the clock: an
 * open-ended block keeps its declared end (or its start) here. That makes the
 * result stable across frames, so React does not re-walk 45 nodes 60 times a
 * second. Everything that depends on `now` is derived at render time by
 * `liveOf` below. */
function walk(root: FlameNode): Span[] {
  const out: Span[] = [];
  const rec = (node: FlameNode, depth: number): Span => {
    const declared = typeof node.end === "number" && Number.isFinite(node.end) ? node.end : null;
    const end = declared ?? node.start + 1;
    const kids = node.children ?? [];
    const childSpans = kids.map((k) => rec(k, depth + 1));

    const own = Number.isFinite(node.tokens) && (node.tokens ?? 0) > 0 ? node.tokens! : 0;
    const ownCost = Number.isFinite(node.cost) && (node.cost ?? 0) > 0 ? node.cost! : 0;
    const totalTokens = own + childSpans.reduce((s, c) => s + c.totalTokens, 0);
    const totalCost = ownCost + childSpans.reduce((s, c) => s + c.totalCost, 0);

    /* Self time is the span's own clock minus the union of its children — not
       the sum, or overlapping children would be double-counted and a parent
       could report negative self time. */
    let covered = 0;
    if (childSpans.length) {
      const ranges = childSpans
        .map((c) => [Math.max(c.node.start, node.start), Math.min(c.end, end)] as const)
        .filter(([a, b]) => b > a)
        .sort((a, b) => a[0] - b[0]);
      let curStart = -1;
      let curEnd = -1;
      for (const [a, b] of ranges) {
        if (curStart < 0) {
          curStart = a;
          curEnd = b;
        } else if (a <= curEnd) {
          curEnd = Math.max(curEnd, b);
        } else {
          covered += curEnd - curStart;
          curStart = a;
          curEnd = b;
        }
      }
      if (curStart >= 0) covered += curEnd - curStart;
    }
    const span = Math.max(0, end - node.start);
    const selfTime = Math.max(0, span - covered);

    const s: Span = {
      node,
      depth,
      end,
      self: span,
      totalTokens,
      totalCost,
      selfTime,
    };
    out.push(s);
    return s;
  };
  rec(root, 0);
  return out;
}

/** a node's own numbers (not its children's) */
function ownTokensOf(n: FlameNode): number {
  return Number.isFinite(n.tokens) && (n.tokens ?? 0) > 0 ? n.tokens! : 0;
}
function ownCostOf(n: FlameNode): number {
  return Number.isFinite(n.cost) && (n.cost ?? 0) > 0 ? n.cost! : 0;
}

/* The clock-dependent half of a span. A running block has no end yet, so it
   reaches to `now`; its tokens and cost grow with the time it has spent.
 *
 * `childTokens` / `childCost` are passed IN, already summed from the children's
 * own live values. They cannot be derived from `s.totalTokens` here: that is the
 * static aggregate, while a running child has grown past it — subtracting a
 * static total from a growing own value is what made the root report less than
 * the sum of its children.
 *
 * The burn model: tokens grow with the time past the declared span at a rate
 * derived from the block's own numbers, with a decaying tail that never reaches
 * zero — so the Tokens and Cost views always move, but never run away. */
function liveOf(
  s: Span,
  now: number,
  childTokens: number,
  childCost: number,
): { end: number; tokens: number; cost: number } {
  const running = statusOf(s.node) === "running";
  if (!running) {
    return { end: s.end, tokens: childTokens + ownTokensOf(s.node), cost: childCost + ownCostOf(s.node) };
  }

  const end = Math.max(s.node.start + 1, now);

  const declared = typeof s.node.end === "number" ? s.node.end - s.node.start : 0;
  const nominal = declared > 0 ? declared : 20_000;
  const ownTokens = ownTokensOf(s.node);
  const ownCost = ownCostOf(s.node);

  /* A block with NO numbers of its own (an agent, which spends only through its
     children) must not invent a burn — its totals are its children's, and they
     already grow. Only a block that actually reports tokens/cost has a rate.
     An earlier floor of "6 tokens per ms for everyone" made every agent burn
     6K/s out of thin air, which is why a 15.7K test runner showed 60K. */
  const tokenRate = ownTokens > 0 ? ownTokens / nominal : 0;
  const costRate = ownCost > 0 ? ownCost / nominal : 0;

  /* Extra burn with a decaying tail. `over` counts from the block's own start,
     not from the end of a nominal span: a live block is burning from the first
     second, and waiting 20s before any movement made the Tokens and Cost views
     look frozen for the first half minute of watching. The tail decays so the
     numbers stay readable. */
  const elapsed = Math.max(0, end - s.node.start);
  const over = elapsed / nominal;
  const extraFactor = (over / (1 + over)) * 0.6 + over * 0.15;

  return {
    end,
    tokens: childTokens + ownTokens + tokenRate * nominal * extraFactor,
    cost: childCost + ownCost + costRate * nominal * extraFactor,
  };
}

/* ------------------------------------------------------------------ */
/* Formatting                                                         */
/* ------------------------------------------------------------------ */

/** "3.9s" · "46s" · "1m 38s" — sub-second detail only where it matters */
function fmtDur(ms: number, locale: CrewLocale = "en"): string {
  if (!Number.isFinite(ms) || ms <= 0) return locale === "zh" ? "0秒" : "0s";
  if (ms < 10_000) {
    const v = (ms / 1000).toFixed(1);
    return locale === "zh" ? `${v}秒` : `${v}s`;
  }
  const s = Math.round(ms / 1000);
  if (s < 60) return locale === "zh" ? `${s}秒` : `${s}s`;
  const m = Math.floor(s / 60);
  const rest = s % 60;
  if (locale === "zh") return rest ? `${m}分${rest}秒` : `${m}分`;
  return rest ? `${m}m ${rest}s` : `${m}m`;
}

/** axis labels read as whole steps: "0" · "30s" · "1m" · "1m 30s" */
function fmtTick(ms: number, locale: CrewLocale = "en"): string {
  if (ms <= 0) return "0";
  const s = Math.round(ms / 1000);
  if (s < 60) return locale === "zh" ? `${s}秒` : `${s}s`;
  const m = Math.floor(s / 60);
  const rest = s % 60;
  if (locale === "zh") return rest ? `${m}分${rest}秒` : `${m}分`;
  return rest ? `${m}m ${rest}s` : `${m}m`;
}

function fmtTokens(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return "0";
  if (n >= 1000) return `${(n / 1000).toFixed(1)}K`;
  return String(Math.round(n));
}

function dollars(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return "$0";
  if (n < 1) return `$${n.toFixed(2)}`;
  return `$${n.toFixed(2)}`;
}

/* A round step for the axis. The ladder includes 1.5 and 3 because a 98-second
   run wants ticks every 30s — with only 1/2/5 the choice lands on 50s and the
   whole axis collapses to two labels.
   The pick is the smallest round step that does not exceed the target count:
   "at most N labels, the roundest one that fits". Choosing by closest error
   instead made 20s and 30s flip on a few pixels of width. */
function niceStep(span: number, target: number): number {
  if (!(span > 0)) return 1;
  const mag = Math.pow(10, Math.floor(Math.log10(span / Math.max(1, target))));
  const ladder = [1, 1.5, 2, 3, 5, 7.5, 10];
  for (const mult of [1, 10]) {
    for (const f of ladder) {
      const step = f * mag * mult;
      if (span / step <= target) return step;
    }
  }
  return span;
}

/* ------------------------------------------------------------------ */
/* Icons                                                              */
/* ------------------------------------------------------------------ */

const PLAY = (
  <svg viewBox="0 0 24 24" fill="none" width="12" height="12" aria-hidden="true">
    <path
      d="M18.89 12.85c-.35 1.34-2.02 2.29-5.36 4.19-3.23 1.83-4.85 2.75-6.15 2.38a3.2 3.2 0 0 1-1.42-1.16C5 17.31 5 15.44 5 11.69v-.38c0-3.75 0-5.62.96-6.58a3.2 3.2 0 0 1 1.42-.84c1.3-.37 2.92.55 6.15 2.38 3.34 1.9 5.01 2.85 5.36 4.19a2.3 2.3 0 0 1 0 2.39Z"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinejoin="round"
    />
  </svg>
);

const CHEV = (
  <svg viewBox="0 0 12 12" width="10" height="10" fill="none" aria-hidden="true">
    <path d="m4.5 2.5 3.5 3.5-3.5 3.5" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" />
  </svg>
);

const MAG = (
  <svg viewBox="0 0 24 24" fill="none" width="14" height="14" aria-hidden="true">
    <path d="M17.5 17.5 22 22" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" />
    <circle cx="11" cy="11" r="9" stroke="currentColor" strokeWidth="2" />
  </svg>
);

const XMARK = (
  <svg viewBox="0 0 12 12" width="12" height="12" fill="none" aria-hidden="true">
    <path d="m3 3 6 6M9 3l-6 6" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
  </svg>
);

const TERMINAL = (
  <svg viewBox="0 0 12 12" width="12" height="12" fill="none" aria-hidden="true">
    <rect x="1" y="1.5" width="10" height="9" rx="2" stroke="currentColor" strokeWidth="1.1" />
    <path d="m3.2 4.6 1.7 1.4-1.7 1.4M6.6 7.6h2.2" stroke="currentColor" strokeWidth="1.1" strokeLinecap="round" strokeLinejoin="round" />
  </svg>
);

const SEARCH_GLYPH = (
  <svg viewBox="0 0 12 12" width="12" height="12" fill="none" aria-hidden="true">
    <circle cx="5.2" cy="5.2" r="3.6" stroke="currentColor" strokeWidth="1.1" />
    <path d="m8 8 2.4 2.4" stroke="currentColor" strokeWidth="1.1" strokeLinecap="round" />
  </svg>
);

const FILE_GLYPH = (
  <svg viewBox="0 0 12 12" width="12" height="12" fill="none" aria-hidden="true">
    <path d="M3 1.5h4L9.5 4v6.5H3z" stroke="currentColor" strokeWidth="1.1" strokeLinejoin="round" />
    <path d="M7 1.5V4h2.5" stroke="currentColor" strokeWidth="1.1" strokeLinejoin="round" />
  </svg>
);

const BRANCH_GLYPH = (
  <svg viewBox="0 0 12 12" width="12" height="12" fill="none" aria-hidden="true">
    <circle cx="3.2" cy="2.6" r="1.3" stroke="currentColor" strokeWidth="1.1" />
    <circle cx="3.2" cy="9.4" r="1.3" stroke="currentColor" strokeWidth="1.1" />
    <circle cx="8.8" cy="2.6" r="1.3" stroke="currentColor" strokeWidth="1.1" />
    <path d="M3.2 3.9v4.2M8.8 3.9v1.6c0 1.2-1 2.2-2.2 2.2H4.5" stroke="currentColor" strokeWidth="1.1" strokeLinecap="round" />
  </svg>
);

const CHECK_GLYPH = (
  <svg viewBox="0 0 12 12" width="12" height="12" fill="none" aria-hidden="true">
    <path d="m2.4 6.4 2.4 2.4 4.8-5.2" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
  </svg>
);

const GLOBE_GLYPH = (
  <svg viewBox="0 0 12 12" width="12" height="12" fill="none" aria-hidden="true">
    <circle cx="6" cy="6" r="4.6" stroke="currentColor" strokeWidth="1.1" />
    <path d="M1.4 6h9.2M6 1.4c2.6 2.6 2.6 6.6 0 9.2M6 1.4c-2.6 2.6-2.6 6.6 0 9.2" stroke="currentColor" strokeWidth="1.1" />
  </svg>
);

/** A tool's glyph by name. The reference shows each vendor's logo; a keyword
 *  map keeps this component dependency-free while still telling `shell.run`
 *  apart from `github.get_file` at 12px. */
function toolGlyph(name: string): ReactNode {
  const n = name.toLowerCase();
  if (/shell|bash|exec|terminal|run/.test(n)) return TERMINAL;
  if (/search|find|query|grep/.test(n)) return SEARCH_GLYPH;
  if (/branch|merge|rebase|checkout/.test(n)) return BRANCH_GLYPH;
  if (/test|lint|check|verify|build/.test(n)) return CHECK_GLYPH;
  if (/http|fetch|url|web|request/.test(n)) return GLOBE_GLYPH;
  return FILE_GLYPH;
}

/** The 3×3 pixel mark an agent carries. Derived from its id, so the same agent
 *  always looks the same — and lit cells animate on a diagonal when it runs. */
function markPattern(id: string): boolean[] {
  let h = 2166136261;
  for (let i = 0; i < id.length; i++) {
    h ^= id.charCodeAt(i);
    h = Math.imul(h, 16777619);
  }
  const bits: boolean[] = [];
  for (let i = 0; i < 9; i++) {
    bits.push(((h >>> (i * 3)) & 7) > 2);
  }
  /* never a blank mark: at least three lit cells, or it reads as a smudge */
  const lit = bits.filter(Boolean).length;
  for (let i = 0; lit < 3 && i < 9; i++) {
    if (!bits[i]) {
      bits[i] = true;
      break;
    }
  }
  return bits;
}

function PixelMark({ id, busy }: { id: string; busy?: boolean }) {
  const bits = useMemo(() => markPattern(id), [id]);
  /* the diagonal delay is what makes the mark read as activity rather than as
     nine dots blinking in place */
  const delayOf = (i: number) => `${(i % 3) * 120 + Math.floor(i / 3) * 120}ms`;
  return (
    <span className="afg-mark" data-busy={busy ? "" : undefined} aria-hidden="true">
      {bits.map((on, i) => (
        <i key={i} data-on={on ? "" : undefined} style={{ animationDelay: delayOf(i) }} />
      ))}
    </span>
  );
}

/* ------------------------------------------------------------------ */
/* Component                                                          */
/* ------------------------------------------------------------------ */

export function AgentFlameGraph({
  root,
  title,
  rootLabel,
  now: nowProp,
  startedAt,
  windowMs = 60_000,
  tickMs = 100,
  metric: metricProp,
  defaultMetric = "time",
  onMetricChange,
  zoomId: zoomProp,
  defaultZoomId = null,
  onZoomChange,
  query: queryProp,
  defaultQuery = "",
  onQueryChange,
  onRetry,
  formatCost,
  locale = "en",
  className = "",
}: AgentFlameGraphProps) {
  const copy = COPY[locale] ?? COPY.en;
  const cost = formatCost ?? dollars;

  /* ---------- controlled / uncontrolled ---------- */
  const [metricU, setMetricU] = useState<FlameMetric>(defaultMetric);
  const metric = metricProp ?? metricU;
  const setMetric = (m: FlameMetric) => {
    if (metricProp == null) setMetricU(m);
    onMetricChange?.(m);
  };

  const [zoomU, setZoomU] = useState<string | null>(defaultZoomId);
  const zoomId = zoomProp !== undefined ? zoomProp : zoomU;
  const setZoom = (id: string | null) => {
    if (zoomProp === undefined) setZoomU(id);
    onZoomChange?.(id);
  };

  const [queryU, setQueryU] = useState(defaultQuery);
  const query = queryProp ?? queryU;
  const setQuery = (q: string) => {
    if (queryProp == null) setQueryU(q);
    onQueryChange?.(q);
  };

  /* ---------- the clock ---------- */
  /* Two things depend on time, and they have different needs.
     
     The SCROLL must be perfectly smooth, so the layer's translate is written
     straight to a CSS variable every animation frame — no React render, no
     layout, just a compositor transform.
     
     The DATA (a running block's width, the header's token count) only needs to
     look continuous. Re-rendering 45 blocks 60 times a second is what made the
     graph stutter, so the data clock ticks at `tickMs` (10/s) and the blocks'
     width transition covers the gap. The two are driven from one `now`, so the
     widths and the scroll never disagree.
     
     When the caller supplies `now`, they own both clocks. */
  const layerRef = useRef<HTMLDivElement>(null);
  const axisRef = useRef<HTMLDivElement>(null);
  /* scale/origin/viewport/has-to-slide, read by the scroll loop each frame */
  const scrollInfo = useRef({ pxPerMs: 0, origin: 0, width: 0, live: false });

  const [tick, setTick] = useState(() => (startedAt ? Date.now() - startedAt : 0));

  /* Is anything actually running? A finished run (every block has an end) has
     nothing to animate: no width grows, no total climbs. Ticking anyway meant a
     static graph re-rendered 10×/s forever — measured 87 DOM mutations in two
     seconds of a view where nothing on screen changed. */
  const anyRunning = useMemo(() => {
    const rec = (n: FlameNode): boolean =>
      statusOf(n) === "running" || (n.children ?? []).some(rec);
    return rec(root);
  }, [root]);

  useEffect(() => {
    if (nowProp != null || !anyRunning) return;
    const read = () => (startedAt ? Date.now() - startedAt : performance.now());
    const id = window.setInterval(() => setTick(read()), Math.max(16, tickMs));
    return () => window.clearInterval(id);
  }, [nowProp, startedAt, tickMs, anyRunning]);
  const now = nowProp ?? tick;

  /* the scroll loop lives next to `scrolling` (below), because that flag is what
     starts and stops it. Declared there so the effect can depend on it. */

  /* ---------- measure the container ---------- */
  const rootRef = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(0);
  const [narrow, setNarrow] = useState(false);
  useLayoutEffect(() => {
    const el = rootRef.current;
    if (!el) return;
    const read = () => {
      const w = el.getBoundingClientRect().width;
      setWidth(w);
      setNarrow(w < NARROW_AT);
    };
    read();
    const ro = new ResizeObserver(read);
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  /* ---------- index the tree ---------- */
  /* The tree's STRUCTURE is walked once per data change, not once per frame:
     `walk` uses the fixture's declared ends, so its result is stable while the
     clock ticks. The live growth of a running block is derived at render time
     from `now` (see liveOf), which keeps the rAF loop from re-walking 45 nodes
     60 times a second. */
  const spans = useMemo(() => walk(root), [root]);
  const byId = useMemo(() => {
    const m = new Map<string, Span>();
    spans.forEach((s) => m.set(s.node.id, s));
    return m;
  }, [spans]);

  /* The clock-dependent view of every span, recomputed each tick but only as a
     small map lookup — the tree walk itself stays cached above.
     
     Built BOTTOM-UP: a child's live totals are summed into its parent, so the
     numbers always reconcile. (Deriving a parent from its static aggregate while
     its children had grown made the root report less than its own children.) */
  const live = useMemo(() => {
    const m = new Map<string, { end: number; tokens: number; cost: number }>();
    const rec = (s: Span): { end: number; tokens: number; cost: number } => {
      let ct = 0;
      let cc = 0;
      for (const c of s.node.children ?? []) {
        const cs = byId.get(c.id);
        if (!cs) continue;
        const cl = rec(cs);
        ct += cl.tokens;
        cc += cl.cost;
      }
      const out = liveOf(s, now, ct, cc);
      m.set(s.node.id, out);
      return out;
    };
    const rootSpan = byId.get(root.id);
    if (rootSpan) rec(rootSpan);
    return m;
  }, [byId, root, now]);
  const liveOfId = (id: string) => live.get(id);
  const parentOf = useMemo(() => {
    const m = new Map<string, string | null>();
    const rec = (n: FlameNode, p: string | null) => {
      m.set(n.id, p);
      n.children?.forEach((c) => rec(c, n.id));
    };
    rec(root, null);
    return m;
  }, [root]);

  const maxDepth = spans.reduce((d, s) => Math.max(d, s.depth), 0);

  /* ---------- zoom ---------- */
  const zoomed = zoomId ? byId.get(zoomId) : undefined;
  const viewRoot = zoomed ?? byId.get(root.id) ?? spans[0];

  /* the path from the run to the zoomed block, for the breadcrumb */
  const crumbs = useMemo(() => {
    const out: Span[] = [];
    let id: string | null = zoomId;
    while (id) {
      const s = byId.get(id);
      if (!s) break;
      out.unshift(s);
      id = parentOf.get(id) ?? null;
    }
    return out;
  }, [zoomId, byId, parentOf]);

  /* ---------- domain + layout ---------- */
  /* A live run gets a fixed SCALE, not a fit-to-width. Fitting meant that every
     second the run grew, every block shrank — a 2-minute run squeezed 90
     seconds of work into the same 800px as a 20-second one, so a block's width
     stopped meaning its duration. With a fixed window the scale is constant and
     the view slides: new work appears at the right edge while old work scrolls
     out of the left, which is how a flame graph is meant to be read live.

     A finished run (or a zoom into a finished subtree) still fits its whole
     span — there is nothing to scroll toward, and fitting shows all of it. */
  const domain = useMemo(() => {
    if (!viewRoot) return { start: 0, end: 1, span: 1, live: false };
    const start = viewRoot.node.start;
    const rootLive = live.get(viewRoot.node.id);
    const full = Math.max(rootLive?.end ?? viewRoot.end, start + 1);
    const span = full - start;

    /* is anything in this view still running? then the right edge is "now" */
    const running = spans.some(
      (s) =>
        statusOf(s.node) === "running" &&
        s.node.start >= start &&
        s.node.start < full,
    );
    const win = Math.max(1_000, windowMs);
    /* Only scroll once the run is longer than the window: a short run should
       fill the width rather than sit in a sliver of it. */
    if (!running || span <= win) {
      return { start, end: full, span, live: false };
    }
    const end = Math.max(now, start + win);
    return { start: end - win, end, span: win, live: true };
  }, [viewRoot, spans, live, windowMs, now]);

  const chartW = Math.max(0, width - 24); /* 12px padding each side */

  /* Which spans belong to the zoomed block, and at which ROW they sit.
     Descendants only — an ancestor of the zoom target is shown as context
     (dimmed) in the reference, and that is what makes "zoom into Coder" still
     read as part of the whole run. Rows are renumbered from the top of the
     view: the zoomed block is row 0, so zooming does not leave a hole where
     its ancestors used to be. */
  const visible = useMemo(() => {
    if (!viewRoot) return [] as { span: Span; row: number; ctx: boolean }[];
    /* the context ancestors, outermost first */
    const ctx: Span[] = [];
    let p = parentOf.get(viewRoot.node.id) ?? null;
    while (p) {
      const s = byId.get(p);
      if (s) ctx.unshift(s);
      p = parentOf.get(p) ?? null;
    }

    const out: { span: Span; row: number; ctx: boolean }[] = ctx.map((s, i) => ({
      span: s,
      row: i,
      ctx: true,
    }));
    const base = ctx.length - viewRoot.depth; /* makes viewRoot land on `ctx.length` */
    const rec = (s: Span) => {
      out.push({ span: s, row: s.depth + base, ctx: false });
      s.node.children?.forEach((c) => {
        const cs = byId.get(c.id);
        if (cs) rec(cs);
      });
    };
    rec(viewRoot);
    return out;
  }, [viewRoot, byId, parentOf]);

  /* layout: time positions by timestamp, tokens/cost pack left to right */
  const boxes = useMemo(() => {
    const out = new Map<string, { x: number; w: number }>();
    if (!viewRoot || chartW <= 0) return out;

    if (metric === "time") {
      /* Positions are ABSOLUTE run time, not window-relative. A block's width is
         its true duration and never changes as the window slides; the window is
         moved by translating the whole layer (see --afg-scroll). Clipping blocks
         to the window in layout — which is what the old version did — resized
         every partially-visible block on every tick, which is exactly the jitter
         this rewrite removes. The viewport clips them visually instead. */
      const k = chartW / domain.span;
      const origin = viewRoot.node.start;
      visible.forEach(({ span: s }) => {
        const dur = Math.max(0, (live.get(s.node.id)?.end ?? s.end) - s.node.start);
        out.set(s.node.id, {
          x: (s.node.start - origin) * k,
          w: dur * k,
        });
      });
      return out;
    }

    /* packed: an agent is as wide as its children, a leaf as wide as its value */
    const valueOf = (s: Span) => {
      const l = live.get(s.node.id);
      return metric === "tokens" ? (l?.tokens ?? s.totalTokens) : (l?.cost ?? s.totalCost);
    };

    /* Does anything in this view carry a number at all? If nothing does, the
       packing has no ratios to work with and the tree would collapse to a row
       of zero-width blocks — that is the one case where an even split is the
       honest fallback. When the view DOES have values, a zero-value child is
       genuinely zero and must stay zero-width. */
    const hasValues = valueOf(viewRoot) > 0;

    /* The context ancestors are not part of the packing (they are not
       descendants of the zoom target), so they have to be given a box here or
       they vanish — which left the first row of a zoomed tokens/cost view
       blank, since their rows were still reserved. */
    visible.forEach(({ span: s, ctx }) => {
      if (ctx) out.set(s.node.id, { x: 0, w: chartW });
    });

    const place = (s: Span, x: number, w: number) => {
      out.set(s.node.id, { x, w });
      const kids = (s.node.children ?? [])
        .map((c) => byId.get(c.id))
        .filter((c): c is Span => !!c);
      if (!kids.length) return;
      const sum = kids.reduce((a, c) => a + valueOf(c), 0);
      if (sum <= 0 && !hasValues) {
        /* the whole view is numberless: split evenly so the structure still
           reads instead of collapsing to a row of zero-width blocks */
        const each = (w - PACK_GAP * (kids.length - 1)) / kids.length;
        let cur = x;
        kids.forEach((c) => {
          place(c, cur, Math.max(0, each));
          cur += Math.max(0, each) + PACK_GAP;
        });
        return;
      }
      /* this node has values but its children do not (an agent whose own
         tokens are the whole story): give the parent the full width and let the
         numberless children sit at zero, which is the truth */
      if (sum <= 0) {
        kids.forEach((c) => place(c, x, 0));
        return;
      }
      const avail = Math.max(0, w - PACK_GAP * (kids.length - 1));
      let cur = x;
      kids.forEach((c) => {
        const cw = (valueOf(c) / sum) * avail;
        place(c, cur, cw);
        cur += cw + PACK_GAP;
      });
    };
    place(viewRoot, 0, chartW);
    return out;
  }, [visible, viewRoot, metric, domain, chartW, byId, live]);

  /* ---------- axis ---------- */
  /* Ticks are anchored to absolute run time, so when the window slides the
     labels slide with it instead of being renumbered from zero every frame. */
  const ticks = useMemo(() => {
    if (!viewRoot || chartW <= 0) return [] as { at: number; label: string }[];
    const perTick = narrow ? 130 : 180;
    const target = Math.max(2, Math.round(chartW / perTick));

    if (metric === "time") {
      const step = niceStep(Math.max(domain.span, 1), target);
      /* first tick at or before the window's left edge, then every `step` */
      const first = Math.floor(domain.start / step) * step;
      const out: { at: number; label: string }[] = [];
      for (let v = first; v <= domain.end + 1e-6 && out.length < 12; v += step) {
        if (v < domain.start - 1e-6) continue;
        out.push({ at: v, label: fmtTick(v, locale) });
      }
      return out;
    }

    const l = live.get(viewRoot.node.id);
    const span = metric === "tokens" ? (l?.tokens ?? 0) : (l?.cost ?? 0);
    const step = niceStep(Math.max(span, 1), target);
    const fmt = (v: number) => (metric === "tokens" ? fmtTokens(v) : cost(v));
    const out: { at: number; label: string }[] = [];
    for (let v = 0; v * step <= span + 1e-6 && out.length < 12; v++) {
      out.push({ at: v * step, label: fmt(v * step) });
    }
    return out;
  }, [viewRoot, live, domain.start, domain.end, domain.span, metric, chartW, narrow, cost, locale]);

  /* Absolute x of a run time, in layer coordinates (before the scroll shift). */
  const timeX = (at: number) => {
    if (!viewRoot || chartW <= 0) return 0;
    const k = chartW / domain.span;
    return (at - viewRoot.node.start) * k;
  };

  const tickX = (at: number) => {
    if (!viewRoot || chartW <= 0) return 0;
    if (metric === "time") return timeX(at);
    const l = live.get(viewRoot.node.id);
    const total = metric === "tokens" ? (l?.tokens ?? 0) : (l?.cost ?? 0);
    return total > 0 ? (at / total) * chartW : 0;
  };

  /* ---------- the scroll offset ---------- */
  /* Everything in the chart is laid out in absolute run time; the window is a
     viewport over it. For a live run the offset is what slides, and it is
     applied as one CSS variable on the layer rather than to every block — one
     compositor-friendly transform instead of N transform changes per frame.
     For a fitted view (short or finished run) there is nothing to slide.

     This applies to TIME ONLY. Tokens and cost are packed from the left edge, so
     a time-derived offset would push the whole packed tree off-screen — which is
     exactly what happened: switching to Tokens slid every block to x = -251. */
  const scrolling = domain.live && metric === "time";
  const scrollX = scrolling ? timeX(domain.start) : 0;

  /* hand the rAF loop its inputs: scale, origin, viewport width, and whether to
     slide at all. Kept in a ref so the loop never restarts on a re-render. */
  scrollInfo.current = {
    pxPerMs: chartW > 0 && domain.span > 0 ? chartW / domain.span : 0,
    origin: viewRoot?.node.start ?? 0,
    width: chartW,
    live: scrolling,
  };
  const scrollVar = `${-scrollX}px`;

  /* The scroll loop, gated on `scrolling`: it runs only while the window is
     actually sliding, and clears the offset with a width transition when it
     stops. An always-on rAF burned 60fps of main-thread time on a view that had
     nothing to slide. */
  useEffect(() => {
    if (nowProp != null || !scrolling) return;
    /* captured now: by cleanup time `layerRef.current` may already point at a
       different node (or null), and the offset would then be cleared on the
       wrong element */
    const layer = layerRef.current;
    const axis = axisRef.current;
    let raf = 0;
    let last = "";
    const step = () => {
      const { pxPerMs, origin, width } = scrollInfo.current;
      if (!scrolling || pxPerMs <= 0) return;
      const t = startedAt ? Date.now() - startedAt : performance.now();
      const x = (t - origin) * pxPerMs - width;
      const v = `${-Math.max(0, x)}px`;
      if (v !== last) {
        last = v;
        layer?.style.setProperty("--afg-scroll", v);
        axis?.style.setProperty("--afg-scroll", v);
      }
      raf = requestAnimationFrame(step);
    };
    raf = requestAnimationFrame(step);
    return () => {
      if (raf) cancelAnimationFrame(raf);
      /* leaving a sliding view must clear the offset, or the last transform
         stays on the layer and pushes the packed Tokens/Cost layout off the
         left edge (that is exactly what happened: every block slid to x=-251) */
      layer?.style.setProperty("--afg-scroll", "0px");
      axis?.style.setProperty("--afg-scroll", "0px");
    };
  }, [nowProp, startedAt, scrolling]);

  /* ---------- the now line (time mode only: it is a wall clock) ---------- */
  const nowX = metric === "time" && viewRoot && chartW > 0 ? timeX(Math.min(now, domain.end)) : null;

  /* ---------- search ---------- */
  const needle = query.trim().toLowerCase();
  const matches = useMemo(() => {
    if (!needle) return null;
    const hit = new Set<string>();
    visible.forEach(({ span: s }) => {
      const n = s.node;
      const hay = [n.name, n.model, n.tool, n.detail].filter(Boolean).join(" ").toLowerCase();
      if (hay.includes(needle)) hit.add(n.id);
    });
    return hit;
  }, [needle, visible]);

  /* "17% of time" is the share of the visible window the matches occupy — the
     union, not the sum, so nested hits are not counted twice */
  const matchShare = useMemo(() => {
    if (!matches || !matches.size || !viewRoot) return 0;
    const ranges = visible
      .map((v) => v.span)
      .filter((s) => matches.has(s.node.id))
      .map((s) => [Math.max(s.node.start, domain.start), Math.min(live.get(s.node.id)?.end ?? s.end, domain.end)] as const)
      .filter(([a, b]) => b > a)
      .sort((a, b) => a[0] - b[0]);
    let covered = 0;
    let cs = -1;
    let ce = -1;
    for (const [a, b] of ranges) {
      if (cs < 0) {
        cs = a;
        ce = b;
      } else if (a <= ce) ce = Math.max(ce, b);
      else {
        covered += ce - cs;
        cs = a;
        ce = b;
      }
    }
    if (cs >= 0) covered += ce - cs;
    return Math.round((covered / domain.span) * 100);
  }, [matches, visible, domain.span, domain.start, domain.end, live, viewRoot]);

  /* ---------- the card ---------- */
  const [card, setCard] = useState<{ id: string; x: number; y: number; above: boolean } | null>(null);
  const hoverTimer = useRef<number | null>(null);

  const showCard = (id: string, el: HTMLElement) => {
    if (hoverTimer.current) window.clearTimeout(hoverTimer.current);
    const host = rootRef.current;
    if (!host) return;
    const hr = host.getBoundingClientRect();
    const r = el.getBoundingClientRect();
    const w = 280;
    const x = Math.min(Math.max(r.left - hr.left, 8), Math.max(8, hr.width - w - 8));
    /* the card is ~150px tall; flip above when there is no room below */
    const below = hr.height - (r.bottom - hr.top);
    const above = below < 170;
    const y = above ? r.top - hr.top : r.bottom - hr.top + 6;
    setCard({ id, x, y, above });
  };

  const hideCardSoon = () => {
    if (hoverTimer.current) window.clearTimeout(hoverTimer.current);
    hoverTimer.current = window.setTimeout(() => setCard(null), 120);
  };

  const cardSpan = card ? byId.get(card.id) : undefined;

  /* ---------- keyboard ---------- */
  const [focusId, setFocusId] = useState<string | null>(null);
  const blockRefs = useRef(new Map<string, HTMLDivElement>());
  const registerBlock = useCallback((id: string, el: HTMLDivElement | null) => {
    if (el) blockRefs.current.set(id, el);
    else blockRefs.current.delete(id);
  }, []);

  const kidsOf = (id: string): string[] =>
    (byId.get(id)?.node.children ?? []).map((c) => c.id).filter((c) => byId.has(c));

  const onKeyDown = (e: React.KeyboardEvent) => {
    /* Escape has to work even when focus is NOT on a block — after a zoom the
       block that was clicked may have scrolled out, and the user expects Esc to
       step back regardless. It is handled before the active-block lookup for
       exactly that reason. */
    if ((e.key === "Escape" || e.key === "Backspace") && zoomId) {
      const fromDomEsc = (e.target as HTMLElement | null)?.closest?.("[data-afg-id]")?.getAttribute("data-afg-id");
      const here = fromDomEsc ?? focusId;
      /* Backspace only steps out of a zoom when a block has focus; Escape does
         it from anywhere in the card. */
      if (e.key === "Escape" || here) {
        e.preventDefault();
        const up = parentOf.get(zoomId) ?? null;
        setZoom(up);
        setFocusId(up);
        return;
      }
    }

    /* The active block is whatever actually holds focus. Deriving it from
       `focusId` alone broke when focus arrived without React's onFocus having
       run (a programmatic .focus(), a click on a block), leaving `active` on
       the view root and making ArrowRight a no-op at the top level. */
    const fromDom = (e.target as HTMLElement | null)?.closest?.("[data-afg-id]")?.getAttribute("data-afg-id");
    const active = fromDom ?? focusId ?? viewRoot?.node.id ?? null;
    if (!active) return;
    const move = (id: string | undefined | null) => {
      if (!id) return;
      setFocusId(id);
      blockRefs.current.get(id)?.focus();
    };
    const parent = parentOf.get(active) ?? null;

    switch (e.key) {
      case "ArrowRight":
      case "ArrowLeft": {
        e.preventDefault();
        if (!parent && e.key === "ArrowRight") {
          /* the run has no siblings: right goes into its first child, which is
             where the eye would go next */
          move(kidsOf(active)[0]);
          break;
        }
        const sibs = parent ? kidsOf(parent) : [active];
        const i = sibs.indexOf(active);
        const next = e.key === "ArrowRight" ? sibs[i + 1] : sibs[i - 1];
        if (next) move(next);
        break;
      }
      case "ArrowDown":
        e.preventDefault();
        move(kidsOf(active)[0]);
        break;
      case "ArrowUp":
        e.preventDefault();
        move(parent);
        break;
      case "Home":
        e.preventDefault();
        move(viewRoot?.node.id);
        break;
      case "Enter":
      case " ": {
        e.preventDefault();
        if (active === zoomId) {
          /* already the zoom root: Enter steps back out */
          const up = parentOf.get(active) ?? null;
          setZoom(up);
          setFocusId(up);
        } else if (active !== viewRoot?.node.id && kidsOf(active).length) {
          /* zooming into the current view root would be a no-op that only adds
             a breadcrumb, so the top level is not a zoom target */
          setZoom(active);
        } else if (active === viewRoot?.node.id && kidsOf(active).length && !zoomId) {
          /* the run itself: Enter dives into its first child, which is the only
             move that actually changes the view */
          const first = kidsOf(active)[0];
          if (first) {
            setZoom(first);
            setFocusId(first);
          }
        }
        break;
      }
      case "Escape":
      case "Backspace":
        /* handled before the active-block lookup, so it works from anywhere */
        break;
      case "r":
      case "R": {
        const s = byId.get(active);
        if (s?.node.status === "failed" && onRetry) {
          e.preventDefault();
          onRetry(s.node);
        }
        break;
      }
      default:
        break;
    }
  };

  /* ---------- moving state: animate re-layout only when the layout changes ---------- */
  const [moving, setMoving] = useState(false);
  useEffect(() => {
    setMoving(true);
    const t = window.setTimeout(() => setMoving(false), 520);
    return () => window.clearTimeout(t);
  }, [metric, zoomId, chartW]);

  const rootStatus = statusOf(root);
  const totalDur = Math.max(root.end ?? now, root.start) - root.start;
  /* the header totals come from the same walk as the blocks, so a running
     agent's growing tokens/cost show up here too — reading the raw fixture
     instead left the header frozen while the graph moved */
  const rootSpan = byId.get(root.id);
  const rootLive = rootSpan ? live.get(rootSpan.node.id) : undefined;

  const viewH = ROWS * ROW_H;

  return (
    <div
      ref={rootRef}
      className={`afg ${className}`}
      data-narrow={narrow ? "" : undefined}
      data-ready={width > 0 ? "" : undefined}
      data-moving={moving ? "" : undefined}
      data-live={scrolling ? "" : undefined}
      style={{
        ["--afg-tick" as string]: `${tickMs}ms`,
        /* seeded here for the fitted case; the rAF loop owns it while sliding */
        ["--afg-scroll" as string]: scrollVar,
      }}
      data-locale={locale}
      onKeyDown={onKeyDown}
    >
      {/* ---------- header ---------- */}
      <div className="afg__top">
        <div className="afg__heading">
          <span className="afg__title-line">
            {title && <span className="afg__title" dir="auto">{title}</span>}
            <span className="afg__badge" data-status={rootStatus}>
              {rootStatus === "running" && <span className="afg__pulse" aria-hidden="true" />}
              {rootStatus === "running" ? copy.live : rootStatus === "failed" ? copy.failed : copy.done}
            </span>
          </span>
          <span className="afg__total" data-live={rootStatus === "running" ? "" : undefined}>
            {fmtDur(totalDur, locale)} · {fmtTokens(rootLive?.tokens ?? 0)} tokens · {cost(rootLive?.cost ?? 0)}
          </span>
        </div>

        <div className="afg__switch" role="radiogroup" aria-label={copy.time} style={{ ["--afg-i" as string]: metric === "time" ? 0 : metric === "tokens" ? 1 : 2 }}>
          <span className="afg__thumb" aria-hidden="true" />
          {(["time", "tokens", "cost"] as FlameMetric[]).map((m) => (
            <button
              key={m}
              type="button"
              role="radio"
              aria-checked={metric === m}
              tabIndex={metric === m ? 0 : -1}
              className="afg__opt"
              onClick={() => setMetric(m)}
            >
              {m === "time" ? copy.time : m === "tokens" ? copy.tokens : copy.cost}
            </button>
          ))}
        </div>

        <span className="afg__rule" aria-hidden="true" />

        <nav className="afg__crumbs" aria-label={copy.run}>
          <span className="afg__crumb-item" data-first="">
            <button
              type="button"
              className="afg__crumb"
              aria-current={!zoomId ? "location" : undefined}
              onClick={() => setZoom(null)}
            >
              <span className="afg__crumb-icon" aria-hidden="true">{PLAY}</span>
              <span className="afg__crumb-text">{rootLabel ?? copy.run}</span>
            </button>
          </span>
          {crumbs.map((c) => (
            <span className="afg__crumb-item" key={c.node.id}>
              <span className="afg__sep" aria-hidden="true">{CHEV}</span>
              <button
                type="button"
                className="afg__crumb"
                aria-current={c.node.id === zoomId ? "location" : undefined}
                onClick={() => setZoom(c.node.id)}
              >
                <span className="afg__crumb-icon" aria-hidden="true">
                  {c.node.kind === "agent" ? <PixelMark id={c.node.id} /> : c.node.kind === "llm" ? <ModelMark node={c.node} /> : <span className="afg__swatch" />}
                </span>
                <span className="afg__crumb-text">{c.node.name}</span>
              </button>
            </span>
          ))}
          {!zoomId && <span className="afg__hint">{copy.zoomHint}</span>}
        </nav>

        <div className="afg__tools">
          <span className="afg__count" role="status">
            {matches ? copy.matches(matches.size, matchShare) : ""}
          </span>
          <label className="afg__search">
            {MAG}
            <input
              type="search"
              placeholder={copy.search}
              aria-label={copy.search}
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              onKeyDown={(e) => {
                /* the search owns its own Escape (clear), so the graph's
                   zoom-out never fires while typing */
                if (e.key === "Escape" && query) {
                  e.stopPropagation();
                  setQuery("");
                }
              }}
            />
            {query && (
              <button type="button" className="afg__clear" aria-label={copy.clear} onClick={() => setQuery("")}>
                {XMARK}
              </button>
            )}
          </label>
        </div>
      </div>

      {/* ---------- chart ---------- */}
      <div className="afg__chart" style={{ ["--afg-rows" as string]: ROWS }}>
        <div className="afg__grid" aria-hidden="true">
          {/* the axis shares the blocks' coordinate space, so it gets the same
              translate — otherwise ticks slide at a different rate than blocks */}
          <div
            ref={axisRef}
            className="afg__axis"
            style={{ transform: "translate3d(var(--afg-scroll, 0px), 0, 0)" }}
          >
            {ticks.map((t, i) => (
              <span
                key={`${t.label}-${i}`}
                className="afg__tick"
                data-zero={i === 0 ? "" : undefined}
                /* the last tick's text would run past the card edge: it flips to
                   the left of its line (see .afg__tick[data-last]) */
                data-last={i === ticks.length - 1 && i > 0 ? "" : undefined}
                style={{ transform: `translateX(${tickX(t.at)}px)` }}
              >
                <span>{t.label}</span>
              </span>
            ))}
            {nowX != null && (
              <span className="afg__now" style={{ transform: `translateX(${nowX}px)` }} />
            )}
          </div>
        </div>

        <div className="afg__view">
          {/* The sliding window is a translation of this layer, not a per-block
              reposition: one transform per frame instead of ~45. The axis lives
              in its own layer above and is translated by the same amount, so the
              ticks and the blocks cannot drift apart. */}
          <div
            ref={layerRef}
            className="afg__layer"
            role="tree"
            aria-label={`${title ?? copy.run} · ${crumbs.map((c) => c.node.name).join(" / ") || copy.run}`}
            style={{
              height: Math.max(viewH, (maxDepth + 1) * ROW_H),
              transform: "translate3d(var(--afg-scroll, 0px), 0, 0)",
            }}
            onMouseLeave={hideCardSoon}
          >
            {visible.map(({ span: s, row, ctx }) => {
              const box = boxes.get(s.node.id);
              if (!box || box.w <= 0) return null;
              const kind = s.node.kind;
              const status = statusOf(s.node);
              const w = box.w;
              const isCtx = ctx;
              const dim = matches ? !matches.has(s.node.id) : false;
              const matched = matches ? matches.has(s.node.id) : false;
              const l = live.get(s.node.id);
              const dur = (l?.end ?? s.end) - s.node.start;
              const tok = l?.tokens ?? s.totalTokens;
              const cst = l?.cost ?? s.totalCost;
              const value =
                metric === "time" ? fmtDur(dur, locale) : metric === "tokens" ? fmtTokens(tok) : cost(cst);
              const showLabel = w >= LABEL_MIN;
              const showValue = w >= VALUE_MIN;
              const tabbable = (focusId ?? viewRoot?.node.id) === s.node.id;

              return (
                <div
                  key={s.node.id}
                  ref={(el) => registerBlock(s.node.id, el)}
                  className="afg__block"
                  role="treeitem"
                  aria-level={s.depth + 1}
                  aria-selected={s.node.id === zoomId}
                  aria-label={`${s.node.name}, ${kind === "agent" ? copy.agent : kind === "llm" ? copy.llm : copy.tool}, ${
                    status === "running" ? copy.running : status === "failed" ? copy.failed : copy.done
                  }, ${value}${s.node.kind === "agent" ? `, ${fmtTokens(tok)} tokens, ${cost(cst)}` : ""}`}
                  tabIndex={tabbable ? 0 : -1}
                  data-kind={kind}
                  data-status={status}
                  data-afg-id={s.node.id}
                  data-label={showLabel ? "" : undefined}
                  data-value={showValue ? "" : undefined}
                  data-ctx={isCtx ? "" : undefined}
                  data-dim={dim ? "" : undefined}
                  data-match={matched ? "" : undefined}
                  style={{
                    transform: `translate(${box.x}px, ${row * ROW_H + BLOCK_TOP}px)`,
                    width: w,
                    animationDelay: `${Math.min(s.depth * 40, 240)}ms`,
                  }}
                  onClick={() => {
                    if (s.node.children?.length) setZoom(s.node.id);
                    setCard(null);
                  }}
                  onMouseEnter={(e) => showCard(s.node.id, e.currentTarget)}
                  onFocus={(e) => {
                    setFocusId(s.node.id);
                    showCard(s.node.id, e.currentTarget);
                  }}
                  onBlur={hideCardSoon}
                >
                  <span className="afg__in">
                    {kind === "agent" ? (
                      <PixelMark id={s.node.id} busy={status === "running"} />
                    ) : kind === "llm" ? (
                      <span className="afg__logo"><ModelMark node={s.node} /></span>
                    ) : (
                      <span className="afg__logo">{s.node.icon ?? toolGlyph(s.node.tool ?? s.node.name)}</span>
                    )}
                    <span className="afg__name" dir="auto">{s.node.name}</span>
                    <span className="afg__val">{value}</span>
                  </span>
                </div>
              );
            })}

            {matches && matches.size === 0 && <div className="afg__empty">{copy.noMatch}</div>}
          </div>
        </div>
      </div>

      {/* ---------- the card ---------- */}
      {card && cardSpan && (
        <div
          className="afg__tip"
          data-side={card.above ? "above" : "below"}
          data-actions={cardSpan.node.status === "failed" && onRetry ? "" : undefined}
          style={{ left: card.x, top: card.y }}
          role="tooltip"
          onMouseEnter={() => {
            if (hoverTimer.current) window.clearTimeout(hoverTimer.current);
          }}
          onMouseLeave={hideCardSoon}
        >
          <div className="afg__tip-head">
            <span className="afg__tip-icon" data-kind={cardSpan.node.kind} data-status={statusOf(cardSpan.node)}>
              {cardSpan.node.kind === "agent" ? (
                <PixelMark id={cardSpan.node.id} busy={statusOf(cardSpan.node) === "running"} />
              ) : cardSpan.node.kind === "llm" ? (
                <span className="afg__logo"><ModelMark node={cardSpan.node} /></span>
              ) : (
                <span className="afg__logo">{cardSpan.node.icon ?? toolGlyph(cardSpan.node.tool ?? cardSpan.node.name)}</span>
              )}
            </span>
            <span className="afg__tip-who">
              <span className="afg__tip-name" dir="auto">{cardSpan.node.name}</span>
              <span className="afg__tip-kind" dir="auto">
                {cardSpan.node.kind === "agent"
                  ? `${copy.agent}${cardSpan.node.model ? ` · ${cardSpan.node.model}` : ""}`
                  : cardSpan.node.kind === "llm"
                    ? `${copy.llm}${cardSpan.node.model ? ` · ${cardSpan.node.model}` : ""}`
                    : `${copy.tool}${cardSpan.node.tool ? ` · ${cardSpan.node.tool}` : ""}`}
              </span>
            </span>
            <span className="afg__badge" data-status={statusOf(cardSpan.node)}>
              {statusOf(cardSpan.node) === "running" ? copy.running : statusOf(cardSpan.node) === "failed" ? copy.failed : copy.done}
            </span>
          </div>

          <dl className="afg__tip-stats">
            <div>
              <dt>{copy.total}</dt>
              <dd>{fmtDur((liveOfId(cardSpan.node.id)?.end ?? cardSpan.end) - cardSpan.node.start, locale)}</dd>
            </div>
            <div>
              <dt>{copy.self}</dt>
              <dd>
                {fmtDur(cardSpan.selfTime, locale)}
                <span className="afg__tip-share">
                  {" · "}
                  {Math.round(
                    (cardSpan.selfTime /
                      Math.max(1, (liveOfId(cardSpan.node.id)?.end ?? cardSpan.end) - cardSpan.node.start)) *
                      100,
                  )}
                  %
                </span>
              </dd>
            </div>
            <div>
              <dt>{copy.tokens}</dt>
              <dd>{fmtTokens(liveOfId(cardSpan.node.id)?.tokens ?? cardSpan.totalTokens)}</dd>
            </div>
            <div>
              <dt>{copy.cost}</dt>
              <dd>{cost(liveOfId(cardSpan.node.id)?.cost ?? cardSpan.totalCost)}</dd>
            </div>
          </dl>

          {cardSpan.node.detail && <div className="afg__tip-detail">{cardSpan.node.detail}</div>}
          {cardSpan.node.error && <div className="afg__tip-error">{cardSpan.node.error}</div>}

          {cardSpan.node.status === "failed" && onRetry && (
            <div className="afg__tip-actions">
              <button
                type="button"
                className="afg__retry"
                onClick={() => {
                  onRetry(cardSpan.node);
                  setCard(null);
                }}
              >
                {CHECK_GLYPH}
                {copy.retry}
              </button>
              <span className="afg__tip-hint">
                <kbd>{copy.retryHint}</kbd>
              </span>
            </div>
          )}
        </div>
      )}
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* Helpers                                                            */
/* ------------------------------------------------------------------ */

/** A node is "running" when it says so, or when it has no end yet. */
function statusOf(n: FlameNode): FlameStatus {
  return n.status ?? (typeof n.end === "number" ? "done" : "running");
}

/** The model's maker mark for an LLM call, falling back to a swatch when the
 *  name is not one of the brands the icon set knows. */
function ModelMark({ node }: { node: FlameNode }) {
  const brand = brandOf(node.model ?? node.name);
  if (brand) return <ModelIcon brand={brand} size={12} />;
  return <span className="afg__swatch" aria-hidden="true" />;
}
