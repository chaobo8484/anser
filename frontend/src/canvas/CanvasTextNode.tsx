import {
  memo,
  useEffect,
  useRef,
  useState,
  type CSSProperties,
  type KeyboardEvent as ReactKeyboardEvent,
  type PointerEvent as ReactPointerEvent,
} from 'react'
import {
  Bold,
  Check,
  Copy,
  Eraser,
  Highlighter,
  Image as ImageIcon,
  Italic,
  Pencil,
  Strikethrough,
  Trash2,
  Underline,
} from 'lucide-react'
import { Video, VideoPlayer, VideoSkin } from '@videojs/react/video'
import { I18nProvider } from '@videojs/react/i18n'
import { ArcTooltip, ArcTooltipProvider } from '../components/arc/tooltip/tooltip'
import { HoldToConfirmIconButton } from '../components/arc/hold-to-confirm/hold-to-confirm'
import {
  MEDIA_DEFAULT_HEIGHT,
  MEDIA_DEFAULT_WIDTH,
  NOTE_BASE_FONT_SIZE,
  NOTE_MAX_FONT_SIZE,
  NOTE_MIN_FONT_SIZE,
  NOTE_MIN_WIDTH,
  TITLE_MAX_SIZE,
  TITLE_MIN_SIZE,
  clampTitleSize,
  type CanvasMediaNode,
  type CanvasNoteNode,
  type CanvasResizeDir,
  type CanvasTitleNode,
} from './canvas-nodes'
import CanvasMarkdown from './canvas-markdown'
import { editorDomToMarkdown, markdownToEditorHtml } from './canvas-editor-markdown'
import {
  DEFAULT_HIGHLIGHT_COLOR,
  HIGHLIGHT_COLORS,
  highlightColorValue,
  isHighlightColorKey,
  type HighlightColorKey,
} from './canvas-highlight'
import { readRecentColors, writeRecentColors } from './canvas-settings'
import { TITLE_COLORS, applyCanvasColorVars, canvasColorVars } from './canvas-color'
import { usePresence } from '../shared/use-presence'

/**
 * A freym-style text node on the canvas.
 *
 * Two shapes, both edited in place:
 *   title  display headline with a numeric font-size field; drag any edge/corner to scale it.
 *          Enter commits / Shift+Enter breaks line.
 *   note   warm paper card with Markdown rendering; Cmd/Ctrl+Enter commits, edges resize width.
 *
 * Cmd/Ctrl+B and Cmd/Ctrl+I wrap the selection with ** / * while editing.
 */

export interface CanvasTextLabels {
  edit: string
  copy: string
  copied: string
  delete: string
  deleteHint: string
  notePlaceholder: string
  mediaPlaceholder: string
  mediaPick: string
  webInteract: string
  play: string
  pause: string
  fontSize: string
  color: string
  customColor: string
  bold: string
  italic: string
  strikethrough: string
  underline: string
  highlight: string
  highlightClear: string
}

interface Props {
  node: CanvasTitleNode | CanvasNoteNode | CanvasMediaNode
  selected: boolean
  /** True when this is the only selected node; floating controls show only then. */
  single: boolean
  editing: boolean
  /** True while a media node is in interactive mode (video controls usable, no dragging). */
  interactive: boolean
  /** Stacking order inside the canvas stage; higher paints above earlier nodes. */
  zIndex?: number
  onInteractChange: (active: boolean) => void
  /** Select the whole text when editing starts (newly created titles). */
  selectAll: boolean
  resizing: boolean
  /** Incremented by the parent when Ctrl/Cmd+C copies this node, to flash the check icon. */
  copySignal: number
  labels: CanvasTextLabels
  onStartEdit: () => void
  /** Double-clicking a title/note starts editing and frames it in the viewport. */
  onFocus?: () => void
  onCommit: (text: string) => void
  onCancel: () => void
  onChangeSize: (size: number) => void
  onChangeColor: (color: string) => void
  onPickMedia: () => void
  onMediaAspect: (ratio: number, naturalW: number, naturalH: number, duration?: number) => void
  onDelete: () => void
  onNodePointerDown: (e: ReactPointerEvent<HTMLDivElement>) => void
  onNodePointerMove: (e: ReactPointerEvent<HTMLDivElement>) => void
  onNodePointerUp: (e: ReactPointerEvent<HTMLDivElement>) => void
  onResizeStart: (e: ReactPointerEvent<HTMLDivElement>, dir: CanvasResizeDir) => void
}

const TITLE_HANDLES: CanvasResizeDir[] = ['n', 's', 'e', 'w', 'ne', 'nw', 'se', 'sw']

type FormatKind = 'bold' | 'italic' | 'strikethrough' | 'underline'

function formatDuration(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds <= 0) return '0:00'
  const total = Math.floor(seconds)
  const h = Math.floor(total / 3600)
  const m = Math.floor((total % 3600) / 60)
  const s = total % 60
  return h > 0
    ? `${h}:${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`
    : `${m}:${String(s).padStart(2, '0')}`
}

const FORMAT_DEFS: { kind: FormatKind; Icon: typeof Bold }[] = [
  { kind: 'bold', Icon: Bold },
  { kind: 'italic', Icon: Italic },
  { kind: 'strikethrough', Icon: Strikethrough },
  { kind: 'underline', Icon: Underline },
]

const FORMAT_COMMANDS: Record<FormatKind, string> = {
  bold: 'bold',
  italic: 'italic',
  strikethrough: 'strikeThrough',
  underline: 'underline',
}

function clampNoteFontSize(size: number): number {
  return Math.max(NOTE_MIN_FONT_SIZE, Math.min(NOTE_MAX_FONT_SIZE, Math.round(size)))
}

function imageHasAlpha(img: HTMLImageElement): boolean {
  try {
    const w0 = img.naturalWidth || img.width
    const h0 = img.naturalHeight || img.height
    if (w0 <= 0 || h0 <= 0) return false
    const max = 64
    const scale = Math.min(1, max / Math.max(w0, h0))
    const w = Math.max(1, Math.round(w0 * scale))
    const h = Math.max(1, Math.round(h0 * scale))
    const canvas = document.createElement('canvas')
    canvas.width = w
    canvas.height = h
    const ctx = canvas.getContext('2d', { willReadFrequently: true })
    if (!ctx) return false
    ctx.clearRect(0, 0, w, h)
    ctx.drawImage(img, 0, 0, w, h)
    const data = ctx.getImageData(0, 0, w, h).data
    for (let i = 3; i < data.length; i += 4) {
      if (data[i] < 250) return true
    }
  } catch {
    return false
  }
  return false
}

function imageBlobToPng(blob: Blob): Promise<Blob | null> {
  return new Promise((resolve) => {
    const url = URL.createObjectURL(blob)
    const img = new Image()
    const finish = (out: Blob | null) => {
      URL.revokeObjectURL(url)
      resolve(out)
    }
    img.onload = () => {
      try {
        const canvas = document.createElement('canvas')
        canvas.width = Math.max(1, img.naturalWidth)
        canvas.height = Math.max(1, img.naturalHeight)
        const ctx = canvas.getContext('2d')
        if (!ctx) {
          finish(null)
          return
        }
        ctx.drawImage(img, 0, 0)
        canvas.toBlob((out) => finish(out), 'image/png')
      } catch {
        finish(null)
      }
    }
    img.onerror = () => finish(null)
    img.src = url
  })
}

function videoFirstFrameToPng(src: string): Promise<Blob | null> {
  return new Promise((resolve) => {
    const video = document.createElement('video')
    video.preload = 'auto'
    video.muted = true
    video.playsInline = true
    let done = false
    const finish = (out: Blob | null) => {
      if (done) return
      done = true
      resolve(out)
    }
    video.onloadeddata = () => {
      try {
        const canvas = document.createElement('canvas')
        canvas.width = Math.max(1, video.videoWidth)
        canvas.height = Math.max(1, video.videoHeight)
        const ctx = canvas.getContext('2d')
        if (!ctx) {
          finish(null)
          return
        }
        ctx.drawImage(video, 0, 0, canvas.width, canvas.height)
        canvas.toBlob((out) => finish(out), 'image/png')
      } catch {
        finish(null)
      }
    }
    video.onerror = () => finish(null)
    video.src = src
  })
}

async function copyMediaNodeToClipboard(node: CanvasMediaNode): Promise<boolean> {
  if (!node.src) return false
  const clip = navigator.clipboard
  if (!clip || typeof ClipboardItem === 'undefined') return false
  try {
    const response = await fetch(node.src)
    const blob = await response.blob()
    if (node.mediaType === 'image') {
      const png = blob.type === 'image/png' ? blob : await imageBlobToPng(blob)
      if (!png) return false
      await clip.write([new ClipboardItem({ 'image/png': png })])
      return true
    }
    try {
      const type = blob.type || 'video/mp4'
      await clip.write([new ClipboardItem({ [type]: blob })])
      return true
    } catch {
      // Chromium clipboard does not accept video blobs on every platform;
      // fall back to copying the first frame as an image.
    }
    const frame = await videoFirstFrameToPng(node.src)
    if (!frame) return false
    await clip.write([new ClipboardItem({ 'image/png': frame })])
    return true
  } catch {
    return false
  }
}

function FormatBar({
  open,
  labels,
  onFormat,
  color,
  onChangeColor,
  fontSize,
  fontSizeMin,
  fontSizeMax,
  fontSizeClamp,
  onChangeFontSize,
}: {
  open: boolean
  labels: CanvasTextLabels
  onFormat: (kind: FormatKind) => void
  color?: string
  onChangeColor?: (color: string) => void
  fontSize?: number
  fontSizeMin?: number
  fontSizeMax?: number
  fontSizeClamp?: (size: number) => number
  onChangeFontSize?: (size: number) => void
}) {
  const presence = usePresence(open, 180)
  if (!presence.mounted) return null
  return (
    <ArcTooltipProvider>
      <div
        className="canvas-tool canvas-format"
        data-state={presence.state}
        onPointerDown={(e) => e.stopPropagation()}
      >
        {FORMAT_DEFS.map(({ kind, Icon }) => (
          <ArcTooltip key={kind} content={labels[kind]} side="top">
            <button
              type="button"
              className="canvas-size canvas-size--icon"
              aria-label={labels[kind]}
              onMouseDown={(e) => e.preventDefault()}
              onClick={() => onFormat(kind)}
            >
              <Icon size={14} strokeWidth={2} />
            </button>
          </ArcTooltip>
        ))}
        {onChangeColor ? (
          <TitleColorPicker
            value={color}
            label={labels.color}
            customLabel={labels.customColor}
            onChange={onChangeColor}
          />
        ) : null}
        <HighlightColorTool labels={labels} />
        {fontSize !== undefined && onChangeFontSize ? (
          <>
            <span className="canvas-size-sep" aria-hidden="true" />
            <FontSizeField
              value={fontSize}
              label={labels.fontSize}
              min={fontSizeMin}
              max={fontSizeMax}
              format={fontSizeClamp}
              onChange={onChangeFontSize}
            />
          </>
        ) : null}
      </div>
    </ArcTooltipProvider>
  )
}

const HIGHLIGHT_COLOR_STORAGE_KEY = 'anser:canvas.highlight-color'

function readHighlightColor(): HighlightColorKey {
  try {
    const raw = localStorage.getItem(HIGHLIGHT_COLOR_STORAGE_KEY)
    if (isHighlightColorKey(raw)) return raw
  } catch {
    // Ignore storage errors.
  }
  return DEFAULT_HIGHLIGHT_COLOR
}

function writeHighlightColor(color: HighlightColorKey) {
  try {
    localStorage.setItem(HIGHLIGHT_COLOR_STORAGE_KEY, color)
  } catch {
    // Ignore storage errors.
  }
}

function highlightClassName(color: HighlightColorKey): string {
  return `canvas-highlight canvas-highlight--${color}`
}

function highlightColorOfElement(el: Element): HighlightColorKey {
  const cls = Array.from(el.classList).find((c) => c.startsWith('canvas-highlight--'))
  const key = cls?.slice('canvas-highlight--'.length)
  return isHighlightColorKey(key) ? key : DEFAULT_HIGHLIGHT_COLOR
}

function activeEditorSelection(): { sel: Selection; range: Range; editor: HTMLElement } | null {
  const sel = window.getSelection()
  if (!sel || sel.rangeCount === 0 || sel.isCollapsed) return null
  const range = sel.getRangeAt(0)
  const ancestor =
    range.commonAncestorContainer.nodeType === Node.ELEMENT_NODE
      ? (range.commonAncestorContainer as HTMLElement)
      : range.commonAncestorContainer.parentElement
  const editor =
    ancestor?.closest<HTMLElement>('.canvas-title__editor, .canvas-note__editor') ?? null
  if (!editor) return null
  return { sel, range, editor }
}

function unwrapHighlightMarks(editor: HTMLElement, marks: HTMLElement[]) {
  for (const mark of marks) {
    const parent = mark.parentNode
    if (!parent) continue
    while (mark.firstChild) parent.insertBefore(mark.firstChild, mark)
    parent.removeChild(mark)
  }
  editor.normalize()
}

function selectionTextEntries(
  range: Range,
  editor: HTMLElement,
): { node: Text; start: number; end: number }[] {
  const entries: { node: Text; start: number; end: number }[] = []
  const walker = document.createTreeWalker(editor, NodeFilter.SHOW_TEXT)
  let node = walker.nextNode() as Text | null
  while (node) {
    if (node.data.length > 0 && range.intersectsNode(node)) {
      let start = 0
      let end = node.data.length
      if (node === range.startContainer) start = range.startOffset
      if (node === range.endContainer) end = range.endOffset
      if (end > start) entries.push({ node, start, end })
    }
    node = walker.nextNode() as Text | null
  }
  return entries
}

function makeTextColorSpan(color: string): HTMLElement {
  const span = document.createElement('span')
  span.className = 'canvas-text-color'
  span.setAttribute('data-color', color)
  applyCanvasColorVars(span, color)
  return span
}

function wrapSelectionTextColor(color: string): boolean {
  const ctx = activeEditorSelection()
  if (!ctx) return false
  const entries = selectionTextEntries(ctx.range, ctx.editor)
  const created: HTMLElement[] = []
  for (const entry of entries) {
    let target = entry.node
    if (entry.start > 0) target = target.splitText(entry.start)
    const length = entry.end - entry.start
    if (length < target.data.length) target.splitText(length)
    if (!target.parentNode) continue
    const span = makeTextColorSpan(color)
    target.parentNode.insertBefore(span, target)
    span.appendChild(target)
    created.push(span)
  }
  if (created.length === 0) return false
  const nextRange = document.createRange()
  nextRange.setStartBefore(created[0]!)
  nextRange.setEndAfter(created[created.length - 1]!)
  ctx.sel.removeAllRanges()
  ctx.sel.addRange(nextRange)
  return true
}

function colorAllEditorText(editor: HTMLElement, color: string) {
  const offsets = captureEditorSelection(editor)
  clearInlineTextColors(editor)
  const textNodes: Text[] = []
  const walker = document.createTreeWalker(editor, NodeFilter.SHOW_TEXT)
  let node = walker.nextNode() as Text | null
  while (node) {
    if (node.data.trim().length > 0) textNodes.push(node)
    node = walker.nextNode() as Text | null
  }
  for (const textNode of textNodes) {
    const parent = textNode.parentNode
    if (!parent) continue
    const span = makeTextColorSpan(color)
    parent.insertBefore(span, textNode)
    span.appendChild(textNode)
  }
  if (offsets) restoreEditorSelection(editor, offsets)
}

function applySelectionHighlight(colorKey: HighlightColorKey, toggleOffSame: boolean): boolean {
  const ctx = activeEditorSelection()
  if (!ctx) return false
  const { sel, range, editor } = ctx
  const marks = Array.from(editor.querySelectorAll<HTMLElement>('mark')).filter((mark) =>
    range.intersectsNode(mark),
  )
  if (marks.length > 0) {
    if (toggleOffSame && marks.every((mark) => highlightColorOfElement(mark) === colorKey)) {
      unwrapHighlightMarks(editor, marks)
      return true
    }
    for (const mark of marks) mark.className = highlightClassName(colorKey)
    return true
  }

  const entries: { node: Text; start: number; end: number }[] = []
  const walker = document.createTreeWalker(editor, NodeFilter.SHOW_TEXT)
  let node = walker.nextNode() as Text | null
  while (node) {
    if (node.data.length > 0 && range.intersectsNode(node)) {
      let start = 0
      let end = node.data.length
      if (node === range.startContainer) start = range.startOffset
      if (node === range.endContainer) end = range.endOffset
      if (end > start) entries.push({ node, start, end })
    }
    node = walker.nextNode() as Text | null
  }

  const created: HTMLElement[] = []
  for (const entry of entries) {
    let target = entry.node
    if (entry.start > 0) target = target.splitText(entry.start)
    const length = entry.end - entry.start
    if (length < target.data.length) target.splitText(length)
    if (!target.parentNode || target.parentElement?.closest('mark')) continue
    const mark = document.createElement('mark')
    mark.className = highlightClassName(colorKey)
    target.parentNode.insertBefore(mark, target)
    mark.appendChild(target)
    created.push(mark)
  }
  if (created.length > 0) {
    const nextRange = document.createRange()
    nextRange.setStartBefore(created[0]!)
    nextRange.setEndAfter(created[created.length - 1]!)
    sel.removeAllRanges()
    sel.addRange(nextRange)
  }
  return created.length > 0
}

function currentEditorElement(): HTMLElement | null {
  const sel = window.getSelection()
  if (!sel || sel.rangeCount === 0) return null
  const node = sel.getRangeAt(0).commonAncestorContainer
  const el =
    node.nodeType === Node.ELEMENT_NODE ? (node as HTMLElement) : node.parentElement
  return el?.closest<HTMLElement>('.canvas-title__editor, .canvas-note__editor') ?? null
}

function captureEditorSelection(
  editor: HTMLElement,
): { start: number; end: number } | null {
  const sel = window.getSelection()
  if (!sel || sel.rangeCount === 0) return null
  const range = sel.getRangeAt(0)
  if (!editor.contains(range.startContainer) || !editor.contains(range.endContainer)) {
    return null
  }
  const probe = document.createRange()
  probe.selectNodeContents(editor)
  probe.setEnd(range.startContainer, range.startOffset)
  const start = probe.toString().length
  probe.setEnd(range.endContainer, range.endOffset)
  const end = probe.toString().length
  return { start, end }
}

function restoreEditorSelection(editor: HTMLElement, offsets: { start: number; end: number }) {
  const sel = window.getSelection()
  if (!sel) return
  let startNode: Text | null = null
  let endNode: Text | null = null
  let startOffset = 0
  let endOffset = 0
  let position = 0
  const walker = document.createTreeWalker(editor, NodeFilter.SHOW_TEXT)
  let node = walker.nextNode() as Text | null
  while (node) {
    const next = position + node.data.length
    if (!startNode && offsets.start <= next) {
      startNode = node
      startOffset = Math.max(0, offsets.start - position)
    }
    if (!endNode && offsets.end <= next) {
      endNode = node
      endOffset = Math.max(0, offsets.end - position)
    }
    position = next
    node = walker.nextNode() as Text | null
  }
  const range = document.createRange()
  if (startNode) range.setStart(startNode, startOffset)
  else {
    range.selectNodeContents(editor)
    range.collapse(false)
  }
  if (endNode) range.setEnd(endNode, endOffset)
  else range.collapse(false)
  sel.removeAllRanges()
  sel.addRange(range)
}

function clearInlineTextColors(editor: HTMLElement) {
  const spans = Array.from(editor.querySelectorAll<HTMLElement>('span'))
  for (const span of spans) {
    const hasColor =
      !!span.style.color ||
      !!span.style.getPropertyValue('--canvas-color-light') ||
      span.hasAttribute('data-color') ||
      span.classList.contains('canvas-text-color')
    if (!hasColor) continue
    span.style.removeProperty('color')
    span.style.removeProperty('--canvas-color-light')
    span.style.removeProperty('--canvas-color-dark')
    span.removeAttribute('data-color')
    span.classList.remove('canvas-text-color')
    if (span.attributes.length === 0) {
      const parent = span.parentNode
      if (!parent) continue
      while (span.firstChild) parent.insertBefore(span.firstChild, span)
      parent.removeChild(span)
    }
  }
  editor.normalize()
}

function applyEditorTextColor(
  isTitle: boolean,
  color: string,
  onChangeColor?: (color: string) => void,
) {
  const editor = currentEditorElement()
  if (!editor) return
  if (activeEditorSelection()) {
    wrapSelectionTextColor(color)
    return
  }
  if (isTitle && onChangeColor) {
    const offsets = captureEditorSelection(editor)
    clearInlineTextColors(editor)
    onChangeColor(color)
    if (offsets) restoreEditorSelection(editor, offsets)
    return
  }
  colorAllEditorText(editor, color)
}

function removeSelectionHighlight(): boolean {
  const ctx = activeEditorSelection()
  if (!ctx) return false
  const marks = Array.from(ctx.editor.querySelectorAll<HTMLElement>('mark')).filter((mark) =>
    ctx.range.intersectsNode(mark),
  )
  if (marks.length === 0) return false
  unwrapHighlightMarks(ctx.editor, marks)
  return true
}

function HighlightColorTool({ labels }: { labels: CanvasTextLabels }) {
  const [open, setOpen] = useState(false)
  const [color, setColor] = useState<HighlightColorKey>(() => readHighlightColor())
  const wrapRef = useRef<HTMLSpanElement>(null)

  useEffect(() => {
    if (!open) return
    const onDown = (e: PointerEvent) => {
      if (wrapRef.current?.contains(e.target as Node)) return
      setOpen(false)
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setOpen(false)
    }
    document.addEventListener('pointerdown', onDown, true)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('pointerdown', onDown, true)
      document.removeEventListener('keydown', onKey)
    }
  }, [open])

  const chooseColor = (next: HighlightColorKey) => {
    setColor(next)
    writeHighlightColor(next)
    applySelectionHighlight(next, false)
    setOpen(false)
  }

  return (
    <span className="canvas-color-wrap canvas-hl-wrap" ref={wrapRef}>
      <button
        type="button"
        className={`canvas-color-btn canvas-hl-btn${open ? ' open' : ''}`}
        aria-label={labels.highlight}
        aria-expanded={open}
        title={labels.highlight}
        onMouseDown={(e) => e.preventDefault()}
        onClick={() => setOpen((v) => !v)}
      >
        <Highlighter size={14} strokeWidth={2} />
        <span
          className="canvas-hl-strip"
          style={{ background: highlightColorValue(color) }}
          aria-hidden="true"
        />
      </button>
      {open ? (
        <div className="canvas-color-pop canvas-hl-pop" role="group" aria-label={labels.highlight}>
          <div className="canvas-color-grid canvas-hl-grid">
            {HIGHLIGHT_COLORS.map((item) => (
              <button
                key={item.key}
                type="button"
                className={`canvas-color-dot canvas-hl-dot${color === item.key ? ' on' : ''}`}
                style={{ background: item.value }}
                title={item.key}
                aria-label={item.key}
                onMouseDown={(e) => e.preventDefault()}
                onClick={() => chooseColor(item.key)}
              >
                {color === item.key ? <Check size={11} strokeWidth={3} /> : null}
              </button>
            ))}
          </div>
          <button
            type="button"
            className="canvas-hl-clear"
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => {
              removeSelectionHighlight()
              setOpen(false)
            }}
          >
            <Eraser size={12} strokeWidth={2} />
            <span>{labels.highlightClear}</span>
          </button>
        </div>
      ) : null}
    </span>
  )
}

function applyFormatCommand(kind: FormatKind) {
  const ctx = activeEditorSelection()
  const offsets = ctx ? captureEditorSelection(ctx.editor) : null
  document.execCommand('styleWithCSS', false, 'false')
  document.execCommand(FORMAT_COMMANDS[kind])
  // execCommand may expand or shift the range after wrapping/unwrapping nodes.
  // Restore the original text offsets so the selection stays on the same text.
  if (ctx && offsets) restoreEditorSelection(ctx.editor, offsets)
}

function focusEditorAt(el: HTMLElement, selectAll: boolean) {
  el.focus()
  const sel = window.getSelection()
  if (!sel) return
  const range = document.createRange()
  range.selectNodeContents(el)
  if (!selectAll) range.collapse(false)
  sel.removeAllRanges()
  sel.addRange(range)
}

function TitleEditor({
  initial,
  selectAll,
  labels,
  onCommit,
  onCancel,
}: {
  initial: string
  selectAll: boolean
  labels: CanvasTextLabels
  onCommit: (text: string) => void
  onCancel: () => void
}) {
  const ref = useRef<HTMLDivElement>(null)
  const doneRef = useRef(false)
  const initialHtml = useRef(markdownToEditorHtml(initial))

  useEffect(() => {
    const id = requestAnimationFrame(() => {
      const el = ref.current
      if (el) focusEditorAt(el, selectAll)
    })
    return () => cancelAnimationFrame(id)
  }, [selectAll])

  const finish = (commit: boolean) => {
    if (doneRef.current) return
    doneRef.current = true
    if (commit) onCommit(ref.current ? editorDomToMarkdown(ref.current) : initial)
    else onCancel()
  }

  const onKeyDown = (e: ReactKeyboardEvent<HTMLDivElement>) => {
    if (e.nativeEvent.isComposing) return
    const mod = e.metaKey || e.ctrlKey
    const key = e.key.toLowerCase()
    if (mod && (key === 'z' || key === 'y')) return
    if (mod && key === 'b') {
      e.preventDefault()
      applyFormatCommand('bold')
      return
    }
    if (mod && key === 'i') {
      e.preventDefault()
      applyFormatCommand('italic')
      return
    }
    if (mod && key === 'u') {
      e.preventDefault()
      applyFormatCommand('underline')
      return
    }
    if (mod && e.shiftKey && key === 'h') {
      e.preventDefault()
      applySelectionHighlight(readHighlightColor(), true)
      return
    }
    if (mod && e.shiftKey && (key === 'x' || key === 's')) {
      e.preventDefault()
      applyFormatCommand('strikethrough')
      return
    }
    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault()
      finish(true)
      return
    }
    if (e.key === 'Enter' && e.shiftKey) {
      e.preventDefault()
      document.execCommand('insertLineBreak')
      return
    }
    if (e.key === 'Escape') {
      e.preventDefault()
      finish(false)
    }
  }

  return (
    <>
      <div
        ref={ref}
        className="canvas-title__body canvas-title__editor nodrag nowheel"
        contentEditable
        suppressContentEditableWarning
        spellCheck={false}
        dangerouslySetInnerHTML={{ __html: initialHtml.current }}
        onKeyDown={onKeyDown}
        onBlur={(e) => {
          const next = e.relatedTarget as HTMLElement | null
          if (next?.closest?.('.canvas-format')) return
          finish(true)
        }}
        onPointerDown={(e) => e.stopPropagation()}
        onDoubleClick={(e) => e.stopPropagation()}
      />
    </>
  )
}

function NoteEditor({
  initial,
  placeholder,
  labels,
  onCommit,
  onCancel,
}: {
  initial: string
  placeholder: string
  labels: CanvasTextLabels
  onCommit: (text: string) => void
  onCancel: () => void
}) {
  const ref = useRef<HTMLDivElement>(null)
  const doneRef = useRef(false)
  const initialHtml = useRef(markdownToEditorHtml(initial))

  useEffect(() => {
    const id = requestAnimationFrame(() => {
      const el = ref.current
      if (el) focusEditorAt(el, false)
    })
    return () => cancelAnimationFrame(id)
  }, [])

  const finish = (commit: boolean) => {
    if (doneRef.current) return
    doneRef.current = true
    if (commit) onCommit(ref.current ? editorDomToMarkdown(ref.current) : initial)
    else onCancel()
  }

  const onKeyDown = (e: ReactKeyboardEvent<HTMLDivElement>) => {
    if (e.nativeEvent.isComposing) return
    const mod = e.metaKey || e.ctrlKey
    const key = e.key.toLowerCase()
    if (mod && (key === 'z' || key === 'y')) return
    if (mod && key === 'b') {
      e.preventDefault()
      applyFormatCommand('bold')
      return
    }
    if (mod && key === 'i') {
      e.preventDefault()
      applyFormatCommand('italic')
      return
    }
    if (mod && key === 'u') {
      e.preventDefault()
      applyFormatCommand('underline')
      return
    }
    if (mod && e.shiftKey && key === 'h') {
      e.preventDefault()
      applySelectionHighlight(readHighlightColor(), true)
      return
    }
    if (mod && e.shiftKey && (key === 'x' || key === 's')) {
      e.preventDefault()
      applyFormatCommand('strikethrough')
      return
    }
    if (e.key === 'Escape' || (e.key === 'Enter' && mod)) {
      e.preventDefault()
      finish(true)
    }
  }

  const onInput = () => {
    const el = ref.current
    if (!el) return
    if ((el.textContent ?? '') === '' && el.innerHTML === '<br>') el.innerHTML = ''
  }

  return (
    <>
      <div
        ref={ref}
        className="canvas-note__body canvas-note__editor nodrag nowheel"
        contentEditable
        suppressContentEditableWarning
        spellCheck
        data-placeholder={placeholder}
        dangerouslySetInnerHTML={{ __html: initialHtml.current }}
        onInput={onInput}
        onKeyDown={onKeyDown}
        onBlur={(e) => {
          const next = e.relatedTarget as HTMLElement | null
          if (next?.closest?.('.canvas-format')) return
          finish(true)
        }}
        onPointerDown={(e) => e.stopPropagation()}
        onDoubleClick={(e) => e.stopPropagation()}
      />
    </>
  )
}

/** Numeric font-size field shown in the floating pill for titles and notes. */
function FontSizeField({
  value,
  label,
  onChange,
  min = TITLE_MIN_SIZE,
  max = TITLE_MAX_SIZE,
  format = clampTitleSize,
}: {
  value: number
  label: string
  onChange: (size: number) => void
  min?: number
  max?: number
  format?: (size: number) => number
}) {
  const [draft, setDraft] = useState(String(value))
  const focusedRef = useRef(false)

  useEffect(() => {
    if (!focusedRef.current) setDraft(String(value))
  }, [value])

  const commit = (raw: string) => {
    if (raw.trim() === '') return
    const n = Number(raw)
    if (!Number.isFinite(n)) return
    onChange(format(n))
  }

  return (
    <span className="canvas-size-field">
      <input
        type="number"
        className="canvas-size-input"
        aria-label={label}
        min={min}
        max={max}
        step={1}
        value={draft}
        onFocus={() => {
          focusedRef.current = true
        }}
        onChange={(e) => {
          setDraft(e.target.value)
          commit(e.target.value)
        }}
        onBlur={() => {
          focusedRef.current = false
          setDraft(String(value))
        }}
        onKeyDown={(e) => {
          if (e.key === 'Enter') e.currentTarget.blur()
          if (e.key === 'Escape') {
            setDraft(String(value))
            e.currentTarget.blur()
          }
        }}
        onPointerDown={(e) => e.stopPropagation()}
        onDoubleClick={(e) => e.stopPropagation()}
      />
      <span className="canvas-size-unit">px</span>
    </span>
  )
}

/** Colour swatch + popover palette for title text. */
function TitleColorPicker({
  value,
  label,
  customLabel,
  onChange,
}: {
  value?: string
  label: string
  customLabel: string
  onChange: (color: string) => void
}) {
  const [open, setOpen] = useState(false)
  const [recent, setRecent] = useState<string[]>(readRecentColors)
  const wrapRef = useRef<HTMLSpanElement>(null)

  const recordRecent = (color: string) => {
    const norm = color.toLowerCase()
    const next = [norm, ...readRecentColors().filter((c) => c !== norm)].slice(0, 2)
    writeRecentColors(next)
    setRecent(next)
  }

  const applyColor = (color: string) => {
    recordRecent(color)
    onChange(color)
  }

  useEffect(() => {
    if (!open) return
    const onDown = (e: PointerEvent) => {
      if (wrapRef.current?.contains(e.target as Node)) return
      setOpen(false)
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setOpen(false)
    }
    document.addEventListener('pointerdown', onDown, true)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('pointerdown', onDown, true)
      document.removeEventListener('keydown', onKey)
    }
  }, [open])

  return (
    <span className="canvas-color-wrap" ref={wrapRef}>
      <ArcTooltip content={label} side="top">
        <button
          type="button"
          className={`canvas-color-btn${open ? ' open' : ''}`}
          aria-label={label}
          aria-expanded={open}
          onMouseDown={(e) => e.preventDefault()}
          onClick={() => setOpen((v) => !v)}
        >
          <span
            className="canvas-color-swatch"
            style={value ? canvasColorVars(value) : undefined}
          />
        </button>
      </ArcTooltip>
      {open && (
        <div
          className="canvas-color-pop"
          role="group"
          aria-label={label}
          onMouseDown={(e) => e.preventDefault()}
        >
          <div className="canvas-color-grid">
            {TITLE_COLORS.map((color) => (
              <button
                key={color}
                type="button"
                className={`canvas-color-dot${value?.toLowerCase() === color ? ' on' : ''}`}
                style={canvasColorVars(color)}
                title={color}
                aria-label={color}
                onClick={() => {
                  applyColor(color)
                  setOpen(false)
                }}
              />
            ))}
            {[0, 1].map((i) => {
              const recentColor = recent[i]
              return recentColor ? (
                <button
                  key={`recent-${i}`}
                  type="button"
                  className={`canvas-color-dot${value?.toLowerCase() === recentColor ? ' on' : ''}`}
                  style={canvasColorVars(recentColor)}
                  title={`${customLabel} · ${recentColor}`}
                  aria-label={recentColor}
                  onClick={() => {
                    applyColor(recentColor)
                    setOpen(false)
                  }}
                />
              ) : (
                <span
                  key={`recent-${i}`}
                  className="canvas-color-dot canvas-color-recent-empty"
                  aria-hidden="true"
                />
              )
            })}
            <label
              className="canvas-color-dot canvas-color-rainbow"
              title={customLabel}
              aria-label={customLabel}
            >
              <input
                type="color"
                aria-label={customLabel}
                value={value && /^#[0-9a-fA-F]{6}$/.test(value) ? value : '#232323'}
                onChange={(e) => applyColor(e.target.value)}
              />
            </label>
          </div>
        </div>
      )}
    </span>
  )
}

function CanvasTextNode({
  node,
  selected,
  single,
  editing,
  interactive,
  zIndex,
  onInteractChange,
  selectAll,
  resizing,
  copySignal,
  labels,
  onStartEdit,
  onFocus,
  onCommit,
  onCancel,
  onChangeSize,
  onChangeColor,
  onPickMedia,
  onMediaAspect,
  onDelete,
  onNodePointerDown,
  onNodePointerMove,
  onNodePointerUp,
  onResizeStart,
}: Props) {
  const [copied, setCopied] = useState(false)
  const [imageTransparent, setImageTransparent] = useState(false)
  const copyTimer = useRef(0)
  const rootRef = useRef<HTMLDivElement>(null)
  useEffect(() => () => window.clearTimeout(copyTimer.current), [])

  useEffect(() => {
    setImageTransparent(false)
  }, [node.kind === 'media' ? node.src : ''])

  const flashCopied = () => {
    setCopied(true)
    window.clearTimeout(copyTimer.current)
    copyTimer.current = window.setTimeout(() => setCopied(false), 1500)
  }

  // Ctrl/Cmd+C on the selected node is handled by the canvas page; flash the icon.
  // Only react to a real signal change (not to being selected later).
  const lastCopySignalRef = useRef(copySignal)
  useEffect(() => {
    if (copySignal === lastCopySignalRef.current) return
    lastCopySignalRef.current = copySignal
    if (copySignal > 0) flashCopied()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [copySignal])

  const copyText = () => {
    if (node.kind === 'media') {
      void copyMediaNodeToClipboard(node).then((ok) => {
        if (ok) flashCopied()
      })
      return
    }
    const clip = navigator.clipboard
    if (!clip) return
    void clip
      .writeText(node.text)
      .then(flashCopied)
      .catch(() => {})
  }

  const isTitle = node.kind === 'title'
  const isMedia = node.kind === 'media'
  const isNote = node.kind === 'note'
  const noteFontSize = isNote
    ? Math.max(
        NOTE_MIN_FONT_SIZE,
        Math.min(
          NOTE_MAX_FONT_SIZE,
          Math.round(NOTE_BASE_FONT_SIZE * (node.scale ?? 1)),
        ),
      )
    : undefined
  // Presence keeps the action pill mounted through its pop-out animation.
  const toolPresence = usePresence(selected && single && !editing, 180)
  // Hide Video.js controls after 3s of pause; any pointer activity brings them back.
  const [controlsHidden, setControlsHidden] = useState(false)
  const pausedRef = useRef(true)
  const hideTimerRef = useRef(0)
  const clearHideTimer = () => {
    window.clearTimeout(hideTimerRef.current)
    hideTimerRef.current = 0
  }
  const scheduleHide = () => {
    clearHideTimer()
    hideTimerRef.current = window.setTimeout(() => setControlsHidden(true), 3000)
  }
  const wakeControls = () => {
    setControlsHidden(false)
    clearHideTimer()
    if (pausedRef.current) scheduleHide()
  }
  useEffect(() => {
    if (node.kind === 'media' && node.mediaType === 'video' && node.src) {
      pausedRef.current = true
      scheduleHide()
    }
    return clearHideTimer
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [node.kind === 'media' ? node.src : ''])
  // Tooltip size follows the media node's rendered size so resized images and
  // videos keep a proportional label (bigger node -> bigger tooltip).
  const mediaTooltipScale =
    node.kind === 'media'
      ? Math.min(
          8,
          Math.max(
            0.25,
            Math.sqrt(
              (Math.max(1, node.w) * Math.max(1, node.h)) /
                (MEDIA_DEFAULT_WIDTH * MEDIA_DEFAULT_HEIGHT),
            ),
          ),
        )
      : 1
  // Track live resizing too: while a handle is being dragged React does not
  // re-render, so update the tooltip scale from the element's actual box.
  const mediaTooltipKey = node.kind === 'media' ? node.id : ''
  useEffect(() => {
    if (!mediaTooltipKey) return
    const el = rootRef.current
    if (!el) return
    const apply = () => {
      const w = el.offsetWidth || 1
      const h = el.offsetHeight || 1
      const scale = Math.min(
        8,
        Math.max(
          0.25,
          Math.sqrt((w * h) / (MEDIA_DEFAULT_WIDTH * MEDIA_DEFAULT_HEIGHT)),
        ),
      )
      el.style.setProperty('--media-tooltip-scale', String(scale))
    }
    apply()
    if (typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(apply)
    observer.observe(el)
    return () => observer.disconnect()
  }, [mediaTooltipKey])
  const className =
    (isTitle
      ? 'canvas-text canvas-title'
      : isMedia
        ? `canvas-text canvas-media${node.mediaType === 'image' && imageTransparent ? ' canvas-media--transparent' : ''}${controlsHidden ? ' canvas-media--controls-hidden' : ''}${interactive ? ' canvas-media--interactive' : ''}`
        : 'canvas-text canvas-note')
  const style = isTitle
    ? {
        transform: `translate(${node.x}px, ${node.y}px)`,
        fontSize: `${node.size}px`,
        zIndex,
        ...(node.color ? canvasColorVars(node.color) : {}),
      }
    : isMedia
      ? ({
          transform: `translate(${node.x}px, ${node.y}px)`,
          width: `${node.w}px`,
          height: `${node.h}px`,
          zIndex,
          '--media-tooltip-scale': mediaTooltipScale,
        } as CSSProperties)
      : ({
          transform: `translate(${node.x}px, ${node.y}px)`,
          width: `${node.w}px`,
          minWidth: `${NOTE_MIN_WIDTH}px`,
          zIndex,
          ...(node.h ? { minHeight: `${node.h}px` } : {}),
          '--canvas-note-scale': node.scale ?? 1,
        } as CSSProperties)

  return (
    <div
      ref={rootRef}
      className={`${className}${selected ? ' selected' : ''}${editing ? ' editing' : ''}${resizing ? ' resizing' : ''}`}
      style={style}
      data-node-id={node.id}
      onPointerDown={onNodePointerDown}
      onPointerMove={(e) => {
        if (isMedia) wakeControls()
        onNodePointerMove(e)
      }}
      onPointerEnter={() => {
        if (isMedia) wakeControls()
      }}
      onPointerUp={onNodePointerUp}
      onPointerCancel={onNodePointerUp}
      onDoubleClick={(e) => {
        e.stopPropagation()
        if (node.kind === 'media') {
          // Video nodes behave like web nodes: double-click toggles interactive
          // mode instead of replacing the file. Images have nothing to interact
          // with, so double-click still opens the replace picker.
          if (node.mediaType === 'video' && node.src) onInteractChange(!interactive)
          else onPickMedia()
        } else if (!editing) {
          onStartEdit()
          onFocus?.()
        }
      }}
    >
      <FormatBar
        open={editing}
        labels={labels}
        onFormat={applyFormatCommand}
        color={isTitle ? node.color : undefined}
        onChangeColor={(color) => applyEditorTextColor(isTitle, color, onChangeColor)}
        fontSize={isTitle ? node.size : isNote ? noteFontSize : undefined}
        fontSizeMin={isTitle ? TITLE_MIN_SIZE : NOTE_MIN_FONT_SIZE}
        fontSizeMax={isTitle ? TITLE_MAX_SIZE : NOTE_MAX_FONT_SIZE}
        fontSizeClamp={isTitle ? clampTitleSize : clampNoteFontSize}
        onChangeFontSize={isTitle || isNote ? onChangeSize : undefined}
      />
      {toolPresence.mounted && (
        <ArcTooltipProvider>
          <div
            className="canvas-tool"
            data-state={toolPresence.state}
            onPointerDown={(e) => e.stopPropagation()}
          >
            {isTitle ? (
              <>
                <FontSizeField value={node.size} label={labels.fontSize} onChange={onChangeSize} />
                <span className="canvas-size-sep" aria-hidden="true" />
                <ArcTooltip content={labels.edit} side="top">
                  <button
                    type="button"
                    className="canvas-size canvas-size--icon"
                    aria-label={labels.edit}
                    onClick={onStartEdit}
                  >
                    <Pencil size={14} strokeWidth={2} />
                  </button>
                </ArcTooltip>
                <ArcTooltip content={copied ? labels.copied : labels.copy} side="top">
                  <button
                    type="button"
                    className={`canvas-size canvas-size--icon${copied ? ' copied' : ''}`}
                    aria-label={copied ? labels.copied : labels.copy}
                    onClick={copyText}
                  >
                    <span
                      key={copied ? 'check' : 'copy'}
                      className={`canvas-size__icon${copied ? ' canvas-size__icon--anim' : ''}`}
                    >
                      {copied ? (
                        <Check size={14} strokeWidth={2} />
                      ) : (
                        <Copy size={14} strokeWidth={2} />
                      )}
                    </span>
                  </button>
                </ArcTooltip>
                <span className="canvas-size-sep" aria-hidden="true" />
                <ArcTooltip content={labels.deleteHint} side="top">
                  <span className="canvas-hold-wrap">
                    <HoldToConfirmIconButton
                      className="canvas-size canvas-size--icon canvas-size--danger canvas-hold"
                      label={labels.delete}
                      hint={labels.deleteHint}
                      duration={700}
                      icon={<Trash2 size={14} strokeWidth={2} aria-hidden="true" />}
                      onConfirm={onDelete}
                    />
                  </span>
                </ArcTooltip>
              </>
            ) : isMedia ? (
              <>
                <ArcTooltip content={labels.mediaPick} side="top">
                  <button
                    type="button"
                    className="canvas-size canvas-size--icon"
                    aria-label={labels.mediaPick}
                    onClick={onPickMedia}
                  >
                    <Pencil size={14} strokeWidth={2} />
                  </button>
                </ArcTooltip>
                <ArcTooltip content={copied ? labels.copied : labels.copy} side="top">
                  <button
                    type="button"
                    className={`canvas-size canvas-size--icon${copied ? ' copied' : ''}`}
                    aria-label={copied ? labels.copied : labels.copy}
                    disabled={!node.src}
                    onClick={copyText}
                  >
                    <span
                      key={copied ? 'check' : 'copy'}
                      className={`canvas-size__icon${copied ? ' canvas-size__icon--anim' : ''}`}
                    >
                      {copied ? (
                        <Check size={14} strokeWidth={2} />
                      ) : (
                        <Copy size={14} strokeWidth={2} />
                      )}
                    </span>
                  </button>
                </ArcTooltip>
                <span className="canvas-size-sep" aria-hidden="true" />
                <ArcTooltip content={labels.deleteHint} side="top">
                  <span className="canvas-hold-wrap">
                    <HoldToConfirmIconButton
                      className="canvas-size canvas-size--icon canvas-size--danger canvas-hold"
                      label={labels.delete}
                      hint={labels.deleteHint}
                      duration={700}
                      icon={<Trash2 size={14} strokeWidth={2} aria-hidden="true" />}
                      onConfirm={onDelete}
                    />
                  </span>
                </ArcTooltip>
              </>
            ) : (
              <>
                <ArcTooltip content={labels.edit} side="top">
                  <button
                    type="button"
                    className="canvas-size canvas-size--icon"
                    aria-label={labels.edit}
                    onClick={onStartEdit}
                  >
                    <Pencil size={14} strokeWidth={2} />
                  </button>
                </ArcTooltip>
                <ArcTooltip content={copied ? labels.copied : labels.copy} side="top">
                  <button
                    type="button"
                    className={`canvas-size canvas-size--icon${copied ? ' copied' : ''}`}
                    aria-label={copied ? labels.copied : labels.copy}
                    onClick={copyText}
                  >
                    <span
                      key={copied ? 'check' : 'copy'}
                      className={`canvas-size__icon${copied ? ' canvas-size__icon--anim' : ''}`}
                    >
                      {copied ? (
                        <Check size={14} strokeWidth={2} />
                      ) : (
                        <Copy size={14} strokeWidth={2} />
                      )}
                    </span>
                  </button>
                </ArcTooltip>
                <span className="canvas-size-sep" aria-hidden="true" />
                <ArcTooltip content={labels.deleteHint} side="top">
                  <span className="canvas-hold-wrap">
                    <HoldToConfirmIconButton
                      className="canvas-size canvas-size--icon canvas-size--danger canvas-hold"
                      label={labels.delete}
                      hint={labels.deleteHint}
                      duration={700}
                      icon={<Trash2 size={14} strokeWidth={2} aria-hidden="true" />}
                      onConfirm={onDelete}
                    />
                  </span>
                </ArcTooltip>
              </>
            )}
          </div>
        </ArcTooltipProvider>
      )}

      {isMedia ? (
        <>
          <div className="canvas-media__inner">
            {node.src ? (
              node.mediaType === 'video' ? (
                <I18nProvider locale="zh-CN">
                  <VideoPlayer>
                    <VideoSkin className="canvas-media__player">
                      <Video
                        className="canvas-media__video"
                        src={node.src}
                        playsInline
                        onLoadedMetadata={(e) => {
                          const v = e.currentTarget
                          const dur = Number.isFinite(v.duration) ? v.duration : 0
                          if (v.videoWidth > 0 && v.videoHeight > 0) {
                            onMediaAspect(
                              v.videoWidth / v.videoHeight,
                              v.videoWidth,
                              v.videoHeight,
                              dur > 0 ? dur : undefined,
                            )
                          }
                        }}
                        onPlay={() => {
                          pausedRef.current = false
                          clearHideTimer()
                          setControlsHidden(false)
                        }}
                        onPause={() => {
                          pausedRef.current = true
                          wakeControls()
                        }}
                        onEnded={() => {
                          pausedRef.current = true
                          wakeControls()
                        }}
                      />
                    </VideoSkin>
                  </VideoPlayer>
                </I18nProvider>
              ) : (
                <img
                  className="canvas-media__image"
                  src={node.src}
                  alt=""
                  draggable={false}
                  onLoad={(e) => {
                    const img = e.currentTarget
                    if (img.naturalWidth > 0 && img.naturalHeight > 0) {
                      onMediaAspect(img.naturalWidth / img.naturalHeight, img.naturalWidth, img.naturalHeight)
                    }
                    setImageTransparent(imageHasAlpha(img))
                  }}
                />
              )
            ) : (
              <button
                type="button"
                className="canvas-media__placeholder"
                onClick={(e) => {
                  e.stopPropagation()
                  onPickMedia()
                }}
              >
                <ImageIcon size={26} strokeWidth={1.8} />
                <span>{labels.mediaPlaceholder}</span>
              </button>
            )}
          </div>
          {node.src ? (
            <div className="canvas-media__tooltip" role="tooltip">
              <span className="canvas-media__name">
                {node.name || (node.mediaType === 'video' ? 'Video' : 'Image')}
              </span>
              {node.naturalW && node.naturalH ? (
                <>
                  <span className="canvas-media__dot" aria-hidden="true">
                    ·
                  </span>
                  <span className="canvas-media__meta">
                    {node.naturalW}×{node.naturalH}
                  </span>
                </>
              ) : null}
              {node.mediaType === 'video' && node.duration ? (
                <>
                  <span className="canvas-media__dot" aria-hidden="true">
                    ·
                  </span>
                  <span className="canvas-media__meta">{formatDuration(node.duration)}</span>
                </>
              ) : null}
            </div>
          ) : null}
          {selected &&
            single &&
            TITLE_HANDLES.map((dir) => (
              <div
                key={dir}
                className={`canvas-title__handle canvas-media__handle canvas-title__handle--${dir}`}
                onPointerDown={(e) => onResizeStart(e, dir)}
              />
            ))}
        </>
      ) : isTitle ? (
        <>
          {editing ? (
            <TitleEditor
              initial={node.text}
              selectAll={selectAll}
              labels={labels}
              onCommit={onCommit}
              onCancel={onCancel}
            />
          ) : (
            <div className="canvas-title__body">
              <CanvasMarkdown text={node.text} />
            </div>
          )}
          {selected &&
            single &&
            !editing &&
            TITLE_HANDLES.map((dir) => (
              <div
                key={dir}
                className={`canvas-title__handle canvas-title__handle--${dir}`}
                onPointerDown={(e) => onResizeStart(e, dir)}
              />
            ))}
        </>
      ) : editing ? (
        <NoteEditor
          initial={node.text}
          placeholder={labels.notePlaceholder}
          labels={labels}
          onCommit={onCommit}
          onCancel={onCancel}
        />
      ) : (
        <>
          <div className={`canvas-note__body${node.text.trim() ? '' : ' canvas-note__placeholder'}`}>
            {node.text.trim() ? (
              <CanvasMarkdown text={node.text} />
            ) : (
              <span aria-hidden="true">{labels.notePlaceholder}</span>
            )}
          </div>
          {selected &&
            single &&
            !editing &&
            TITLE_HANDLES.map((dir) => (
              <div
                key={dir}
                className={`canvas-title__handle canvas-note__handle canvas-title__handle--${dir}`}
                onPointerDown={(e) => onResizeStart(e, dir)}
              />
            ))}
        </>
      )}
    </div>
  )
}

/**
 * Only re-render a node when its own data or selection/editing state changes.
 * Unchanged nodes (including future embedded previews) are skipped when another
 * node is dragged, or guides / selection change.
 */
export default memo(CanvasTextNode, (prev, next) => {
  return (
    prev.node === next.node &&
    prev.selected === next.selected &&
    prev.single === next.single &&
    prev.editing === next.editing &&
    prev.interactive === next.interactive &&
    prev.zIndex === next.zIndex &&
    prev.selectAll === next.selectAll &&
    prev.resizing === next.resizing &&
    prev.copySignal === next.copySignal &&
    prev.labels === next.labels
  )
})
