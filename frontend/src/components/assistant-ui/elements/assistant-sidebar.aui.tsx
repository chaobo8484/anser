import {
  ResizableHandle,
  ResizablePanel,
  ResizablePanelGroup,
} from "@/components/ui/resizable";
import {
  useLayoutEffect,
  useRef,
  type FC,
  type PropsWithChildren,
  type ReactNode,
} from "react";
import { usePanelRef } from "react-resizable-panels";

import { Thread, type ThreadProps } from "@/components/assistant-ui/elements/thread.aui";

/**
 * Assistant sidebar.
 *
 * The left column holds app content, the right column holds a Thread, and the divider is
 * draggable to adjust width. The component only accepts children; here we add a few optional props:
 *   - panelHeader / panelToggle / threadProps;
 *   - panel size constraints: defaults favor the left column so 244px crew cards are not squeezed;
 *   - visible: when closed, collapses the right column with a transition animation.
 */
export type AssistantSidebarProps = PropsWithChildren<{
  /** Minimum width of the left column; accepts a percentage string or a pixel number. */
  contentMinSize?: number | string;
  /** Default width of the right column. */
  panelDefaultSize?: number | string;
  /** Minimum width of the right column. */
  panelMinSize?: number | string;
  /** Maximum width of the right column; defaults to no more than half the split area. */
  panelMaxSize?: number | string;
  /** Optional header for the top of the right column. */
  panelHeader?: ReactNode;
  /** Optional toggle button on the left edge of the right column (e.g. a hide-sidebar handle). */
  panelToggle?: ReactNode;
  /** Whether the right panel is expanded; when closed it collapses to width 0 with animation. */
  visible?: boolean;
  /** Props passed through to Thread. */
  threadProps?: ThreadProps;
}>;

export const AssistantSidebar: FC<AssistantSidebarProps> = ({
  children,
  contentMinSize = "32%",
  panelDefaultSize = "38%",
  panelMinSize = "26%",
  panelMaxSize = "50%",
  panelHeader,
  panelToggle,
  visible = true,
  threadProps,
}) => {
  const panelRef = usePanelRef();
  const wrapRef = useRef<HTMLDivElement>(null);
  const mountedRef = useRef(false);
  const panelBoxRef = useRef<{ width: number; groupWidth: number }>({
    width: 0,
    groupWidth: 0,
  });

  /* Smoothly restore the right column's width when opening/closing while locking the right
     column's content to its final width: the layout animation proceeds normally, but the
     Thread body is not squeezed and expanded. */
  useLayoutEffect(() => {
    const panel = panelRef.current;
    const wrap = wrapRef.current;
    if (!panel || !wrap) return;

    const group = wrap.querySelector<HTMLElement>(".assistant-sidebar");
    const groupWidth = group?.clientWidth ?? 0;
    const rememberPanelWidth = () => {
      const size = panel.getSize();
      if (size.inPixels > 0 && groupWidth > 0) {
        panelBoxRef.current = { width: size.inPixels, groupWidth };
      }
    };

    if (!mountedRef.current) {
      mountedRef.current = true;
      rememberPanelWidth();
      if (!visible) panel.collapse();
      return;
    }

    const animating = wrap.classList.contains(
      "assistant-sidebar-wrap--animating",
    );
    if (!animating) rememberPanelWidth();

    const box = panelBoxRef.current;
    let lockWidth = box.width;
    if (box.width > 0 && box.groupWidth > 0 && groupWidth > 0) {
      lockWidth = box.width * (groupWidth / box.groupWidth);
    }
    if (!(lockWidth > 0) && groupWidth > 0) {
      lockWidth = Math.round(groupWidth * 0.38);
    }
    if (lockWidth > 0) {
      wrap.style.setProperty(
        "--crew-sidebar-lock-width",
        `${Math.round(lockWidth)}px`,
      );
    } else {
      wrap.style.removeProperty("--crew-sidebar-lock-width");
    }

    wrap.classList.add("assistant-sidebar-wrap--animating");
    // Let the browser compute styles with transition first, then change flex-grow.
    void wrap.offsetWidth;
    if (visible) panel.expand();
    else panel.collapse();

    const timer = window.setTimeout(() => {
      wrap.classList.remove("assistant-sidebar-wrap--animating");
      wrap.style.removeProperty("--crew-sidebar-lock-width");
      if (visible) rememberPanelWidth();
    }, 380);
    return () => window.clearTimeout(timer);
  }, [visible, panelRef]);

  return (
    <div
      ref={wrapRef}
      className={`assistant-sidebar-wrap${
        visible ? "" : " assistant-sidebar-wrap--closed"
      }`}
    >
      <ResizablePanelGroup
        orientation="horizontal"
        className="assistant-sidebar"
      >
        <ResizablePanel minSize={contentMinSize}>
          <div className="assistant-sidebar__content">{children}</div>
        </ResizablePanel>
        {/* The divider only keeps a drag hit area; it shows no line or handle. */}
        <ResizableHandle className="assistant-sidebar__handle" />
        <ResizablePanel
          className="assistant-sidebar__right"
          defaultSize={panelDefaultSize}
          minSize={panelMinSize}
          maxSize={panelMaxSize}
          collapsible
          panelRef={panelRef}
        >
          <div className="assistant-sidebar__panel-shell">
            {panelToggle}
            <div className="assistant-sidebar__panel">
              {panelHeader}
              <div className="assistant-sidebar__thread">
                <Thread {...threadProps} />
              </div>
            </div>
          </div>
        </ResizablePanel>
      </ResizablePanelGroup>
    </div>
  );
};
