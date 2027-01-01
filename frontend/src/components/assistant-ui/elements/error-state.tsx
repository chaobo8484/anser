"use client";

import { CircleAlertIcon, RefreshCwIcon } from "lucide-react";
import type { ComponentPropsWithRef } from "react";
import { cn } from "@/lib/utils";

/** Strips internal protocol prefixes (such as acp:) from user-visible error details. */
export function sanitizeErrorDetail(detail: string): string {
  return detail.replace(/\bacp:\s*/gi, "").trim();
}

export type ErrorStateProps = Omit<ComponentPropsWithRef<"div">, "role"> & {
  /** Short title stating which step failed. */
  title: string;
  /** Specific error details. */
  detail: string;
  /** Switches to a single-line status while retrying, hiding title, details, and retry button. */
  retrying: boolean;
  /** Retry callback; the retry button is hidden when not provided. */
  onRetry?: () => void;
  retryLabel?: string;
  retryingLabel?: string;
};

/**
 * Error state: a quiet but clear failure banner with an optional retry action.
 */
export function ErrorState({
  title,
  detail,
  retrying,
  onRetry,
  retryLabel = "Retry",
  retryingLabel = "Retrying",
  className,
  ...props
}: ErrorStateProps) {
  if (retrying) {
    return (
      <div
        key="retrying"
        data-slot="error-state"
        role="status"
        className={cn(
          "flex items-center gap-2.5 rounded-2xl bg-red-500/[0.06] px-4 py-3 text-sm text-red-600 animate-in fade-in duration-300 motion-reduce:animate-none dark:bg-red-500/10 dark:text-red-400",
          className,
        )}
        {...props}
      >
        <RefreshCwIcon className="size-4 shrink-0 animate-spin motion-reduce:animate-none" />
        <span className="shimmer font-medium">{retryingLabel}</span>
      </div>
    );
  }

  return (
    <div
      key="error"
      data-slot="error-state"
      role="alert"
      className={cn(
        "flex items-start gap-2.5 rounded-2xl bg-red-500/[0.06] px-4 py-3 text-sm animate-in fade-in duration-300 motion-reduce:animate-none dark:bg-red-500/10",
        className,
      )}
      {...props}
    >
      <CircleAlertIcon className="mt-0.5 size-4 shrink-0 text-red-500/80" />
      <div className="min-w-0 flex-1">
        <p className="m-0 font-medium text-red-600 dark:text-red-400">{title}</p>
        <p className="mt-0.5 mb-0 whitespace-pre-wrap break-words text-xs leading-relaxed text-red-600/75 dark:text-red-400/75">
          {sanitizeErrorDetail(detail)}
        </p>
      </div>
      {onRetry ? (
        <button
          type="button"
          onClick={onRetry}
          className="ms-auto flex shrink-0 items-center gap-1.5 rounded-full px-3 py-1 text-xs font-medium text-red-600 transition-colors hover:bg-red-500/10 active:scale-[0.96] motion-reduce:transition-none dark:text-red-400"
        >
          <RefreshCwIcon className="size-3" />
          {retryLabel}
        </button>
      ) : null}
    </div>
  );
}
