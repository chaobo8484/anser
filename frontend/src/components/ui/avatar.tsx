/**
 * 头像：一个带身份感的圆形标记。
 *
 * 这个文件在引入 assistant-ui elements 时被 shadcn 的通用 Avatar
 * 覆盖过 —— 那个版本只有 image/fallback 两个部件，没有本项目需要的
 * 「按 id 生成图案」能力。这里按 agent-crew 的实际用法重建。
 *
 * 设计要点：
 *   - 不加载远程图片。crew 的 agent 没有真实头像，而拉外链会泄露
 *     使用情况、也会让卡片在离线时变成一片空白。
 *   - 图案由 seed 决定，所以同一个 agent 每次渲染都是同一个样子 ——
 *     这是识别性的来源，不是装饰。
 *   - working 时外圈有一道缓慢旋转的弧，表示「它在跑」。
 */

import { useMemo } from "react";

export type AvatarKind = "agent" | "user" | "model";

export interface AvatarProps {
  /** 决定了图案的生成方式。 */
  kind?: AvatarKind;
  /** 决定图案的字符串。同一个 seed 永远得到同一个图案。 */
  seed?: string;
  /** 用于取首字母，以及无障碍标签。 */
  name?: string;
  /** 显式指定主色。不给就按 seed 派生。 */
  color?: string;
  /** 运行中：外圈显示旋转弧。 */
  working?: boolean;
  /** 直径（px）。 */
  size?: number;
  className?: string;
  "aria-hidden"?: boolean;
  "aria-label"?: string;
}

/** 从字符串算一个稳定的 32 位哈希。 */
function hash(s: string): number {
  let h = 2166136261;
  for (let i = 0; i < s.length; i++) {
    h ^= s.charCodeAt(i);
    h = Math.imul(h, 16777619);
  }
  return h >>> 0;
}

/** 由哈希取色相。限制在饱和度较高的区间，避免灰扑扑的头像。 */
function hueOf(seed: string): number {
  return hash(seed) % 360;
}

/**
 * 生成图案的若干圆点。
 *
 * 用圆点而不是像素块：在 32px 的尺寸下，圆点比方块更不容易糊成一团，
 * 而且和卡片的圆角语言一致。
 */
function dotsOf(seed: string, count: number): { x: number; y: number; r: number }[] {
  const h = hash(seed);
  const out: { x: number; y: number; r: number }[] = [];
  for (let i = 0; i < count; i++) {
    // 每一维都从哈希的不同位置取，避免出现规律性图案。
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
        // 字号跟着直径走，否则小尺寸下首字母会顶满整个圆。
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

      {/* 首字母叠在图案上。图案已经足够淡，所以文字仍然清楚。 */}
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
/* 附件缩略图用的最小 Avatar 部件                                      */
/* ------------------------------------------------------------------ */

/* assistant-ui 的附件组件按 shadcn 的 Avatar 三件套写（Root/Image/
   Fallback）。本项目不用 radix，所以这里用纯 React 实现同样的语义：
   Image 加载失败时由 Fallback 顶上。

   这和上面的 <Avatar> 不是一回事：那个是「按 seed 生成图案」的身份
   标记，这个是「有图显示图、没图显示字」的通用缩略图。两者共用一个
   文件只是因为都叫 avatar。 */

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
