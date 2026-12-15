/* Injecting a component's CSS once, in both React 18 and React 19.
 *
 * The primitives used to carry `<style href="ui-badge" precedence="default">`.
 * That is React 19's style-hoisting API: it lifts the tag into <head> and
 * de-duplicates it by `href`, no matter how many badges render.
 *
 * React 18 has neither half of that. It passes `href` and `precedence` through
 * to the DOM as plain attributes (where the browser ignores them), and it
 * renders the tag in place — so every instance emits its own copy of the same
 * rules. A crew of eight cards means eight copies of the avatar stylesheet in
 * the body.
 *
 * This module gives both versions the same behaviour: one <style> per id, in
 * <head>, created at most once per page.
 *
 * It is called at module scope, right after the CSS string, so the rules are in
 * the document before the first render — no flash of unstyled component. On the
 * server `document` does not exist and the call is a no-op; the module loads
 * again in the browser, where it does run.
 */

const injected = new Set<string>();

export function injectCss(id: string, css: string): void {
  if (typeof document === "undefined") return;
  if (injected.has(id)) return;
  injected.add(id);

  /* A second copy of the module (two bundles on one page, or a hot reload that
     re-evaluated it) would have an empty set but find the tag already there. */
  if (document.querySelector(`style[data-ui-css="${id}"]`)) return;

  const el = document.createElement("style");
  el.setAttribute("data-ui-css", id);
  el.textContent = css;
  document.head.appendChild(el);
}
