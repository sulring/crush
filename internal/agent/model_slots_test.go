package agent

import (
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

// slotModelIDs reports the model each consumer of the optional slots runs
// on, as provider/model.
func slotModelIDs(c *coordinator) map[string]string {
	web := c.webModels()
	return map[string]string{
		"main":        modelDisplayName(c.mainModels().Large),
		"plan":        modelDisplayName(c.planModels().Large),
		"research":    modelDisplayName(c.researchModels().Large),
		"write":       modelDisplayName(c.subAgentWriteModels().Large),
		"web":         modelDisplayName(web.Large),
		"web-small":   modelDisplayName(web.Small),
		"small":       modelDisplayName(c.mainModels().Small),
		"plan-small":  modelDisplayName(c.planModels().Small),
		"subagent":    modelDisplayName(c.subAgentModels().Large),
		"task-small":  modelDisplayName(c.researchModels().Small),
		"write-small": modelDisplayName(c.subAgentWriteModels().Small),
	}
}

// With no optional slot configured, every consumer runs on the model it ran
// on before the slots existed.
func TestModelSlotsUnsetKeepTodaysModels(t *testing.T) {
	t.Parallel()
	c, _ := newOverrideTestCoordinator(t)

	require.Equal(t, map[string]string{
		"main":        "mock/mock-reasoner",
		"plan":        "mock/mock-reasoner",
		"research":    "mock/mock-reasoner",
		"write":       "mock/mock-reasoner",
		"web":         "mock/mock-model",
		"web-small":   "mock/mock-model",
		"small":       "mock/mock-model",
		"plan-small":  "mock/mock-model",
		"subagent":    "mock/mock-reasoner",
		"task-small":  "mock/mock-model",
		"write-small": "mock/mock-model",
	}, slotModelIDs(c))

	_, ok := c.visionModel()
	require.False(t, ok, "vision has no fallback")
}

func TestModelSlotsSetAreUsed(t *testing.T) {
	t.Parallel()
	c, _ := newOverrideTestCoordinator(t)
	other := config.SelectedModel{Provider: "other", Model: "other-model"}
	thinker := config.SelectedModel{Provider: "mock", Model: "mock-thinker"}
	c.cfg.OverridePreferredModel(config.SelectedModelTypePlan, other)
	c.cfg.OverridePreferredModel(config.SelectedModelTypeResearch, thinker)
	c.cfg.OverridePreferredModel(config.SelectedModelTypeSubagentWrite, other)
	c.cfg.OverridePreferredModel(config.SelectedModelTypeVision, thinker)
	require.NoError(t, c.rebuildModels(t.Context()))

	got := slotModelIDs(c)
	require.Equal(t, "mock/mock-reasoner", got["main"], "large is untouched")
	require.Equal(t, "mock/mock-model", got["small"], "small is untouched")
	require.Equal(t, "other/other-model", got["plan"])
	require.Equal(t, "mock/mock-thinker", got["research"])
	require.Equal(t, "other/other-model", got["write"])
	// Web is unset, so it follows research now that research is set.
	require.Equal(t, "mock/mock-thinker", got["web"])
	require.Equal(t, "mock/mock-thinker", got["web-small"])
	// Small stays small for every agent.
	require.Equal(t, "mock/mock-model", got["plan-small"])
	require.Equal(t, "mock/mock-model", got["task-small"])

	vision, ok := c.visionModel()
	require.True(t, ok)
	require.Equal(t, "mock/mock-thinker", modelDisplayName(vision))

	// An explicit web slot wins over research.
	c.cfg.OverridePreferredModel(config.SelectedModelTypeWeb, other)
	require.NoError(t, c.rebuildModels(t.Context()))
	require.Equal(t, "other/other-model", slotModelIDs(c)["web"])

	// Task subagents pick their slot by access level.
	agents, err := c.taskAgents(t.Context(), false)
	require.NoError(t, err)
	require.Equal(t, "mock/mock-thinker", modelDisplayName(agents[accessRead].Model()))
	require.Equal(t, "other/other-model", modelDisplayName(agents[accessWrite].Model()))

	// A reasoning-only dispatch override adjusts the variant's own slot.
	sel, ok, refusal := c.resolveModelOverride(accessRead, AgentDispatchParams{Reasoning: "on"}, Model{})
	require.Empty(t, refusal)
	require.True(t, ok)
	require.Equal(t, "mock-thinker", sel.Model)
	require.True(t, sel.Think)

	// A per-dispatch model override still takes precedence.
	agent, _, ok, refusal := c.overrideDispatchAgent(t.Context(), accessRead, AgentDispatchParams{
		Provider: "mock",
		Model:    "mock-model",
	}, c.mainModels().Large)
	require.Empty(t, refusal)
	require.True(t, ok)
	require.Equal(t, "mock/mock-model", modelDisplayName(agent.Model()))
}

// An optional slot that fails to build falls back instead of failing the
// rebuild every turn depends on.
func TestModelSlotsBuildFailureFallsBack(t *testing.T) {
	t.Parallel()
	c, _ := newOverrideTestCoordinator(t)
	c.cfg.OverridePreferredModel(config.SelectedModelTypePlan, config.SelectedModel{Provider: "ghost", Model: "nope"})
	c.cfg.OverridePreferredModel(config.SelectedModelTypeResearch, config.SelectedModel{Provider: "mock", Model: "missing"})
	c.cfg.OverridePreferredModel(config.SelectedModelTypeVision, config.SelectedModel{Provider: "ghost", Model: "nope"})
	require.NoError(t, c.rebuildModels(t.Context()))

	got := slotModelIDs(c)
	require.Equal(t, "mock/mock-reasoner", got["plan"])
	require.Equal(t, "mock/mock-reasoner", got["research"])
	require.Equal(t, "mock/mock-model", got["web"], "research failed, so web keeps small")
	_, ok := c.visionModel()
	require.False(t, ok)
	require.Len(t, c.optionalModelErrs, 3)

	// Clearing the slots clears the remembered failures.
	c.cfg.Config().Models = map[config.SelectedModelType]config.SelectedModel{
		config.SelectedModelTypeLarge: c.cfg.Config().Models[config.SelectedModelTypeLarge],
		config.SelectedModelTypeSmall: c.cfg.Config().Models[config.SelectedModelTypeSmall],
	}
	require.NoError(t, c.rebuildModels(t.Context()))
	require.Empty(t, c.optionalModelErrs)
}

// The plan agent runs on the plan slot, so switching to plan mode switches
// the model the coordinator reports.
func TestPlanAgentRunsOnPlanSlot(t *testing.T) {
	t.Parallel()
	c, _ := newOverrideTestCoordinator(t)
	c.cfg.OverridePreferredModel(config.SelectedModelTypePlan, config.SelectedModel{Provider: "other", Model: "other-model"})
	require.NoError(t, c.rebuildModels(t.Context()))

	planCfg := c.cfg.Config().Agents[config.AgentPlan]
	planCfg.AllowedTools = nil
	p, err := loadPrompt(c.cfg, "plan")
	require.NoError(t, err)
	plan, err := c.buildAgentWithModels(t.Context(), &c.readyWg, p, planCfg, false, c.planModels)
	require.NoError(t, err)
	require.NoError(t, c.readyWg.Wait())
	require.Equal(t, "other/other-model", modelDisplayName(plan.Model()))

	coderCfg := c.cfg.Config().Agents[config.AgentCoder]
	coderCfg.AllowedTools = nil
	p, err = loadPrompt(c.cfg, "coder")
	require.NoError(t, err)
	coder, err := c.buildAgent(t.Context(), &c.readyWg, p, coderCfg, false)
	require.NoError(t, err)
	require.NoError(t, c.readyWg.Wait())
	require.Equal(t, "mock/mock-reasoner", modelDisplayName(coder.Model()))

	c.agents = map[string]SessionAgent{config.AgentCoder: coder, config.AgentPlan: plan}
	require.NoError(t, c.SetMainAgent(config.AgentPlan))
	require.Equal(t, "other/other-model", modelDisplayName(c.Model()))
	require.NoError(t, c.SetMainAgent(config.AgentCoder))
	require.Equal(t, "mock/mock-reasoner", modelDisplayName(c.Model()))
}
