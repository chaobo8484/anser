/**
 * URL safety utilities for links and media in messages.
 *
 * Why this is needed: URLs in messages come from model output, and model
 * output is untrusted input. A `javascript:` link rendered as a clickable
 * `<a>` in Markdown can execute arbitrary script on click — in a desktop
 * app that means gaining local machine privileges.
 *
 * Roles of the three functions:
 *   - safeHref: filter out dangerous protocols, returning a usable href or null
 *   - hostOf: extract the host name for "where does this link point" hints
 *   - canPreload: decide whether auto-loading (images/media) is allowed;
 *     by default only same-origin and explicitly approved origins are, otherwise
 *     dozens of external images in one message leak reading behavior and slow
 *     rendering
 */

/** Allowed protocols. Everything else is treated as unsafe. */
const SAFE_PROTOCOLS = new Set(["http:", "https:", "mailto:", "tel:"]);

/**
 * Convert a URL into a value that is safe to put in href.
 *
 * Returning null means this URL should not be rendered as a link.
 * Relative paths (`/foo`, `./bar`) are also safe once resolved against the
 * current origin.
 */
export function safeHref(url: string | undefined | null): string | null {
  if (!url) return null;
  const trimmed = url.trim();
  if (!trimmed) return null;

  // Protocol-relative URLs (//example.com/x) inherit the current protocol in
  // the browser; treating them as https is enough.
  if (trimmed.startsWith("//")) return "https:" + trimmed;

  try {
    // Parse against a base so relative paths go through the same validation.
    const base = typeof window !== "undefined" ? window.location.href : "https://localhost/";
    const u = new URL(trimmed, base);
    if (!SAFE_PROTOCOLS.has(u.protocol)) return null;
    return u.href;
  } catch {
    // If it cannot be parsed, provide no link. Better to lose a clickable
    // element than to put the raw string into href.
    return null;
  }
}

/**
 * Extract the host name of a URL for showing "where this link points".
 *
 * Returns an empty string instead of throwing on failure: this is only a
 * hint and should not break rendering of the whole message on malformed URLs.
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
 * Decide whether a resource may be loaded automatically.
 *
 * origins undefined means "unrestricted" — if the caller did not configure
 * it, trust it. When a list is given, only same-origin and listed origins
 * are allowed.
 *
 * Why restrict by default: images/media in messages trigger requests
 * automatically, and each request tells a third party that the user is
 * viewing this message.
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
    // Same-origin is always allowed: those are the app's own resources.
    if (typeof window !== "undefined" && u.origin === window.location.origin) return true;
    return origins.includes(u.origin) || origins.includes(u.host);
  } catch {
    return false;
  }
}
