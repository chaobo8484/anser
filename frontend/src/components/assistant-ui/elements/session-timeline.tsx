"use client";

import { useState } from "react";
import {
  BrainIcon,
  FileSearchIcon,
  GlobeIcon,
  PenLineIcon,
  SearchIcon,
  TerminalIcon,
  WrenchIcon,
  type LucideIcon,
} from "lucide-react";
import {
  useAuiState,
  type ToolCallMessagePart,
} from "@assistant-ui/react";
import {
  ToolTimeline,
  type TimelineStat,
  type TimelineStep,
} from "./tool-timeline";
import { parseToolDiff } from "@/chat-tool-diff";

const TOOL_META: Record<string, { verb: string; icon: LucideIcon }> = {
  read: { verb: "读取", icon: FileSearchIcon },
  write: { verb: "写入", icon: PenLineIcon },
  edit: { verb: "修改", icon: PenLineIcon },
  patch: { verb: "修改", icon: PenLineIcon },
  multiedit: { verb: "修改", icon: PenLineIcon },
  apply_patch: { verb: "修改", icon: PenLineIcon },
  shell: { verb: "执行", icon: TerminalIcon },
  bash: { verb: "执行", icon: TerminalIcon },
  execute: { verb: "执行", icon: TerminalIcon },
  grep: { verb: "搜索", icon: SearchIcon },
  glob: { verb: "查找", icon: FileSearchIcon },
  search: { verb: "搜索", icon: SearchIcon },
  webfetch: { verb: "抓取", icon: GlobeIcon },
  fetch: { verb: "抓取", icon: GlobeIcon },
  websearch: { verb: "搜索", icon: GlobeIcon },
  // Fallback mapping for Claude Code / Codex raw tool names found in history or legacy data.
  read_file: { verb: "读取", icon: FileSearchIcon },
  write_file: { verb: "写入", icon: PenLineIcon },
  edit_file: { verb: "修改", icon: PenLineIcon },
  multi_edit: { verb: "修改", icon: PenLineIcon },
  exec_command: { verb: "执行", icon: TerminalIcon },
  write_stdin: { verb: "执行", icon: TerminalIcon },
};

function splitActivity(activity: string): { verb?: string; chip?: string } {
  const trimmed = activity.trim();
  if (!trimmed) return {};
  const match = /^(\S+)(?:\s+([\s\S]+))?$/.exec(trimmed);
  if (!match) return {};
  return {
    verb: match[1],
    chip: match[2]?.trim(),
  };
}

function toStep(part: ToolCallMessagePart): TimelineStep {
  const name = part.toolName || "工具";
  const nameLower = name.toLowerCase();
  const meta = TOOL_META[nameLower];
  const args = (part.args ?? {}) as {
    activity?: unknown;
    detail?: unknown;
    title?: unknown;
    output?: unknown;
    diff?: unknown;
  };
  const activity =
    typeof args.activity === "string" ? args.activity : "";
  const detail = typeof args.detail === "string" ? args.detail.trim() : "";
  const title = typeof args.title === "string" ? args.title.trim() : "";
  const parsed = splitActivity(activity);
  const verb = meta?.verb || parsed.verb || name;
  // Known tools prefer showing the real target (full path / command / arguments) rather than the short summary built by the backend.
  const target = meta
    ? detail || title || parsed.chip || name
    : parsed.chip || detail || title || name;
  const chip = target || part.toolCallId;
  const isShell =
    nameLower === "shell" ||
    nameLower === "bash" ||
    nameLower === "execute" ||
    verb === "执行";
  const command = isShell ? detail || title || parsed.chip || "" : "";
  const output =
    command && typeof args.output === "string" ? args.output : undefined;
  const diff = parseToolDiff(args.diff);
  return {
    id: part.toolCallId,
    verb,
    chip,
    command: command || undefined,
    output,
    running: part.result === undefined,
    diff: diff
      ? {
          file: diff.file || chip,
          additions: diff.additions,
          deletions: diff.deletions,
          lines: diff.lines,
        }
      : undefined,
    failed: part.isError === true,
    icon: meta?.icon ?? WrenchIcon,
  };
}

function toStats(parts: readonly ToolCallMessagePart[]): TimelineStat[] {
  const byFile = new Map<string, TimelineStat>();
  const addStat = (file: string, added?: number, removed?: number) => {
    const f = file.trim();
    if (!f || (added === undefined && removed === undefined)) return;
    if ((added ?? 0) === 0 && (removed ?? 0) === 0) return;
    const prev = byFile.get(f);
    if (prev) {
      if (added !== undefined) prev.added = (prev.added ?? 0) + added;
      if (removed !== undefined) prev.removed = (prev.removed ?? 0) + removed;
      return;
    }
    byFile.set(f, {
      file: f,
      ...(added !== undefined ? { added } : {}),
      ...(removed !== undefined ? { removed } : {}),
    });
  };
  for (const part of parts) {
    const args = (part.args ?? {}) as {
      detail?: unknown;
      title?: unknown;
      linesAdded?: unknown;
      linesRemoved?: unknown;
      diff?: unknown;
    };
    const diff = parseToolDiff(args.diff);
    const detail = typeof args.detail === "string" ? args.detail.trim() : "";
    const title = typeof args.title === "string" ? args.title.trim() : "";
    const file = diff?.file || detail || title;
    const added = diff
      ? diff.additions
      : typeof args.linesAdded === "number"
        ? args.linesAdded
        : undefined;
    const removed = diff
      ? diff.deletions
      : typeof args.linesRemoved === "number"
        ? args.linesRemoved
        : undefined;
    if (file) addStat(file, added, removed);

    // Also accept the { file/path, added, removed } shape placed directly into result by external callers.
    if (part.result && typeof part.result === "object") {
      const result = part.result as Record<string, unknown>;
      const resultFile =
        typeof result.file === "string"
          ? result.file
          : typeof result.path === "string"
            ? result.path
            : "";
      addStat(
        resultFile,
        typeof result.added === "number" ? result.added : undefined,
        typeof result.removed === "number" ? result.removed : undefined,
      );
    }
  }
  return Array.from(byFile.values());
}

/**
 * Execution timeline within one assistant message: puts reasoning and tool calls in the same panel.
 *
 * Rendered by MessagePrimitive.GroupedParts's group-tool-timeline branch:
 * reasoning parts become "thinking" steps with body text, tool-call parts become normal steps,
 * so collapsed it takes one line, and expanded it shows both the reasoning text and the tool call history.
 */
export function SessionTimeline({
  indices,
}: {
  indices: readonly number[];
}) {
  const [open, setOpen] = useState(false);
  const parts = useAuiState((state) => state.message.parts);
  const streaming = useAuiState(
    (state) => state.message.status?.type === "running",
  );

  const steps: TimelineStep[] = [];
  const toolCalls: ToolCallMessagePart[] = [];
  let toolCount = 0;

  for (const index of indices) {
    const part = parts[index];
    if (part?.type === "reasoning" && part.text.trim() !== "") {
      steps.push({
        id: `thinking-${index}`,
        verb: "思考",
        icon: BrainIcon,
        body: part.text.trim(),
      });
    } else if (part?.type === "tool-call") {
      steps.push(toStep(part));
      toolCalls.push(part);
      toolCount += 1;
    }
  }

  if (steps.length === 0) {
    return null;
  }

  const stats = toStats(toolCalls);
  const restingLabel =
    stats.length > 0
      ? `${steps.length} 个步骤 · ${stats.length} 个文件改动`
      : `${steps.length} 个步骤`;
  const activeLabel = toolCount > 0 ? "执行中" : "处理中";

  return (
    <ToolTimeline
      className="mt-[6px] mb-[6px] max-w-none"
      steps={steps}
      visibleSteps={steps.length}
      streaming={streaming}
      open={open}
      onOpenChange={setOpen}
      restingLabel={restingLabel}
      activeLabel={activeLabel}
      stats={stats}
    />
  );
}
