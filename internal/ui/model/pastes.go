package model

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/charmbracelet/x/ansi"
)

// Inline paste tokens.
//
// Large text pastes and images are not shown as attachment chips. Instead a
// placeholder token such as "[PASTED TEXT #1 +42 LINES]" or
// "[PASTED IMAGE #1]" is inserted into the textarea at the cursor and the
// content is kept in a [pasteStore] keyed by the token literal.
//
// On submit the tokens stay in the message text so the transcript shows the
// compact form, and every token still present verbatim contributes its
// content as an attachment. Text pastes become text attachments whose path
// is the token label, so the model receives them as
// "<file path='PASTED TEXT #1'>" blocks via
// [message.PromptWithTextAttachments]. Tokens the user edited so they no
// longer match exactly are plain text and their content is dropped.

// pasteKind identifies what an inline paste token refers to.
type pasteKind uint8

const (
	pasteKindText pasteKind = iota
	pasteKindImage
)

// pasteTokenRE matches anything shaped like a paste token. Only tokens known
// to the [pasteStore] are treated as such.
var pasteTokenRE = regexp.MustCompile(`\[PASTED (?:TEXT #\d+ \+\d+ LINES?|IMAGE #\d+)\]`)

// pastedTextMsg carries a large text paste to be inserted as a token.
type pastedTextMsg struct {
	content []byte
}

// pastedImageMsg carries a pasted or picked image to be inserted as a token.
type pastedImageMsg struct {
	attachment message.Attachment
}

// pasteItem is the content behind one inline token.
type pasteItem struct {
	kind       pasteKind
	attachment message.Attachment
}

// pasteStore holds the content referenced by inline paste tokens in the
// current draft.
type pasteStore struct {
	items     map[string]pasteItem
	nextText  int
	nextImage int
}

// pasteSpan is the location of a known token within a single line, in rune
// offsets. end is exclusive.
type pasteSpan struct {
	start, end int
	token      string
}

// pasteLineCount returns the number of lines in content, ignoring a single
// trailing newline.
func pasteLineCount(content string) int {
	content = strings.TrimSuffix(content, "\n")
	return strings.Count(content, "\n") + 1
}

// addText stores a text paste and returns its token.
func (s *pasteStore) addText(content []byte) string {
	s.nextText++
	label := fmt.Sprintf("PASTED TEXT #%d", s.nextText)
	lines := pasteLineCount(string(content))
	unit := "LINES"
	if lines == 1 {
		unit = "LINE"
	}
	token := fmt.Sprintf("[%s +%d %s]", label, lines, unit)
	s.put(token, pasteItem{
		kind: pasteKindText,
		attachment: message.Attachment{
			FilePath: label,
			FileName: label,
			MimeType: "text/plain",
			Content:  content,
		},
	})
	return token
}

// addImage stores an image and returns its token. The attachment is renamed
// after the token label so the transcript chip matches the token.
func (s *pasteStore) addImage(att message.Attachment) string {
	s.nextImage++
	label := fmt.Sprintf("PASTED IMAGE #%d", s.nextImage)
	att.FilePath = label
	att.FileName = label
	token := "[" + label + "]"
	s.put(token, pasteItem{kind: pasteKindImage, attachment: att})
	return token
}

func (s *pasteStore) put(token string, item pasteItem) {
	if s.items == nil {
		s.items = make(map[string]pasteItem)
	}
	s.items[token] = item
}

// remove drops the content behind token.
func (s *pasteStore) remove(token string) {
	delete(s.items, token)
}

// reset clears the store and restarts numbering for a new draft.
func (s *pasteStore) reset() {
	*s = pasteStore{}
}

// spans returns the known tokens in line, in order.
func (s *pasteStore) spans(line string) []pasteSpan {
	if len(s.items) == 0 {
		return nil
	}
	var out []pasteSpan
	for _, loc := range pasteTokenRE.FindAllStringIndex(line, -1) {
		token := line[loc[0]:loc[1]]
		if _, ok := s.items[token]; !ok {
			continue
		}
		start := utf8.RuneCountInString(line[:loc[0]])
		out = append(out, pasteSpan{
			start: start,
			end:   start + utf8.RuneCountInString(token),
			token: token,
		})
	}
	return out
}

// spanEndingAt returns the known token that ends exactly at col.
func (s *pasteStore) spanEndingAt(line string, col int) (pasteSpan, bool) {
	for _, sp := range s.spans(line) {
		if sp.end == col {
			return sp, true
		}
	}
	return pasteSpan{}, false
}

// spanStartingAt returns the known token that starts exactly at col.
func (s *pasteStore) spanStartingAt(line string, col int) (pasteSpan, bool) {
	for _, sp := range s.spans(line) {
		if sp.start == col {
			return sp, true
		}
	}
	return pasteSpan{}, false
}

// textSpanAt returns the known text token the cursor at col is inside of or
// touching.
func (s *pasteStore) textSpanAt(line string, col int) (pasteSpan, bool) {
	for _, sp := range s.spans(line) {
		if col >= sp.start && col <= sp.end && s.items[sp.token].kind == pasteKindText {
			return sp, true
		}
	}
	return pasteSpan{}, false
}

// textContent returns the pasted text behind a text token.
func (s *pasteStore) textContent(token string) (string, bool) {
	item, ok := s.items[token]
	if !ok || item.kind != pasteKindText {
		return "", false
	}
	return string(item.attachment.Content), true
}

// referencedTokens returns the known tokens present in value, in order of
// first appearance.
func (s *pasteStore) referencedTokens(value string) []string {
	if len(s.items) == 0 {
		return nil
	}
	var out []string
	seen := make(map[string]bool)
	for _, token := range pasteTokenRE.FindAllString(value, -1) {
		if _, ok := s.items[token]; !ok || seen[token] {
			continue
		}
		seen[token] = true
		out = append(out, token)
	}
	return out
}

// attachments returns the attachments for the tokens present in value, in
// order of appearance. Content whose token is gone is not returned.
func (s *pasteStore) attachments(value string) []message.Attachment {
	tokens := s.referencedTokens(value)
	if len(tokens) == 0 {
		return nil
	}
	out := make([]message.Attachment, 0, len(tokens))
	for _, token := range tokens {
		out = append(out, s.items[token].attachment)
	}
	return out
}

// hasTextToken reports whether value contains a known text token.
func (s *pasteStore) hasTextToken(value string) bool {
	for _, token := range s.referencedTokens(value) {
		if s.items[token].kind == pasteKindText {
			return true
		}
	}
	return false
}

// expandForShell replaces text tokens with their content and strips image
// tokens, for commands that run in a shell instead of going to the model.
func (s *pasteStore) expandForShell(value string) string {
	if len(s.items) == 0 {
		return value
	}
	return pasteTokenRE.ReplaceAllStringFunc(value, func(token string) string {
		item, ok := s.items[token]
		switch {
		case !ok:
			return token
		case item.kind == pasteKindText:
			return string(item.attachment.Content)
		default:
			return ""
		}
	})
}

// highlightPasteTokens styles the known tokens in a rendered textarea view.
// The view contains ANSI sequences, so after each styled token the SGR state
// that was active before it is re-emitted to keep the rest of the line
// styled. Tokens split by soft wrapping or by the cursor are left as is.
func (s *pasteStore) highlightPasteTokens(view string, style lipgloss.Style) string {
	if len(s.items) == 0 {
		return view
	}
	locs := pasteTokenRE.FindAllStringIndex(view, -1)
	if len(locs) == 0 {
		return view
	}
	var sb strings.Builder
	last := 0
	for _, loc := range locs {
		token := view[loc[0]:loc[1]]
		if _, ok := s.items[token]; !ok {
			continue
		}
		sb.WriteString(view[last:loc[0]])
		sb.WriteString(style.Render(token))
		lineStart := strings.LastIndexByte(view[:loc[0]], '\n') + 1
		sb.WriteString(activeSGR(view[lineStart:loc[0]]))
		last = loc[1]
	}
	sb.WriteString(view[last:])
	return sb.String()
}

// activeSGR returns the SGR sequences in s that are still in effect at its
// end, i.e. those after the last full reset.
func activeSGR(s string) string {
	var (
		active []string
		state  byte
	)
	for len(s) > 0 {
		seq, width, n, newState := ansi.DecodeSequence(s, state, nil)
		state = newState
		if width == 0 && strings.HasPrefix(seq, "\x1b[") && strings.HasSuffix(seq, "m") {
			params := seq[2 : len(seq)-1]
			if params == "" || params == "0" {
				active = active[:0]
			} else {
				active = append(active, seq)
			}
		}
		s = s[n:]
	}
	return strings.Join(active, "")
}

// pastedText builds the command for a text paste that exceeded the inline
// threshold.
func pastedText(content string) tea.Cmd {
	return func() tea.Msg {
		data := []byte(content)
		if int64(len(data)) > common.MaxAttachmentSize {
			return util.NewWarnMsg("Paste is too big (>5mb)")
		}
		return pastedTextMsg{content: data}
	}
}

// asPastedImage wraps cmd so an image attachment it produces is inserted as
// an inline token instead of an attachment chip.
func asPastedImage(cmd tea.Cmd) tea.Cmd {
	if cmd == nil {
		return nil
	}
	return func() tea.Msg {
		msg := cmd()
		if att, ok := msg.(message.Attachment); ok && att.IsImage() {
			return pastedImageMsg{attachment: att}
		}
		return msg
	}
}

// pendingAttachmentCount returns the number of attachments the current draft
// would send: attachment chips plus referenced paste tokens.
func (m *UI) pendingAttachmentCount() int {
	return len(m.attachments.List()) + len(m.pastes.referencedTokens(m.textarea.Value()))
}

// insertPasteToken inserts a token at the cursor.
func (m *UI) insertPasteToken(token string) tea.Cmd {
	prevHeight := m.textarea.Height()
	prevValue := m.textarea.Value()
	m.textarea.InsertString(token)
	m.updateHistoryDraft(prevValue)
	m.invalidateFrames()
	return m.handleTextareaHeightChange(prevHeight)
}

// handlePastedText stores a large text paste and inserts its token.
func (m *UI) handlePastedText(msg pastedTextMsg) tea.Cmd {
	if m.attachmentsLimitReached() {
		return m.attachmentsLimitWarning()
	}
	return m.insertPasteToken(m.pastes.addText(msg.content))
}

// handlePastedImage stores an image and inserts its token.
func (m *UI) handlePastedImage(msg pastedImageMsg) tea.Cmd {
	if !m.currentModelSupportsImages() {
		return util.ReportWarn("The current model does not support image attachments")
	}
	if m.attachmentsLimitReached() {
		return m.attachmentsLimitWarning()
	}
	return m.insertPasteToken(m.pastes.addImage(msg.attachment))
}

// attachmentsLimitWarning reports that no more attachments fit.
func (m *UI) attachmentsLimitWarning() tea.Cmd {
	return util.ReportWarn(fmt.Sprintf("Maximum attachment reached for this session (%d)", m.currentModelMaxAttachments()))
}

// cursorLine returns the textarea line the cursor is on.
func (m *UI) cursorLine() string {
	lines := strings.Split(m.textarea.Value(), "\n")
	row := m.textarea.Line()
	if row < 0 || row >= len(lines) {
		return ""
	}
	return lines[row]
}

// deleteRunes feeds n presses of k to the textarea.
func (m *UI) deleteRunes(k rune, n int) {
	for range n {
		m.textarea, _ = m.textarea.Update(tea.KeyPressMsg{Code: k})
	}
}

// handlePasteTokenDelete removes a whole token when backspace is pressed
// right after it or delete right before it. It reports whether the key was
// consumed.
func (m *UI) handlePasteTokenDelete(msg tea.KeyPressMsg) (tea.Cmd, bool) {
	if len(m.pastes.items) == 0 || m.textarea.HasSelection() {
		return nil, false
	}
	var (
		span pasteSpan
		ok   bool
		k    rune
	)
	line, col := m.cursorLine(), m.textarea.Column()
	switch msg.String() {
	case "backspace":
		span, ok = m.pastes.spanEndingAt(line, col)
		k = tea.KeyBackspace
	case "delete":
		span, ok = m.pastes.spanStartingAt(line, col)
		k = tea.KeyDelete
	}
	if !ok {
		return nil, false
	}
	prevHeight := m.textarea.Height()
	prevValue := m.textarea.Value()
	m.deleteRunes(k, span.end-span.start)
	m.pastes.remove(span.token)
	m.updateHistoryDraft(prevValue)
	m.invalidateFrames()
	return m.handleTextareaHeightChange(prevHeight), true
}

// expandPasteToken replaces the text token at the cursor with its content.
func (m *UI) expandPasteToken() tea.Cmd {
	if m.textarea.HasSelection() {
		return nil
	}
	span, ok := m.pastes.textSpanAt(m.cursorLine(), m.textarea.Column())
	if !ok {
		return nil
	}
	content, _ := m.pastes.textContent(span.token)
	prevHeight := m.textarea.Height()
	prevValue := m.textarea.Value()
	m.textarea.SetCursorColumn(span.end)
	m.deleteRunes(tea.KeyBackspace, span.end-span.start)
	m.textarea.InsertString(content)
	m.pastes.remove(span.token)
	m.updateHistoryDraft(prevValue)
	m.invalidateFrames()
	return m.handleTextareaHeightChange(prevHeight)
}
