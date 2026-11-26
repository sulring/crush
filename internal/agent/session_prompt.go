package agent

import (
	"context"
	"strings"
)

// sessionPrompt is a session's system prompt snapshot and the inputs it
// was built from.
type sessionPrompt struct {
	key    string
	prompt string
}

// sessionPromptKey keys a snapshot by session and main agent, so plan and
// coder mode each keep their own snapshot within a session.
func sessionPromptKey(sessionID, agentName string) string {
	return sessionID + "\x00" + agentName
}

// sessionSystemPrompt returns the system prompt a session's turn runs
// with. The first turn of a session builds it; later turns reuse the
// snapshot as long as the model and the skill toggles are unchanged.
//
// Reusing the snapshot keeps the prompt byte-identical for the whole
// session, so the provider's prompt cache keeps hitting. In particular a
// memory saved mid-session does not rebuild the prompt: the model already
// saw the write in its tool result, and the new index appears in the next
// session or after the conversation is summarized. It also keeps the
// environment block (date, git status) from changing under the cache
// when several sessions share one agent.
//
// An empty prompt means the agent's shared system prompt applies.
func (c *coordinator) sessionSystemPrompt(ctx context.Context, agent SessionAgent, agentName, sessionID string) (string, error) {
	if sessionID == "" {
		return "", nil
	}
	p, ok := c.prompts[agentName]
	if !ok {
		return "", nil
	}
	model := agent.Model().Model
	if model == nil {
		return "", nil
	}
	key := model.Provider() + "/" + model.Model() + "\x00" + c.skillToggleKey(ctx)
	mapKey := sessionPromptKey(sessionID, agentName)

	c.skillKeysMu.Lock()
	defer c.skillKeysMu.Unlock()
	if sp, ok := c.sessionPrompts[mapKey]; ok && sp.key == key {
		return sp.prompt, nil
	}
	systemPrompt, err := p.Build(ctx, model.Provider(), model.Model(), c.cfg)
	if err != nil {
		return "", err
	}
	if c.sessionPrompts == nil {
		c.sessionPrompts = make(map[string]sessionPrompt)
	}
	c.sessionPrompts[mapKey] = sessionPrompt{key: key, prompt: systemPrompt}
	return systemPrompt, nil
}

// forgetSessionPrompts drops a session's prompt snapshots so its next turn
// builds a fresh one, picking up memories saved since. Summarization calls
// it: the conversation restarts from the summary there, so the prompt
// cache is cold anyway.
func (c *coordinator) forgetSessionPrompts(sessionID string) {
	prefix := sessionID + "\x00"
	c.skillKeysMu.Lock()
	defer c.skillKeysMu.Unlock()
	for k := range c.sessionPrompts {
		if strings.HasPrefix(k, prefix) {
			delete(c.sessionPrompts, k)
		}
	}
}
