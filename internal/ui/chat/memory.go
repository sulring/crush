package chat

import (
	"encoding/json"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/styles"
)

// MemoryToolMessageItem is a message item that represents a memory tool
// call.
type MemoryToolMessageItem struct {
	*baseToolMessageItem
}

var _ ToolMessageItem = (*MemoryToolMessageItem)(nil)

// NewMemoryToolMessageItem creates a new [MemoryToolMessageItem].
func NewMemoryToolMessageItem(
	sty *styles.Styles,
	toolCall message.ToolCall,
	result *message.ToolResult,
	canceled bool,
) ToolMessageItem {
	return newBaseToolMessageItem(sty, toolCall, result, &MemoryToolRenderContext{}, canceled)
}

// MemoryToolRenderContext renders memory tool messages: the header says
// what happened to which memory ("Memory · saved prefers-table-tests"),
// and a write shows the memory it stored.
type MemoryToolRenderContext struct{}

// memoryActionVerb describes a memory tool call in the past tense once it
// finished, or as an intent while it runs.
func memoryActionVerb(params tools.MemoryParams, meta *tools.MemoryResponseMetadata, done bool) string {
	switch params.Action {
	case tools.MemoryActionView:
		if done {
			return "read"
		}
		return "reading"
	case tools.MemoryActionWrite:
		switch {
		case !done:
			return "saving"
		case meta != nil && !meta.Created:
			return "updated"
		default:
			return "saved"
		}
	case tools.MemoryActionDelete:
		if done {
			return "deleted"
		}
		return "deleting"
	}
	return params.Action
}

// RenderTool implements the [ToolRenderer] interface.
func (r *MemoryToolRenderContext) RenderTool(sty *styles.Styles, width int, opts *ToolRenderOpts) string {
	cappedWidth := cappedMessageWidth(width)
	if opts.IsStreamingInput() {
		return pendingTool(sty, "Memory", opts.Anim, opts.Compact)
	}

	var params tools.MemoryParams
	_ = json.Unmarshal([]byte(opts.ToolCall.Input), &params)

	var meta *tools.MemoryResponseMetadata
	if opts.HasResult() && opts.Result.Metadata != "" {
		var m tools.MemoryResponseMetadata
		if err := json.Unmarshal([]byte(opts.Result.Metadata), &m); err == nil {
			meta = &m
		}
	}
	done := opts.HasResult() && !opts.Result.IsError

	var toolParams []string
	if params.Name != "" {
		toolParams = append(toolParams, memoryActionVerb(params, meta, done)+" "+params.Name)
	}

	header := toolHeader(sty, opts.Status, "Memory", cappedWidth, opts, toolParams...)
	if opts.Compact {
		return header
	}

	if earlyState, ok := toolEarlyStateContent(sty, opts, cappedWidth); ok {
		return joinToolParts(header, earlyState)
	}

	// Show what a write stored, so the user sees every memory the agent
	// keeps; reads and deletes need only the header.
	if params.Action != tools.MemoryActionWrite || params.Body == "" {
		return header
	}
	content := params.Body
	if params.Description != "" {
		content = "*" + params.Description + "*\n\n" + content
	}
	bodyWidth := cappedWidth - toolBodyLeftPaddingTotal
	body := sty.Tool.Body.Render(toolOutputMarkdownContent(sty, content, bodyWidth, opts.ExpandedContent))
	return joinToolParts(header, body)
}
