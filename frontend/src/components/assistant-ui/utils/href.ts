/**
 * URL 安全工具。
 *
 * 这个文件在 assistant-ui 的 registry 里没有单独条目（它由包内部
 * 提供），但生成的组件按 `../utils/href` 引用它。这里补一个等价实现。
 *
 * 为什么需要它：消息里的 URL 来自模型输出，而模型输出是不可信输入。
 * 一个 `javascript:` 链接在 Markdown 里渲染成可点击的 `<a>` 之后，
 * 点一下就能执行任意脚本 —— 在桌面应用里那等于拿到本机权限。
 *
 * 三个函数的分工：
 *   - safeHref：过滤掉危险的协议，返回可用的 href 或 null
 *   - hostOf：取主机名，用于「这个链接指向哪里」的提示
 *   - canPreload：判断是否允许自动加载（图片/媒体），
 *     默认只允许同源和显式批准的 origin —— 否则一条消息里
 *     几十个外链图片会泄露阅读行为，也会拖慢渲染
 */

/** 允许的协议。其余一律视为不安全。 */
const SAFE_PROTOCOLS = new Set(["http:", "https:", "mailto:", "tel:"]);

/**
 * 把 URL 转成可以安全放进 href 的值。
 *
 * 返回 null 表示这个 URL 不该被渲染成链接。
 * 相对路径（`/foo`、`./bar`）按当前 origin 解析后也是安全的。
 */
export function safeHref(url: string | undefined | null): string | null {
  if (!url) return null;
  const trimmed = url.trim();
  if (!trimmed) return null;

  // 协议相对 URL（//example.com/x）在浏览器里会继承当前协议，
  // 按 https 处理即可。
  if (trimmed.startsWith("//")) return "https:" + trimmed;

  try {
    // 用 base 解析，让相对路径也能走同一套校验。
    const base = typeof window !== "undefined" ? window.location.href : "https://localhost/";
    const u = new URL(trimmed, base);
    if (!SAFE_PROTOCOLS.has(u.protocol)) return null;
    return u.href;
  } catch {
    // 解析不了就不给链接。宁可少一个可点的东西，
    // 也不要把原始字符串塞进 href。
    return null;
  }
}

/**
 * 取 URL 的主机名，用于展示「这个链接指向哪里」。
 *
 * 取不到时返回空字符串而不是抛错：这是个提示性信息，
 * 不该因为 URL 畸形就让整条消息渲染失败。
 */
export function hostOf(url: string | undefined | null): string {
  if (!url) return "";
  const safe = safeHref(url);
  if (!safe) return "";
  try {
    return new URL(safe).host;
  } catch {
    return "";
  }
}

/**
 * 判断某个资源是否可以自动加载。
 *
 * origins 为 undefined 表示「没有限制」—— 调用方没配置就是信任。
 * 给了列表就只允许同源和列表里的 origin。
 *
 * 为什么默认要限制：消息里的图片/媒体会自动发请求，
 * 而每个请求都会把「用户正在看这条消息」这件事告诉第三方。
 */
export function canPreload(
  url: string | undefined | null,
  origins: readonly string[] | undefined,
): boolean {
  if (!url) return false;
  if (!origins) return true;

  const safe = safeHref(url);
  if (!safe) return false;

  try {
    const u = new URL(safe);
    // 同源始终允许：那是应用自己的资源。
    if (typeof window !== "undefined" && u.origin === window.location.origin) return true;
    return origins.includes(u.origin) || origins.includes(u.host);
  } catch {
    return false;
  }
}
