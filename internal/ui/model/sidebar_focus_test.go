package model

import (
	"testing"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/ui/textarea"
	"github.com/stretchr/testify/require"
)

func newSidebarTestUI() *UI {
	s := styles.CharmtonePantera()
	com := &common.Common{Styles: &s}
	return &UI{
		com:      com,
		state:    uiChat,
		focus:    uiFocusEditor,
		width:    140,
		dialog:   dialog.NewOverlay(),
		chat:     NewChat(com, config.ScrollbarDefault),
		textarea: textarea.New(),
		keyMap:   DefaultKeyMap(),
	}
}

// TestTabSidebarGoesToEditor exercises the real handleKeyPressMsg to verify
// that Tab from the sidebar returns focus to the editor.
func TestTabSidebarGoesToEditor(t *testing.T) {
	t.Parallel()
	m := newSidebarTestUI()
	m.focus = uiFocusSidebar
	m.keyMap.Tab = key.NewBinding(key.WithKeys("tab"))

	m.handleKeyPressMsg(tea.KeyPressMsg{Code: tea.KeyTab, Text: "tab"})
	require.Equal(t, uiFocusEditor, m.focus)
}

// TestSidebarMouseWheelScrollsInChatDirection verifies the mouse wheel over
// the sidebar scrolls in the same direction as the chat panel and the Down
// key: wheel-down (DeltaY>0) increases the scroll offset (shows lower content).
// TestCompactModeResizeReturnsFocusToEditor verifies that when a resize flips
// the UI into compact mode while the sidebar has focus, focus returns to the
// editor. The sidebar is not drawn in compact mode, so leaving focus on it
// would swallow keys and keep showing sidebar help bindings.
func TestCompactModeResizeReturnsFocusToEditor(t *testing.T) {
	t.Parallel()
	m := newTestUI() // 140x45 is a non-compact chat layout
	m.updateLayoutAndSize()
	require.False(t, m.isCompact)

	m.focusSidebar()
	require.Equal(t, uiFocusSidebar, m.focus)

	// Shrink below the compact width breakpoint, as a WindowSizeMsg would.
	m.width = compactModeWidthBreakpoint - 1
	m.updateLayoutAndSize()

	require.True(t, m.isCompact)
	require.Equal(t, uiFocusEditor, m.focus, "focus must not remain on the hidden sidebar")
	require.True(t, m.textarea.Focused(), "the editor should be refocused")
}

// TestSidebarFocusEnumExists documents the three-state non-compact cycle.
func TestSidebarFocusEnumExists(t *testing.T) {
	t.Parallel()
	require.NotEqual(t, uiFocusEditor, uiFocusSidebar)
	require.NotEqual(t, uiFocusMain, uiFocusSidebar)
	require.NotEqual(t, uiFocusNone, uiFocusSidebar)
}
