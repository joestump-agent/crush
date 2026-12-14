package model

import (
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// newPausedTodoTestUI builds a chat UI with one in-progress todo that is not
// spinning, and returns it with a setter for the cached busy probe of the
// viewed session (see busy_fork.go).
func newPausedTodoTestUI(t *testing.T) (*UI, func(busy bool)) {
	t.Helper()
	u, _ := newTodoSpinnerTestUI(t)
	u.todoIsSpinning = false
	return u, func(busy bool) {
		u.probedSession, u.probedSessionBusy = u.session.ID, busy
		u.renderPills()
	}
}

func TestTodoPill_PausedWhenSessionIsIdle(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		session    string
		sessionBsy bool
		wantIcon   string
	}{
		{name: "current session busy", session: "s1", sessionBsy: true, wantIcon: styles.SpinnerIcon},
		{name: "current session idle", session: "s1", wantIcon: styles.TodoPausedIcon},
		{name: "another session busy", session: "other", sessionBsy: true, wantIcon: styles.TodoPausedIcon},
		{name: "never probed", session: "", sessionBsy: true, wantIcon: styles.TodoPausedIcon},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			u, _ := newPausedTodoTestUI(t)
			u.probedSession, u.probedSessionBusy = tt.session, tt.sessionBsy
			u.renderPills()

			pill := ansi.Strip(u.pillsView)
			require.Contains(t, pill, "Doing second", "the in-progress todo must be shown")
			require.Contains(t, pill, tt.wantIcon, "the pill must show the icon matching the session's busy state")
			for _, other := range []string{styles.SpinnerIcon, styles.TodoPausedIcon} {
				if other != tt.wantIcon {
					require.NotContains(t, pill, other)
				}
			}
		})
	}
}

func TestTodoPill_SwitchesToPausedWhenTheSessionGoesIdle(t *testing.T) {
	t.Parallel()

	u, setBusy := newPausedTodoTestUI(t)
	setBusy(true)
	require.True(t, strings.Contains(ansi.Strip(u.pillsView), styles.SpinnerIcon))

	setBusy(false)
	pill := ansi.Strip(u.pillsView)
	require.Contains(t, pill, styles.TodoPausedIcon, "a todo left in progress by an idle session must read as paused")
	require.NotContains(t, pill, styles.SpinnerIcon)
}

func TestTodoPill_PausedGlyphIsOneCell(t *testing.T) {
	t.Parallel()
	require.Equal(t, 1, ansi.StringWidth(styles.TodoPausedIcon),
		"the paused glyph must occupy the same single cell as the spinner icon it replaces")
	require.Equal(t, 1, ansi.StringWidth(styles.SpinnerIcon))
}
