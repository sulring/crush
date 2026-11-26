package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func setupSecretsEnv(t *testing.T) (dataPath, secretsPath string) {
	t.Helper()
	cfgDir, dataDir := t.TempDir(), t.TempDir()
	t.Setenv("CRUSH_GLOBAL_CONFIG", cfgDir)
	t.Setenv("CRUSH_GLOBAL_DATA", dataDir)
	resetProviderState()
	t.Cleanup(resetProviderState)
	return filepath.Join(dataDir, "crush.json"), filepath.Join(dataDir, "secrets.json")
}

func TestIsSecretKey(t *testing.T) {
	t.Parallel()
	for key, want := range map[string]bool{
		"providers.openai.api_key":               true,
		"providers.openai.oauth":                 true,
		"providers.openai.oauth.access_token":    true,
		"providers.openai.base_url":              false,
		"providers.openai":                       false,
		`providers.my\.provider.api_key`:         true,
		"mcp.linear.oauth_token":                 true,
		"mcp.linear.url":                         false,
		"models.large":                           false,
		"options.tui.compact_mode":               false,
		"providers.openai.extra_headers.api_key": false,
	} {
		require.Equal(t, want, isSecretKey(key), key)
	}
	require.True(t, coversSecretKey("providers.openai"))
	require.True(t, coversSecretKey("mcp"))
	require.False(t, coversSecretKey("providers.openai.base_url"))
}

func TestMigrateSecretsMovesCredentials(t *testing.T) {
	dataPath, secretsPath := setupSecretsEnv(t)
	require.NoError(t, os.WriteFile(dataPath, []byte(`{
		"models": {"large": {"provider": "openrouter", "model": "m"}},
		"providers": {
			"openrouter": {"api_key": "sk-or-literal", "base_url": "https://x"},
			"copilot": {"api_key": "tok", "oauth": {"access_token": "tok", "refresh_token": "r"}}
		},
		"mcp": {"linear": {"oauth_token": {"access_token": "lin"}}}
	}`), 0o600))

	migrateSecrets(t.Context())

	data, err := os.ReadFile(dataPath)
	require.NoError(t, err)
	require.False(t, hasSecretFields(data), "data config must hold no credentials: %s", data)
	require.Equal(t, "https://x", gjson.GetBytes(data, "providers.openrouter.base_url").String())
	require.Equal(t, "m", gjson.GetBytes(data, "models.large.model").String())

	secrets, err := os.ReadFile(secretsPath)
	require.NoError(t, err)
	require.Equal(t, "sk-or-literal", gjson.GetBytes(secrets, "providers.openrouter.api_key").String())
	require.Equal(t, "r", gjson.GetBytes(secrets, "providers.copilot.oauth.refresh_token").String())
	require.Equal(t, "lin", gjson.GetBytes(secrets, "mcp.linear.oauth_token.access_token").String())
	require.False(t, gjson.GetBytes(secrets, "providers.openrouter.base_url").Exists())

	info, err := os.Stat(secretsPath)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	entries, err := ListSecrets()
	require.NoError(t, err)
	require.Len(t, entries, 4)
}

func TestMigrateSecretsKeepsNewerSecret(t *testing.T) {
	dataPath, secretsPath := setupSecretsEnv(t)
	require.NoError(t, os.WriteFile(dataPath, []byte(`{"providers":{"openai":{"api_key":"old"}}}`), 0o600))
	require.NoError(t, os.WriteFile(secretsPath, []byte(`{"providers":{"openai":{"api_key":"new"}}}`), 0o600))

	migrateSecrets(t.Context())

	secrets, err := os.ReadFile(secretsPath)
	require.NoError(t, err)
	require.Equal(t, "new", gjson.GetBytes(secrets, "providers.openai.api_key").String())
	data, err := os.ReadFile(dataPath)
	require.NoError(t, err)
	require.False(t, gjson.GetBytes(data, "providers.openai.api_key").Exists())
}

func TestStoreRoutesCredentialsToSecretsFile(t *testing.T) {
	dataPath, secretsPath := setupSecretsEnv(t)
	dir := t.TempDir()
	// A literal key left behind by an older Crush is moved on load.
	require.NoError(t, os.WriteFile(dataPath, []byte(`{"providers":{"anthropic":{"api_key":"legacy"}}}`), 0o600))

	store, err := Load(t.Context(), dir, dir, false)
	require.NoError(t, err)
	require.Equal(t, secretsPath, store.secretsPath)

	pc, ok := store.Config().Providers.Get("anthropic")
	require.True(t, ok)
	require.Equal(t, "legacy", pc.APIKey, "credentials in the secrets file are loaded")

	require.NoError(t, store.SetProviderAPIKey(ScopeGlobal, "openai", "sk-new"))
	require.NoError(t, store.SetConfigFields(ScopeGlobal, map[string]any{
		"providers.openai.base_url": "https://proxy",
		"providers.openai.api_key":  "sk-newer",
	}))

	data, err := os.ReadFile(dataPath)
	require.NoError(t, err)
	require.False(t, hasSecretFields(data), "data config must hold no credentials: %s", data)
	require.Equal(t, "https://proxy", gjson.GetBytes(data, "providers.openai.base_url").String())

	secrets, err := os.ReadFile(secretsPath)
	require.NoError(t, err)
	require.Equal(t, "sk-newer", gjson.GetBytes(secrets, "providers.openai.api_key").String())
	require.True(t, store.HasConfigField(ScopeGlobal, "providers.openai.api_key"))

	pc, ok = store.Config().Providers.Get("openai")
	require.True(t, ok)
	require.Equal(t, "sk-newer", pc.APIKey)

	// OAuth tokens are read back from the secrets file.
	tok := &oauth.Token{AccessToken: "a", RefreshToken: "r", ExpiresAt: 1}
	require.NoError(t, store.SetConfigField(ScopeGlobal, "providers.copilot.oauth", tok))
	disk, err := store.loadTokenFromDisk(ScopeGlobal, "copilot")
	require.NoError(t, err)
	require.NotNil(t, disk)
	require.Equal(t, "r", disk.RefreshToken)

	// Removing a provider removes its credentials too.
	require.NoError(t, store.RemoveConfigField(ScopeGlobal, "providers.openai"))
	secrets, err = os.ReadFile(secretsPath)
	require.NoError(t, err)
	require.False(t, gjson.GetBytes(secrets, "providers.openai").Exists())
}

func TestIsSecretsFile(t *testing.T) {
	_, secretsPath := setupSecretsEnv(t)
	require.True(t, IsSecretsFile(secretsPath))
	require.False(t, IsSecretsFile(filepath.Join(filepath.Dir(secretsPath), "crush.json")))
	require.False(t, IsSecretsFile(""))
}
