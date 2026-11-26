package config

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/charmbracelet/crush/internal/lock"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/charmbracelet/crush/internal/redact"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// secretsFileName is the name of the credentials file next to the global
// data config.
const secretsFileName = "secrets.json"

// scopeSecrets targets the credentials file. It is internal: callers write
// with [ScopeGlobal] and the store routes credential fields here (see
// [ConfigStore.splitSecretFields]).
const scopeSecrets Scope = -1

// GlobalSecrets returns the path of the credentials file
// (~/.local/share/crush/secrets.json). It holds provider API keys and
// OAuth tokens so that the config files, which the agent reads and edits
// when it configures Crush, carry no credentials. It is shaped like a
// crush.json and is merged right after the global data config.
func GlobalSecrets() string {
	return filepath.Join(filepath.Dir(GlobalConfigData()), secretsFileName)
}

// IsSecretsFile reports whether path is the credentials file.
func IsSecretsFile(path string) bool {
	if path == "" {
		return false
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	want, err := filepath.Abs(GlobalSecrets())
	if err != nil {
		return false
	}
	if abs == want {
		return true
	}
	// Resolve symlinks too, so a link to the file is caught.
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		if realWant, err := filepath.EvalSymlinks(want); err == nil {
			return real == realWant
		}
	}
	return false
}

// secretFields maps a top-level config section to the fields of its
// entries that are stored in the credentials file.
var secretFields = map[string][]string{
	"providers": {"api_key", "oauth"},
	"mcp":       {"oauth_token"},
}

// splitKey splits a gjson/sjson path on unescaped dots.
func splitKey(key string) []string {
	var parts []string
	var cur strings.Builder
	for i := 0; i < len(key); i++ {
		switch {
		case key[i] == '\\' && i+1 < len(key):
			i++
			cur.WriteByte(key[i])
		case key[i] == '.':
			parts = append(parts, cur.String())
			cur.Reset()
		default:
			cur.WriteByte(key[i])
		}
	}
	return append(parts, cur.String())
}

// isSecretKey reports whether a JSON path addresses a credential field,
// such as providers.<id>.api_key, providers.<id>.oauth[.…] or
// mcp.<name>.oauth_token.
func isSecretKey(key string) bool {
	parts := splitKey(key)
	return len(parts) >= 3 && slices.Contains(secretFields[parts[0]], parts[2])
}

// coversSecretKey reports whether deleting key also deletes credential
// fields, e.g. "providers" or "mcp.<name>".
func coversSecretKey(key string) bool {
	parts := splitKey(key)
	_, ok := secretFields[parts[0]]
	return ok && len(parts) <= 2
}

// splitSecretFields separates credential fields from the rest when
// writing to the global scope. Credentials go to the credentials file and
// are deleted from the data config at the same time, so a key written by
// an older Crush does not linger there. Other scopes are returned as is.
func (s *ConfigStore) splitSecretFields(scope Scope, kv map[string]any) (plain, secret map[string]any) {
	if scope != ScopeGlobal || s.secretsPath == "" {
		return kv, nil
	}
	plain = make(map[string]any, len(kv))
	for k, v := range kv {
		if !isSecretKey(k) {
			plain[k] = v
			continue
		}
		if secret == nil {
			secret = make(map[string]any)
		}
		secret[k] = v
		if _, ok := plain[k]; !ok {
			plain[k] = deleteConfigField{}
		}
	}
	return plain, secret
}

// fieldScope returns the scope that holds key.
func (s *ConfigStore) fieldScope(scope Scope, key string) Scope {
	if scope == ScopeGlobal && s.secretsPath != "" && isSecretKey(key) {
		return scopeSecrets
	}
	return scope
}

// SecretEntry names one credential in the credentials file. It never
// carries the value.
type SecretEntry struct {
	Section string // "providers" or "mcp"
	Name    string // provider ID or MCP server name
	Field   string // "api_key", "oauth" or "oauth_token"
}

// Key returns the entry's config path.
func (e SecretEntry) Key() string {
	return e.Section + "." + gjson.Escape(e.Name) + "." + e.Field
}

// ListSecrets lists the credentials stored in the credentials file,
// without their values.
func ListSecrets() ([]SecretEntry, error) {
	data, err := readFile(GlobalSecrets())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	return secretEntries(data), nil
}

// secretEntries lists the credential fields present in a config document.
func secretEntries(data []byte) []SecretEntry {
	var out []SecretEntry
	for _, section := range []string{"providers", "mcp"} {
		gjson.GetBytes(data, section).ForEach(func(k, v gjson.Result) bool {
			for _, f := range secretFields[section] {
				if v.Get(f).Exists() {
					out = append(out, SecretEntry{Section: section, Name: k.String(), Field: f})
				}
			}
			return true
		})
	}
	slices.SortFunc(out, func(a, b SecretEntry) int { return strings.Compare(a.Key(), b.Key()) })
	return out
}

// RemoveSecrets deletes credentials from the credentials file under its
// lock. It is for callers without a [ConfigStore], such as the CLI.
func RemoveSecrets(ctx context.Context, keys ...string) error {
	return updateSecretsFile(ctx, func(doc string) (string, error) {
		var err error
		for _, k := range keys {
			if doc, err = sjson.Delete(doc, k); err != nil {
				return "", err
			}
		}
		return doc, nil
	})
}

// SetSecret stores a credential in the credentials file under its lock.
func SetSecret(ctx context.Context, key string, value any) error {
	if !isSecretKey(key) {
		return fmt.Errorf("%s is not a credential field", key)
	}
	return updateSecretsFile(ctx, func(doc string) (string, error) {
		return sjson.Set(doc, key, value)
	})
}

func updateSecretsFile(ctx context.Context, fn func(string) (string, error)) error {
	path := GlobalSecrets()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, configLockDeadline)
	defer cancel()
	release, err := lock.File(ctx, path+".lock")
	if err != nil {
		return fmt.Errorf("lock %s: %w", path, err)
	}
	defer release()
	data, err := readFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			return err
		}
		data = []byte("{}")
	}
	doc, err := fn(string(data))
	if err != nil {
		return err
	}
	return atomicWriteFile(path, []byte(doc), 0o600)
}

// migrateSecrets moves provider credentials out of the global data config
// into the credentials file. Crush owns the data config, so moving is
// safe; for the user's own config files it only warns about literal keys
// (see warnLiteralKeys).
func migrateSecrets(ctx context.Context) {
	dataPath := GlobalConfigData()
	data, err := readFile(dataPath)
	if err != nil || !hasSecretFields(data) {
		return
	}
	if err := moveSecrets(ctx, dataPath, GlobalSecrets()); err != nil {
		slog.Warn("Failed to move credentials to the secrets file", "error", err)
		return
	}
	slog.Info("Moved provider credentials to the secrets file", "path", GlobalSecrets())
}

func hasSecretFields(data []byte) bool {
	return len(secretEntries(data)) > 0
}

// moveSecrets moves the credential fields from src to dst under both
// files' locks. Values already in dst win, since dst is newer.
func moveSecrets(ctx context.Context, src, dst string) error {
	ctx, cancel := context.WithTimeout(ctx, configLockDeadline)
	defer cancel()
	releaseSrc, err := lock.File(ctx, src+".lock")
	if err != nil {
		return fmt.Errorf("lock %s: %w", src, err)
	}
	defer releaseSrc()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	releaseDst, err := lock.File(ctx, dst+".lock")
	if err != nil {
		return fmt.Errorf("lock %s: %w", dst, err)
	}
	defer releaseDst()

	srcData, err := readFile(src)
	if err != nil {
		return err
	}
	dstData, err := readFile(dst)
	if err != nil {
		if !os.IsNotExist(err) {
			return err
		}
		dstData = []byte("{}")
	}

	srcJSON, dstJSON := string(srcData), string(dstData)
	for _, e := range secretEntries(srcData) {
		key := e.Key()
		if !gjson.Get(dstJSON, key).Exists() {
			if dstJSON, err = sjson.SetRaw(dstJSON, key, gjson.Get(srcJSON, key).Raw); err != nil {
				return err
			}
		}
		if srcJSON, err = sjson.Delete(srcJSON, key); err != nil {
			return err
		}
	}
	// Write the credentials first: a crash in between leaves them in both
	// files rather than in neither.
	if err := atomicWriteFile(dst, []byte(dstJSON), 0o600); err != nil {
		return err
	}
	return atomicWriteFile(src, []byte(srcJSON), 0o600)
}

// warnLiteralKeys warns once per load about API keys written literally in
// config files Crush does not own. Those files are what the agent reads
// when it configures Crush, so a literal key there can end up in a
// transcript.
func warnLiteralKeys(paths []string) {
	for _, path := range paths {
		if isShellConfig(path) || IsSecretsFile(path) {
			continue
		}
		data, err := readFile(path)
		if err != nil {
			continue
		}
		gjson.GetBytes(data, "providers").ForEach(func(id, v gjson.Result) bool {
			key := v.Get("api_key")
			if key.Exists() && key.String() != "" && !strings.HasPrefix(key.String(), "$") {
				slog.Warn("Config file has a literal API key; move it with `crush secrets set` or reference an env var",
					"path", path, "provider", id.String())
			}
			return true
		})
	}
}

// registerSecret records a resolved credential for output redaction.
func registerSecret(label, value string) {
	redact.Register(label, value)
}

// registerToken records both halves of an OAuth token.
func registerToken(label string, tok *oauth.Token) {
	if tok == nil {
		return
	}
	redact.Register(label+" access token", tok.AccessToken)
	redact.Register(label+" refresh token", tok.RefreshToken)
}

// registerHeader records a resolved header value when the header carries a
// credential (Authorization, X-API-Key, …). For "Bearer <token>" style
// values the token is recorded on its own too, since output may show it
// without the scheme.
func registerHeader(label, name, value string) {
	n := strings.ToLower(name)
	if !strings.Contains(n, "auth") && !strings.Contains(n, "key") &&
		!strings.Contains(n, "token") && !strings.Contains(n, "secret") {
		return
	}
	redact.Register(label, value)
	if _, tok, ok := strings.Cut(value, " "); ok {
		redact.Register(label, tok)
	}
}

// registerEnvSecret records a resolved environment value whose name looks
// like a credential.
func registerEnvSecret(label, name, value string) {
	if redact.LooksSecret(name) {
		redact.Register(label, value)
	}
}

// envRefPattern matches $NAME and ${NAME…} references.
var envRefPattern = regexp.MustCompile(`\$\{?([A-Za-z_][A-Za-z0-9_]*)`)

// CredentialEnvNames returns the environment variables that provider API
// keys and MCP headers/env refer to, such as OPENROUTER_API_KEY for an
// api_key of "$OPENROUTER_API_KEY". Commands the agent runs do not get
// them.
func (c *Config) CredentialEnvNames() []string {
	var names []string
	add := func(tmpl string) {
		for _, m := range envRefPattern.FindAllStringSubmatch(tmpl, -1) {
			names = append(names, m[1])
		}
	}
	for _, p := range c.Providers.Seq2() {
		add(p.APIKeyTemplate)
		add(p.APIKey)
	}
	for _, m := range c.MCP {
		for k, v := range m.Headers {
			n := strings.ToLower(k)
			if strings.Contains(n, "auth") || strings.Contains(n, "key") || strings.Contains(n, "token") || strings.Contains(n, "secret") {
				add(v)
			}
		}
		for k, v := range m.Env {
			if redact.LooksSecret(k) {
				add(v)
			}
		}
		add(m.OAuthClientSecret)
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// ensureSecretsFile creates an empty credentials file if there is none.
func ensureSecretsFile() {
	path := GlobalSecrets()
	if _, err := os.Lstat(path); err == nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, _ = f.WriteString("{}\n")
	_ = f.Close()
}
