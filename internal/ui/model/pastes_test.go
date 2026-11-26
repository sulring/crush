package model

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func TestPasteStoreTokens(t *testing.T) {
	t.Parallel()

	var s pasteStore
	require.Equal(t, "[PASTED TEXT #1 +3 LINES]", s.addText([]byte("a\nb\nc\n")))
	require.Equal(t, "[PASTED TEXT #2 +1 LINE]", s.addText([]byte(strings.Repeat("x", 2000))))
	require.Equal(t, "[PASTED IMAGE #1]", s.addImage(message.Attachment{FilePath: "/tmp/a.png", MimeType: "image/png"}))
	require.Equal(t, "[PASTED IMAGE #2]", s.addImage(message.Attachment{MimeType: "image/png"}))

	s.reset()
	require.Equal(t, "[PASTED TEXT #1 +1 LINE]", s.addText([]byte("x")))
}

func TestPasteStoreSpans(t *testing.T) {
	t.Parallel()

	var s pasteStore
	text := s.addText([]byte("a\nb"))
	img := s.addImage(message.Attachment{MimeType: "image/png"})

	// Multi-byte runes before the token must be counted as one column.
	line := "héllo " + text + " " + img + " [PASTED TEXT #9 +1 LINE]"
	spans := s.spans(line)
	require.Len(t, spans, 2, "unknown tokens are plain text")
	require.Equal(t, pasteSpan{start: 6, end: 6 + len(text), token: text}, spans[0])

	sp, ok := s.spanEndingAt(line, spans[0].end)
	require.True(t, ok)
	require.Equal(t, text, sp.token)
	_, ok = s.spanEndingAt(line, spans[0].end-1)
	require.False(t, ok)

	sp, ok = s.spanStartingAt(line, spans[1].start)
	require.True(t, ok)
	require.Equal(t, img, sp.token)

	for _, col := range []int{spans[0].start, spans[0].start + 3, spans[0].end} {
		sp, ok = s.textSpanAt(line, col)
		require.True(t, ok, "col %d", col)
		require.Equal(t, text, sp.token)
	}
	_, ok = s.textSpanAt(line, spans[1].start+1)
	require.False(t, ok, "image tokens cannot be expanded")
	_, ok = s.textSpanAt(line, 0)
	require.False(t, ok)
}

func TestPasteStoreAttachments(t *testing.T) {
	t.Parallel()

	var s pasteStore
	text1 := s.addText([]byte("one\ntwo"))
	img1 := s.addImage(message.Attachment{FilePath: "/tmp/a.png", MimeType: "image/png", Content: []byte("A")})
	img2 := s.addImage(message.Attachment{MimeType: "image/png", Content: []byte("B")})
	text2 := s.addText([]byte("three\nfour"))
	_ = s.addImage(message.Attachment{MimeType: "image/png", Content: []byte("C")})

	// img3 was deleted, text2 was edited so it no longer matches, and img2
	// appears before img1 and twice.
	value := img2 + " look " + text1 + " and " + img1 + " " + img2 + " " + strings.Replace(text2, "TEXT", "TXT", 1)
	atts := s.attachments(value)
	require.Len(t, atts, 3)

	require.Equal(t, "PASTED IMAGE #2", atts[0].FilePath)
	require.Equal(t, []byte("B"), atts[0].Content)

	require.Equal(t, "PASTED TEXT #1", atts[1].FilePath)
	require.True(t, atts[1].IsText())
	require.Equal(t, []byte("one\ntwo"), atts[1].Content)

	require.Equal(t, "PASTED IMAGE #1", atts[2].FilePath)
	require.Equal(t, []byte("A"), atts[2].Content)

	// The model sees text pastes as file blocks labelled like the token.
	prompt := message.PromptWithTextAttachments(value, atts)
	require.Contains(t, prompt, "<file path='PASTED TEXT #1'>\n\none\ntwo\n</file>")

	s.remove(img1)
	require.Len(t, s.attachments(value), 2)
	require.True(t, s.hasTextToken(value))
	require.False(t, s.hasTextToken(img2))
}

func TestPasteStoreExpandForShell(t *testing.T) {
	t.Parallel()

	var s pasteStore
	text := s.addText([]byte("a\nb"))
	img := s.addImage(message.Attachment{MimeType: "image/png"})
	require.Equal(t, "cat a\nb  [PASTED TEXT #7 +1 LINE]", s.expandForShell("cat "+text+" "+img+" [PASTED TEXT #7 +1 LINE]"))
}

func TestPasteStoreHighlight(t *testing.T) {
	t.Parallel()

	var s pasteStore
	text := s.addText([]byte("a\nb"))
	style := lipgloss.NewStyle().Bold(true)
	textStyle := lipgloss.NewStyle().Italic(true)

	view := textStyle.Render("see "+text+" and [PASTED IMAGE #4] ok") + "\n" + textStyle.Render("next")
	out := s.highlightPasteTokens(view, style)

	require.Equal(t, ansi.Strip(view), ansi.Strip(out))
	require.Contains(t, out, style.Render(text))
	require.NotContains(t, out, style.Render("[PASTED IMAGE #4]"), "unknown tokens stay unstyled")

	// The line style is restored after the token.
	idx := strings.Index(out, style.Render(text)) + len(style.Render(text))
	require.True(t, strings.HasPrefix(out[idx:], "\x1b[3m"), "%q", out[idx:])
	require.Equal(t, "\x1b[3m", activeSGR("\x1b[1m\x1b[m\x1b[3mfoo"))

	var empty pasteStore
	require.Equal(t, view, empty.highlightPasteTokens(view, style))
}

func newPasteTestUI(t *testing.T) *UI {
	t.Helper()
	u := newSelectionTestUI()
	u.com.Workspace = attachmentClickWorkspace{}
	u.keyMap = DefaultKeyMap()
	return u
}

func TestPasteTokenInsertDeleteExpand(t *testing.T) {
	t.Parallel()

	u := newPasteTestUI(t)
	u.textarea.InsertString("hi ")
	u.handlePastedText(pastedTextMsg{content: []byte("l1\nl2\nl3")})
	token := "[PASTED TEXT #1 +3 LINES]"
	require.Equal(t, "hi "+token, u.textarea.Value())
	require.Equal(t, []message.Attachment{u.pastes.items[token].attachment}, u.pastes.attachments(u.textarea.Value()))

	// Expand with ctrl+x while the cursor is inside the token.
	u.textarea.SetCursorColumn(5)
	_, _ = u.Update(tea.KeyPressMsg{Code: 'x', Mod: tea.ModCtrl})
	require.Equal(t, "hi l1\nl2\nl3", u.textarea.Value())
	require.Empty(t, u.pastes.items)

	// Backspace right after a token removes it whole.
	u.textarea.Reset()
	u.textarea.InsertString("a ")
	u.handlePastedText(pastedTextMsg{content: []byte("x\ny")})
	u.textarea.InsertString(" b")
	token = "[PASTED TEXT #2 +2 LINES]"
	require.Equal(t, "a "+token+" b", u.textarea.Value())
	u.textarea.SetCursorColumn(2 + len(token))
	_, _ = u.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	require.Equal(t, "a  b", u.textarea.Value())
	require.Equal(t, 2, u.textarea.Column())
	require.NotContains(t, u.pastes.items, token)

	// A normal backspace still deletes one character.
	_, _ = u.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	require.Equal(t, "a b", u.textarea.Value())

	// Delete right before a token removes it whole.
	u.textarea.Reset()
	u.handlePastedText(pastedTextMsg{content: []byte("x\ny")})
	u.textarea.InsertString("!")
	token = "[PASTED TEXT #3 +2 LINES]"
	u.textarea.CursorStart()
	_, _ = u.Update(tea.KeyPressMsg{Code: tea.KeyDelete})
	require.Equal(t, "!", u.textarea.Value())
	require.Empty(t, u.pastes.items)
}

func TestPasteTokenThreshold(t *testing.T) {
	t.Parallel()

	u := newPasteTestUI(t)
	cmd := u.handlePasteMsg(tea.PasteMsg{Content: strings.Repeat("line\n", pasteLinesThreshold+1)})
	require.NotNil(t, cmd)
	msg, ok := cmd().(pastedTextMsg)
	require.True(t, ok)
	u.handlePastedText(msg)
	require.Equal(t, "[PASTED TEXT #1 +11 LINES]", u.textarea.Value())

	big := strings.Repeat("x", 6*1024*1024)
	_, ok = pastedText(big)().(pastedTextMsg)
	require.False(t, ok, "pastes over 5MB are rejected")
}

func TestAsPastedImage(t *testing.T) {
	t.Parallel()

	img := message.Attachment{FilePath: "a.png", MimeType: "image/png"}
	msg := asPastedImage(func() tea.Msg { return img })()
	require.Equal(t, pastedImageMsg{attachment: img}, msg)

	audio := message.Attachment{FilePath: "a.mp3", MimeType: "audio/mpeg"}
	require.Equal(t, audio, asPastedImage(func() tea.Msg { return audio })())
	require.Nil(t, asPastedImage(nil))
}

func TestPasteTokenHighlightedInEditor(t *testing.T) {
	t.Parallel()

	u := newPasteTestUI(t)
	u.textarea.InsertString("see ")
	u.handlePastedText(pastedTextMsg{content: []byte("a\nb")})
	u.textarea.InsertString(" please")

	view := u.renderEditorView(u.layout.editor.Dx())
	require.Contains(t, view, u.com.Styles.Editor.PasteToken.Render("[PASTED TEXT #1 +2 LINES]"))
	require.Contains(t, ansi.Strip(view), "see [PASTED TEXT #1 +2 LINES] please")
}
