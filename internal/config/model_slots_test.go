package config

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/env"
	"github.com/stretchr/testify/require"
)

func TestSelectedModelTypeFallbacks(t *testing.T) {
	t.Parallel()

	require.Equal(t, []SelectedModelType{
		SelectedModelTypeLarge,
		SelectedModelTypeSmall,
		SelectedModelTypePlan,
		SelectedModelTypeResearch,
		SelectedModelTypeWeb,
		SelectedModelTypeSubagentWrite,
		SelectedModelTypeVision,
	}, AllSelectedModelTypes())

	require.False(t, SelectedModelTypeLarge.IsOptional())
	require.False(t, SelectedModelTypeSmall.IsOptional())
	require.False(t, SelectedModelType("bogus").IsOptional())
	require.False(t, SelectedModelType("bogus").IsValid())
	for _, typ := range AllSelectedModelTypes()[2:] {
		require.True(t, typ.IsOptional(), typ)
	}

	require.Nil(t, SelectedModelTypeLarge.Fallbacks())
	require.Nil(t, SelectedModelTypeVision.Fallbacks())
	require.Equal(t, []SelectedModelType{SelectedModelTypeLarge}, SelectedModelTypePlan.Fallbacks())
	require.Equal(t, []SelectedModelType{SelectedModelTypeLarge}, SelectedModelTypeResearch.Fallbacks())
	require.Equal(t, []SelectedModelType{SelectedModelTypeLarge}, SelectedModelTypeSubagentWrite.Fallbacks())
	require.Equal(t, []SelectedModelType{SelectedModelTypeResearch, SelectedModelTypeSmall}, SelectedModelTypeWeb.Fallbacks())
}

func TestConfigResolveModelType(t *testing.T) {
	t.Parallel()

	large := SelectedModel{Provider: "p", Model: "large"}
	small := SelectedModel{Provider: "p", Model: "small"}

	t.Run("unset slots resolve to today's models", func(t *testing.T) {
		t.Parallel()
		cfg := &Config{Models: map[SelectedModelType]SelectedModel{
			SelectedModelTypeLarge: large,
			SelectedModelTypeSmall: small,
		}}
		for typ, want := range map[SelectedModelType]SelectedModelType{
			SelectedModelTypePlan:          SelectedModelTypeLarge,
			SelectedModelTypeResearch:      SelectedModelTypeLarge,
			SelectedModelTypeSubagentWrite: SelectedModelTypeLarge,
			SelectedModelTypeWeb:           SelectedModelTypeSmall,
		} {
			got, ok := cfg.ResolveModelType(typ)
			require.True(t, ok, typ)
			require.Equal(t, want, got, typ)
		}
		_, ok := cfg.ResolveModelType(SelectedModelTypeVision)
		require.False(t, ok, "vision has no fallback")
		_, _, ok = cfg.ResolvedModel(SelectedModelTypeVision)
		require.False(t, ok)
	})

	t.Run("set slots win and web prefers research", func(t *testing.T) {
		t.Parallel()
		research := SelectedModel{Provider: "p", Model: "research"}
		cfg := &Config{Models: map[SelectedModelType]SelectedModel{
			SelectedModelTypeLarge:    large,
			SelectedModelTypeSmall:    small,
			SelectedModelTypeResearch: research,
		}}
		sel, from, ok := cfg.ResolvedModel(SelectedModelTypeWeb)
		require.True(t, ok)
		require.Equal(t, SelectedModelTypeResearch, from)
		require.Equal(t, research, sel)

		sel, from, ok = cfg.ResolvedModel(SelectedModelTypeResearch)
		require.True(t, ok)
		require.Equal(t, SelectedModelTypeResearch, from)
		require.Equal(t, research, sel)
	})
}

func slotTestProviders() []catwalk.Provider {
	return []catwalk.Provider{{
		ID:                  "openai",
		APIKey:              "abc",
		DefaultLargeModelID: "large-model",
		DefaultSmallModelID: "small-model",
		Models: []catwalk.Model{
			{ID: "large-model", DefaultMaxTokens: 1000},
			{ID: "small-model", DefaultMaxTokens: 500},
			{ID: "plan-model", DefaultMaxTokens: 3000},
			{ID: "vision-model", DefaultMaxTokens: 700},
		},
	}}
}

func resolveSlotsForTest(t *testing.T, models map[SelectedModelType]SelectedModel) *Config {
	t.Helper()
	known := slotTestProviders()
	cfg := &Config{Models: models}
	cfg.setDefaults(t.TempDir(), "")
	e := env.NewFromMap(map[string]string{})
	require.NoError(t, cfg.configureProviders(context.Background(), testStore(cfg), e, NewShellVariableResolver(e), known))
	resolved, err := resolveSelectedModels(cfg, known)
	require.NoError(t, err)
	resolved.apply(cfg)
	return cfg
}

func TestResolveSelectedModelsOptionalSlots(t *testing.T) {
	t.Run("unset optional slots stay unset", func(t *testing.T) {
		cfg := resolveSlotsForTest(t, nil)
		require.Len(t, cfg.Models, 2)
		require.Equal(t, "large-model", cfg.Models[SelectedModelTypeLarge].Model)
		require.Equal(t, "small-model", cfg.Models[SelectedModelTypeSmall].Model)
		for _, typ := range AllSelectedModelTypes()[2:] {
			_, ok := cfg.Models[typ]
			require.False(t, ok, typ)
		}
	})

	t.Run("valid optional slots resolve and inherit the fallback provider", func(t *testing.T) {
		cfg := resolveSlotsForTest(t, map[SelectedModelType]SelectedModel{
			SelectedModelTypePlan:   {Model: "plan-model"},
			SelectedModelTypeVision: {Provider: "openai", Model: "vision-model", MaxTokens: 42},
		})
		plan := cfg.Models[SelectedModelTypePlan]
		require.Equal(t, "openai", plan.Provider)
		require.Equal(t, "plan-model", plan.Model)
		require.Equal(t, int64(3000), plan.MaxTokens)
		vision := cfg.Models[SelectedModelTypeVision]
		require.Equal(t, int64(42), vision.MaxTokens)
		// Required slots are unaffected.
		require.Equal(t, "large-model", cfg.Models[SelectedModelTypeLarge].Model)
		require.Equal(t, "small-model", cfg.Models[SelectedModelTypeSmall].Model)
	})

	t.Run("invalid optional slots are dropped without failing", func(t *testing.T) {
		cfg := resolveSlotsForTest(t, map[SelectedModelType]SelectedModel{
			SelectedModelTypeResearch: {Provider: "openai", Model: "missing"},
			SelectedModelTypeWeb:      {Provider: "ghost", Model: "large-model"},
			// Vision has no fallback provider to inherit.
			SelectedModelTypeVision: {Model: "vision-model"},
			"bogus":                 {Provider: "openai", Model: "large-model"},
		})
		require.Len(t, cfg.Models, 2)
		typ, ok := cfg.ResolveModelType(SelectedModelTypeWeb)
		require.True(t, ok)
		require.Equal(t, SelectedModelTypeSmall, typ)
	})
}

func TestUnsetPreferredModel(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "crush.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"models":{"large":{"provider":"openai","model":"large-model"},"plan":{"provider":"openai","model":"plan-model"}}}`), 0o600))

	cfg := &Config{Models: map[SelectedModelType]SelectedModel{
		SelectedModelTypeLarge: {Provider: "openai", Model: "large-model"},
	}}
	store := &ConfigStore{config: cfg, globalDataPath: path}

	require.NoError(t, store.UpdatePreferredModel(ScopeGlobal, SelectedModelTypePlan, SelectedModel{Provider: "openai", Model: "plan-model"}))
	require.Contains(t, store.Config().Models, SelectedModelTypePlan)
	require.Contains(t, store.overrides.Models, SelectedModelTypePlan)

	require.NoError(t, store.UnsetPreferredModel(ScopeGlobal, SelectedModelTypePlan))
	require.NotContains(t, store.Config().Models, SelectedModelTypePlan)
	require.NotContains(t, store.overrides.Models, SelectedModelTypePlan)
	require.Contains(t, store.Config().Models, SelectedModelTypeLarge)

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var onDisk struct {
		Models map[string]any `json:"models"`
	}
	require.NoError(t, json.Unmarshal(data, &onDisk))
	require.NotContains(t, onDisk.Models, "plan")
	require.Contains(t, onDisk.Models, "large")

	require.Error(t, store.UnsetPreferredModel(ScopeGlobal, SelectedModelTypeLarge))
	require.Error(t, store.UnsetPreferredModel(ScopeGlobal, SelectedModelTypeSmall))
}
