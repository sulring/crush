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

// startIndex opens the working directory's search index and keeps it up
// to date in the background: a scan on start, the file watcher, and the
// files the agent edits, which history reports. A failure leaves the
// agent without codebase_search, nothing more.
func (app *App) startIndex(ctx context.Context) {
	cfg := app.config.Config()
	if !cfg.Options.IndexEnabled() || slices.Contains(cfg.Options.DisabledTools, tools.CodebaseSearchToolName) {
		return
	}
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
		return
	}
	if err != nil {
		slog.Warn("Search index unavailable", "error", err)
		return
	}
	svc.Start(ctx)
	app.Index = svc
	app.cleanupFuncs = append(app.cleanupFuncs, func(context.Context) error {
		return svc.Close()
	})

	go func() {
		for ev := range app.History.Subscribe(ctx) {
			if ev.Type == pubsub.CreatedEvent {
				svc.NotifyChanged(ev.Payload.Path)
			}
		}
	}()
}
