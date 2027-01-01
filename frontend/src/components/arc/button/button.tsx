"use client";

import { forwardRef, type ComponentProps } from "react";
import styles from "./button.module.css";

export interface ArcButtonProps extends ComponentProps<"button"> {
  variant?: "secondary" | "primary" | "ghost";
  /** Fill the available width while keeping the same material and height. */
  block?: boolean;
}

/** Arc UI button. Compact surface, border overlay, press feedback. */
export const ArcButton = forwardRef<HTMLButtonElement, ArcButtonProps>(
  function ArcButton(
    { variant = "secondary", block = false, className, type = "button", ...props },
    ref,
  ) {
    return (
      <button
        ref={ref}
        type={type}
        data-variant={variant}
        className={[styles.root, block ? styles.block : "", className]
          .filter(Boolean)
          .join(" ")}
        {...props}
      />
    );
  },
);
