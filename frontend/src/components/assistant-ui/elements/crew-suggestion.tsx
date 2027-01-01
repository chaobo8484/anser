import { useCallback, useContext, useEffect, useMemo, useState } from "react"
import { GitFork, Loader2 } from "lucide-react"
import { Events } from "@wailsio/runtime"
import { useAuiState } from "@assistant-ui/react"
import { ArcButton } from "@/components/arc/button/button"
import { CrewService } from '../../../../bindings/anser'
import type { CrewDef, CrewMember } from '../../../../bindings/anser/models'
import { BuildContext, ConversationContext } from "@/build-context"
import {
  extractCrewDesignDraftFromText,
  extractCrewDesignFromText,
} from "@/crew-design"

/** Use "name + member roster" as the Crew design key to find a saved Crew when reopening a conversation. */
function crewMatchKey(name: string | undefined, members: CrewMember[] | null | undefined): string {
  const memberNames = (members ?? [])
    .map((m) => (m.name ?? "").trim().toLowerCase())
    .filter(Boolean)
    .sort()
    .join(",")
  return `${(name ?? "").trim().toLowerCase()}::${memberNames}`
}

function crewNameKey(name: string | undefined): string {
  return (name ?? "").trim().toLowerCase()
}

/** Extract plain text from a Thread message to check whether a later reply proposed another design for the same Crew. */
function threadMessagePlainText(message: { content?: unknown }): string {
  const content = message?.content
  if (!Array.isArray(content)) return ""
  let out = ""
  for (const part of content) {
    if (!part || typeof part !== "object") continue
    const p = part as { type?: unknown; text?: unknown }
    if (p.type === "text" && typeof p.text === "string") {
      out += p.text + "\n"
    }
  }
  return out
}

/** Keep in sync with normalizeRole on the Go side so missing fields are not misread as design changes. */
function normalizeRole(role: string | undefined): string {
  const r = (role ?? "").trim().toLowerCase()
  if (["planner", "implementer", "reviewer", "integrator"].includes(r)) {
    return r
  }
  if (["plan", "architect", "designer"].includes(r)) return "planner"
  if (["code", "coder", "dev", "developer", "engineer"].includes(r)) return "implementer"
  if (["review", "tester", "qa"].includes(r)) return "reviewer"
  if (["merge", "merger", "integrate"].includes(r)) return "integrator"
  return "implementer"
}

function normalizeWrites(writes: string[] | null | undefined): string {
  return (writes ?? [])
    .map((w) => w.trim())
    .filter(Boolean)
    .sort()
    .join("\n")
}

type NormalMember = {
  name: string
  role: string
  agent: string
  model: string
  instructions: string
  writes: string
}

function normalizeMember(
  m: CrewMember,
  defaultAgent = "opencode",
  defaultModel = "",
): NormalMember {
  const fallbackAgent = defaultAgent.trim() || "opencode"
  // If a member has no agent specified, it follows the Lead (the agent in the current design conversation);
  // do not miscount that as opencode in the "modified content" comparison.
  const agent = (m.agent ?? "").trim() || fallbackAgent
  const explicitModel = (m.model ?? "").trim()
  // A member on the same agent with no model specified inherits the Lead model; it is written as a concrete value on save,
  // and comparison aligns to that effective model so "model modified" is not reported falsely.
  const model =
    explicitModel ||
    (agent.toLowerCase() === fallbackAgent.toLowerCase() ? defaultModel.trim() : "")
  return {
    name: (m.name ?? "").trim(),
    role: normalizeRole(m.role),
    agent,
    model,
    instructions: (m.instructions ?? "").trim(),
    writes: normalizeWrites(m.writes),
  }
}

type CrewDesignChange = {
  changed: boolean
  /** Summary of changes (used as title). */
  summary: string
  /** Members affected by this change (used as subtitle). */
  members: string[]
}

function modelChangeText(model: string | undefined): string {
  const value = (model ?? "").trim()
  if (!value) return "与 Lead 同模型"
  const parts = value.split("/").filter(Boolean)
  return parts.length > 0 ? parts[parts.length - 1] : value
}

/**
 * Analyze the difference between a new design draft and the saved Crew.
 *
 * Determines the card state: when identical it shows "View in Crew"; when different it offers "Overwrite original Crew",
 * and produces the "modified content" and "affected members" descriptions.
 */
function analyzeCrewDesignChange(
  design: CrewDef,
  saved: CrewDef,
  defaultAgent = "",
  defaultModel = "",
): CrewDesignChange {
  const curMembers = saved.members ?? []
  const nextMembers = design.members ?? []
  const nextAgentFallback =
    (design.lead?.agent ?? "").trim() ||
    defaultAgent.trim() ||
    (saved.lead?.agent ?? "").trim() ||
    "opencode"
  const oldAgentFallback = (saved.lead?.agent ?? "").trim() || nextAgentFallback
  const nextModelFallback =
    (design.lead?.model ?? "").trim() ||
    defaultModel.trim() ||
    (saved.lead?.model ?? "").trim()
  const oldModelFallback = (saved.lead?.model ?? "").trim() || nextModelFallback
  const curByName = new Map(
    curMembers.map((m) => [(m.name ?? "").trim(), m]),
  )
  const nextNames = new Set(nextMembers.map((m) => (m.name ?? "").trim()))

  const added: string[] = []
  const removed: string[] = []
  const affected: string[] = []
  const models = new Set<string>()
  const agents = new Set<string>()
  let roleChanged = false
  let instructionsChanged = false
  let writesChanged = false

  for (const raw of nextMembers) {
    const next = normalizeMember(raw, nextAgentFallback, nextModelFallback)
    const oldRaw = curByName.get(next.name)
    if (!oldRaw) {
      added.push(next.name)
      continue
    }
    const old = normalizeMember(oldRaw, oldAgentFallback, oldModelFallback)
    let touched = false
    if (next.role !== old.role) {
      roleChanged = true
      touched = true
    }
    if (next.agent !== old.agent) {
      agents.add(next.agent)
      touched = true
    }
    if (next.model !== old.model) {
      models.add(modelChangeText(next.model))
      touched = true
    }
    if (next.instructions !== old.instructions) {
      instructionsChanged = true
      touched = true
    }
    if (next.writes !== old.writes) {
      writesChanged = true
      touched = true
    }
    if (touched) affected.push(next.name)
  }

  for (const raw of curMembers) {
    const name = (raw.name ?? "").trim()
    if (!nextNames.has(name)) removed.push(name)
  }

  const nameChanged =
    (design.name ?? "").trim() !== (saved.name ?? "").trim()
  const descriptionChanged =
    (design.description ?? "").trim() !== (saved.description ?? "").trim()

  const parts: string[] = []
  if (nameChanged) parts.push(`名称改为 ${(design.name ?? "").trim()}`)
  if (descriptionChanged) parts.push("团队描述已更新")
  if (added.length > 0) parts.push(`新增成员 ${added.join("、")}`)
  if (removed.length > 0) parts.push(`移除成员 ${removed.join("、")}`)
  if (models.size > 0) parts.push(`模型改为 ${Array.from(models).join("、")}`)
  if (agents.size > 0) parts.push(`Agent 改为 ${Array.from(agents).join("、")}`)
  if (roleChanged) parts.push("角色已调整")
  if (instructionsChanged) parts.push("职责说明已更新")
  if (writesChanged) parts.push("写入范围已更新")

  const targetMembers = Array.from(
    new Set([...affected, ...added, ...removed]),
  )
  return {
    changed: parts.length > 0,
    summary: parts.join("；"),
    members: targetMembers,
  }
}

/**
 * Inline "Suggest creating a Crew" card below an assistant reply.
 *
 * Shown when the Build design conversation outputs a Crew definition (crew.members), styled like
 * the file suggestion card: icon on the left, title and description, action button on the right. Clicking "Create" saves
 * the current design into the project and switches to the Crew page.
 *
 * Save state is not kept only in component memory: reopening the conversation looks up the same design
 * (name + member roster) in the project's Crew list, and an already-saved card directly shows "View in Crew".
 * If the user later keeps adjusting the design in the conversation (for example replacing a member's model), the new card and the saved
 * definition differ, the button becomes "Overwrite original Crew", and clicking it updates the original Crew.
 */
export function CrewSuggestionCard({ text }: { text: string }) {
  const design = useMemo(() => extractCrewDesignFromText(text), [text])
  const draft = useMemo(() => extractCrewDesignDraftFromText(text), [text])
  const streaming = useAuiState((s) => s.message.status?.type === "running")
  const { agent, model } = useContext(BuildContext)
  const conversationID = useContext(ConversationContext)
  const [saving, setSaving] = useState(false)
  const [checking, setChecking] = useState(true)
  const [savedID, setSavedID] = useState("")
  const [savedDef, setSavedDef] = useState<CrewDef | null>(null)
  const [running, setRunning] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const members = useMemo(
    () => (design?.members ?? []) as CrewMember[],
    [design],
  )
  const matchKey = useMemo(
    () => (design ? crewMatchKey(design.name, members) : ""),
    [design, members],
  )
  const nameKey = useMemo(() => (design ? crewNameKey(design.name) : ""), [design])

  // In the same conversation, if a later design suggestion for the same Crew name appears, this card is a historical version:
  // it no longer offers view/overwrite and only points to the latest change.
  const superseded = useAuiState((s) => {
    if (!nameKey) return false
    const index = s.message.index
    const list = s.thread.messages
    for (let i = index + 1; i < list.length; i += 1) {
      const m = list[i]
      if (m.role !== "assistant") continue
      const text = threadMessagePlainText(m)
      if (!text.includes("crew") || !text.includes("members")) continue
      const later = extractCrewDesignFromText(text)
      if (later && crewNameKey(later.name) === nameKey) return true
    }
    return false
  })

  // Find the previous design suggestion for the same Crew in this conversation (an earlier version).
  // After an overwrite save, or when reopening a historical conversation, use it to compute the "modified content".
  const previousDesignText = useAuiState((s) => {
    if (!nameKey) return ""
    const index = s.message.index
    const list = s.thread.messages
    let found = ""
    for (let i = 0; i < index && i < list.length; i += 1) {
      const m = list[i]
      if (m.role !== "assistant") continue
      const text = threadMessagePlainText(m)
      if (!text.includes("crew") || !text.includes("members")) continue
      const earlier = extractCrewDesignFromText(text)
      if (earlier && crewNameKey(earlier.name) === nameKey) found = text
    }
    return found
  })

  // When a Crew is deleted, this card's "View in Crew" becomes invalid and falls back to "Create".
  useEffect(() => {
    const onDeleted = (ev: Event) => {
      const id = (ev as CustomEvent<{ crewID?: string }>).detail?.crewID ?? ""
      if (!id || id === savedID) {
        setSavedID("")
        setSavedDef(null)
      }
    }
    window.addEventListener("anser:crew-deleted", onDeleted)
    return () => window.removeEventListener("anser:crew-deleted", onDeleted)
  }, [savedID])

  // After another card saves/overwrites the same Crew, re-read the definition
  // so this card's "matches saved" check stays accurate.
  useEffect(() => {
    const onSaved = (ev: Event) => {
      const id = (ev as CustomEvent<{ crewID?: string }>).detail?.crewID ?? ""
      if (!id) return
      CrewService.ListCrews()
        .then((list) => {
          const items = (list ?? []) as unknown as CrewDef[]
          const found = items.find((c) => c.id === id)
          if (!found) return
          const sameCrew = savedID
            ? found.id === savedID
            : crewMatchKey(
                found.name,
                (found.members ?? []) as CrewMember[],
              ) === matchKey ||
              crewNameKey(found.name) === nameKey
          if (!sameCrew) return
          setSavedID(found.id)
          setSavedDef(found)
        })
        .catch(() => {})
    }
    window.addEventListener("anser:crew-saved", onSaved)
    return () => window.removeEventListener("anser:crew-saved", onSaved)
  }, [matchKey, nameKey, savedID])

  // Track whether this saved Crew is running: query the backend once, then follow
  // anser:crew:update (the event carries the crew id) to update the button text in real time.
  useEffect(() => {
    if (!savedID) {
      setRunning(false)
      return
    }
    let alive = true
    CrewService.ActiveCrewRunID(savedID)
      .then((runID) => {
        if (alive) setRunning(!!runID)
      })
      .catch(() => {})
    const off = Events.On("anser:crew:update", (ev) => {
      const d = ev.data as {
        crew?: string
        tree?: { status?: string }
      }
      if (!d?.crew || d.crew !== savedID || !d.tree) return
      const status = d.tree.status ?? ""
      setRunning(
        status === "active" ||
          status === "pending" ||
          status === "waiting" ||
          status === "paused",
      )
    })
    return () => {
      alive = false
      off()
    }
  }, [savedID])

  // When opening a historical conversation, look up saved Crews in the project: if the same design already exists,
  // the button goes directly to "View in Crew" and does not create a duplicate.
  // Designs with the same name but adjusted members also map to the same Crew for later overwrite updates.
  useEffect(() => {
    if (!matchKey) {
      setChecking(false)
      return
    }
    let alive = true
    setChecking(true)
    CrewService.ListCrews()
      .then((list) => {
        if (!alive) return
        const items = (list ?? []) as unknown as CrewDef[]
        const found =
          items.find(
            (c) =>
              crewMatchKey(
                c.name,
                (c.members ?? []) as CrewMember[],
              ) === matchKey,
          ) ??
          items.find((c) => crewNameKey(c.name) === nameKey)
        if (found?.id) {
          setSavedID((current) => current || found.id)
          const linked = (found.buildConversationID ?? "").trim()
          const currentConv = conversationID.trim()
          if (currentConv && !linked) {
            const linkedDef: CrewDef = {
              ...found,
              buildConversationID: currentConv,
            }
            setSavedDef(linkedDef)
            void CrewService.SaveCrew(linkedDef)
              .then((saved) => {
                if (alive && saved) setSavedDef(saved)
              })
              .catch(() => {})
          } else {
            setSavedDef(found)
          }
        }
      })
      .catch(() => {})
      .finally(() => {
        if (alive) setChecking(false)
      })
    return () => {
      alive = false
    }
  }, [conversationID, matchKey, nameKey])

  const designAgent = (agent ?? "").trim()
  const designModel = (model ?? "").trim()
  const change = useMemo<CrewDesignChange>(() => {
    if (!savedID || !savedDef || !design) {
      return { changed: false, summary: "", members: [] }
    }
    return analyzeCrewDesignChange(
      design,
      savedDef,
      designAgent,
      designModel || (savedDef.lead?.model ?? ""),
    )
  }, [designAgent, designModel, design, savedDef, savedID])
  const needsOverwrite = change.changed

  const previousDesign = useMemo(
    () => (previousDesignText ? extractCrewDesignFromText(previousDesignText) : null),
    [previousDesignText],
  )
  const previousChange = useMemo<CrewDesignChange>(() => {
    if (!design || !previousDesign) {
      return { changed: false, summary: "", members: [] }
    }
    return analyzeCrewDesignChange(
      design,
      previousDesign,
      designAgent,
      designModel || (savedDef?.lead?.model ?? ""),
    )
  }, [design, designAgent, designModel, previousDesign, savedDef?.lead?.model])

  // After an overwrite save, savedDef equals the current design and the diff becomes empty; remember the last change summary
  // so the card keeps showing modified content and affected members instead of jumping back to "Suggest creating a Crew".
  const [lastModify, setLastModify] = useState<CrewDesignChange | null>(null)
  useEffect(() => {
    if (needsOverwrite && change.summary) setLastModify(change)
    if (!savedID) setLastModify(null)
  }, [change, needsOverwrite, savedID])

  const save = useCallback(async () => {
    if (!design || saving || members.length === 0) return
    if (savedID && !needsOverwrite) return
    setSaving(true)
    setError(null)
    try {
      const leadAgent = (
        agent ||
        design.lead?.agent ||
        savedDef?.lead?.agent ||
        ""
      ).trim()
      const leadModel = (
        model ||
        design.lead?.model ||
        savedDef?.lead?.model ||
        ""
      ).trim()
      const fallbackAgent = leadAgent.toLowerCase()
      const saveMembers = members.map((m) => {
        const memberAgent = (m.agent ?? "").trim() || leadAgent
        const memberAgentKey = memberAgent.toLowerCase()
        let memberModel = (m.model ?? "").trim()
        if (!memberModel) {
          if (leadModel && (!fallbackAgent || memberAgentKey === fallbackAgent)) {
            memberModel = leadModel
          } else if (savedDef) {
            const prev = (savedDef.members ?? []).find(
              (x) => (x.name ?? "").trim() === (m.name ?? "").trim(),
            )
            const prevAgent = ((prev?.agent ?? "").trim() || leadAgent).toLowerCase()
            if (prev && prevAgent === memberAgentKey) {
              memberModel = (prev.model ?? "").trim()
            }
          }
        }
        return {
          ...m,
          agent: memberAgent,
          model: memberModel,
        }
      })
      const saved = await CrewService.SaveCrew({
        // Overwrite updates reuse the original Crew id so the same design is updated.
        id: savedID || design.id || "",
        name: design.name,
        description: design.description ?? "",
        lead: {
          name: design.lead?.name || savedDef?.lead?.name || "主控",
          agent: leadAgent,
          model: leadModel,
        },
        members: saveMembers,
        buildConversationID:
          conversationID.trim() || (savedDef?.buildConversationID ?? ""),
      })
      setSavedID(saved?.id ?? savedID)
      setSavedDef(saved ?? null)
      // Only refresh the Crew list and remember it, without navigating; the user stays in Build and can keep chatting,
      // then clicks "View in Crew" on the card to enter the corresponding Crew page.
      window.dispatchEvent(
        new CustomEvent("anser:crew-saved", {
          detail: {
            crewID: saved?.id ?? savedID,
            navigate: false,
            conversationID: conversationID.trim(),
          },
        }),
      )
    } catch (err: unknown) {
      setError(String(err))
    } finally {
      setSaving(false)
    }
  }, [
    agent,
    conversationID,
    design,
    members,
    model,
    needsOverwrite,
    savedDef,
    savedID,
    saving,
  ])

  const handleAction = useCallback(() => {
    if (savedID && !needsOverwrite) {
      // Already created and design unchanged: clicking again returns to the Crew page with this card's Crew selected.
      // Also pass the current conversation id so an old Crew without a recorded build conversation can be linked here.
      window.dispatchEvent(
        new CustomEvent("anser:crew-saved", {
          detail: {
            crewID: savedID,
            conversationID: conversationID.trim(),
          },
        }),
      )
      return
    }
    void save()
  }, [conversationID, needsOverwrite, savedID, save])

  if (!design && !draft) return null

  // While the Crew definition is still streaming (or stopped midway with incomplete JSON), keep occupying the same suggestion card
  // so the user does not see a half-finished JSON code block in the message body.
  if (!design) {
    const info = draft ?? { name: "", memberNames: [] }
    const building = streaming
    const draftName = info.name.trim()
    const titleText = building
      ? `正在构建 Crew${draftName ? `：${draftName}` : "…"}`
      : "Crew 设计尚未完成"
    const subtitleText = building
      ? info.memberNames.length > 0
        ? `已生成 ${info.memberNames.length} 个成员 · ${info.memberNames.join("、")}`
        : "正在设计团队成员与职责…"
      : "团队定义没有写完，可以继续对话让助手补全。"
    return (
      <div
        data-slot="aui-crew-suggestion"
        className={`crew-suggestion ${building ? "is-building" : "is-incomplete"}`}
        role="group"
        aria-label={
          building
            ? draftName
              ? `正在构建 Crew：${draftName}`
              : "正在构建 Crew"
            : "Crew 设计尚未完成"
        }
      >
        <GitFork className="crew-suggestion__mark" aria-hidden="true" />
        <div className="crew-suggestion__body">
          <div className="crew-suggestion__title">{titleText}</div>
          <div className="crew-suggestion__subtitle">{subtitleText}</div>
        </div>
        {building ? (
          <span className="crew-suggestion__building" role="status">
            <Loader2 className="crew-suggestion__spinner" aria-hidden="true" />
            <span>构建中</span>
          </span>
        ) : (
          <span className="crew-suggestion__history">未完成</span>
        )}
      </div>
    )
  }

  const memberNames = members
    .map((m) => m.name?.trim())
    .filter(Boolean)
    .join("、")
  // The subtitle shows only the member count and roster; the Crew's purpose description is not put on the card.
  const details = [`${members.length} 个成员`, memberNames].filter(Boolean)
  // The button remains clickable while running (jumps to that running Crew page),
  // so "running" only affects the spinner, not the disabled check.
  const busySpin = saving || Boolean(savedID && running && !needsOverwrite)
  const disabled = saving || checking || members.length === 0
  // Historical versions only point to the latest change and do not show the modification summary; the latest version keeps showing
  // modified content and affected members when overwrite is needed or after an overwrite save completes.
  const fallbackChange = previousChange.changed ? previousChange : lastModify
  const showModify =
    !superseded &&
    Boolean(savedID) &&
    (needsOverwrite || Boolean(fallbackChange?.changed))
  const displayChange = needsOverwrite
    ? change
    : fallbackChange?.changed
      ? fallbackChange
      : change
  const modifyMembers =
    displayChange.members.length > 0 ? displayChange.members.join("、") : "全体成员"
  const titleText = showModify
    ? `修改内容：${displayChange.summary}`
    : `建议创建 Crew：${design.name}`
  const subtitleText = showModify ? `针对成员：${modifyMembers}` : details.join(" · ")

  return (
    <div
      data-slot="aui-crew-suggestion"
      className={`crew-suggestion${showModify ? " is-modify" : ""}`}
      role="group"
      aria-label={
        showModify ? `修改 Crew：${design.name}` : `建议创建 Crew：${design.name}`
      }
    >
      <GitFork className="crew-suggestion__mark" aria-hidden="true" />
      <div className="crew-suggestion__body">
        <div className="crew-suggestion__title">{titleText}</div>
        <div className="crew-suggestion__subtitle">{subtitleText}</div>
        {error ? (
          <div className="crew-suggestion__error" role="alert">
            {error}
          </div>
        ) : null}
      </div>
      {superseded ? (
        <span className="crew-suggestion__history">请查看最新改动</span>
      ) : (
        <ArcButton
          variant="secondary"
          className={`crew-suggestion__action${savedID && !needsOverwrite ? " is-saved" : ""}${saving ? " is-loading" : ""}${savedID && running && !needsOverwrite ? " is-running" : ""}`}
          onClick={handleAction}
          disabled={disabled}
          aria-busy={busySpin}
          title={
            needsOverwrite && !saving
              ? "点击后覆盖原本保存的 Crew 设计"
              : undefined
          }
          aria-label={
            savedID && !needsOverwrite
              ? running
                ? `Crew 运行中，查看：${design.name}`
                : `在 Crew 中查看：${design.name}`
              : needsOverwrite
                ? saving
                  ? "正在覆盖更新 Crew"
                  : `覆盖原 Crew：${design.name}`
                : saving
                  ? "正在创建 Crew"
                  : `创建 Crew：${design.name}`
          }
        >
          {/* Show a spinner only while waiting: no extra check icon once saved/running;
              state is expressed by the button label and color. */}
          {busySpin ? (
            <Loader2 className="crew-suggestion__spinner" aria-hidden="true" />
          ) : null}
          <span>
            {saving
              ? needsOverwrite
                ? "覆盖中…"
                : "创建中…"
              : savedID && !needsOverwrite
                ? running
                  ? "Crew 运行中"
                  : "在 Crew 中查看"
                : needsOverwrite
                  ? "覆盖原 Crew"
                  : "创建"}
          </span>
        </ArcButton>
      )}
    </div>
  )
}
