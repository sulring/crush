package tools

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"charm.land/fantasy"
)

// DescribeImageToolName is the name of the describe_image tool.
const DescribeImageToolName = "describe_image"

// Image reference prefixes understood by the describe_image tool. Anything
// else is treated as a file path.
const (
	// ImageRefAttachmentPrefix addresses an image attached to a stored
	// user message: "att:<message id>:<index>", where index is the
	// position among the message's binary attachments.
	ImageRefAttachmentPrefix = "att:"
	// ImageRefToolPrefix addresses the media a tool returned:
	// "tool:<tool call id>".
	ImageRefToolPrefix = "tool:"
)

// DescribeImageParams defines the parameters for the describe_image tool.
type DescribeImageParams struct {
	Image    string `json:"image" description:"The image to inspect: a reference such as att:<id>:<n> or tool:<id> taken from an image placeholder, or a path to an image file"`
	Question string `json:"question" description:"What to describe, read, or check in the image. Be specific; the vision model sees only the image and this question"`
}

// DescribeImageResponseMetadata is attached to describe_image results so
// the UI can show which model looked at the image.
type DescribeImageResponseMetadata struct {
	Image string `json:"image"`
	Model string `json:"model,omitempty"`
}

type describeImageKey string

// DescribeImageContextKey marks a turn whose model cannot see images but
// can ask the describe_image tool about them.
const DescribeImageContextKey describeImageKey = "describe_image"

// GetDescribeImageFromContext reports whether images the model cannot see
// should be handed to describe_image instead of dropped.
func GetDescribeImageFromContext(ctx context.Context) bool {
	return getContextValue(ctx, DescribeImageContextKey, false)
}

// AttachmentImageRef returns the reference of a user message attachment.
func AttachmentImageRef(messageID string, index int) string {
	return ImageRefAttachmentPrefix + messageID + ":" + strconv.Itoa(index)
}

// ToolImageRef returns the reference of the media a tool call returned.
func ToolImageRef(toolCallID string) string {
	return ImageRefToolPrefix + toolCallID
}

// ParseAttachmentImageRef splits an att: reference into its message ID and
// attachment index.
func ParseAttachmentImageRef(ref string) (messageID string, index int, ok bool) {
	rest, found := strings.CutPrefix(ref, ImageRefAttachmentPrefix)
	if !found {
		return "", 0, false
	}
	i := strings.LastIndexByte(rest, ':')
	if i <= 0 {
		return "", 0, false
	}
	index, err := strconv.Atoi(rest[i+1:])
	if err != nil || index < 0 {
		return "", 0, false
	}
	return rest[:i], index, true
}

// ImagePlaceholder is the text that stands in for an image the model cannot
// see, telling it how to ask the vision model about it.
func ImagePlaceholder(name, ref string) string {
	if name == "" {
		name = "image"
	}
	return fmt.Sprintf(
		"[Image %q (ref %s) is not visible to you. Call %s with image=%q and a specific question to inspect it.]",
		name, ref, DescribeImageToolName, ref,
	)
}

// describeImageFileResponse tells a model that cannot see images to inspect
// an image file through describe_image.
func describeImageFileResponse(path string) fantasy.ToolResponse {
	return fantasy.NewTextResponse(fmt.Sprintf(
		"%s is an image, which this model cannot see. Call %s with image=%q and a specific question to inspect it.",
		path, DescribeImageToolName, path,
	))
}
