package index

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/filepathext"
	"github.com/charmbracelet/crush/internal/home"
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

// OptionsFromConfig builds the project index's options from Crush's
// configuration. An embedding misconfiguration is returned as an error
// along with options usable for keyword search.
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
	opts.Exclude = slices.Clone(io.Exclude)
	// Documentation inside the project is indexed as documentation only.
	for _, d := range io.Docs {
		if rel, err := filepath.Rel(root, docsPath(root, d.Path)); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			opts.Exclude = append(opts.Exclude, filepath.ToSlash(rel))
		}
	}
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
	err := embeddingFromConfig(store, &opts)
	return opts, err
}

// DocsOptionsFromConfig builds the options of each documentation source.
// They share the project's embedding model.
func DocsOptionsFromConfig(store *config.ConfigStore) ([]Options, error) {
	cfg := store.Config()
	io := cfg.Options.Index
	if io == nil || len(io.Docs) == 0 {
		return nil, nil
	}
	var base Options
	err := embeddingFromConfig(store, &base)
	if err != nil {
		base.Embedder = nil
	}
	var out []Options
	seen := map[string]bool{}
	for _, d := range io.Docs {
		if strings.TrimSpace(d.Path) == "" {
			continue
		}
		root := docsPath(store.WorkingDir(), d.Path)
		name := strings.TrimSpace(d.Name)
		if name == "" {
			name = filepath.Base(root)
		}
		if seen[strings.ToLower(name)] {
			slog.Warn("Skipping documentation source with a duplicate name", "name", name, "path", d.Path)
			continue
		}
		seen[strings.ToLower(name)] = true
		o := base
		o.Root = root
		o.Dir = DefaultDir(root)
		o.Docs = true
		o.NoXref = true
		o.Name = name
		o.Exclude = d.Exclude
		o.ContentFiles = d.ContentFiles
		o.MaxFiles = io.MaxFiles
		o.MaxFileSize = io.MaxFileSize
		out = append(out, o)
	}
	return out, err
}

func docsPath(workingDir, p string) string {
	return filepath.Clean(filepathext.SmartJoin(workingDir, home.Long(strings.TrimSpace(p))))
}

// embeddingFromConfig sets the embedding model of opts.
func embeddingFromConfig(store *config.ConfigStore, opts *Options) error {
	cfg := store.Config()
	if cfg.Options.Index == nil {
		return nil
	}
	e := cfg.Options.Index.Embedding
	if e == nil || e.Provider == "" {
		return nil
	}
	if e.Model == "" {
		return fmt.Errorf("options.index.embedding: model is required")
	}
	pc, ok := cfg.Providers.Get(e.Provider)
	if !ok {
		return fmt.Errorf("options.index.embedding: unknown provider %q", e.Provider)
	}
	baseURL, err := store.Resolve(pc.BaseURL)
	if err != nil {
		return fmt.Errorf("options.index.embedding: resolve base_url of %q: %w", e.Provider, err)
	}
	if baseURL == "" {
		return fmt.Errorf("options.index.embedding: provider %q has no base_url", e.Provider)
	}
	apiKey, err := store.Resolve(pc.APIKey)
	if err != nil {
		return fmt.Errorf("options.index.embedding: resolve api_key of %q: %w", e.Provider, err)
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
	return nil
}
