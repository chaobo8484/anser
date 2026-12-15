// 诊断字体/颜色异常。
//
// 假设：Tailwind 的 utilities 里带了大量重置和默认值，而我只排除了
// preflight。但 @theme inline 的映射和 CSS 变量的解析顺序仍可能
// 覆盖项目原有的 --text / --muted 等变量，导致文字颜色或字号跑偏。
//
// 这个脚本对比「对话页」和「crew 页」的实际计算样式，把差异摊开。

const port = process.argv[2] || "9333";

const list = await (await fetch(`http://127.0.0.1:${port}/json/list`)).json();
const page = list.find((x) => x.type === "page");
if (!page) {
  console.error("找不到页面");
  process.exit(1);
}

const ws = new WebSocket(page.webSocketDebuggerUrl);
let seq = 0;
const pending = new Map();
const send = (method, params = {}) =>
  new Promise((resolve) => {
    const id = ++seq;
    pending.set(id, resolve);
    ws.send(JSON.stringify({ id, method, params }));
  });

ws.addEventListener("message", (ev) => {
  const m = JSON.parse(ev.data);
  if (m.id && pending.has(m.id)) {
    pending.get(m.id)(m.result);
    pending.delete(m.id);
  }
});

await new Promise((r) => ws.addEventListener("open", r, { once: true }));

const ev = async (expression) =>
  (await send("Runtime.evaluate", { expression, returnByValue: true, awaitPromise: true }))
    .result?.value;

const switchTo = async (re) => {
  await ev(`
(() => {
  const els = Array.from(document.querySelectorAll('button, a, [role=tab], li'));
  const t = els.find(e => ${re}.test(e.textContent || ''));
  if (t) { t.click(); return true; }
  return false;
})()
`);
  await new Promise((r) => setTimeout(r, 900));
};

const readVars = `
(() => {
  const root = document.documentElement;
  const cs = getComputedStyle(root);
  const names = ['--bg','--text','--muted','--border','--line','--accent','--panel',
                 '--fg-2','--ui-scale','--color-background','--color-foreground',
                 '--color-muted-foreground','--color-border'];
  const out = {};
  for (const n of names) out[n] = cs.getPropertyValue(n).trim();
  return out;
})()
`;

const sampleBody = `
(() => {
  const pick = (sel) => {
    const el = document.querySelector(sel);
    if (!el) return null;
    const s = getComputedStyle(el);
    const b = el.getBoundingClientRect();
    return {
      fontSize: s.fontSize,
      color: s.color,
      background: s.backgroundColor,
      fontFamily: s.fontFamily.slice(0, 40),
      w: Math.round(b.width),
      h: Math.round(b.height),
    };
  };
  return {
    body: pick('body'),
    html: pick('html'),
    shell: pick('.chat-shell'),
    welcomeH2: pick('.chat-shell__welcome h2'),
    welcomeP: pick('.chat-shell__welcome p'),
    agentLabel: pick('.chat-shell__agent-label'),
    input: pick('.aui-composer-input') || pick('textarea'),
    sendBtn: pick('.aui-composer-send'),
  };
})()
`;

// 1) 对话页
await switchTo("/对话|chat/i");
const chatVars = await ev(readVars);
const chatStyles = await ev(sampleBody);

// 2) crew 页
await switchTo("/crew|编排|代理/i");
const crewVars = await ev(readVars);
const crewStyles = await ev(`
(() => {
  const pick = (sel) => {
    const el = document.querySelector(sel);
    if (!el) return null;
    const s = getComputedStyle(el);
    const b = el.getBoundingClientRect();
    return {
      fontSize: s.fontSize,
      color: s.color,
      background: s.backgroundColor,
      w: Math.round(b.width),
      h: Math.round(b.height),
    };
  };
  return {
    body: pick('body'),
    lead: pick('.crew-lead'),
    cardName: pick('.crew-lead .crew-card__name') || pick('.crew-lead *'),
  };
})()
`);

ws.close();

// 只报告「有差异」的变量，避免刷屏
const diff = {};
for (const k of Object.keys(chatVars)) {
  if (chatVars[k] !== crewVars[k]) {
    diff[k] = { chat: chatVars[k], crew: crewVars[k] };
  }
}

console.log(
  JSON.stringify(
    {
      varsDiff: diff,
      chatStyles,
      crewStyles,
    },
    null,
    2,
  ),
);
