package agent

import (
	"context"
	"log/slog"
	"sync"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/config"
)

// ModelSet is the large and small model an agent sends requests through.
type ModelSet struct {
	Large, Small Model
}

// coordinatorModels is every model the coordinator's agents share. On Copilot,
// subagents get their own large model so it bills them as agent-initiated;
// elsewhere subLarge is large. The small model is always built that way.
//
// optional holds the optional slots (plan, research, web, subagent_write,
// vision) that are set and built. An unset slot, or one that failed to
// build, is absent, and its consumer falls back as described by
// [config.SelectedModelType.Fallbacks].
type coordinatorModels struct {
	large, subLarge, small Model
	optional               map[config.SelectedModelType]Model
}

// slot returns the built model of an optional slot, if it is set.
func (m coordinatorModels) slot(t config.SelectedModelType) (Model, bool) {
	model, ok := m.optional[t]
	return model, ok
}

// resolve returns the model serving slot t: the slot's own model when set,
// otherwise the first set fallback. Fallbacks to large resolve to subLarge
// when the slot serves a subagent. ok is false only for a slot without
// fallbacks that is unset.
func (m coordinatorModels) resolve(t config.SelectedModelType) (Model, bool) {
	for _, s := range append([]config.SelectedModelType{t}, t.Fallbacks()...) {
		switch s {
		case config.SelectedModelTypeLarge:
			if slotIsSubAgent(t) {
				return m.subLarge, true
			}
			return m.large, true
		case config.SelectedModelTypeSmall:
			return m.small, true
		}
		if model, ok := m.slot(s); ok {
			return model, true
		}
	}
	return Model{}, false
}

// slotIsSubAgent reports whether an optional slot serves agent-initiated
// requests, which Copilot bills differently. Only plan serves a main agent.
func slotIsSubAgent(t config.SelectedModelType) bool {
	return t != config.SelectedModelTypePlan && t != config.SelectedModelTypeLarge
}

// rebuildModels rebuilds every shared model from the live config and
// publishes them together. Rebuilds are serialized, so one that read an older
// config can never publish over one that read a newer credential.
func (c *coordinator) rebuildModels(ctx context.Context) error {
	c.rebuildMu.Lock()
	defer c.rebuildMu.Unlock()

	large, err := c.buildModel(ctx, config.SelectedModelTypeLarge, false)
	if err != nil {
		return err
	}
	subLarge := large
	if large.ModelCfg.Provider == string(catwalk.InferenceProviderCopilot) {
		subLarge, err = c.buildModel(ctx, config.SelectedModelTypeLarge, true)
		if err != nil {
			return err
		}
	}
	small, err := c.buildModel(ctx, config.SelectedModelTypeSmall, true)
	if err != nil {
		return err
	}
	c.models.Set(coordinatorModels{
		large:    large,
		subLarge: subLarge,
		small:    small,
		optional: c.buildOptionalModels(ctx),
	})

	// Override models rebuild lazily on their next use.
	c.modelsGen.Add(1)
	return nil
}

// buildOptionalModels builds every optional slot that is set. A slot that
// fails to build is left out so its consumer falls back, rather than
// failing the turn; the failure is logged once until it changes. Caller
// must hold rebuildMu.
func (c *coordinator) buildOptionalModels(ctx context.Context) map[config.SelectedModelType]Model {
	cfg := c.cfg.Config()
	var built map[config.SelectedModelType]Model
	for _, t := range config.AllSelectedModelTypes() {
		if !t.IsOptional() {
			continue
		}
		if _, ok := cfg.Models[t]; !ok {
			delete(c.optionalModelErrs, t)
			continue
		}
		model, err := c.buildModel(ctx, t, slotIsSubAgent(t))
		if err != nil {
			if c.optionalModelErrs == nil {
				c.optionalModelErrs = make(map[config.SelectedModelType]string)
			}
			if c.optionalModelErrs[t] != err.Error() {
				c.optionalModelErrs[t] = err.Error()
				slog.Warn("Failed to build optional model, falling back",
					"type", t, "fallback", t.Fallbacks(), "error", err)
			}
			continue
		}
		delete(c.optionalModelErrs, t)
		if built == nil {
			built = make(map[config.SelectedModelType]Model)
		}
		built[t] = model
	}
	return built
}

// overrideModelKey identifies a per-dispatch override selection.
type overrideModelKey struct {
	provider string
	model    string
	think    bool
	effort   string
}

// overrideModel is the shared build of one override selection. It is built
// as a subagent model, so Copilot bills it as agent-initiated.
type overrideModel struct {
	sel config.SelectedModel

	mu    sync.Mutex
	model Model
	gen   uint64 // c.modelsGen the build was made under.
}

// current returns the build, rebuilding it first if the shared models were
// rebuilt since. A failed rebuild keeps the old build rather than moving a
// running subagent onto the session default.
func (o *overrideModel) current(c *coordinator) Model {
	model, _ := o.refresh(c)
	return model
}

func (o *overrideModel) refresh(c *coordinator) (Model, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	gen := c.modelsGen.Load()
	if o.gen == gen {
		return o.model, nil
	}
	model, err := c.buildModelFromSelection(context.Background(), o.sel, true)
	if err != nil {
		if o.model.Model != nil {
			slog.Warn("Failed to refresh an overridden subagent model",
				"model", o.sel.Model, "provider", o.sel.Provider, "error", err)
		}
		return o.model, err
	}
	o.model, o.gen = model, gen
	return o.model, nil
}

// overrideModel returns the shared, built model for a selection. A selection
// that fails its first build is not cached, so a later dispatch tries afresh.
func (c *coordinator) overrideModel(sel config.SelectedModel) (*overrideModel, error) {
	key := overrideModelKey{provider: sel.Provider, model: sel.Model, think: sel.Think, effort: sel.ReasoningEffort}
	c.overrideModelsMu.Lock()
	if c.overrideModels == nil {
		c.overrideModels = make(map[overrideModelKey]*overrideModel)
	}
	entry, ok := c.overrideModels[key]
	if !ok {
		entry = &overrideModel{sel: sel, gen: ^uint64(0)}
		c.overrideModels[key] = entry
	}
	c.overrideModelsMu.Unlock()

	if model, err := entry.refresh(c); model.Model == nil {
		c.overrideModelsMu.Lock()
		if c.overrideModels[key] == entry {
			delete(c.overrideModels, key)
		}
		c.overrideModelsMu.Unlock()
		return nil, err
	}
	return entry, nil
}

func (c *coordinator) mainModels() ModelSet {
	m := c.models.Get()
	return ModelSet{Large: m.large, Small: m.small}
}

// planModels serves the plan-mode main agent: the plan slot, falling back
// to large.
func (c *coordinator) planModels() ModelSet {
	return c.slotModels(config.SelectedModelTypePlan)
}

func (c *coordinator) subAgentModels() ModelSet {
	m := c.models.Get()
	return ModelSet{Large: m.subLarge, Small: m.small}
}

// researchModels serves read-only subagents: the research slot, falling
// back to the subagent large model.
func (c *coordinator) researchModels() ModelSet {
	return c.slotModels(config.SelectedModelTypeResearch)
}

// subAgentWriteModels serves subagents with write access: the
// subagent_write slot, falling back to the subagent large model.
func (c *coordinator) subAgentWriteModels() ModelSet {
	return c.slotModels(config.SelectedModelTypeSubagentWrite)
}

// taskModels returns the model set function for a task subagent variant.
func (c *coordinator) taskModels(canWrite bool) func() ModelSet {
	if canWrite {
		return c.subAgentWriteModels
	}
	return c.researchModels
}

// webModels serves the agentic_fetch subagent, which uses one model for
// everything: the web slot, falling back to research when set, else small.
func (c *coordinator) webModels() ModelSet {
	m := c.models.Get()
	web, _ := m.resolve(config.SelectedModelTypeWeb)
	return ModelSet{Large: web, Small: web}
}

// slotModels pairs the model serving slot t with the shared small model.
func (c *coordinator) slotModels(t config.SelectedModelType) ModelSet {
	m := c.models.Get()
	large, _ := m.resolve(t)
	return ModelSet{Large: large, Small: m.small}
}

// visionModel returns the vision slot's model. ok is false when the slot is
// unset or failed to build: vision has no fallback, so callers should treat
// that as the feature being off.
func (c *coordinator) visionModel() (Model, bool) {
	return c.models.Get().slot(config.SelectedModelTypeVision)
}

// currentBuildOf returns the latest build of the model a turn started with, so
// a retry gets a refreshed credential but a model switch waits for the next
// turn.
func (a *sessionAgent) currentBuildOf(started Model) fantasy.LanguageModel {
	m := a.models().Large
	if m.ModelCfg.Provider != started.ModelCfg.Provider || m.ModelCfg.Model != started.ModelCfg.Model {
		return started.Model
	}
	return m.Model
}
