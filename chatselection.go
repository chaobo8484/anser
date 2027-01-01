package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

/* Last used agent / model / effort.
 *
 * Why store this on the Go side instead of only in browser localStorage: when the app is
 * closed and reopened, the user expects the same agent and model. WebView storage may be
 * cleared or lost after switching build origins; the file in the config directory is the
 * app's real memory.
 * effort is stored too: model and effort are configured together, and restoring the model
 * while forgetting effort would make the trigger differ from before closing. */
const chatSelectionFile = "chat-selection.json"

// AgentSelection is the last used model / effort for an agent.
//
// Restored when switching away from an agent and back -- different agents have completely
// independent model catalogs, so switching should not make the user pick a model again.
type AgentSelection struct {
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
}

// ChatSelection is the persisted conversation selection.
type ChatSelection struct {
	SchemaVersion int    `json:"schemaVersion,omitempty"`
	Agent         string `json:"agent,omitempty"`
	Model         string `json:"model,omitempty"`
	Effort        string `json:"effort,omitempty"`
	// Agents records the last used model and effort per agent.
	Agents map[string]AgentSelection `json:"agents,omitempty"`
	// AgentOrder is the agent order dragged into place on the Settings page; the first item is
	// the default "preferred agent" used on each startup.
	AgentOrder []string `json:"agentOrder,omitempty"`
}

func chatSelectionPath() string {
	if runningUnderTest() {
		return ""
	}
	return filepath.Join(configDir(), chatSelectionFile)
}

func readChatSelection(path string) ChatSelection {
	if path == "" {
		return ChatSelection{}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ChatSelection{}
	}
	var sel ChatSelection
	if err := json.Unmarshal(data, &sel); err != nil {
		quarantineCorruptFile(path)
		return ChatSelection{}
	}
	return sel
}

func writeChatSelection(path string, sel ChatSelection) {
	if path == "" {
		return
	}
	sel.SchemaVersion = storageSchemaVersion
	_ = atomicWriteJSON(path, sel, 0o644)
}

func loadChatSelection() ChatSelection {
	return readChatSelection(chatSelectionPath())
}

func saveChatSelection(sel ChatSelection) {
	writeChatSelection(chatSelectionPath(), sel)
}

func cloneAgentSelections(source map[string]AgentSelection) map[string]AgentSelection {
	if len(source) == 0 {
		return nil
	}
	out := make(map[string]AgentSelection, len(source))
	for id, sel := range source {
		out[id] = sel
	}
	return out
}

// recordCurrentAgentSelectionLocked records the current model/effort under the current agent.
// Caller must hold c.mu.
func (c *ChatService) recordCurrentAgentSelectionLocked() {
	id := strings.TrimSpace(strings.ToLower(c.agent))
	if id == "" {
		id = defaultAgentID
	}
	if c.agentSelections == nil {
		c.agentSelections = make(map[string]AgentSelection)
	}
	c.agentSelections[id] = AgentSelection{
		Model:  c.model,
		Effort: c.effort,
	}
}

// switchAgentLocked switches the current agent and restores that agent's last model / effort.
// Caller must hold c.mu.
func (c *ChatService) switchAgentLocked(next string) {
	c.recordCurrentAgentSelectionLocked()
	c.agent = next
	if saved, ok := c.agentSelections[next]; ok {
		c.model = saved.Model
		c.effort = saved.Effort
		return
	}
	c.model = ""
	c.effort = ""
}

// Selection returns the last saved agent / model / effort.
//
// On startup the frontend reads localStorage first to avoid an empty first frame, then
// reconciles here -- both sides keep a copy, so either can recover if cleared. Agents also
// carries each agent's last-used model so the frontend can restore it immediately on switch.
func (c *ChatService) Selection() ChatSelection {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.recordCurrentAgentSelectionLocked()
	return ChatSelection{
		Agent:      c.agent,
		Model:      c.model,
		Effort:     c.effort,
		Agents:     cloneAgentSelections(c.agentSelections),
		AgentOrder: cloneAgentOrder(c.agentOrder),
	}
}

// normalizeAgentOrder completes the persisted order into a full list of all known agents:
// keeps the user's relative order, drops duplicate/unknown ids, and appends missing ones in built-in order.
func normalizeAgentOrder(order []string) []string {
	seen := make(map[string]bool, len(agentSpecs))
	out := make([]string, 0, len(agentSpecs))
	for _, raw := range order {
		id := strings.TrimSpace(strings.ToLower(raw))
		if id == "" || seen[id] || agentByID(id) == nil {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	for i := range agentSpecs {
		id := agentSpecs[i].id
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func cloneAgentOrder(order []string) []string {
	if len(order) == 0 {
		return nil
	}
	return append([]string(nil), order...)
}

// AgentOrder returns the currently saved agent order (completed with all built-in agents).
func (c *ChatService) AgentOrder() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return normalizeAgentOrder(c.agentOrder)
}

// SetAgentOrder saves the order dragged by the user and persists it immediately.
// The first item in the order is the preferred agent at startup.
func (c *ChatService) SetAgentOrder(ids []string) {
	order := normalizeAgentOrder(ids)
	c.mu.Lock()
	c.agentOrder = order
	c.persistSelectionLocked()
	c.mu.Unlock()
}

// persistSelectionLocked writes the current selection back to the config directory. Caller must hold c.mu.
func (c *ChatService) persistSelectionLocked() {
	c.recordCurrentAgentSelectionLocked()
	saveChatSelection(ChatSelection{
		Agent:      c.agent,
		Model:      c.model,
		Effort:     c.effort,
		Agents:     cloneAgentSelections(c.agentSelections),
		AgentOrder: cloneAgentOrder(c.agentOrder),
	})
}
