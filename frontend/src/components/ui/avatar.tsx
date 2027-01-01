/**
 * Avatar: a circular mark with identity.
 *
 * Rebuilt for agent-crew's actual usage: a generic image/fallback avatar has no
 * ability to generate a pattern from an id.
 *
 * Design points:
 *   - No remote images are loaded. Crew agents have no real avatars, and
 *     fetching external URLs would leak usage and leave cards blank offline.
 *   - The pattern is determined by a seed, so the same agent always renders
 *     the same way — this is the source of recognizability, not decoration.
 *   - While working, a slowly rotating arc on the outer ring means "it is running".
 */

import { useMemo } from "react";

export type AvatarKind = "agent" | "user" | "model";

export interface AvatarProps {
  /** Determines how the pattern is generated. */
  kind?: AvatarKind;
  /** String that determines the pattern. The same seed always yields the same pattern. */
  seed?: string;
  /** Used for the initial letter and the accessible label. */
  name?: string;
  /** Explicit primary color. When omitted, it is derived from the seed. */
  color?: string;
  /** Running: shows a rotating arc on the outer ring. */
  working?: boolean;
  /** Diameter (px). */
  size?: number;
  className?: string;
  "aria-hidden"?: boolean;
  "aria-label"?: string;
}

/** Compute a stable 32-bit hash from a string. */
function hash(s: string): number {
  let h = 2166136261;
  for (let i = 0; i < s.length; i++) {
    h ^= s.charCodeAt(i);
    h = Math.imul(h, 16777619);
  }
  return h >>> 0;
}

/** Derive the hue from the hash. Kept in a high-saturation range to avoid dull avatars. */
function hueOf(seed: string): number {
  return hash(seed) % 360;
}

/**
 * Generate the dots of the pattern.
 *
 * Dots instead of pixel blocks: at 32px, dots blur together less than squares,
 * and they match the card's rounded-corner language.
 */
function dotsOf(seed: string, count: number): { x: number; y: number; r: number }[] {
  const h = hash(seed);
  const out: { x: number; y: number; r: number }[] = [];
  for (let i = 0; i < count; i++) {
    // Each dimension reads a different part of the hash to avoid regular patterns.
    const a = (h >> (i * 3)) & 0xff;
    const b = (h >> (i * 5 + 1)) & 0xff;
    const c = (h >> (i * 7 + 2)) & 0xff;
    out.push({
      x: 6 + (a / 255) * 20,
      y: 6 + (b / 255) * 20,
      r: 1.4 + (c / 255) * 2.2,
    });
  }
  return out;
}

export function Avatar({
  kind = "agent",
  seed = "",
  name = "",
  color,
  working = false,
  size = 32,
  className = "",
  ...rest
}: AvatarProps) {
  const key = seed || name || kind;
  const hue = hueOf(key);
  const fill = color ?? `hsl(${hue} 62% 52%)`;
  const soft = `hsl(${hue} 62% 52% / 0.16)`;

  const dots = useMemo(() => dotsOf(key, 4), [key]);
  const initial = (name || "?").trim().charAt(0).toUpperCase();

  return (
    <span
      className={`ui-avatar${className ? " " + className : ""}`}
      style={{
        width: size,
        height: size,
        background: soft,
        color: fill,
        // Font size scales with diameter; otherwise the initial fills the whole circle at small sizes.
        fontSize: Math.round(size * 0.42),
      }}
      {...rest}
    >
      <svg
        viewBox="0 0 32 32"
        width={size}
        height={size}
        aria-hidden="true"
        className="ui-avatar__pattern"
      >
        {dots.map((d, i) => (
          <circle key={i} cx={d.x} cy={d.y} r={d.r} fill={fill} opacity={0.55} />
        ))}
      </svg>

      {/* The initial sits over the pattern. The pattern is faint enough that the text stays clear. */}
      <span className="ui-avatar__initial">{initial}</span>

      {working ? (
        <svg
          viewBox="0 0 32 32"
          width={size}
          height={size}
          aria-hidden="true"
          className="ui-avatar__ring"
        >
          <circle
            cx="16"
            cy="16"
            r="15"
            fill="none"
            stroke={fill}
            strokeWidth="1.6"
            strokeLinecap="round"
            strokeDasharray="22 72"
          />
        </svg>
      ) : null}
    </span>
  );
}

/* ------------------------------------------------------------------ */
/* Minimal Avatar pieces for attachment thumbnails           */
/* ------------------------------------------------------------------ */

/* Attachment components expect the Root/Image/Fallback trio. This project
   does not use radix, so these are implemented in pure React with the same
   semantics: Fallback takes over when Image fails to load.

   This is different from <Avatar> above: that is an identity mark whose
   pattern is generated from a seed; this is a generic thumbnail that shows
   the image when available and text otherwise. They share a file only
   because both are called avatar. */

export function AvatarImage({
  src,
  alt = "",
  className = "",
  onError,
}: {
  src?: string;
  alt?: string;
  className?: string;
  onError?: () => void;
}) {
  return (
    <img
      src={src}
      alt={alt}
      className={`ui-avatar__img${className ? " " + className : ""}`}
      onError={onError}
      loading="lazy"
      decoding="async"
    />
  );
}

export function AvatarFallback({
  children,
  className = "",
}: {
  children?: React.ReactNode;
  className?: string;
}) {
  return (
    <span className={`ui-avatar__fallback${className ? " " + className : ""}`}>
      {children}
    </span>
  );
}
