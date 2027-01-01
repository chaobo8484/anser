/* ContextMap — what fills an agent's context window, as a treemap.

   The map answers one question at a glance: which part of the window is this
   run eating, and is there room left. So the layout is area-proportional to
   tokens (a squarified treemap, Bruls–Huizing–van Wijk), and it is rendered as
   DOM tiles rather than chart primitives because every label has to truncate
   with an ellipsis, every tile carries two lines of type, and hover wants a
   real element. A chart library would draw the rectangles and then fight us on
   all three.

   Order matters: blocks are laid out in the order given, not sorted by size.
   That is what lets a caller group the window the way the run actually filled
   it (system first, then tools, then files, then the turns), and it is also why
   the free space lands on the far side instead of in the middle. */

import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import type { ReactNode, RefObject } from "react";
import { ModelIcon, brandOf } from "./model-icon";

/* ------------------------------------------------------------------ */
/* Types                                                              */
/* ------------------------------------------------------------------ */

export type ContextKind =
  | "system"
  | "tools"
  | "skills"
  | "memory"
  | "file"
  | "result"
  | "chat"
  | "summary";

/** A tile can also be the room the window has not spent. */
export type ContextTileKind = ContextKind | "free";

/** A line in a tile's hover title — a file that was read, a tool that ran. */
export interface ContextItem {
  label: string;
  icon?: ReactNode;
}

/** Who produced a line of the request. */
export type ContextEntryRole =
  | "system"
  | "user"
  | "agent"
  | "thinking"
  | "tool"
  | "result"
  | "def";

/** One thing that went into the request, in the order it was sent. */
export interface ContextEntry {
  role: ContextEntryRole;
  /** The tool's name for calls, results and definitions — "glob", "shell". */
  tool?: string;
  /** The text as it was sent. Rendered verbatim, in a monospace block. */
  text: string;
  /** What this line cost, when it is known. */
  tokens?: number;
}

/** A collapsible group of entries — one turn of the conversation. */
export interface ContextTurn {
  id: string;
  label: string;
  /** What the whole turn cost, shown on its header. */
  tokens?: number;
  entries: ContextEntry[];
}

export interface ContextBlock {
  id: string;
  /** What the tile says. Truncated with the tile, so put the sharp end first. */
  label: string;
  kind: ContextKind;
  tokens: number;
  /** One extra line for the hover card, e.g. "Read at 0:09". */
  detail?: string;
  icon?: ReactNode;
  /** Hover lists these — the parts that added up to `tokens`. */
  items?: ContextItem[];
  /** What actually went into the request. Clicking the tile opens these; a
      block without them is a swatch you can only point at. */
  turns?: ContextTurn[];
}

export interface ContextCache {
  /** Share served from the prompt cache, 0–1 — shown to two decimals. */
  hit: number;
  cached: number;
  fresh: number;
}

/** One of the windows the tray can switch to. */
export interface ContextAgent {
  id: string;
  /** Shown in the tray menu. */
  name: string;
  /** The window this agent runs with, in tokens — it replaces `limit`. */
  limit: number;
}

/** What the last compaction did, kept so the map can show both sides of it. */
export interface ContextCompaction {
  /** The blocks as they were the moment before the summary landed. */
  before: ContextBlock[];
  /** Ids that were folded into the summary — marked, not hidden, in "before". */
  summarized?: string[];
  /** Ids that were dropped outright. */
  dropped?: string[];
  /** The block that replaced them. */
  summary?: ContextBlock;
  /** When it happened (ms epoch); drives the "2 min ago" line. */
  at?: number;
}

export interface ContextMapProps {
  /** In layout order; the free space is appended automatically. */
  blocks: ContextBlock[];
  /** Size of the window in tokens. */
  limit: number;
  title?: string;
  model?: string;
  /** A short state on the trail, e.g. "Compacting". */
  status?: string;
  /** "Counted" pill: the numbers are final, not an estimate. */
  counted?: boolean;
  cache?: ContextCache;
  /** The last compaction, or null when the window never compacted. Leave it
      undefined to hide the Before | After row entirely (a window with no
      history to compare). */
  compaction?: ContextCompaction | null;
  /** Controlled side of the compaction; omit and the switch keeps its own. */
  view?: "before" | "after";
  onViewChange?: (view: "before" | "after") => void;
  /** Agents to switch between — the tray turns into a menu. */
  agents?: ContextAgent[];
  agent?: string;
  onAgentChange?: (id: string) => void;
  /** Map or list. Controlled if given. */
  mode?: "map" | "list";
  onModeChange?: (mode: "map" | "list") => void;
  locale?: "zh" | "en";
  /** Map height. Narrow containers drop to a shorter area of their own. */
  height?: number;
  className?: string;
}

/* ------------------------------------------------------------------ */
/* Copy                                                               */
/* ------------------------------------------------------------------ */

const COPY = {
  zh: {
    used: "已用上下文",
    free: "剩余空间",
    cache: "提示词缓存",
    hit: "命中",
    counted: "已计数",
    unit: "token",
    health: { ok: "健康", tight: "偏高", full: "紧张" },
    room: { ok: "余量充足", tight: "接近上限", full: "即将压缩" },
    usedPct: (p: number) => `已用 ${p}%`,
    cached: (t: string, n: number) => `${t} 来自缓存 · ${n} 新增`,
    before: "压缩前",
    after: "压缩后",
    notCompacted: "尚未压缩",
    compactedAt: (ago: string) => `压缩于${ago}`,
    summaryTo: (t: string) => `折叠为一段摘要 ${t}`,
    droppedN: (n: number) => `丢弃 ${n} 项`,
    agoNow: "刚刚",
    agoMin: (n: number) => `${n} 分钟前`,
    agoHour: (n: number) => `${n} 小时前`,
    agoDay: (n: number) => `${n} 天前`,
    viewLabel: "视图",
    viewMap: "方块",
    viewList: "列表",
    /* the request dialog */
    requestOf: "即 agent 发给模型的请求，开启脱敏时的内容；不含模型或插件为供应商所做的改动。",
    requestOfFree: "这部分窗口还没被写入任何内容，所以这里没有可显示的请求。",
    keptLast: (n: number) => `仅在内存中保留最近 ${n} 个请求。`,
    roles: {
      system: "系统",
      user: "你",
      agent: "agent",
      thinking: "思考",
      tool: "工具调用",
      result: "结果",
      def: "定义",
    } as Record<ContextEntryRole, string>,
    noEntries: "这一块没有留存请求原文。",
    close: "关闭",
    reply: "回复",
    expand: "展开",
    collapse: "收起",
    kinds: {
      system: "系统提示词",
      tools: "工具",
      skills: "技能",
      memory: "记忆",
      file: "文件",
      result: "工具结果",
      chat: "会话内容",
      summary: "摘要",
    } as Record<ContextKind, string>,
    /* narrow tiles cannot hold "System prompt"; the category alone still says
       something, and the hover title carries the full name */
    kindsShort: {
      system: "系统",
      tools: "工具",
      skills: "技能",
      memory: "记忆",
      file: "文件",
      result: "结果",
      chat: "会话",
      summary: "摘要",
    } as Record<ContextKind, string>,
  },
  en: {
    used: "Context used",
    free: "Free space",
    cache: "Prompt cache",
    hit: "hit",
    counted: "Counted",
    unit: "tokens",
    health: { ok: "Healthy", tight: "Tight", full: "Critical" },
    room: { ok: "Room to spare", tight: "Close to the limit", full: "Compacting soon" },
    usedPct: (p: number) => `${p}% used`,
    cached: (t: string, n: number) => `${t} from cache · ${n} new`,
    before: "Before",
    after: "After",
    notCompacted: "Not compacted yet",
    compactedAt: (ago: string) => `Compacted ${ago}`,
    summaryTo: (t: string) => `folded into a summary of ${t}`,
    droppedN: (n: number) => `${n} dropped`,
    agoNow: "just now",
    agoMin: (n: number) => `${n} min ago`,
    agoHour: (n: number) => `${n} h ago`,
    agoDay: (n: number) => `${n} d ago`,
    viewLabel: "View",
    viewMap: "Map",
    viewList: "List",
    /* the request dialog */
    requestOf: "The request the agent sent to the model, as it was after redaction; it does not include what the model or a plugin changed for the provider.",
    requestOfFree: "Nothing has been written into this part of the window yet, so there is no request to show.",
    keptLast: (n: number) => `Only the last ${n} requests are kept in memory.`,
    roles: {
      system: "System",
      user: "You",
      agent: "agent",
      thinking: "Thinking",
      tool: "Tool call",
      result: "Result",
      def: "Definition",
    } as Record<ContextEntryRole, string>,
    noEntries: "No request text was kept for this block.",
    close: "Close",
    reply: "Reply",
    expand: "Expand",
    collapse: "Collapse",
    kinds: {
      system: "System prompt",
      tools: "Tools",
      skills: "Skills",
      memory: "Memory",
      file: "Files",
      result: "Tool results",
      chat: "Conversation",
      summary: "Summary",
    } as Record<ContextKind, string>,
    kindsShort: {
      system: "System",
      tools: "Tools",
      skills: "Skills",
      memory: "Memory",
      file: "Files",
      result: "Results",
      chat: "Turns",
      summary: "Summary",
    } as Record<ContextKind, string>,
  },
};

/* ------------------------------------------------------------------ */
/* Numbers                                                            */
/* ------------------------------------------------------------------ */

/* "169K", "30.9K", "4.1K", "235", "1M" — one decimal only where the extra
   digit is information. Rounding 169.4K to "169K" keeps the header stable as
   the window fills; a bar chart of context does not need ten-token precision. */
export function fmtTokens(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return "0";
  if (n >= 1_000_000) {
    const v = n / 1_000_000;
    return `${v >= 10 ? Math.round(v) : +v.toFixed(1)}M`;
  }
  if (n >= 1000) {
    const v = n / 1000;
    return `${v >= 100 ? Math.round(v) : +v.toFixed(1)}K`;
  }
  return `${Math.round(n)}`;
}

/* In the list the bar is relative to the largest block, not to the whole
   window: at 17% used every row is a sliver against a 1M window and the bars
   stop being comparable to each other. The number beside it is still the true
   count, so nothing is being rescaled behind the reader's back. */
function listBarWidth(tokens: number, blocks: ContextBlock[]): string {
  const max = blocks.reduce((m, b) => Math.max(m, b.tokens), 0);
  if (max <= 0) return "0%";
  return `${Math.max(1.5, (tokens / max) * 100)}%`;
}

/* "just now" / "2 min ago" — the compaction line only needs a rough age, and a
   live one would mean a timer for a string nobody reads twice. */
function agoText(at: number | undefined, copy: (typeof COPY)["zh"], now = Date.now()): string {
  if (!at) return copy.agoNow;
  const s = Math.max(0, Math.round((now - at) / 1000));
  if (s < 45) return copy.agoNow;
  if (s < 3600) return copy.agoMin(Math.max(1, Math.round(s / 60)));
  if (s < 86400) return copy.agoHour(Math.round(s / 3600));
  return copy.agoDay(Math.round(s / 86400));
}

/* ------------------------------------------------------------------ */
/* Squarified treemap                                                 */
/* ------------------------------------------------------------------ */

interface Box {
  x: number;
  y: number;
  w: number;
  h: number;
}

/* Bruls, Huizing & van Wijk. Areas are proportional to tokens; each row is
   grown while it improves the worst aspect ratio in it, then laid along the
   short side of what is left. Roughly forty lines, and it is the whole reason
   a map like this does not need a charting dependency. */
function squarify(values: number[], box: Box): Box[] {
  const total = values.reduce((a, b) => a + b, 0);
  if (total <= 0 || box.w <= 0 || box.h <= 0) return [];
  const scale = (box.w * box.h) / total;
  const areas = values.map((v) => Math.max(v * scale, 0.0001));

  const out: Box[] = [];
  let { x, y, w, h } = box;
  let row: number[] = [];
  let i = 0;

  const worst = (row: number[], side: number) => {
    const sum = row.reduce((a, b) => a + b, 0);
    if (sum <= 0) return Infinity;
    const max = Math.max(...row);
    const min = Math.min(...row);
    return Math.max((side * side * max) / (sum * sum), (sum * sum) / (side * side * min));
  };

  const flush = () => {
    const sum = row.reduce((a, b) => a + b, 0);
    /* the row runs along the shorter side; its thickness is area ÷ that side */
    const vertical = h <= w;
    const thickness = sum / (vertical ? h : w);
    let cursor = vertical ? y : x;
    for (const area of row) {
      const len = area / thickness;
      if (vertical) out.push({ x, y: cursor, w: thickness, h: len });
      else out.push({ x: cursor, y, w: len, h: thickness });
      cursor += len;
    }
    if (vertical) {
      x += thickness;
      w -= thickness;
    } else {
      y += thickness;
      h -= thickness;
    }
    row = [];
  };

  while (i < areas.length) {
    const side = Math.min(w, h);
    if (row.length === 0) {
      row.push(areas[i++]);
      continue;
    }
    if (worst([...row, areas[i]], side) <= worst(row, side)) row.push(areas[i++]);
    else flush();
  }
  if (row.length) flush();
  return out;
}

const GAP = 5;

interface Placed {
  key: string;
  label: string;
  kind: ContextTileKind;
  /** true when this tile is the whole of its kind (a category of one) */
  solo: boolean;
  /** what the last compaction did to this block, in the before view */
  mark?: "summarized" | "dropped";
  tokens: number;
  detail?: string;
  icon?: ReactNode;
  items?: ContextItem[];
  box: Box;
}

/* ------------------------------------------------------------------ */
/* Request dialog                                                     */
/* ------------------------------------------------------------------ */

/* The map says how much of the window something eats; this says what it
   actually is. A tile is a 40px rectangle — too small for a prompt, a chain of
   thought, or a shell transcript — so the request lives in a dialog instead of
   in the tile, and the tile becomes the door to it.

   It is one instance for the whole map, portalled to the body: the tiles are
   absolutely positioned inside an `overflow: hidden` box, so anything drawn
   next to a tile would be clipped by it. `role="dialog"` + `aria-modal`, a
   focus move on open, Esc to close, and a click on the scrim. The scroll
   position resets per block, so opening a different tile starts at its top. */
function RequestDialog({
  block,
  free,
  freeTokens,
  locale,
  onClose,
}: {
  /** null = the free space, which has nothing to show */
  block: ContextBlock | null;
  free: boolean;
  freeTokens: number;
  locale: "zh" | "en";
  onClose: () => void;
}) {
  const copy = COPY[locale];
  const bodyRef = useRef<HTMLDivElement>(null);
  const [openTurns, setOpenTurns] = useState<Record<string, boolean>>({});
  const turns = block?.turns ?? [];

  /* The first turn is open by default; a short block is never all collapsed.
     Opening a long block should not show thirty headers and no content. */
  useEffect(() => {
    const first = turns[0]?.id;
    setOpenTurns(first ? { [first]: true } : {});
    bodyRef.current?.scrollTo({ top: 0 });
  }, [block?.id]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.preventDefault();
        onClose();
      }
    };
    document.addEventListener("keydown", onKey);
    /* the page behind should not scroll under the dialog */
    const prev = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    return () => {
      document.removeEventListener("keydown", onKey);
      document.body.style.overflow = prev;
    };
  }, [onClose]);

  const kindLabel = free ? copy.free : block ? copy.kinds[block.kind] : "";
  const tokens = free ? freeTokens : block?.tokens ?? 0;

  return createPortal(
    <div className="ctxm ctxm-dlg-scrim" onPointerDown={(e) => e.target === e.currentTarget && onClose()}>
      <div
        className="ctxm-dlg"
        role="dialog"
        aria-modal="true"
        aria-label={kindLabel}
        data-kind={free ? "free" : block?.kind}
      >
        <header className="ctxm-dlg__head">
          <span className="ctxm-dlg__dot" aria-hidden="true" />
          <span className="ctxm-dlg__kind">{kindLabel}</span>
          <span className="ctxm-dlg__tokens">
            {fmtTokens(tokens)} {copy.unit}
          </span>
        </header>

        <div className="ctxm-dlg__note">
          {free ? copy.requestOfFree : copy.requestOf}
          {turns.length > 1 ? ` ${copy.keptLast(turns.length)}` : ""}
        </div>

        <div className="ctxm-dlg__scroll">
          <div className="ctxm-dlg__body" ref={bodyRef}>
            {turns.length === 0 ? (
              /* the free space says its piece in the note above; repeating it
                 here would print the same sentence twice in one dialog */
              free ? null : <p className="ctxm-dlg__empty">{copy.noEntries}</p>
            ) : (
              turns.map((turn) => {
                const open = !!openTurns[turn.id];
                return (
                  <section key={turn.id} className="ctxm-turn" data-open={open ? "" : undefined}>
                    <button
                      type="button"
                      className="ctxm-turn__head"
                      aria-expanded={open}
                      onClick={() => setOpenTurns((o) => ({ ...o, [turn.id]: !o[turn.id] }))}
                    >
                      <svg viewBox="0 0 12 12" width="11" height="11" aria-hidden="true" className="ctxm-turn__caret">
                        <path d="M4 2.5 7.5 6 4 9.5" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" />
                      </svg>
                      <span className="ctxm-turn__label">{turn.label}</span>
                      {turn.tokens ? (
                        <span className="ctxm-turn__tokens">{fmtTokens(turn.tokens)}</span>
                      ) : null}
                    </button>
                    {open ? (
                      <div className="ctxm-turn__body">
                        {turn.entries.map((en, i) => (
                          <div key={i} className="ctxm-entry" data-role={en.role}>
                            <div className="ctxm-entry__who">
                              <span className="ctxm-entry__role">{copy.roles[en.role]}</span>
                              {en.tool ? <span className="ctxm-entry__tool">{en.tool}</span> : null}
                              {en.tokens ? (
                                <span className="ctxm-entry__tokens">{fmtTokens(en.tokens)}</span>
                              ) : null}
                            </div>
                            <pre className="ctxm-entry__text">{en.text}</pre>
                          </div>
                        ))}
                      </div>
                    ) : null}
                  </section>
                );
              })
            )}
          </div>
          {/* the body scrolls; its bar is ours, and it stays visible while the
              dialog is open because there is no other hint of more below */}
          <ListScrollbar scroller={bodyRef} persist />
        </div>

        <footer className="ctxm-dlg__foot">
          <span className="ctxm-dlg__reply">{copy.reply}</span>
          <button type="button" className="ctxm-dlg__close" onClick={onClose}>
            {copy.close}
          </button>
        </footer>
      </div>
    </div>,
    document.body,
  );
}

/* ------------------------------------------------------------------ */
/* List scrollbar                                                     */
/* ------------------------------------------------------------------ */

/* The list scrolls; its scrollbar is ours. The native one is a slab in the
   platform's colours, and `scrollbar-width` cannot restyle it in WebKit without
   handing the lane back to the platform — so the list hides it entirely and
   this draws the thumb instead, over the list's right edge.

   It is an overlay, so it takes no width and the rows never reflow when the
   list grows past the fold. It only shows while the list is scrolling, or
   while the pointer is inside, and it can be dragged: a pointer capture on the
   track turns a drag into a scrollTop, which is what makes it a scrollbar
   rather than an indicator. */
function ListScrollbar({
  scroller,
  persist = false,
}: {
  scroller: RefObject<HTMLElement | null>;
  /* A long panel body keeps its thumb on screen: a bar that only appears once
     the pointer is already inside a dialog is not discoverable, and the reader
     has no other cue that there is more below the fold. */
  persist?: boolean;
}) {
  const trackRef = useRef<HTMLDivElement>(null);
  /* `size` is the geometry and says whether the list scrolls at all; `awake` is
     whether the thumb is painted right now. Conflating them would make the
     scrollbar flicker off whenever a measurement happened to run. */
  const [size, setSize] = useState({ top: 0, height: 0, scrolls: false });
  const [awake, setAwake] = useState(false);
  const [dragging, setDragging] = useState(false);
  const sleepTimer = useRef(0);

  const measure = useCallback(() => {
    const el = scroller.current;
    if (!el) return;
    const track = trackRef.current?.clientHeight ?? 0;
    const scrollable = el.scrollHeight - el.clientHeight;
    if (scrollable <= 0 || track <= 0) {
      setSize((s) => (s.scrolls ? { ...s, scrolls: false } : s));
      return;
    }
    /* the thumb is the viewport's share of the track, with a floor so a very
       long list still has something to grab */
    const height = Math.max(28, (el.clientHeight / el.scrollHeight) * track);
    setSize({
      top: (track - height) * (el.scrollTop / scrollable),
      height,
      scrolls: true,
    });
  }, [scroller]);

  /* re-measure when the content or the box changes, not on every frame */
  useLayoutEffect(() => {
    const el = scroller.current;
    if (!el) return;
    measure();
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    for (const li of Array.from(el.children)) ro.observe(li);
    return () => ro.disconnect();
  }, [scroller, measure]);

  const wake = useCallback(() => {
    window.clearTimeout(sleepTimer.current);
    setAwake(true);
  }, []);
  const sleepSoon = useCallback(() => {
    window.clearTimeout(sleepTimer.current);
    sleepTimer.current = window.setTimeout(() => setAwake(false), 900);
  }, []);
  useEffect(() => () => window.clearTimeout(sleepTimer.current), []);

  /* the scroll event drives the thumb while the list moves; the pointer
     entering the list wakes it, because a scrollbar that is invisible until
     you happen to land on a 14px lane is not discoverable */
  useEffect(() => {
    const el = scroller.current;
    if (!el) return;
    const onScroll = () => {
      measure();
      wake();
      sleepSoon();
    };
    el.addEventListener("scroll", onScroll, { passive: true });
    el.addEventListener("pointerenter", wake);
    el.addEventListener("pointerleave", sleepSoon);
    return () => {
      el.removeEventListener("scroll", onScroll);
      el.removeEventListener("pointerenter", wake);
      el.removeEventListener("pointerleave", sleepSoon);
    };
  }, [scroller, measure, wake, sleepSoon]);

  const onTrackDown = (e: React.PointerEvent<HTMLDivElement>) => {
    const el = scroller.current;
    const track = trackRef.current;
    if (!el || !track) return;
    e.preventDefault();
    const rect = track.getBoundingClientRect();
    const grab = (clientY: number) => {
      const thumbTop = clientY - rect.top - size.height / 2;
      const max = rect.height - size.height;
      const next = Math.min(1, Math.max(0, thumbTop / Math.max(max, 1)));
      el.scrollTop = next * (el.scrollHeight - el.clientHeight);
    };
    grab(e.clientY);
    setDragging(true);
    wake();
    track.setPointerCapture(e.pointerId);
    const onMove = (ev: PointerEvent) => grab(ev.clientY);
    const onUp = () => {
      setDragging(false);
      sleepSoon();
      track.removeEventListener("pointermove", onMove);
      track.removeEventListener("pointerup", onUp);
      track.removeEventListener("pointercancel", onUp);
    };
    track.addEventListener("pointermove", onMove);
    track.addEventListener("pointerup", onUp);
    track.addEventListener("pointercancel", onUp);
  };

  return (
    <div
      className="ctxm-scroll"
      ref={trackRef}
      data-show={size.scrolls && (persist || awake || dragging) ? "" : undefined}
      data-drag={dragging ? "" : undefined}
      aria-hidden="true"
      onPointerEnter={wake}
      onPointerLeave={sleepSoon}
      onPointerDown={onTrackDown}
    >
      <div className="ctxm-scroll__thumb" style={{ top: size.top, height: size.height }} />
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* Component                                                          */
/* ------------------------------------------------------------------ */

export function ContextMap({
  blocks,
  limit,
  title,
  model,
  status,
  counted = true,
  cache,
  compaction,
  view,
  onViewChange,
  agents,
  agent,
  onAgentChange,
  mode,
  onModeChange,
  locale = "zh",
  height = 440,
  className = "",
}: ContextMapProps) {
  const copy = COPY[locale];

  /* The window is the active agent's when the tray offers a choice; otherwise
     the prop is the window. */
  const activeAgent = agents?.length ? (agents.find((a) => a.id === agent) ?? agents[0]) : undefined;
  const windowLimit = activeAgent?.limit ?? limit;

  /* Which side of the last compaction is on screen. Controlled if the caller
     wants it, otherwise the switch keeps its own state — the common case. */
  const [viewLocal, setViewLocal] = useState<"before" | "after">("after");
  const compactionView = view ?? viewLocal;
  const setCompactionView = (next: "before" | "after") => {
    if (view === undefined) setViewLocal(next);
    onViewChange?.(next);
  };
  const showBefore = compactionView === "before" && !!compaction;
  const shown = showBefore && compaction ? compaction.before : blocks;

  /* Map or list. */
  const [modeLocal, setModeLocal] = useState<"map" | "list">("map");
  const viewMode = mode ?? modeLocal;
  const setViewMode = (next: "map" | "list") => {
    if (mode === undefined) setModeLocal(next);
    onModeChange?.(next);
  };

  const used = shown.reduce((sum, b) => sum + Math.max(0, b.tokens), 0);
  const pct = windowLimit > 0 ? used / windowLimit : 0;
  const health: "ok" | "tight" | "full" = pct >= 0.9 ? "full" : pct >= 0.7 ? "tight" : "ok";
  const free = Math.max(0, windowLimit - used);
  /* Area is proportional to tokens — with one deliberate exception: the free
     tile is capped at half the map. At 17% used a strictly proportional map is
     eighteen hairlines and a vast empty rectangle: accurate, and useless for
     the question the map is here to answer ("what is filling the window"). The
     header already carries the exact ratio (169K / 1M, 17%), and the free tile
     still prints its own 831K · 83%, so nothing is being hidden — the space is
     just re-balanced so the tiles can be read. Past 50% free the cap is inert
     and the layout is fully proportional. */
  const freeArea = free > 0 ? Math.min(free / Math.max(windowLimit, 1), 0.5) : 0;
  const freeWeight = free > 0 ? (Math.max(used, 1) * freeArea) / Math.max(0.0001, 1 - freeArea) : 0;

  /* The blocks the last compaction touched, so "before" can show which turns
     were folded and which were thrown away. */
  const marks = useMemo(() => {
    const m = new Map<string, "summarized" | "dropped">();
    if (showBefore && compaction) {
      for (const id of compaction.summarized ?? []) m.set(id, "summarized");
      for (const id of compaction.dropped ?? []) m.set(id, "dropped");
    }
    return m;
  }, [showBefore, compaction]);

  const areaRef = useRef<HTMLDivElement>(null);
  const listRef = useRef<HTMLUListElement>(null);
  const [size, setSize] = useState({ w: 0, h: 0 });

  /* ---- the request behind a tile -------------------------------------
     Clicking a tile opens what that block actually put into the request. The
     block is looked up by id in `shown` rather than stored, so a window that
     keeps growing while the dialog is open still reports the live count, and a
     block that a compaction folded away says so instead of vanishing. */
  const [openKey, setOpenKey] = useState<string | null>(null);
  const opened = useMemo(() => {
    if (openKey === null) return undefined;
    if (openKey === "__free") return { block: null, free: true } as const;
    const block = shown.find((b) => b.id === openKey) ?? null;
    return { block, free: false } as const;
  }, [openKey, shown]);
  const open = (key: string) => {
    setTip(null);
    setOpenKey(key);
  };

  /* Re-measures on every switch back to the map: in list mode there is no node
     to observe, so the size would otherwise still read zero. */
  useLayoutEffect(() => {
    const el = areaRef.current;
    if (!el) return;
    const read = () => setSize({ w: el.clientWidth, h: el.clientHeight });
    read();
    const ro = new ResizeObserver(read);
    ro.observe(el);
    return () => ro.disconnect();
  }, [viewMode]);

  const tiles = useMemo<Placed[]>(() => {
    if (size.w <= 0 || size.h <= 0) return [];

    /* Two levels, because one is not enough. A flat squarify over eighteen
       blocks in a wide box draws full-height strips: every tile ends up 9:1 and
       the eye cannot compare them. Grouping by kind first gives eight boxes
       whose proportions are sane, and the items inside each box get a second
       pass at a size they can actually be read at. It is also the truer reading
       of the data — the map is "files / results / turns", then the parts. */
    const groups: { kind: ContextTileKind; weight: number; items: ContextBlock[] }[] = [];
    for (const b of shown) {
      if (b.tokens <= 0) continue;
      let g = groups.find((x) => x.kind === b.kind);
      if (!g) {
        g = { kind: b.kind, weight: 0, items: [] };
        groups.push(g);
      }
      g.items.push(b);
      g.weight += b.tokens;
    }
    /* the room the window has not spent is a group too, with the capped weight
       from above so it cannot swallow the map */
    if (free > 0) groups.push({ kind: "free", weight: freeWeight, items: [] });

    const area = { x: GAP / 2, y: GAP / 2, w: size.w - GAP, h: size.h - GAP };
    /* A category below half a percent of the window would be a hairline or
       vanish outright (memory is 235 tokens next to a 169K window). Give every
       category a floor so it stays a tile; its label still reports the true
       count, so nothing is being claimed that the number does not say. */
    const minGroup = used * 0.008;
    const groupRects = squarify(
      groups.map((g) => (g.kind === "free" ? g.weight : Math.max(g.weight, minGroup))),
      area,
    );

    const inset = (r: Box): Box => ({
      x: r.x + GAP / 2,
      y: r.y + GAP / 2,
      w: Math.max(0, r.w - GAP),
      h: Math.max(0, r.h - GAP),
    });

    const out: Placed[] = [];
    const push = (b: ContextBlock, r: Box, solo: boolean) => {
      const box = inset(r);
      if (box.w < 2 || box.h < 2) return;
      out.push({
        key: b.id,
        label: b.label,
        kind: b.kind,
        solo,
        mark: marks.get(b.id),
        tokens: b.tokens,
        detail: b.detail,
        icon: b.icon,
        items: b.items,
        box,
      });
    };

    groups.forEach((g, gi) => {
      const gr = groupRects[gi];
      if (!gr || gr.w <= 0 || gr.h <= 0) return;
      if (g.kind === "free") {
        const box = inset(gr);
        if (box.w < 2 || box.h < 2) return;
        out.push({
          key: "__free",
          label: copy.free,
          kind: "free",
          solo: true,
          tokens: free,
          detail: `${Math.round((free / Math.max(windowLimit, 1)) * 100)}%`,
          box,
        });
        return;
      }
      if (g.items.length === 1) {
        push(g.items[0], gr, true);
        return;
      }
      const inner = squarify(g.items.map((b) => b.tokens), gr);
      g.items.forEach((b, bi) => {
        if (inner[bi]) push(b, inner[bi], false);
      });
    });

    return out;
  }, [shown, marks, free, freeWeight, windowLimit, size.w, size.h, copy.free]);

  /* legend: one entry per kind that actually appears, in first-seen order, so
     it reads in the same order as the map */
  const legend = useMemo(() => {
    const order: ContextKind[] = [];
    const sums = new Map<ContextKind, number>();
    for (const b of shown) {
      if (b.tokens <= 0) continue;
      if (!sums.has(b.kind)) order.push(b.kind);
      sums.set(b.kind, (sums.get(b.kind) ?? 0) + b.tokens);
    }
    const rows: { kind: ContextTileKind; label: string; tokens: number }[] = order.map(
      (kind) => ({ kind, label: copy.kinds[kind], tokens: sums.get(kind) ?? 0 }),
    );
    if (free > 0) rows.push({ kind: "free", label: copy.free, tokens: free });
    return rows;
  }, [shown, free, copy]);

  const brand = brandOf(model);
  const ago = agoText(compaction?.at, copy);

  /* tray menu — only when there is something to switch between */
  const [menuOpen, setMenuOpen] = useState(false);
  const trayRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!menuOpen) return;
    const onDown = (e: PointerEvent) => {
      if (!trayRef.current?.contains(e.target as Node)) setMenuOpen(false);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setMenuOpen(false);
    };
    document.addEventListener("pointerdown", onDown);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("pointerdown", onDown);
      document.removeEventListener("keydown", onKey);
    };
  }, [menuOpen]);

  /* hover card: fixed to the pointer so the area's overflow cannot clip it */
  const [tip, setTip] = useState<{ t: Placed; x: number; y: number } | null>(null);
  /* the tile under the pointer can disappear (mode swap, before/after): the
     pointer never "leaves" it, so the card has to be told to go */
  useEffect(() => setTip(null), [viewMode, compactionView]);
  const tipPos = useMemo(() => {
    if (!tip || typeof window === "undefined") return null;
    const W = 248;
    const H = 88 + Math.min(tip.t.items?.length ?? 0, 6) * 21 + (tip.t.detail ? 19 : 0);
    const left = tip.x + 16 + W > window.innerWidth - 8 ? Math.max(8, tip.x - 16 - W) : tip.x + 16;
    const top = tip.y + 18 + H > window.innerHeight - 8 ? Math.max(8, tip.y - 14 - H) : tip.y + 18;
    return { left, top };
  }, [tip]);

  return (
    <section
      className={`ctxm ${className}`}
      aria-label={title ?? copy.used}
      data-locale={locale}
    >
      {/* ---- tray: what this window belongs to ------------------------- */}
      <header className="ctxm-head">
        <div className="ctxm-tray-wrap" ref={trayRef}>
          {agents?.length ? (
            <button
              type="button"
              className="ctxm-tray ctxm-tray--menu"
              aria-haspopup="listbox"
              aria-expanded={menuOpen}
              onClick={() => setMenuOpen((o) => !o)}
            >
              <span className="ctxm-tray__title">{title}</span>
              <svg viewBox="0 0 12 12" width="11" height="11" aria-hidden="true" className="ctxm-tray__caret">
                <path d="M3 4.5 6 7.5 9 4.5" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
              </svg>
            </button>
          ) : (
            <div className="ctxm-tray">
              <span className="ctxm-tray__title">{title}</span>
            </div>
          )}
          {menuOpen ? (
            <ul className="ctxm-menu" role="listbox" aria-label={title}>
              {agents?.map((a) => (
                <li key={a.id}>
                  <button
                    type="button"
                    role="option"
                    aria-selected={a.id === activeAgent?.id}
                    data-on={a.id === activeAgent?.id ? "" : undefined}
                    onClick={() => {
                      onAgentChange?.(a.id);
                      setMenuOpen(false);
                    }}
                  >
                    <span className="ctxm-menu__name">{a.name}</span>
                    <span className="ctxm-menu__limit">{fmtTokens(a.limit)}</span>
                    {a.id === activeAgent?.id ? (
                      <svg viewBox="0 0 12 12" width="11" height="11" aria-hidden="true" className="ctxm-menu__check">
                        <path d="m2.5 6.4 2.2 2.2 4.8-5" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" />
                      </svg>
                    ) : null}
                  </button>
                </li>
              ))}
            </ul>
          ) : null}
        </div>
        <div className="ctxm-trail">
          {brand ? <ModelIcon brand={brand} size={14} className="ctxm-trail__icon" /> : null}
          <span className="ctxm-trail__model">{model}</span>
          {status ? <span className="ctxm-pill ctxm-pill--busy">{status}</span> : null}
          {counted ? (
            <span className="ctxm-pill ctxm-pill--counted">
              <i aria-hidden="true" />
              {copy.counted}
            </span>
          ) : null}
        </div>
      </header>

      {/* ---- the two readings: how full, and how much of it was cached -- */}
      <div className="ctxm-stats">
        <div className="ctxm-stat">
          <div className="ctxm-stat__label">
            {copy.used}
            <span className={`ctxm-health ctxm-health--${health}`}>{copy.health[health]}</span>
          </div>
          <div className="ctxm-figure">
            <span className="ctxm-figure__value">{fmtTokens(used)}</span>
            <span className="ctxm-figure__unit">
              / {fmtTokens(limit)} {copy.unit}
            </span>
          </div>
          <div className="ctxm-stat__meta">
            {copy.usedPct(Math.min(100, Math.round(pct * 100)))} · {copy.room[health]}
          </div>
        </div>

        {cache ? (
          <div className="ctxm-stat ctxm-stat--cache">
            <div className="ctxm-stat__label">{copy.cache}</div>
            <div className="ctxm-figure">
              <span className="ctxm-figure__value">{(cache.hit * 100).toFixed(2)}%</span>
              <span className="ctxm-figure__unit">{copy.hit}</span>
            </div>
            <div className="ctxm-cachebar" aria-hidden="true">
              <i style={{ width: `${Math.min(100, Math.max(0, cache.hit * 100))}%` }} />
            </div>
            <div className="ctxm-stat__meta">{copy.cached(fmtTokens(cache.cached), cache.fresh)}</div>
          </div>
        ) : null}
      </div>

      {/* ---- the map, with the list laid over it ----------------------- */}
      <div className="ctxm-view" style={{ ["--ctxm-h" as string]: `${height}px` }}>
        <div
          className={`ctxm-area${viewMode === "list" ? " ctxm-area--off" : ""}`}
          ref={areaRef}
          aria-label={copy.used}
        >
          {tiles.map((t) => {
            const kindLabel = t.kind === "free" ? copy.free : copy.kinds[t.kind];
            /* text needs room to be readable; below these the tile is a swatch,
               which is a legitimate state — point at it for the numbers */
            const showLabel = t.box.w >= 34 && t.box.h >= 20;
            const showMeta = t.box.w >= 60 && t.box.h >= 40;
            /* a 34px column cannot hold "System prompt", and a category of one has
               no item name worth keeping — so it falls back to the category
               name. A tile *inside* a category keeps its own name and ellipses
               instead: "Turn 3…" says more than "Conversation". */
            const label =
              t.box.w >= 52 || !t.solo ? t.label : t.kind === "free" ? copy.free : copy.kindsShort[t.kind];
            const meta =
              t.kind === "free"
                ? `${fmtTokens(t.tokens)} · ${t.detail}`
                : t.box.w >= 96
                  ? `${fmtTokens(t.tokens)} · ${kindLabel}`
                  : fmtTokens(t.tokens);
            return (
              <button
                key={t.key}
                type="button"
                className="ctxm-tile"
                data-kind={t.kind}
                data-mark={t.mark}
                data-narrow={showLabel && t.box.w < 52 ? "" : undefined}
                data-tight={showLabel && t.box.h < 30 ? "" : undefined}
                aria-label={`${t.label}, ${fmtTokens(t.tokens)} ${copy.unit}, ${kindLabel}${
                  t.mark === "summarized"
                    ? `, ${copy.before}`
                    : t.mark === "dropped"
                      ? `, ${copy.droppedN(1)}`
                      : ""
                }`}
                style={{
                  left: t.box.x,
                  top: t.box.y,
                  width: t.box.w,
                  height: t.box.h,
                  /* A tile too small for type is a swatch, and a swatch has no
                     padding: with the 6px/8px inset a 5px bar is forced up to
                     the 14px its padding needs, and then it overlaps its
                     neighbour. */
                  ...(showLabel ? null : { padding: 0 }),
                }}
                onClick={() => open(t.key)}
                onPointerEnter={(e) => setTip({ t, x: e.clientX, y: e.clientY })}
                onPointerMove={(e) =>
                  setTip((p) => (p && p.t.key === t.key ? { ...p, x: e.clientX, y: e.clientY } : p))
                }
                onPointerLeave={() => setTip((p) => (p && p.t.key === t.key ? null : p))}
              >
                {showLabel ? (
                  <span className="ctxm-tile__label">
                    {t.icon}
                    {label}
                  </span>
                ) : null}
                {showMeta ? <span className="ctxm-tile__meta">{meta}</span> : null}
                {t.mark ? <span className="ctxm-tile__mark" aria-hidden="true" /> : null}
              </button>
            );
          })}
        </div>

        {/* The list is an overlay, not a replacement: the map keeps its nodes
            and its measured size, so switching back is instant and cannot blank
            out (see .ctxm-area--off). */}
        {viewMode === "list" ? (
          <div className="ctxm-list-wrap">
            <ul className="ctxm-list" ref={listRef} aria-label={copy.used}>
            {shown
              .filter((b) => b.tokens > 0)
              .map((b) => (
                <li key={b.id}>
                  <button
                    type="button"
                    className="ctxm-row"
                    data-kind={b.kind}
                    data-mark={marks.get(b.id)}
                    aria-label={`${b.label}, ${fmtTokens(b.tokens)} ${copy.unit}, ${copy.kinds[b.kind]}`}
                    onClick={() => open(b.id)}
                  >
                    <span className="ctxm-row__dot" aria-hidden="true" />
                    <span className="ctxm-row__label">
                      {b.icon}
                      {b.label}
                    </span>
                    <span className="ctxm-row__kind">{copy.kinds[b.kind]}</span>
                    <span className="ctxm-row__bar" aria-hidden="true">
                      <i style={{ width: listBarWidth(b.tokens, shown) }} />
                    </span>
                    <span className="ctxm-row__value">{fmtTokens(b.tokens)}</span>
                  </button>
                </li>
              ))}
            {free > 0 ? (
              <li>
                <button
                  type="button"
                  className="ctxm-row"
                  data-kind="free"
                  aria-label={`${copy.free}, ${fmtTokens(free)} ${copy.unit}`}
                  onClick={() => open("__free")}
                >
                  <span className="ctxm-row__dot" aria-hidden="true" />
                  <span className="ctxm-row__label">{copy.free}</span>
                  <span className="ctxm-row__kind" />
                  <span className="ctxm-row__bar" aria-hidden="true" />
                  <span className="ctxm-row__value">{fmtTokens(free)}</span>
                </button>
              </li>
            ) : null}
            </ul>
            <ListScrollbar scroller={listRef} />
          </div>
        ) : null}
      </div>

      {/* ---- legend: same order as the map, plus the view switch -------- */}
      <div className="ctxm-foot">
        <ul className="ctxm-legend">
          {legend.map((row) => (
            <li key={row.kind} data-kind={row.kind}>
              <span className="ctxm-legend__dot" aria-hidden="true" />
              <span className="ctxm-legend__label">{row.label}</span>
              <span className="ctxm-legend__value">{fmtTokens(row.tokens)}</span>
            </li>
          ))}
        </ul>
        <span className="ctxm-seg ctxm-seg--icons" role="group" aria-label={copy.viewLabel}>
          <button
            type="button"
            aria-pressed={viewMode === "map"}
            title={copy.viewMap}
            onClick={() => setViewMode("map")}
          >
            <svg viewBox="0 0 14 14" width="13" height="13" aria-hidden="true">
              <rect x="1.2" y="1.2" width="5" height="5" rx="1.4" fill="currentColor" />
              <rect x="7.8" y="1.2" width="5" height="5" rx="1.4" fill="currentColor" />
              <rect x="1.2" y="7.8" width="5" height="5" rx="1.4" fill="currentColor" />
              <rect x="7.8" y="7.8" width="5" height="5" rx="1.4" fill="currentColor" />
            </svg>
          </button>
          <button
            type="button"
            aria-pressed={viewMode === "list"}
            title={copy.viewList}
            onClick={() => setViewMode("list")}
          >
            <svg viewBox="0 0 14 14" width="13" height="13" aria-hidden="true">
              <path d="M1.4 3h11.2M1.4 7h11.2M1.4 11h7.4" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
            </svg>
          </button>
        </span>
      </div>

      {/* ---- what the last compaction did ------------------------------- */}
      {compaction !== undefined ? (
        <div className="ctxm-note">
          {compaction ? (
            <>
              <span className="ctxm-seg" role="group" aria-label={copy.before + " / " + copy.after}>
                <button
                  type="button"
                  aria-pressed={compactionView === "before"}
                  onClick={() => setCompactionView("before")}
                >
                  {copy.before}
                </button>
                <button
                  type="button"
                  aria-pressed={compactionView === "after"}
                  onClick={() => setCompactionView("after")}
                >
                  {copy.after}
                </button>
              </span>
              <span className="ctxm-note__text">
                <svg viewBox="0 0 12 12" width="11" height="11" aria-hidden="true" className="ctxm-note__icon">
                  <path d="M3 1.5v9M6 1.5v9M9 1.5v9" stroke="currentColor" strokeWidth="1.2" strokeLinecap="round" />
                  <path d="M1.5 6h9" stroke="currentColor" strokeWidth="1.2" strokeLinecap="round" />
                </svg>
                {copy.compactedAt(ago)}
                {compaction.summary ? ` · ${copy.summaryTo(fmtTokens(compaction.summary.tokens))}` : ""}
                {compaction.dropped?.length ? ` · ${copy.droppedN(compaction.dropped.length)}` : ""}
              </span>
            </>
          ) : (
            <span className="ctxm-note__text">{copy.notCompacted}</span>
          )}
        </div>
      ) : null}

      {/* ---- hover card: what is inside the tile under the pointer ------ */}
      {tip && tipPos ? (
        <div className="ctxm-tip" data-kind={tip.t.kind} style={tipPos} role="presentation">
          <div className="ctxm-tip__head">
            <span className="ctxm-tip__dot" aria-hidden="true" />
            <span className="ctxm-tip__kind">
              {tip.t.kind === "free" ? copy.free : copy.kinds[tip.t.kind]}
            </span>
            <span className="ctxm-tip__pct">
              {Math.round((tip.t.tokens / Math.max(windowLimit, 1)) * 100)}%
            </span>
          </div>
          <div className="ctxm-tip__label">{tip.t.label}</div>
          <div className="ctxm-tip__tokens">
            {fmtTokens(tip.t.tokens)} {copy.unit}
          </div>
          {tip.t.detail ? <div className="ctxm-tip__detail">{tip.t.detail}</div> : null}
          {tip.t.items?.length ? (
            <ul className="ctxm-tip__items">
              {tip.t.items.slice(0, 6).map((it) => (
                <li key={it.label}>
                  <span className="ctxm-tip__bullet" aria-hidden="true" />
                  {it.label}
                </li>
              ))}
              {tip.t.items.length > 6 ? (
                <li className="ctxm-tip__more">+{tip.t.items.length - 6}</li>
              ) : null}
            </ul>
          ) : null}
        </div>
      ) : null}

      {/* ---- the request behind the tile that was clicked --------------- */}
      {opened ? (
        <RequestDialog
          block={opened.block}
          free={opened.free}
          freeTokens={free}
          locale={locale}
          onClose={() => setOpenKey(null)}
        />
      ) : null}
    </section>
  );
}

export default ContextMap;
