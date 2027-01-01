package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
)

// CrewDef is a reusable Crew (team) definition within a project.
//
// Distinct from the runtime crewRun: a Crew only describes "who makes up this team"
// and is not bound to any particular task. At runtime the lead (the agent that
// designed this Crew in Build) dispatches tasks to the members.
//
// Definitions are stored at .anser/crews/<id>.json in the project directory, so they
// travel with the project. They are not global config because every project should
// have its own Crews.
type CrewLead struct {
	Name  string `json:"name,omitempty"`
	Agent string `json:"agent,omitempty"`
	Model string `json:"model,omitempty"`
}

// CrewMember is a member (worker) of a Crew.
type CrewMember struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Role         string   `json:"role,omitempty"`
	Agent        string   `json:"agent,omitempty"`
	Model        string   `json:"model,omitempty"`
	Instructions string   `json:"instructions,omitempty"`
	Writes       []string `json:"writes,omitempty"`
}

// CrewDef is the Crew definition of a project.
type CrewDef struct {
	SchemaVersion int          `json:"schemaVersion,omitempty"`
	ID            string       `json:"id"`
	Name          string       `json:"name"`
	Description   string       `json:"description,omitempty"`
	Lead          CrewLead     `json:"lead"`
	Members       []CrewMember `json:"members"`
	// BuildConversationID is the id of the Build conversation that designed this Crew (an Anser conversation-layer id).
	// The Crew page's "build" mode uses it to load and show that conversation instead of reconstructing an overview.
	BuildConversationID string `json:"buildConversationID,omitempty"`
	CreatedAt           int64  `json:"createdAt,omitempty"`
	UpdatedAt           int64  `json:"updatedAt,omitempty"`
}

func crewIconForAgent(agent string) string {
	switch strings.ToLower(strings.TrimSpace(agent)) {
	case "claudecode", "claude":
		return "claudecode"
	case "codex":
		return "codex"
	case "opencode":
		return "opencode"
	default:
		return "opencode"
	}
}

// crewSlug turns a Crew name into an id usable in file names.
func crewSlug(name string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			// Keep ASCII only; names in other languages become an empty string and the caller falls back.
			if r < 128 {
				b.WriteRune(r)
				lastDash = false
			}
			continue
		}
		if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

func isSafeCrewID(id string) bool {
	if id == "" || len(id) > 80 {
		return false
	}
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '-' || r == '_' {
			continue
		}
		return false
	}
	return true
}

func (c *CrewService) crewRoot() string {
	c.mu.RLock()
	root := strings.TrimSpace(c.repoRoot)
	c.mu.RUnlock()
	if root != "" && isDir(root) {
		return root
	}
	// When no workspace is selected (or the directory was deleted), fall back to the default workspace so the Crew can still be saved.
	fallback := ensureDefaultWorkspace()
	if fallback == "" {
		return root
	}
	c.mu.Lock()
	if strings.TrimSpace(c.repoRoot) != fallback {
		c.repoRoot = fallback
	}
	c.mu.Unlock()
	return fallback
}

func crewDir(root string) string {
	return filepath.Join(root, ".anser", "crews")
}

func crewFilePath(root, id string) string {
	return filepath.Join(crewDir(root), id+".json")
}

// normalizeCrewDef fills in defaults and performs basic format validation.
func normalizeCrewDef(def CrewDef) (CrewDef, error) {
	def.SchemaVersion = storageSchemaVersion
	def.ID = strings.TrimSpace(def.ID)
	def.Name = strings.TrimSpace(def.Name)
	def.Description = strings.TrimSpace(def.Description)
	if def.Name == "" {
		return def, fmt.Errorf("Crew 名称不能为空")
	}
	if def.ID != "" && !isSafeCrewID(def.ID) {
		return def, fmt.Errorf("Crew id 不合法: %q", def.ID)
	}

	def.Lead.Name = strings.TrimSpace(def.Lead.Name)
	def.Lead.Agent = strings.TrimSpace(def.Lead.Agent)
	def.Lead.Model = strings.TrimSpace(def.Lead.Model)
	if def.Lead.Name == "" {
		def.Lead.Name = "主控"
	}
	if def.Lead.Agent == "" {
		def.Lead.Agent = defaultAgentID
	}

	if len(def.Members) == 0 {
		return def, fmt.Errorf("Crew 至少需要一个成员")
	}

	seenID := map[string]bool{}
	seenName := map[string]bool{}
	members := make([]CrewMember, 0, len(def.Members))
	for i, m := range def.Members {
		m.ID = strings.TrimSpace(m.ID)
		m.Name = strings.TrimSpace(m.Name)
		if m.Name == "" {
			m.Name = fmt.Sprintf("成员 %d", i+1)
		}
		if m.ID == "" {
			m.ID = fmt.Sprintf("m%d", i+1)
		}
		// Member ids must be unique within a Crew; otherwise at runtime we cannot tell whom to dispatch to.
		if seenID[m.ID] {
			for n := 2; ; n++ {
				cand := fmt.Sprintf("%s-%d", m.ID, n)
				if !seenID[cand] {
					m.ID = cand
					break
				}
			}
		}
		if seenName[m.Name] {
			return def, fmt.Errorf("成员名称不能重复: %q", m.Name)
		}
		seenID[m.ID] = true
		seenName[m.Name] = true

		m.Role = normalizeRole(m.Role)
		m.Agent = strings.TrimSpace(m.Agent)
		if m.Agent == "" {
			// If a member has no agent, inherit the Lead's agent: a Crew designed with Claude Code
			// should have its members run on Claude Code by default rather than silently falling back to opencode.
			m.Agent = def.Lead.Agent
		}
		m.Model = strings.TrimSpace(m.Model)
		if m.Model == "" && strings.EqualFold(m.Agent, def.Lead.Agent) {
			// Members using the same agent as the Lead inherit the Lead's model by default, written as a concrete value at save time.
			m.Model = def.Lead.Model
		}
		m.Instructions = strings.TrimSpace(m.Instructions)
		members = append(members, m)
	}
	def.Members = members
	return def, nil
}

// fillCrewModels ensures every member of a saved Crew has a concrete model: if the Lead has no model,
// fill in the agent's default model; if a member has no model, prefer inheriting the Lead's model when
// on the same agent, while cross-agent members get the default model of their own agent.
func (c *CrewService) fillCrewModels(def *CrewDef) {
	if def == nil {
		return
	}
	leadAgent := strings.TrimSpace(def.Lead.Agent)
	if strings.TrimSpace(def.Lead.Model) == "" {
		def.Lead.Model = c.defaultModelForAgent(leadAgent)
	} else {
		def.Lead.Model = strings.TrimSpace(def.Lead.Model)
	}
	leadModel := strings.TrimSpace(def.Lead.Model)
	for i := range def.Members {
		m := &def.Members[i]
		m.Agent = strings.TrimSpace(m.Agent)
		if m.Agent == "" {
			m.Agent = leadAgent
		}
		m.Model = strings.TrimSpace(m.Model)
		if m.Model != "" {
			continue
		}
		if leadModel != "" && strings.EqualFold(m.Agent, leadAgent) {
			m.Model = leadModel
			continue
		}
		if model := c.defaultModelForAgent(m.Agent); model != "" {
			m.Model = model
		}
	}
}

// SaveCrew creates or updates a Crew definition and writes it to the current project's .anser/crews.
func (c *CrewService) SaveCrew(def CrewDef) (CrewDef, error) {
	root := c.crewRoot()
	if root == "" {
		return def, fmt.Errorf("当前项目目录为空")
	}
	norm, err := normalizeCrewDef(def)
	if err != nil {
		return def, err
	}
	c.fillCrewModels(&norm)

	dir := crewDir(root)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return def, fmt.Errorf("创建 Crew 目录失败: %w", err)
	}

	if norm.ID == "" {
		base := crewSlug(norm.Name)
		if base == "" {
			base = "crew"
		}
		id := base
		for n := 2; ; n++ {
			if _, err := os.Stat(crewFilePath(root, id)); os.IsNotExist(err) {
				break
			}
			id = fmt.Sprintf("%s-%d", base, n)
		}
		norm.ID = id
	}

	now := c.now().UnixMilli()
	if existing, err := readCrewFile(crewFilePath(root, norm.ID)); err == nil && existing.CreatedAt != 0 {
		norm.CreatedAt = existing.CreatedAt
	}
	if norm.CreatedAt == 0 {
		norm.CreatedAt = now
	}
	norm.UpdatedAt = now

	if err := atomicWriteJSON(crewFilePath(root, norm.ID), norm, 0o644); err != nil {
		return def, fmt.Errorf("保存 Crew 失败: %w", err)
	}
	return norm, nil
}

func readCrewFile(path string) (CrewDef, error) {
	var def CrewDef
	data, err := os.ReadFile(path)
	if err != nil {
		return def, err
	}
	// Definition files hand-edited in editors such as Notepad on Windows may carry a UTF-8 BOM;
	// encoding/json does not accept a BOM, so strip it before parsing.
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	if err := json.Unmarshal(data, &def); err != nil {
		quarantineCorruptFile(path)
		return def, err
	}
	// For compatibility with old definitions or hand-edited files where members omit agent:
	// inherit the Lead's agent instead of silently falling back to the default opencode in snapshots and at runtime.
	def.Lead.Agent = strings.TrimSpace(def.Lead.Agent)
	if def.Lead.Agent == "" {
		def.Lead.Agent = defaultAgentID
	}
	for i := range def.Members {
		agent := strings.TrimSpace(def.Members[i].Agent)
		if agent == "" {
			agent = def.Lead.Agent
		}
		def.Members[i].Agent = agent
	}
	return def, nil
}

// ListCrews lists all Crew definitions in the current project.
func (c *CrewService) ListCrews() []CrewDef {
	root := c.crewRoot()
	if root == "" {
		return nil
	}
	entries, err := os.ReadDir(crewDir(root))
	if err != nil {
		return nil
	}
	out := make([]CrewDef, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		def, err := readCrewFile(filepath.Join(crewDir(root), entry.Name()))
		if err != nil || strings.TrimSpace(def.ID) == "" || strings.TrimSpace(def.Name) == "" {
			continue
		}
		out = append(out, def)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt < out[j].CreatedAt
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// GetCrew reads the specified Crew definition.
func (c *CrewService) GetCrew(id string) (CrewDef, error) {
	id = strings.TrimSpace(id)
	if !isSafeCrewID(id) {
		return CrewDef{}, fmt.Errorf("Crew 不存在: %q", id)
	}
	root := c.crewRoot()
	if root == "" {
		return CrewDef{}, fmt.Errorf("当前项目目录为空")
	}
	def, err := readCrewFile(crewFilePath(root, id))
	if err != nil {
		return CrewDef{}, fmt.Errorf("Crew 不存在: %s", id)
	}
	return def, nil
}

// DeleteCrew deletes a Crew definition.
func (c *CrewService) DeleteCrew(id string) error {
	id = strings.TrimSpace(id)
	if !isSafeCrewID(id) {
		return fmt.Errorf("Crew 不存在: %q", id)
	}
	root := c.crewRoot()
	if root == "" {
		return fmt.Errorf("当前项目目录为空")
	}
	if err := os.Remove(crewFilePath(root, id)); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("Crew 不存在: %s", id)
		}
		return fmt.Errorf("删除 Crew 失败: %w", err)
	}
	return nil
}

// setSavedCrewAgentModel handles model switching for a Crew node that is not running (static snapshot):
// agentID has the form "<crewID>-lead" or "<crewID>-<memberID>"; it finds the matching definition and
// writes the new model back to disk so both the next run and the snapshot use it.
func (c *CrewService) setSavedCrewAgentModel(agentID, model string) (string, bool) {
	model = strings.TrimSpace(model)
	if model == "" {
		return "模型不能为空", true
	}
	for _, def := range c.ListCrews() {
		if agentID == def.ID+"-lead" {
			def.Lead.Model = model
			if _, err := c.SaveCrew(def); err != nil {
				return err.Error(), true
			}
			name := strings.TrimSpace(def.Lead.Name)
			if name == "" {
				name = "主控"
			}
			return "已切换 " + name + " 的模型为 " + modelDisplayLabel(model), true
		}
		for i := range def.Members {
			if agentID != def.ID+"-"+def.Members[i].ID {
				continue
			}
			def.Members[i].Model = model
			if _, err := c.SaveCrew(def); err != nil {
				return err.Error(), true
			}
			return "已切换 " + def.Members[i].Name + " 的模型为 " + modelDisplayLabel(model), true
		}
	}
	return "", false
}

// CrewSnapshot turns a Crew definition into a static team tree for the Crew page to display when not running.
func (c *CrewService) CrewSnapshot(crewID string) CrewAgent {
	def, err := c.GetCrew(crewID)
	if err != nil {
		return CrewAgent{}
	}
	children := make([]CrewAgent, 0, len(def.Members))
	for _, m := range def.Members {
		model := c.resolveCrewModel(m.Agent, memberModelFor(def, m))
		children = append(children, CrewAgent{
			ID:           def.ID + "-" + m.ID,
			Name:         m.Name,
			Model:        model,
			ModelLabel:   modelDisplayLabel(model),
			Icon:         crewIconForAgent(m.Agent),
			Status:       "idle",
			Activity:     "待命",
			ContextLimit: c.ensureModelContextLimit(m.Agent, model),
			Task:         m.Instructions,
		})
	}
	leadModel := c.resolveCrewModel(def.Lead.Agent, def.Lead.Model)
	return CrewAgent{
		ID:           def.ID + "-lead",
		Name:         def.Lead.Name,
		Model:        leadModel,
		ModelLabel:   modelDisplayLabel(leadModel),
		Icon:         crewIconForAgent(def.Lead.Agent),
		Status:       "idle",
		Activity:     "待命",
		ContextLimit: c.ensureModelContextLimit(def.Lead.Agent, leadModel),
		Task:         def.Description,
		Children:     children,
	}
}

// ExtractCrewDesign extracts a Crew definition draft from a Build assistant reply.
//
// Unlike ExtractCrewPlan, which extracts the tasks graph of a single run,
// this extracts a saveable team member roster (members). The two paths coexist,
// keyed on whether members appears in the reply.
func ExtractCrewDesign(text string) (*CrewDef, error) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	try := func(raw string) *CrewDef {
		var env struct {
			Crew *struct {
				Name        string       `json:"name"`
				Description string       `json:"description"`
				Members     []CrewMember `json:"members"`
			} `json:"crew"`
		}
		if err := json.Unmarshal([]byte(raw), &env); err != nil {
			return nil
		}
		if env.Crew == nil || len(env.Crew.Members) == 0 {
			return nil
		}
		return &CrewDef{
			Name:        env.Crew.Name,
			Description: env.Crew.Description,
			Members:     env.Crew.Members,
		}
	}
	for _, b := range extractJSONBlocks(text) {
		if def := try(b); def != nil {
			return def, nil
		}
	}
	if obj := findBareJSONObject(text); obj != "" {
		if def := try(obj); def != nil {
			return def, nil
		}
	}
	return nil, nil
}
