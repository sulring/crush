package backend

import "github.com/charmbracelet/crush/internal/memory"

// MemoryList lists a workspace's personal memories.
func (b *Backend) MemoryList(workspaceID string) ([]memory.Memory, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	return ws.MemoryList()
}

// MemoryGet returns one of a workspace's memories.
func (b *Backend) MemoryGet(workspaceID, name string) (memory.Memory, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return memory.Memory{}, err
	}
	return ws.MemoryGet(name)
}

// MemoryWrite creates or replaces a workspace memory on the user's behalf.
func (b *Backend) MemoryWrite(workspaceID string, m memory.Memory) (memory.Memory, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return memory.Memory{}, err
	}
	return ws.MemoryWrite(m)
}

// MemoryDelete removes a workspace memory.
func (b *Backend) MemoryDelete(workspaceID, name string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	return ws.MemoryDelete(name)
}
