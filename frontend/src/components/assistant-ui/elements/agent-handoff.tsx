"use client";

import { useState, type ComponentProps, type ReactNode } from "react";
import { ArrowRightIcon, ChevronRightIcon, BotIcon } from "lucide-react";
import { cn } from "@/lib/utils";
import { collapsePanel, field, mono } from "./surfaces";
import {
  CollapsibleRoot as Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "./collapsible-root";
import { ToolTimeline, type TimelineStep } from "./tool-timeline";

/**
 * Agent handoff.
 *
 * Represents a handoff of control from one agent to another: who hands off,
 * who takes over, the reason, and the carried-over context. The component is
 * purely presentational and does not listen for events.
 *
 * The handoff reason collapses with the same style as the "tool timeline",
 * and the trigger label reads "handoff info". fromIcon / toIcon let callers
 * supply each agent's own brand icon; otherwise a robot icon is used.
 */
export function AgentHandoff({
  from,
  to,
  reason,
  carried,
  settled,
  fromIcon,
  toIcon,
  steps,
  streaming = false,
  timelineLabel,
  activeLabel = "执行中",
  className,
  ...props
}: Omit<
  ComponentProps<"div">,
  "children" | "from" | "to" | "reason" | "carried" | "settled"
> & {
  from: string;
  to: string;
  reason: string;
  carried: readonly string[];
  settled: boolean;
  fromIcon?: ReactNode;
  toIcon?: ReactNode;
  /** Full tool timeline of the sender; when set, the expanded area is rendered by ToolTimeline with the handoff info as one step. */
  steps?: readonly TimelineStep[];
  streaming?: boolean;
  timelineLabel?: string;
  activeLabel?: string;
}) {
  const [open, setOpen] = useState(false);
  const [timelineOpen, setTimelineOpen] = useState(false);
  const [reasonOpen, setReasonOpen] = useState(false);
  const hasDetails = Boolean((steps && steps.length > 0) || reason);

  return (
    <Collapsible
      open={open}
      onOpenChange={setOpen}
      data-slot="agent-handoff"
      className={cn("flex w-full max-w-sm flex-col gap-2", className)}
      {...props}
    >
      <CollapsibleTrigger className="flex w-fit cursor-pointer items-center gap-2 rounded-full text-left outline-none">
        <span
          className={cn(
            field,
            "text-muted-foreground flex items-center gap-1.5 rounded-full px-2.5 py-1 text-xs transition-opacity duration-500",
            settled && "opacity-45",
          )}
        >
          {fromIcon ?? <BotIcon className="size-3" />}
          {from}
        </span>

        <ArrowRightIcon
          className={cn(
            "size-3.5 shrink-0 transition-colors duration-500",
            settled
              ? "text-muted-foreground"
              : "text-blue-500 dark:text-blue-400",
          )}
        />

        <span
          className={cn(
            "flex items-center gap-1.5 rounded-full px-2.5 py-1 text-xs transition-colors duration-500",
            settled
              ? cn(field, "text-foreground/80")
              : "bg-blue-500/12 text-blue-700 dark:bg-blue-400/15 dark:text-blue-300",
          )}
        >
          {toIcon ?? <BotIcon className="size-3" />}
          {to}
        </span>
        {hasDetails ? (
          <ChevronRightIcon
            className={cn(
              "size-3.5 shrink-0 opacity-50 transition-transform duration-200",
              open && "rotate-90",
            )}
          />
        ) : null}
      </CollapsibleTrigger>

      {hasDetails ? (
        <CollapsibleContent className={cn(collapsePanel, "w-full outline-none")}>
          <div className="flex w-full flex-col gap-2">
            {steps && steps.length > 0 ? (
              <ToolTimeline
                className="crew-handoff-timeline max-w-none"
                steps={steps}
                visibleSteps={steps.length}
                streaming={streaming}
                open={timelineOpen}
                onOpenChange={setTimelineOpen}
                restingLabel={timelineLabel ?? `${steps.length} 个步骤`}
                activeLabel={activeLabel}
                stats={[]}
              />
            ) : null}
            {reason ? (
              <Collapsible
                open={reasonOpen}
                onOpenChange={setReasonOpen}
                className="w-full"
              >
                <CollapsibleTrigger className="group/trigger text-muted-foreground hover:text-foreground/90 flex items-center gap-1.5 rounded-md py-1 text-[13.5px] transition-colors outline-none">
                  <ChevronRightIcon className="size-3.5 shrink-0 opacity-60 transition-transform duration-200 ease-[cubic-bezier(0.32,0.72,0,1)] group-data-open/trigger:rotate-90 group-data-panel-open/trigger:rotate-90 motion-reduce:transition-none" />
                  <span className="text-start tabular-nums">交接信息</span>
                </CollapsibleTrigger>
                <CollapsibleContent className={cn(collapsePanel, "outline-none")}>
                  <div className="bg-foreground/[0.035] text-muted-foreground ms-5 rounded-lg px-2.5 py-2 text-[12.5px] leading-relaxed whitespace-pre-wrap">
                    {reason}
                  </div>
                </CollapsibleContent>
              </Collapsible>
            ) : null}
          </div>
        </CollapsibleContent>
      ) : null}

      {carried.length > 0 && (
        <div className="flex flex-col gap-1">
          <span className={cn(mono, "text-muted-foreground")}>
            carried over
          </span>
          {carried.map((item) => (
            <span
              key={item}
              className="text-foreground/60 border-foreground/12 border-s ps-2.5 text-xs leading-relaxed"
            >
              {item}
            </span>
          ))}
        </div>
      )}
    </Collapsible>
  );
}
