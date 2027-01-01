export interface ChatDiffLine {
  kind: "context" | "added" | "removed";
  text: string;
}

export interface ChatToolDiff {
  file?: string;
  additions: number;
  deletions: number;
  lines: ChatDiffLine[];
}

export type ChatJsonValue =
  | string
  | number
  | boolean
  | null
  | ChatJsonValue[]
  | { [key: string]: ChatJsonValue };

/** Convert to a pure JSON object that can be safely put into tool-call args (no undefined fields). */
export function toolDiffArg(value: unknown): { [key: string]: ChatJsonValue } | undefined {
  const d = parseToolDiff(value);
  if (!d) return undefined;
  const out: { [key: string]: ChatJsonValue } = {
    additions: d.additions,
    deletions: d.deletions,
    lines: d.lines.map((line) => ({ kind: line.kind, text: line.text })),
  };
  if (d.file) out.file = d.file;
  return out;
}

/** Parse valid CodeDiff data from the unknown diff structure sent by the backend. */
export function parseToolDiff(value: unknown): ChatToolDiff | undefined {
  if (!value || typeof value !== "object") return undefined;
  const raw = value as {
    file?: unknown;
    additions?: unknown;
    deletions?: unknown;
    lines?: unknown;
  };
  if (!Array.isArray(raw.lines)) return undefined;
  const lines: ChatDiffLine[] = [];
  for (const item of raw.lines) {
    if (!item || typeof item !== "object") continue;
    const line = item as { kind?: unknown; text?: unknown };
    if (
      (line.kind === "context" ||
        line.kind === "added" ||
        line.kind === "removed") &&
      typeof line.text === "string"
    ) {
      lines.push({ kind: line.kind, text: line.text });
    }
  }
  if (lines.length === 0) return undefined;
  return {
    file: typeof raw.file === "string" ? raw.file : undefined,
    additions: typeof raw.additions === "number" ? raw.additions : 0,
    deletions: typeof raw.deletions === "number" ? raw.deletions : 0,
    lines,
  };
}
