package cmd

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

// testMCPLocator is an mcpLocator rooted entirely in temp directories.
type testMCPLocator struct {
	mcpLocator
	userConfig string
	userData   string
	// shellRC stands in for a crushrc: it holds JSON but is read-only.
	shellRC string
}

func newTestMCPLocator(t *testing.T) testMCPLocator {
	t.Helper()
	root := t.TempDir()
	wd := filepath.Join(root, "project")
	require.NoError(t, os.MkdirAll(wd, 0o755))
	l := testMCPLocator{
		userConfig: filepath.Join(root, "config", "crush", "crush.json"),
		userData:   filepath.Join(root, "data", "crush", "crush.json"),
		shellRC:    filepath.Join(wd, "crushrc"),
	}
	local := filepath.Join(wd, ".crush", "crush.json")
	l.mcpLocator = mcpLocator{
		workingDir: wd,
		targets: map[mcpScope]string{
			mcpScopeUser:    l.userData,
			mcpScopeProject: filepath.Join(wd, "crush.json"),
			mcpScopeLocal:   local,
		},
		read: func(context.Context) ([]mcpSource, error) {
			var out []mcpSource
			for _, s := range []mcpSource{
				{scope: mcpScopeUser, path: l.userConfig},
				{scope: mcpScopeUser, path: l.userData},
				{scope: mcpScopeProject, path: l.shellRC, readOnly: true},
				{scope: mcpScopeProject, path: filepath.Join(wd, "crush.json")},
				{scope: mcpScopeLocal, path: local},
			} {
				data, err := os.ReadFile(s.path)
				if err != nil && !os.IsNotExist(err) {
					return nil, err
				}
				s.data = data
				out = append(out, s)
			}
			return out, nil
		},
	}
	return l
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

func TestBuildMCPFromAddArgs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		in       mcpAddInput
		wantName string
		want     config.MCPConfig
		wantErr  string
	}{
		{
			name: "stdio with dash separator",
			in: mcpAddInput{
				env:           []string{"API_KEY=abc", "EMPTY="},
				args:          []string{"myserver", "npx", "-y", "pkg", "--flag"},
				argsLenAtDash: 1,
			},
			wantName: "myserver",
			want: config.MCPConfig{
				Type:    config.MCPStdio,
				Command: "npx",
				Args:    []string{"-y", "pkg", "--flag"},
				Env:     map[string]string{"API_KEY": "abc", "EMPTY": ""},
			},
		},
		{
			name: "stdio without args",
			in: mcpAddInput{
				transport:     "stdio",
				args:          []string{"srv", "/usr/bin/server"},
				argsLenAtDash: -1,
			},
			wantName: "srv",
			want:     config.MCPConfig{Type: config.MCPStdio, Command: "/usr/bin/server", Args: []string{}},
		},
		{
			name: "env value keeps variables verbatim",
			in: mcpAddInput{
				env:           []string{"TOKEN=$GITHUB_TOKEN", "URL=a=b"},
				args:          []string{"srv", "cmd"},
				argsLenAtDash: 1,
			},
			wantName: "srv",
			want: config.MCPConfig{
				Type:    config.MCPStdio,
				Command: "cmd",
				Args:    []string{},
				Env:     map[string]string{"TOKEN": "$GITHUB_TOKEN", "URL": "a=b"},
			},
		},
		{
			name: "variadic env as in claude docs",
			in: mcpAddInput{
				env:           []string{"A=1"},
				args:          []string{"B=2", "srv", "npx", "pkg"},
				argsLenAtDash: 2,
			},
			wantName: "srv",
			want: config.MCPConfig{
				Type:    config.MCPStdio,
				Command: "npx",
				Args:    []string{"pkg"},
				Env:     map[string]string{"A": "1", "B": "2"},
			},
		},
		{
			name: "http with headers",
			in: mcpAddInput{
				transport:     "http",
				transportSet:  true,
				headers:       []string{"Authorization: Bearer x", "X-Api-Key:abc"},
				args:          []string{"foo", "https://example.com/mcp"},
				argsLenAtDash: -1,
			},
			wantName: "foo",
			want: config.MCPConfig{
				Type:    config.MCPHttp,
				URL:     "https://example.com/mcp",
				Headers: map[string]string{"Authorization": "Bearer x", "X-Api-Key": "abc"},
			},
		},
		{
			name: "streamable-http alias",
			in: mcpAddInput{
				transport:     "streamable-http",
				transportSet:  true,
				args:          []string{"foo", "http://localhost:3000/mcp"},
				argsLenAtDash: -1,
			},
			wantName: "foo",
			want:     config.MCPConfig{Type: config.MCPHttp, URL: "http://localhost:3000/mcp"},
		},
		{
			name: "sse",
			in: mcpAddInput{
				transport:     "sse",
				transportSet:  true,
				args:          []string{"asana", "https://mcp.asana.com/sse"},
				argsLenAtDash: -1,
			},
			wantName: "asana",
			want:     config.MCPConfig{Type: config.MCPSSE, URL: "https://mcp.asana.com/sse"},
		},
		{
			name: "name with dots",
			in: mcpAddInput{
				transport:     "http",
				args:          []string{"my.server", "https://example.com"},
				argsLenAtDash: -1,
			},
			wantName: "my.server",
			want:     config.MCPConfig{Type: config.MCPHttp, URL: "https://example.com"},
		},
		{
			name: "http with oauth client",
			in: mcpAddInput{
				transport:     "http",
				transportSet:  true,
				clientID:      "Iv1.abc",
				clientSecret:  "shh",
				callbackPort:  40704,
				args:          []string{"github", "https://api.githubcopilot.com/mcp/"},
				argsLenAtDash: -1,
			},
			wantName: "github",
			want: config.MCPConfig{
				Type:              config.MCPHttp,
				URL:               "https://api.githubcopilot.com/mcp/",
				OAuth:             true,
				OAuthClientID:     "Iv1.abc",
				OAuthClientSecret: "shh",
				OAuthCallbackPort: 40704,
			},
		},
		{
			name: "http with oauth flag",
			in: mcpAddInput{
				transport:     "http",
				oauth:         true,
				args:          []string{"linear", "https://mcp.linear.app/mcp"},
				argsLenAtDash: -1,
			},
			wantName: "linear",
			want:     config.MCPConfig{Type: config.MCPHttp, URL: "https://mcp.linear.app/mcp", OAuth: true},
		},
		{
			name:    "oauth on sse",
			in:      mcpAddInput{transport: "sse", oauth: true, args: []string{"srv", "https://a.b/sse"}, argsLenAtDash: -1},
			wantErr: "OAuth is only supported for http",
		},
		{
			name:    "oauth on stdio",
			in:      mcpAddInput{clientID: "x", args: []string{"srv", "cmd"}, argsLenAtDash: 1},
			wantErr: "OAuth is only supported for http",
		},
		{
			name:    "missing command",
			in:      mcpAddInput{args: []string{"srv"}, argsLenAtDash: -1},
			wantErr: "missing arguments",
		},
		{
			name:    "url without transport",
			in:      mcpAddInput{args: []string{"srv", "https://example.com/mcp"}, argsLenAtDash: -1},
			wantErr: "looks like a URL",
		},
		{
			name:    "invalid transport",
			in:      mcpAddInput{transport: "ws", args: []string{"srv", "x"}, argsLenAtDash: -1},
			wantErr: "invalid transport",
		},
		{
			name:    "invalid env",
			in:      mcpAddInput{env: []string{"NOVALUE"}, args: []string{"srv", "x"}, argsLenAtDash: -1},
			wantErr: "expected KEY=value",
		},
		{
			name:    "invalid header",
			in:      mcpAddInput{transport: "http", headers: []string{"NoColon"}, args: []string{"srv", "https://a.b"}, argsLenAtDash: -1},
			wantErr: "Header-Name: value",
		},
		{
			name:    "headers on stdio",
			in:      mcpAddInput{headers: []string{"A: b"}, args: []string{"srv", "cmd"}, argsLenAtDash: 1},
			wantErr: "--header is only supported",
		},
		{
			name:    "env on http",
			in:      mcpAddInput{transport: "http", env: []string{"A=b"}, args: []string{"srv", "https://a.b"}, argsLenAtDash: -1},
			wantErr: "--env is only supported",
		},
		{
			name:    "extra args after url",
			in:      mcpAddInput{transport: "http", args: []string{"srv", "https://a.b", "extra"}, argsLenAtDash: -1},
			wantErr: "unexpected arguments",
		},
		{
			name:    "invalid url",
			in:      mcpAddInput{transport: "sse", args: []string{"srv", "not-a-url"}, argsLenAtDash: -1},
			wantErr: "must be an http(s) URL",
		},
		{
			name:    "invalid name",
			in:      mcpAddInput{args: []string{"my server", "cmd"}, argsLenAtDash: -1},
			wantErr: "invalid server name",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			name, cfg, err := buildMCPFromAddArgs(tt.in)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.wantName, name)
			require.Equal(t, tt.want, cfg)
		})
	}
}

func TestParseMCPJSON(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		json    string
		want    config.MCPConfig
		wantErr string
	}{
		{
			name: "stdio",
			json: `{"type":"stdio","command":"/path/to/weather","args":["--api-key","abc"],"env":{"CACHE_DIR":"/tmp"}}`,
			want: config.MCPConfig{
				Type:    config.MCPStdio,
				Command: "/path/to/weather",
				Args:    []string{"--api-key", "abc"},
				Env:     map[string]string{"CACHE_DIR": "/tmp"},
			},
		},
		{
			name: "stdio without type",
			json: `{"command":"npx","args":["-y","pkg"]}`,
			want: config.MCPConfig{Type: config.MCPStdio, Command: "npx", Args: []string{"-y", "pkg"}},
		},
		{
			name: "http with headers",
			json: `{"type":"http","url":"https://mcp.linear.app/mcp","headers":{"Authorization":"Bearer ${TOKEN}"}}`,
			want: config.MCPConfig{
				Type:    config.MCPHttp,
				URL:     "https://mcp.linear.app/mcp",
				Headers: map[string]string{"Authorization": "Bearer ${TOKEN}"},
			},
		},
		{
			name: "url without type defaults to http",
			json: `{"url":"https://example.com/mcp"}`,
			want: config.MCPConfig{Type: config.MCPHttp, URL: "https://example.com/mcp"},
		},
		{
			name: "sse",
			json: `{"type":"sse","url":"https://example.com/sse"}`,
			want: config.MCPConfig{Type: config.MCPSSE, URL: "https://example.com/sse"},
		},
		{
			name: "crush extras",
			json: `{"type":"http","url":"https://example.com","disabled":true,"timeout":30,"disabled_tools":["a"]}`,
			want: config.MCPConfig{
				Type:          config.MCPHttp,
				URL:           "https://example.com",
				Disabled:      true,
				Timeout:       30,
				DisabledTools: []string{"a"},
			},
		},
		{
			name: "claude oauth object",
			json: `{"type":"http","url":"https://api.githubcopilot.com/mcp/","oauth":{"clientId":"Iv1.abc","callbackPort":40704}}`,
			want: config.MCPConfig{
				Type:              config.MCPHttp,
				URL:               "https://api.githubcopilot.com/mcp/",
				OAuth:             true,
				OAuthClientID:     "Iv1.abc",
				OAuthCallbackPort: 40704,
			},
		},
		{
			name: "crush oauth fields",
			json: `{"type":"http","url":"https://mcp.linear.app/mcp","oauth":true,"oauth_client_secret":"$SECRET","enabled_tools":["a"]}`,
			want: config.MCPConfig{
				Type:              config.MCPHttp,
				URL:               "https://mcp.linear.app/mcp",
				OAuth:             true,
				OAuthClientSecret: "$SECRET",
				EnabledTools:      []string{"a"},
			},
		},
		{name: "oauth on sse", json: `{"type":"sse","url":"https://a.b/sse","oauth":true}`, wantErr: "OAuth is only supported for http"},
		{name: "invalid oauth", json: `{"type":"http","url":"https://a.b","oauth":"yes"}`, wantErr: "invalid oauth"},
		{name: "invalid json", json: `{`, wantErr: "invalid JSON"},
		{name: "unsupported type", json: `{"type":"ws","url":"wss://x"}`, wantErr: "invalid transport"},
		{name: "http without url", json: `{"type":"http"}`, wantErr: "require a url"},
		{name: "stdio without command", json: `{"type":"stdio"}`, wantErr: "require a command"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg, err := parseMCPJSON("srv", tt.json)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, cfg)
		})
	}
}

func TestMCPImportParsing(t *testing.T) {
	t.Parallel()

	t.Run("project .mcp.json", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), ".mcp.json")
		writeTestFile(t, path, `{"mcpServers":{
			"fs":{"command":"npx","args":["-y","@modelcontextprotocol/server-filesystem","."]},
			"remote":{"type":"http","url":"https://example.com/mcp","headers":{"X":"y"}},
			"bad":{"type":"ws","url":"wss://example.com"}
		}}`)
		cands, err := parseMCPServersFile(path, mcpScopeProject)
		require.NoError(t, err)
		require.Len(t, cands, 3)
		require.Equal(t, "bad", cands[0].name)
		require.Error(t, cands[0].err)
		require.Equal(t, "fs", cands[1].name)
		require.NoError(t, cands[1].err)
		require.Equal(t, mcpScopeProject, cands[1].scope)
		require.Equal(t, config.MCPConfig{
			Type:    config.MCPStdio,
			Command: "npx",
			Args:    []string{"-y", "@modelcontextprotocol/server-filesystem", "."},
		}, cands[1].cfg)
		require.Equal(t, config.MCPConfig{
			Type:    config.MCPHttp,
			URL:     "https://example.com/mcp",
			Headers: map[string]string{"X": "y"},
		}, cands[2].cfg)
	})

	t.Run("claude desktop config", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "claude_desktop_config.json")
		writeTestFile(t, path, `{"globalShortcut":"","mcpServers":{"weather":{"command":"uv","args":["run","weather.py"],"env":{"KEY":"v"}}}}`)
		cands, err := parseMCPServersFile(path, mcpScopeLocal)
		require.NoError(t, err)
		require.Len(t, cands, 1)
		require.Equal(t, config.MCPConfig{
			Type:    config.MCPStdio,
			Command: "uv",
			Args:    []string{"run", "weather.py"},
			Env:     map[string]string{"KEY": "v"},
		}, cands[0].cfg)
	})

	t.Run("file without servers", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "x.json")
		writeTestFile(t, path, `{"foo":1}`)
		_, err := parseMCPServersFile(path, mcpScopeLocal)
		require.ErrorContains(t, err, "no \"mcpServers\"")
	})

	t.Run("claude code user config", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		project := filepath.Join(dir, "work", "proj")
		sub := filepath.Join(project, "sub")
		require.NoError(t, os.MkdirAll(sub, 0o755))
		path := filepath.Join(dir, ".claude.json")
		writeTestFile(t, path, `{
			"mcpServers":{"global":{"type":"sse","url":"https://g.example.com/sse"}},
			"projects":{
				`+jsonString(project)+`:{"mcpServers":{"local":{"type":"stdio","command":"local-cmd"}}},
				`+jsonString(filepath.Join(dir, "other"))+`:{"mcpServers":{"other":{"command":"nope"}}}
			}
		}`)
		cands, err := parseClaudeUserConfig(path, sub)
		require.NoError(t, err)
		require.Len(t, cands, 2)
		require.Equal(t, "global", cands[0].name)
		require.Equal(t, mcpScopeUser, cands[0].scope)
		require.Equal(t, config.MCPSSE, cands[0].cfg.Type)
		require.Equal(t, "local", cands[1].name)
		require.Equal(t, mcpScopeLocal, cands[1].scope)
		require.Equal(t, "local-cmd", cands[1].cfg.Command)
	})

	t.Run("claude code collects all scopes", func(t *testing.T) {
		t.Parallel()
		homeDir := t.TempDir()
		project := filepath.Join(homeDir, "proj")
		writeTestFile(t, filepath.Join(project, ".mcp.json"), `{"mcpServers":{"shared":{"command":"a"},"dup":{"command":"project"}}}`)
		writeTestFile(t, filepath.Join(homeDir, ".claude.json"), `{"mcpServers":{"dup":{"command":"user"}},"projects":{`+jsonString(project)+`:{"mcpServers":{"dup":{"command":"local"}}}}}`)
		cands, err := collectClaudeCodeServers(project, filepath.Join(homeDir, ".claude.json"))
		require.NoError(t, err)
		kept, shadowed := dedupeMCPCandidates(cands)
		require.Len(t, shadowed, 2)
		got := map[string]mcpImportCandidate{}
		for _, c := range kept {
			got[c.name] = c
		}
		require.Len(t, got, 2)
		require.Equal(t, "local", got["dup"].cfg.Command)
		require.Equal(t, mcpScopeLocal, got["dup"].scope)
		require.Equal(t, mcpScopeProject, got["shared"].scope)
	})

	t.Run("claude code nothing found", func(t *testing.T) {
		t.Parallel()
		homeDir := t.TempDir()
		_, err := collectClaudeCodeServers(homeDir, filepath.Join(homeDir, ".claude.json"))
		require.ErrorContains(t, err, "no Claude Code configuration found")
	})
}

func jsonString(s string) string {
	b := bytes.NewBufferString(`"`)
	for _, r := range s {
		if r == '\\' || r == '"' {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	b.WriteByte('"')
	return b.String()
}

func TestMCPAddAndRemove(t *testing.T) {
	t.Parallel()

	stdio := config.MCPConfig{Type: config.MCPStdio, Command: "x"}

	t.Run("add preserves other config and handles dotted names", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		loc := newTestMCPLocator(t)
		writeTestFile(t, loc.userData, `{"options":{"debug":true},"mcp":{"existing":{"type":"stdio","command":"x"}}}`)

		var warn bytes.Buffer
		cfg := config.MCPConfig{Type: config.MCPHttp, URL: "https://example.com", Headers: map[string]string{"A": "b"}}
		path, err := addMCPServer(ctx, &warn, loc.mcpLocator, mcpScopeUser, "my.server", cfg, false)
		require.NoError(t, err)
		require.Equal(t, loc.userData, path)

		entries, err := loc.entries(ctx)
		require.NoError(t, err)
		require.Len(t, entries, 2)
		require.Equal(t, cfg, entries["my.server"].cfg)
		require.Equal(t, mcpScopeUser, entries["my.server"].effectiveScope())

		data, err := os.ReadFile(loc.userData)
		require.NoError(t, err)
		require.Contains(t, string(data), `"debug": true`)
		require.Contains(t, string(data), `"my.server": {`)

		_, err = addMCPServer(ctx, &warn, loc.mcpLocator, mcpScopeUser, "my.server", cfg, false)
		require.ErrorContains(t, err, "already exists in user config")

		cfg.URL = "https://example.org"
		_, err = addMCPServer(ctx, &warn, loc.mcpLocator, mcpScopeUser, "my.server", cfg, true)
		require.NoError(t, err)
		entries, err = loc.entries(ctx)
		require.NoError(t, err)
		require.Equal(t, "https://example.org", entries["my.server"].cfg.URL)
	})

	t.Run("overlays are not definitions and tokens survive", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		loc := newTestMCPLocator(t)
		// Crush stores OAuth tokens and toggles in the global data config.
		writeTestFile(t, loc.userData, `{"mcp":{"linear":{"oauth_token":{"access_token":"tok"}},"other":{"disabled":true}}}`)

		entries, err := loc.entries(ctx)
		require.NoError(t, err)
		require.Empty(t, entries)

		var warn bytes.Buffer
		cfg := config.MCPConfig{Type: config.MCPHttp, URL: "https://mcp.linear.app/mcp", OAuth: true}
		_, err = addMCPServer(ctx, &warn, loc.mcpLocator, mcpScopeUser, "linear", cfg, false)
		require.NoError(t, err)
		_, err = addMCPServer(ctx, &warn, loc.mcpLocator, mcpScopeLocal, "other", stdio, false)
		require.NoError(t, err)

		entries, err = loc.entries(ctx)
		require.NoError(t, err)
		require.Len(t, entries, 2)
		require.NotNil(t, entries["linear"].cfg.OAuthToken)
		require.Equal(t, "tok", entries["linear"].cfg.OAuthToken.AccessToken)
		require.True(t, entries["other"].cfg.Disabled)
		require.Equal(t, []mcpScope{mcpScopeLocal}, entries["other"].scopes())
	})

	t.Run("local scope creates git-ignored data dir", func(t *testing.T) {
		t.Parallel()
		loc := newTestMCPLocator(t)
		var warn bytes.Buffer
		_, err := addMCPServer(t.Context(), &warn, loc.mcpLocator, mcpScopeLocal, "srv", stdio, false)
		require.NoError(t, err)
		require.FileExists(t, filepath.Join(loc.workingDir, ".crush", ".gitignore"))
		info, err := os.Stat(loc.targetPath(mcpScopeLocal))
		require.NoError(t, err)
		if runtime.GOOS != "windows" {
			require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
		}
	})

	t.Run("remove scope resolution", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		loc := newTestMCPLocator(t)
		var warn bytes.Buffer
		for _, s := range []mcpScope{mcpScopeUser, mcpScopeLocal} {
			_, err := addMCPServer(ctx, &warn, loc.mcpLocator, s, "both", stdio, false)
			require.NoError(t, err)
		}
		require.Contains(t, warn.String(), "also defined in user config")
		_, err := addMCPServer(ctx, &warn, loc.mcpLocator, mcpScopeProject, "only.project", stdio, false)
		require.NoError(t, err)

		_, err = removeMCPServerFromScope(ctx, loc.mcpLocator, "missing", "")
		require.ErrorContains(t, err, "no server found")

		_, err = removeMCPServerFromScope(ctx, loc.mcpLocator, "both", "")
		require.ErrorContains(t, err, "multiple scopes")

		_, err = removeMCPServerFromScope(ctx, loc.mcpLocator, "only.project", mcpScopeUser)
		require.ErrorContains(t, err, "in user config")

		paths, err := removeMCPServerFromScope(ctx, loc.mcpLocator, "only.project", "")
		require.NoError(t, err)
		require.Equal(t, []string{loc.targetPath(mcpScopeProject)}, paths)

		paths, err = removeMCPServerFromScope(ctx, loc.mcpLocator, "both", mcpScopeLocal)
		require.NoError(t, err)
		require.Equal(t, []string{loc.targetPath(mcpScopeLocal)}, paths)

		entries, err := loc.entries(ctx)
		require.NoError(t, err)
		require.Len(t, entries, 1)
		require.Equal(t, []mcpScope{mcpScopeUser}, entries["both"].scopes())

		// Now only in one scope, so no -s is needed.
		_, err = removeMCPServerFromScope(ctx, loc.mcpLocator, "both", "")
		require.NoError(t, err)
		entries, err = loc.entries(ctx)
		require.NoError(t, err)
		require.Empty(t, entries)
	})

	t.Run("remove from user config file", func(t *testing.T) {
		t.Parallel()
		loc := newTestMCPLocator(t)
		writeTestFile(t, loc.userConfig, `{"mcp":{"srv":{"type":"stdio","command":"x"}}}`)
		paths, err := removeMCPServerFromScope(t.Context(), loc.mcpLocator, "srv", "")
		require.NoError(t, err)
		require.Equal(t, []string{loc.userConfig}, paths)
	})

	t.Run("crushrc definitions are read-only", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		loc := newTestMCPLocator(t)
		writeTestFile(t, loc.shellRC, `{"mcp":{"rc":{"type":"stdio","command":"x"}}}`)
		_, err := removeMCPServerFromScope(ctx, loc.mcpLocator, "rc", "")
		require.ErrorContains(t, err, "cannot edit")

		// Adding to the same scope is allowed, with a note.
		var warn bytes.Buffer
		_, err = addMCPServer(ctx, &warn, loc.mcpLocator, mcpScopeProject, "rc", stdio, false)
		require.NoError(t, err)
		require.Contains(t, warn.String(), "crushrc")
	})

	t.Run("refuses to overwrite invalid json", func(t *testing.T) {
		t.Parallel()
		loc := newTestMCPLocator(t)
		writeTestFile(t, loc.targetPath(mcpScopeProject), `{"mcp": {`)
		var warn bytes.Buffer
		_, err := addMCPServer(t.Context(), &warn, loc.mcpLocator, mcpScopeUser, "srv", stdio, false)
		require.ErrorContains(t, err, "invalid JSON")
	})

	t.Run("import skips existing and honors dry run", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		loc := newTestMCPLocator(t)
		var warn bytes.Buffer
		_, err := addMCPServer(ctx, &warn, loc.mcpLocator, mcpScopeUser, "existing", stdio, false)
		require.NoError(t, err)

		cands := []mcpImportCandidate{
			{name: "existing", scope: mcpScopeProject, cfg: config.MCPConfig{Type: config.MCPStdio, Command: "y"}},
			{name: "new", scope: mcpScopeProject, cfg: config.MCPConfig{Type: config.MCPStdio, Command: "z"}},
		}
		var out bytes.Buffer
		require.NoError(t, importMCPServers(ctx, &out, loc.mcpLocator, cands, "", true))
		require.Contains(t, out.String(), "Skipping existing")
		require.Contains(t, out.String(), "Would add stdio MCP server new")
		require.NoFileExists(t, loc.targetPath(mcpScopeProject))

		out.Reset()
		require.NoError(t, importMCPServers(ctx, &out, loc.mcpLocator, cands, "", false))
		entries, err := loc.entries(ctx)
		require.NoError(t, err)
		require.Equal(t, mcpScopeProject, entries["new"].effectiveScope())
		require.Equal(t, "x", entries["existing"].cfg.Command)
		info, err := os.Stat(loc.targetPath(mcpScopeProject))
		require.NoError(t, err)
		if runtime.GOOS != "windows" {
			require.Equal(t, os.FileMode(0o644), info.Mode().Perm())
		}
	})
}

// TestMCPLocatorRealConfig exercises the locator against Crush's actual
// config discovery, including a crushrc. It cannot run in parallel because
// it sets environment variables.
func TestMCPLocatorRealConfig(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CRUSH_GLOBAL_CONFIG", filepath.Join(root, "config"))
	t.Setenv("CRUSH_GLOBAL_DATA", filepath.Join(root, "data"))
	t.Setenv("CRUSH_DATA_DIR", "")
	wd := filepath.Join(root, "project")
	writeTestFile(t, filepath.Join(wd, "crushrc"), "mcp add fromrc --command rc-server\n")
	writeTestFile(t, filepath.Join(root, "config", "crush.json"), `{"mcp":{"fromjson":{"type":"sse","url":"https://example.com/sse"}}}`)

	ctx := t.Context()
	loc, err := newMCPLocator(ctx, wd, "")
	require.NoError(t, err)
	require.Equal(t, filepath.Join(root, "data", "crush.json"), loc.targetPath(mcpScopeUser))
	require.Equal(t, filepath.Join(wd, "crush.json"), loc.targetPath(mcpScopeProject))
	require.Equal(t, filepath.Join(wd, ".crush", "crush.json"), loc.targetPath(mcpScopeLocal))

	var warn bytes.Buffer
	_, err = addMCPServer(ctx, &warn, loc, mcpScopeLocal, "added", config.MCPConfig{Type: config.MCPHttp, URL: "https://a.example.com/mcp"}, false)
	require.NoError(t, err)

	entries, err := loc.entries(ctx)
	require.NoError(t, err)
	require.Len(t, entries, 3)
	require.Equal(t, mcpScopeProject, entries["fromrc"].effectiveScope())
	require.True(t, entries["fromrc"].defined[0].readOnly)
	require.Equal(t, "rc-server", entries["fromrc"].cfg.Command)
	require.Equal(t, mcpScopeUser, entries["fromjson"].effectiveScope())
	require.False(t, entries["fromjson"].defined[0].readOnly)
	require.Equal(t, mcpScopeLocal, entries["added"].effectiveScope())

	// A custom data directory moves the local scope.
	loc, err = newMCPLocator(ctx, wd, filepath.Join(root, "custom"))
	require.NoError(t, err)
	require.Equal(t, filepath.Join(root, "custom", "crush.json"), loc.targetPath(mcpScopeLocal))
}

func TestMCPProjectPath(t *testing.T) {
	t.Parallel()
	wd := t.TempDir()
	require.Equal(t, filepath.Join(wd, "crush.json"), mcpProjectPath(wd))
	writeTestFile(t, filepath.Join(wd, ".crush.json"), `{}`)
	require.Equal(t, filepath.Join(wd, ".crush.json"), mcpProjectPath(wd))
	writeTestFile(t, filepath.Join(wd, "crush.json"), `{}`)
	require.Equal(t, filepath.Join(wd, "crush.json"), mcpProjectPath(wd))
}
