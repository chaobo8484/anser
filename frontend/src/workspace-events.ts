/**
 * Workspace change notification.
 *
 * Backend WorkspaceService.Open updates the working directory of both chat
 * and crew, but per-directory UI data (conversation history list, current
 * session) does not refetch automatically — this broadcasts an event so the
 * relevant panels can refresh themselves.
 *
 * Uses a custom window event rather than React context: Settings and Build
 * are not in the same subtree, and the workspace bar itself does not know
 * who cares about the change.
 */
export const WORKSPACE_CHANGED_EVENT = 'anser:workspace-changed'

export function announceWorkspaceChanged(path: string) {
  window.dispatchEvent(
    new CustomEvent(WORKSPACE_CHANGED_EVENT, { detail: { path } }),
  )
}
