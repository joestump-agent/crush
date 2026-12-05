package chat

import (
	"encoding/xml"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/attachments"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
)

// skillInvocation represents the XML structure for a loaded skill.
type skillInvocation struct {
	Name         string `xml:"name"`
	Description  string `xml:"description"`
	Location     string `xml:"location"`
	Instructions string `xml:"instructions"`
}

// channelMessage represents the XML structure for a channel-originated
// message pushed by an MCP channel server.
type channelMessage struct {
	XMLName    xml.Name `xml:"channel"`
	Source     string   `xml:"source,attr"`
	Sender     string   `xml:"sender,attr"`
	SenderName string   `xml:"sender_name,attr"`
	Time       string   `xml:"time,attr"`
	Content    string   `xml:",chardata"`
}

// UserMessageItem represents a user message in the chat UI.
type UserMessageItem struct {
	*list.Versioned
	*highlightableMessageItem
	*cachedMessageItem
	*focusableMessageItem

	attachments *attachments.Renderer
	message     *message.Message
	sty         *styles.Styles

	hyperlinks []hyperlinkSpan

	// copyIconRow and copyIconCol* locate the click-to-copy glyph on
	// the rendered item, so a chat-relative mouse click can hit it.
	copyIconRow      int
	copyIconColStart int
	copyIconColEnd   int
}

// newAttachmentRenderer builds the renderer user messages use to draw their
// attachments.
func newAttachmentRenderer(sty *styles.Styles) *attachments.Renderer {
	return attachments.NewRenderer(sty.Attachments)
}

// NewUserMessageItem creates a new UserMessageItem.
func NewUserMessageItem(sty *styles.Styles, message *message.Message, attachments *attachments.Renderer) MessageItem {
	v := list.NewVersioned()
	return &UserMessageItem{
		Versioned:                v,
		highlightableMessageItem: defaultHighlighter(sty, v),
		cachedMessageItem:        &cachedMessageItem{},
		focusableMessageItem:     newFocusableMessageItem(v),
		attachments:              attachments,
		message:                  message,
		sty:                      sty,
	}
}

// Message returns the message the item renders.
func (m *UserMessageItem) Message() *message.Message {
	return m.message
}

// RawRender implements [MessageItem].
func (m *UserMessageItem) RawRender(width int) string {
	cappedWidth := cappedMessageWidth(width)

	content, height, ok := m.getCachedRender(cappedWidth)
	// cache hit
	if ok {
		return m.renderDecorated(content, height, cappedWidth)
	}

	msgContent := strings.TrimSpace(m.message.Content().Text)

	// Check if this is a skill invocation (loaded_skill XML)
	if strings.HasPrefix(msgContent, "<loaded_skill>") {
		content = m.renderSkillInvocation(msgContent, cappedWidth)
		height = lipgloss.Height(content)
		m.setCachedRender(content, cappedWidth, height)
		return m.renderHighlighted(content, cappedWidth, height)
	}

	// Check if this is a channel-originated message.
	if strings.HasPrefix(msgContent, "<channel") {
		content = m.renderChannelMessage(msgContent, cappedWidth)
		height = lipgloss.Height(content)
		m.setCachedRender(content, cappedWidth, height)
		return m.renderHighlighted(content, cappedWidth, height)
	}

	renderer := common.UserMarkdownRenderer(m.sty, cappedWidth)
	mu := common.LockMarkdownRenderer(renderer)

	mu.Lock()
	result, err := renderer.Render(msgContent)
	mu.Unlock()

	if err != nil {
		content = msgContent
	} else {
		content = strings.TrimSuffix(result, "\n")
	}

	// Carry the prompt editor's @file / /skill colours into the posted
	// message, so a token does not lose its highlight the moment it
	// leaves the editor.
	content = highlightPromptTokens(content, m.sty)

	if len(m.message.BinaryContent()) > 0 {
		attachmentsStr := m.renderAttachments(cappedWidth)
		if content == "" {
			content = attachmentsStr
		} else {
			content = strings.Join([]string{content, "", attachmentsStr}, "\n")
		}
	}

	height = lipgloss.Height(content)
	m.setCachedRender(content, cappedWidth, height)
	return m.renderDecorated(content, height, cappedWidth)
}

// renderDecorated applies what does not belong in the render cache: the
// focus-only click-to-copy glyph, then the hyperlink index, which must
// be parsed from the on-screen content so span rows and columns line up
// with it (the glyph overwrites trailing padding on the last line, which
// never intersects a link span).
func (m *UserMessageItem) renderDecorated(content string, height, cappedWidth int) string {
	content, height = m.appendCopyIcon(content, height, cappedWidth)
	m.hyperlinks = parseHyperlinkSpans(content)
	return m.renderHighlighted(content, cappedWidth, height)
}

// appendCopyIcon right-aligns the click-to-copy glyph on the last content
// line while the item is focused, and records where it landed. The icon
// hugs the right edge of the item: the last line is padded (or truncated)
// so the icon's rightmost cell lands on the item width, keeping the line
// within width so the compositor does not clip it and a chat-relative
// mouse x can reach it.
func (m *UserMessageItem) appendCopyIcon(content string, height, cappedWidth int) (string, int) {
	m.copyIconRow = -1
	msgText := strings.TrimSpace(m.message.Content().Text)
	if msgText == "" || !m.focused {
		return content, height
	}
	icon := m.sty.Messages.AssistantCopyIcon.Render(assistantCopyIcon)
	iconWidth := lipgloss.Width(icon)
	m.copyIconRow = height - 1
	head := ""
	lastLine := content
	if idx := strings.LastIndex(content, "\n"); idx >= 0 {
		head = content[:idx+1]
		lastLine = content[idx+1:]
	}
	iconCol := max(cappedWidth-iconWidth, 0)
	if w := lipgloss.Width(lastLine); w > iconCol {
		lastLine = ansi.Truncate(lastLine, iconCol, "")
	} else {
		lastLine += strings.Repeat(" ", iconCol-w)
	}
	m.copyIconColStart = iconCol
	m.copyIconColEnd = iconCol + iconWidth
	content = head + lastLine + icon
	return content, lipgloss.Height(content)
}

// renderSkillInvocation renders a loaded_skill XML as a special UI element.
func (m *UserMessageItem) renderSkillInvocation(content string, width int) string {
	var skill skillInvocation
	if err := xml.Unmarshal([]byte(content), &skill); err != nil {
		// If parsing fails, just render as markdown
		renderer := common.UserMarkdownRenderer(m.sty, width)
		mu := common.LockMarkdownRenderer(renderer)

		mu.Lock()
		result, err := renderer.Render(content)
		mu.Unlock()

		if err != nil {
			return content
		}
		return strings.TrimSuffix(result, "\n")
	}

	return toolOutputSkillContent(m.sty, skill.Name, skill.Description)
}

// renderChannelMessage parses a <channel source="..." ...>body</channel>
// element and renders only the body as markdown. The metadata
// (sender, channel source, timestamp) is rendered separately by
// ChannelInfoItem so it appears outside the message body, mirroring
// the assistant info line.
func (m *UserMessageItem) renderChannelMessage(raw string, width int) string {
	var ch channelMessage
	if err := xml.Unmarshal([]byte(raw), &ch); err != nil {
		return m.fallbackRender(raw, width)
	}

	body := strings.TrimSpace(ch.Content)
	if body == "" {
		return ""
	}

	renderer := common.UserMarkdownRenderer(m.sty, width)
	mu := common.LockMarkdownRenderer(renderer)
	mu.Lock()
	result, err := renderer.Render(body)
	mu.Unlock()
	if err != nil {
		return body
	}
	return strings.TrimSuffix(result, "\n")
}

// fallbackRender renders text as plain markdown when XML parsing fails.
func (m *UserMessageItem) fallbackRender(content string, width int) string {
	renderer := common.UserMarkdownRenderer(m.sty, width)
	mu := common.LockMarkdownRenderer(renderer)
	mu.Lock()
	result, err := renderer.Render(content)
	mu.Unlock()
	if err != nil {
		return content
	}
	return strings.TrimSuffix(result, "\n")
}

// Render implements MessageItem.
func (m *UserMessageItem) Render(width int) string {
	// Bypass the prefix cache while a highlight range is active so
	// selection drags reflect immediately without invalidating the
	// cache. Highlight changes are intentionally applied "above" the
	// prefix cache.
	useCache := !m.isHighlighted()
	var key uint64
	if m.focused {
		key = 1
	}
	if useCache {
		if cached, ok := m.getCachedPrefixedRender(width, key); ok {
			return cached
		}
	}
	var prefix string
	if m.focused {
		prefix = m.sty.Messages.UserFocused.Render()
	} else {
		prefix = m.sty.Messages.UserBlurred.Render()
	}
	out := prefixLines(m.RawRender(width), prefix)
	if useCache {
		m.setCachedPrefixedRender(out, width, key)
	}
	return out
}

// ID implements MessageItem.
func (m *UserMessageItem) ID() string {
	return m.message.ID
}

// renderAttachments renders attachments.
func (m *UserMessageItem) renderAttachments(width int) string {
	var attachments []message.Attachment
	for _, at := range m.message.BinaryContent() {
		attachments = append(attachments, message.Attachment{
			FileName: at.Path,
			MimeType: at.MIMEType,
		})
	}
	// This message is already posted, so the attachment can't be removed;
	// don't render the remove button.
	return m.attachments.Render(attachments, false, false, width)
}

// HandleKeyEvent implements KeyEventHandler.
func (m *UserMessageItem) HandleKeyEvent(key tea.KeyMsg) (bool, tea.Cmd) {
	if k := key.String(); k == "c" || k == "y" {
		text := m.message.Content().Text
		return true, common.CopyToClipboard(text, "Message copied to clipboard")
	}
	return false, nil
}

// HandleMouseClick implements [list.MouseClickable]. Defers to
// HandleMouseClickCmd; the command return is discarded because the
// generic click dispatcher only checks the handled flag on this path.
func (m *UserMessageItem) HandleMouseClick(btn ansi.MouseButton, x, y int) bool {
	handled, _ := m.HandleMouseClickCmd(btn, x, y)
	return handled
}

// HandleMouseClickCmd implements [list.MouseClickCommandable]. The
// click-to-copy icon wins over every other region: it is a discrete
// action, not an expansion target, so the copy command suppresses the
// generic expansion toggle in the chat click dispatcher. A plain click
// on a hyperlink span opens the URL in the system browser (terminals
// defer link clicks to the app under mouse reporting; see
// parseHyperlinkSpans). All other clicks fall through unhandled.
func (m *UserMessageItem) HandleMouseClickCmd(btn ansi.MouseButton, x, y int) (bool, tea.Cmd) {
	if btn != ansi.MouseLeft {
		return false, nil
	}
	if m.copyIconRow >= 0 && y == m.copyIconRow &&
		x >= m.copyIconColStart+MessageLeftPaddingTotal && x < m.copyIconColEnd+MessageLeftPaddingTotal {
		text := m.message.Content().Text
		return true, common.CopyToClipboard(text, "Message copied to clipboard")
	}
	if url := spanAt(m.hyperlinks, y, x-MessageLeftPaddingTotal); url != "" {
		return true, openURL(url)
	}
	return false, nil
}
