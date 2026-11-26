package config

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/charmbracelet/crush/internal/lock"
	"github.com/charmbracelet/crush/internal/shellconfig"
)

// ConfigSource is one config file as Crush would load it, evaluated to JSON.
type ConfigSource struct {
	// Path is the file on disk.
	Path string
	// JSON is the file's content, or the JSON produced by evaluating it when
	// it is a crushrc. It is nil when the file does not exist.
	JSON []byte
	// Shell reports whether the file is a crushrc (Bash) config, which
	// cannot be edited programmatically.
	Shell bool
	// Global reports whether the file is a user-level (or system) config
	// rather than a project one.
	Global bool
	// Workspace reports whether the file is the workspace config
	// (.crush/crush.json).
	Workspace bool
}

// ConfigSources returns every config file Crush would load for workingDir,
// from lowest to highest priority, without resolving providers or touching
// the network. Missing files are included with a nil JSON. The last source
// is always the workspace config, whose location honors dataDir,
// CRUSH_DATA_DIR and options.data_directory like [Load] does.
func ConfigSources(ctx context.Context, workingDir, dataDir string) ([]ConfigSource, error) {
	dataDir = cmp.Or(dataDir, os.Getenv("CRUSH_DATA_DIR"))
	globals := map[string]bool{}
	for _, p := range []string{systemConfigPath, GlobalConfig(), shellConfigSibling(GlobalConfig()), GlobalConfigData(), GlobalSecrets()} {
		if p != "" {
			globals[filepath.Clean(p)] = true
		}
	}

	var sources []ConfigSource
	var configs [][]byte
	for _, path := range lookupConfigs(workingDir) {
		if path == "" {
			continue
		}
		src := ConfigSource{
			Path:   path,
			Shell:  isShellConfig(path),
			Global: globals[filepath.Clean(path)],
		}
		data, err := readFile(path)
		if err != nil && !os.IsNotExist(err) {
			return nil, fmt.Errorf("failed to open config file %s: %w", path, err)
		}
		if len(data) > 0 {
			if src.Shell {
				data, err = shellconfig.LoadShellConfig(ctx, path, data)
				if err != nil {
					return nil, fmt.Errorf("failed to load shell config %s: %w", path, err)
				}
			}
			if len(data) > 0 && !json.Valid(data) {
				return nil, fmt.Errorf("invalid JSON in config file %s", path)
			}
			src.JSON = data
			if len(data) > 0 {
				configs = append(configs, data)
			}
		}
		sources = append(sources, src)
	}

	cfg, err := loadFromBytes(configs)
	if err != nil {
		return nil, err
	}
	cfg.setDefaults(workingDir, dataDir)
	ws := ConfigSource{
		Path:      filepath.Join(cfg.Options.DataDirectory, fmt.Sprintf("%s.json", appName)),
		Workspace: true,
	}
	data, err := readFile(ws.Path)
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("failed to open config file %s: %w", ws.Path, err)
	}
	if len(data) > 0 && !json.Valid(data) {
		return nil, fmt.Errorf("invalid JSON in config file %s", ws.Path)
	}
	if len(data) > 0 {
		ws.JSON = data
	}
	return append(sources, ws), nil
}

// UpdateConfigFile rewrites the JSON config file at path under the same
// cross-process lock [ConfigStore] uses, so it does not race with a running
// Crush. fn receives the current contents ({} when the file is missing) and
// returns the new contents, which are written atomically. perm is used when
// the file does not exist yet; existing files keep their permissions.
func UpdateConfigFile(ctx context.Context, path string, perm os.FileMode, fn func(current []byte) ([]byte, error)) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, configLockDeadline)
	defer cancel()
	release, err := lock.File(ctx, path+".lock")
	if err != nil {
		return fmt.Errorf("acquire config lock: %w", err)
	}
	defer release()

	data, err := readFile(path)
	switch {
	case os.IsNotExist(err):
		data = []byte("{}")
	case err != nil:
		return fmt.Errorf("read config file: %w", err)
	default:
		if info, statErr := os.Stat(path); statErr == nil {
			perm = info.Mode().Perm()
		}
	}

	newData, err := fn(data)
	if err != nil {
		return err
	}
	return atomicWriteFile(path, newData, perm)
}
