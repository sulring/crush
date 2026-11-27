package shellconfig

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOption_Bool(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `option debug true
option progress false`
	path := filepath.Join(dir, "crushrc")

	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(script))
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	opts := result["options"].(map[string]any)
	require.Equal(t, true, opts["debug"])
	require.Equal(t, false, opts["progress"])
}

func TestOption_BoolCaseInsensitive(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `option debug TRUE
option progress False
option metrics YES`
	path := filepath.Join(dir, "crushrc")

	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(script))
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	opts := result["options"].(map[string]any)
	require.Equal(t, true, opts["debug"])
	require.Equal(t, false, opts["progress"])
	require.Equal(t, false, opts["disable_metrics"])
}

func TestOption_String(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `option data-directory .crush
option notifications osc`
	path := filepath.Join(dir, "crushrc")

	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(script))
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	opts := result["options"].(map[string]any)
	require.Equal(t, ".crush", opts["data_directory"])
	require.Equal(t, "osc", opts["notifications"])
}

func TestOption_List(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `option context-path .cursorrules
option context-path CRUSH.md`
	path := filepath.Join(dir, "crushrc")

	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(script))
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	opts := result["options"].(map[string]any)
	paths := opts["context_paths"].([]any)
	require.Len(t, paths, 2)
	require.Equal(t, ".cursorrules", paths[0])
	require.Equal(t, "CRUSH.md", paths[1])
}

func TestOption_Reset(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `option skill-path ./a
option skill-path ./b
option reset skill-path`
	path := filepath.Join(dir, "crushrc")

	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(script))
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	opts := result["options"].(map[string]any)
	require.Empty(t, opts["skills_paths"].([]any))
}

func TestOption_ResetThenReadd(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `option skill-path ./inherited-a
option skill-path ./inherited-b
option reset skill-path
option skill-path ./mine`
	path := filepath.Join(dir, "crushrc")

	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(script))
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	opts := result["options"].(map[string]any)
	paths := opts["skills_paths"].([]any)
	require.Len(t, paths, 1)
	require.Equal(t, "./mine", paths[0])
}

func TestOption_ResetUnknownKey(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `option reset bogus-key`
	path := filepath.Join(dir, "crushrc")

	_, err := LoadShellConfig(t.Context(), path, []byte(script))
	require.Error(t, err)
	require.Contains(t, err.Error(), "unknown key")
}

func TestOption_ResetNonListKey(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `option reset debug`
	path := filepath.Join(dir, "crushrc")

	_, err := LoadShellConfig(t.Context(), path, []byte(script))
	require.Error(t, err)
	require.Contains(t, err.Error(), "not one")
}

func TestOption_UIUnknownKey(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "crushrc")
	_, err := LoadShellConfig(t.Context(), path, []byte(`option ui bogus true`))
	require.Error(t, err)
	require.Contains(t, err.Error(), "unknown key")
}

func TestOption_UIExitBanner(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "crushrc")
	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(`option ui exit-banner compact`))
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	ui := result["options"].(map[string]any)["tui"].(map[string]any)
	require.Equal(t, "compact", ui["exit_banner"])

	_, err = LoadShellConfig(t.Context(), path, []byte(`option ui exit-banner bogus`))
	require.Error(t, err)
	require.Contains(t, err.Error(), "expects default, compact, or none")
}

func TestOption_UINerdFonts(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "crushrc")
	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(`option ui nerd-fonts true`))
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	ui := result["options"].(map[string]any)["tui"].(map[string]any)
	require.Equal(t, true, ui["nerd_fonts"])

	_, err = LoadShellConfig(t.Context(), path, []byte(`option ui nerd-fonts auto`))
	require.Error(t, err)
	require.Contains(t, err.Error(), "nerd-fonts expects true/false")
}

func TestOption_Experimental(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "crushrc")
	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(`
option experimental client-server true
option experimental server-ready-timeout 30
option experimental server-idle-timeout 0
option experimental server-detach-grace 5
`))
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	exp := result["options"].(map[string]any)["experimental"].(map[string]any)
	require.Equal(t, true, exp["client_server"])
	require.EqualValues(t, 30, exp["server_ready_timeout"])
	require.EqualValues(t, 0, exp["server_idle_timeout"])
	require.EqualValues(t, 5, exp["server_detach_grace"])

	_, err = LoadShellConfig(t.Context(), path, []byte(`option experimental server-idle-timeout -1`))
	require.Error(t, err)
	_, err = LoadShellConfig(t.Context(), path, []byte(`option experimental bogus 1`))
	require.Error(t, err)
}

func TestOption_Memory(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "crushrc")
	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(`
option memory enabled true
option memory auto-extract false
option memory directory notes/memory
`))
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	mem := result["options"].(map[string]any)["memory"].(map[string]any)
	require.Equal(t, true, mem["enabled"])
	require.Equal(t, false, mem["auto_extract"])
	require.Equal(t, "notes/memory", mem["directory"])

	_, err = LoadShellConfig(t.Context(), path, []byte(`option memory auto-extract maybe`))
	require.Error(t, err)
	_, err = LoadShellConfig(t.Context(), path, []byte(`option memory bogus 1`))
	require.Error(t, err)
}

func TestOption_Index(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "crushrc")
	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(`
option index enabled true
option index max-files 9000
option index exclude 'gen/**'
option index exclude '**/*.min.js'
option index embedding-provider onprem
option index embedding-model qwen3-embedding-8b
option index embedding-dimensions 1024
`))
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	idx := result["options"].(map[string]any)["index"].(map[string]any)
	require.Equal(t, true, idx["enabled"])
	require.EqualValues(t, 9000, idx["max_files"])
	require.Equal(t, []any{"gen/**", "**/*.min.js"}, idx["exclude"])
	emb := idx["embedding"].(map[string]any)
	require.Equal(t, "onprem", emb["provider"])
	require.Equal(t, "qwen3-embedding-8b", emb["model"])
	require.EqualValues(t, 1024, emb["dimensions"])

	jsonBytes, err = LoadShellConfig(t.Context(), path, []byte(`
option index xref false
option index xref-disable express
option index xref-rule '{"kind":"command","role":"consumer","pattern":"@Cmd\\(\"(?P<key>[^\"]+)"}'
`))
	require.NoError(t, err)
	result = nil
	require.NoError(t, json.Unmarshal(jsonBytes, &result))
	x := result["options"].(map[string]any)["index"].(map[string]any)["xref"].(map[string]any)
	require.Equal(t, false, x["enabled"])
	require.Equal(t, []any{"express"}, x["disabled_extractors"])
	rule := x["rules"].([]any)[0].(map[string]any)
	require.Equal(t, "command", rule["kind"])
	require.Equal(t, `@Cmd\("(?P<key>[^"]+)`, rule["pattern"])

	jsonBytes, err = LoadShellConfig(t.Context(), path, []byte(`
option index docs wiki /srv/docs/confluence
option index docs ./handbook
`))
	require.NoError(t, err)
	result = nil
	require.NoError(t, json.Unmarshal(jsonBytes, &result))
	docsList := result["options"].(map[string]any)["index"].(map[string]any)["docs"].([]any)
	require.Equal(t, []any{
		map[string]any{"name": "wiki", "path": "/srv/docs/confluence"},
		map[string]any{"path": "./handbook"},
	}, docsList)
	_, err = LoadShellConfig(t.Context(), path, []byte(`option index docs a b c`))
	require.Error(t, err)

	_, err = LoadShellConfig(t.Context(), path, []byte(`option index xref-rule 'not json'`))
	require.Error(t, err)
	_, err = LoadShellConfig(t.Context(), path, []byte(`option index max-files lots`))
	require.Error(t, err)
	_, err = LoadShellConfig(t.Context(), path, []byte(`option index bogus 1`))
	require.Error(t, err)
}

func TestOption_BoolShorthand(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `option debug
option metrics`
	path := filepath.Join(dir, "crushrc")

	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(script))
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	opts := result["options"].(map[string]any)
	require.Equal(t, true, opts["debug"])
	require.Equal(t, false, opts["disable_metrics"])
}

func TestOption_InvertedBool(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `option metrics false`
	path := filepath.Join(dir, "crushrc")

	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(script))
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	opts := result["options"].(map[string]any)
	require.Equal(t, true, opts["disable_metrics"])
}

func TestOption_UnknownKey(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `option bogus-key value`
	path := filepath.Join(dir, "crushrc")

	_, err := LoadShellConfig(t.Context(), path, []byte(script))
	require.Error(t, err)
	require.Contains(t, err.Error(), "unknown key")
}

func TestOption_RequestTimeout(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `option request-timeout 300
option request-timeout 0`
	path := filepath.Join(dir, "crushrc")

	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(script))
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	opts := result["options"].(map[string]any)
	require.Equal(t, float64(0), opts["request_timeout"])
}

func TestOption_MaxBackgroundJobs(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `option max-background-jobs 200`
	path := filepath.Join(dir, "crushrc")

	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(script))
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	opts := result["options"].(map[string]any)
	require.Equal(t, float64(200), opts["max_background_jobs"])
}

func TestOption_RequestTimeoutInvalid(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `option request-timeout soon`
	path := filepath.Join(dir, "crushrc")

	_, err := LoadShellConfig(t.Context(), path, []byte(script))
	require.Error(t, err)
	require.Contains(t, err.Error(), "expects a number of seconds")
}

func TestOption_Prompt(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `option prompt coder /etc/crush/coder.md.tpl
option prompt summary /etc/crush/summary.md`
	path := filepath.Join(dir, "crushrc")

	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(script))
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	prompts := result["options"].(map[string]any)["prompts"].(map[string]any)
	require.Equal(t, "/etc/crush/coder.md.tpl", prompts["coder"])
	require.Equal(t, "/etc/crush/summary.md", prompts["summary"])
}

// The config is a shell script, so bash expands ~ before the builtin runs.
func TestOption_PromptExpandsTilde(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `HOME=/home/someone
option prompt coder ~/coder.md.tpl`
	path := filepath.Join(dir, "crushrc")

	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(script))
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	prompts := result["options"].(map[string]any)["prompts"].(map[string]any)
	require.Equal(t, "/home/someone/coder.md.tpl", prompts["coder"])
}

func TestOption_PromptMissingPath(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `option prompt coder`
	path := filepath.Join(dir, "crushrc")

	_, err := LoadShellConfig(t.Context(), path, []byte(script))
	require.Error(t, err)
	require.Contains(t, err.Error(), "usage: option prompt")
}
