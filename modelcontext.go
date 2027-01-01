package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Context hints come from the model catalog, display name, or model id; common forms:
//   - claude-sonnet-5[1m] / workbuddy/minimax-m4-highspeed[1m]
//   - cursor/grok-4.7@256k
//   - Custom Opus model (1M context)
//
// Match only explicit hints with a number + k/m, to avoid mistaking version numbers like glm-5.3 for window sizes.
var contextWindowHintPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\[\s*(\d+(?:\.\d+)?)\s*([mk])\s*\]`),
	regexp.MustCompile(`(?i)@\s*(\d+(?:\.\d+)?)\s*([mk])\b`),
	regexp.MustCompile(`(?i)\(\s*(\d+(?:\.\d+)?)\s*([mk])\s*context\s*\)`),
	regexp.MustCompile(`(?i)\b(\d+(?:\.\d+)?)\s*([mk])\s*context\b`),
}

// parseModelContextWindow extracts an explicit context window (in tokens) from several text snippets.
func parseModelContextWindow(parts ...string) int {
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		for _, re := range contextWindowHintPatterns {
			m := re.FindStringSubmatch(part)
			if len(m) != 3 {
				continue
			}
			n, err := strconv.ParseFloat(m[1], 64)
			if err != nil || n <= 0 {
				continue
			}
			mult := 1_000.0
			if strings.EqualFold(m[2], "m") {
				mult = 1_000_000.0
			}
			return int(math.Round(n * mult))
		}
	}
	return 0
}

/* Model context window catalog.
 *
 * Why it's needed: ACP's session/new / configOptions only give a model id, not the context
 * window size; before the agent finishes a turn and reports usage_update, Crew cards can only
 * show used tokens, not "used / total window". And after the user switches model or agent,
 * we want to immediately see the new model's total context size in crew-ctx-readout.
 *
 * opencode's own background service provides /api/model, each model carrying limit.context.
 * Here we read and cache it via `opencode api GET /api/model` (in-process TTL), as the context
 * window source for model switching / static Crew cards; the window reported at runtime by
 * usage_update still takes priority (see rememberModelContextLimit).
 */

// opencodeModelLimitsTTL is the catalog cache validity period. The catalog changes infrequently, so
// there's no need to start a CLI process for every model switch; after expiry it re-reads.
const opencodeModelLimitsTTL = 10 * time.Minute

// opencodeModelLimitsRetry is the retry interval after a read failure, so a snapshot poll doesn't
// block waiting every time when the opencode service is unavailable.
const opencodeModelLimitsRetry = 15 * time.Second

// opencodeModelLimitsTimeout is the timeout for reading the model catalog.
const opencodeModelLimitsTimeout = 2 * time.Second

var opencodeModelStore struct {
	mu           sync.RWMutex
	limits       map[string]int
	defaultModel string
	fetchedAt    time.Time
	attemptAt    time.Time
	fetching     chan struct{}
}

// opencodeModelLimitsRunner reads the model catalog JSON. Replaced with a fake in tests.
var opencodeModelLimitsRunner = defaultOpenCodeModelLimitsRunner

// opencodeConfigRunner reads the opencode config to determine an agent's default model
// (the runtime falls back to it when the requested model is unavailable). Replaced with a fake in tests.
var opencodeConfigRunner = defaultOpenCodeConfigRunner

func defaultOpenCodeModelLimitsRunner(ctx context.Context) ([]byte, error) {
	if runningUnderTest() {
		return nil, fmt.Errorf("测试环境跳过模型目录探测")
	}
	bin := resolveOpenCodeBinary()
	cmd := exec.CommandContext(ctx, bin, "api", "GET", "/api/model")
	hideWindow(cmd)
	return cmd.Output()
}

func defaultOpenCodeConfigRunner(ctx context.Context) ([]byte, error) {
	if runningUnderTest() {
		return nil, fmt.Errorf("测试环境跳过 opencode 配置探测")
	}
	bin := resolveOpenCodeBinary()
	cmd := exec.CommandContext(ctx, bin, "api", "GET", "/api/config")
	hideWindow(cmd)
	return cmd.Output()
}

// parseOpenCodeModelLimits extracts "provider/model -> context" from the /api/model response.
func parseOpenCodeModelLimits(data []byte) map[string]int {
	out := map[string]int{}
	start := strings.IndexByte(string(data), '{')
	if start < 0 {
		return out
	}
	var payload struct {
		Data []struct {
			ID         string `json:"id"`
			ModelID    string `json:"modelID"`
			ProviderID string `json:"providerID"`
			Limit      struct {
				Context int `json:"context"`
			} `json:"limit"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data[start:], &payload); err != nil {
		return out
	}
	for _, m := range payload.Data {
		limit := m.Limit.Context
		if limit <= 0 {
			continue
		}
		provider := strings.TrimSpace(m.ProviderID)
		if provider == "" {
			continue
		}
		if id := strings.TrimSpace(m.ID); id != "" {
			out[provider+"/"+id] = limit
		}
		if id := strings.TrimSpace(m.ModelID); id != "" {
			out[provider+"/"+id] = limit
		}
	}
	return out
}

// parseOpenCodeDefaultModel reads the user-configured default model from the /api/config response.
// The config is an array of sources, later sources override earlier ones; model may be a "provider/model"
// string or a {providerID, model} object.
func parseOpenCodeDefaultModel(data []byte) string {
	start := strings.IndexByte(string(data), '[')
	end := strings.LastIndexByte(string(data), ']')
	if start < 0 || end <= start {
		return ""
	}
	var sources []struct {
		Info map[string]json.RawMessage `json:"info"`
	}
	if err := json.Unmarshal(data[start:end+1], &sources); err != nil {
		return ""
	}
	out := ""
	for _, src := range sources {
		raw, ok := src.Info["model"]
		if !ok {
			continue
		}
		var str string
		if json.Unmarshal(raw, &str) == nil {
			if s := strings.TrimSpace(str); s != "" {
				out = s
			}
			continue
		}
		var obj struct {
			ProviderID string `json:"providerID"`
			Model      string `json:"model"`
		}
		if json.Unmarshal(raw, &obj) == nil {
			provider := strings.TrimSpace(obj.ProviderID)
			model := strings.TrimSpace(obj.Model)
			if provider != "" && model != "" {
				out = provider + "/" + model
			}
		}
	}
	return out
}

// openCodeDefaultModel returns the cached opencode default model id.
func openCodeDefaultModel() string {
	opencodeModelStore.mu.RLock()
	model := opencodeModelStore.defaultModel
	opencodeModelStore.mu.RUnlock()
	return model
}

// mergeModelContextLimits writes window sizes read from the catalog into the process-level cache.
func mergeModelContextLimits(limits map[string]int) {
	if len(limits) == 0 {
		return
	}
	opencodeModelStore.mu.Lock()
	if opencodeModelStore.limits == nil {
		opencodeModelStore.limits = map[string]int{}
	}
	for model, limit := range limits {
		if model != "" && limit > 0 {
			opencodeModelStore.limits[model] = limit
		}
	}
	opencodeModelStore.mu.Unlock()
}

// lookupAgentDefaultModel returns the agent's default model from the catalog cache (the model
// configOption currentValue of session/new). Returns empty string when not cached.
func lookupAgentDefaultModel(agentID string) string {
	agentID = strings.ToLower(strings.TrimSpace(agentID))
	if agentID == "" {
		return ""
	}
	agentModels.mu.Lock()
	defer agentModels.mu.Unlock()
	if cat, ok := agentModels.catalog[agentID]; ok {
		return strings.TrimSpace(cat.DefaultModel)
	}
	return ""
}

// lookupAgentModelContextLimit looks up a model's context window from an (or any) agent's model catalog cache.
// Prefer ContextLimits parsed from id/name/description when fetched; otherwise parse the cached model display name.
func lookupAgentModelContextLimit(agentID, model string) int {
	model = strings.TrimSpace(model)
	if model == "" {
		return 0
	}
	fromCatalog := func(cat agentCatalog) int {
		if cat.ContextLimits != nil {
			if limit := cat.ContextLimits[model]; limit > 0 {
				return limit
			}
		}
		for _, m := range cat.Models {
			if m.ID != model {
				continue
			}
			if limit := parseModelContextWindow(m.ID, m.Label); limit > 0 {
				return limit
			}
		}
		return 0
	}

	agentID = strings.ToLower(strings.TrimSpace(agentID))
	agentModels.mu.Lock()
	defer agentModels.mu.Unlock()
	if agentID != "" {
		if cat, ok := agentModels.catalog[agentID]; ok {
			if limit := fromCatalog(cat); limit > 0 {
				return limit
			}
		}
	}
	for id, cat := range agentModels.catalog {
		if id == agentID {
			continue
		}
		if limit := fromCatalog(cat); limit > 0 {
			return limit
		}
	}
	return 0
}

func isClaudeCodeAgent(agent string) bool {
	a := strings.ToLower(strings.TrimSpace(agent))
	return a == "claudecode" || a == "claude"
}

// claudeCodeFallbackContextLimit is the fallback when both the Claude Code catalog and hints lack a window.
// The Claude Code adapter defaults unknown models to 1M; older standard claude-* models use 200K.
func claudeCodeFallbackContextLimit(model string) int {
	lower := strings.ToLower(strings.TrimSpace(model))
	switch lower {
	case "", "default":
		return 1_000_000
	}
	if strings.HasPrefix(lower, "claude-") && !strings.Contains(lower, "[1m]") {
		return 200_000
	}
	return 1_000_000
}

// lookupCatalogModelContextLimit returns the context window size cached in the model catalog.
func lookupCatalogModelContextLimit(model string) int {
	model = strings.TrimSpace(model)
	if model == "" {
		return 0
	}
	opencodeModelStore.mu.RLock()
	limit := opencodeModelStore.limits[model]
	opencodeModelStore.mu.RUnlock()
	return limit
}

// ensureOpenCodeModelLimits ensures opencode's model catalog is loaded.
// Concurrent callers wait for the same probe without spawning duplicate processes; failures aren't retried within the retry interval.
func ensureOpenCodeModelLimits() {
	now := time.Now()

	opencodeModelStore.mu.Lock()
	if !opencodeModelStore.fetchedAt.IsZero() &&
		now.Sub(opencodeModelStore.fetchedAt) < opencodeModelLimitsTTL {
		opencodeModelStore.mu.Unlock()
		return
	}
	if !opencodeModelStore.attemptAt.IsZero() &&
		now.Sub(opencodeModelStore.attemptAt) < opencodeModelLimitsRetry {
		opencodeModelStore.mu.Unlock()
		return
	}
	if wait := opencodeModelStore.fetching; wait != nil {
		opencodeModelStore.mu.Unlock()
		<-wait
		return
	}
	wait := make(chan struct{})
	opencodeModelStore.fetching = wait
	opencodeModelStore.attemptAt = now
	opencodeModelStore.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), opencodeModelLimitsTimeout)
	data, err := opencodeModelLimitsRunner(ctx)
	cancel()

	parsed := parseOpenCodeModelLimits(data)
	defaultModel := ""
	if err == nil && len(parsed) > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), opencodeModelLimitsTimeout)
		cfg, cfgErr := opencodeConfigRunner(ctx)
		cancel()
		if cfgErr == nil {
			defaultModel = parseOpenCodeDefaultModel(cfg)
		}
	}
	opencodeModelStore.mu.Lock()
	if err == nil && len(parsed) > 0 {
		if opencodeModelStore.limits == nil {
			opencodeModelStore.limits = map[string]int{}
		}
		for model, limit := range parsed {
			if model != "" && limit > 0 {
				opencodeModelStore.limits[model] = limit
			}
		}
		if defaultModel != "" {
			opencodeModelStore.defaultModel = defaultModel
		}
		opencodeModelStore.fetchedAt = time.Now()
	}
	opencodeModelStore.fetching = nil
	close(wait)
	opencodeModelStore.mu.Unlock()
}

// isOpenCodeAgent reports whether the agent's model catalog comes from the opencode service.
func isOpenCodeAgent(agent string) bool {
	a := strings.ToLower(strings.TrimSpace(agent))
	return a == "" || a == "opencode"
}

// ensureModelContextLimit returns the total context window of a model under an agent; when unknown,
// tries to read that agent's model catalog. Synchronous calls probe only once on first catalog miss.
// defaultModelForAgent returns an agent's current default model, used when creating a Crew to fill in a
// definite model for members without a model, rather than leaving them blank or falling back to another agent's default.
func (c *CrewService) defaultModelForAgent(agent string) string {
	agent = strings.TrimSpace(agent)
	if agent == "" {
		agent = defaultAgentID
	}
	if isOpenCodeAgent(agent) {
		ensureOpenCodeModelLimits()
		if def := openCodeDefaultModel(); def != "" {
			return def
		}
	}
	if def := lookupAgentDefaultModel(agent); def != "" {
		return def
	}
	return ""
}

func (c *CrewService) ensureModelContextLimit(agent, model string) int {
	if limit := c.ModelContextLimit(model); limit > 0 {
		return limit
	}
	if isOpenCodeAgent(agent) {
		ensureOpenCodeModelLimits()
		if limit := c.ModelContextLimit(model); limit > 0 {
			return limit
		}
	}
	if limit := lookupAgentModelContextLimit(agent, model); limit > 0 {
		return limit
	}
	if isClaudeCodeAgent(agent) {
		return claudeCodeFallbackContextLimit(model)
	}
	return 0
}

// resolveCrewModel resolves the model in a Crew to the one that will actually run.
// When an opencode-requested model is unavailable it falls back to the default model on session creation;
// static Crew cards resolve by the same rule, so the context window and model label don't stay on an unavailable old model.
func (c *CrewService) resolveCrewModel(agent, model string) string {
	agent = strings.TrimSpace(agent)
	model = strings.TrimSpace(model)
	if !isOpenCodeAgent(agent) {
		if model != "" {
			return model
		}
		if def := lookupAgentDefaultModel(agent); def != "" {
			return def
		}
		return model
	}
	if model != "" && c.ensureModelContextLimit(agent, model) > 0 {
		return model
	}
	ensureOpenCodeModelLimits()
	if model != "" && c.ModelContextLimit(model) > 0 {
		return model
	}
	if def := openCodeDefaultModel(); def != "" && c.ModelContextLimit(def) > 0 {
		return def
	}
	return model
}

// warmModelContextLimits pre-warms the agent's model catalog when switching model or agent,
// so the following Crew snapshot can immediately show the new model's total context size.
func warmModelContextLimits(agent string) {
	if isOpenCodeAgent(agent) {
		go ensureOpenCodeModelLimits()
	}
}

// resetOpenCodeModelLimitsForTest clears the process-level cache for test isolation.
func resetOpenCodeModelLimitsForTest() {
	opencodeModelStore.mu.Lock()
	opencodeModelStore.limits = nil
	opencodeModelStore.defaultModel = ""
	opencodeModelStore.fetchedAt = time.Time{}
	opencodeModelStore.attemptAt = time.Time{}
	opencodeModelStore.fetching = nil
	opencodeModelStore.mu.Unlock()
}
