package agent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
)

// pngBytes is a minimal PNG header, enough for content sniffing.
var pngBytes = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")

// recordingModel records every call and answers each with a fixed text.
type recordingModel struct {
	mu     sync.Mutex
	calls  []fantasy.Call
	answer string
	usage  fantasy.Usage
}

func (m *recordingModel) Provider() string { return "fake" }
func (m *recordingModel) Model() string    { return "recording" }

func (m *recordingModel) Generate(context.Context, fantasy.Call) (*fantasy.Response, error) {
	return nil, errors.New("not implemented")
}

func (m *recordingModel) Stream(_ context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	m.mu.Lock()
	call.Prompt = cloneFantasyMessages(call.Prompt)
	m.calls = append(m.calls, call)
	m.mu.Unlock()
	return func(yield func(fantasy.StreamPart) bool) {
		yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "t"})
		yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "t", Delta: m.answer})
		yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "t"})
		yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop, Usage: m.usage})
	}, nil
}

func (m *recordingModel) GenerateObject(context.Context, fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
	return nil, errors.New("not implemented")
}

func (m *recordingModel) StreamObject(context.Context, fantasy.ObjectCall) (fantasy.ObjectStreamResponse, error) {
	return nil, errors.New("not implemented")
}

func (m *recordingModel) recorded() []fantasy.Call {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]fantasy.Call(nil), m.calls...)
}

// textOf joins the text parts of a message.
func textOf(msg fantasy.Message) string {
	var sb strings.Builder
	for _, part := range msg.Content {
		if tp, ok := fantasy.AsMessagePart[fantasy.TextPart](part); ok {
			sb.WriteString(tp.Text)
		}
	}
	return sb.String()
}

func fileParts(msg fantasy.Message) []fantasy.FilePart {
	var files []fantasy.FilePart
	for _, part := range msg.Content {
		if fp, ok := fantasy.AsMessagePart[fantasy.FilePart](part); ok {
			files = append(files, fp)
		}
	}
	return files
}

func TestPreparePromptImagePlaceholders(t *testing.T) {
	env := testEnv(t)
	agent := testSessionAgent(env, nil, nil, "").(*sessionAgent)
	ctx := t.Context()
	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)
	stored, err := env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role: message.User,
		Parts: []message.ContentPart{
			message.TextContent{Text: "look at [PASTED IMAGE #1]"},
			message.BinaryContent{Path: "PASTED IMAGE #1", MIMEType: "image/png", Data: pngBytes},
			message.BinaryContent{Path: "notes.txt", MIMEType: "text/plain", Data: []byte("notes")},
			message.BinaryContent{Path: "/tmp/shot.jpg", MIMEType: "image/jpeg", Data: []byte("jpeg")},
		},
	})
	require.NoError(t, err)
	msgs, err := env.messages.List(ctx, sess.ID)
	require.NoError(t, err)
	newImage := message.Attachment{FileName: "PASTED IMAGE #2", FilePath: "PASTED IMAGE #2", MimeType: "image/png", Content: pngBytes}

	t.Run("describe replaces images with placeholders", func(t *testing.T) {
		media := promptMedia{describe: true}
		history, files := agent.preparePrompt(msgs, media, newImage)
		require.Empty(t, files)
		user := history[len(history)-1]
		require.Empty(t, fileParts(user))
		text := textOf(user)
		require.Contains(t, text, "look at [PASTED IMAGE #1]")
		require.Contains(t, text, tools.ImagePlaceholder("PASTED IMAGE #1", "att:"+stored.ID+":0"))
		require.Contains(t, text, tools.ImagePlaceholder("/tmp/shot.jpg", "att:"+stored.ID+":2"))
		require.NotContains(t, text, ":1\"", "the text attachment gets no placeholder")

		placeholders := attachmentPlaceholders("new-msg", []message.Attachment{newImage}, media)
		require.Contains(t, placeholders, `image="att:new-msg:0"`)
		require.Contains(t, placeholders, "PASTED IMAGE #2")
	})

	t.Run("without a vision slot images are dropped", func(t *testing.T) {
		history, files := agent.preparePrompt(msgs, promptMedia{}, newImage)
		require.Empty(t, files)
		user := history[len(history)-1]
		require.Empty(t, fileParts(user))
		require.NotContains(t, textOf(user), tools.DescribeImageToolName)
		require.Empty(t, attachmentPlaceholders("new-msg", []message.Attachment{newImage}, promptMedia{}))
	})

	t.Run("a vision model gets the images", func(t *testing.T) {
		media := promptMedia{images: true, describe: true}
		history, files := agent.preparePrompt(msgs, media, newImage)
		require.Len(t, files, 1)
		user := history[len(history)-1]
		require.Len(t, fileParts(user), 2)
		require.NotContains(t, textOf(user), tools.DescribeImageToolName)
		require.Empty(t, attachmentPlaceholders("new-msg", []message.Attachment{newImage}, media))
	})
}

func TestWorkaroundMediaDescribePlaceholder(t *testing.T) {
	env := testEnv(t)
	agent := testSessionAgent(env, nil, nil, "").(*sessionAgent)
	messages := []fantasy.Message{{
		Role: fantasy.MessageRoleTool,
		Content: []fantasy.MessagePart{fantasy.ToolResultPart{
			ToolCallID: "call_1",
			Output: fantasy.ToolResultOutputContentMedia{
				Data:      base64.StdEncoding.EncodeToString(pngBytes),
				MediaType: "image/png",
			},
		}},
	}}

	// Anthropic used to pass media through even to a model without vision.
	for _, provider := range []string{"openai", string(catwalk.InferenceProviderAnthropic)} {
		model := Model{ModelCfg: config.SelectedModel{Provider: provider}}
		result := agent.workaroundProviderMediaLimitations(cloneFantasyMessages(messages), model, true)
		require.Len(t, result, 1, provider)
		tr, ok := fantasy.AsMessagePart[fantasy.ToolResultPart](result[0].Content[0])
		require.True(t, ok)
		text, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentText](tr.Output)
		require.True(t, ok, provider)
		require.Contains(t, text.Text, `image="tool:call_1"`, provider)
	}
}

// visionTestCoordinator returns a coordinator whose vision slot is served by
// a recording model.
func visionTestCoordinator(t *testing.T) (*coordinator, fakeEnv, *recordingModel) {
	t.Helper()
	c, env := newOverrideTestCoordinator(t)
	probe := &recordingModel{
		answer: "A red error dialog that says: disk full.",
		usage:  fantasy.Usage{InputTokens: 1000, OutputTokens: 100},
	}
	m := c.models.Get()
	m.optional = map[config.SelectedModelType]Model{
		config.SelectedModelTypeVision: {
			Model:      probe,
			ModelCfg:   config.SelectedModel{Provider: "mock", Model: "mock-thinker"},
			CatwalkCfg: catwalk.Model{ID: "mock-thinker", Name: "Probe Vision", Pricing: catwalk.Pricing{Input: 1000}},
		},
	}
	c.models.Set(m)
	return c, env, probe
}

func runDescribeImage(t *testing.T, c *coordinator, sessionID string, params tools.DescribeImageParams) fantasy.ToolResponse {
	t.Helper()
	input, err := json.Marshal(params)
	require.NoError(t, err)
	ctx := context.WithValue(t.Context(), tools.SessionIDContextKey, sessionID)
	resp, err := c.describeImageTool().Run(ctx, fantasy.ToolCall{ID: "describe-1", Name: tools.DescribeImageToolName, Input: string(input)})
	require.NoError(t, err)
	return resp
}

func TestDescribeImageToolSendsOnlyImageAndQuestion(t *testing.T) {
	c, env, probe := visionTestCoordinator(t)
	ctx := t.Context()
	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)
	stored, err := env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role: message.User,
		Parts: []message.ContentPart{
			message.TextContent{Text: "SECRET SESSION CONTEXT"},
			message.BinaryContent{Path: "PASTED IMAGE #1", MIMEType: "image/png", Data: pngBytes},
		},
	})
	require.NoError(t, err)

	resp := runDescribeImage(t, c, sess.ID, tools.DescribeImageParams{
		Image:    tools.AttachmentImageRef(stored.ID, 0),
		Question: "What does the dialog say?",
	})
	require.False(t, resp.IsError, resp.Content)
	require.Equal(t, "A red error dialog that says: disk full.", resp.Content)
	var meta tools.DescribeImageResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
	require.Equal(t, "Probe Vision", meta.Model)

	calls := probe.recorded()
	require.Len(t, calls, 1)
	call := calls[0]
	require.Empty(t, call.Tools, "the vision model gets no tools")
	require.Len(t, call.Prompt, 2, "system prompt and one user message, nothing else")
	require.Equal(t, fantasy.MessageRoleSystem, call.Prompt[0].Role)
	require.Equal(t, describeImageSystemPrompt, textOf(call.Prompt[0]))
	require.Equal(t, fantasy.MessageRoleUser, call.Prompt[1].Role)
	require.Equal(t, "What does the dialog say?", textOf(call.Prompt[1]))
	files := fileParts(call.Prompt[1])
	require.Len(t, files, 1)
	require.Equal(t, pngBytes, files[0].Data)
	require.Equal(t, "image/png", files[0].MediaType)
	for _, msg := range call.Prompt {
		require.NotContains(t, textOf(msg), "SECRET SESSION CONTEXT")
	}

	// The call is billed to the session.
	updated, err := env.sessions.Get(ctx, sess.ID)
	require.NoError(t, err)
	require.InDelta(t, 1.0, updated.Cost, 1e-9)
}

func TestDescribeImageToolResolvesReferences(t *testing.T) {
	c, env, probe := visionTestCoordinator(t)
	ctx := t.Context()
	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)

	lastImage := func() []byte {
		calls := probe.recorded()
		require.NotEmpty(t, calls)
		files := fileParts(calls[len(calls)-1].Prompt[1])
		require.Len(t, files, 1)
		return files[0].Data
	}

	t.Run("file in the working directory", func(t *testing.T) {
		require.NoError(t, os.WriteFile(filepath.Join(env.workingDir, "shot.png"), pngBytes, 0o644))
		resp := runDescribeImage(t, c, sess.ID, tools.DescribeImageParams{Image: "shot.png", Question: "What is it?"})
		require.False(t, resp.IsError, resp.Content)
		require.Equal(t, pngBytes, lastImage())
	})

	t.Run("file that is not an image", func(t *testing.T) {
		require.NoError(t, os.WriteFile(filepath.Join(env.workingDir, "notes.png"), []byte("plain text"), 0o644))
		resp := runDescribeImage(t, c, sess.ID, tools.DescribeImageParams{Image: "notes.png", Question: "What is it?"})
		require.True(t, resp.IsError)
		require.Contains(t, resp.Content, "not a supported image")
	})

	t.Run("tool result media", func(t *testing.T) {
		_, err := env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
			Role: message.Tool,
			Parts: []message.ContentPart{message.ToolResult{
				ToolCallID: "mcp-call",
				Name:       "mcp_browser_screenshot",
				Data:       base64.StdEncoding.EncodeToString(pngBytes),
				MIMEType:   "image/png",
			}},
		})
		require.NoError(t, err)
		resp := runDescribeImage(t, c, sess.ID, tools.DescribeImageParams{Image: tools.ToolImageRef("mcp-call"), Question: "What is it?"})
		require.False(t, resp.IsError, resp.Content)
		require.Equal(t, pngBytes, lastImage())
	})

	t.Run("attachment of another session is refused", func(t *testing.T) {
		other, err := env.sessions.Create(ctx, "other")
		require.NoError(t, err)
		stored, err := env.messages.Create(ctx, other.ID, message.CreateMessageParams{
			Role:  message.User,
			Parts: []message.ContentPart{message.BinaryContent{Path: "x.png", MIMEType: "image/png", Data: pngBytes}},
		})
		require.NoError(t, err)
		before := len(probe.recorded())
		resp := runDescribeImage(t, c, sess.ID, tools.DescribeImageParams{Image: tools.AttachmentImageRef(stored.ID, 0), Question: "What is it?"})
		require.True(t, resp.IsError)
		require.Contains(t, resp.Content, "does not belong to this session")
		require.Len(t, probe.recorded(), before, "the vision model is not called")
	})

	t.Run("a subagent can see its parent's attachments", func(t *testing.T) {
		stored, err := env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
			Role:  message.User,
			Parts: []message.ContentPart{message.BinaryContent{Path: "x.png", MIMEType: "image/png", Data: pngBytes}},
		})
		require.NoError(t, err)
		child, err := env.sessions.CreateTaskSession(ctx, "child-call", sess.ID, "Task")
		require.NoError(t, err)
		resp := runDescribeImage(t, c, child.ID, tools.DescribeImageParams{Image: tools.AttachmentImageRef(stored.ID, 0), Question: "What is it?"})
		require.False(t, resp.IsError, resp.Content)
	})

	t.Run("malformed and out of range references", func(t *testing.T) {
		resp := runDescribeImage(t, c, sess.ID, tools.DescribeImageParams{Image: "att:nope", Question: "What is it?"})
		require.True(t, resp.IsError)
		require.Contains(t, resp.Content, "malformed")
		resp = runDescribeImage(t, c, sess.ID, tools.DescribeImageParams{Image: "x.png"})
		require.True(t, resp.IsError)
		require.Contains(t, resp.Content, "question is required")
	})
}

func TestDescribeImageToolRegistration(t *testing.T) {
	toolNames := func(t *testing.T, c *coordinator, allowed []string, vision bool) []string {
		t.Helper()
		agentCfg := config.Agent{ID: "test", AllowedTools: allowed}
		model := func() Model {
			return Model{CatwalkCfg: catwalk.Model{Capabilities: catwalk.Capabilities{Vision: vision}}}
		}
		built, err := c.buildTools(t.Context(), agentCfg, false, model)
		require.NoError(t, err)
		var names []string
		for _, tool := range built {
			names = append(names, tool.Info().Name)
		}
		return names
	}
	allowed := []string{tools.DescribeImageToolName, tools.ViewToolName}

	t.Run("without a vision slot", func(t *testing.T) {
		c, _ := newOverrideTestCoordinator(t)
		require.NotContains(t, toolNames(t, c, allowed, false), tools.DescribeImageToolName)
		require.NotContains(t, c.effectiveToolNames(config.Agent{AllowedTools: allowed}, false), tools.DescribeImageToolName)
	})

	t.Run("with a vision slot", func(t *testing.T) {
		c, _, _ := visionTestCoordinator(t)
		require.Contains(t, toolNames(t, c, allowed, false), tools.DescribeImageToolName)
		require.NotContains(t, toolNames(t, c, allowed, true), tools.DescribeImageToolName,
			"a model with vision sees images itself")
		require.NotContains(t, toolNames(t, c, []string{tools.ViewToolName}, false), tools.DescribeImageToolName,
			"disabled_tools still applies")
	})
}

// A turn on a model without vision shows the new attachment as a
// placeholder naming the stored message, and sends no image.
func TestRunShowsAttachmentPlaceholder(t *testing.T) {
	env := testEnv(t)
	main := &recordingModel{answer: "ok"}
	describeStub := fantasy.NewAgentTool(tools.DescribeImageToolName, "stub",
		func(context.Context, tools.DescribeImageParams, fantasy.ToolCall) (fantasy.ToolResponse, error) {
			return fantasy.NewTextResponse(""), nil
		})
	small := &recordingModel{answer: "Title"}
	agent := testSessionAgent(env, main, small, "system", describeStub)
	ctx := t.Context()
	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)

	_, err = agent.Run(ctx, SessionAgentCall{
		SessionID:       sess.ID,
		Prompt:          "what is in [PASTED IMAGE #1]?",
		MaxOutputTokens: 100,
		Attachments: []message.Attachment{{
			FilePath: "PASTED IMAGE #1", FileName: "PASTED IMAGE #1", MimeType: "image/png", Content: pngBytes,
		}},
	})
	require.NoError(t, err)

	msgs, err := env.messages.List(ctx, sess.ID)
	require.NoError(t, err)
	var userID string
	for _, m := range msgs {
		if m.Role == message.User {
			userID = m.ID
		}
	}
	require.NotEmpty(t, userID)

	calls := main.recorded()
	require.NotEmpty(t, calls)
	last := calls[0].Prompt[len(calls[0].Prompt)-1]
	require.Equal(t, fantasy.MessageRoleUser, last.Role)
	require.Empty(t, fileParts(last))
	require.Contains(t, textOf(last), `image="att:`+userID+`:0"`)
}
