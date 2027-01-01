"use client";

import {
  ComposerAddAttachment,
  ComposerAttachments,
  UserMessageAttachments,
} from "@/components/assistant-ui/elements/attachment.aui";
import { File, getFileHref } from "@/components/assistant-ui/elements/file";
import { ComposerBar } from "@/components/assistant-ui/elements/composer";
import { ThreadFollowupSuggestions } from "@/components/assistant-ui/elements/follow-up-suggestions.aui";
import { Image as MessageImage } from "@/components/assistant-ui/elements/image";
import { MarkdownText } from "@/components/assistant-ui/elements/markdown-text";
import { ErrorState } from "@/components/assistant-ui/elements/error-state";
import { Reasoning } from "@/components/assistant-ui/elements/reasoning.aui";
import { ToolFallback } from "@/components/assistant-ui/elements/tool-fallback.aui";
import { SessionTimeline } from "@/components/assistant-ui/elements/session-timeline";
import { WorkspaceBar } from "@/components/assistant-ui/elements/workspace-bar";
import { TooltipIconButton } from "@/components/assistant-ui/elements/tooltip-icon-button";
import { Button } from "@/components/ui/button";
import { AgentIcon, type AgentIconName } from "@/components/ui/agent-icon";
import {
  ChatHistoryQuestionCard,
  type ChatHistoryQuestion,
} from "@/chat-question";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";
import { Popover as PopoverPrimitive } from "@base-ui/react/popover";
import {
  ActionBarPrimitive,
  AuiIf,
  type AssistantState,
  BranchPickerPrimitive,
  ComposerPrimitive,
  groupPartByType,
  MessagePrimitive,
  SuggestionPrimitive,
  ThreadPrimitive,
  type FileMessagePartComponent,
  type ImageMessagePartComponent,
  type TextMessagePartComponent,
  type ToolCallMessagePartComponent,
  useAui,
  useAuiState,
} from "@assistant-ui/react";
import {
  ArrowUpIcon,
  AudioLinesIcon,
  CheckIcon,
  ChevronLeftIcon,
  ChevronRightIcon,
  ClockIcon,
  CopyIcon,
  MicIcon,
  MoreHorizontalIcon,
  PhoneIcon,
  TriangleAlertIcon,
  Loader2Icon,
  SquareIcon,
  PlayIcon,
  ThumbsDownIcon,
  ThumbsUpIcon,
} from "lucide-react";
import {
  createContext,
  useContext,
  useLayoutEffect,
  useRef,
  type ComponentType,
  type FC,
  type ReactNode,
} from "react";

export type ThreadGroupPart = MessagePrimitive.GroupedParts.GroupPart;

const shouldShowComposerResume = (s: AssistantState) =>
  !!s.thread.canResume && s.composer.type === "thread" && s.composer.isEmpty;

/**
 * Optional component overrides for the thread. `AssistantMessage` and
 * `Welcome` replace whole sections; the message slots override tool calls,
 * part groups, and the pending indicator. Tool UIs registered
 * by name (toolkit `render`, `useAssistantDataUI`) take precedence over
 * `ToolFallback`. When `TaskGroup` is set, tool calls that carry a nested
 * conversation and have no registered UI render through it instead of the
 * tool timeline; without it they render like any other tool call.
 * `ComposerExtra` renders in the composer's action row beside the attach
 * button.
 */
export type ThreadComponents = {
  AssistantMessage?: ComponentType | undefined;
  Welcome?: ComponentType | undefined;
  Indicator?: ComponentType | undefined;
  ToolFallback?: ToolCallMessagePartComponent | undefined;
  TaskGroup?: ComponentType<{ group: ThreadGroupPart }> | undefined;
  ComposerExtra?: ComponentType | undefined;
};

// Reasoning and tool calls go into the same group, rendered uniformly by SessionTimeline:
// collapsed it takes one line (e.g. "Thinking + 5 steps"), expanded it shows the reasoning text first,
// then lists the tool steps. Text still stays as a separate part after the timeline.
const messageGroupBy = groupPartByType({
  reasoning: ["group-tool-timeline"],
  "tool-call": ["group-tool-timeline"],
  "standalone-tool-call": [],
});

type ThreadGroupKey = "group-tool-timeline" | "group-task";

const TASK_GROUP_PATH: readonly ThreadGroupKey[] = ["group-task"];

const taskAwareGroupBy = (
  part: Parameters<typeof messageGroupBy>[0],
  context?: Parameters<typeof messageGroupBy>[1],
): readonly ThreadGroupKey[] => {
  const path = messageGroupBy(part, context);
  return part.type === "tool-call" &&
    part.messages !== undefined &&
    path.length > 0 &&
    !context?.toolUIs?.[part.toolName]?.length
    ? TASK_GROUP_PATH
    : path;
};

export type ThreadProps = {
  components?: ThreadComponents | undefined;
  autoFocus?: boolean | undefined;
  /** Hides the bottom composer and suggestion area. */
  hideComposer?: boolean | undefined;
  /** Content shown when there are no messages; if omitted, keeps the original empty-state layout. */
  emptyState?: ReactNode | undefined;
  /** Disables the send button when the model is not selected, even if the composer has content. */
  sendDisabled?: boolean | undefined;
  /** Composer placeholder copy; if omitted, keeps the default "Build Crew". */
  composerPlaceholder?: string | undefined;
  /** Hides the workspace selector bar above the composer (embedded sidebar scenario). */
  hideWorkspaceBar?: boolean | undefined;
  /** Extra content above the composer, at the leftmost of the action row (Crew sidebar's mode switch button). */
  composerLeading?: ReactNode | undefined;
  /** Extra area above the composer. */
  beforeComposer?: ReactNode | undefined;
  /** Extra area after the message list (agent question cards on the Build page, etc.). */
  afterMessages?: ReactNode | undefined;
};

const EMPTY_COMPONENTS: ThreadComponents = {};

const ThreadComponentsContext =
  createContext<ThreadComponents>(EMPTY_COMPONENTS);

// Startup exposes a loading placeholder thread; treat it as a new chat so
// the composer mounts centered. Loads after startup keep the docked layout.
const isNewChatView = (s: AssistantState) =>
  s.thread.messages.length === 0 &&
  (!s.thread.isLoading || s.threads.isLoading);

// A switched thread that is still fetching its history: skeleton, not welcome.
//
// The group below (isHistoryLoadingView / ThreadHistorySkeleton / ThreadWelcome /
// ThreadMessage / ThreadLoadEarlier / ThreadReplyStatus) is currently not rendered by anything:
// the message-list container was emptied by request, so they are dead code for now. Kept instead of deleted
// because this repo has no commits yet and deleted code could not be recovered; to reattach them, just
// put them back into the message list. Exported so tsc's noUnusedLocals no longer complains.
export const isHistoryLoadingView = (s: AssistantState) =>
  s.thread.messages.length === 0 &&
  s.thread.isLoading &&
  !s.thread.isDisabled &&
  !s.threads.isLoading;

export const ThreadHistorySkeleton: FC = () => (
  <div
    data-slot="aui_thread-history-skeleton"
    role="status"
    className="animate-in fade-in fill-mode-both flex flex-col gap-y-6 [animation-delay:150ms] [animation-duration:200ms]"
  >
    <span className="sr-only">Loading conversation</span>
    <Skeleton className="ml-auto h-9 w-2/5 rounded-xl motion-reduce:animate-none" />
    <div className="flex flex-col gap-y-2">
      <Skeleton className="h-4 w-11/12 motion-reduce:animate-none" />
      <Skeleton className="h-4 w-4/5 motion-reduce:animate-none" />
      <Skeleton className="h-4 w-3/5 motion-reduce:animate-none" />
    </div>
    <Skeleton className="ml-auto h-9 w-1/3 rounded-xl motion-reduce:animate-none" />
    <div className="flex flex-col gap-y-2">
      <Skeleton className="h-4 w-10/12 motion-reduce:animate-none" />
      <Skeleton className="h-4 w-2/3 motion-reduce:animate-none" />
    </div>
  </div>
);

export const Thread: FC<ThreadProps> = ({
  components = EMPTY_COMPONENTS,
  autoFocus = true,
  hideComposer = false,
  emptyState,
  sendDisabled = false,
  composerPlaceholder,
  hideWorkspaceBar = false,
  composerLeading,
  beforeComposer,
  afterMessages,
}) => {
  const isEmpty = useAuiState(isNewChatView);

  return (
    <ThreadComponentsContext.Provider value={components}>
      <ThreadRoot
        isEmpty={isEmpty}
        autoFocus={autoFocus}
        hideComposer={hideComposer}
        emptyState={emptyState}
        sendDisabled={sendDisabled}
        composerPlaceholder={composerPlaceholder}
        hideWorkspaceBar={hideWorkspaceBar}
        composerLeading={composerLeading}
        beforeComposer={beforeComposer}
        afterMessages={afterMessages}
      />
    </ThreadComponentsContext.Provider>
  );
};

const ThreadRoot: FC<{
  isEmpty: boolean;
  autoFocus: boolean;
  hideComposer: boolean;
  emptyState?: ReactNode;
  sendDisabled: boolean;
  composerPlaceholder?: string;
  hideWorkspaceBar: boolean;
  composerLeading?: ReactNode;
  beforeComposer?: ReactNode;
  afterMessages?: ReactNode;
}> = ({
  isEmpty,
  autoFocus,
  hideComposer,
  emptyState,
  sendDisabled,
  composerPlaceholder,
  hideWorkspaceBar,
  composerLeading,
  beforeComposer,
  afterMessages,
}) => {
  return (
    <ThreadPrimitive.Root
      className={cn(
        "aui-root aui-thread-root bg-background @container flex h-full flex-col",
        // Empty-state marker.
        //
        // We **no longer** rely on justify-center actually centering -- Viewport is now
        // flex-1 filling the space, leaving no extra space to center, so it no longer has any layout effect.
        // It is kept because chat-shell.css uses `.aui-thread-root.justify-center`
        // as a selector for "currently in the empty state" (in the empty state the Viewport's vertical clipping must be lifted,
        // otherwise popups above the composer get clipped).
        //
        // In other words: this is a semantic marker, not a layout mechanism. Removing it clips the menu
        // in half in the empty state. Scenarios with custom empty-state content do not need this marker.
        isEmpty && !emptyState && "justify-center",
      )}
      style={{
        /* Content width. The default 44rem (704px) was set for pages with only one chat column.
           In this app the Crew and settings pages both use 960px; a narrower conversation page
           visibly jumps when switching pages, and long messages wrap more easily.
           Change it to 960px so all three views share the same content width.
           Note this is an inline style with higher priority than the variable overrides in .chat-shell --
           so it must be changed here; setting it only in CSS has no effect. */
        ["--thread-max-width" as string]: "calc(960px * var(--ui-scale))",
        ["--composer-bg" as string]:
          "color-mix(in oklab, var(--color-muted) 30%, transparent)",
        ["--composer-radius" as string]: "1rem",
        ["--composer-padding" as string]: "8px",
      }}
    >
      <ThreadPrimitive.Viewport
        turnAnchor="top"
        data-slot="aui_thread-viewport"
        className={cn(
          "quiet-scrollbar scrollbar-stable overflow-y-auto",
          // Empty state and non-empty state are two different layouts.
          //
          // With messages: flex-1 gives the height to Viewport, and its min-h-full
          // wrapper pushes the composer to the bottom.
          //
          // Empty state: **do not use flex-none + justify-center**. That would vertically center the composer,
          // but what gets centered is "composer + its height" as a whole -- every extra line the user types
          // makes the composer taller, and to stay centered its top edge moves up (measured ~11px per line).
          // While typing, the composer appears to "drift".
          //
          // Instead use flex-1 + a fixed-percentage top padding: the composer's top edge is anchored at a
          // fixed height, and extra lines only grow downward, never moving the position.
          //
          // 40vh was derived from "a single-line composer looks roughly centered": with a 822px-high window
          // the top edge lands around 375px, close to the previous justify-center effect,
          // but the position no longer changes with content height.
          isEmpty
            ? emptyState
              ? "flex-1"
              : "flex-1 pt-[40vh] pb-8"
            : "min-h-0 flex-1 pt-[24px]",
          hideComposer && !isEmpty && "pb-4",
        )}
      >
        {isEmpty && emptyState && hideComposer ? (
          <div className="flex min-h-full items-center justify-center px-4">
            {emptyState}
          </div>
        ) : (
        /* The column that decides whether the composer is pinned to the bottom or follows the last message,
             and also the fix for the "floating in the middle" problem.

            Using only sticky bottom-0 on the footer can only "pin" something that would otherwise leave the scroll area.
            When the record is shorter than the panel there is no overflow at all, the footer has no travel and stays at its
            natural position -- right after the last message, with blank space below. That is the composer floating in the
            middle of the window, whether there is one message or ten.

            min-h-full makes this wrapper at least as tall as the scroll area, and flex-1 on the message column above
            absorbs the extra space, pushing the footer to the bottom edge. When the record is actually taller than the panel,
            the wrapper grows beyond min-h-full, flex-1 resolves to zero, and the footer's own sticky bottom-0
            takes over -- exactly the case sticky is good at. Both states use the same markup; only the available extra space
            decides which effect is active.

            Add neither class in the empty state: then Root is justify-center, and this wrapper would stretch the
            Viewport to full height, canceling out the composer centering. */
        <div className={cn("flex min-h-full flex-col")}>
          {isEmpty && emptyState ? (
            /* Custom empty state + composer: empty state centered in the available space, composer stays at the bottom. */
            <div className="flex flex-1 items-center justify-center px-4">
              {emptyState}
            </div>
          ) : (
          <div
            className={cn(
              "mx-auto flex w-full flex-col gap-6 px-4 mt-[10px]",
              isEmpty && "justify-center",
              !isEmpty && "flex-1",
            )}
            style={{ maxWidth: "var(--thread-max-width)" }}
          >
            {/* Empty state renders nothing -- the composer itself is the empty-state hint.
                Welcome copy used to be here, but with only the composer on the conversation page,
                an extra explanation made the empty state feel crowded. */}

            {/* Still fetching history after switching conversation: show skeleton.
                Kept because otherwise users might think the conversation is empty. */}
            <AuiIf condition={isHistoryLoadingView}>
              <ThreadHistorySkeleton />
            </AuiIf>

            <ThreadLoadEarlier />

            {/* Message list.
             *
             * Use the children render function rather than the components prop --
             * `components` is deprecated; a render function is recommended instead.
             *
             * Place <ThreadMessage /> directly in the render function: it reads the current message's
             * state (role / editing / voice) from context itself, which is more complete than
             * inlining branches here -- especially the isSpoken case, easy to miss inline
             * and voice messages would then render as normal bubbles.
             *
             * Message scope is established automatically by Messages, so useAuiState inside ThreadMessage
             * reads the current message.
             *
             * **Set the font size here so bubbles and replies inherit it together.**
             * Neither <p> has its own font size (the markdown paragraph style only sets
             * line height and spacing), so setting it once at this level is enough; no need to change two components.
             * 15px is half a step above UI body text (14px): conversation is the main reading content,
             * worth half a step more than the sidebar and settings pages.
             *
             * Multiply by --ui-scale so it scales with font-size presets, in sync with the shell. */}
            <div
              data-slot="aui_message_group"
              className="flex flex-col gap-y-6 empty:hidden"
              style={{ fontSize: 'calc(15px * var(--ui-scale))' }}
            >
              <ThreadPrimitive.Messages>
                {() => <ThreadMessage />}
              </ThreadPrimitive.Messages>
              {afterMessages ? (
                <div className="-mt-4">{afterMessages}</div>
              ) : null}
              <ThreadReplyStatus />
            </div>
          </div>
          )}

          {/* Inside the Viewport, as the primitive itself requires -- and exactly why the composer can
              cover the record instead of sitting below it. ViewportFooter exists to measure its own height
              and give it to the viewport as content padding, so auto-scroll knows there is a bottom-pinned footer
              covering the message list. As a sibling of the Viewport it is just a
              normal block element: the record gets clipped by overflow-y-auto, never reaching the composer,
              and shadows, fades and sticky bottom-0 merely decorate a gap. */}
          {!hideComposer && (
          <ThreadPrimitive.ViewportFooter
            className={cn(
              "aui-thread-viewport-footer flex flex-col overflow-visible",
              !isEmpty && "sticky bottom-0",
            )}
          >
            <div
              className={cn(
                "aui-thread-footer-fade mx-auto w-full px-4 pt-2",
                isEmpty ? "pb-6" : "pb-4",
              )}
              style={{ maxWidth: "var(--thread-max-width)" }}
            >
              <ThreadScrollToBottom />
              <ThreadFollowupSuggestions />
              {beforeComposer}
              <Composer
                autoFocus={autoFocus}
                sendDisabled={sendDisabled}
                placeholder={composerPlaceholder}
                hideWorkspaceBar={hideWorkspaceBar}
                leading={composerLeading}
              />
              <AuiIf condition={(s) => isNewChatView(s) && s.composer.isEmpty}>
                <ThreadSuggestions />
              </AuiIf>
            </div>
          </ThreadPrimitive.ViewportFooter>
          )}
        </div>
        )}
      </ThreadPrimitive.Viewport>
    </ThreadPrimitive.Root>
  );
};

export const ThreadMessage: FC = () => {
  const { AssistantMessage: AssistantMessageComponent = AssistantMessage } =
    useContext(ThreadComponentsContext);
  const role = useAuiState((s) => s.message.role);
  const isEditing = useAuiState((s) => s.message.composer.isEditing);
  const isSpoken = useAuiState((s) => s.message.metadata.modality === "voice");

  if (isEditing) return <EditComposer />;
  if (isSpoken) return <SpokenMessage />;
  if (role === "user") return <UserMessage />;
  return <AssistantMessageComponent />;
};

type VoiceRunPosition = "single" | "start" | "middle" | "end";

const useVoiceRunPosition = (): VoiceRunPosition =>
  useAuiState((s) => {
    const before =
      s.thread.messages[s.message.index - 1]?.metadata.modality === "voice";
    const after =
      s.thread.messages[s.message.index + 1]?.metadata.modality === "voice";
    if (before) return after ? "middle" : "end";
    return after ? "start" : "single";
  });

const SpokenText: TextMessagePartComponent = ({ text }) => (
  <p className="aui-spoken-message-text m-0">{text}</p>
);

const SpokenMessage: FC = () => {
  const role = useAuiState((s) => s.message.role);
  const position = useVoiceRunPosition();
  const isSpeaking = useAuiState(
    (s) =>
      s.message.role === "assistant" && s.message.status?.type === "running",
  );
  const opensExchange = position === "start" || position === "single";

  return (
    <MessagePrimitive.Root
      data-slot="aui_spoken-message-root"
      data-role={role}
      data-voice-run={position}
      className={cn(
        "aui-spoken-message bg-muted/40 mx-2 px-3 py-1.5 [contain-intrinsic-size:auto_48px] [content-visibility:auto]",
        position === "single" && "rounded-xl py-2",
        position === "start" && "rounded-t-xl pt-2",
        position === "middle" && "-mt-6",
        position === "end" && "-mt-6 rounded-b-xl pb-2",
      )}
    >
      {opensExchange && (
        <div
          data-slot="aui_spoken-exchange-header"
          className="text-muted-foreground mb-1.5 flex items-center gap-1.5 text-xs"
        >
          <PhoneIcon className="size-3" aria-hidden />
          <span>Voice conversation</span>
        </div>
      )}
      <div
        data-slot="aui_spoken-message-content"
        className="text-foreground flex items-start gap-2 text-sm leading-relaxed"
      >
        <span className="text-muted-foreground mt-1 shrink-0" aria-hidden>
          {role === "user" ? (
            <MicIcon className="size-3.5" />
          ) : (
            <AudioLinesIcon className="size-3.5" />
          )}
        </span>
        <span className="sr-only">
          {role === "user" ? "You said" : "Assistant said"}
        </span>
        <div className="min-w-0 flex-1 wrap-break-word">
          <MessagePrimitive.Parts components={{ Text: SpokenText }} />
          {isSpeaking && (
            <span
              data-slot="aui_spoken-message-indicator"
              role="status"
              className="text-muted-foreground ms-1 animate-pulse font-sans motion-reduce:animate-none"
              aria-label="Assistant is speaking"
            >
              ●
            </span>
          )}
        </div>
        <div className="aui-spoken-action-bar-wrapper size-6 shrink-0">
          <SpokenActionBar />
        </div>
      </div>
    </MessagePrimitive.Root>
  );
};

const SpokenActionBar: FC = () => {
  return (
    <ActionBarPrimitive.Root
      hideWhenRunning
      autohide="always"
      className="aui-spoken-action-bar text-muted-foreground flex shrink-0 gap-1"
    >
      <ActionBarPrimitive.Copy asChild>
        <Button
          variant="ghost"
          size="icon"
          aria-label="Copy"
          className="aui-button-icon size-6 p-1 active:scale-90"
        >
          <AuiIf condition={(s) => s.message.isCopied}>
            <CheckIcon className="animate-in zoom-in-50 fade-in duration-200 ease-out motion-reduce:animate-none" />
          </AuiIf>
          <AuiIf condition={(s) => !s.message.isCopied}>
            <CopyIcon className="animate-in zoom-in-75 fade-in duration-150 motion-reduce:animate-none" />
          </AuiIf>
        </Button>
      </ActionBarPrimitive.Copy>
    </ActionBarPrimitive.Root>
  );
};

const FOCUSABLE_SELECTOR =
  "a[href], button:not([disabled]), input:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex='-1']):not([disabled])";

const nextFocusable = (start: Element) => {
  for (
    let element = start.nextElementSibling;
    element;
    element = element.nextElementSibling
  ) {
    const target = element.matches(FOCUSABLE_SELECTOR)
      ? element
      : element.querySelector(FOCUSABLE_SELECTOR);
    if (target instanceof HTMLElement) return target;
  }
  return null;
};

export const ThreadLoadEarlier: FC = () => {
  const visible = useAuiState(
    (s) => s.thread.hasEarlier || s.thread.isLoadingEarlier,
  );
  const loading = useAuiState((s) => s.thread.isLoadingEarlier);
  const slotRef = useRef<HTMLDivElement>(null);
  const focusedRef = useRef<Element | null>(null);

  // The last page removes the button; a keyboard user on it continues from the
  // next control in tab order rather than from the document body.
  useLayoutEffect(() => {
    const focused = focusedRef.current;
    const slot = slotRef.current;
    if (visible || !focused || focused.isConnected || !slot) return;
    focusedRef.current = null;
    const active = document.activeElement;
    if (active && active !== document.body) return;
    nextFocusable(slot)?.focus();
  }, [visible]);

  return (
    <div
      ref={slotRef}
      className="contents"
      onFocus={(event) => {
        focusedRef.current = event.target;
      }}
    >
      <span role="status" className="sr-only">
        {loading ? "Loading earlier messages" : ""}
      </span>
      {visible && (
        <ThreadPrimitive.LoadEarlier asChild>
          <Button
            variant="ghost"
            size="sm"
            data-slot="aui_thread-load-earlier"
            className="aui-thread-load-earlier text-muted-foreground mb-6 self-center rounded-full"
          >
            <span
              className={cn(loading && "shimmer motion-reduce:animate-none")}
            >
              {loading ? "Loading earlier messages" : "Load earlier messages"}
            </span>
          </Button>
        </ThreadPrimitive.LoadEarlier>
      )}
    </div>
  );
};

const ThreadScrollToBottom: FC = () => {
  /* Floating scroll-to-bottom button, removed.
   *
   * By default it is `disabled:invisible` -- it only shows when the user scrolls up
   * and a new message arrives. But on an interface with nothing scrollable, it still occupies
   * an `absolute -top-12` area, positioned above the composer at dead center by `self-center`, looking like
   * an abrupt blank space.
   *
   * This app's message volume is small (tens per conversation at most), and dragging the scrollbar
   * or using the keyboard is enough to get to the bottom; not worth keeping a floating button that pops up abruptly.
   *
   * Keep this empty component instead of deleting the call site: that position in Thread's layout has
   * its own ordering, and removing the call would change neighboring elements' top margin calculations. */
  return null;
};

export const ThreadWelcome: FC = () => {
  return (
    <div className="aui-thread-welcome-root mb-6 flex flex-col px-2">
      <p className="aui-thread-welcome-message-inner fade-in slide-in-from-bottom-1 animate-in fill-mode-both text-2xl font-medium tracking-tight duration-200 motion-reduce:animate-none">
        How can I help you today?
      </p>
    </div>
  );
};

const ThreadSuggestions: FC = () => {
  return (
    <div className="aui-thread-welcome-suggestions flex w-full flex-col empty:hidden">
      <ThreadPrimitive.Suggestions>
        {() => <ThreadSuggestionItem />}
      </ThreadPrimitive.Suggestions>
    </div>
  );
};

const ThreadSuggestionItem: FC = () => {
  return (
    <div className="aui-thread-welcome-suggestion-display fade-in slide-in-from-bottom-2 animate-in fill-mode-both duration-200 motion-reduce:animate-none">
      <SuggestionPrimitive.Trigger send asChild>
        <button
          type="button"
          className="aui-thread-welcome-suggestion group hover:bg-foreground/[0.03] focus-visible:ring-ring/50 flex w-full items-baseline gap-2.5 rounded-md px-2 py-2 text-start text-sm transition-colors outline-none focus-visible:ring-1 motion-reduce:transition-none"
        >
          <span
            aria-hidden
            className="text-muted-foreground/60 group-hover:text-foreground font-mono text-xs transition-colors motion-reduce:transition-none"
          >
            {">"}
          </span>
          <span className="min-w-0 flex-1 truncate">
            <SuggestionPrimitive.Title className="aui-thread-welcome-suggestion-text-1 text-foreground" />{" "}
            <SuggestionPrimitive.Description className="aui-thread-welcome-suggestion-text-2 text-muted-foreground empty:hidden" />
          </span>
        </button>
      </SuggestionPrimitive.Trigger>
    </div>
  );
};

/**
 * Composer area.
 *
 * Structure:
 *
 *   Root (form) -> AttachmentDropzone -> ComposerBar -> Input + Send
 *
 * Layout notes:
 * 1. The composer uses a native textarea input so Shift+Enter newlines, IME
 *    composition, and auto-sizing work.
 * 2. ComposerBar supplies the rounded card shell and drag highlight.
 * 3. ComposerAction keeps the voice, stop, and resume controls.
 */
const Composer: FC<{
  autoFocus: boolean;
  sendDisabled: boolean;
  placeholder?: string;
  hideWorkspaceBar: boolean;
  leading?: ReactNode;
}> = ({ autoFocus, sendDisabled, placeholder, hideWorkspaceBar, leading }) => {
  const inputLabel = placeholder || "构建 Crew";
  const composerEmpty = useAuiState((s) => s.composer.isEmpty);
  return (
    <ComposerPrimitive.Root
      className="aui-composer-root relative flex w-full flex-col"
      onSubmit={(event) => {
        if (!sendDisabled) return;
        event.preventDefault();
        event.stopPropagation();
      }}
    >
      {/* Workspace bar: attached above the composer card, answering "which directory are we working in this time".
          Placed here rather than inside ComposerBar because it is the card's "header" --
          a separate layer from the input area below, visually distinct as its own bar. */}
      {!hideWorkspaceBar && <WorkspaceBar />}
      <ComposerPrimitive.AttachmentDropzone asChild>
        <ComposerBar className="aui-composer-shell border-transparent dark:border-white/[0.06]">
          <ComposerAttachments />
          {/* Use the primitive's own textarea instead of asChild to `<input>`.
              
              Two reasons:
              
              1. **Shift+Enter newline requires a multi-line control.** A single-line input physically
                 cannot hold `\n`; the browser swallows the newline and it is unreadable in events.
                 The primitive already writes `if (e.shiftKey) return` --
                 meaning Shift+Enter is not intercepted and the browser inserts a newline. But that only makes sense on a
                 textarea; on an input that line does nothing.
              
              2. **Auto-growing is done by the primitive itself.** It uses `react-textarea-autosize`
                 internally, measuring scrollHeight and writing
                 style.height, which is more compatible than CSS `field-sizing: content`
                 (the latter needs Chromium 123+). Taking over with asChild would lose
                 this ability, requiring a handwritten height-measuring routine.
              
              submitMode keeps the default "enter": Enter sends, Shift+Enter newlines --
              the standard convention for chat inputs. */}
          <div className="aui-composer-field">
            <ComposerPrimitive.Input
              className="aui-composer-input"
              placeholder=""
              autoFocus={autoFocus}
              enterKeyHint="send"
              aria-label={inputLabel}
              rows={1}
              spellCheck={false}
            />
            {composerEmpty ? (
              <div className="aui-composer-placeholder" aria-hidden="true">
                {inputLabel}
              </div>
            ) : null}
          </div>
          <ComposerAction sendDisabled={sendDisabled} leading={leading} />
        </ComposerBar>
      </ComposerPrimitive.AttachmentDropzone>
    </ComposerPrimitive.Root>
  );
};

const ComposerAction: FC<{ sendDisabled: boolean; leading?: ReactNode }> = ({
  sendDisabled,
  leading,
}) => {
  const { ComposerExtra } = useContext(ThreadComponentsContext);
  // The stop control only cancels the send while no run it could stop is going.
  const isSending = useAuiState(
    (s) =>
      s.composer.submission !== undefined &&
      !(s.thread.isRunning && s.thread.capabilities.cancel),
  );

  return (
    <div className="aui-composer-action-wrapper relative flex items-center justify-between">
      {leading ? <div className="aui-composer-leading">{leading}</div> : null}
      {/* Only attachments on the left. The agent picker moved to the right next to the send button --
          it is about "who handles this message", while attachments are a separate matter. */}
      <ComposerAddAttachment />
      <div className="flex items-center gap-1.5">
        {ComposerExtra ? <ComposerExtra /> : null}
        <AuiIf condition={(s) => s.thread.capabilities.dictation}>
          <AuiIf condition={(s) => s.composer.dictation == null}>
            <ComposerPrimitive.Dictate asChild>
              <TooltipIconButton
                tooltip="Voice input"
                side="bottom"
                type="button"
                variant="ghost"
                size="icon"
                className="aui-composer-dictate text-muted-foreground hover:text-foreground size-7 rounded-full"
                aria-label="Start voice input"
              >
                <MicIcon className="aui-composer-dictate-icon size-4" />
              </TooltipIconButton>
            </ComposerPrimitive.Dictate>
          </AuiIf>
          <AuiIf condition={(s) => s.composer.dictation != null}>
            <ComposerPrimitive.StopDictation asChild>
              <TooltipIconButton
                tooltip="Stop dictation"
                side="bottom"
                type="button"
                variant="ghost"
                size="icon"
                className="aui-composer-stop-dictation text-destructive size-7 rounded-full"
                aria-label="Stop voice input"
              >
                <SquareIcon className="aui-composer-stop-dictation-icon size-3.5 animate-pulse fill-current motion-reduce:animate-none" />
              </TooltipIconButton>
            </ComposerPrimitive.StopDictation>
          </AuiIf>
        </AuiIf>
        <AuiIf
          condition={(s) =>
            (!s.composer.canCancel ||
              (s.thread.voice !== undefined &&
                s.composer.submission === undefined)) &&
            !shouldShowComposerResume(s)
          }
        >
          {sendDisabled ? (
            <TooltipIconButton
              tooltip="请先选择模型"
              side="bottom"
              type="button"
              variant="default"
              size="icon"
              className="aui-composer-send size-8 rounded-full"
              aria-label="发送消息"
              disabled
            >
              <ArrowUpIcon className="aui-composer-send-icon size-[18px]" strokeWidth={2.4} />
            </TooltipIconButton>
          ) : (
            <ComposerPrimitive.Send asChild>
              <TooltipIconButton
                tooltip="发送"
                side="bottom"
                type="button"
                variant="default"
                size="icon"
                className="aui-composer-send size-8 rounded-full"
                aria-label="发送消息"
              >
                <ArrowUpIcon className="aui-composer-send-icon size-[18px]" strokeWidth={2.4} />
              </TooltipIconButton>
            </ComposerPrimitive.Send>
          )}
        </AuiIf>
        <AuiIf condition={shouldShowComposerResume}>
          <ComposerPrimitive.Resume asChild>
            <TooltipIconButton
              tooltip="Resume generating"
              side="bottom"
              type="button"
              variant="default"
              size="icon"
              className="aui-composer-resume size-7 rounded-full"
              aria-label="Resume generating"
            >
              <PlayIcon className="aui-composer-resume-icon size-4" />
            </TooltipIconButton>
          </ComposerPrimitive.Resume>
        </AuiIf>
        <AuiIf
          condition={(s) =>
            s.composer.canCancel &&
            (s.thread.voice === undefined ||
              s.composer.submission !== undefined)
          }
        >
          <ComposerPrimitive.Cancel asChild>
            <Button
              type="button"
              variant="default"
              size="icon"
              className="aui-composer-cancel rounded-full"
              aria-label={isSending ? "取消发送" : "停止生成"}
            >
              <SquareIcon className="aui-composer-cancel-icon fill-current" />
            </Button>
          </ComposerPrimitive.Cancel>
        </AuiIf>
      </div>
    </div>
  );
};

const MessageError: FC = () => {
  const aui = useAui();
  const error = useAuiState((s) => {
    const status = s.message.status as
      | { type?: string; reason?: string; error?: unknown }
      | undefined;
    if (status?.type !== "incomplete" || status.reason !== "error") {
      return undefined;
    }
    const raw = status.error;
    if (typeof raw === "string") return raw;
    if (
      raw &&
      typeof raw === "object" &&
      "message" in raw &&
      typeof (raw as { message?: unknown }).message === "string"
    ) {
      return (raw as { message: string }).message;
    }
    return raw == null ? "An error occurred" : String(raw);
  });
  const retrying = useAuiState((s) => s.thread.isRunning);
  if (!error) return null;

  return (
    <ErrorState
      title="回复失败"
      detail={error}
      retrying={retrying}
      onRetry={() => aui.message.reload()}
      retryLabel="重试"
      retryingLabel="重试中"
      className="aui-message-error-state"
    />
  );
};

export const ThreadReplyStatus: FC = () => {
  const runState = useAuiState((s) =>
    s.thread.messages.at(-1)?.role === "user" && !s.thread.isRunning
      ? s.thread.runState
      : undefined,
  );
  if (runState === "in-progress") {
    return (
      <div
        role="status"
        data-reply-state="in-progress"
        className="aui-thread-reply-status border-border bg-muted/40 text-muted-foreground mx-2 flex flex-wrap items-center gap-x-3 gap-y-2 rounded-md border p-3 text-sm"
      >
        <Loader2Icon className="size-4 shrink-0 animate-spin motion-reduce:animate-none" />
        <span className="min-w-0 flex-1">Generating in another tab…</span>
      </div>
    );
  }
  if (runState === "interrupted") {
    return (
      <div
        role="alert"
        data-reply-state="interrupted"
        className="aui-thread-reply-status mx-2 flex flex-wrap items-center gap-x-3 gap-y-2 rounded-md border border-amber-500/40 bg-amber-500/10 p-3 text-sm text-amber-800 dark:bg-amber-500/5 dark:text-amber-200"
      >
        <TriangleAlertIcon className="size-4 shrink-0" />
        <span className="min-w-0 flex-1">
          This response was interrupted before it finished.
        </span>
        <ThreadPrimitive.Resume asChild>
          <Button
            variant="outline"
            size="sm"
            className="h-7 gap-1.5 border-amber-500/40 bg-transparent hover:bg-amber-500/15 disabled:hidden dark:border-amber-400/30"
          >
            <PlayIcon className="size-3.5" />
            Resume
          </Button>
        </ThreadPrimitive.Resume>
      </div>
    );
  }
  return null;
};

export const AssistantMessage: FC = () => {
  const {
    Indicator,
    ToolFallback: ToolFallbackComponent = ToolFallback,
    TaskGroup: TaskGroupComponent,
  } = useContext(ThreadComponentsContext);
  const groupBy = TaskGroupComponent ? taskAwareGroupBy : messageGroupBy;
  const historyQuestions = useAuiState((s) => {
    const custom = s.message.metadata.custom as
      | { questions?: unknown }
      | undefined;
    return Array.isArray(custom?.questions)
      ? (custom.questions as ChatHistoryQuestion[])
      : undefined;
  });
  const messageParts = useAuiState((s) => s.message.parts);
  /* Records of history/live questions follow the "tool timeline".
   *
   * The question step in the timeline marks where the question was asked; if question cards were placed at the
   * end of the whole reply as before, they would land below the answer body and read like a separate matter.
   * Find the last part belonging to the timeline and render the question card right after that timeline group. */
  let lastTimelinePart = -1;
  for (let i = 0; i < messageParts.length; i++) {
    const type = messageParts[i]?.type;
    if (type === "reasoning" || type === "tool-call") {
      lastTimelinePart = i;
    }
  }
  const hasTimeline = lastTimelinePart >= 0;
  const historyQuestionsNode =
    historyQuestions && historyQuestions.length > 0 ? (
      <div className="chat-history-questions">
        {historyQuestions.map((q, index) => (
          <ChatHistoryQuestionCard
            key={q.id ?? `history-question-${index}`}
            question={q}
            live={q.live === true}
          />
        ))}
      </div>
    ) : null;

  const ACTION_BAR_PT = "pt-1.5";
  // Keep the action bar inside the contained root's paint box, then cancel its reserved space in flow.
  const ACTION_BAR_HEIGHT = `min-h-7.5 ${ACTION_BAR_PT}`;

  return (
    <MessagePrimitive.Root
      data-slot="aui_assistant-message-root"
      data-role="assistant"
      className="fade-in slide-in-from-bottom-1 animate-in relative -mb-7.5 pb-7.5 duration-150 [contain-intrinsic-size:auto_200px] [content-visibility:auto] motion-reduce:animate-none"
    >
      <div
        data-slot="aui_assistant-message-content"
        /* No px-2 here (the original had it).
         *
         * User bubbles already dropped left/right padding and rely on the outer container's px-4.
         * Keeping 8px here would make assistant replies indented relative to user bubbles --
         * the two messages' text left edges would not align, giving a slight misalignment when reading.
         *
         * Keep leading-relaxed: assistant replies may have several paragraphs, and looser line spacing reads better. */
        className="text-foreground leading-relaxed wrap-break-word"
      >
        <MessagePrimitive.GroupedParts groupBy={groupBy}>
          {({ part, children }) => {
            switch (part.type) {
              case "group-tool-timeline":
                return (
                  <>
                    <SessionTimeline indices={part.indices} />
                    {hasTimeline && part.indices.includes(lastTimelinePart)
                      ? historyQuestionsNode
                      : null}
                  </>
                );
              case "group-task":
                return TaskGroupComponent ? (
                  <TaskGroupComponent group={part} />
                ) : null;
              case "text":
                return <MarkdownText />;
              case "reasoning":
                return <Reasoning {...part} />;
              case "tool-call":
                return part.toolUI ?? <ToolFallbackComponent {...part} />;
              case "data":
                return part.dataRendererUI;
              case "file":
                return (
                  <div data-slot="aui_assistant-message-file" className="py-1">
                    <MessageFile {...part} />
                  </div>
                );
              case "image":
                return (
                  <div data-slot="aui_assistant-message-image" className="py-1">
                    <MessageImage {...part} />
                  </div>
                );
              case "indicator":
                return Indicator ? (
                  <Indicator />
                ) : (
                  <span
                    data-slot="aui_assistant-message-indicator"
                    className="animate-pulse font-sans motion-reduce:animate-none"
                    aria-label="Assistant is working"
                  >
                    {"●"}
                  </span>
                );
              default:
                return null;
            }
          }}
        </MessagePrimitive.GroupedParts>
        {!hasTimeline ? historyQuestionsNode : null}
        <MessageError />
      </div>

      <div
        data-slot="aui_assistant-message-footer"
        className={cn("ms-2 flex items-center", ACTION_BAR_HEIGHT)}
      >
        <BranchPicker />
        <AssistantActionBar />
      </div>
    </MessagePrimitive.Root>
  );
};

const SOURCE_AGENT_META: Record<string, { label: string; icon: AgentIconName }> = {
  opencode: { label: "OpenCode", icon: "opencode" },
  claudecode: { label: "Claude Code", icon: "claudecode" },
  codex: { label: "Codex", icon: "codex" },
};

/** Model ids often carry a provider prefix (opencode/deepseek-v4.1-flash-free);
 * only show the model itself at the end of the line so the prefix doesn't eat the 220px menu. */
function sourceModelName(model: string): string {
  const tail = model.trim().split("/").filter(Boolean).pop();
  return tail ?? "";
}

const SOURCE_TIME_FORMAT = new Intl.DateTimeFormat("zh-CN", {
  year: "numeric",
  month: "2-digit",
  day: "2-digit",
  hour: "2-digit",
  minute: "2-digit",
  second: "2-digit",
  hour12: false,
});

function sourceTimeLabel(value: number): string {
  if (!Number.isFinite(value) || value <= 0) return "";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return "";
  return SOURCE_TIME_FORMAT.format(date);
}

const AssistantActionBar: FC = () => {
  const sourceAgent = useAuiState((s) => {
    const value = s.message.metadata.custom.sourceAgent;
    return typeof value === "string" ? value.trim() : "";
  });
  const sourceModel = useAuiState((s) => {
    const value = s.message.metadata.custom.sourceModel;
    return typeof value === "string" ? value.trim() : "";
  });
  const sourceTime = useAuiState((s) => {
    const value = s.message.metadata.custom.sourceTime;
    return typeof value === "number" ? value : 0;
  });
  const linesAdded = useAuiState((s) => {
    const value = s.message.metadata.custom.linesAdded;
    return typeof value === "number" ? value : 0;
  });
  const linesRemoved = useAuiState((s) => {
    const value = s.message.metadata.custom.linesRemoved;
    return typeof value === "number" ? value : 0;
  });
  const hasDiffStats = linesAdded > 0 || linesRemoved > 0;
  const sourceMeta = SOURCE_AGENT_META[sourceAgent.toLowerCase()];
  const agentLabel = sourceMeta?.label ?? sourceAgent;
  const modelLabel = sourceModelName(sourceModel);
  const timeLabel = sourceTimeLabel(sourceTime);
  const sourceLabel = [agentLabel, modelLabel].filter(Boolean).join(" · ");
  const sourceTooltip = [sourceLabel, timeLabel].filter(Boolean).join(" · ");

  return (
    <ActionBarPrimitive.Root
      hideWhenRunning
      autohide="never"
      className="aui-assistant-action-bar-root text-muted-foreground animate-in fade-in col-start-3 row-start-2 -ms-1 flex gap-1 duration-200 motion-reduce:animate-none"
    >
      <ActionBarPrimitive.Copy asChild>
        <Button
          variant="ghost"
          size="icon"
          aria-label="Copy"
          className="aui-button-icon size-6 p-1 active:scale-90"
        >
          <AuiIf condition={(s) => s.message.isCopied}>
            <CheckIcon className="animate-in zoom-in-50 fade-in duration-200 ease-out motion-reduce:animate-none" />
          </AuiIf>
          <AuiIf condition={(s) => !s.message.isCopied}>
            <CopyIcon className="animate-in zoom-in-75 fade-in duration-150 motion-reduce:animate-none" />
          </AuiIf>
        </Button>
      </ActionBarPrimitive.Copy>
      <AuiIf condition={(s) => s.thread.capabilities.feedback}>
        <ActionBarPrimitive.FeedbackPositive asChild>
          <TooltipIconButton
            tooltip="Helpful"
            className="data-[submitted=true]:bg-accent data-[submitted=true]:text-accent-foreground"
          >
            <ThumbsUpIcon />
          </TooltipIconButton>
        </ActionBarPrimitive.FeedbackPositive>
        <ActionBarPrimitive.FeedbackNegative asChild>
          <TooltipIconButton
            tooltip="Not helpful"
            className="data-[submitted=true]:bg-accent data-[submitted=true]:text-accent-foreground"
          >
            <ThumbsDownIcon />
          </TooltipIconButton>
        </ActionBarPrimitive.FeedbackNegative>
      </AuiIf>
      <PopoverPrimitive.Root>
        <PopoverPrimitive.Trigger
          openOnHover
          delay={350}
          closeDelay={80}
          render={
            <Button
              variant="ghost"
              size="icon"
              aria-label={
                sourceTooltip
                  ? `来自于 ${sourceTooltip}，查看来源`
                  : "查看回答来源"
              }
              className="aui-button-icon size-6 p-1 active:scale-90 data-[state=open]:bg-accent data-[popup-open]:bg-accent"
            >
              {sourceMeta ? (
                <AgentIcon name={sourceMeta.icon} size={14} />
              ) : (
                <MoreHorizontalIcon />
              )}
            </Button>
          }
        />
        <PopoverPrimitive.Portal>
          <PopoverPrimitive.Positioner
            side="bottom"
            align="start"
            sideOffset={6}
            className="isolate z-50"
          >
            <PopoverPrimitive.Popup
              data-slot="aui-message-source-tooltip"
              className="bg-popover text-popover-foreground data-open:animate-in data-open:fade-in-0 data-open:zoom-in-95 data-closed:animate-out data-closed:fade-out-0 data-closed:zoom-out-95 origin-(--transform-origin) z-50 max-w-80 min-w-52 rounded-lg border p-2 shadow-lg outline-none motion-reduce:data-open:animate-none motion-reduce:data-closed:animate-none"
            >
              <div
                data-slot="aui-message-source"
                className="flex items-start gap-2 text-sm"
              >
                {sourceMeta ? (
                  <AgentIcon
                    name={sourceMeta.icon}
                    size={16}
                    className="mt-0.5 shrink-0"
                  />
                ) : null}
                <div className="min-w-0 flex-1">
                  <div className="text-muted-foreground text-[11px] leading-4">
                    来自于
                  </div>
                  <div className="text-foreground truncate font-medium">
                    {agentLabel || "未知 Agent"}
                  </div>
                  <div className="text-muted-foreground truncate text-xs">
                    {modelLabel || "未知模型"}
                  </div>
                  <div className="text-muted-foreground mt-1 flex items-center gap-1 text-[11px] leading-4 tabular-nums">
                    <ClockIcon className="size-3 shrink-0" aria-hidden="true" />
                    <span>{timeLabel || "未知时间"}</span>
                  </div>
                </div>
              </div>
            </PopoverPrimitive.Popup>
          </PopoverPrimitive.Positioner>
        </PopoverPrimitive.Portal>
      </PopoverPrimitive.Root>
      {hasDiffStats ? (
        <span
          className="aui-message-diff-stat"
          title={`本次回答新增 ${linesAdded} 行，删除 ${linesRemoved} 行`}
        >
          <span className="aui-message-diff-stat__added">+{linesAdded}</span>
          <span className="aui-message-diff-stat__removed">-{linesRemoved}</span>
        </span>
      ) : null}
    </ActionBarPrimitive.Root>
  );
};

const MessageFile: FileMessagePartComponent = (part) => {
  const image =
    typeof part.mimeType === "string" &&
    typeof part.data === "string" &&
    part.mimeType.toLowerCase().startsWith("image/")
      ? getFileHref(part.data, part.mimeType, part.sourceType)
      : null;
  if (!image) return <File {...part} />;
  return (
    <MessageImage
      type="image"
      image={image}
      status={part.status}
      {...(typeof part.filename === "string" && { filename: part.filename })}
    />
  );
};

const UserFilePart: FileMessagePartComponent = (part) => (
  <div data-slot="aui_user-message-file" className="py-1">
    <MessageFile {...part} />
  </div>
);

const UserImagePart: ImageMessagePartComponent = (part) => (
  <div data-slot="aui_user-message-image" className="py-1">
    <MessageImage {...part} />
  </div>
);

const UserMessage: FC = () => {
  return (
    <MessagePrimitive.Root
      data-slot="aui_user-message-root"
      /* Layout uses flex rather than grid.
       *
       * The default was `grid grid-cols-[minmax(72px,1fr)_auto]`;
       * an `auto` second column computes at its "narrowest workable width" -- together with
       * `wrap-break-word`, a bubble with two or three Chinese characters gets squeezed into a vertical line.
       *
       * flex has no such problem: `justify-end` pushes the bubble right,
       * bubble width is content-driven via `w-fit`, and `max-w` caps it.
       *
       * **No left/right padding** (the default had `px-2`).
       * The outer message container already has `px-4`, so adding 8px here would inset the bubble 8px
       * relative to the composer -- their right edges would not align, making the bubble look like it floats left.
       * Alignment is the most noticeable detail in interfaces like this, so zero it out here
       * so the bubble and composer share the same right boundary. */
      className="fade-in slide-in-from-bottom-1 animate-in flex flex-col items-end gap-y-2 duration-150 motion-reduce:animate-none"
      data-role="user"
    >
      <UserMessageAttachments />

      <div className="aui-user-message-content-wrapper relative min-w-0 max-w-[85%] self-end">
        {/* User bubble.
         *
         * The shape is a **solid blue rounded rectangle with white text**.
         *
         * Measured from the reference image: bubble 211x56, fill #3667DE, pure white text, top-left arc
         * vertical span 18px (a pill would be 28px) -- so it is a rounded rectangle, radius about
         * 0.32 times the height. Converted to the 32px height here, radius ~10px,
         * exactly the value of --bubble-radius.
         *
         * Why solid blue instead of light gray: a light-gray bubble barely shows its edge on a light page,
         * relying only on shade to say "what I said". Solid blue is a clear accent color,
         * instantly distinguishing each side -- the cost is high visual weight, so it is used only for
         * user bubbles while assistant replies stay uncolored.
         *
         * Text color is `text-white` rather than text-foreground: the latter is light gray in dark
         * theme and has insufficient contrast on blue.
         *
         * Padding stays px-3.5 / py-1.5 (14px / 6px) -- Chinese glyphs are structurally
         * shorter than Latin letters, so more vertical padding would look empty. */}
        <div className="aui-user-message-content peer bg-[#3667DE] text-white rounded-(--bubble-radius) px-3.5 py-1.5 empty:hidden w-fit [overflow-wrap:anywhere]">
          <MessagePrimitive.Parts
            components={{ File: UserFilePart, Image: UserImagePart }}
          />
        </div>
        {/* There used to be an edit button floating on the left of the bubble (UserActionBar).
            Removed: it is hidden by default (only on hover / last message),
            but it occupies an absolutely positioned area -- leaving an extra 8px gap at the bubble's left edge,
            asymmetric with the padding on the right.
            Editing is still reachable through other entries in the message action bar. */}
      </div>

      <BranchPicker
        data-slot="aui_user-branch-picker"
        className="w-full -me-1 justify-end"
      />
    </MessagePrimitive.Root>
  );
};

const EditComposer: FC = () => {
  return (
    <MessagePrimitive.Root
      data-slot="aui_edit-composer-wrapper"
      className="flex flex-col px-2 [contain-intrinsic-size:auto_200px] [content-visibility:auto]"
    >
      <ComposerPrimitive.Root className="aui-edit-composer-root border-foreground/10 focus-within:border-foreground/25 ms-auto flex w-full max-w-[85%] cursor-text flex-col rounded-(--composer-radius) border bg-(--composer-bg) transition-[border-color]">
        <ComposerPrimitive.Input
          className="aui-edit-composer-input text-foreground min-h-14 w-full resize-none bg-transparent px-4 pt-3 pb-1 text-base outline-none"
          autoFocus
        />
        <div className="aui-edit-composer-footer mx-2.5 mb-2.5 flex items-center gap-1.5 self-end">
          <ComposerPrimitive.Cancel asChild>
            <Button variant="ghost" size="sm" className="h-8 px-3">
              Cancel
            </Button>
          </ComposerPrimitive.Cancel>
          <ComposerPrimitive.Send asChild>
            <Button size="sm" className="h-8 px-3">
              Update
            </Button>
          </ComposerPrimitive.Send>
        </div>
      </ComposerPrimitive.Root>
    </MessagePrimitive.Root>
  );
};

const BranchPicker: FC<BranchPickerPrimitive.Root.Props> = ({
  className,
  ...rest
}) => {
  return (
    <BranchPickerPrimitive.Root
      hideWhenSingleBranch
      className={cn(
        "aui-branch-picker-root text-muted-foreground -ms-2 me-2 inline-flex items-center text-xs",
        className,
      )}
      {...rest}
    >
      <BranchPickerPrimitive.Previous asChild>
        <TooltipIconButton tooltip="Previous">
          <ChevronLeftIcon />
        </TooltipIconButton>
      </BranchPickerPrimitive.Previous>
      <span className="aui-branch-picker-state font-medium">
        <BranchPickerPrimitive.Number /> / <BranchPickerPrimitive.Count />
      </span>
      <BranchPickerPrimitive.Next asChild>
        <TooltipIconButton tooltip="Next">
          <ChevronRightIcon />
        </TooltipIconButton>
      </BranchPickerPrimitive.Next>
    </BranchPickerPrimitive.Root>
  );
};
