package completions

import (
	"io"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/sahilm/fuzzy"
	"github.com/stretchr/testify/require"
)

func TestFilterPrefersExactBasenameStem(t *testing.T) {
	t.Parallel()

	c := New(lipgloss.NewStyle(), lipgloss.NewStyle(), lipgloss.NewStyle(), lipgloss.NewStyle())
	c.SetItems([]FileCompletionValue{
		{Path: "internal/ui/chat/search.go"},
		{Path: "internal/ui/chat/user.go"},
	}, nil, nil)

	c.Filter("user")

	filtered := c.filtered
	require.NotEmpty(t, filtered)
	first, ok := filtered[0].(*CompletionItem)
	require.True(t, ok)
	require.Equal(t, "internal/ui/chat/user.go", first.Text())
	require.NotEmpty(t, first.match.MatchedIndexes)
}

func TestFilterPrefersBasenamePrefix(t *testing.T) {
	t.Parallel()

	c := New(lipgloss.NewStyle(), lipgloss.NewStyle(), lipgloss.NewStyle(), lipgloss.NewStyle())
	c.SetItems([]FileCompletionValue{
		{Path: "internal/ui/chat/mcp.go"},
		{Path: "internal/ui/model/chat.go"},
	}, nil, nil)

	c.Filter("chat.g")

	filtered := c.filtered
	require.NotEmpty(t, filtered)
	first, ok := filtered[0].(*CompletionItem)
	require.True(t, ok)
	require.Equal(t, "internal/ui/model/chat.go", first.Text())
	require.NotEmpty(t, first.match.MatchedIndexes)
}

func TestNamePriorityTier(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		path     string
		query    string
		wantTier int
	}{
		{
			name:     "exact stem",
			path:     "internal/ui/chat/user.go",
			query:    "user",
			wantTier: tierExactName,
		},
		{
			name:     "basename prefix",
			path:     "internal/ui/model/chat.go",
			query:    "chat.g",
			wantTier: tierPrefixName,
		},
		{
			name:     "path segment exact",
			path:     "internal/ui/chat/mcp.go",
			query:    "chat",
			wantTier: tierPathSegment,
		},
		{
			name:     "fallback",
			path:     "internal/ui/chat/search.go",
			query:    "user",
			wantTier: tierFallback,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := namePriorityTier(tt.path, tt.query)
			require.Equal(t, tt.wantTier, got)
		})
	}
}

// TestHasPathSegmentMatchesFields verifies the allocation-free segment scan
// agrees with splitting the path on separators.
func TestHasPathSegmentMatchesFields(t *testing.T) {
	t.Parallel()

	fields := func(pathLower, queryLower string) bool {
		return slices.Contains(strings.FieldsFunc(pathLower, func(r rune) bool {
			return r == '/' || r == '\\'
		}), queryLower)
	}
	paths := []string{
		"", "/", "//", "a", "a/b", "/a/b/", `a\b\c`, "a//b", "internal/ui/chat/mcp.go",
		`mixed\path/chat\x`, "chat", "xchat/chatx", "ui/chat",
	}
	queries := []string{"", "a", "b", "c", "chat", "ui", "mcp.go", "ui/chat", "x", "path"}
	for _, p := range paths {
		for _, q := range queries {
			require.Equalf(t, fields(p, q), hasPathSegment(p, q), "path %q query %q", p, q)
		}
	}
}

// TestFilterOrderUnchanged verifies ranking matches by a precomputed tier
// gives the same order as ranking them inside the sort comparator.
func TestFilterOrderUnchanged(t *testing.T) {
	t.Parallel()

	paths := []string{
		"internal/ui/chat/user.go", "internal/ui/chat/search.go", "internal/ui/model/chat.go",
		"internal/ui/chat/mcp.go", "internal/ui/model/xychat.go", "Chat/README.md",
		"docs/User/guide.md", "cmd/user/main.go", "USER.md", "internal/user_test.go",
		`win\chat\file.go`, "a/b/c/chatter.go",
	}
	values := make([]FileCompletionValue, len(paths))
	for i, p := range paths {
		values[i] = FileCompletionValue{Path: p}
	}

	for _, q := range []string{"user", "chat", "chat.g", "u", "c", "go", "Chat", "md"} {
		c := New(lipgloss.NewStyle(), lipgloss.NewStyle(), lipgloss.NewStyle(), lipgloss.NewStyle())
		c.SetItems(values, nil, nil)

		matches := fuzzy.FindFrom(q, list.FilterableItemsSource(c.allItems))
		want := make([]string, len(matches))
		for i, m := range matches {
			want[i] = c.allItems[m.Index].Filter()
		}
		require.NotEmptyf(t, want, "query %q", q)
		queryLower := strings.ToLower(strings.TrimSpace(q))
		slices.SortStableFunc(want, func(a, b string) int {
			return namePriorityTier(a, queryLower) - namePriorityTier(b, queryLower)
		})

		c.Filter(q)
		got := make([]string, len(c.filtered))
		for i, item := range c.filtered {
			got[i] = item.Filter()
			require.NotEmptyf(t, item.(*CompletionItem).match.MatchedIndexes, "query %q item %q", q, got[i])
		}
		require.Equalf(t, want, got, "query %q", q)
		require.Equal(t, len(got), c.list.Len())
	}
}

func TestFilterPrefersPathSegmentExact(t *testing.T) {
	t.Parallel()

	c := New(lipgloss.NewStyle(), lipgloss.NewStyle(), lipgloss.NewStyle(), lipgloss.NewStyle())
	c.SetItems([]FileCompletionValue{
		{Path: "internal/ui/model/xychat.go"},
		{Path: "internal/ui/chat/mcp.go"},
	}, nil, nil)

	c.Filter("chat")

	filtered := c.filtered
	require.NotEmpty(t, filtered)
	first, ok := filtered[0].(*CompletionItem)
	require.True(t, ok)
	require.Equal(t, "internal/ui/chat/mcp.go", first.Text())
}

// Live dispatched agents ride the @ popup alongside files (#313): agent
// rows lead, the handle is the primary text, and the detail tail carries
// role, status, and current todo.
func TestSetItemsIncludesLiveAgents(t *testing.T) {
	t.Parallel()

	c := New(lipgloss.NewStyle(), lipgloss.NewStyle(), lipgloss.NewStyle(), lipgloss.NewStyle())
	c.SetItems([]FileCompletionValue{{Path: "internal/ui/chat/search.go"}}, nil, []AgentCompletionValue{
		{Handle: "tester", Detail: "writes tests · ● working · wiring form validation"},
	})
	c.Filter("tester")

	filtered := c.filtered
	require.NotEmpty(t, filtered)
	first, ok := filtered[0].(*CompletionItem)
	require.True(t, ok)
	require.Equal(t, "@tester", first.SortKey())
	require.Contains(t, first.Text(), "@tester")
	require.Contains(t, first.Text(), "writes tests")

	sel, ok := first.Value().(AgentCompletionValue)
	require.True(t, ok)
	require.Equal(t, "tester", sel.Handle)
}

// TestSelectAgentEmitsSelectionMsg pins the agent-completion enter path
// (#313 regression): selecting a live agent's row must emit a
// SelectionMsg[AgentCompletionValue] and close the popup. Before the fix,
// Enter fell through selectCurrent's type switch, so the popup half-closed
// — the component stopped rendering while the model still believed it was
// open, and no @handle was inserted.
func TestSelectAgentEmitsSelectionMsg(t *testing.T) {
	t.Parallel()

	c := New(lipgloss.NewStyle(), lipgloss.NewStyle(), lipgloss.NewStyle(), lipgloss.NewStyle())
	c.SetItems(nil, nil, []AgentCompletionValue{
		{Handle: "go-review", Detail: "reviewer · working"},
		{Handle: "sec-review", Detail: "security · working"},
	})

	msg, handled := c.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.True(t, handled, "enter must be consumed while the popup is open")
	selection, ok := msg.(SelectionMsg[AgentCompletionValue])
	require.True(t, ok, "enter on an agent row must emit an agent selection, got %T", msg)
	require.Equal(t, "go-review", selection.Value.Handle)
	require.False(t, selection.KeepOpen)
	require.False(t, c.IsOpen(), "the popup must be fully closed after selection")

	// The glyph prefix must not leak into the inserted value or the sort
	// key: the model inserts the bare handle and name-priority tiering
	// matches what the user typed after the @.
	require.Equal(t, "go-review", selection.Value.Handle)
	first := c.allItems[0].(*CompletionItem)
	require.Equal(t, "@go-review", first.SortKey())
}

// TestAgentSortKeyIsTheBareHandleWhenDetailDrops pins the ranking key for
// a row too wide to carry its description: the tier must still see the
// bare "@handle", not the glyph-prefixed row text, which never matches
// what the user typed after the @.
func TestAgentSortKeyIsTheBareHandleWhenDetailDrops(t *testing.T) {
	t.Parallel()

	handle := strings.Repeat("a", 96)
	c := New(lipgloss.NewStyle(), lipgloss.NewStyle(), lipgloss.NewStyle(), lipgloss.NewStyle())
	c.SetItems(nil, nil, []AgentCompletionValue{
		{Handle: handle, Detail: "reviewer"},
	})

	first, ok := c.filtered[0].(*CompletionItem)
	require.True(t, ok)
	require.Equal(t, -1, first.detailStart, "the description must be dropped on a row this wide")
	require.Equal(t, "@"+handle, first.SortKey(), "the sort key must stay the bare @handle")
}

// forceTrueColor pins lipgloss's color profile so color assertions are
// deterministic regardless of the test environment. Not parallel: it
// mutates package state.
func forceTrueColor(t *testing.T) {
	t.Helper()
	old := lipgloss.Writer
	lipgloss.Writer = colorprofile.NewWriter(io.Discard, []string{"COLORTERM=truecolor"})
	t.Cleanup(func() { lipgloss.Writer = old })
}

func TestRenderItem_FocusedMatchUsesFocusedForeground(t *testing.T) {
	forceTrueColor(t)

	// Distinct colors for every role so the rendered SGR sequences are
	// unambiguous: focused fg "38;2;51;51;51", match fg "38;2;85;85;85".
	normal := lipgloss.NewStyle().Foreground(lipgloss.Color("#111111")).Background(lipgloss.Color("#222222"))
	focused := lipgloss.NewStyle().Foreground(lipgloss.Color("#333333")).Background(lipgloss.Color("#444444"))
	match := lipgloss.NewStyle().Foreground(lipgloss.Color("#555555")).Underline(true)

	item := NewCompletionItem("pricing_plans.go",
		FileCompletionValue{Path: "pricing_plans.go"}, normal, focused, match)
	item.SetMatch(fuzzy.Match{Str: "pricing_plans.go", MatchedIndexes: []int{0, 1, 2}})

	// On the focused row the match highlight must not keep the match
	// foreground; themes where it equals the focused background (e.g. a
	// monochrome palette) would render matched text invisibly.
	item.SetFocused(true)
	focusedOut := item.Render(30)
	require.Contains(t, focusedOut, "38;2;51;51;51")
	require.NotContains(t, focusedOut, "38;2;85;85;85")

	// On a blurred row the match foreground applies as-is.
	item.SetFocused(false)
	blurredOut := item.Render(30)
	require.Contains(t, blurredOut, "38;2;85;85;85")
}
