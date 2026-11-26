package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/charmbracelet/crush/internal/app"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/shell"
)

// handleJobError maps job errors to statuses. A missing job is 410, not
// 404: clients read a 404 on a workspace route as the workspace being gone.
func (c *controllerV1) handleJobError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, app.ErrJobNotFound):
		jsonError(w, http.StatusGone, err.Error())
	case errors.Is(err, shell.ErrJobFinished):
		jsonError(w, http.StatusConflict, err.Error())
	default:
		c.handleError(w, r, err)
	}
}

// handleGetWorkspaceJobs lists the workspace's background jobs.
func (c *controllerV1) handleGetWorkspaceJobs(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	jobs, err := c.backend.JobsList(id, r.URL.Query().Get("session_id"))
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, proto.JobInfosFromShell(jobs))
}

// handleGetWorkspaceJobOutput returns a background job's output.
func (c *controllerV1) handleGetWorkspaceJobOutput(w http.ResponseWriter, r *http.Request) {
	id, jobID := r.PathValue("id"), r.PathValue("job_id")
	tail := 0
	if raw := r.URL.Query().Get("tail"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			jsonError(w, http.StatusBadRequest, "tail must be a non-negative integer")
			return
		}
		tail = n
	}
	out, err := c.backend.JobOutput(id, jobID, tail)
	if err != nil {
		c.handleJobError(w, r, err)
		return
	}
	jsonEncode(w, proto.JobOutputFromShell(out))
}

// handlePostWorkspaceJobKill stops a background job.
func (c *controllerV1) handlePostWorkspaceJobKill(w http.ResponseWriter, r *http.Request) {
	id, jobID := r.PathValue("id"), r.PathValue("job_id")
	if err := c.backend.JobKill(r.Context(), id, jobID); err != nil {
		c.handleJobError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handlePostWorkspaceJobNotify turns a background job's exit report on or
// off.
func (c *controllerV1) handlePostWorkspaceJobNotify(w http.ResponseWriter, r *http.Request) {
	id, jobID := r.PathValue("id"), r.PathValue("job_id")
	var req proto.JobNotifyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		c.server.logError(r, "Failed to decode request", "error", err)
		jsonError(w, http.StatusBadRequest, "failed to decode request")
		return
	}
	if err := c.backend.JobSetNotify(id, jobID, req.Notify); err != nil {
		c.handleJobError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}
