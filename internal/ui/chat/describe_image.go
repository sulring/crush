package chat

import (
	"encoding/json"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/styles"
)

// DescribeImageToolMessageItem is a message item that represents a
// describe_image tool call.
type DescribeImageToolMessageItem struct {
	*baseToolMessageItem
}

var _ ToolMessageItem = (*DescribeImageToolMessageItem)(nil)

// NewDescribeImageToolMessageItem creates a new
// [DescribeImageToolMessageItem].
func NewDescribeImageToolMessageItem(
	sty *styles.Styles,
	toolCall message.ToolCall,
	result *message.ToolResult,
	canceled bool,
) ToolMessageItem {
	return newBaseToolMessageItem(sty, toolCall, result, &DescribeImageToolRenderContext{}, canceled)
}

// DescribeImageToolRenderContext renders describe_image tool messages: the
// image reference and vision model in the header, the question below it,
// and the vision model's answer as markdown.
type DescribeImageToolRenderContext struct{}

// RenderTool implements the [ToolRenderer] interface.
func (d *DescribeImageToolRenderContext) RenderTool(sty *styles.Styles, width int, opts *ToolRenderOpts) string {
	const name = "Describe Image"
	cappedWidth := cappedMessageWidth(width)
	if opts.IsStreamingInput() {
		return pendingTool(sty, name, opts.Anim, opts.Compact)
	}

	var params tools.DescribeImageParams
	if err := json.Unmarshal([]byte(opts.ToolCall.Input), &params); err != nil {
		return toolErrorContent(sty, &message.ToolResult{Content: "Invalid parameters"}, cappedWidth)
	}

	toolParams := []string{params.Image}
	if opts.HasResult() {
		var meta tools.DescribeImageResponseMetadata
		if json.Unmarshal([]byte(opts.Result.Metadata), &meta) == nil && meta.Model != "" {
			toolParams = append(toolParams, "model", meta.Model)
		}
	}

	header := toolHeader(sty, opts.Status, name, cappedWidth, opts, toolParams...)
	if opts.Compact {
		return header
	}

	question := params.Question
	if !opts.ExpandedContent {
		question = strings.ReplaceAll(question, "\n", " ")
	}
	if question != "" {
		tag := sty.Tool.AgenticFetchPromptTag.Render("Question")
		tagWidth := lipgloss.Width(tag)
		remainingWidth := min(cappedWidth-tagWidth-3, maxTextWidth-tagWidth-3)
		header = lipgloss.JoinVertical(
			lipgloss.Left,
			header,
			"",
			lipgloss.JoinHorizontal(
				lipgloss.Left,
				tag,
				" ",
				sty.Tool.AgentPrompt.Width(remainingWidth).Render(question),
			),
		)
	}

	if earlyState, ok := toolEarlyStateContent(sty, opts, cappedWidth); ok {
		return joinToolParts(header, earlyState)
	}
	if opts.HasEmptyResult() {
		return header
	}

	body := toolOutputMarkdownContent(sty, opts.Result.Content, cappedWidth, opts.ExpandedContent)
	return joinToolParts(header, body)
}
