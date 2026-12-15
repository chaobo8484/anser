// 通过 CDP 检查对话页的实际渲染状态。
//
// 为什么需要它：类型检查和构建通过只能说明「代码能编译」，
// 不能说明「界面上真的有输入框」。这套组件是 shadcn 生成的，
// 样式依赖 Tailwind 和我写的主题映射 —— 那两层任何一层错位，
// 界面都会是空的，而编译器看不出来。
//
// 用法：node scripts/probe-chat.mjs [port]

const port = process.argv[2] || "9333";

const listRes = await fetch(`http://127.0.0.1:${port}/json/list`);
const list = await listRes.json();
const page = list.find((x) => x.type === "page");
if (!page) {
  console.error("找不到页面");
  process.exit(1);
}

const ws = new WebSocket(page.webSocketDebuggerUrl);
let seq = 0;
const pending = new Map();

const send = (method, params = {}) =>
  new Promise((resolve, reject) => {
    const id = ++seq;
    pending.set(id, { resolve, reject });
    ws.send(JSON.stringify({ id, method, params }));
  });

ws.addEventListener("message", (ev) => {
  const m = JSON.parse(ev.data);
  if (m.id && pending.has(m.id)) {
    const { resolve } = pending.get(m.id);
    pending.delete(m.id);
    resolve(m.result);
  }
});

await new Promise((resolve, reject) => {
  ws.addEventListener("open", resolve, { once: true });
  ws.addEventListener("error", reject, { once: true });
});

// 收集控制台错误：样式或组件挂载失败通常在这里先出现
const errors = [];
await send("Runtime.enable");
await send("Log.enable");
ws.addEventListener("message", (ev) => {
  const m = JSON.parse(ev.data);
  if (m.method === "Runtime.exceptionThrown") {
    errors.push(m.params.exceptionDetails?.text || "exception");
  }
  if (m.method === "Log.entryAdded" && m.params.entry.level === "error") {
    errors.push(m.params.entry.text);
  }
});

const evalIn = async (expression) => {
  const r = await send("Runtime.evaluate", {
    expression,
    returnByValue: true,
    awaitPromise: true,
  });
  return r.result?.value;
};

// 先切到对话页
const clicked = await evalIn(`
(() => {
  const els = Array.from(document.querySelectorAll('button, a, [role=tab], li'));
  const target = els.find(e => /对话/.test(e.textContent || '') || /chat/i.test(e.textContent || ''));
  if (target) { target.click(); return target.textContent.trim().slice(0, 20); }
  return null;
})()
`);

await new Promise((r) => setTimeout(r, 1500));

const dom = await evalIn(`
(() => {
  const q = (s) => document.querySelector(s);
  const shell = q('.chat-shell');
  const composer = q('.aui-composer-root');
  const input = q('.aui-composer-input') || q('textarea') || q('[contenteditable=true]');
  const agentSel = q('.chat-shell__agent-select');
  const welcome = q('.chat-shell__welcome');
  const send = q('.aui-composer-send');
  const attach = q('.aui-composer-action-start') || q('.aui-composer-action-wrapper');

  // 输入框的实际尺寸：为 0 说明布局塌了
  const box = input ? input.getBoundingClientRect() : null;

  return {
    hasShell: !!shell,
    hasComposer: !!composer,
    hasInput: !!input,
    inputSize: box ? { w: Math.round(box.width), h: Math.round(box.height) } : null,
    hasSendButton: !!send,
    hasAttachArea: !!attach,
    hasAgentSelect: !!agentSel,
    agentValue: agentSel ? agentSel.value : null,
    agentOptions: agentSel ? Array.from(agentSel.options).map(o => o.text) : [],
    hasWelcome: !!welcome,
    welcomeText: welcome ? welcome.textContent.trim().slice(0, 50) : null,
    tailwindActive: (() => {
      // 检查一个 Tailwind utility 是否真的生效：
      // 给元素加 flex，看 computed display
      const d = document.createElement('div');
      d.className = 'flex';
      document.body.appendChild(d);
      const ok = getComputedStyle(d).display === 'flex';
      d.remove();
      return ok;
    })(),
  };
})()
`);

ws.close();
console.log(JSON.stringify({ clicked, dom, errors: errors.slice(0, 8) }, null, 2));
