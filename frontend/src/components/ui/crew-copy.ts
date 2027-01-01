/* Copy for the Agent Crew, in the two languages it ships with.

   Kept out of agent-crew.tsx because the strings are threaded through the card,
   the tray, the panel and the live region, and a single table makes it obvious
   what still needs translating. Chinese is not a literal translation of the
   English: the labels are chosen to match how these states are usually written
   in Chinese agent UIs (e.g. "Working" / "Needs you"), and the counters drop the plural
   suffix English needs. */

import type { CrewSteerAction, CrewStatus } from "./agent-crew";

export type CrewLocale = "en" | "zh";

export interface CrewCopy {
  /** status badge labels, keyed by state */
  status: Record<CrewStatus, string>;
  /** button / announcement verbs, keyed by steering action */
  action: Record<CrewSteerAction, string>;
  /** past tense, for the live-region announcement */
  actionPast: Record<CrewSteerAction, string>;
  /** Approve selector: allow just this once. */
  approveOnce: string;
  /** Hover tooltip for the approve button: click once, hold to always allow. */
  approveHoldHint: string;
  /** panel field labels */
  cost: string;
  tokens: string;
  close: string;
  /** Field labels in the model chip hover details */
  modelInfo: {
    provider: string;
    gateway: string;
    brand: string;
    contextWindow: string;
  };
  /** "Message {name}…" input */
  messageTo: (name: string) => string;
  /** "{action} failed: {reason}" */
  actionFailed: (action: string, reason: string) => string;
  /** header counters — Chinese has no plural, so these take a bare count */
  working: (n: number) => string;
  needYou: (n: number) => string;
  failed: (n: number) => string;
  agents: (n: number) => string;
  /** project menu */
  projects: string;
  /** "{from} handed to {to}: {label}" */
  handedTo: (from: string, to: string, label?: string) => string;
  /** the sending card's plate: "Handed to" + the receiving agent's name */
  handedToLabel: string;
  /** readout while the window is being summarised, in place of the numbers */
  compacting: string;
  /** the same state where there is no room for a sentence (panel cells) */
  compactingShort: string;
  /** elapsed-time units */
  units: { day: string; hour: string; minute: string; second: string };
  /** Run-level actions: accept / discard merged results */
  run: {
    /** There are merged results waiting to be accepted */
    pending: string;
    accept: string;
    accepting: string;
    discard: string;
    discarding: string;
    /** Already accepted */
    accepted: string;
  };
}

const EN: CrewCopy = {
  status: {
    active: "Working",
    idle: "Idle",
    paused: "Paused",
    waiting: "Needs you",
    pending: "Queued",
    done: "Done",
    failed: "Failed",
    stopped: "Stopped",
    skipped: "Skipped",
    needs_review: "Merge conflict",
  },
  action: {
    message: "Message",
    pause: "Pause",
    stop: "Stop",
    resume: "Resume",
    approve: "Approve",
    approve_always: "Always allow",
    decline: "Decline",
    retry: "Retry",
  },
  actionPast: {
    message: "Messaged",
    pause: "Paused",
    stop: "Stopped",
    resume: "Resumed",
    approve: "Approved",
    approve_always: "Always allowed",
    decline: "Declined",
    retry: "Retried",
  },
  approveOnce: "Approve once",
  approveHoldHint: "Click to approve once · Hold to always allow",
  cost: "Cost",
  tokens: "Tokens",
  close: "Close details",
  modelInfo: {
    provider: "Provider",
    gateway: "Gateway",
    brand: "Brand",
    contextWindow: "Context window",
  },
  messageTo: (name) => `Message ${name}...`,
  actionFailed: (action, reason) => `${action} failed${reason ? `: ${reason}` : ""}`,
  working: (n) => `${n} working`,
  /* "1 need you" reads as broken English: the verb agrees with the count */
  needYou: (n) => `${n} ${n === 1 ? "needs" : "need"} you`,
  failed: (n) => `${n} failed`,
  agents: (n) => `${n} ${n === 1 ? "agent" : "agents"}`,
  projects: "Projects",
  handedTo: (from, to, label) => `${from} handed to ${to}${label ? `: ${label}` : ""}`,
  handedToLabel: "Handed to",
  compacting: "Compacting...",
  compactingShort: "Compact",
  units: { day: "d", hour: "h", minute: "m", second: "s" },
  run: {
    pending: "This run has changes ready to apply.",
    accept: "Accept",
    accepting: "Applying…",
    discard: "Discard",
    discarding: "Discarding…",
    accepted: "Changes applied to your branch.",
  },
};

const ZH: CrewCopy = {
  status: {
    active: "运行中",
    idle: "空闲",
    paused: "已暂停",
    waiting: "待你处理",
    pending: "排队中",
    done: "已完成",
    failed: "失败",
    stopped: "已停止",
    skipped: "已跳过",
    needs_review: "待解冲突",
  },
  action: {
    message: "发消息",
    pause: "暂停",
    stop: "停止",
    resume: "继续",
    approve: "批准",
    approve_always: "始终允许",
    decline: "拒绝",
    retry: "重试",
  },
  actionPast: {
    message: "已发消息给",
    pause: "已暂停",
    stop: "已停止",
    resume: "已继续",
    approve: "已批准",
    approve_always: "已始终允许",
    decline: "已拒绝",
    retry: "已重试",
  },
  approveOnce: "批准本次",
  approveHoldHint: "点击批准本次 · 长按始终允许",
  cost: "花费",
  tokens: "上下文",
  close: "关闭详情",
  modelInfo: {
    provider: "Provider",
    gateway: "网关",
    brand: "品牌",
    contextWindow: "上下文窗口",
  },
  messageTo: (name) => `发消息给 ${name}…`,
  actionFailed: (action, reason) => `${action}失败${reason ? `：${reason}` : ""}`,
  working: (n) => `${n} 个运行中`,
  needYou: (n) => `${n} 个待处理`,
  failed: (n) => `${n} 个失败`,
  agents: (n) => `共 ${n} 个`,
  projects: "项目",
  handedTo: (from, to, label) => `${from} 交接给 ${to}${label ? `：${label}` : ""}`,
  handedToLabel: "已交接给",
  compacting: "压缩上下文中",
  compactingShort: "压缩中",
  units: { day: "天", hour: "时", minute: "分", second: "秒" },
  run: {
    pending: "这次运行有改动可以应用。",
    accept: "接受",
    accepting: "应用中…",
    discard: "丢弃",
    discarding: "丢弃中…",
    accepted: "改动已应用到你的分支。",
  },
};

const TABLES: Record<CrewLocale, CrewCopy> = { en: EN, zh: ZH };

export function copyFor(locale: CrewLocale): CrewCopy {
  return TABLES[locale] ?? EN;
}

/** "12s" · "4m 12s" · "1h 3m" · "3d 0h" in English; in Chinese,
    where the units carry no spaces between them */
export function formatElapsed(
  started: number | undefined,
  ended: number | undefined,
  now: number | undefined,
  units: CrewCopy["units"],
  locale: CrewLocale,
): string {
  if (typeof started !== "number" || !Number.isFinite(started)) return "-";
  const end = typeof ended === "number" && Number.isFinite(ended) ? ended : (now ?? Date.now());
  let ms = end - started;
  if (ms < 0) ms = 0;
  const s = Math.floor(ms / 1000);
  const d = Math.floor(s / 86400);
  const h = Math.floor((s % 86400) / 3600);
  const m = Math.floor((s % 3600) / 60);
  const sec = s % 60;

  /* The number always hugs its unit; only the gap BETWEEN two
     units differs — English separates them, Chinese runs them together
     ("10m 3s" vs "10m3s"). */
  const gap = locale === "zh" ? "" : " ";
  const part = (n: number, unit: string) => `${n}${unit}`;

  /* A zero trailing unit is noise in both languages: "8m0s" reads as a
     machine timestamp, "8m" as a duration. Only show the smaller unit when
     it is non-zero, and fall back to it when it is all there is. */
  if (d > 0) return h > 0 ? `${part(d, units.day)}${gap}${part(h, units.hour)}` : part(d, units.day);
  if (h > 0) return m > 0 ? `${part(h, units.hour)}${gap}${part(m, units.minute)}` : part(h, units.hour);
  if (m > 0) return sec > 0 ? `${part(m, units.minute)}${gap}${part(sec, units.second)}` : part(m, units.minute);
  return part(sec, units.second);
}