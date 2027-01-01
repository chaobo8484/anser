package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"
)

// Selectable models for each agent.
//
// Why models must be queried per agent: model ids are not interchangeable across the three agents —
// opencode uses `magpie/trae-cn/glm-5.3`, Claude uses `opus` / `sonnet`,
// Codex uses `gpt-6-luna[high]`. Applying opencode's list to another agent would make
// session/set_config_option fail with "unknown model".
//
// The data source is ACP's own `session/new` response: it includes configOptions, and the entry
// with id == "model" lists every value this agent accepts. This is the only reliable source —
// each agent's model set depends on local login state, gateway config, and version; hard-coding
// would inevitably go stale.
//
// The cost is speed: codex-acp's session/new measured 16 seconds (it fetches a remote model
// catalog). So results are cached per agent and only queried when the user switches agents.

// EffortOption is a reasoning effort level.
type EffortOption struct {
	// ID is the value passed to session/set_config_option (low / high / max ...).
	ID string `json:"id"`
	// Label is the human-readable name.
	Label string `json:"label"`
}

// AgentEffortConfig is the reasoning effort config for an agent.
//
// The three agents use different configIds — opencode and Claude call it "effort",
// Codex calls it "reasoning_effort" — and their value sets differ too (opencode only has
// low/high/max; Claude and Codex add medium/xhigh). So the config key must be read from
// the ACP response, not hard-coded.
type AgentEffortConfig struct {
	// ConfigID is the configId for set_config_option.
	ConfigID string `json:"configId"`
	// Current is the current value.
	Current string `json:"current"`
	// Options are the available levels, in the order the agent provided.
	Options []EffortOption `json:"options"`
}

// agentCatalog is an agent's models + efforts, fetched together in one probe.
//
// Why combined: both come from session/new's configOptions; querying separately means spawning
// two processes — codex-acp takes 16 seconds each time, doubling that is unacceptable.
type agentCatalog struct {
	Models []ModelOption
	Effort *AgentEffortConfig
	// ContextLimits are context windows directly readable from this agent's model catalog
	// (from [1m] in a model id, "(1M context)" in a name/description, etc.). opencode still uses
	// /api/model's limit.context; this covers catalog-based sources like Claude Code.
	ContextLimits map[string]int `json:"contextLimits,omitempty"`
	// DefaultModel is the current model value returned by session/new. When creating a Crew, if
	// Lead/members do not specify a model, this fills in a concrete model.
	DefaultModel string `json:"defaultModel,omitempty"`
}

// agentModelCache caches each agent's catalog.
type agentModelCache struct {
	mu      sync.Mutex
	catalog map[string]agentCatalog
	// efforts caches model-level effort configs by "agent\x00model".
	efforts map[string]AgentEffortConfig
	// loading tracks agents currently being queried to avoid duplicate processes from concurrent requests.
	loading map[string]chan struct{}
}

var agentModels = &agentModelCache{
	catalog: make(map[string]agentCatalog),
	efforts: make(map[string]AgentEffortConfig),
	loading: make(map[string]chan struct{}),
}

/* Disk cache for catalogs.
 *
 * Why needed: probing spawns a full agent process; measured opencode 3.7s,
 * Claude 2.3s, Codex 16.4s. The in-memory cache only lasts within one process, so every
 * Anser restart would wait all over again — while this data barely changes within a day.
 *
 * Only the agent's raw model ids and effort levels are stored, no derived results,
 * so even if stale, the worst case is "missing a newly launched model", never wrong options.
 *
 * TTL is only used to decide whether to refresh in the background, not to refuse loading the cache:
 * a stale cache is far better than waiting 2–16 seconds at startup for a probe; background refresh
 * overwrites it. A user-triggered refresh (refresh=true) re-queries immediately and overwrites the file. */
const agentCatalogFile = "agent-models.json"

/* On-disk structure version.
 *
 * After Claude Code added multi-provider support, one agent's model catalog grew from 5 to 60+ entries;
 * an old cache within the 12-hour TTL would keep showing the old list unless the version is recognized.
 * Discard on version mismatch so this startup probes again. */
const agentCatalogSchema = 3

// agentCatalogDisk is the on-disk structure of agent-models.json.
type agentCatalogDisk struct {
	// Schema is the on-disk structure version; caches below the current version are ignored.
	Schema int `json:"schema"`
	// SavedAt is the write time, used to decide whether it is stale.
	SavedAt time.Time `json:"savedAt"`
	// Catalogs indexed by agent id.
	Catalogs map[string]agentCatalog `json:"catalogs"`
	// Efforts indexed by "agent\x00model" for model-level effort configs.
	// The \x00 in the key is a separator; neither agent id nor model id contains it.
	Efforts map[string]AgentEffortConfig `json:"efforts"`
}

// loadCatalogFromDisk reads the disk cache. An empty structure means no usable cache.
func loadCatalogFromDisk() agentCatalogDisk {
	out := agentCatalogDisk{
		Catalogs: map[string]agentCatalog{},
		Efforts:  map[string]AgentEffortConfig{},
	}
	data, err := os.ReadFile(filepath.Join(configDir(), agentCatalogFile))
	if err != nil {
		return out
	}
	var disk agentCatalogDisk
	if err := json.Unmarshal(data, &disk); err != nil {
		return out
	}
	if disk.Catalogs == nil {
		disk.Catalogs = map[string]agentCatalog{}
	}
	if disk.Efforts == nil {
		disk.Efforts = map[string]AgentEffortConfig{}
	}
	return disk
}

// saveCatalogToDisk writes the disk cache.
//
// Atomic write (tmp + rename): a crash midway cannot leave truncated JSON and wipe the
// previously stored catalogs — that would cost the user another dozen seconds on next startup.
func saveCatalogToDisk(disk agentCatalogDisk) {
	disk.Schema = agentCatalogSchema
	disk.SavedAt = time.Now()
	_ = atomicWriteJSON(filepath.Join(configDir(), agentCatalogFile), disk, 0o644)
}

// restoreCatalogCache loads the disk cache into memory; called once at process startup.
//
// Stale entries are skipped: keeping them would only show the user an old list, and the cost of
// re-querying is unavoidable anyway (the first time the selector opens it must query once).
func restoreCatalogCache() {
	disk := loadCatalogFromDisk()
	if disk.Schema != agentCatalogSchema {
		return
	}
	agentModels.mu.Lock()
	defer agentModels.mu.Unlock()
	for id, cat := range disk.Catalogs {
		if len(cat.Models) == 0 {
			continue
		}
		// Do not overwrite a newer in-memory entry (e.g. just queried).
		if _, ok := agentModels.catalog[id]; ok {
			continue
		}
		agentModels.catalog[id] = cat
	}
	for key, eff := range disk.Efforts {
		if len(eff.Options) == 0 {
			continue
		}
		if _, ok := agentModels.efforts[key]; ok {
			continue
		}
		agentModels.efforts[key] = eff
	}
}

// modelDisplayLabel resolves a model id into the short name shown in the model selector.
//
// A model id is only a protocol identifier (magpie/commandcode-plan/deepseek/deepseek-v4.1-flash);
// the model catalog carries the display name provided by ACP (DeepSeek V4.1 Flash · Command Code Plan).
// This only checks the in-memory cache without spawning a probe; when missing from cache it falls
// back to the id's tail segment, so opening the Crew page never adds extra waiting.
func modelDisplayLabel(model string) string {
	model = strings.TrimSpace(model)
	if model == "" {
		return ""
	}
	fallback := modelLabel(model)

	agentModels.mu.Lock()
	defer agentModels.mu.Unlock()
	for _, cat := range agentModels.catalog {
		for _, m := range cat.Models {
			if m.ID != model {
				continue
			}
			if label := shortModelLabel(model, m.Label); label != "" {
				return label
			}
			return fallback
		}
	}
	return fallback
}

// shortModelLabel strips the provider suffix and routing prefix from a catalog label,
// matching the frontend ModelPicker's rules so Crew and Build show the same name.
func shortModelLabel(id, label string) string {
	label = strings.TrimSpace(label)
	if label == "" {
		return ""
	}
	if dot := strings.LastIndex(label, " · "); dot > 0 {
		label = strings.TrimSpace(label[:dot])
	}
	lowLabel := strings.ToLower(label)
	if strings.HasPrefix(strings.ToLower(id), "magpie/") {
		if strings.HasPrefix(lowLabel, "magpie/") {
			label = strings.TrimSpace(label[len("magpie/"):])
		}
		if slash := strings.LastIndex(label, "/"); slash >= 0 {
			label = strings.TrimSpace(label[slash+1:])
		}
		return label
	}
	if slash := strings.Index(id, "/"); slash > 0 {
		prefix := strings.ToLower(id[:slash+1])
		if strings.HasPrefix(lowLabel, prefix) {
			label = strings.TrimSpace(label[len(prefix):])
		}
	}
	if slash := strings.LastIndex(label, "/"); slash >= 0 {
		label = strings.TrimSpace(label[slash+1:])
	}
	return label
}

// persistCatalog writes an agent's catalog back to disk.
func persistCatalog(agentID string, cat agentCatalog) {
	if len(cat.Models) == 0 {
		return
	}
	disk := loadCatalogFromDisk()
	disk.Catalogs[agentID] = cat
	saveCatalogToDisk(disk)
}

// persistModelEffort writes a model's effort config back to disk.
func persistModelEffort(agentID, model string, eff AgentEffortConfig) {
	if len(eff.Options) == 0 {
		return
	}
	disk := loadCatalogFromDisk()
	disk.Efforts[agentID+"\u0000"+model] = eff
	saveCatalogToDisk(disk)
}

// ListAgentModels returns the selectable models for an agent.
//
// An empty agent means the currently used agent. Results are cached; pass refresh=true to force a re-query.
//
// Returns an empty list instead of an error on query failure: model selection is a nice-to-have,
// and the agent itself being usable (with its own default model) matters more than anything.
func (c *ChatService) ListAgentModels(agent string, refresh bool) ([]ModelOption, error) {
	cat, err := c.agentCatalogFor(agent, refresh)
	if err != nil {
		return nil, err
	}
	return append([]ModelOption{}, cat.Models...), nil
}

// ListAgentEfforts returns an agent's reasoning effort config.
//
// Returning nil means this agent has no effort concept (or probing failed) —
// the frontend hides the bottom row of buttons instead of showing an empty selector.
//
// **Note this is the "session-level" default config**: it corresponds to the agent's current model.
// Different models may support different levels (measured: Codex's gpt-6-luna has 5 levels,
// gpt-5.6-terra adds ultra for 6), so after picking a model, query ListModelEfforts again.
func (c *ChatService) ListAgentEfforts(agent string) (*AgentEffortConfig, error) {
	cat, err := c.agentCatalogFor(agent, false)
	if err != nil {
		return nil, err
	}
	if cat.Effort == nil {
		return nil, nil
	}
	out := *cat.Effort
	out.Options = append([]EffortOption{}, cat.Effort.Options...)
	return &out, nil
}

// ListModelEfforts returns the reasoning effort levels supported by **a specific model**.
//
// Why query per model: the level set is not an agent-level constant. Measured Codex's
// gpt-6-luna only gives 5 levels (low…max), gpt-5.6-terra adds ultra;
// Claude's currentValue also varies by model (haiku defaults to high, others medium).
// Reusing the agent-level list would let users pick a level "this model does not support",
// and set_config_option would fail with Invalid params.
//
// An empty model means the agent's default model, equivalent to ListAgentEfforts.
//
// Results are cached per agent+model: spawning a process for every model switch is too expensive
// (a single Codex query takes 16 seconds). The cache is persisted along with the disk catalog.
func (c *ChatService) ListModelEfforts(model string) (*AgentEffortConfig, error) {
	model = strings.TrimSpace(model)
	if model == "" {
		return c.ListAgentEfforts("")
	}

	c.mu.Lock()
	agent := c.agent
	c.mu.Unlock()
	if agent == "" {
		agent = defaultAgentID
	}

	key := agent + "\u0000" + model

	agentModels.mu.Lock()
	if cached, ok := agentModels.efforts[key]; ok {
		agentModels.mu.Unlock()
		out := cached
		return &out, nil
	}
	agentModels.mu.Unlock()

	eff := fetchModelEffort(agent, model, c.WorkDir())
	if eff == nil {
		// Probe failed: fall back to the agent-level config so the effort selector at least remains visible.
		return c.ListAgentEfforts(agent)
	}

	agentModels.mu.Lock()
	agentModels.efforts[key] = *eff
	agentModels.mu.Unlock()
	persistModelEffort(agent, model, *eff)

	return eff, nil
}

// agentCatalogFor gets the (possibly cached) agent catalog.
func (c *ChatService) agentCatalogFor(agent string, refresh bool) (agentCatalog, error) {
	id := strings.TrimSpace(strings.ToLower(agent))
	if id == "" {
		id = c.Agent()
	}
	spec := agentByID(id)
	if spec == nil {
		return agentCatalog{}, errUnknownAgent(id)
	}

	agentModels.mu.Lock()
	if !refresh {
		if cached, ok := agentModels.catalog[id]; ok && len(cached.Models) > 0 {
			agentModels.mu.Unlock()
			return cached, nil
		}
	}
	// Another request is already querying the same agent: wait for it and read the cache.
	if wait, ok := agentModels.loading[id]; ok {
		agentModels.mu.Unlock()
		<-wait
		agentModels.mu.Lock()
		cached := agentModels.catalog[id]
		agentModels.mu.Unlock()
		return cached, nil
	}
	previous, hadPrevious := agentModels.catalog[id]
	done := make(chan struct{})
	agentModels.loading[id] = done
	agentModels.mu.Unlock()

	cat := fetchAgentCatalog(id, c.WorkDir())
	changed := len(cat.Models) > 0 && (!hadPrevious || !reflect.DeepEqual(previous, cat))

	agentModels.mu.Lock()
	/* Do not cache empty results.
	 *
	 * Empty may be temporary (the agent just started and has not fetched the remote catalog yet,
	 * or network flap); once cached, switching around would only ever show "Default" — measured
	 * codex-acp hit exactly this: queried too early once, then stayed empty forever. */
	if len(cat.Models) > 0 {
		agentModels.catalog[id] = cat
	}
	delete(agentModels.loading, id)
	agentModels.mu.Unlock()
	close(done)

	// Persist to disk: no more ten-second waits on next startup. A write failure does not affect this result.
	if len(cat.Models) > 0 {
		persistCatalog(id, cat)
		if changed && refresh {
			// After the startup background refresh / explicit refresh completes, notify the frontend to update
			// the model list so models the user just added to the agent appear in the selector immediately.
			emitChatEvent("anser:agent-models:updated", map[string]string{"agent": id})
		}
	}

	return cat, nil
}

// fetchAgentCatalog starts a temporary session and extracts models and efforts from configOptions.
//
// Opens a separate connection instead of reusing the current session: this query may happen before
// the user starts chatting, and the process is closed afterwards — reusing a long-lived session
// would let a one-off probe disturb its state.
//
// workdir must be a real directory: claude-agent-acp validates cwd; passing "." makes its
// configOptions omit the model entry (observed), leaving the model list empty.
// cleanAgentModelLabel tidies display names returned by the adapter.
//
// Codex ACP names gpt-6-luna "6 Luna" and gpt-5.6-terra "5.6 Terra", dropping the GPT prefix,
// which is hard to distinguish when mixed with GPT models from other providers; Claude Code aliases
// sometimes return raw upstream mapping names
// (workbuddy/minimax-m4-highspeed[1m] (opus)), which look long and like misconfiguration on Crew cards.
// This normalizes them into readable short names while keeping raw ids unchanged as protocol values.
func cleanAgentModelLabel(agentID, id, label string) string {
	label = strings.TrimSpace(label)
	lowID := strings.ToLower(strings.TrimSpace(id))

	if strings.EqualFold(agentID, "claudecode") && !strings.Contains(lowID, "/") {
		switch lowID {
		case "default":
			if label == "" || strings.HasPrefix(strings.ToLower(label), "default") {
				return "Default"
			}
		case "opus", "sonnet", "haiku":
			if label == "" || strings.HasSuffix(strings.ToLower(label), " ("+lowID+")") {
				return strings.ToUpper(lowID[:1]) + lowID[1:]
			}
		}
	}

	// Codex GPT models: if the label starts with a version number ("6 Luna" / "5.6 Terra ·
	// Command Code Plan"), restore the GPT- prefix; labels already including GPT stay as-is.
	last := lowID
	if slash := strings.LastIndex(last, "/"); slash >= 0 {
		last = last[slash+1:]
	}
	if strings.HasPrefix(last, "gpt-") && label != "" && label[0] >= '0' && label[0] <= '9' {
		return "GPT-" + label
	}
	if strings.HasPrefix(last, "gpt-") && label == "" {
		return "GPT-" + last[len("gpt-"):]
	}
	if label == "" {
		return modelLabel(id)
	}
	return label
}

func fetchAgentCatalog(agentID, workdir string) agentCatalog {
	spec := agentByID(agentID)
	if spec == nil {
		return agentCatalog{}
	}
	if strings.TrimSpace(workdir) == "" {
		workdir, _ = os.Getwd()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	client, err := newACPClient(ctx, workdir, agentID, nil)
	if err != nil {
		return agentCatalog{}
	}
	defer func() { _ = client.Close() }()

	res, err := client.call(ctx, "session/new", map[string]any{
		"cwd":        workdir,
		"mcpServers": []any{},
	})
	if err != nil {
		return agentCatalog{}
	}

	var newRes struct {
		// models is ACP's newer field (used by codex-acp, carries the full level list).
		Models struct {
			Available []struct {
				ModelID     string `json:"modelId"`
				Name        string `json:"name"`
				Description string `json:"description"`
			} `json:"availableModels"`
		} `json:"models"`
		ConfigOptions []struct {
			ID           string `json:"id"`
			Name         string `json:"name"`
			Description  string `json:"description"`
			CurrentValue string `json:"currentValue"`
			Options      []struct {
				Value       string `json:"value"`
				Name        string `json:"name"`
				Description string `json:"description"`
			} `json:"options"`
		} `json:"configOptions"`
	}
	if err := json.Unmarshal(res, &newRes); err != nil {
		return agentCatalog{}
	}

	cat := agentCatalog{
		Models:        make([]ModelOption, 0, 32),
		ContextLimits: map[string]int{},
	}
	seen := make(map[string]bool, 64)
	recordLimit := func(id string, parts ...string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if limit := parseModelContextWindow(parts...); limit > 0 {
			cat.ContextLimits[id] = limit
		}
	}
	add := func(id, label string, contextParts ...string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		label = cleanAgentModelLabel(agentID, id, label)
		recordLimit(id, append([]string{id, label}, contextParts...)...)
		if seen[id] {
			return
		}
		seen[id] = true
		if label == "" {
			label = modelLabel(id)
		}
		cat.Models = append(cat.Models, ModelOption{
			ID:    id,
			Label: label,
			Free:  strings.HasSuffix(id, "-free"),
		})
	}

	/* First collect the model entry in configOptions — the common place all three agents have,
	 * and its values can be used directly with session/set_config_option.
	 *
	 * Also record these "base names": they are needed later to decide whether to fold level
	 * variants from availableModels. */
	baseModels := make(map[string]bool, 64)
	defaultModel := ""
	for _, opt := range newRes.ConfigOptions {
		if opt.ID != "model" {
			continue
		}
		defaultModel = strings.TrimSpace(opt.CurrentValue)
		for _, v := range opt.Options {
			if id := strings.TrimSpace(v.Value); id != "" {
				baseModels[id] = true
			}
			add(v.Value, v.Name, v.Description)
		}
		break
	}
	cat.DefaultModel = defaultModel

	/* Then add models.availableModels.
	 *
	 * Only codex-acp provides this field, and it lists **every reasoning level as
	 * a separate model**: `gpt-6-luna[low]`, `gpt-6-luna[medium]`,
	 * `gpt-6-luna[high]`... Measured: most of the 351 entries are such variants.
	 *
	 * Those suffixed ids **cannot be set directly**: passing `gpt-6-luna[low]` to set_config_option
	 * fails with Invalid params; only the base name `gpt-6-luna` works. Effort is already handled by
	 * the selector at the bottom of the menu, so fold them into the base name here, leaving a single entry in the list.
	 *
	 * The criterion is "does the base name after stripping the suffix appear in configOptions", not
	 * matching a `[xxx]` regex: some model names may legitimately contain brackets (e.g.
	 * `claude-fable-5[1m]` is a real model name and must not be folded). */
	for _, m := range newRes.Models.Available {
		id := strings.TrimSpace(m.ModelID)
		if base, ok := stripEffortVariant(id, baseModels); ok {
			// The base name is already included via configOptions; just ensure it exists here.
			add(base, "", m.Name, m.Description)
			continue
		}
		add(id, m.Name, m.Description)
	}

	/* Effort config option.
	 *
	 * Names differ: opencode and Claude use "effort", Codex uses "reasoning_effort".
	 * So match by "id contains effort" rather than hard-coding one — this also avoids
	 * accidentally matching neighboring entries like "fast" / "mode". */
	for _, opt := range newRes.ConfigOptions {
		if !isEffortConfigID(opt.ID) || len(opt.Options) == 0 {
			continue
		}
		eff := &AgentEffortConfig{
			ConfigID: opt.ID,
			Current:  strings.TrimSpace(opt.CurrentValue),
			Options:  make([]EffortOption, 0, len(opt.Options)),
		}
		for _, v := range opt.Options {
			value := strings.TrimSpace(v.Value)
			if value == "" {
				continue
			}
			label := strings.TrimSpace(v.Name)
			if label == "" {
				label = value
			}
			eff.Options = append(eff.Options, EffortOption{ID: value, Label: label})
		}
		if len(eff.Options) > 0 {
			cat.Effort = eff
		}
		break
	}

	return cat
}

// fetchModelEffort queries the reasoning effort levels supported by a model.
//
// Flow: start session → set_config_option(model) → read effort options from the response.
// **Must actually switch to that model before reading**: ACP returns "what is available for the
// current model", not "what the agent supports". Measured: after switching Codex to
// gpt-5.6-terra, levels changed from 5 to 6 (adding ultra).
//
// Returning nil means this agent/model has no effort concept, or probing failed.
func fetchModelEffort(agentID, model, workdir string) *AgentEffortConfig {
	if strings.TrimSpace(workdir) == "" {
		workdir, _ = os.Getwd()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	client, err := newACPClient(ctx, workdir, agentID, nil)
	if err != nil {
		return nil
	}
	defer func() { _ = client.Close() }()

	res, err := client.call(ctx, "session/new", map[string]any{
		"cwd":        workdir,
		"mcpServers": []any{},
	})
	if err != nil {
		return nil
	}

	var newRes struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(res, &newRes); err != nil || newRes.SessionID == "" {
		return nil
	}

	// Switch to the target model. The response carries the new configOptions — no need to query again.
	setRes, err := client.call(ctx, "session/set_config_option", map[string]any{
		"sessionId": newRes.SessionID,
		"configId":  "model",
		"value":     model,
	})
	if err != nil {
		// Model name not accepted (some agents only accept short names from configOptions).
		return nil
	}

	var coRes struct {
		ConfigOptions []struct {
			ID           string `json:"id"`
			CurrentValue string `json:"currentValue"`
			Options      []struct {
				Value string `json:"value"`
				Name  string `json:"name"`
			} `json:"options"`
		} `json:"configOptions"`
	}
	if err := json.Unmarshal(setRes, &coRes); err != nil {
		return nil
	}

	for _, opt := range coRes.ConfigOptions {
		if !isEffortConfigID(opt.ID) || len(opt.Options) == 0 {
			continue
		}
		eff := &AgentEffortConfig{
			ConfigID: opt.ID,
			Current:  strings.TrimSpace(opt.CurrentValue),
			Options:  make([]EffortOption, 0, len(opt.Options)),
		}
		for _, v := range opt.Options {
			value := strings.TrimSpace(v.Value)
			if value == "" {
				continue
			}
			label := strings.TrimSpace(v.Name)
			if label == "" {
				label = value
			}
			eff.Options = append(eff.Options, EffortOption{ID: value, Label: label})
		}
		if len(eff.Options) > 0 {
			return eff
		}
	}
	return nil
}

// stripEffortVariant determines whether an id is "base name + reasoning level suffix".
//
// Criterion: after stripping the trailing `[...]`, the remainder **exists in baseModels**.
// Only then fold it — meaning the agent split different levels of the same model into
// multiple entries, and the real model is that base name.
//
// Why not regex-match `[a-z]+`: `claude-fable-5[1m]` is a real model name
// (1M context), and `grok-4.7@256k` also carries a context suffix. Their stripped base
// is not in configOptions, so they are not falsely folded.
func stripEffortVariant(id string, baseModels map[string]bool) (string, bool) {
	open := strings.LastIndex(id, "[")
	if open <= 0 || !strings.HasSuffix(id, "]") {
		return "", false
	}
	base := strings.TrimSpace(id[:open])
	if base == "" || !baseModels[base] {
		return "", false
	}
	return base, true
}

// isEffortConfigID determines whether a configOption is reasoning effort.
func isEffortConfigID(id string) bool {
	id = strings.ToLower(strings.TrimSpace(id))
	return strings.Contains(id, "effort") || strings.Contains(id, "reasoning")
}

// resetAgentModels clears an agent's cache, used to force a refresh.
func resetAgentModels(agentID string) {
	agentModels.mu.Lock()
	delete(agentModels.catalog, agentID)
	agentModels.mu.Unlock()
}
