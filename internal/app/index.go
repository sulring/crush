package app

import (
	"context"
	"errors"
	"log/slog"
	"slices"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/index"
	"github.com/charmbracelet/crush/internal/pubsub"
)

// startIndex opens the working directory's search index and the
// configured documentation sources, and keeps them up to date in the
// background. The project index follows a scan on start, the file
// watcher, and the files the agent edits, which history reports;
// documentation sources are scanned on start. A failure leaves the agent
// without the tools that need the index, nothing more.
func (app *App) startIndex(ctx context.Context) {
	cfg := app.config.Config()
	if !cfg.Options.IndexEnabled() || slices.Contains(cfg.Options.DisabledTools, tools.CodebaseSearchToolName) {
		return
	}
	sources := &index.Sources{Code: app.openCodeIndex(ctx)}
	docOpts, err := index.DocsOptionsFromConfig(app.config)
	if err != nil {
		slog.Warn("Search index embedding is misconfigured; documentation is searched by keywords only", "error", err)
	}
	for _, opts := range docOpts {
		svc, err := index.Open(ctx, opts)
		if err != nil {
			slog.Warn("Documentation source unavailable", "name", opts.Name, "path", opts.Root, "error", err)
			continue
		}
		svc.Start(ctx)
		sources.Docs = append(sources.Docs, svc)
	}
	if sources.Empty() {
		return
	}
	app.Index = sources
	app.cleanupFuncs = append(app.cleanupFuncs, func(context.Context) error {
		return sources.Close()
	})
}

func (app *App) openCodeIndex(ctx context.Context) *index.Service {
	cfg := app.config.Config()
	opts, err := index.OptionsFromConfig(app.config)
	if err != nil {
		slog.Warn("Search index embedding is misconfigured; using keyword search only", "error", err)
		opts.Embedder = nil
	}
	opts.Watch = true
	if slices.Contains(cfg.Options.DisabledTools, tools.XrefToolName) {
		opts.NoXref = true
	}
	svc, err := index.Open(ctx, opts)
	if errors.Is(err, index.ErrUnsafeRoot) {
		slog.Debug("Not indexing this directory", "dir", opts.Root, "reason", err)
		return nil
	}
	if err != nil {
		slog.Warn("Search index unavailable", "error", err)
		return nil
	}
	svc.Start(ctx)
	go func() {
		for ev := range app.History.Subscribe(ctx) {
			if ev.Type == pubsub.CreatedEvent {
				svc.NotifyChanged(ev.Payload.Path)
			}
		}
	}()
	return svc
}
