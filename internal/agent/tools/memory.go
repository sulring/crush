package tools

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"strings"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/memory"
)

//go:embed memory.md
var memoryDescription string

const MemoryToolName = "memory"

// Memory tool actions.
const (
	MemoryActionView   = "view"
	MemoryActionWrite  = "write"
	MemoryActionDelete = "delete"
)

type MemoryParams struct {
	Action      string `json:"action" description:"One of: view, write, delete"`
	Name        string `json:"name" description:"The memory's name: a short lowercase kebab-case slug, such as prefers-table-tests"`
	Description string `json:"description,omitempty" description:"For write: one line saying what the memory is about; it appears in the index"`
	Type        string `json:"type,omitempty" description:"For write: user, feedback, project, or reference"`
	Body        string `json:"body,omitempty" description:"For write: the memory itself. For feedback and project memories, add **Why:** and **How to apply:** lines"`
}

// MemoryResponseMetadata tells the transcript what the tool did.
type MemoryResponseMetadata struct {
	Action      string `json:"action"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Type        string `json:"type,omitempty"`
	// Created is true when a write added a new memory rather than
	// updating one.
	Created bool `json:"created,omitempty"`
}

// NewMemoryTool returns the tool the agent reads and writes its personal
// memory with. The store lives outside the repository and belongs to the
// user, so no permission is asked; every change shows in the transcript.
func NewMemoryTool(store *memory.Store) fantasy.AgentTool {
	return fantasy.NewAgentTool(
		MemoryToolName,
		memoryDescription,
		func(ctx context.Context, params MemoryParams, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			name := strings.TrimSpace(params.Name)
			meta := MemoryResponseMetadata{Action: params.Action, Name: name}
			switch params.Action {
			case MemoryActionView:
				m, err := store.Get(name)
				if err != nil {
					return memoryError(err), nil
				}
				meta.Description = m.Description
				meta.Type = string(m.Type)
				text := fmt.Sprintf("name: %s\ndescription: %s\ntype: %s\nsource: %s\nupdated: %s\n\n%s",
					m.Name, m.Description, m.Type, m.Source, m.Updated.Format("2006-01-02"), m.Body)
				return fantasy.WithResponseMetadata(fantasy.NewTextResponse(text), meta), nil

			case MemoryActionWrite:
				stored, created, err := store.Write(memory.Memory{
					Name:        name,
					Description: params.Description,
					Type:        memory.Type(strings.TrimSpace(params.Type)),
					Source:      memory.SourceAgent,
					Body:        params.Body,
				})
				if err != nil {
					return memoryError(err), nil
				}
				meta.Description = stored.Description
				meta.Type = string(stored.Type)
				meta.Created = created
				verb := "Updated"
				if created {
					verb = "Saved"
				}
				return fantasy.WithResponseMetadata(
					fantasy.NewTextResponse(fmt.Sprintf("%s memory %q.", verb, stored.Name)), meta), nil

			case MemoryActionDelete:
				if err := store.Delete(name); err != nil {
					return memoryError(err), nil
				}
				return fantasy.WithResponseMetadata(
					fantasy.NewTextResponse(fmt.Sprintf("Deleted memory %q.", name)), meta), nil

			default:
				return fantasy.NewTextErrorResponse(fmt.Sprintf("Unknown action %q; use view, write, or delete.", params.Action)), nil
			}
		},
	)
}

// memoryError turns store errors the model can fix into error responses.
func memoryError(err error) fantasy.ToolResponse {
	if errors.Is(err, memory.ErrNotFound) {
		return fantasy.NewTextErrorResponse(err.Error() + "; the index in the system prompt lists the saved memories.")
	}
	return fantasy.NewTextErrorResponse(err.Error())
}
