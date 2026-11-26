package agent

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/agent/prompt"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/memory"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/pubsub"
	"golang.org/x/sync/singleflight"
)

//go:embed templates/memory_extract.md
var memoryExtractPrompt string

// Automatic memory extraction limits.
const (
	// memoryExtractMinTurns is how many new user turns a session needs
	// before extraction reads it; shorter exchanges rarely hold anything
	// worth keeping.
	memoryExtractMinTurns = 2
	// memoryExtractMaxOps caps the changes one pass may make.
	memoryExtractMaxOps = 5
	// memoryExtractTimeout bounds one pass.
	memoryExtractTimeout = 2 * time.Minute
	// memoryTranscriptMaxBytes caps the conversation sent to the small
	// model; the most recent part is kept.
	memoryTranscriptMaxBytes = 48 * 1024
	// memoryExtractMaxOutput bounds the reply of a non-reasoning model.
	memoryExtractMaxOutput = 4096
)

// MemoryExtractor is implemented by coordinators that extract memories
// automatically. The app drives it from session switches and shutdown.
type MemoryExtractor interface {
	// ExtractMemoriesAsync starts an extraction pass over the session in
	// the background, if it is due.
	ExtractMemoriesAsync(sessionID string)
	// FinishMemories runs the passes still due for every session this
	// coordinator ran, and waits for those in flight, until ctx ends.
	FinishMemories(ctx context.Context)
}

var _ MemoryExtractor = (*coordinator)(nil)

// memoryState is the coordinator's memory bookkeeping.
type memoryState struct {
	// stores caches one store per directory, so writers in this process
	// share its lock.
	storesMu sync.Mutex
	stores   map[string]*memory.Store

	// sessions are the sessions this coordinator ran turns in, the
	// candidates for extraction at shutdown.
	sessions sync.Map
	// flight keeps one extraction per session at a time.
	flight singleflight.Group
	// inflight tracks background passes so shutdown can wait for them.
	inflight sync.WaitGroup
}

// memoryStore returns the workspace's memory store, or nil when memory is
// off or the memory tool is disabled.
func (c *coordinator) memoryStore() *memory.Store {
	cfg := c.cfg.Config()
	if cfg == nil || cfg.Options == nil || !cfg.Options.MemoryEnabled() {
		return nil
	}
	if slices.Contains(cfg.Options.DisabledTools, tools.MemoryToolName) {
		return nil
	}
	dir := memory.Dir(c.cfg)
	if dir == "" {
		return nil
	}
	c.memory.storesMu.Lock()
	defer c.memory.storesMu.Unlock()
	if s, ok := c.memory.stores[dir]; ok {
		return s
	}
	if c.memory.stores == nil {
		c.memory.stores = make(map[string]*memory.Store)
	}
	s := memory.NewStore(dir)
	c.memory.stores[dir] = s
	return s
}

// memoryPromptOption feeds the memory index into a main agent's prompt.
func (c *coordinator) memoryPromptOption() prompt.Option {
	return prompt.WithMemory(func(context.Context) (bool, string) {
		store := c.memoryStore()
		if store == nil {
			return false, ""
		}
		index, err := store.PromptIndex()
		if err != nil {
			slog.Error("Failed to read memory index for prompt", "error", err)
		}
		return true, index
	})
}

// memoryKey fingerprints what the memory section of the prompt shows, so
// a change rebuilds the prompt on the next turn.
func (c *coordinator) memoryKey() string {
	store := c.memoryStore()
	if store == nil {
		return "off"
	}
	return store.Dir() + "|" + store.Fingerprint()
}

// noteMemorySession records a session the coordinator ran a turn in.
func (c *coordinator) noteMemorySession(sessionID string) {
	if sessionID != "" {
		c.memory.sessions.Store(sessionID, struct{}{})
	}
}

// onSummarized returns the hook a main agent runs after compaction: the
// conversation just summarized is a natural point to extract memories.
func (c *coordinator) onSummarized(isSubAgent bool) func(string) {
	if isSubAgent {
		return nil
	}
	return func(sessionID string) { c.extractMemoriesAsync(sessionID, true) }
}

// ExtractMemoriesAsync implements MemoryExtractor.
func (c *coordinator) ExtractMemoriesAsync(sessionID string) {
	c.extractMemoriesAsync(sessionID, false)
}

// extractMemoriesAsync starts a pass in the background. afterSummary
// marks a pass triggered by compaction, which may run while the turn that
// compacted is still going: it reads only up to the summary, which is
// settled.
func (c *coordinator) extractMemoriesAsync(sessionID string, afterSummary bool) {
	if sessionID == "" || !c.memoryAutoExtract() {
		return
	}
	c.memory.inflight.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), memoryExtractTimeout)
		defer cancel()
		if _, err := c.extractMemories(ctx, sessionID, afterSummary); err != nil {
			slog.Warn("Memory extraction failed", "session", sessionID, "error", err)
		}
	})
}

// FinishMemories implements MemoryExtractor.
func (c *coordinator) FinishMemories(ctx context.Context) {
	if c.memoryAutoExtract() {
		var wg sync.WaitGroup
		c.memory.sessions.Range(func(key, _ any) bool {
			sessionID := key.(string)
			wg.Go(func() {
				if _, err := c.extractMemories(ctx, sessionID, false); err != nil {
					slog.Warn("Memory extraction at shutdown failed", "session", sessionID, "error", err)
				}
			})
			return true
		})
		wg.Wait()
	}
	done := make(chan struct{})
	go func() {
		c.memory.inflight.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// memoryAutoExtract reports whether automatic extraction is on. Headless
// runs skip it: they end with the process, and a pass would only delay
// the exit.
func (c *coordinator) memoryAutoExtract() bool {
	if !c.interactive {
		return false
	}
	cfg := c.cfg.Config()
	return cfg != nil && cfg.Options.MemoryAutoExtract() && c.memoryStore() != nil
}

// extractMemories runs one extraction pass over the session if it is due,
// and returns how many memories it changed. One pass per session runs at
// a time; a concurrent call shares its result.
func (c *coordinator) extractMemories(ctx context.Context, sessionID string, afterSummary bool) (int, error) {
	v, err, _ := c.memory.flight.Do(sessionID, func() (any, error) {
		return c.extractMemoriesOnce(ctx, sessionID, afterSummary)
	})
	n, _ := v.(int)
	return n, err
}

func (c *coordinator) extractMemoriesOnce(ctx context.Context, sessionID string, afterSummary bool) (int, error) {
	store := c.memoryStore()
	if store == nil {
		return 0, nil
	}
	sess, err := c.sessions.Get(ctx, sessionID)
	if err != nil {
		return 0, fmt.Errorf("loading session: %w", err)
	}
	// Subagent and task sessions belong to a parent; their prompts come
	// from the agent, not the user.
	if sess.ParentSessionID != "" || c.sessions.IsAgentToolSession(sessionID) {
		return 0, nil
	}
	// A turn in progress has not settled; a later trigger picks it up.
	if !afterSummary && c.IsSessionBusy(sessionID) {
		return 0, nil
	}
	if err := c.messages.FlushAll(ctx); err != nil {
		slog.Warn("Failed to flush messages before memory extraction", "error", err)
	}
	msgs, err := c.messages.List(ctx, sessionID)
	if err != nil {
		return 0, fmt.Errorf("listing messages: %w", err)
	}
	watermark, err := c.sessions.MemoryWatermark(ctx, sessionID)
	if err != nil {
		return 0, fmt.Errorf("reading memory watermark: %w", err)
	}
	if afterSummary {
		msgs = messagesBeforeLastSummary(msgs)
	}
	fresh := messagesAfter(msgs, watermark)
	if countUserTurns(fresh) < memoryExtractMinTurns {
		return 0, nil
	}
	last := fresh[len(fresh)-1].ID

	index, err := store.PromptIndex()
	if err != nil {
		return 0, fmt.Errorf("reading memory index: %w", err)
	}
	existing, err := store.List()
	if err != nil {
		return 0, fmt.Errorf("listing memories: %w", err)
	}

	model := c.models.Get().small
	if model.Model == nil {
		model = c.models.Get().large
	}
	if model.Model == nil {
		return 0, errors.New("no model to extract memories with")
	}
	var prefix string
	if providerCfg, ok := c.cfg.Config().Providers.Get(model.ModelCfg.Provider); ok {
		prefix = providerCfg.SystemPromptPrefix
	}
	text, resp, err := runMemoryExtraction(ctx, model, prefix, sessionID, index, memoryTranscript(fresh))
	if err != nil {
		// The watermark stays, so the next trigger retries.
		return 0, err
	}
	if cost := c.oneOffCost(model, resp); cost > 0 {
		if err := c.sessions.AddCost(ctx, sessionID, cost); err != nil {
			slog.Warn("Failed to record memory extraction cost", "error", err)
		}
	}

	ops, err := parseMemoryOps(text)
	if err != nil {
		slog.Warn("Discarding unparsable memory extraction reply", "session", sessionID, "error", err)
	}
	applied := applyMemoryOps(store, ops, existing)

	if err := c.sessions.SetMemoryWatermark(ctx, sessionID, last); err != nil {
		slog.Warn("Failed to save memory watermark", "error", err)
	}
	if applied > 0 && c.notify != nil {
		noun := "memories"
		if applied == 1 {
			noun = "memory"
		}
		c.notify.Publish(pubsub.CreatedEvent, notify.Notification{
			SessionID:    sessionID,
			SessionTitle: sess.Title,
			Type:         notify.TypeMemorySaved,
			Message:      fmt.Sprintf("Saved %d %s", applied, noun),
		})
	}
	return applied, nil
}

// oneOffCost prices a single call made on a session's behalf, the way
// title generation is priced.
func (c *coordinator) oneOffCost(model Model, resp *fantasy.AgentResult) float64 {
	if resp == nil {
		return 0
	}
	return (&sessionAgent{cfg: c.cfg}).resultCost(model, resp)
}

// runMemoryExtraction asks the model for memory operations.
func runMemoryExtraction(ctx context.Context, model Model, systemPromptPrefix, sessionID, index, transcript string) (string, *fantasy.AgentResult, error) {
	maxTokens := int64(memoryExtractMaxOutput)
	if model.CatwalkCfg.CanReason() && model.CatwalkCfg.DefaultMaxTokens > maxTokens {
		maxTokens = model.CatwalkCfg.DefaultMaxTokens
	}
	agent := fantasy.NewAgent(
		model.Model,
		fantasy.WithSystemPrompt(memoryExtractPrompt),
		fantasy.WithMaxOutputTokens(maxTokens),
		fantasy.WithUserAgent(userAgent),
	)
	if index == "" {
		index = "(no memories saved yet)"
	}
	input := "<memory_index>\n" + index + "\n</memory_index>\n\n<conversation>\n" + transcript + "\n</conversation>"
	resp, err := agent.Stream(ctx, fantasy.AgentStreamCall{
		Prompt:  input,
		Headers: sessionHeaders(sessionID),
		PrepareStep: func(callCtx context.Context, opts fantasy.PrepareStepFunctionOptions) (context.Context, fantasy.PrepareStepResult, error) {
			prepared := fantasy.PrepareStepResult{Messages: opts.Messages}
			if systemPromptPrefix != "" {
				prepared.Messages = append([]fantasy.Message{fantasy.NewSystemMessage(systemPromptPrefix)}, prepared.Messages...)
			}
			return callCtx, prepared, nil
		},
	})
	if err != nil {
		return "", nil, err
	}
	return resp.Response.Content.Text(), resp, nil
}

// messagesAfter returns the messages after the one with ID watermark, or
// all of them when the watermark is empty or no longer present.
func messagesAfter(msgs []message.Message, watermark string) []message.Message {
	if watermark == "" {
		return msgs
	}
	for i, m := range msgs {
		if m.ID == watermark {
			return msgs[i+1:]
		}
	}
	return msgs
}

// messagesBeforeLastSummary returns the messages before the latest
// summary, all of which had settled when it was written.
func messagesBeforeLastSummary(msgs []message.Message) []message.Message {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].IsSummaryMessage {
			return msgs[:i]
		}
	}
	return msgs
}

// userTurnText returns what the user typed in a message, or "" for a
// message that is not a user turn: tool results, reports, bang commands,
// and generated continuations.
func userTurnText(m message.Message) string {
	if !m.IsPrompt() {
		return ""
	}
	content := m.Content()
	if content.Hidden {
		return ""
	}
	return strings.TrimSpace(content.Text)
}

func countUserTurns(msgs []message.Message) int {
	n := 0
	for _, m := range msgs {
		if userTurnText(m) != "" {
			n++
		}
	}
	return n
}

// memoryTranscript renders the conversation for extraction: what the user
// typed and what the assistant said, with tool calls reduced to their
// names. Tool results, reports, and summaries are left out, so text a tool
// fetched from a file or the web cannot turn into a durable memory.
func memoryTranscript(msgs []message.Message) string {
	var parts []string
	for _, m := range msgs {
		switch m.Role {
		case message.User:
			if text := userTurnText(m); text != "" {
				parts = append(parts, "User: "+sanitizeTranscript(text))
			}
		case message.Assistant:
			if m.IsSummaryMessage {
				continue
			}
			var b strings.Builder
			if text := strings.TrimSpace(m.Content().Text); text != "" {
				b.WriteString("Assistant: " + sanitizeTranscript(text))
			}
			if calls := m.ToolCalls(); len(calls) > 0 {
				names := make([]string, 0, len(calls))
				for _, call := range calls {
					names = append(names, call.Name)
				}
				if b.Len() > 0 {
					b.WriteString("\n")
				}
				b.WriteString("[Assistant used tools: " + strings.Join(names, ", ") + "]")
			}
			if b.Len() > 0 {
				parts = append(parts, b.String())
			}
		}
	}
	// Keep the most recent part when the conversation is long.
	out := strings.Join(parts, "\n\n")
	if len(out) > memoryTranscriptMaxBytes {
		cut := len(out) - memoryTranscriptMaxBytes
		if i := strings.Index(out[cut:], "\n\n"); i >= 0 {
			cut += i + 2
		}
		out = "[Earlier conversation omitted]\n\n" + out[cut:]
	}
	return out
}

// sanitizeTranscript keeps message text from closing the conversation
// block it is quoted in.
func sanitizeTranscript(s string) string {
	s = strings.ReplaceAll(s, "</conversation>", "</ conversation>")
	return strings.ReplaceAll(s, "<memory_index>", "< memory_index>")
}

// memoryOp is one change the extraction pass proposes.
type memoryOp struct {
	Op          string `json:"op"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Type        string `json:"type"`
	Body        string `json:"body"`
}

// parseMemoryOps reads the model's reply: a JSON array of operations,
// possibly wrapped in a code fence or in thinking tags.
func parseMemoryOps(text string) ([]memoryOp, error) {
	text = thinkTagRegex.ReplaceAllString(text, "")
	text = orphanThinkTagRegex.ReplaceAllString(text, "")
	start := strings.Index(text, "[")
	end := strings.LastIndex(text, "]")
	if start < 0 || end < start {
		if strings.TrimSpace(text) == "" {
			return nil, nil
		}
		return nil, errors.New("no JSON array in reply")
	}
	var ops []memoryOp
	if err := json.Unmarshal([]byte(text[start:end+1]), &ops); err != nil {
		return nil, err
	}
	return ops, nil
}

// applyMemoryOps validates and applies up to memoryExtractMaxOps
// operations, discarding invalid ones, and returns how many it applied.
// Automatic extraction never changes a memory the user wrote or edited.
func applyMemoryOps(store *memory.Store, ops []memoryOp, existing []memory.Memory) int {
	byName := make(map[string]memory.Memory, len(existing))
	for _, m := range existing {
		byName[m.Name] = m
	}
	applied := 0
	seen := make(map[string]bool)
	for i, op := range ops {
		if i >= memoryExtractMaxOps {
			slog.Warn("Discarding extra memory operations", "count", len(ops)-memoryExtractMaxOps)
			break
		}
		name := strings.TrimSpace(op.Name)
		if err := memory.ValidateName(name); err != nil || seen[name] {
			slog.Warn("Discarding memory operation", "op", op.Op, "name", name, "error", err)
			continue
		}
		seen[name] = true
		prior, exists := byName[name]
		if exists && prior.Source == memory.SourceUser {
			slog.Info("Leaving user-written memory to the user", "name", name)
			continue
		}
		switch op.Op {
		case "delete":
			if !exists {
				continue
			}
			if err := store.Delete(name); err != nil {
				slog.Warn("Failed to delete memory", "name", name, "error", err)
				continue
			}
		case "create", "update":
			_, _, err := store.Write(memory.Memory{
				Name:        name,
				Description: op.Description,
				Type:        memory.Type(strings.TrimSpace(op.Type)),
				Source:      memory.SourceAuto,
				Body:        op.Body,
			})
			if err != nil {
				slog.Warn("Discarding memory operation", "op", op.Op, "name", name, "error", err)
				continue
			}
		default:
			slog.Warn("Discarding memory operation", "op", op.Op, "name", name)
			continue
		}
		applied++
	}
	return applied
}
