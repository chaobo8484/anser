import { useId } from 'react'

/**
 * 品牌标记：圆角方形底 + 鸟形镂空。
 *
 * 为什么用 SVG mask，而不是「画一个黑方块、再叠一条白线」：
 * 后者只是看起来像镂空，底色一旦变成渐变、半透明，或者标记落在
 * 悬停底衬上，那条白线就会露馅。mask 是真正的透明挖空，
 * 鸟形透出的是标记背后的实际内容。
 *
 * 颜色靠 currentColor 自动反转，不需要为两套主题各写一份：
 *   浅色主题 → --text 近黑，方块黑底、鸟形透出浅色页面
 *   深色主题 → --text 近白，方块白底、鸟形透出深色页面
 *
 * 尺寸由 CSS 控制（.side-logo svg / .titlebar__brand > svg），
 * 这里不写死 width/height。
 */
export default function BrandMark({ className }: { className?: string }) {
  // useId 返回形如 ":r1:" 的字符串，冒号在 url(#...) 里会被当成选择器语法，
  // 去掉更稳妥。同一页面挂两份标记时也不会撞 id。
  const maskId = `wg-brand-${useId().replace(/:/g, '')}`

  return (
    <svg viewBox="0 0 24 24" fill="none" aria-hidden="true" className={className}>
      <mask id={maskId} maskUnits="userSpaceOnUse" x="0" y="0" width="24" height="24">
        {/* mask 里白 = 保留，黑 = 挖掉 */}
        <rect x="0" y="0" width="24" height="24" rx="6.5" fill="#fff" />
        {/*
          鸟形路径原本是 20×20 画布里的一条细线（bbox x 4..22、y 8..15，
          中心 (13, 11.5)）。放进 24 的方块要放大并重新居中：
            scale 0.8  → 加上描边后的墨迹约 17 宽、10 高，四周留 3.5 的边
            translate(1.6 2.8) → 把中心挪到 (12, 12)
          strokeWidth 3.2 是换算回实际像素后的值：
            3.2 × 0.8(缩放) × 18/24(显示尺寸) ≈ 1.9px，
          比导航图标的 1.6 略粗，因为实心底上的镂空线条要更重才看得清。
        */}
        <path
          d="M4 15c2.2 0 3.5-1.3 4.5-3.2C9.6 9.4 11.2 8 13.5 8c2.6 0 4 1.7 4.5 4 .4 1.8 1.3 3 3 3"
          transform="translate(1.6 2.8) scale(0.8)"
          fill="none"
          stroke="#000"
          strokeWidth="3.2"
          strokeLinecap="round"
        />
      </mask>
      <rect
        x="0"
        y="0"
        width="24"
        height="24"
        rx="6.5"
        fill="currentColor"
        mask={`url(#${maskId})`}
      />
    </svg>
  )
}
