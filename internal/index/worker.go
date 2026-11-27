package index

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// embedLoop embeds chunk texts that have no vector yet, in batches, until
// ctx ends. While the embedding server fails it backs off, up to five
// minutes between attempts.
func (s *Service) embedLoop(ctx context.Context) {
	backoff := time.Duration(0)
	for ctx.Err() == nil {
		n, err := s.embedPending(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			backoff = min(max(2*backoff, time.Second), 5*time.Minute)
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			continue
		}
		backoff = 0
		if n > 0 {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		}
	}
}

// embedPending embeds one round of pending texts, BatchSize ×
// Concurrency of them, and returns how many it is done with, stored or
// skipped. An error means the server failed every request, so the
// caller should back off.
func (s *Service) embedPending(ctx context.Context) (int, error) {
	s.errMu.Lock()
	skip := make(map[string]bool, len(s.skipEmbed))
	for h := range s.skipEmbed {
		skip[h] = true
	}
	s.errMu.Unlock()

	jobs, err := s.store.pendingEmbeds(ctx, s.opts.BatchSize*s.opts.Concurrency, skip)
	if err != nil || len(jobs) == 0 {
		return 0, err
	}

	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		stored   int
		failures int
		lastErr  error
		batches  int
	)
	for start := 0; start < len(jobs); start += s.opts.BatchSize {
		batch := jobs[start:min(start+s.opts.BatchSize, len(jobs))]
		batches++
		wg.Go(func() {
			n, err := s.embedBatch(ctx, batch)
			mu.Lock()
			defer mu.Unlock()
			stored += n
			if err != nil {
				failures++
				lastErr = err
			}
		})
	}
	wg.Wait()

	if failures == batches {
		if !s.serverAccepts(ctx) {
			s.setEmbedErr(lastErr)
			return 0, lastErr
		}
		// The server embeds a plain text but refused all of these, as a
		// web application firewall in front of it does for markup or
		// URLs (with a 403, which alone would read as a missing
		// permission). Skip them so the rest of the queue gets through.
		skipped := 0
		for _, j := range jobs {
			if !s.vecs.Load().has(j.Hash) {
				s.skip(j.Hash, lastErr)
				skipped++
			}
		}
		s.setEmbedErr(nil)
		return stored + skipped, nil
	}
	s.setEmbedErr(nil)
	return stored, nil
}

// serverAccepts reports whether the embedding server embeds a short
// plain text, telling texts it refuses apart from a server that is down
// or refuses every request.
func (s *Service) serverAccepts(ctx context.Context) bool {
	_, err := s.opts.Embedder.Embed(ctx, []string{"ping"})
	return err == nil
}

// embedBatch embeds and stores one batch. When the batch fails but the
// server is up, its texts are retried one by one, and those still failing
// (too long for the model, say) are skipped for the rest of the process
// so they cannot block the queue.
func (s *Service) embedBatch(ctx context.Context, jobs []embedJob) (int, error) {
	vecs, err := s.embedTexts(ctx, jobs)
	if err == nil {
		return len(jobs), s.storeVectors(ctx, jobs, vecs)
	}
	if len(jobs) == 1 {
		if rejected(err) {
			s.skip(jobs[0].Hash, err)
			return 0, nil
		}
		return 0, err
	}
	stored := 0
	var lastErr error
	for _, j := range jobs {
		one := []embedJob{j}
		v, err := s.embedTexts(ctx, one)
		if err != nil {
			lastErr = err
			continue
		}
		if err := s.storeVectors(ctx, one, v); err != nil {
			return stored, err
		}
		stored++
	}
	if stored == 0 {
		// Nothing went through: the server is down or misconfigured
		// rather than the texts being bad.
		return 0, lastErr
	}
	for _, j := range jobs {
		if !s.vecs.Load().has(j.Hash) {
			s.skip(j.Hash, lastErr)
		}
	}
	return stored, nil
}

func (s *Service) skip(hash string, err error) {
	s.errMu.Lock()
	defer s.errMu.Unlock()
	s.skipEmbed[hash] = true
	slog.Debug("Skipping a chunk the embedding model rejected", "error", err)
}

func (s *Service) embedTexts(ctx context.Context, jobs []embedJob) ([][]float32, error) {
	texts := make([]string, len(jobs))
	for i, j := range jobs {
		texts[i] = j.Text
	}
	return s.opts.Embedder.Embed(ctx, texts)
}

func (s *Service) storeVectors(ctx context.Context, jobs []embedJob, vecs [][]float32) error {
	blobs := make(map[string][]byte, len(jobs))
	for i, j := range jobs {
		blobs[j.Hash] = quantize(prepareVector(vecs[i], s.opts.Dimensions))
	}
	if err := s.store.putVectors(ctx, blobs); err != nil {
		return err
	}
	set := s.vecs.Load()
	for h, b := range blobs {
		set.add(h, b)
	}
	s.loadedGen.Store(s.store.generation(ctx))
	return nil
}

func (s *Service) setEmbedErr(err error) {
	s.errMu.Lock()
	defer s.errMu.Unlock()
	if err == nil {
		s.embedErr = ""
		return
	}
	if s.embedErr == "" {
		slog.Warn("Embedding requests are failing; semantic search covers only what was embedded so far", "error", err)
	}
	s.embedErr = err.Error()
}
