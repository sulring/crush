package app

import (
	"errors"

	"github.com/charmbracelet/crush/internal/memory"
)

// ErrMemoryDisabled is returned when options.memory.enabled is false.
var ErrMemoryDisabled = errors.New("memory is disabled")

// memoryStore returns the workspace's memory store. The agent and the
// app open the same directory, and the store's file lock keeps their
// writes apart.
func (app *App) memoryStore() (*memory.Store, error) {
	store := memory.Open(app.config)
	if store == nil {
		return nil, ErrMemoryDisabled
	}
	return store, nil
}

// MemoryList lists the project's memories, most recently updated first.
func (app *App) MemoryList() ([]memory.Memory, error) {
	store, err := app.memoryStore()
	if err != nil {
		return nil, err
	}
	return store.List()
}

// MemoryGet returns one memory.
func (app *App) MemoryGet(name string) (memory.Memory, error) {
	store, err := app.memoryStore()
	if err != nil {
		return memory.Memory{}, err
	}
	return store.Get(name)
}

// MemoryWrite creates or replaces a memory on the user's behalf.
func (app *App) MemoryWrite(m memory.Memory) (memory.Memory, error) {
	store, err := app.memoryStore()
	if err != nil {
		return memory.Memory{}, err
	}
	m.Source = memory.SourceUser
	stored, _, err := store.Write(m)
	return stored, err
}

// MemoryDelete removes a memory.
func (app *App) MemoryDelete(name string) error {
	store, err := app.memoryStore()
	if err != nil {
		return err
	}
	return store.Delete(name)
}
