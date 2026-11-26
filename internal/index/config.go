package index

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"maps"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/index/xref"
)

// DefaultQueryPrefix is the instruction put before search queries. Qwen3
// Embedding and other instruction-tuned models expect one; models that do
// not ignore it.
const DefaultQueryPrefix = "Instruct: Given a question about a software project, retrieve the code or documentation that answers it\nQuery: "

// DefaultDir returns where the index of root lives: a directory per
// working directory under Crush's cache directory. The index can be
// rebuilt at any time, so it stays out of the project and its backups.
func DefaultDir(root string) string {
	abs, err := filepath.Abs(root)
	if err != nil {
		abs = filepath.Clean(root)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	sum := sha256.Sum256([]byte(abs))
	name := unsafeNameChars.ReplaceAllString(filepath.Base(abs), "_")
	return filepath.Join(config.GlobalCacheDir(), "index", name+"-"+hex.EncodeToString(sum[:])[:12])
}

var unsafeNameChars = regexp.MustCompile(`[^A-Za-z0-9._-]`)

// OptionsFromConfig builds index options from Crush's configuration.
func OptionsFromConfig(store *config.ConfigStore) (Options, error) {
	cfg := store.Config()
	root := store.WorkingDir()
	opts := Options{
		Root: root,
		Dir:  DefaultDir(root),
	}
	io := cfg.Options.Index
	if io == nil {
		return opts, nil
	}
	opts.MaxFiles = io.MaxFiles
	opts.MaxFileSize = io.MaxFileSize
	opts.Exclude = io.Exclude
	opts.NoXref = !cfg.Options.IndexXrefEnabled()
	if x := io.Xref; x != nil && !opts.NoXref {
		opts.Xref.Disabled = x.DisabledExtractors
		for _, r := range x.Rules {
			rule := xref.Rule{Name: r.Name, Kind: r.Kind, Role: r.Role, Files: r.Files, Pattern: r.Pattern, Match: r.Match}
			if err := rule.Compile(); err != nil {
				slog.Warn("Skipping invalid index rule", "error", err)
				continue
			}
			opts.Xref.Rules = append(opts.Xref.Rules, rule)
		}
	}

	e := io.Embedding
	if e == nil || e.Provider == "" {
		return opts, nil
	}
	if e.Model == "" {
		return opts, fmt.Errorf("options.index.embedding: model is required")
	}
	pc, ok := cfg.Providers.Get(e.Provider)
	if !ok {
		return opts, fmt.Errorf("options.index.embedding: unknown provider %q", e.Provider)
	}
	baseURL, err := store.Resolve(pc.BaseURL)
	if err != nil {
		return opts, fmt.Errorf("options.index.embedding: resolve base_url of %q: %w", e.Provider, err)
	}
	if baseURL == "" {
		return opts, fmt.Errorf("options.index.embedding: provider %q has no base_url", e.Provider)
	}
	apiKey, err := store.Resolve(pc.APIKey)
	if err != nil {
		return opts, fmt.Errorf("options.index.embedding: resolve api_key of %q: %w", e.Provider, err)
	}
	headers := maps.Clone(pc.ExtraHeaders)
	for k, v := range headers {
		if r, err := store.Resolve(v); err == nil {
			headers[k] = r
		}
	}
	opts.Embedder = &OpenAIEmbedder{
		BaseURL: baseURL,
		APIKey:  apiKey,
		Model:   e.Model,
		Headers: headers,
	}
	opts.Dimensions = e.Dimensions
	opts.QueryPrefix = e.QueryPrefix
	if opts.QueryPrefix == "" {
		opts.QueryPrefix = DefaultQueryPrefix
	}
	opts.BatchSize = e.BatchSize
	opts.Concurrency = e.Concurrency
	// Queries and documents must share a vector space; anything changing
	// document vectors invalidates the stored ones. The query prefix only
	// affects queries, so it is left out.
	opts.EmbeddingID = strings.Join([]string{
		strings.TrimRight(baseURL, "/"), e.Model, strconv.Itoa(e.Dimensions),
	}, "|")
	return opts, nil
}
