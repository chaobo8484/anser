/** Page shown when the app starts; persisted in localStorage like theme/locale/sidebar state. */
export type StartupPage = 'canvas' | 'chat'

export const STARTUP_PAGE_KEY = 'anser:startup-page'

export function readStartupPage(): StartupPage {
  try {
    return localStorage.getItem(STARTUP_PAGE_KEY) === 'chat' ? 'chat' : 'canvas'
  } catch {
    return 'canvas'
  }
}

export function writeStartupPage(page: StartupPage) {
  try {
    localStorage.setItem(STARTUP_PAGE_KEY, page)
  } catch {
    // Ignore storage failures; the in-memory selection still applies for this session.
  }
}
