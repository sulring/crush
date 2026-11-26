package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"

	"github.com/charmbracelet/crush/internal/memory"
	"github.com/charmbracelet/crush/internal/proto"
)

// memoryStatus maps the statuses the memory endpoints use for their own
// errors back to the memory package's errors.
func memoryStatus(rsp *http.Response) error {
	err := checkStatus(rsp)
	if err == nil {
		return nil
	}
	switch rsp.StatusCode {
	case http.StatusGone:
		return fmt.Errorf("%w: %w", memory.ErrNotFound, err)
	case http.StatusBadRequest:
		return fmt.Errorf("%w: %w", memory.ErrInvalid, err)
	}
	return err
}

// MemoryList lists the workspace's personal memories.
func (c *Client) MemoryList(ctx context.Context, id string) ([]proto.Memory, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/memories", id), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to list memories: %w", err)
	}
	defer rsp.Body.Close()
	if err := memoryStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to list memories: %w", err)
	}
	var ms []proto.Memory
	if err := json.NewDecoder(rsp.Body).Decode(&ms); err != nil {
		return nil, fmt.Errorf("failed to decode memories: %w", err)
	}
	return ms, nil
}

// MemoryGet returns one memory.
func (c *Client) MemoryGet(ctx context.Context, id, name string) (proto.Memory, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/memories/%s", id, url.PathEscape(name)), nil, nil)
	if err != nil {
		return proto.Memory{}, fmt.Errorf("failed to get memory: %w", err)
	}
	defer rsp.Body.Close()
	if err := memoryStatus(rsp); err != nil {
		return proto.Memory{}, fmt.Errorf("failed to get memory: %w", err)
	}
	var m proto.Memory
	if err := json.NewDecoder(rsp.Body).Decode(&m); err != nil {
		return proto.Memory{}, fmt.Errorf("failed to decode memory: %w", err)
	}
	return m, nil
}

// MemoryWrite creates or replaces a memory on the user's behalf.
func (c *Client) MemoryWrite(ctx context.Context, id string, m proto.Memory) (proto.Memory, error) {
	rsp, err := c.put(ctx, fmt.Sprintf("/workspaces/%s/memories/%s", id, url.PathEscape(m.Name)), nil,
		jsonBody(m), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return proto.Memory{}, fmt.Errorf("failed to write memory: %w", err)
	}
	defer rsp.Body.Close()
	if err := memoryStatus(rsp); err != nil {
		return proto.Memory{}, fmt.Errorf("failed to write memory: %w", err)
	}
	var stored proto.Memory
	if err := json.NewDecoder(rsp.Body).Decode(&stored); err != nil {
		return proto.Memory{}, fmt.Errorf("failed to decode memory: %w", err)
	}
	return stored, nil
}

// MemoryDelete removes a memory.
func (c *Client) MemoryDelete(ctx context.Context, id, name string) error {
	rsp, err := c.delete(ctx, fmt.Sprintf("/workspaces/%s/memories/%s", id, url.PathEscape(name)), nil, nil)
	if err != nil {
		return fmt.Errorf("failed to delete memory: %w", err)
	}
	defer rsp.Body.Close()
	if err := memoryStatus(rsp); err != nil {
		return fmt.Errorf("failed to delete memory: %w", err)
	}
	return nil
}
