package server

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/charmbracelet/crush/internal/app"
	"github.com/charmbracelet/crush/internal/memory"
	"github.com/charmbracelet/crush/internal/proto"
)

// handleMemoryError maps memory errors to statuses. A missing memory is
// 410, not 404: clients read a 404 on a workspace route as the workspace
// being gone.
func (c *controllerV1) handleMemoryError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, memory.ErrNotFound):
		jsonError(w, http.StatusGone, err.Error())
	case errors.Is(err, memory.ErrInvalid):
		jsonError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, app.ErrMemoryDisabled):
		jsonError(w, http.StatusConflict, err.Error())
	default:
		c.handleError(w, r, err)
	}
}

// handleGetWorkspaceMemories lists the workspace's personal memories.
func (c *controllerV1) handleGetWorkspaceMemories(w http.ResponseWriter, r *http.Request) {
	ms, err := c.backend.MemoryList(r.PathValue("id"))
	if err != nil {
		c.handleMemoryError(w, r, err)
		return
	}
	jsonEncode(w, proto.MemoriesFromDomain(ms))
}

// handleGetWorkspaceMemory returns one memory.
func (c *controllerV1) handleGetWorkspaceMemory(w http.ResponseWriter, r *http.Request) {
	m, err := c.backend.MemoryGet(r.PathValue("id"), r.PathValue("name"))
	if err != nil {
		c.handleMemoryError(w, r, err)
		return
	}
	jsonEncode(w, proto.MemoryFromDomain(m))
}

// handlePutWorkspaceMemory creates or replaces a memory on the user's
// behalf. The path names the memory; the body's name is ignored.
func (c *controllerV1) handlePutWorkspaceMemory(w http.ResponseWriter, r *http.Request) {
	var req proto.Memory
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		c.server.logError(r, "Failed to decode request", "error", err)
		jsonError(w, http.StatusBadRequest, "failed to decode request")
		return
	}
	m := req.ToDomain()
	m.Name = r.PathValue("name")
	stored, err := c.backend.MemoryWrite(r.PathValue("id"), m)
	if err != nil {
		c.handleMemoryError(w, r, err)
		return
	}
	jsonEncode(w, proto.MemoryFromDomain(stored))
}

// handleDeleteWorkspaceMemory removes a memory.
func (c *controllerV1) handleDeleteWorkspaceMemory(w http.ResponseWriter, r *http.Request) {
	if err := c.backend.MemoryDelete(r.PathValue("id"), r.PathValue("name")); err != nil {
		c.handleMemoryError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}
