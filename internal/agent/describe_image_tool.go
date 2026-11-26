package agent

import (
	"context"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"charm.land/fantasy"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/filepathext"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
)

//go:embed templates/describe_image.md
var describeImageToolDescription string

// describeImageSystemPrompt is all the vision model is told. It never sees
// the session: only this prompt, the image, and the question asked.
const describeImageSystemPrompt = `You look at images for an AI coding assistant that cannot see them. You receive an image and a question about it.

Answer the question precisely, based only on what is visible in the image. Transcribe relevant text, code, error messages, and numbers exactly. Describe layout, colors, and positions when they matter to the question. If something is unclear, cut off, or not visible, say so instead of guessing. Be concise and do not address the user.`

// maxDescribeImageFileSize caps an image read from disk. Attachments and
// tool results were already accepted when they entered the session.
const maxDescribeImageFileSize = 10 * 1024 * 1024

// describeImageMaxSessionDepth bounds the walk up a session's parents when
// checking that a reference belongs to the caller's session tree.
const describeImageMaxSessionDepth = 8

// errVisionModelUnavailable is returned when the vision slot is unset or
// failed to build.
var errVisionModelUnavailable = errors.New("no vision model is configured")

// describeImageTool lets a model without vision ask the vision slot's model
// about an image. The vision model is called once, in isolation: it gets a
// fixed system prompt, the image, and the question, and none of the
// session's history, tools, or context.
func (c *coordinator) describeImageTool() fantasy.AgentTool {
	return fantasy.NewParallelAgentTool(
		tools.DescribeImageToolName,
		describeImageToolDescription,
		func(ctx context.Context, params tools.DescribeImageParams, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			params.Image = strings.TrimSpace(params.Image)
			params.Question = strings.TrimSpace(params.Question)
			if params.Image == "" {
				return fantasy.NewTextErrorResponse("image is required"), nil
			}
			if params.Question == "" {
				return fantasy.NewTextErrorResponse("question is required"), nil
			}
			sessionID := tools.GetSessionFromContext(ctx)
			if sessionID == "" {
				return fantasy.NewTextErrorResponse("session id missing from context"), nil
			}

			vision, ok := c.visionModel()
			if !ok {
				return fantasy.NewTextErrorResponse(errVisionModelUnavailable.Error()), nil
			}

			image, denied, err := c.resolveImage(ctx, sessionID, call.ID, params)
			if denied {
				return tools.NewPermissionDeniedResponse(), nil
			}
			if err != nil {
				return fantasy.NewTextErrorResponse(err.Error()), nil
			}

			answer, err := c.askVisionModel(ctx, sessionID, vision, params.Question, image)
			if err != nil {
				if ctx.Err() != nil {
					return fantasy.ToolResponse{}, ctx.Err()
				}
				return fantasy.NewTextErrorResponse(fmt.Sprintf("Vision model failed: %s", err)), nil
			}

			return fantasy.WithResponseMetadata(
				fantasy.NewTextResponse(answer),
				tools.DescribeImageResponseMetadata{
					Image: params.Image,
					Model: visionModelName(vision),
				},
			), nil
		},
	)
}

// needsDescribeImage reports whether an agent running on model should get
// the describe_image tool: the vision slot is set and the model itself
// cannot see images.
func (c *coordinator) needsDescribeImage(model func() Model) bool {
	if _, ok := c.visionModel(); !ok {
		return false
	}
	return model == nil || !model().CatwalkCfg.Capabilities.Vision
}

// visionModelName is the model's display name, falling back to its ID.
func visionModelName(m Model) string {
	if m.CatwalkCfg.Name != "" {
		return m.CatwalkCfg.Name
	}
	return m.ModelCfg.Model
}

// resolveImage loads the image a describe_image call refers to. An att: or
// tool: reference must belong to the caller's session or one of its
// parents, so a subagent can look at what its parent was shown. Anything
// else is a file path, read like the view tool reads one: freely inside the
// working directory, with permission outside it. denied reports that the
// user refused that permission.
func (c *coordinator) resolveImage(ctx context.Context, sessionID, toolCallID string, params tools.DescribeImageParams) (image fantasy.FilePart, denied bool, err error) {
	ref := params.Image
	switch {
	case strings.HasPrefix(ref, tools.ImageRefAttachmentPrefix):
		image, err = c.resolveAttachmentImage(ctx, sessionID, ref)
	case strings.HasPrefix(ref, tools.ImageRefToolPrefix):
		image, err = c.resolveToolImage(ctx, sessionID, ref)
	default:
		return c.resolveFileImage(ctx, sessionID, toolCallID, params)
	}
	return image, false, err
}

// sessionLineage returns sessionID and the IDs of its ancestors.
func (c *coordinator) sessionLineage(ctx context.Context, sessionID string) []string {
	lineage := []string{sessionID}
	for range describeImageMaxSessionDepth {
		sess, err := c.sessions.Get(ctx, lineage[len(lineage)-1])
		if err != nil || sess.ParentSessionID == "" {
			break
		}
		lineage = append(lineage, sess.ParentSessionID)
	}
	return lineage
}

func (c *coordinator) resolveAttachmentImage(ctx context.Context, sessionID, ref string) (fantasy.FilePart, error) {
	messageID, index, ok := tools.ParseAttachmentImageRef(ref)
	if !ok {
		return fantasy.FilePart{}, fmt.Errorf("malformed image reference %q: expected att:<message id>:<index>", ref)
	}
	msg, err := c.messages.Get(ctx, messageID)
	if err != nil {
		return fantasy.FilePart{}, fmt.Errorf("image %q not found", ref)
	}
	if !slices.Contains(c.sessionLineage(ctx, sessionID), msg.SessionID) {
		return fantasy.FilePart{}, fmt.Errorf("image %q does not belong to this session", ref)
	}
	parts := msg.BinaryContent()
	if index >= len(parts) {
		return fantasy.FilePart{}, fmt.Errorf("image %q not found: the message has %d attachment(s)", ref, len(parts))
	}
	part := parts[index]
	if !strings.HasPrefix(part.MIMEType, "image/") {
		return fantasy.FilePart{}, fmt.Errorf("attachment %q is %s, not an image", ref, part.MIMEType)
	}
	return fantasy.FilePart{Filename: part.Path, Data: part.Data, MediaType: part.MIMEType}, nil
}

func (c *coordinator) resolveToolImage(ctx context.Context, sessionID, ref string) (fantasy.FilePart, error) {
	toolCallID := strings.TrimPrefix(ref, tools.ImageRefToolPrefix)
	if toolCallID == "" {
		return fantasy.FilePart{}, fmt.Errorf("malformed image reference %q: expected tool:<tool call id>", ref)
	}
	for _, sid := range c.sessionLineage(ctx, sessionID) {
		msgs, err := c.messages.List(ctx, sid)
		if err != nil {
			return fantasy.FilePart{}, fmt.Errorf("list messages: %w", err)
		}
		for _, msg := range msgs {
			if msg.Role != message.Tool {
				continue
			}
			for _, result := range msg.ToolResults() {
				if result.ToolCallID != toolCallID || result.Data == "" {
					continue
				}
				if !strings.HasPrefix(result.MIMEType, "image/") {
					return fantasy.FilePart{}, fmt.Errorf("tool result %q is %s, not an image", ref, result.MIMEType)
				}
				data, err := base64.StdEncoding.DecodeString(result.Data)
				if err != nil {
					return fantasy.FilePart{}, fmt.Errorf("tool result %q holds undecodable image data", ref)
				}
				return fantasy.FilePart{Filename: "tool-result-" + toolCallID, Data: data, MediaType: result.MIMEType}, nil
			}
		}
	}
	return fantasy.FilePart{}, fmt.Errorf("image %q not found", ref)
}

func (c *coordinator) resolveFileImage(ctx context.Context, sessionID, toolCallID string, params tools.DescribeImageParams) (fantasy.FilePart, bool, error) {
	workingDir := c.cfg.WorkingDir()
	absPath, err := filepath.Abs(filepathext.SmartJoin(workingDir, params.Image))
	if err != nil {
		return fantasy.FilePart{}, false, fmt.Errorf("resolve path: %w", err)
	}
	absWorkingDir, err := filepath.Abs(workingDir)
	if err != nil {
		return fantasy.FilePart{}, false, fmt.Errorf("resolve working directory: %w", err)
	}
	rel, err := filepath.Rel(absWorkingDir, absPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		granted, err := c.permissions.Request(ctx, permission.CreatePermissionRequest{
			SessionID:   sessionID,
			Path:        absPath,
			ToolCallID:  toolCallID,
			ToolName:    tools.DescribeImageToolName,
			Action:      "read",
			Description: fmt.Sprintf("Read image outside working directory: %s", absPath),
			Params:      params,
		})
		if err != nil {
			return fantasy.FilePart{}, false, err
		}
		if !granted {
			return fantasy.FilePart{}, true, nil
		}
	}

	info, err := os.Stat(absPath)
	if err != nil {
		if os.IsNotExist(err) {
			return fantasy.FilePart{}, false, fmt.Errorf("file not found: %s", absPath)
		}
		return fantasy.FilePart{}, false, fmt.Errorf("access file: %w", err)
	}
	if info.IsDir() {
		return fantasy.FilePart{}, false, fmt.Errorf("path is a directory, not an image: %s", absPath)
	}
	if info.Size() > maxDescribeImageFileSize {
		return fantasy.FilePart{}, false, fmt.Errorf("image is too large (%d bytes); the maximum is %d bytes", info.Size(), maxDescribeImageFileSize)
	}
	data, err := os.ReadFile(absPath)
	if err != nil {
		return fantasy.FilePart{}, false, fmt.Errorf("read file: %w", err)
	}
	mediaType := http.DetectContentType(data)
	if i := strings.IndexByte(mediaType, ';'); i >= 0 {
		mediaType = strings.TrimSpace(mediaType[:i])
	}
	switch mediaType {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
	default:
		return fantasy.FilePart{}, false, fmt.Errorf("%s is not a supported image (PNG, JPEG, GIF or WebP); it looks like %s", absPath, mediaType)
	}
	return fantasy.FilePart{Filename: filepath.Base(absPath), Data: data, MediaType: mediaType}, false, nil
}

// askVisionModel makes the single, isolated vision call: the provider's
// required system prompt prefix (if any), the fixed system prompt, and one
// user message carrying the question and the image. No history, no tools.
// Its cost is billed to the session that asked.
func (c *coordinator) askVisionModel(ctx context.Context, sessionID string, vision Model, question string, images ...fantasy.FilePart) (string, error) {
	providerCfg, ok := c.cfg.Config().Providers.Get(vision.ModelCfg.Provider)
	if !ok {
		return "", errModelProviderNotConfigured
	}
	if err := c.refreshTokenIfExpired(ctx, providerCfg); err != nil {
		slog.Error("Failed to refresh OAuth2 token before describing an image. Proceeding with existing token.", "error", err)
	}

	opts, temp, topP, topK, freqPenalty, presPenalty := mergeCallOptions(vision, providerCfg)
	maxTokens := vision.CatwalkCfg.DefaultMaxTokens
	if vision.ModelCfg.MaxTokens != 0 {
		maxTokens = vision.ModelCfg.MaxTokens
	}
	var maxOutputTokens *int64
	if maxTokens > 0 {
		maxOutputTokens = &maxTokens
	}

	agent := fantasy.NewAgent(
		vision.Model,
		fantasy.WithSystemPrompt(describeImageSystemPrompt),
		fantasy.WithUserAgent(userAgent),
	)
	prefix := providerCfg.SystemPromptPrefix
	resp, err := agent.Stream(ctx, fantasy.AgentStreamCall{
		Prompt:           question,
		Files:            images,
		Headers:          sessionHeaders(sessionID),
		ProviderOptions:  opts,
		MaxOutputTokens:  maxOutputTokens,
		Temperature:      temp,
		TopP:             topP,
		TopK:             callTopK(providerCfg, topK),
		FrequencyPenalty: freqPenalty,
		PresencePenalty:  presPenalty,
		OnAuthRefresh:    c.makeAuthRefreshCallback(providerCfg),
		ModelProvider: func() fantasy.LanguageModel {
			if m, ok := c.visionModel(); ok && m.ModelCfg.Provider == vision.ModelCfg.Provider && m.ModelCfg.Model == vision.ModelCfg.Model {
				return m.Model
			}
			return vision.Model
		},
		PrepareStep: func(callCtx context.Context, o fantasy.PrepareStepFunctionOptions) (context.Context, fantasy.PrepareStepResult, error) {
			prepared := fantasy.PrepareStepResult{Messages: o.Messages}
			if prefix != "" {
				prepared.Messages = append([]fantasy.Message{fantasy.NewSystemMessage(prefix)}, prepared.Messages...)
			}
			return callCtx, prepared, nil
		},
	})
	if err != nil {
		return "", err
	}

	c.billVisionCall(ctx, sessionID, vision, resp)

	answer := strings.TrimSpace(resp.Response.Content.Text())
	switch resp.Response.FinishReason {
	case fantasy.FinishReasonContentFilter:
		return "", errors.New("the provider's safety classifier refused to describe the image")
	case fantasy.FinishReasonLength:
		if answer == "" {
			return "", errors.New("the vision model ran out of output tokens before answering")
		}
		answer += "\n\n(The answer was cut short: the vision model ran out of output tokens.)"
	}
	if answer == "" {
		return "", errors.New("the vision model returned no answer")
	}
	return answer, nil
}

// billVisionCall adds the vision call's cost to the session, best effort.
// The session's token counters are left alone: they track the main
// model's context, which the vision call never touched.
func (c *coordinator) billVisionCall(ctx context.Context, sessionID string, vision Model, resp *fantasy.AgentResult) {
	// resultCost needs only the config, to price Hyper Prism routing.
	cost := (&sessionAgent{cfg: c.cfg}).resultCost(vision, resp)
	if cost == 0 {
		return
	}
	sess, err := c.sessions.Get(ctx, sessionID)
	if err != nil {
		slog.Warn("Failed to load session to bill a vision call", "session_id", sessionID, "error", err)
		return
	}
	sess.Cost += cost
	if _, err := c.sessions.Save(ctx, sess); err != nil {
		slog.Warn("Failed to bill a vision call to the session", "session_id", sessionID, "error", err)
	}
}
