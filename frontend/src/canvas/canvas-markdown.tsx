import { memo } from 'react'
import ReactMarkdown, { type Components } from 'react-markdown'
import remarkGfm from 'remark-gfm'
import {
  DEFAULT_HIGHLIGHT_COLOR,
  isHighlightColorKey,
  type HighlightColorKey,
} from './canvas-highlight'
import { canvasColorVars } from './canvas-color'

/**
 * Markdown renderer shared by canvas titles, notes and the live editor.
 *
 * Supports GFM (bold, italic, strikethrough, lists, tables, task lists…)
 * plus a small `++underline++` extension lowered to a real `<u>` element.
 */

interface MdNode {
  type: string
  value?: string
  children?: MdNode[]
  [key: string]: unknown
}

const UNDERLINE_RE = /\+\+([^\n]+?)\+\+/g
const COLOR_TOKEN_RE = /\{color:(#[0-9a-fA-F]{3}|#[0-9a-fA-F]{6})\}|\{\/color\}|==/g
const HIGHLIGHT_COLOR_TOKEN_RE = /^\{(yellow|green|blue|pink|purple|orange|red|gray)\}/

function normalizeHexColor(raw: unknown): string | null {
  if (typeof raw !== 'string') return null
  let v = raw.trim().toLowerCase()
  if (/^#[0-9a-f]{3}$/.test(v)) {
    v = `#${v
      .slice(1)
      .split('')
      .map((c) => c + c)
      .join('')}`
  }
  return /^#[0-9a-f]{6}$/.test(v) ? v : null
}

function splitUnderline(text: string): MdNode[] {
  const out: MdNode[] = []
  let last = 0
  UNDERLINE_RE.lastIndex = 0
  let match: RegExpExecArray | null
  while ((match = UNDERLINE_RE.exec(text))) {
    if (match.index > last) out.push({ type: 'text', value: text.slice(last, match.index) })
    out.push({
      type: 'underline',
      children: [{ type: 'text', value: match[1]! }],
    })
    last = match.index + match[0].length
  }
  if (last < text.length) out.push({ type: 'text', value: text.slice(last) })
  return out.length ? out : [{ type: 'text', value: text }]
}

function remarkUnderline() {
  return (tree: MdNode) => {
    const walk = (node: MdNode) => {
      if (!Array.isArray(node.children)) return
      const next: MdNode[] = []
      for (const child of node.children) {
        if (child.type === 'text' && typeof child.value === 'string' && child.value.includes('++')) {
          next.push(...splitUnderline(child.value))
        } else {
          walk(child)
          next.push(child)
        }
      }
      node.children = next
    }
    walk(tree)
  }
}

type InlineFrame = {
  kind: 'highlight' | 'textColor'
  color: string
  children: MdNode[]
}

function transformInlineChildren(children: MdNode[]): MdNode[] {
  const root: MdNode[] = []
  const stack: InlineFrame[] = []
  const append = (node: MdNode) => {
    if (stack.length) stack[stack.length - 1]!.children.push(node)
    else root.push(node)
  }
  const appendText = (value: string) => {
    if (value) append({ type: 'text', value })
  }
  const closeFrame = () => {
    const frame = stack.pop()
    if (!frame || frame.children.length === 0) return
    append({ type: frame.kind, color: frame.color, children: frame.children })
  }

  const feedText = (text: string) => {
    let last = 0
    COLOR_TOKEN_RE.lastIndex = 0
    let match: RegExpExecArray | null
    while ((match = COLOR_TOKEN_RE.exec(text))) {
      const token = match[0]
      const index = match.index
      const end = index + token.length
      if (token === '==') {
        const prev = index > 0 ? text[index - 1]! : ''
        const next = end < text.length ? text[end]! : ''
        const top = stack[stack.length - 1]
        const canClose =
          !!top && top.kind === 'highlight' && prev !== '' && !/\s/.test(prev) && prev !== '='
        const canOpen = next !== '' && !/\s/.test(next) && next !== '='
        if (canClose) {
          appendText(text.slice(last, index))
          closeFrame()
          last = end
          continue
        }
        if (canOpen) {
          appendText(text.slice(last, index))
          let color: HighlightColorKey = DEFAULT_HIGHLIGHT_COLOR
          let consumed = end
          const colorMatch = HIGHLIGHT_COLOR_TOKEN_RE.exec(text.slice(end))
          if (colorMatch && isHighlightColorKey(colorMatch[1])) {
            color = colorMatch[1]
            consumed = end + colorMatch[0].length
          }
          stack.push({ kind: 'highlight', color, children: [] })
          last = consumed
          COLOR_TOKEN_RE.lastIndex = consumed
          continue
        }
        continue
      }
      if (token.startsWith('{color:')) {
        const color = normalizeHexColor(match[1])
        if (!color) continue
        appendText(text.slice(last, index))
        stack.push({ kind: 'textColor', color, children: [] })
        last = end
        continue
      }
      if (stack.length > 0 && stack[stack.length - 1]!.kind === 'textColor') {
        appendText(text.slice(last, index))
        closeFrame()
        last = end
      }
    }
    appendText(text.slice(last))
  }

  for (const child of children) {
    if (child.type === 'text' && typeof child.value === 'string') {
      feedText(child.value)
    } else {
      if (Array.isArray(child.children)) child.children = transformInlineChildren(child.children)
      append(child)
    }
  }
  while (stack.length) closeFrame()
  return root
}

function remarkInlineFormat() {
  return (tree: MdNode) => {
    if (Array.isArray(tree.children)) tree.children = transformInlineChildren(tree.children)
  }
}

type RehypeHandlerState = {
  all: (node: MdNode) => unknown[]
  patch: (from: MdNode, to: unknown) => void
}

const REMARK_REHYPE_OPTIONS = {
  handlers: {
    underline(state: RehypeHandlerState, node: MdNode) {
      const result = {
        type: 'element',
        tagName: 'u',
        properties: {},
        children: state.all(node),
      }
      state.patch(node, result)
      return result
    },
    highlight(state: RehypeHandlerState, node: MdNode) {
      const rawColor = node.color
      const color: HighlightColorKey = isHighlightColorKey(rawColor)
        ? rawColor
        : DEFAULT_HIGHLIGHT_COLOR
      const result = {
        type: 'element',
        tagName: 'mark',
        properties: {
          className: ['canvas-highlight', `canvas-highlight--${color}`],
        },
        children: state.all(node),
      }
      state.patch(node, result)
      return result
    },
    textColor(state: RehypeHandlerState, node: MdNode) {
      const color = normalizeHexColor(node.color) ?? '#232323'
      const result = {
        type: 'element',
        tagName: 'span',
        properties: {
          className: ['canvas-text-color'],
          dataColor: color,
          style: Object.entries(canvasColorVars(color))
            .map(([key, value]) => `${key}:${value}`)
            .join(';'),
        },
        children: state.all(node),
      }
      state.patch(node, result)
      return result
    },
  },
} as never

const COMPONENTS: Components = {
  a({ href, children, ...props }) {
    const external = !!href && /^https?:\/\//i.test(href)
    return (
      <a
        href={href}
        {...props}
        target="_blank"
        rel="noreferrer noopener"
        onClick={(e) => {
          e.stopPropagation()
          if (!external) return
          // Never navigate the WebView away from the app.
          e.preventDefault()
          window.open(href, '_blank', 'noopener,noreferrer')
        }}
      >
        {children}
      </a>
    )
  },
  table({ children, ...props }) {
    return (
      <div className="canvas-md-table">
        <table {...props}>{children}</table>
      </div>
    )
  },
  img({ src, alt, ...props }) {
    return <img src={src} alt={alt ?? ''} loading="lazy" {...props} />
  },
}

const CanvasMarkdown = memo(function CanvasMarkdown({ text }: { text: string }) {
  return (
    <ReactMarkdown
      remarkPlugins={[remarkGfm, remarkUnderline, remarkInlineFormat]}
      remarkRehypeOptions={REMARK_REHYPE_OPTIONS}
      components={COMPONENTS}
    >
      {text}
    </ReactMarkdown>
  )
})

export default CanvasMarkdown
