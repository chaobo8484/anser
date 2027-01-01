import 'react'

/**
 * React 18's type definitions don't have `inert`; React 19 has it built in.
 *
 * Arc's morph-select uses it to keep the closed list out of focus and screen readers:
 * that's inert's standard purpose; the runtime browser (Chromium 158) fully supports it,
 * only the type definitions lag. Add the declaration here to avoid degrading the component source
 * to `aria-hidden` or `tabIndex={-1}` — that would lose inert's masking of the whole subtree.
 */
declare module 'react' {
  interface HTMLAttributes<T> {
    inert?: '' | boolean | undefined
  }
}
