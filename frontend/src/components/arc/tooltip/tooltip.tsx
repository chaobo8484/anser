"use client";

import { Tooltip as TooltipPrimitive } from "@base-ui/react/tooltip";
import type { ReactElement, ReactNode } from "react";
import styles from "./tooltip.module.css";

/**
 * Arc-style tooltip.
 *
 * Shared provider groups consecutive tooltips so the second hover opens
 * immediately instead of replaying the initial delay. The popup floats above
 * the trigger with the same panel material and border as the app's menus.
 */
export function ArcTooltipProvider({
  children,
  delay = 350,
  closeDelay = 80,
}: {
  children: ReactNode;
  delay?: number;
  closeDelay?: number;
}) {
  return (
    <TooltipPrimitive.Provider delay={delay} closeDelay={closeDelay} timeout={400}>
      {children}
    </TooltipPrimitive.Provider>
  );
}

export function ArcTooltip({
  content,
  children,
  side = "top",
  sideOffset = 8,
}: {
  content?: ReactNode;
  children: ReactElement;
  side?: "top" | "bottom" | "left" | "right" | "inline-start" | "inline-end";
  sideOffset?: number;
}) {
  if (!content) return children;
  return (
    <TooltipPrimitive.Root>
      <TooltipPrimitive.Trigger render={children} />
      <TooltipPrimitive.Portal>
        <TooltipPrimitive.Positioner
          side={side}
          sideOffset={sideOffset}
          align="center"
          collisionPadding={8}
          className={styles.positioner}
        >
          <TooltipPrimitive.Popup
            role="tooltip"
            data-slot="arc-tooltip-content"
            className={styles.popup}
          >
            {content}
          </TooltipPrimitive.Popup>
        </TooltipPrimitive.Positioner>
      </TooltipPrimitive.Portal>
    </TooltipPrimitive.Root>
  );
}
