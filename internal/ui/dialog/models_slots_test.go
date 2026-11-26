package dialog

import (
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

func TestModelTypeCyclesEverySlot(t *testing.T) {
	t.Parallel()

	var seen []config.SelectedModelType
	mt := ModelTypeLarge
	for range modelTypeCount {
		seen = append(seen, mt.Config())
		mt = mt.Next(1)
	}
	require.Equal(t, config.AllSelectedModelTypes(), seen)
	require.Equal(t, ModelTypeLarge, mt, "tab wraps around")
	require.Equal(t, ModelTypeVision, ModelTypeLarge.Next(-1), "shift+tab wraps around")
	require.Equal(t, "Subagent write", ModelTypeSubagentWrite.String())
	require.Equal(t, config.SelectedModelType(""), ModelType(99).Config())
}

func TestModelTypePlaceholderNamesFallback(t *testing.T) {
	t.Parallel()

	cfg := &config.Config{Models: map[config.SelectedModelType]config.SelectedModel{
		config.SelectedModelTypeLarge: {Provider: "p", Model: "l"},
		config.SelectedModelTypeSmall: {Provider: "p", Model: "s"},
	}}
	require.Equal(t, "Choose a model for large, complex tasks", ModelTypeLarge.Placeholder(cfg))
	require.Equal(t, "Choose a model for small, simple tasks", ModelTypeSmall.Placeholder(cfg))
	require.Equal(t, "Choose a model for plan mode (unset: uses Large)", ModelTypePlan.Placeholder(cfg))
	require.Equal(t, "Choose a model for web search and fetch (unset: uses Small)", ModelTypeWeb.Placeholder(cfg))
	require.Equal(t, "Choose a model for describing images (unset: off)", ModelTypeVision.Placeholder(cfg))

	cfg.Models[config.SelectedModelTypeResearch] = config.SelectedModel{Provider: "p", Model: "r"}
	require.Equal(t, "Choose a model for read-only subagents", ModelTypeResearch.Placeholder(cfg))
	require.Equal(t, "Choose a model for web search and fetch (unset: uses Research)", ModelTypeWeb.Placeholder(cfg))
}
