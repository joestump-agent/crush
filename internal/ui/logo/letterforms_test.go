package logo

import (
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/stretchr/testify/require"
)

func baseStyle() lipgloss.Style {
	return lipgloss.NewStyle()
}

func TestLetterformsForNameCoversAlphabet(t *testing.T) {
	t.Parallel()

	forms := LetterformsForName("ABCDEFGHIJKLMNOPQRSTUVWXYZ")
	require.Len(t, forms, 26)
	for i, f := range forms {
		out := f(false)
		require.NotEmpty(t, out, "letter %c rendered empty", 'A'+rune(i))
	}
}

func TestLetterformsForNameFallback(t *testing.T) {
	t.Parallel()

	// Characters without a hand-crafted letterform use the block fallback.
	forms := LetterformsForName("a1!")
	require.Len(t, forms, 3)

	fallback := forms[1](false) // digit 1
	require.Contains(t, fallback, "█")

	punct := forms[2](false)
	require.Contains(t, punct, "█")

	// Lowercase input is uppercased before lookup.
	require.Len(t, LetterformsForName("blush"), 5)
}

func TestRenderWithCustomName(t *testing.T) {
	t.Parallel()

	opts := Opts{
		FieldColor:   lipgloss.Color("6"),
		TitleColorA:  lipgloss.Color("4"),
		TitleColorB:  lipgloss.Color("13"),
		CharmColor:   lipgloss.Color("8"),
		VersionColor: lipgloss.Color("8"),
		Name:         "Blush",
	}
	got := Render(baseStyle(), "1.2.3", false, opts)
	require.NotEmpty(t, got)
	// The compact variant stacks without the diagonal fields.
	compact := Render(baseStyle(), "1.2.3", true, opts)
	require.NotEmpty(t, compact)
}
