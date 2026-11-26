package cmd

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/qjebbs/go-jsons"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// mcpScope mirrors Claude Code's MCP configuration scopes.
type mcpScope string

const (
	// mcpScopeLocal is private to the user in the current project. It is
	// stored in the workspace config (.crush/crush.json), which is ignored by
	// git.
	mcpScopeLocal mcpScope = "local"
	// mcpScopeProject is shared with everyone working on the project. It is
	// stored in crush.json (or .crush.json) in the project directory and is
	// meant to be committed.
	mcpScopeProject mcpScope = "project"
	// mcpScopeUser is available in all projects. It is stored in the global
	// data config (~/.local/share/crush/crush.json), the file Crush itself
	// writes user-level settings to.
	mcpScopeUser mcpScope = "user"
)

// mcpScopes lists scopes from highest to lowest precedence.
var mcpScopes = []mcpScope{mcpScopeLocal, mcpScopeProject, mcpScopeUser}

func parseMCPScope(s string) (mcpScope, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "local", "":
		return mcpScopeLocal, nil
	case "project":
		return mcpScopeProject, nil
	case "user", "global":
		return mcpScopeUser, nil
	}
	return "", fmt.Errorf("invalid scope %q: must be one of local, project, or user", s)
}

func (s mcpScope) description() string {
	switch s {
	case mcpScopeLocal:
		return "Local config (private to you in this project)"
	case mcpScopeProject:
		return "Project config (shared with everyone in the project)"
	case mcpScopeUser:
		return "User config (available in all your projects)"
	}
	return string(s)
}

// newFilePerm returns the permissions used when creating a config file for
// the scope. Project files are meant to be committed and shared; the others
// may contain secrets.
func (s mcpScope) newFilePerm() fs.FileMode {
	if s == mcpScopeProject {
		return 0o644
	}
	return 0o600
}

// mcpSource is a config file that may contain MCP servers.
type mcpSource struct {
	scope mcpScope
	path  string
	// data is the file's JSON (or the JSON a crushrc evaluates to).
	data []byte
	// readOnly is set for files the mcp commands cannot edit, such as
	// crushrc scripts and the system-wide config.
	readOnly bool
}

// mcpLocator resolves the config files used by the mcp subcommands without
// loading the full configuration (which would hit the network to fetch
// providers).
type mcpLocator struct {
	workingDir string
	// targets maps each scope to the file new servers are written to.
	targets map[mcpScope]string
	// read returns all config sources, from lowest to highest precedence.
	read func(ctx context.Context) ([]mcpSource, error)
}

// newMCPLocator returns a locator over the config files Crush loads for
// workingDir.
func newMCPLocator(ctx context.Context, workingDir, dataDir string) (mcpLocator, error) {
	editable := map[string]bool{
		filepath.Clean(config.GlobalConfig()):     true,
		filepath.Clean(config.GlobalConfigData()): true,
	}
	read := func(ctx context.Context) ([]mcpSource, error) {
		srcs, err := config.ConfigSources(ctx, workingDir, dataDir)
		if err != nil {
			return nil, err
		}
		out := make([]mcpSource, 0, len(srcs))
		for _, s := range srcs {
			src := mcpSource{path: s.Path, data: s.JSON, scope: mcpScopeProject, readOnly: s.Shell}
			switch {
			case s.Workspace:
				src.scope = mcpScopeLocal
			case s.Global:
				src.scope = mcpScopeUser
				src.readOnly = src.readOnly || !editable[filepath.Clean(s.Path)]
			}
			out = append(out, src)
		}
		return out, nil
	}
	srcs, err := read(ctx)
	if err != nil {
		return mcpLocator{}, err
	}
	return mcpLocator{
		workingDir: workingDir,
		targets: map[mcpScope]string{
			mcpScopeUser:    config.GlobalConfigData(),
			mcpScopeProject: mcpProjectPath(workingDir),
			mcpScopeLocal:   srcs[len(srcs)-1].path,
		},
		read: read,
	}, nil
}

// mcpProjectPath returns the project config file in workingDir that
// project-scoped servers are written to.
func mcpProjectPath(workingDir string) string {
	primary := filepath.Join(workingDir, "crush.json")
	if fileExists(primary) {
		return primary
	}
	if hidden := filepath.Join(workingDir, ".crush.json"); fileExists(hidden) {
		return hidden
	}
	return primary
}

// targetPath returns the file new servers are written to for the scope.
func (l mcpLocator) targetPath(scope mcpScope) string {
	return l.targets[scope]
}

// mcpEntry is an MCP server as defined across one or more config files.
type mcpEntry struct {
	name string
	// cfg is the effective (merged) configuration.
	cfg config.MCPConfig
	// defined lists the sources defining this server, lowest precedence
	// first. Sources that only overlay settings (such as the OAuth token or
	// the disabled flag Crush writes to the global data config) are not
	// included.
	defined []mcpSource
}

// scopes returns the distinct scopes in which the server is defined.
func (e mcpEntry) scopes() []mcpScope {
	var out []mcpScope
	for _, s := range e.defined {
		if !slices.Contains(out, s.scope) {
			out = append(out, s.scope)
		}
	}
	return out
}

// effectiveScope returns the highest precedence scope defining the server.
func (e mcpEntry) effectiveScope() mcpScope {
	return e.defined[len(e.defined)-1].scope
}

// isMCPDefinition reports whether a raw server object defines a server, as
// opposed to only overlaying settings on one defined elsewhere.
func isMCPDefinition(raw json.RawMessage) bool {
	r := gjson.ParseBytes(raw)
	return r.Get("type").Exists() || r.Get("command").Exists() || r.Get("url").Exists()
}

// loadMCPEntries reads all MCP servers from the given sources and merges
// them the same way Crush does at runtime (later files override earlier
// ones).
func loadMCPEntries(sources []mcpSource) (map[string]*mcpEntry, error) {
	raw := map[string][][]byte{}
	defined := map[string][]mcpSource{}
	for _, src := range sources {
		servers, err := readMCPServers(src.path, src.data)
		if err != nil {
			return nil, err
		}
		for name, data := range servers {
			raw[name] = append(raw[name], data)
			if isMCPDefinition(data) {
				defined[name] = append(defined[name], src)
			}
		}
	}
	entries := map[string]*mcpEntry{}
	for name, srcs := range defined {
		data, err := jsons.Merge(raw[name])
		if err != nil {
			return nil, fmt.Errorf("failed to merge configuration for MCP server %q: %w", name, err)
		}
		e := &mcpEntry{name: name, defined: srcs}
		if err := json.Unmarshal(data, &e.cfg); err != nil {
			return nil, fmt.Errorf("invalid configuration for MCP server %q: %w", name, err)
		}
		entries[name] = e
	}
	return entries, nil
}

// readMCPServers returns the raw MCP server objects in a config file's JSON.
func readMCPServers(path string, data []byte) (map[string]json.RawMessage, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nil
	}
	if !gjson.ValidBytes(data) {
		return nil, fmt.Errorf("invalid JSON in %s", path)
	}
	out := map[string]json.RawMessage{}
	gjson.GetBytes(data, "mcp").ForEach(func(key, value gjson.Result) bool {
		if value.IsObject() {
			out[key.String()] = json.RawMessage(value.Raw)
		}
		return true
	})
	return out, nil
}

// mcpKeyPath returns the escaped gjson/sjson path for an MCP server, so that
// names containing dots or other special characters are handled safely.
func mcpKeyPath(name string) string {
	return "mcp." + gjson.Escape(name)
}

// setMCPServer writes (or replaces) an MCP server in the config file at path.
// An OAuth token Crush stored for the server is preserved. perm is used when
// the file has to be created.
func setMCPServer(ctx context.Context, path, name string, cfg config.MCPConfig, perm fs.FileMode) error {
	value, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return updateMCPConfigFile(ctx, path, perm, func(data []byte) ([]byte, error) {
		key := mcpKeyPath(name)
		token := gjson.GetBytes(data, key+".oauth_token")
		updated, err := sjson.SetRawBytes(data, key, value)
		if err != nil {
			return nil, fmt.Errorf("failed to set MCP server %q: %w", name, err)
		}
		if token.Exists() && cfg.OAuthToken == nil {
			updated, err = sjson.SetRawBytes(updated, key+".oauth_token", []byte(token.Raw))
			if err != nil {
				return nil, err
			}
		}
		return updated, nil
	})
}

// removeMCPServer deletes an MCP server from the config file at path.
func removeMCPServer(ctx context.Context, path, name string) error {
	// Crush keeps the OAuth token of a user-scoped server in the secrets
	// file; drop it with the server so it does not outlive it.
	if filepath.Clean(path) == filepath.Clean(config.GlobalConfigData()) {
		if err := config.RemoveSecrets(ctx, mcpKeyPath(name)+".oauth_token"); err != nil {
			return err
		}
	}
	return updateMCPConfigFile(ctx, path, 0o600, func(data []byte) ([]byte, error) {
		updated, err := sjson.DeleteBytes(data, mcpKeyPath(name))
		if err != nil {
			return nil, fmt.Errorf("failed to remove MCP server %q: %w", name, err)
		}
		return updated, nil
	})
}

// updateMCPConfigFile safely rewrites a JSON config file, pretty-printing
// the result.
func updateMCPConfigFile(ctx context.Context, path string, perm fs.FileMode, fn func([]byte) ([]byte, error)) error {
	return config.UpdateConfigFile(ctx, path, perm, func(data []byte) ([]byte, error) {
		if len(bytes.TrimSpace(data)) == 0 {
			data = []byte("{}")
		}
		if !gjson.ValidBytes(data) {
			return nil, fmt.Errorf("refusing to modify %s: it does not contain valid JSON", path)
		}
		updated, err := fn(data)
		if err != nil {
			return nil, err
		}
		var buf bytes.Buffer
		if err := json.Indent(&buf, updated, "", "  "); err != nil {
			return updated, nil
		}
		buf.WriteByte('\n')
		return buf.Bytes(), nil
	})
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// normalizeMCPTransport maps Claude Code transport names to Crush's.
func normalizeMCPTransport(t string) (config.MCPType, error) {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "", "stdio":
		return config.MCPStdio, nil
	case "sse":
		return config.MCPSSE, nil
	case "http", "streamable-http", "streamable_http", "streamablehttp":
		return config.MCPHttp, nil
	}
	return "", fmt.Errorf("invalid transport %q: must be one of stdio, sse, or http", t)
}

var envKeyRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

func looksLikeEnv(s string) bool {
	return envKeyRe.MatchString(s)
}

func looksLikeHeader(s string) bool {
	k, _, ok := strings.Cut(s, ":")
	return ok && k != "" && !strings.ContainsAny(k, " \t/") && !strings.Contains(s, "://")
}

func parseMCPEnv(values []string) (map[string]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	env := make(map[string]string, len(values))
	for _, v := range values {
		key, value, ok := strings.Cut(v, "=")
		if !ok || strings.TrimSpace(key) == "" {
			return nil, fmt.Errorf("invalid environment variable %q: expected KEY=value", v)
		}
		env[strings.TrimSpace(key)] = value
	}
	return env, nil
}

func parseMCPHeaders(values []string) (map[string]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	headers := make(map[string]string, len(values))
	for _, v := range values {
		key, value, ok := strings.Cut(v, ":")
		key = strings.TrimSpace(key)
		if !ok || key == "" || strings.ContainsAny(key, " \t") {
			return nil, fmt.Errorf("invalid header %q: expected \"Header-Name: value\"", v)
		}
		headers[key] = strings.TrimSpace(value)
	}
	return headers, nil
}

func validateMCPName(name string) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("server name cannot be empty")
	}
	if strings.ContainsFunc(name, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return fmt.Errorf("invalid server name %q: must not contain whitespace or control characters", name)
	}
	return nil
}

func isURL(s string) bool {
	return strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://")
}

// validateMCPConfig checks that the config is usable for its transport.
func validateMCPConfig(name string, cfg config.MCPConfig) error {
	switch cfg.Type {
	case config.MCPStdio:
		if strings.TrimSpace(cfg.Command) == "" {
			return fmt.Errorf("server %q: stdio servers require a command", name)
		}
		if len(cfg.Headers) > 0 {
			return fmt.Errorf("server %q: headers are only supported by http and sse servers", name)
		}
	case config.MCPHttp, config.MCPSSE:
		if strings.TrimSpace(cfg.URL) == "" {
			return fmt.Errorf("server %q: %s servers require a url", name, cfg.Type)
		}
		u, err := url.Parse(cfg.URL)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return fmt.Errorf("server %q: invalid url %q: must be an http(s) URL", name, cfg.URL)
		}
		if cfg.Command != "" || len(cfg.Args) > 0 {
			return fmt.Errorf("server %q: %s servers do not take a command or arguments", name, cfg.Type)
		}
	default:
		return fmt.Errorf("server %q: unsupported type %q", name, cfg.Type)
	}
	hasOAuthSettings := cfg.OAuthClientID != "" || cfg.OAuthClientSecret != "" || cfg.OAuthCallbackPort != 0
	if (cfg.OAuth || hasOAuthSettings) && cfg.Type != config.MCPHttp {
		return fmt.Errorf("server %q: OAuth is only supported for http servers", name)
	}
	if hasOAuthSettings && !cfg.OAuth {
		return fmt.Errorf("server %q: OAuth client settings require OAuth to be enabled", name)
	}
	if cfg.OAuthCallbackPort < 0 || cfg.OAuthCallbackPort > 65535 {
		return fmt.Errorf("server %q: invalid OAuth callback port %d", name, cfg.OAuthCallbackPort)
	}
	return nil
}

// mcpAddInput holds the parsed flags and arguments of `crush mcp add`.
type mcpAddInput struct {
	transport string
	// transportSet reports whether --transport was given explicitly.
	transportSet bool
	env          []string
	headers      []string
	args         []string
	// argsLenAtDash is the number of positional args before "--", or -1.
	argsLenAtDash int

	// OAuth settings. Setting any client setting implies oauth.
	oauth        bool
	clientID     string
	clientSecret string
	callbackPort int
}

// buildMCPFromAddArgs turns `crush mcp add` flags and arguments into a server
// name and config, following `claude mcp add` semantics.
func buildMCPFromAddArgs(in mcpAddInput) (string, config.MCPConfig, error) {
	args := slices.Clone(in.args)
	beforeDash := len(args)
	if in.argsLenAtDash >= 0 {
		beforeDash = in.argsLenAtDash
	}

	// Claude Code's -e and -H flags are variadic, so READMEs sometimes
	// contain `-e A=1 B=2 name -- cmd`. Treat such leading arguments as
	// additional values for the flag that was used.
	env := slices.Clone(in.env)
	headers := slices.Clone(in.headers)
	for beforeDash > 1 && len(args) > 1 {
		switch {
		case len(in.env) > 0 && looksLikeEnv(args[0]):
			env = append(env, args[0])
		case len(in.headers) > 0 && looksLikeHeader(args[0]):
			headers = append(headers, args[0])
		default:
			beforeDash = 0
			continue
		}
		args = args[1:]
		beforeDash--
	}

	if len(args) < 2 {
		return "", config.MCPConfig{}, errors.New("missing arguments: usage is crush mcp add [flags] <name> <commandOrUrl> [args...]")
	}
	name, target, rest := args[0], args[1], args[2:]
	if err := validateMCPName(name); err != nil {
		return "", config.MCPConfig{}, err
	}

	typ, err := normalizeMCPTransport(in.transport)
	if err != nil {
		return "", config.MCPConfig{}, err
	}
	envMap, err := parseMCPEnv(env)
	if err != nil {
		return "", config.MCPConfig{}, err
	}
	headerMap, err := parseMCPHeaders(headers)
	if err != nil {
		return "", config.MCPConfig{}, err
	}

	cfg := config.MCPConfig{Type: typ}
	switch typ {
	case config.MCPStdio:
		if !in.transportSet && isURL(target) && len(rest) == 0 {
			return "", config.MCPConfig{}, fmt.Errorf("argument %q looks like a URL: use --transport http (or sse) to add a remote MCP server", target)
		}
		if len(headerMap) > 0 {
			return "", config.MCPConfig{}, errors.New("--header is only supported with --transport http or sse")
		}
		cfg.Command = target
		cfg.Args = rest
		cfg.Env = envMap
	default:
		if len(rest) > 0 {
			return "", config.MCPConfig{}, fmt.Errorf("unexpected arguments after URL for %s server: %s", typ, strings.Join(rest, " "))
		}
		if len(envMap) > 0 {
			return "", config.MCPConfig{}, fmt.Errorf("--env is only supported with --transport stdio; use --header for %s servers", typ)
		}
		cfg.URL = target
		cfg.Headers = headerMap
	}
	cfg.OAuthClientID = in.clientID
	cfg.OAuthClientSecret = in.clientSecret
	cfg.OAuthCallbackPort = in.callbackPort
	cfg.OAuth = in.oauth || in.clientID != "" || in.clientSecret != "" || in.callbackPort != 0
	if err := validateMCPConfig(name, cfg); err != nil {
		return "", config.MCPConfig{}, err
	}
	return name, cfg, nil
}

// claudeMCPServer is the server definition format used by Claude Code
// (`claude mcp add-json`, .mcp.json, ~/.claude.json) and Claude Desktop. A
// few Crush-only fields are accepted as well.
type claudeMCPServer struct {
	Type    string            `json:"type"`
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`

	// OAuth is either Claude Code's {"clientId", "callbackPort"} object or
	// Crush's boolean.
	OAuth json.RawMessage `json:"oauth"`

	// Crush-only fields.
	Disabled          bool     `json:"disabled"`
	DisabledTools     []string `json:"disabled_tools"`
	EnabledTools      []string `json:"enabled_tools"`
	Timeout           int      `json:"timeout"`
	Sessionless       *bool    `json:"sessionless"`
	OAuthClientID     string   `json:"oauth_client_id"`
	OAuthClientSecret string   `json:"oauth_client_secret"`
	OAuthCallbackPort int      `json:"oauth_callback_port"`
}

// claudeOAuth is Claude Code's OAuth settings object.
type claudeOAuth struct {
	ClientID     string `json:"clientId"`
	CallbackPort int    `json:"callbackPort"`
}

func (s claudeMCPServer) toCrush(name string) (config.MCPConfig, error) {
	typ := s.Type
	if typ == "" && s.Command == "" && s.URL != "" {
		typ = "http"
	}
	t, err := normalizeMCPTransport(typ)
	if err != nil {
		return config.MCPConfig{}, fmt.Errorf("server %q: %w", name, err)
	}
	cfg := config.MCPConfig{
		Type:              t,
		Command:           s.Command,
		Args:              s.Args,
		Env:               s.Env,
		URL:               s.URL,
		Headers:           s.Headers,
		Disabled:          s.Disabled,
		DisabledTools:     s.DisabledTools,
		EnabledTools:      s.EnabledTools,
		Timeout:           s.Timeout,
		Sessionless:       s.Sessionless,
		OAuthClientID:     s.OAuthClientID,
		OAuthClientSecret: s.OAuthClientSecret,
		OAuthCallbackPort: s.OAuthCallbackPort,
	}
	if oauth := bytes.TrimSpace(s.OAuth); len(oauth) > 0 && string(oauth) != "null" {
		switch oauth[0] {
		case 't', 'f':
			if err := json.Unmarshal(oauth, &cfg.OAuth); err != nil {
				return config.MCPConfig{}, fmt.Errorf("server %q: invalid oauth: %w", name, err)
			}
		default:
			var o claudeOAuth
			if err := json.Unmarshal(oauth, &o); err != nil {
				return config.MCPConfig{}, fmt.Errorf("server %q: invalid oauth: %w", name, err)
			}
			cfg.OAuth = true
			cfg.OAuthClientID = cmp.Or(cfg.OAuthClientID, o.ClientID)
			cfg.OAuthCallbackPort = cmp.Or(cfg.OAuthCallbackPort, o.CallbackPort)
		}
	}
	if t != config.MCPStdio {
		// Env has no meaning for remote servers in Crush.
		cfg.Env = nil
	}
	if err := validateMCPConfig(name, cfg); err != nil {
		return config.MCPConfig{}, err
	}
	return cfg, nil
}

// parseMCPJSON parses a single server definition as accepted by
// `claude mcp add-json`.
func parseMCPJSON(name, data string) (config.MCPConfig, error) {
	var s claudeMCPServer
	dec := json.NewDecoder(strings.NewReader(data))
	if err := dec.Decode(&s); err != nil {
		return config.MCPConfig{}, fmt.Errorf("invalid JSON: %w", err)
	}
	return s.toCrush(name)
}

// mcpImportCandidate is a server found in an external config.
type mcpImportCandidate struct {
	name string
	// scope is the Crush scope equivalent to where the server was found.
	scope  mcpScope
	origin string
	cfg    config.MCPConfig
	err    error
}

// parseMCPServersObject parses an object mapping server names to Claude
// style definitions.
func parseMCPServersObject(obj gjson.Result, scope mcpScope, origin string) []mcpImportCandidate {
	var out []mcpImportCandidate
	obj.ForEach(func(key, value gjson.Result) bool {
		c := mcpImportCandidate{name: key.String(), scope: scope, origin: origin}
		var s claudeMCPServer
		if err := json.Unmarshal([]byte(value.Raw), &s); err != nil {
			c.err = fmt.Errorf("server %q: %w", c.name, err)
		} else {
			c.cfg, c.err = s.toCrush(c.name)
		}
		out = append(out, c)
		return true
	})
	slices.SortStableFunc(out, func(a, b mcpImportCandidate) int { return strings.Compare(a.name, b.name) })
	return out
}

// parseMCPServersFile parses a JSON file containing a top-level "mcpServers"
// object (.mcp.json, Claude Desktop config) or a Crush "mcp" object.
func parseMCPServersFile(path string, scope mcpScope) ([]mcpImportCandidate, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if !gjson.ValidBytes(data) {
		return nil, fmt.Errorf("invalid JSON in %s", path)
	}
	root := gjson.ParseBytes(data)
	obj := root.Get("mcpServers")
	if !obj.Exists() {
		obj = root.Get("mcp")
	}
	if !obj.Exists() {
		return nil, fmt.Errorf("no \"mcpServers\" found in %s", path)
	}
	return parseMCPServersObject(obj, scope, path), nil
}

// parseClaudeUserConfig parses ~/.claude.json: user-scoped servers from the
// top-level "mcpServers" and local-scoped servers from the entry under
// "projects" for workingDir (or its closest parent).
func parseClaudeUserConfig(path, workingDir string) ([]mcpImportCandidate, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if !gjson.ValidBytes(data) {
		return nil, fmt.Errorf("invalid JSON in %s", path)
	}
	root := gjson.ParseBytes(data)
	out := parseMCPServersObject(root.Get("mcpServers"), mcpScopeUser, path)

	projects := map[string]gjson.Result{}
	root.Get("projects").ForEach(func(key, value gjson.Result) bool {
		projects[filepath.Clean(filepath.FromSlash(key.String()))] = value
		return true
	})
	dir := filepath.Clean(workingDir)
	for {
		if p, ok := projects[dir]; ok {
			origin := fmt.Sprintf("%s (project %s)", path, dir)
			out = append(out, parseMCPServersObject(p.Get("mcpServers"), mcpScopeLocal, origin)...)
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return out, nil
}

// claudeCodeUserConfigPath returns the path of Claude Code's ~/.claude.json.
func claudeCodeUserConfigPath(homeDir string) string {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return filepath.Join(dir, ".claude.json")
	}
	return filepath.Join(homeDir, ".claude.json")
}

// claudeDesktopConfigPath returns the path of Claude Desktop's config file.
func claudeDesktopConfigPath(homeDir string) string {
	const name = "claude_desktop_config.json"
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(homeDir, "Library", "Application Support", "Claude", name)
	case "windows":
		appData := cmp.Or(os.Getenv("APPDATA"), filepath.Join(homeDir, "AppData", "Roaming"))
		return filepath.Join(appData, "Claude", name)
	}
	configHome := cmp.Or(os.Getenv("XDG_CONFIG_HOME"), filepath.Join(homeDir, ".config"))
	return filepath.Join(configHome, "Claude", name)
}

// collectClaudeCodeServers gathers servers from Claude Code's project
// (.mcp.json), user and local (~/.claude.json at userPath) scopes.
func collectClaudeCodeServers(workingDir, userPath string) ([]mcpImportCandidate, error) {
	var out []mcpImportCandidate
	var found bool
	if dotMCP, ok := fsext.LookupClosest(workingDir, ".mcp.json"); ok {
		found = true
		c, err := parseMCPServersFile(dotMCP, mcpScopeProject)
		if err != nil {
			return nil, err
		}
		out = append(out, c...)
	}
	if fileExists(userPath) {
		found = true
		c, err := parseClaudeUserConfig(userPath, workingDir)
		if err != nil {
			return nil, err
		}
		out = append(out, c...)
	}
	if !found {
		return nil, fmt.Errorf("no Claude Code configuration found (looked for .mcp.json and %s)", userPath)
	}
	return out, nil
}

// dedupeMCPCandidates keeps one candidate per name, preferring the one with
// the highest precedence scope (local > project > user), like Claude Code.
func dedupeMCPCandidates(cands []mcpImportCandidate) (kept, shadowed []mcpImportCandidate) {
	rank := func(s mcpScope) int { return slices.Index(mcpScopes, s) }
	best := map[string]int{}
	for i, c := range cands {
		j, ok := best[c.name]
		if !ok || rank(c.scope) < rank(cands[j].scope) {
			best[c.name] = i
		}
	}
	for i, c := range cands {
		if best[c.name] == i {
			kept = append(kept, c)
		} else {
			shadowed = append(shadowed, c)
		}
	}
	return kept, shadowed
}
