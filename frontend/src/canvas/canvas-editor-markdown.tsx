import { renderToStaticMarkup } from 'react-dom/server'
import CanvasMarkdown from './canvas-markdown'

/**
 * Markdown <-> contentEditable HTML conversion for the canvas text editors.
 *
 * Opening an editor renders the same Markdown as the read view (headings,
 * lists, tables, inline styles all appear immediately); committing serialises
 * the edited DOM back to Markdown.
 */

export function markdownToEditorHtml(text: string): string {
  if (!text) return ''
  return renderToStaticMarkup(<CanvasMarkdown text={text} />)
}

function wrap(marker: string, inner: string): string {
  return inner ? `${marker}${inner}${marker}` : ''
}

function cssColorToHex(raw: string): string | null {
  const value = raw.trim().toLowerCase()
  if (!value) return null
  if (/^#[0-9a-f]{6}$/.test(value)) return value
  const short = /^#([0-9a-f])([0-9a-f])([0-9a-f])$/.exec(value)
  if (short) return `#${short[1]}${short[1]}${short[2]}${short[2]}${short[3]}${short[3]}`
  const rgb = /^rgba?\(\s*(\d+)[,\s]+(\d+)[,\s]+(\d+)(?:[,\s/]+([\d.]+))?\s*\)$/.exec(value)
  if (!rgb) return null
  if (rgb[4] !== undefined && Number(rgb[4]) === 0) return null
  const toHex = (n: string) => Math.max(0, Math.min(255, Number(n))).toString(16).padStart(2, '0')
  return `#${toHex(rgb[1]!)}${toHex(rgb[2]!)}${toHex(rgb[3]!)}`
}

function textColorOfElement(el: HTMLElement): string | null {
  const attr = el.getAttribute('data-color')
  if (attr) {
    const fromAttr = cssColorToHex(attr)
    if (fromAttr) return fromAttr
  }
  return cssColorToHex(el.style.color)
}

function colorWrap(color: string, inner: string): string {
  return inner ? `{color:${color}}${inner}{/color}` : ''
}

function applySpanStyles(el: HTMLElement, inner: string): string {
  let out = inner
  const deco = `${el.style.textDecorationLine} ${el.style.textDecoration}`.toLowerCase()
  if (deco.includes('line-through')) out = wrap('~~', out)
  if (deco.includes('underline')) out = wrap('++', out)
  if (el.style.fontStyle === 'italic') out = wrap('*', out)
  const weight = el.style.fontWeight
  if (weight === 'bold' || Number(weight) >= 600) out = wrap('**', out)
  const bg = `${el.style.backgroundColor} ${el.style.background}`.toLowerCase().trim()
  if (bg && !bg.includes('transparent') && !bg.includes('rgba(0, 0, 0, 0)')) out = highlightWrap(el, out)
  const color = textColorOfElement(el)
  if (color) out = colorWrap(color, out)
  return out
}

function highlightColorKey(el: HTMLElement): string {
  const cls = Array.from(el.classList).find((c) => c.startsWith('canvas-highlight--'))
  if (cls) return cls.slice('canvas-highlight--'.length)
  return el.getAttribute('data-highlight') ?? ''
}

function highlightWrap(el: HTMLElement, inner: string): string {
  if (!inner) return ''
  const color = highlightColorKey(el)
  const open = color && color !== 'yellow' ? `=={${color}}` : '=='
  return `${open}${inner}==`
}

/** Serialise one inline/leaf node to Markdown. */
function nodeToMarkdown(node: Node): string {
  if (node.nodeType === Node.TEXT_NODE) return node.textContent ?? ''
  if (node.nodeType !== Node.ELEMENT_NODE) return ''
  const el = node as HTMLElement
  const tag = el.tagName
  if (tag === 'BR') return '\n'
  switch (tag) {
    case 'STRONG':
    case 'B':
      return wrap('**', childrenInline(el))
    case 'EM':
    case 'I':
      return wrap('*', childrenInline(el))
    case 'U':
      return wrap('++', childrenInline(el))
    case 'S':
    case 'STRIKE':
    case 'DEL':
      return wrap('~~', childrenInline(el))
    case 'MARK': {
      const inner = childrenInline(el)
      const parts = /^(\s*)([\s\S]*?)(\s*)$/.exec(inner)
      if (!parts || !parts[2]) return inner
      return `${parts[1]}${highlightWrap(el, parts[2])}${parts[3]}`
    }
    case 'FONT': {
      const color = cssColorToHex(el.getAttribute('color') ?? '') ?? cssColorToHex(el.style.color)
      return color ? colorWrap(color, childrenInline(el)) : childrenInline(el)
    }
    case 'CODE':
      return `\`${el.textContent ?? ''}\``
    case 'A': {
      const href = el.getAttribute('href') ?? ''
      const text = childrenInline(el)
      return href ? `[${text}](${href})` : text
    }
    case 'IMG': {
      const src = el.getAttribute('src') ?? ''
      const alt = el.getAttribute('alt') ?? ''
      return src ? `![${alt}](${src})` : ''
    }
    case 'INPUT': {
      if (el.getAttribute('type') !== 'checkbox') return ''
      return (el as HTMLInputElement).checked ? '[x] ' : '[ ] '
    }
    case 'SPAN':
      return applySpanStyles(el, childrenInline(el))
    default:
      return childrenInline(el)
  }
}

function childrenInline(node: Node): string {
  return Array.from(node.childNodes).map(nodeToMarkdown).join('')
}

function listToMarkdown(el: HTMLElement, ordered: boolean): string {
  const lines: string[] = []
  let index = 1
  el.childNodes.forEach((child) => {
    if (child.nodeType !== Node.ELEMENT_NODE) return
    const li = child as HTMLElement
    if (li.tagName !== 'LI') return
    let content = ''
    const nested: string[] = []
    li.childNodes.forEach((c) => {
      if (c.nodeType === Node.ELEMENT_NODE) {
        const ce = c as HTMLElement
        if (ce.tagName === 'UL' || ce.tagName === 'OL') {
          nested.push(listToMarkdown(ce, ce.tagName === 'OL'))
          return
        }
      }
      content += nodeToMarkdown(c)
    })
    content = content.replace(/\s+/g, ' ').trim()
    const prefix = ordered ? `${index++}. ` : '- '
    lines.push(prefix + content)
    for (const n of nested) {
      lines.push(
        n
          .split('\n')
          .map((l) => `  ${l}`)
          .join('\n'),
      )
    }
  })
  return lines.join('\n')
}

/** Serialise one block-level node to Markdown. */
function blockToMarkdown(node: Node): string {
  if (node.nodeType === Node.TEXT_NODE) {
    const t = node.textContent ?? ''
    return t.trim() ? t : ''
  }
  if (node.nodeType !== Node.ELEMENT_NODE) return ''
  const el = node as HTMLElement
  const tag = el.tagName
  if (/^H[1-6]$/.test(tag)) {
    return `${'#'.repeat(Number(tag[1]))} ${childrenInline(el).replace(/\n+/g, ' ').trim()}`
  }
  switch (tag) {
    case 'P':
    case 'DIV':
      return childrenInline(el).replace(/\n+$/, '')
    case 'UL':
      return listToMarkdown(el, false)
    case 'OL':
      return listToMarkdown(el, true)
    case 'BLOCKQUOTE':
      return childrenInline(el)
        .split('\n')
        .map((line) => `> ${line}`)
        .join('\n')
    case 'PRE':
      return `\`\`\`\n${(el.textContent ?? '').replace(/\n$/, '')}\n\`\`\``
    case 'HR':
      return '---'
    default:
      return childrenInline(el)
  }
}

const BLOCK_TAGS = /^(DIV|P|H[1-6]|UL|OL|BLOCKQUOTE|PRE|HR)$/

export function editorDomToMarkdown(root: HTMLElement): string {
  const parts: string[] = []
  let inlineBuffer = ''

  const flushInline = () => {
    if (inlineBuffer) {
      parts.push(inlineBuffer)
      inlineBuffer = ''
    }
  }

  root.childNodes.forEach((child) => {
    if (child.nodeType === Node.ELEMENT_NODE && BLOCK_TAGS.test((child as HTMLElement).tagName)) {
      flushInline()
      parts.push(blockToMarkdown(child))
    } else {
      inlineBuffer += nodeToMarkdown(child)
    }
  })
  flushInline()

  return parts
    .join('\n')
    .replace(/\u200b/g, '')
    .replace(/\n{3,}/g, '\n\n')
    .replace(/[ \t]+\n/g, '\n')
    .replace(/\n+$/, '')
}
