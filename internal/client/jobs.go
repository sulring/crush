package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/charmbracelet/crush/internal/proto"
)

// JobsList lists the workspace's background jobs; a non-empty sessionID
// keeps only that session's jobs.
func (c *Client) JobsList(ctx context.Context, id, sessionID string) ([]proto.JobInfo, error) {
	var query url.Values
	if sessionID != "" {
		query = url.Values{"session_id": []string{sessionID}}
	}
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/jobs", id), query, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to list jobs: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to list jobs: %w", err)
	}
	var jobs []proto.JobInfo
	if err := json.NewDecoder(rsp.Body).Decode(&jobs); err != nil {
		return nil, fmt.Errorf("failed to decode jobs: %w", err)
	}
	return jobs, nil
}

// JobOutput returns a background job's snapshot and output; tailBytes > 0
// keeps only the end of each stream.
func (c *Client) JobOutput(ctx context.Context, id, jobID string, tailBytes int) (proto.JobOutput, error) {
	query := url.Values{"tail": []string{strconv.Itoa(max(tailBytes, 0))}}
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/jobs/%s/output", id, url.PathEscape(jobID)), query, nil)
	if err != nil {
		return proto.JobOutput{}, fmt.Errorf("failed to get job output: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return proto.JobOutput{}, fmt.Errorf("failed to get job output: %w", err)
	}
	var out proto.JobOutput
	if err := json.NewDecoder(rsp.Body).Decode(&out); err != nil {
		return proto.JobOutput{}, fmt.Errorf("failed to decode job output: %w", err)
	}
	return out, nil
}

// JobKill stops a background job on the user's behalf.
func (c *Client) JobKill(ctx context.Context, id, jobID string) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/jobs/%s/kill", id, url.PathEscape(jobID)), nil, nil, nil)
	if err != nil {
		return fmt.Errorf("failed to kill job: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to kill job: %w", err)
	}
	return nil
}

// JobSetNotify turns a background job's exit report on or off.
func (c *Client) JobSetNotify(ctx context.Context, id, jobID string, notify bool) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/jobs/%s/notify", id, url.PathEscape(jobID)), nil,
		jsonBody(proto.JobNotifyRequest{Notify: notify}),
		http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to set job notify: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to set job notify: %w", err)
	}
	return nil
}
