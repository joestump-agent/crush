package model

import (
	"cmp"
	"fmt"
	"net"
	"os"
	"os/user"
	"strings"
	"sync"
	"time"

	"charm.land/lipgloss/v2"
	"charm.land/x/nerdfont"
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/usage"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

const (
	headerDiag           = "╱"
	minHeaderDiags       = 3
	leftPadding          = 1
	rightPadding         = 1
	diagToDetailsSpacing = 1 // space between diagonal pattern and details section
)

// defaultWorkingDirFormat is used when options.tui.working_dir_format is
// unset. It mirrors the familiar user@host:cwd shell prompt so the header
// stays unambiguous when hopping between hosts.
const defaultWorkingDirFormat = "{user}@{host}:{cwd}"

// currentUserHost resolves the current username and hostname once per
// process. The hostname is shortened to its first label so long FQDNs do
// not crowd the header.
var currentUserHost = sync.OnceValue(func() userHost {
	host, err := os.Hostname()
	if err != nil {
		host = ""
	}
	name := ""
	if u, err := user.Current(); err == nil {
		name = u.Username
	}
	if name == "" {
		name = cmp.Or(os.Getenv("USER"), os.Getenv("USERNAME"), os.Getenv("LOGNAME"))
	}
	return userHost{name: shortUsername(name), host: shortHostname(host)}
})

type userHost struct {
	name string
	host string
}

// shortHostname reduces a hostname to its first DNS label so long FQDNs do
// not crowd the header. IP literals are left intact and an empty hostname
// falls back to "localhost".
func shortHostname(host string) string {
	if host == "" {
		return "localhost"
	}
	if net.ParseIP(host) != nil {
		return host
	}
	if label, _, ok := strings.Cut(host, "."); ok && label != "" {
		return label
	}
	return host
}

// shortUsername strips a Windows-style DOMAIN\ prefix from a username.
func shortUsername(name string) string {
	if _, short, ok := strings.Cut(name, `\`); ok && short != "" {
		return short
	}
	return name
}

// formatWorkingDir expands {cwd}, {user} and {host} placeholders in a
// working directory format string. Unknown placeholders are left verbatim.
// A blank format falls back to defaultWorkingDirFormat.
func formatWorkingDir(format, cwd, user, host string) string {
	if strings.TrimSpace(format) == "" {
		format = defaultWorkingDirFormat
	}
	// Sequential ReplaceAll avoids building a Replacer trie on every frame.
	out := strings.ReplaceAll(format, "{host}", host)
	out = strings.ReplaceAll(out, "{user}", user)
	return strings.ReplaceAll(out, "{cwd}", cwd)
}

type header struct {
	// cached logo and compact logo
	logo        string
	compactLogo string

	com     *common.Common
	width   int
	compact bool
}

// newHeader creates a new header model.
func newHeader(com *common.Common) *header {
	h := &header{
		com: com,
	}
	h.refresh()
	return h
}

// refresh rebuilds cached logo strings using the current styles. Call
// after the theme changes.
func (h *header) refresh() {
	t := h.com.Styles
	isHyper := h.com.IsHyper()
	charm := "Charm™"
	if !isHyper {
		charm = " " + charm
	}
	name := h.com.AppNameUpper()
	if isHyper {
		name = "HYPER" + name
	}
	h.compactLogo = t.Header.Charm.Render(charm) + " " +
		styles.ApplyBoldForegroundGrad(t.Header.LogoGradCanvas, name, t.Header.LogoGradFromColor, t.Header.LogoGradToColor) + " "
	// Force drawHeader to re-render the wide logo on the next frame.
	h.width = 0
	h.logo = ""
}

// drawHeader draws the header for the given session. lspErrorCount comes
// from the UI's memoized LSP state: drawing runs on every frame and must not
// probe the workspace (a synchronous HTTP round-trip in client/server mode).
func (h *header) drawHeader(
	scr uv.Screen,
	area uv.Rectangle,
	session *session.Session,
	compact bool,
	detailsOpen bool,
	width int,
	lspErrorCount int,
	hyperCredits *int,
	usageMeters []usage.Meter,
	gitBranch string,
	runningSubAgents int,
	backgroundJobs int,
	contextWindow int64,
) {
	t := h.com.Styles
	if width != h.width || compact != h.compact {
		h.logo = renderLogo(h.com.Styles, compact, h.com.IsHyper(), width, h.com.AppName())
	}

	h.width = width
	h.compact = compact

	if !compact || session == nil {
		uv.NewStyledString(h.logo).Draw(scr, area)
		return
	}

	if session.ID == "" {
		return
	}

	var b strings.Builder
	b.WriteString(h.compactLogo)

	availDetailWidth := width - leftPadding - rightPadding - lipgloss.Width(b.String()) - minHeaderDiags - diagToDetailsSpacing
	details := renderHeaderDetails(
		h.com,
		session,
		lspErrorCount,
		detailsOpen,
		availDetailWidth,
		hyperCredits,
		usageMeters,
		gitBranch,
		runningSubAgents,
		backgroundJobs,
		contextWindow,
	)

	remainingWidth := width -
		lipgloss.Width(b.String()) -
		lipgloss.Width(details) -
		leftPadding -
		rightPadding -
		diagToDetailsSpacing

	if remainingWidth > 0 {
		b.WriteString(t.Header.Diagonals.Render(
			strings.Repeat(headerDiag, max(minHeaderDiags, remainingWidth)),
		))
		b.WriteString(" ")
	}

	b.WriteString(details)

	view := uv.NewStyledString(
		t.Header.Wrapper.Padding(0, rightPadding, 0, leftPadding).Render(b.String()),
	)
	view.Draw(scr, area)
}

// renderHeaderDetails renders the details section of the header.
func renderHeaderDetails(
	com *common.Common,
	session *session.Session,
	lspErrorCount int,
	detailsOpen bool,
	availWidth int,
	hyperCredits *int,
	usageMeters []usage.Meter,
	gitBranch string,
	runningSubAgents int,
	backgroundJobs int,
	contextWindow int64,
) string {
	t := com.Styles

	var parts []string

	// Subagents work out of sight in compact mode, so the header carries
	// a live count of how many are still going.
	if runningSubAgents > 0 {
		parts = append(parts, t.Header.Percentage.Render(fmt.Sprintf(
			"%s %d", subAgentSpinner(time.Now()), runningSubAgents,
		)))
	}

	if backgroundJobs > 0 {
		parts = append(parts, t.Header.Percentage.Render(backgroundJobsLabel(backgroundJobs)))
	}

	if lspErrorCount > 0 {
		parts = append(parts, t.LSP.ErrorDiagnostic.Render(fmt.Sprintf("%s%d", nerdfont.Glyph(styles.LSPErrorIcon, "E"), lspErrorCount)))
	}

	// The window of the current session's model, which may not be the default.
	if contextWindow > 0 {
		percentage := (float64(session.CompletionTokens+session.PromptTokens) / float64(contextWindow)) * 100
		percentageText := fmt.Sprintf("%d%%", int(percentage))
		if session.EstimatedUsage {
			percentageText = "~" + percentageText
		}
		formattedPercentage := t.Header.Percentage.Render(percentageText)
		parts = append(parts, formattedPercentage)
	}

	if com.IsHyper() && hyperCredits != nil {
		hc := t.Header.HypercreditIcon.Render(styles.HypercreditIcon) + " " + t.Header.Percentage.Render(common.FormatCredits(*hyperCredits))
		parts = append(parts, hc)
	}

	// Show the meters the model in use draws from by tag and share used.
	if len(usageMeters) > 0 {
		segments := make([]string, 0, len(usageMeters))
		for _, meter := range usageMeters {
			if meter.IsFraction() {
				segments = append(segments, fmt.Sprintf("%s %d%%", meter.Tag(), meter.PercentUsed()))
			} else {
				// An amount rather than a share, such as a credit balance.
				segments = append(segments, fmt.Sprintf("%s %g", meter.Tag(), meter.Left))
			}
		}
		quota := t.Header.HypercreditIcon.Render(styles.HypercreditIcon) + " " +
			t.Header.Percentage.Render(strings.Join(segments, " · "))
		parts = append(parts, quota)
	}

	const keystroke = "ctrl+d"
	if detailsOpen {
		parts = append(parts, t.Header.Keystroke.Render(keystroke)+t.Header.KeystrokeTip.Render(" close"))
	} else {
		parts = append(parts, t.Header.Keystroke.Render(keystroke)+t.Header.KeystrokeTip.Render(" open "))
	}

	dot := t.Header.Separator.Render(" • ")
	metadata := strings.Join(parts, dot)
	metadata = dot + metadata

	const dirTrimLimit = 4
	cwd := fsext.DirTrim(fsext.PrettyPath(com.Workspace.WorkingDir()), dirTrimLimit)

	format := ""
	if cfg := com.Config().Options.TUI; cfg != nil {
		format = cfg.WorkingDirFormat
	}
	uh := currentUserHost()
	dir := formatWorkingDir(format, cwd, uh.name, uh.host)
	// Truncation drops from the right, which is where the metadata lives.
	// When the formatted directory would crowd out the metadata, fall back
	// to the bare path rather than losing the token usage and keystroke hint.
	if lipgloss.Width(dir+metadata) > availWidth && lipgloss.Width(cwd+metadata) <= availWidth {
		dir = cwd
	}
	dirStr := t.Header.WorkingDir.Render(dir)
	if gitBranch != "" {
		// Reserve space for the separator between branch and path and
		// at least some of the path.
		branchSep := t.Header.Separator.Render(" • ")
		maxBranchWidth := max(0, availWidth-lipgloss.Width(metadata)-lipgloss.Width(cwd)-lipgloss.Width(branchSep))
		if maxBranchWidth > 0 {
			truncBranch := ansi.Truncate(gitBranch, maxBranchWidth, "…")
			dirStr = t.Header.GitBranch.Render(truncBranch) + branchSep + dirStr
		}
	}
	result := dirStr + metadata
	return ansi.Truncate(result, max(0, availWidth), "…")
}

// backgroundJobsLabel counts background jobs, as in "1 job" or "3 jobs".
func backgroundJobsLabel(n int) string {
	if n == 1 {
		return "1 job"
	}
	return fmt.Sprintf("%d jobs", n)
}
