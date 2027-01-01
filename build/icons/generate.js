const fs = require('fs');
const path = require('path');

const root = path.resolve(__dirname, '..', '..');
const outDir = __dirname;

const birdD =
  'M4 15c2.2 0 3.5-1.3 4.5-3.2C9.6 9.4 11.2 8 13.5 8c2.6 0 4 1.7 4.5 4 .4 1.8 1.3 3 3 3';

// Three optical masters. Small sizes get a slightly larger bird and heavier
// stroke so the silhouette stays legible at 16-24px. Large sizes keep the
// exact geometry of build/appicon.svg.
const masters = {
  small: { transform: 'translate(1.3 2.6) scale(0.86)', stroke: 3.1 },
  medium: { transform: 'translate(1.45 2.7) scale(0.83)', stroke: 3.2 },
  large: { transform: 'translate(1.6 2.8) scale(0.8)', stroke: 3.2 },
};

function sizeTier(size) {
  if (size <= 24) return 'small';
  if (size <= 48) return 'medium';
  return 'large';
}

function svgFor(size) {
  const m = masters[sizeTier(size)];
  return `<svg xmlns="http://www.w3.org/2000/svg" width="${size}" height="${size}" viewBox="0 0 24 24" fill="none" role="img" aria-label="Anser">
  <title>Anser</title>
  <rect x="0" y="0" width="24" height="24" rx="6.5" fill="#f4f4f5"/>
  <path d="${birdD}" transform="${m.transform}" fill="none" stroke="#18181b" stroke-width="${m.stroke}" stroke-linecap="round"/>
</svg>
`;
}

const sizes = [16, 20, 24, 32, 40, 48, 64, 128, 256, 512, 1024];
for (const size of sizes) {
  fs.writeFileSync(path.join(outDir, `anser-${size}.svg`), svgFor(size), 'utf8');
}

// Browser favicon: small-optimised master so the bird stays legible at 16px,
// served from Vite's public dir.
fs.mkdirSync(path.join(root, 'frontend', 'public'), { recursive: true });
fs.writeFileSync(
  path.join(root, 'frontend', 'public', 'favicon.svg'),
  svgFor(16),
  'utf8',
);

// Preview sheet: native-size previews on light/dark surfaces plus large
// renders for checking optical weight at each tier.
const previewCards = sizes
  .map((size) => {
    const display = size > 128 ? Math.round(size / 4) : size;
    return `      <figure class="card" data-tier="${sizeTier(size)}">
        <img src="./anser-${size}.svg" width="${display}" height="${display}" alt="Anser ${size}px" />
        <figcaption>${size}px<small>${sizeTier(size)}</small></figcaption>
      </figure>`;
  })
  .join('\n');

const previewHtml = `<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="UTF-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1.0" />
  <title>Anser icon previews</title>
  <style>
    :root { color-scheme: light dark; font-family: ui-sans-serif, system-ui, sans-serif; }
    body { margin: 0; padding: 28px; background: #fafafa; color: #18181b; }
    @media (prefers-color-scheme: dark) { body { background: #111113; color: #f4f4f5; } }
    h1 { font-size: 16px; font-weight: 600; margin: 0 0 6px; }
    p { margin: 0 0 22px; font-size: 12px; opacity: .62; }
    .group { margin-bottom: 24px; }
    .group h2 { font-size: 12px; font-weight: 600; margin: 0 0 12px; opacity: .72; }
    .row { display: flex; flex-wrap: wrap; align-items: flex-end; gap: 18px; }
    .card { margin: 0; display: flex; flex-direction: column; align-items: center; gap: 8px; }
    .card img { display: block; }
    .tile { padding: 14px; border-radius: 12px; border: 1px solid rgb(0 0 0 / .08); background: #fff; }
    .tile.dark { border-color: rgb(255 255 255 / .12); background: #18181b; }
    figcaption { font-size: 11px; opacity: .68; display: flex; flex-direction: column; align-items: center; gap: 2px; }
    figcaption small { font-size: 10px; opacity: .7; text-transform: uppercase; letter-spacing: .06em; }
  </style>
</head>
<body>
  <h1>Anser icon — size-optimised SVG previews</h1>
  <p>Small (≤24px), medium (32–48px), large (64px+) masters. Regenerate with <code>node build/icons/generate.js</code>.</p>
  <section class="group">
    <h2>Light surface · native size</h2>
    <div class="row tile">${sizes.map((size) => `<img src="./anser-${size}.svg" width="${size}" height="${size}" alt="Anser ${size}px" />`).join('\n      ')}</div>
  </section>
  <section class="group">
    <h2>Dark surface · native size</h2>
    <div class="row tile dark">${sizes.map((size) => `<img src="./anser-${size}.svg" width="${size}" height="${size}" alt="Anser ${size}px" />`).join('\n      ')}</div>
  </section>
  <section class="group">
    <h2>Labeled previews</h2>
    <div class="row">${previewCards}</div>
  </section>
</body>
</html>
`;
fs.writeFileSync(path.join(outDir, 'preview.html'), previewHtml, 'utf8');

console.log('wrote icons:', sizes.join(', '));
