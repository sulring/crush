package chat

import (
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/stretchr/testify/require"
)

// The describe_image header names the image and the vision model, and the
// body shows the question and the answer.
func TestDescribeImageRendersQuestionAndAnswer(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	item := NewToolMessageItem(&sty, "msg-1", message.ToolCall{
		ID:       "call-1",
		Name:     tools.DescribeImageToolName,
		Input:    `{"image":"att:m1:0","question":"What does the dialog say?"}`,
		Finished: true,
	}, &message.ToolResult{
		ToolCallID: "call-1",
		Content:    "It says **disk full**.",
		Metadata:   `{"image":"att:m1:0","model":"Probe Vision"}`,
	}, false, "/tmp")
	out := strings.Join(renderPlain(t, item), "\n")

	require.Contains(t, out, "Describe Image")
	require.Contains(t, out, "att:m1:0")
	require.Contains(t, out, "Probe Vision")
	require.Contains(t, out, "What does the dialog say?")
	require.Contains(t, out, "disk full")
}
