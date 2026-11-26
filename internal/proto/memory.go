package proto

import (
	"time"

	"github.com/charmbracelet/crush/internal/memory"
)

// Memory is the wire form of a personal memory.
type Memory struct {
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Type        string    `json:"type"`
	Source      string    `json:"source"`
	Created     time.Time `json:"created,omitzero"`
	Updated     time.Time `json:"updated,omitzero"`
	Body        string    `json:"body"`
}

// MemoryFromDomain converts a memory to its wire form.
func MemoryFromDomain(m memory.Memory) Memory {
	return Memory{
		Name:        m.Name,
		Description: m.Description,
		Type:        string(m.Type),
		Source:      string(m.Source),
		Created:     m.Created,
		Updated:     m.Updated,
		Body:        m.Body,
	}
}

// MemoriesFromDomain converts memories to their wire form.
func MemoriesFromDomain(ms []memory.Memory) []Memory {
	out := make([]Memory, 0, len(ms))
	for _, m := range ms {
		out = append(out, MemoryFromDomain(m))
	}
	return out
}

// ToDomain converts a wire memory back to the domain type.
func (m Memory) ToDomain() memory.Memory {
	return memory.Memory{
		Name:        m.Name,
		Description: m.Description,
		Type:        memory.Type(m.Type),
		Source:      memory.Source(m.Source),
		Created:     m.Created,
		Updated:     m.Updated,
		Body:        m.Body,
	}
}
