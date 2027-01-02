import { useId } from 'react'

/**
 * Brand mark: rounded-square tile with a bird cutout.
 *
 * Why an SVG mask instead of "black square plus white line": the latter only fakes a
 * cutout and breaks on gradients, translucent backgrounds, or hover surfaces. A mask is a
 * real transparent cutout, so the bird reveals whatever is behind the mark.
 *
 * Color follows currentColor automatically for both themes:
 *   light theme → --text is near-black; dark tile with the light page showing through
 *   dark theme  → --text is near-white; white tile with the dark page showing through
 *
 * Sizing is controlled by CSS (.side-logo svg / .titlebar__brand > svg), so no fixed
 * width/height is set here.
 */
export default function BrandMark({ className }: { className?: string }) {
  // useId returns values such as ":r1:"; colons are selector syntax inside url(#...), so
  // strip them. Multiple marks on one page also get unique IDs.
  const maskId = `wg-brand-${useId().replace(/:/g, '')}`

  return (
    <svg viewBox="0 0 24 24" fill="none" aria-hidden="true" className={className}>
      <mask id={maskId} maskUnits="userSpaceOnUse" x="0" y="0" width="24" height="24">
        {/* In the mask, white keeps and black cuts out */}
        <rect x="0" y="0" width="24" height="24" rx="6.5" fill="#fff" />
        {/*
          The bird path originally came from a 20×20 canvas (bbox x 4..22, y 8..15,
          center (13, 11.5)). Scale and recenter it for the 24×24 tile:
            scale 0.8 + stroke yields about 17×10 ink with ~3.5 margin
            translate(1.6 2.8) moves the center to (12, 12)
          strokeWidth 3.2 is converted back to displayed pixels:
            3.2 × 0.8 (scale) × 18/24 (display size) ≈ 1.9px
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
