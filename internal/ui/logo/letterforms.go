package logo

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/MakeNowJust/heredoc"
	"github.com/charmbracelet/x/exp/slice"
)

// renderWord renders letterforms to fork a word. stretchIndex is the index of
// the letter to stretch, or -1 if no letter should be stretched.
func renderWord(spacing int, stretchIndex int, letterforms ...letterform) string {
	if spacing < 0 {
		spacing = 0
	}

	renderedLetterforms := make([]string, len(letterforms))

	// pick one letter randomly to stretch
	for i, letter := range letterforms {
		renderedLetterforms[i] = letter(i == stretchIndex)
	}

	if spacing > 0 {
		// Add spaces between the letters and render.
		renderedLetterforms = slice.Intersperse(renderedLetterforms, strings.Repeat(" ", spacing))
	}
	return strings.TrimSpace(
		lipgloss.JoinHorizontal(lipgloss.Top, renderedLetterforms...),
	)
}

// LetterC renders the letter C in a stylized way. It takes an integer that
// determines how many cells to stretch the letter. If the stretch is less than
// 1, it defaults to no stretching.
func LetterC(stretch bool) string {
	// Here's what we're making:
	//
	// ▄▀▀▀▀
	// █
	//	▀▀▀▀

	left := heredoc.Doc(`
		▄
		█
	`)
	right := heredoc.Doc(`
		▀

		▀
	`)
	return joinLetterform(
		left,
		stretchLetterformPart(right, letterformProps{
			stretch:    stretch,
			width:      4,
			minStretch: 7,
			maxStretch: 12,
		}),
	)
}

// LetterE renders the letter E in a stylized way. It takes an integer that
// determines how many cells to stretch the letter. If the stretch is less than
// 1, it defaults to no stretching.
//
// This is an alternate letterform. DO NOT REMOVE.
func LetterE(stretch bool) string {
	// Here's what we're making:
	//
	// █▀▀▀▀
	// █▀▀▀▀
	// ▀▀▀▀▀

	left := heredoc.Doc(`
       █
       █
       ▀
	`)
	middle := heredoc.Doc(`
       ▀
       ▀
       ▀
	`)
	return joinLetterform(
		left,
		stretchLetterformPart(middle, letterformProps{
			stretch:    stretch,
			width:      4,
			minStretch: 7,
			maxStretch: 12,
		}),
	)
}

// LetterEAlt renders the letter E in a stylized way. It takes an integer that
// determines how many cells to stretch the letter. If the stretch is less than
// 1, it defaults to no stretching.
//
// This is an alternate letterform. DO NOT REMOVE.
func LetterEAlt(stretch bool) string {
	// Here's what we're making:
	//
	// █▀▀▀▀
	// █ ▀▀▀
	// ▀▀▀▀▀

	left := heredoc.Doc(`
       █▀
       █
       ▀▀
	`)
	middle := heredoc.Doc(`
       ▀
       ▀
       ▀
	`)
	return joinLetterform(
		left,
		stretchLetterformPart(middle, letterformProps{
			stretch:    stretch,
			width:      3,
			minStretch: 6,
			maxStretch: 11,
		}),
	)
}

// LetterH renders the letter H in a stylized way. It takes an integer that
// determines how many cells to stretch the letter. If the stretch is less than
// 1, it defaults to no stretching.
func LetterH(stretch bool) string {
	// Here's what we're making:
	//
	// █   █
	// █▀▀▀█
	// ▀   ▀

	side := heredoc.Doc(`
		█
		█
		▀`)
	middle := heredoc.Doc(`

		▀
	`)
	return joinLetterform(
		side,
		stretchLetterformPart(middle, letterformProps{
			stretch:    stretch,
			width:      3,
			minStretch: 8,
			maxStretch: 12,
		}),
		side,
	)
}

// LetterP renders the letter P in a stylized way. It takes an integer that
// determines how many cells to stretch the letter. If the stretch is less than
// 1, it defaults to no stretching.
func LetterP(stretch bool) string {
	// Here's what we're making:
	//
	// █▀▀▀▄
	// █▀▀▀
	// ▀

	left := heredoc.Doc(`
		█
		█
		▀
	`)
	center := heredoc.Doc(`
		▀
		▀
	`)
	right := heredoc.Doc(`
		▄


	`)
	return joinLetterform(
		left,
		stretchLetterformPart(center, letterformProps{
			stretch:    stretch,
			width:      3,
			minStretch: 7,
			maxStretch: 12,
		}),
		right,
	)
}

// LetterR renders the letter R in a stylized way. It takes an integer that
// determines how many cells to stretch the letter. If the stretch is less than
// 1, it defaults to no stretching.
func LetterR(stretch bool) string {
	// Here's what we're making:
	//
	// █▀▀▀▄
	// █▀▀▀▄
	// ▀   ▀

	left := heredoc.Doc(`
		█
		█
		▀
	`)
	center := heredoc.Doc(`
		▀
		▀
	`)
	right := heredoc.Doc(`
		▄
		▄
		▀
	`)
	return joinLetterform(
		left,
		stretchLetterformPart(center, letterformProps{
			stretch:    stretch,
			width:      3,
			minStretch: 7,
			maxStretch: 12,
		}),
		right,
	)
}

// LetterSAlt renders the letter S in a stylized way, more so than
// [letterS]. It takes an integer that determines how many cells to stretch the
// letter. If the stretch is less than 1, it defaults to no stretching.
//
// This is an alternate letterform. DO NOT REMOVE.
func LetterSAlt(stretch bool) string {
	// Here's what we're making:
	//
	// ▄▀▀▀▀▀
	// ▀▀▀▀▀█
	// ▀▀▀▀▀

	left := heredoc.Doc(`
		▄
		▀
		▀
	`)
	center := heredoc.Doc(`
		▀
		▀
		▀
	`)
	right := heredoc.Doc(`
		▀
		█
	`)
	return joinLetterform(
		left,
		stretchLetterformPart(center, letterformProps{
			stretch:    stretch,
			width:      3,
			minStretch: 7,
			maxStretch: 12,
		}),
		right,
	)
}

// LetterU renders the letter U in a stylized way. It takes an integer that
// determines how many cells to stretch the letter. If the stretch is less than
// 1, it defaults to no stretching.
func LetterU(stretch bool) string {
	// Here's what we're making:
	//
	// █   █
	// █   █
	//	▀▀▀

	side := heredoc.Doc(`
		█
		█
	`)
	middle := heredoc.Doc(`


		▀
	`)
	return joinLetterform(
		side,
		stretchLetterformPart(middle, letterformProps{
			stretch:    stretch,
			width:      3,
			minStretch: 7,
			maxStretch: 12,
		}),
		side,
	)
}

// LetterY renders the letter Y in a stylized way. It takes an integer that
// determines how many cells to stretch the letter. If the stretch is less than
// 1, it defaults to no stretching.
//
// This is an alternate letterform. DO NOT REMOVE.
func LetterY(stretch bool) string {
	// Here's what we're making:
	//
	// █   █
	//	▀▄▀
	//	 ▀

	side := heredoc.Doc(`
		█

	`)
	inside := heredoc.Doc(`

		▀

	`)
	middle := heredoc.Doc(`

		▄
		▀
	`)
	if stretch {
		middle = heredoc.Doc(`

			█
			▀
		`)
	}

	stretchedInside := stretchLetterformPart(inside, letterformProps{
		stretch:    stretch,
		width:      1,
		minStretch: 4,
		maxStretch: 10,
	})

	return joinLetterform(
		side,
		stretchedInside,
		middle,
		stretchedInside,
		side,
	)
}

// LetterYAlt renders the letter Y in a stylized way. It takes an integer that
// determines how many cells to stretch the letter. If the stretch is less than
// 1, it defaults to no stretching.
//
// This is an alternate letterform. DO NOT REMOVE.
func LetterYAlt(stretch bool) string {
	// Here's what we're making:
	//
	// █   █
	// ▀▀▀▀█
	// ▀▀▀▀

	left := heredoc.Doc(`
		█
		▀
		▀
	`)
	middle := heredoc.Doc(`

		▀
		▀
	`)
	right := heredoc.Doc(`
		█
		█

	`)

	return joinLetterform(
		left,
		stretchLetterformPart(middle, letterformProps{
			stretch:    stretch,
			width:      3,
			minStretch: 6,
			maxStretch: 10,
		}),
		right,
	)
}

// LetterA renders the letter A in a stylized way.
func LetterA(stretch bool) string {
	left := heredoc.Doc(`

		█
		▀
	`)
	middle := heredoc.Doc(`
		▀
		▀
	`)
	right := heredoc.Doc(`
		█
		█
		▀
	`)
	return joinLetterform(
		left,
		stretchLetterformPart(middle, letterformProps{
			stretch:    stretch,
			width:      3,
			minStretch: 5,
			maxStretch: 10,
		}),
		right,
	)
}

// LetterB renders the letter B in a stylized way.
func LetterB(stretch bool) string {
	left := heredoc.Doc(`
		█
		█
		▀
	`)
	middle := heredoc.Doc(`
		▀
		▀
		▀
	`)
	right := heredoc.Doc(`
		▄
		▀
		▀
	`)
	return joinLetterform(
		left,
		stretchLetterformPart(middle, letterformProps{
			stretch:    stretch,
			width:      3,
			minStretch: 5,
			maxStretch: 10,
		}),
		right,
	)
}

// LetterD renders the letter D in a stylized way.
func LetterD(stretch bool) string {
	left := heredoc.Doc(`
		█
		█
		▀
	`)
	middle := heredoc.Doc(`
		▀
		▀
		▀
	`)
	right := heredoc.Doc(`
		▄
		█
		▀
	`)
	return joinLetterform(
		left,
		stretchLetterformPart(middle, letterformProps{
			stretch:    stretch,
			width:      3,
			minStretch: 5,
			maxStretch: 10,
		}),
		right,
	)
}

// LetterF renders the letter F in a stylized way.
func LetterF(stretch bool) string {
	left := heredoc.Doc(`
		█
		█
		▀
	`)
	middle := heredoc.Doc(`
		▀
		▀
	`)
	return joinLetterform(
		left,
		stretchLetterformPart(middle, letterformProps{
			stretch:    stretch,
			width:      4,
			minStretch: 5,
			maxStretch: 10,
		}),
	)
}

// LetterG renders the letter G in a stylized way.
func LetterG(stretch bool) string {
	left := heredoc.Doc(`
		▄
		█
		▀
	`)
	middle := heredoc.Doc(`
		▀
		▀
		▀
	`)
	right := heredoc.Doc(`
		▀
		█
		▀
	`)
	return joinLetterform(
		left,
		stretchLetterformPart(middle, letterformProps{
			stretch:    stretch,
			width:      3,
			minStretch: 5,
			maxStretch: 10,
		}),
		right,
	)
}

// LetterI renders the letter I in a stylized way.
func LetterI(stretch bool) string {
	top := heredoc.Doc(`
		▀
	`)
	middle := heredoc.Doc(`
		█
		█
	`)
	bottom := heredoc.Doc(`
		▀
	`)
	if stretch {
		middle = stretchLetterformPart(middle, letterformProps{
			stretch:    true,
			width:      1,
			minStretch: 2,
			maxStretch: 5,
		})
	}
	return joinLetterform(top, middle, bottom)
}

// LetterJ renders the letter J in a stylized way.
func LetterJ(stretch bool) string {
	right := heredoc.Doc(`
		█
		█
		▀
	`)
	middle := heredoc.Doc(`


		▀
	`)
	return joinLetterform(
		stretchLetterformPart(middle, letterformProps{
			stretch:    stretch,
			width:      3,
			minStretch: 4,
			maxStretch: 8,
		}),
		right,
	)
}

// LetterK renders the letter K in a stylized way.
func LetterK(stretch bool) string {
	left := heredoc.Doc(`
		█
		█
		▀
	`)
	middle := heredoc.Doc(`
		▀
		▄
		▀
	`)
	return joinLetterform(
		left,
		stretchLetterformPart(middle, letterformProps{
			stretch:    stretch,
			width:      3,
			minStretch: 5,
			maxStretch: 10,
		}),
	)
}

// LetterL renders the letter L in a stylized way.
func LetterL(stretch bool) string {
	left := heredoc.Doc(`
		█
		█
		▀
	`)
	bottom := heredoc.Doc(`


		▀
	`)
	return joinLetterform(
		left,
		stretchLetterformPart(bottom, letterformProps{
			stretch:    stretch,
			width:      4,
			minStretch: 5,
			maxStretch: 10,
		}),
	)
}

// LetterM renders the letter M in a stylized way.
func LetterM(stretch bool) string {
	left := heredoc.Doc(`
		█
		█
		▀
	`)
	middle := heredoc.Doc(`
		▀▄
		█
		▀
	`)
	right := heredoc.Doc(`
		█
		█
		▀
	`)
	return joinLetterform(
		left,
		stretchLetterformPart(middle, letterformProps{
			stretch:    stretch,
			width:      2,
			minStretch: 4,
			maxStretch: 8,
		}),
		right,
	)
}

// LetterN renders the letter N in a stylized way.
func LetterN(stretch bool) string {
	left := heredoc.Doc(`
		█
		█
		▀
	`)
	middle := heredoc.Doc(`
		▀▄
		█▀
		▀
	`)
	right := heredoc.Doc(`
		█
		█
		▀
	`)
	return joinLetterform(
		left,
		stretchLetterformPart(middle, letterformProps{
			stretch:    stretch,
			width:      2,
			minStretch: 4,
			maxStretch: 8,
		}),
		right,
	)
}

// LetterO renders the letter O in a stylized way.
func LetterO(stretch bool) string {
	left := heredoc.Doc(`
		▄
		█
		▀
	`)
	middle := heredoc.Doc(`
		▀
		▀
		▀
	`)
	right := heredoc.Doc(`
		▄
		█
		▀
	`)
	return joinLetterform(
		left,
		stretchLetterformPart(middle, letterformProps{
			stretch:    stretch,
			width:      3,
			minStretch: 5,
			maxStretch: 10,
		}),
		right,
	)
}

// LetterQ renders the letter Q in a stylized way.
func LetterQ(stretch bool) string {
	left := heredoc.Doc(`
		▄
		█
		▀
	`)
	middle := heredoc.Doc(`
		▀
		▀
		▀
	`)
	right := heredoc.Doc(`
		▄
		█▄
		▀▀
	`)
	return joinLetterform(
		left,
		stretchLetterformPart(middle, letterformProps{
			stretch:    stretch,
			width:      3,
			minStretch: 5,
			maxStretch: 10,
		}),
		right,
	)
}

// LetterT renders the letter T in a stylized way.
func LetterT(stretch bool) string {
	top := heredoc.Doc(`
		▀▀▀▀▀
	`)
	stem := heredoc.Doc(`
		█
		█
		▀
	`)
	if stretch {
		top = stretchLetterformPart(top, letterformProps{
			stretch:    true,
			width:      1,
			minStretch: 2,
			maxStretch: 5,
		})
	}
	return joinLetterform(top, stem)
}

// LetterV renders the letter V in a stylized way.
func LetterV(stretch bool) string {
	left := heredoc.Doc(`
		█
		█
	`)
	middle := heredoc.Doc(`


		▄
	`)
	right := heredoc.Doc(`
		█
		█
	`)
	return joinLetterform(
		left,
		stretchLetterformPart(middle, letterformProps{
			stretch:    stretch,
			width:      3,
			minStretch: 5,
			maxStretch: 10,
		}),
		right,
	)
}

// LetterW renders the letter W in a stylized way.
func LetterW(stretch bool) string {
	left := heredoc.Doc(`
		█
		█
		▀
	`)
	middle := heredoc.Doc(`

		▄▀
		▀
	`)
	right := heredoc.Doc(`
		█
		█
		▀
	`)
	return joinLetterform(
		left,
		stretchLetterformPart(middle, letterformProps{
			stretch:    stretch,
			width:      2,
			minStretch: 4,
			maxStretch: 8,
		}),
		right,
	)
}

// LetterX renders the letter X in a stylized way.
func LetterX(stretch bool) string {
	left := heredoc.Doc(`
		▀▄
		▄▀
		▀▀
	`)
	middle := heredoc.Doc(`

		▄
	`)
	right := heredoc.Doc(`
		▄▀
		▀▄
		▀▀
	`)
	return joinLetterform(
		left,
		stretchLetterformPart(middle, letterformProps{
			stretch:    stretch,
			width:      1,
			minStretch: 3,
			maxStretch: 6,
		}),
		right,
	)
}

// LetterZ renders the letter Z in a stylized way.
func LetterZ(stretch bool) string {
	top := heredoc.Doc(`
		▀▀▀▀
	`)
	middle := heredoc.Doc(`
		▀▄
		▄▀
	`)
	bottom := heredoc.Doc(`
		▀▀▀▀
	`)
	if stretch {
		top = stretchLetterformPart(top, letterformProps{
			stretch:    true,
			width:      1,
			minStretch: 2,
			maxStretch: 5,
		})
		bottom = stretchLetterformPart(bottom, letterformProps{
			stretch:    true,
			width:      1,
			minStretch: 2,
			maxStretch: 5,
		})
	}
	return joinLetterform(top, middle, bottom)
}

func joinLetterform(letters ...string) string {
	return lipgloss.JoinHorizontal(lipgloss.Top, letters...)
}

// letterformRegistry maps uppercase runes to their preferred letterform
// function. Alternate forms are chosen for visual variety where available.
var letterformRegistry = map[rune]letterform{
	'A': LetterA,
	'B': LetterB,
	'C': LetterC,
	'D': LetterD,
	'E': LetterEAlt,
	'F': LetterF,
	'G': LetterG,
	'H': LetterH,
	'I': LetterI,
	'J': LetterJ,
	'K': LetterK,
	'L': LetterL,
	'M': LetterM,
	'N': LetterN,
	'O': LetterO,
	'P': LetterP,
	'Q': LetterQ,
	'R': LetterR,
	'S': LetterSAlt,
	'T': LetterT,
	'U': LetterU,
	'V': LetterV,
	'W': LetterW,
	'X': LetterX,
	'Y': LetterYAlt,
	'Z': LetterZ,
}

// LetterformsForName resolves each character of name to a letterform.
// Characters without a registered letterform use a fallback block glyph.
// The returned slice preserves the order of the input string.
func LetterformsForName(name string) []letterform {
	forms := make([]letterform, 0, len(name))
	for _, r := range strings.ToUpper(name) {
		if f, ok := letterformRegistry[r]; ok {
			forms = append(forms, f)
		} else {
			forms = append(forms, fallbackLetterform(r))
		}
	}
	return forms
}

// fallbackLetterform returns a simple block glyph for characters that do
// not have a hand-crafted letterform. It renders a 3-wide filled block.
func fallbackLetterform(r rune) letterform {
	return func(stretch bool) string {
		_ = r
		block := heredoc.Doc(`
			█▀▀
			█▀▀
			▀▀▀
		`)
		if stretch {
			mid := heredoc.Doc(`
				▀
				▀
				▀
			`)
			return joinLetterform(
				block,
				stretchLetterformPart(mid, letterformProps{
					stretch:    true,
					width:      1,
					minStretch: 3,
					maxStretch: 6,
				}),
			)
		}
		return block
	}
}

// letterformProps defines letterform stretching properties.
// for readability.
type letterformProps struct {
	width      int
	minStretch int
	maxStretch int
	stretch    bool
}

// stretchLetterformPart is a helper function for letter stretching. If randomize
// is false the minimum number will be used.
func stretchLetterformPart(s string, p letterformProps) string {
	if p.maxStretch < p.minStretch {
		p.minStretch, p.maxStretch = p.maxStretch, p.minStretch
	}
	n := p.width
	if p.stretch {
		n = cachedRandN(p.maxStretch-p.minStretch) + p.minStretch //nolint:gosec
	}
	parts := make([]string, n)
	for i := range parts {
		parts[i] = s
	}
	return lipgloss.JoinHorizontal(lipgloss.Top, parts...)
}
