"use client";

import { useState } from "react";
import { ChevronRightIcon, type LucideIcon } from "lucide-react";
import { cn } from "@/lib/utils";
import {
  CollapsibleRoot as Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "./collapsible-root";
import { collapsePanel, ShimmerLabel, SwapLabel } from "./surfaces";
import { CodeDiff, type DiffLine } from "./code-diff";
import { TerminalBlock } from "./terminal-block";
import { take } from "../utils/range";

export interface TimelineDiff {
  file: string;
  additions: number;
  deletions: number;
  lines: readonly DiffLine[];
}

export interface TimelineStep {
  id?: string;
  verb: string;
  /** Optional short chip (file name / command / tool name). */
  chip?: string;
  /** Full shell command for this step (shown as a collapsed TerminalBlock under the row). */
  command?: string;
  /** Captured terminal output for shell steps. */
  output?: string;
  /** Whether this step is still executing; falls back to the timeline's streaming state. */
  running?: boolean;
  /** File diff for edit/write steps (shown as a collapsed CodeDiff under the row). */
  diff?: TimelineDiff;
  /** Whether the command/tool failed (TerminalBlock shows a failed exit). */
  failed?: boolean;
  icon: LucideIcon;
  /** Optional detail body rendered under the step inside the panel. */
  body?: string;
}

export interface TimelineStat {
  file: string;
  added?: number;
  removed?: number;
}

export interface ToolTimelineProps {
  steps: readonly TimelineStep[];
  visibleSteps: number;
  streaming: boolean;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  restingLabel: string;
  activeLabel: string;
  stats: TimelineStat[];
  className?: string;
}

const stepRowClass =
  "text-muted-foreground flex items-center gap-1.5 text-[13px] leading-5";

function TimelineStepRow({
  step,
  active,
  index,
}: {
  step: TimelineStep;
  active: boolean;
  index: number;
}) {
  const [bodyOpen, setBodyOpen] = useState(false);
  const Icon = step.icon;
  const running = step.running ?? active;
  const terminalLines = step.output
    ? step.output.replace(/\r\n?/g, "\n").split("\n")
    : [];
  if (terminalLines.length > 0 && terminalLines[terminalLines.length - 1] === "") {
    terminalLines.pop();
  }

  const content = (
    <>
      <Icon className="text-muted-foreground size-3.5 shrink-0" />
      <ShimmerLabel
        active={active}
        className="relative inline-block leading-none"
      >
        {step.verb}
      </ShimmerLabel>
      {step.chip ? (
        <span
          title={step.command || step.chip}
          className="bg-foreground/[0.06] text-foreground/70 inline-block max-w-[360px] truncate rounded-md px-1.5 py-0.5 font-mono text-[11px] align-middle"
        >
          {step.chip}
        </span>
      ) : null}
    </>
  );

  if (!step.body && !step.command && !step.diff) {
    return (
      <div
        key={step.id ? `id:${step.id}` : index}
        className="fade-in slide-in-from-bottom-1 animate-in fill-mode-both flex flex-col gap-1.5 duration-300 motion-reduce:animate-none"
      >
        <div className={stepRowClass}>{content}</div>
      </div>
    );
  }

  return (
    <Collapsible
      data-slot="timeline-step"
      open={bodyOpen}
      onOpenChange={setBodyOpen}
      className="fade-in slide-in-from-bottom-1 animate-in fill-mode-both flex flex-col gap-2 duration-300 motion-reduce:animate-none"
    >
      <CollapsibleTrigger
        className={cn(
          stepRowClass,
          "group/step hover:text-foreground/90 focus-visible:ring-foreground/20 w-fit rounded-md p-0 text-left transition-colors outline-none focus-visible:ring-1",
        )}
      >
        {content}
        <ChevronRightIcon className="size-3 shrink-0 opacity-50 transition-transform duration-200 group-data-open/step:rotate-90 group-data-panel-open/step:rotate-90 motion-reduce:transition-none" />
      </CollapsibleTrigger>
      <CollapsibleContent className={cn(collapsePanel, "outline-none")}>
        {step.command ? (
          <div className="ms-5">
            <TerminalBlock
              command={step.command}
              lines={terminalLines}
              visibleCount={terminalLines.length}
              done={!running}
              exitCode={step.failed ? 1 : 0}
              maxCollapsedLines={running ? undefined : 10}
              className="max-w-none rounded-xl"
            />
          </div>
        ) : step.diff ? (
          <div className="ms-5">
            <CodeDiff
              filename={step.diff.file || step.chip || ""}
              additions={step.diff.additions}
              deletions={step.diff.deletions}
              lines={step.diff.lines}
              cycle={index}
              className="max-w-none rounded-xl"
            />
          </div>
        ) : (
          <div className="bg-foreground/[0.035] text-muted-foreground ms-5 max-h-64 overflow-y-auto rounded-lg px-2 py-1.5 text-[12px] leading-relaxed whitespace-pre-wrap">
            {step.body}
          </div>
        )}
      </CollapsibleContent>
    </Collapsible>
  );
}

export function ToolTimeline({
  steps,
  visibleSteps,
  streaming,
  open,
  onOpenChange,
  restingLabel,
  activeLabel,
  stats,
  className,
}: ToolTimelineProps) {
  const content = (
    <div className="flex flex-col gap-1.5 ps-4 pt-1.5">
      {take(steps, visibleSteps).map((step, index, shown) => {
        const active = streaming && index === shown.length - 1;
        return (
          <TimelineStepRow
            key={step.id ? `id:${step.id}` : index}
            step={step}
            active={active}
            index={index}
          />
        );
      })}
      {stats.length > 0 && (
        <div className="flex flex-wrap gap-1.5 pt-1">
          {stats.map((stat) => (
            <span
              key={stat.file}
              className="bg-foreground/[0.06] text-foreground/70 inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 font-mono text-[11px]"
            >
              <span>{stat.file}</span>
              {stat.added !== undefined && (
                <span className="text-emerald-600 dark:text-emerald-400">
                  +{stat.added}
                </span>
              )}
              {stat.removed !== undefined && (
                <span className="text-red-600 dark:text-red-400">
                  −{stat.removed}
                </span>
              )}
            </span>
          ))}
        </div>
      )}
    </div>
  );

  return (
    <Collapsible
      data-slot="tool-timeline"
      open={open}
      onOpenChange={onOpenChange}
      className={cn("w-full max-w-sm", className)}
    >
      <CollapsibleTrigger className="group/trigger text-muted-foreground hover:text-foreground/90 flex min-w-0 items-center gap-1.5 rounded-md py-0.5 text-[13px] leading-5 font-medium transition-colors outline-none">
        <ChevronRightIcon className="size-3.5 shrink-0 opacity-60 transition-transform duration-200 ease-[cubic-bezier(0.32,0.72,0,1)] group-data-open/trigger:rotate-90 group-data-panel-open/trigger:rotate-90 motion-reduce:transition-none" />
        <SwapLabel
          active={streaming ? 0 : 1}
          className="text-start tabular-nums"
        >
          <ShimmerLabel
            active={streaming}
            className="relative inline-block leading-none"
          >
            {activeLabel}
          </ShimmerLabel>
          {restingLabel}
        </SwapLabel>
      </CollapsibleTrigger>
      <CollapsibleContent className={cn(collapsePanel, "outline-none")}>
        {content}
      </CollapsibleContent>
    </Collapsible>
  );
}
