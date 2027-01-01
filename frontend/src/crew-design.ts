import type { CrewDef, CrewMember } from '../bindings/anser/models'

/**
 * Extract a Crew definition draft (crew.members) from the assistant reply.
 *
 * Symmetric to the old CrewPlan parsing in Chat.tsx: this one recognizes the saved team definition.
 * Assistant message rendering and post-conversation state handling share the same parser.
 */
export function extractCrewDesignFromText(text: string): CrewDef | null {
  if (!text || !text.includes('crew') || !text.includes('members')) {
    return null
  }
  for (const b of extractCodeBlocks(text)) {
    const def = tryParseCrewDesign(b)
    if (def) return def
  }
  const bare = findBalancedObject(text)
  if (bare) {
    const def = tryParseCrewDesign(bare)
    if (def) return def
  }
  return null
}

/** Crew definition draft names readable so far during streaming output. */
export interface CrewDesignDraft {
  name: string
  memberNames: string[]
}

/** Standard prefix of Crew definition JSON, used to recognize a still-streaming definition block. */
const CREW_JSON_HEAD = '{"crew"'

/**
 * Decide whether a code block / JSON fragment is a Crew definition, including half-written ones.
 *
 * Full definitions are validated by the later JSON.parse; here only fragments "whose start is the crew field"
 * are recognized, so in-progress JSON can be hidden and replaced by a building suggestion card.
 * Require at least `{"cr` to avoid misclassifying ordinary JSON examples as Crew definitions.
 */
export function looksLikeCrewDesignJson(raw: string): boolean {
  if (!raw) return false
  const trimmed = raw.trimStart()
  if (!trimmed.startsWith('{')) return false
  const compact = trimmed.replace(/\s+/g, '')
  if (compact.startsWith(CREW_JSON_HEAD)) return true
  return compact.length >= 4 && CREW_JSON_HEAD.startsWith(compact)
}

/**
 * Extract Crew definition draft info from a possibly incomplete assistant reply.
 *
 * Returning null means no Crew definition block has appeared yet; otherwise returns the already parseable
 * Crew name and member names for live display in the "building" card.
 */
export function extractCrewDesignDraftFromText(
  text: string,
): CrewDesignDraft | null {
  if (!text || !text.includes('{')) return null
  let candidate = ''
  for (const body of extractFencedFragments(text)) {
    if (looksLikeCrewDesignJson(body)) {
      candidate = body
      break
    }
  }
  if (!candidate) {
    // Compatible with JSON output directly without code fences (may still be unclosed).
    const re = /\{\s*"c/g
    let m: RegExpExecArray | null
    while ((m = re.exec(text)) !== null) {
      const slice = text.slice(m.index)
      if (looksLikeCrewDesignJson(slice)) {
        candidate = slice
        break
      }
    }
  }
  if (!candidate) return null

  const nameMatch = /"name"\s*:\s*"((?:[^"\\]|\\.)*)"/.exec(candidate)
  const name = nameMatch ? decodeJsonString(nameMatch[1]).trim() : ''

  const memberNames: string[] = []
  const membersIdx = /"members"\s*:\s*\[/.exec(candidate)?.index ?? -1
  if (membersIdx >= 0) {
    const tail = candidate.slice(membersIdx)
    const re = /"name"\s*:\s*"((?:[^"\\]|\\.)*)"/g
    let m: RegExpExecArray | null
    while ((m = re.exec(tail)) !== null) {
      const memberName = decodeJsonString(m[1]).trim()
      if (memberName) memberNames.push(memberName)
    }
  }
  return { name, memberNames }
}

function decodeJsonString(raw: string): string {
  try {
    return JSON.parse(`"${raw}"`) as string
  } catch {
    return raw
  }
}

/** Extract all code block contents, including a final streaming block still waiting for closing ```. */
function extractFencedFragments(text: string): string[] {
  const out: string[] = []
  const open = /```[^\n]*\n/g
  while (open.exec(text) !== null) {
    const start = open.lastIndex
    const close = text.indexOf('```', start)
    const body = (close < 0 ? text.slice(start) : text.slice(start, close)).trim()
    if (body.startsWith('{')) out.push(body)
    if (close < 0) break
    open.lastIndex = close + 3
  }
  return out
}

function tryParseCrewDesign(raw: string): CrewDef | null {
  try {
    const obj = JSON.parse(raw) as {
      crew?: { name?: unknown; description?: unknown; members?: unknown }
    }
    const crew = obj?.crew
    if (!crew || !Array.isArray(crew.members) || crew.members.length === 0) {
      return null
    }
    const members = crew.members.filter(
      (m): m is CrewMember => !!m && typeof m === 'object',
    )
    if (members.length === 0) return null
    return {
      id: '',
      name:
        typeof crew.name === 'string' && crew.name.trim()
          ? crew.name.trim()
          : '未命名 Crew',
      description:
        typeof crew.description === 'string' ? crew.description.trim() : '',
      lead: { name: '', agent: '', model: '' },
      members,
    }
  } catch {
    return null
  }
}

/** Extract the contents of all ``` code blocks. */
function extractCodeBlocks(text: string): string[] {
  const out: string[] = []
  const re = /```(?:json)?\s*\n([\s\S]*?)```/g
  let m: RegExpExecArray | null
  while ((m = re.exec(text)) !== null) {
    const body = m[1].trim()
    if (body.startsWith('{')) out.push(body)
  }
  return out
}

/** Find the outermost {...}, using brace matching instead of regex. */
function findBalancedObject(text: string): string {
  const start = text.indexOf('{')
  if (start < 0) return ''
  let depth = 0
  let inString = false
  let escaped = false
  for (let i = start; i < text.length; i++) {
    const c = text[i]
    if (escaped) {
      escaped = false
      continue
    }
    if (c === '\\' && inString) {
      escaped = true
      continue
    }
    if (c === '"') {
      inString = !inString
      continue
    }
    if (inString) continue
    if (c === '{') depth++
    else if (c === '}') {
      depth--
      if (depth === 0) return text.slice(start, i + 1)
    }
  }
  return ''
}
