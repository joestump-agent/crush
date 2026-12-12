package model

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"log/slog"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/agent/hyper"
	"github.com/charmbracelet/crush/internal/agent/notify"
	agenttools "github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/app"
	"github.com/charmbracelet/crush/internal/clipboard"
	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/event"
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/history"
	"github.com/charmbracelet/crush/internal/home"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/pinentry"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/scheduler"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/skills"
	"github.com/charmbracelet/crush/internal/sshaskpass"
	"github.com/charmbracelet/crush/internal/stringext"
	"github.com/charmbracelet/crush/internal/ui/attachments"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/completions"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	fimage "github.com/charmbracelet/crush/internal/ui/image"
	"github.com/charmbracelet/crush/internal/ui/logo"
	"github.com/charmbracelet/crush/internal/ui/notification"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/ui/textarea"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/charmbracelet/crush/internal/usage"
	"github.com/charmbracelet/crush/internal/version"
	"github.com/charmbracelet/crush/internal/workspace"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/ultraviolet/layout"
	"github.com/charmbracelet/ultraviolet/screen"
	"github.com/charmbracelet/x/editor"
	xstrings "github.com/charmbracelet/x/exp/strings"
	a2uievent "github.com/joestump-agent/a2tea/event"
)

// Compact mode breakpoints.
const (
	compactModeWidthBreakpoint  = 120
	compactModeHeightBreakpoint = 30
)

// If pasted text has more than 10 newlines, treat it as a file attachment.
const pasteLinesThreshold = 10

// If pasted text has more than 1000 columns, treat it as a file attachment.
const pasteColsThreshold = 1000

// Session details panel max height.
const sessionDetailsMaxHeight = 20

// hyperCreditsPollInterval is how often the Hyper credits balance is
// refreshed while no session is running.
const hyperCreditsPollInterval = 60 * time.Second

// gitBranchPollInterval is how often the workspace's checked-out branch is
// re-read. A checkout emits no event Crush can subscribe to, so the branch
// has to be polled to stay current.
const gitBranchPollInterval = 5 * time.Second

// gitBranchBlurredPollInterval replaces gitBranchPollInterval while the
// terminal window is known to be unfocused. Each poll also wakes the TTL
// backstop, which re-probes every workspace state and redraws, so an idle,
// unfocused Crush polls rarely. The branch is read again on focus.
const gitBranchBlurredPollInterval = 30 * time.Second

// gitBranchFetchTimeout bounds one branch read. Locally this is a file
// read; in client/server mode it is a request to the server.
const gitBranchFetchTimeout = 10 * time.Second

// TextareaMaxHeight is the maximum height of the prompt textarea.
const TextareaMaxHeight = 15

// editorHeightMargin is the vertical margin added to the textarea height to
// account for the attachments row (top) and bottom margin.
const editorHeightMargin = 2

// TextareaMinHeight is the minimum height of the prompt textarea.
const TextareaMinHeight = 3

// uiFocusState represents the current focus state of the UI.
type uiFocusState uint8

// Possible uiFocusState values.
const (
	uiFocusNone uiFocusState = iota
	uiFocusEditor
	uiFocusMain
	uiFocusSidebar
)

type uiState uint8

// Possible uiState values.
const (
	uiOnboarding uiState = iota
	uiInitialize
	uiLanding
	uiChat
)

type uiInputMode uint8

const (
	uiInputModeCode uiInputMode = iota
	uiInputModePlan
)

type openEditorMsg struct {
	Text string
}

type shellResultMsg struct {
	PendingID string // ID of the pending ShellItem to update.
	Command   string
	Output    string
	ExitCode  int
}

// bangRun identifies a bang-mode shell command by the session it ran in.
type bangRun struct{ sessionID, command string }

// shellStreamMsg carries incremental output from a streaming shell command.
type shellStreamMsg struct {
	PendingID string
	Chunk     string
	streamCh  <-chan string // unexported; used to continue draining
}

type (
	// cancelTimerExpiredMsg is sent when the cancel timer expires.
	cancelTimerExpiredMsg struct{}
	// userCommandsLoadedMsg is sent when user commands are loaded. It also
	// carries the skill catalog the command list was built from, so the
	// '/' completions popup gets descriptions off the same single load.
	userCommandsLoadedMsg struct {
		Commands     []commands.CustomCommand
		SkillEntries []skills.CatalogEntry
	}
	// mcpPromptsLoadedMsg is sent when mcp prompts are loaded.
	mcpPromptsLoadedMsg struct {
		Prompts []commands.MCPPrompt
	}
	// mcpStateChangedMsg is sent when there is a change in MCP client states.
	mcpStateChangedMsg struct {
		states map[string]mcp.ClientInfo
	}
	// skillsOverridesLoadedMsg carries the repository-scoped skill toggle
	// sets after a workspace fetch so the sidebar and the toggles dialog
	// can filter without blocking on workspace calls during render.
	skillsOverridesLoadedMsg struct {
		disabled map[string]bool
		enabled  map[string]bool
	}
	// sendMessageMsg is sent to send a message.
	// currently only used for mcp prompts.
	sendMessageMsg struct {
		Content     string
		Attachments []message.Attachment
	}

	// closeDialogMsg is sent to close the current dialog.
	closeDialogMsg struct{}

	// skillsRefreshedMsg is sent after a skill reload or toggle finishes so
	// the skills dialog (if open) can refresh in place.
	skillsRefreshedMsg struct {
		info string
	}

	// hyperRefreshDoneMsg is sent after a silent Hyper OAuth refresh
	// finishes. It carries the original model-selection action so the
	// selection can be resumed.
	hyperRefreshDoneMsg struct {
		action dialog.ActionSelectModel
	}

	// copyChatHighlightMsg is sent to copy the current chat highlight to clipboard.
	copyChatHighlightMsg struct{}

	// sessionFilesUpdatesMsg is sent when the files for this session have been updated
	sessionFilesUpdatesMsg struct {
		sessionFiles []SessionFile
	}

	// creditsUpdatedMsg is sent when the remaining Hyper credits have been
	// fetched from the API. credits is nil when the team has hypercredit
	// display disabled.
	creditsUpdatedMsg struct {
		credits *int
	}

	// modelsDiscoveryReloadedMsg is sent after a model-discovery reload
	// triggered from the /models dialog completes. It carries the number of
	// newly discovered models (or an error) so the dialog can refresh its
	// list and the user can be told what happened.
	modelsDiscoveryReloadedMsg struct {
		added int
		err   error
	}
	// hyperCreditsPollMsg is sent by the Hyper credits poll timer.
	hyperCreditsPollMsg struct{}

	// gitBranchUpdatedMsg carries the workspace's checked-out branch. branch
	// is empty when the workspace is not a Git repository or HEAD is
	// detached.
	gitBranchUpdatedMsg struct {
		branch string
	}

	// gitBranchPollMsg is sent by the git branch poll timer. gen is the
	// poll generation the timer was armed for.
	gitBranchPollMsg struct{ gen uint64 }
)

// UI represents the main user interface model.
type UI struct {
	com          *common.Common
	session      *session.Session
	sessionFiles []SessionFile

	// wheelRemainder carries the fractional part of scaled wheel deltas so
	// scroll speeds below 1 still accumulate into whole lines over time.
	wheelRemainder float64

	// keeps track of read files while we don't have a session id
	sessionFileReads []string

	// initialSessionID is set when loading a specific session on startup.
	initialSessionID string
	// continueLastSession is set to continue the most recent session on startup.
	continueLastSession bool

	lastUserMessageTime int64

	// The width and height of the terminal in cells.
	width  int
	height int
	layout uiLayout

	isTransparent bool

	// mouseEnabled controls whether Bubble Tea mouse reporting is active.
	// When false, the terminal emulator (or tmux) handles text selection,
	// copy/paste, right-click, and scrolling instead of Crush.
	mouseEnabled bool

	// themeKey identifies the currently applied theme so applyTheme can
	// skip the expensive style rebuild when switching to a provider that
	// resolves to the same theme.
	themeKey string

	// userThemeSelected records that the user explicitly chose a theme
	// during this session. It guards against provider-driven theme swaps
	// discarding that choice, even in client/server mode where the
	// config round-trip may not reflect the selection immediately.
	userThemeSelected bool

	// hostTheme tracks the theme a host application pushes through the
	// server (see hosttheme.go).
	hostTheme hostThemeState

	focus uiFocusState
	state uiState
	mode  uiInputMode

	// Frame memoization (see framecache.go). scrollOnlyUpdate is set by
	// handlers that change nothing but the chat scroll position; frameDirty
	// overrides it when a layout change happens in the same update.
	frames           *frameCache
	scrollOnlyUpdate bool
	frameDirty       bool
	frameSkipPut     bool
	frameGCArmed     bool
	// canvas is the screen buffer View draws into. It is reused across
	// frames and only reallocated when the terminal size changes; Draw
	// clears it before drawing anything.
	canvas uv.ScreenBuffer
	// planReadySessionID holds the session whose plan run emitted the
	// plan-ready marker but has not been confirmed for execution yet. It
	// lets the user reopen the handoff prompt after dismissing it.
	planReadySessionID string
	// modeSwitching is true while the async agent-model update kicked off
	// by setInputMode is still in flight; sending is blocked meanwhile.
	modeSwitching bool
	// modeAdopted is set when mode follows a switch of the shared main
	// agent that another client made (see followMainAgent), and cleared
	// when this client switches.
	modeAdopted bool

	keyMap KeyMap
	keyenh tea.KeyboardEnhancementsMsg

	dialog *dialog.Overlay
	status *Status

	// isCanceling tracks whether the user has pressed escape once to cancel.
	isCanceling bool

	// bangMode tracks whether the editor is in bang (!) shell mode.
	bangMode     bool
	bangWasEmpty bool // true when bang prompt became empty on last keystroke

	// sessionLoad tracks the latest session load, so a superseded one is
	// never applied and the nested transcripts it reads after the apply
	// do not lose the events that arrive meanwhile.
	sessionLoad sessionLoad

	// pendingBangCommand holds a shell command that was issued before
	// the session finished loading. The loadSessionMsg handler creates
	// the pending UI item and starts execution once the chat list is
	// stable, eliminating races between session load and shell output.
	pendingBangCommand string

	// bangCancel cancels a running bang-mode shell command. Nil when no
	// bang command is in progress. Set by runShellCommand, cleared by
	// shellResultMsg. Checked by isAgentBusy and cancelAgent so that
	// Escape works for bang commands the same way it does for agent runs.
	bangCancel context.CancelFunc

	// liveBangRuns counts the bang commands this UI ran, and so shows live,
	// whose stored copy has not arrived yet. That copy is skipped so the
	// command shows once; any other stored one, such as a command another
	// client ran in the session, is shown.
	liveBangRuns map[bangRun]int

	header *header

	// sendProgressBar instructs the TUI to send progress bar updates to the
	// terminal.
	sendProgressBar    bool
	progressBarEnabled bool

	// turnOutcome is the result of the last agent turn (done or error),
	// reported to the terminal until the user has seen it. See
	// trackTurnOutcome.
	turnOutcome tea.ProgramState

	// caps hold different terminal capabilities that we query for.
	caps common.Capabilities

	// Editor components
	textarea textarea.Model

	// Active inline editor replaces the textarea when non-nil.
	activeInline dialog.InlineEditor
	// inlineCursor stores the cursor from the last inline editor
	// Draw call, used by the cursor positioning logic below.
	inlineCursor *tea.Cursor

	// Attachment list
	attachments *attachments.Attachments

	readyPlaceholder   string
	workingPlaceholder string

	// Completions state
	completions              *completions.Completions
	completionsOpen          bool
	completionsTrigger       completions.Trigger
	completionsStartIndex    int
	completionsQuery         string
	completionsPositionStart image.Point // x,y where user typed the trigger

	// lastCompletionEnd tracks the end index of the most recently
	// inserted completion text so that a single backspace can delete
	// the entire inserted path/name at once instead of one character.
	// lastCompletionText is the exact run that was inserted; the range
	// is only honoured while the textarea still holds it, so a whole-value
	// replacement (history recall, paste) cannot make a stale range point
	// at unrelated text that happens to be the same length.
	lastCompletionStart    int
	lastCompletionEnd      int
	lastCompletionText     string
	lastCompletionFilePath string // non-empty when the last completion attached a file
	// mentionAttachments maps a token in the prompt to the attachments it
	// owns, so deleting the token can take the attachment with it. The
	// value is a list because the same token text can appear more than
	// once: two insertions of "/server:prompt" differ only in their
	// resolved bodies, so each gets its own entry here and a backspace
	// pops exactly one. Only tokens put entries here, so a pasted image
	// or a dropped file — which has no token — is never touched.
	mentionAttachments map[string][]string
	// discardedMentions holds attachment keys whose token was deleted before
	// the (asynchronous) read that produces the attachment came back. The
	// attachment is dropped on arrival rather than landing as an orphan chip
	// with nothing in the prompt referring to it.
	discardedMentions map[string]bool
	// promptAttachSeq makes each MCP prompt attachment's key unique, so
	// inserting one prompt twice yields two independently removable chips.
	promptAttachSeq int
	// pendingPromptTrigger is the "/query" text still sitting in the editor
	// while the arguments dialog is open. Cancelling the dialog takes it
	// back out; without that the query lingers and — since prompt names
	// validate "/" tokens — renders as a perfectly good prompt token with
	// no body behind it.
	pendingPromptTrigger struct {
		start int
		text  string
	}

	// promptHighlighter styles @file and /skill tokens inline as the user
	// types. Installed on the textarea via SetHighlighter.
	promptHighlighter *promptHighlighter

	// Chat components
	chat *Chat

	// Inspect mode (#314): viewing a sub-agent's session read-only in
	// the chat while the parent stays the active session. inspecting is
	// nil when not inspecting. The scroll pair and follow flag are the
	// parent chat state captured on entry and restored on exit.
	// inspectRing enumerates the live agent blocks (in transcript order)
	// at the moment inspect mode was entered; ctrl+] cycles it.
	// inspectDispatchTargets marks which ring members are dispatch blocks
	// (vs plain agent tools), so ctrl+x only offers a cancel for them.
	// inspectSeq numbers inspect transitions so a child load that lands
	// after a later one is dropped. inspectWindow holds the transition
	// whose snapshot is in flight: its target session and the message
	// events buffered for it until the snapshot lands (#406).
	// inspectPending is a task session picked from the sessions dialog,
	// waiting for its parent to load. inspectTask caches the viewed
	// agent's workspace task (handle, role, status, current todo),
	// resolved once per inspect load and refreshed by handleAgentTask —
	// never per frame, which would be a workspace round-trip in
	// client/server mode.
	inspecting             *session.Session
	inspectTask            *workspace.AgentTask
	inspectScroll          [2]int
	inspectFollow          bool
	inspectRing            []string
	inspectRingPos         int
	inspectDispatchTargets map[string]bool
	inspectSeq             int
	inspectWindow          *inspectWindow
	inspectPending         *session.Session

	// onboarding state
	onboarding struct {
		yesInitializeSelected bool
	}

	// lspStates / lspDiagnostics memoize the workspace LSP state and
	// per-server severity counts (each probe behind them is a synchronous
	// HTTP round-trip in client/server mode, and the sidebar, landing view,
	// and compact header render them every frame). LSP events refresh them
	// off-thread with a TTL backstop; see lsp.go.
	lspStates        map[string]workspace.LSPClientInfo
	lspDiagnostics   map[string]lsp.DiagnosticCounts
	lspFetchInFlight bool
	// lspRefreshQueued records that an LSP event arrived while a fetch was
	// already in flight; applyLSPStates re-dispatches so the freshest state
	// still lands.
	lspRefreshQueued bool
	lspCheckedAt     time.Time

	// mcpStates memoizes the workspace MCP state (a synchronous probe in
	// client/server mode) and its off-thread refresh bookkeeping. MCP
	// state_changed events refresh it off-thread with a TTL backstop and a
	// retry loop while servers are starting; see mcp.go.
	mcpStates        map[string]mcp.ClientInfo
	mcpFetchInFlight bool
	// mcpRefreshQueued records that a refresh was requested while a fetch
	// was already in flight; applyMCPStates re-dispatches so the freshest
	// state still lands.
	mcpRefreshQueued bool
	mcpCheckedAt     time.Time
	// mcpStartingRetries counts the consecutive starting-state re-probes
	// driving the retry loop's exponential backoff. Event-driven refreshes
	// renew the budget; settled states reset it.
	mcpStartingRetries int

	// skills
	skillStates []*skills.SkillState
	// skillsDisabledOverrides mirrors the repository-scoped disabled set
	// so the sidebar can filter without blocking on workspace calls.
	skillsDisabledOverrides map[string]bool
	// skillsEnabledOverrides mirrors the repository-scoped enabled set
	// (config-disabled skills re-enabled for this repository).
	skillsEnabledOverrides map[string]bool
	// skillItems caches the sidebar's skill list; see skillStatusItems.
	skillItems    []skillStatusItem
	skillItemsCfg *config.Config

	// skillCatalog is the effective visible skill set (post-override,
	// post-disable) with frontmatter descriptions, refreshed alongside the
	// custom commands. It backs the '/' completions popup.
	skillCatalog []skills.CatalogEntry

	// sidebarLogo keeps a cached version of the sidebar sidebarLogo.
	sidebarLogo string
	// sidebarFiles memoizes the sidebar's modified files section, which
	// renders every changed file; see sidebarFilesSection.
	sidebarFiles sidebarFilesCache

	// Sidebar scroll state for virtual scrolling.
	sidebarOffset           int  // current scroll offset in lines
	sidebarScrollable       bool // true when sidebar content exceeds available height
	sidebarScrollbarVisible bool
	sidebarScrollbarSeq     int    // sequence number for auto-hide timer
	sidebarMaxOffsetVal     int    // max scroll offset, computed in updateSidebarScrollState
	sidebarContent          string // cached rendered sidebar content
	sidebarTotalLines       int    // total lines in sidebarContent
	sidebarContentHeight    int    // available height for sidebar content
	sidebarContentWidth     int    // available width for sidebar content

	sidebarDrawLogo string // logo to render (may differ from sidebarLogo for short heights)

	// Notification state
	notifyBackend       notification.Backend
	notifyWindowFocused bool
	// custom commands & mcp commands
	customCommands []commands.CustomCommand
	mcpPrompts     []commands.MCPPrompt

	// forceCompactMode tracks whether compact mode is forced by user toggle
	forceCompactMode bool

	// isCompact tracks whether we're currently in compact layout mode (either
	// by user toggle or auto-switch based on window size)
	isCompact bool

	// detailsOpen tracks whether the details panel is open (in compact mode)
	detailsOpen bool

	// pills state
	pillsExpanded      bool
	pillsAutoExpanded  bool
	focusedPillSection pillSection
	// promptQueue is what the queue pill shows. Its server side is
	// event-driven with a TTL backstop, fetched off-thread by
	// dispatchPromptQueueRefresh (see workspace_cache.go).
	promptQueue          promptQueue
	promptQueueCheckedAt time.Time
	promptQueueInFlight  bool
	// promptQueueGen is bumped by every queue state transition; an
	// in-flight fetch captures it at dispatch and its result is discarded
	// if the generation has moved on (see workspace_cache.go).
	promptQueueGen uint64
	// agentBusyCache / permModeCache memoize the workspace busy and
	// permission-mode probes (synchronous HTTP round-trips in client/server
	// mode). Reads never probe; refreshes happen off-thread (see
	// workspace_cache.go).
	agentBusyCache    ttlCache
	permModeCache     modeTTLCache
	busyFetchInFlight bool
	// agentReady / agentModel memoize the coordinator readiness and
	// selected model (AgentIsReady/AgentModel are synchronous HTTP GETs in
	// client/server mode, and modelInfo renders them every frame). Seeded
	// once at construction and refreshed by the same off-thread probe as
	// agentBusyCache.
	agentReady bool
	agentModel workspace.AgentModel
	// busyFetchGen is bumped by every busy/permission state transition;
	// like promptQueueGen it lets a stale in-flight probe result be
	// discarded and re-fetched instead of clobbering newer state.
	busyFetchGen uint64
	// probedSessionBusy is the last busy probe of probedSession, covering
	// runs this client did not start.
	probedSession     string
	probedSessionBusy bool
	// backgroundJobs is how many background shells the agent had running
	// for probedSession as of the last busy probe.
	backgroundJobs int
	pillsView      string

	// cronTasks holds the scheduled tasks for the current session,
	// refreshed on session load and after cron tool results. The pill
	// that shows them returns with the fork TUI follow-up.
	cronTasks []scheduler.Task

	// todoIsSpinning animates the in-progress todo icon in the pills. Its
	// frame is derived from the shared animation clock; lastTodoSpinnerFrame
	// is the frame the pills were last rendered with.
	todoIsSpinning       bool
	lastTodoSpinnerFrame int

	// pending is the turn this client sent; the placeholder items in the
	// chat are derived from it by syncPendingItem.
	pending pendingTurn

	// preThemeStyles stores the styles before a theme preview so we can revert.
	preThemeStyles *styles.Styles

	// program is the running Bubble Tea program, set via SetProgram. It is
	// needed to release and restore the terminal when a terminal-based GPG
	// pinentry dialog takes over the screen.
	program *tea.Program

	// resumeCommand brings Crush back after the terminal restarts, and
	// quitting is set once the user quits so the terminal forgets it. See
	// programResume.
	resumeCommand []string
	quitting      bool

	// pinentryActive tracks whether the terminal is currently handed over
	// to a pinentry dialog; pinentryTouchPending tracks the last
	// touch state gpg reported, so repeated events do not re-show the hint.
	pinentryActive       bool
	pinentryTouchPending bool
	// pinentryCtrlL tracks whether the active pinentry dialog is an
	// ncurses flavor that repaints its UI on Ctrl-L.
	pinentryCtrlL bool
	// pinentryTermMu serializes terminal release/restore commands, which
	// Bubble Tea runs on separate goroutines.
	pinentryTermMu sync.Mutex

	// mouse highlighting related state
	lastClickTime time.Time
	hoverX        int
	hoverY        int

	// subAgentsRunning is how many subagents were still working as of the
	// last update. Counting them walks the whole transcript, and the header
	// needs the number on every frame, so it is counted once per update
	// rather than once per frame.
	subAgentsRunning int

	// animClock drives every spinner, in the transcript and the chrome.
	animClock animClock

	// hyperCredits is the remaining Hyper credits as last fetched from
	// the /v1/credits endpoint. It is nil when no fetch has reported a
	// balance yet, or when the team has hypercredit display disabled, and
	// no balance is rendered in either case.
	hyperCredits *int

	// usageMeters is the quota the provider behind the current model last
	// reported, unfiltered: which meters apply to the model in use is decided
	// when drawing, so switching models narrows the display without a
	// refetch. Empty until a fetch lands, and empty for providers that
	// declare no report.
	usageMeters []usage.Meter
	// usageProvider is the provider usageMeters was fetched for. The pair is
	// replaced together, so switching to a model on another provider never
	// shows limits that do not apply to it.
	usageProvider string

	// gitBranch is the workspace's checked-out branch as of the last poll,
	// empty when there is none to show. Reading it costs a file read
	// locally and a request in client/server mode, so renders take it from
	// here rather than asking the workspace per frame.
	gitBranch string
	// gitBranchPollGen is the generation of the live branch poll timer. A
	// tick from an older generation belongs to a superseded timer and is
	// dropped, so restarting the poll never runs two timers at once.
	gitBranchPollGen uint64

	// nerdFonts reports whether the terminal renders Nerd Font glyphs.
	nerdFonts bool

	// Prompt history for up/down navigation through previous messages.
	promptHistory struct {
		messages []string
		index    int
		draft    string
	}
}

// Common returns the shared UI common state, including config access.
func (m *UI) Common() *common.Common {
	return m.com
}

// New creates a new instance of the [UI] model.
func New(com *common.Common, initialSessionID string, continueLast bool) *UI {
	// Read the live config on every lookup so a reload that changes a
	// plugin's tool is picked up by the next render.
	chat.CustomToolLookup = func(name string) (config.CustomToolConfig, bool) {
		cfg := com.Config()
		if cfg == nil {
			return config.CustomToolConfig{}, false
		}
		t, ok := cfg.CustomTools[name]
		return t, ok
	}

	// Editor components
	ta := textarea.New()
	ta.SetStyles(com.Styles.Editor.Textarea)
	ta.ShowLineNumbers = false
	ta.CharLimit = -1
	ta.SetVirtualCursor(false)
	ta.DynamicHeight = true
	ta.MinHeight = TextareaMinHeight
	ta.MaxHeight = TextareaMaxHeight
	ta.Focus()

	promptHL := newPromptHighlighter(
		com.Styles.Editor.TokenFile,
		com.Styles.Editor.TokenSkill,
	)
	ta.SetHighlighter(promptHL)

	scrollbarMode := config.ScrollbarDefault
	if cfg := com.Config(); cfg.Options.TUI != nil && cfg.Options.TUI.Scrollbar != "" {
		scrollbarMode = cfg.Options.TUI.Scrollbar
	}
	ch := NewChat(com, scrollbarMode)

	keyMap := DefaultKeyMap()

	// Completions component
	comp := completions.New(
		com.Styles.Completions.Normal,
		com.Styles.Completions.Focused,
		com.Styles.Completions.Match,
		com.Styles.Completions.Agent,
	)

	// Attachments component
	attachments := attachments.New(
		attachments.NewRenderer(com.Styles.Attachments),
		attachments.Keymap{
			DeleteMode: keyMap.Editor.AttachmentDeleteMode,
			DeleteAll:  keyMap.Editor.DeleteAllAttachments,
			Escape:     keyMap.Editor.Escape,
		},
	)

	header := newHeader(com)

	ui := &UI{
		com:                 com,
		dialog:              dialog.NewOverlay(),
		keyMap:              keyMap,
		textarea:            ta,
		chat:                ch,
		header:              header,
		completions:         comp,
		attachments:         attachments,
		promptHighlighter:   promptHL,
		frames:              newFrameCache(frameCacheTTL, frameCacheMaxEntries),
		lspStates:           make(map[string]workspace.LSPClientInfo),
		mcpStates:           make(map[string]mcp.ClientInfo),
		notifyBackend:       notification.NoopBackend{},
		notifyWindowFocused: true,
		initialSessionID:    initialSessionID,
		continueLastSession: continueLast,
		skillStates:         skills.GetLatestStates(),
	}
	ui.refreshSkillNames()

	status := NewStatus(com, ui)

	// Seed the active theme key from the large model provider so the
	// first model selection can correctly skip a redundant theme swap.
	if cfg := com.Config(); cfg != nil {
		ui.themeKey = styles.ThemeKeyForProvider(cfg.Models[config.SelectedModelTypeLarge].Provider)
		ui.userThemeSelected = common.ThemeNameFromConfig(cfg) != ""
	}

	// Seed the permission-mode cache once at construction; afterwards it is
	// kept fresh by write-through toggles and off-thread refreshes so Update
	// and View never probe the workspace synchronously.
	permMode := com.Workspace.PermissionMode()
	ui.permModeCache.set(permMode)

	// Seed the memoized agent ready/model state the same way so the first
	// frame renders the model info; the busy probe keeps it fresh
	// afterwards.
	if com.Workspace.AgentIsReady() {
		ui.agentReady = true
		ui.agentModel = com.Workspace.AgentModel()
	}
	ui.mode = uiInputModeCode
	if ui.agentModel.Agent == config.AgentPlan {
		// The workspace opened in plan mode (options.default_mode), or
		// another client of a server workspace is planning.
		ui.mode = uiInputModePlan
	}
	ui.setEditorPrompt(permMode)
	ui.randomizePlaceholders()
	ui.textarea.Placeholder = ui.readyPlaceholder
	ui.status = status

	// Initialize compact mode from config
	ui.forceCompactMode = com.Config().Options.TUI.CompactMode

	// set onboarding state defaults
	ui.onboarding.yesInitializeSelected = true

	desiredState := uiLanding
	desiredFocus := uiFocusEditor
	// Onboard while nothing can serve a request: that includes the case
	// where every configured provider is waiting on a sign-in, so the
	// picker still lists their models and selecting one opens the sign-in.
	if com.Workspace.ShouldOnboard() || !com.Config().HasUsableSelection() {
		desiredState = uiOnboarding
	} else if n, _ := com.Workspace.ProjectNeedsInitialization(); n {
		desiredState = uiInitialize
	}

	// set initial state
	ui.setState(desiredState, desiredFocus)

	opts := com.Config().Options

	// disable indeterminate progress bar
	ui.progressBarEnabled = opts.Progress == nil || *opts.Progress
	// enable transparent mode
	ui.isTransparent = opts.TUI.IsTransparent()
	// enable mouse support (default on)
	ui.mouseEnabled = opts.TUI.Mouse == nil || *opts.TUI.Mouse

	return ui
}

// SetProgram gives the model a handle to the running Bubble Tea program.
// It is used to release and restore the terminal when a terminal-based GPG
// pinentry dialog takes over the screen. Must be called before the program
// starts processing pinentry events.
func (m *UI) SetProgram(program *tea.Program) {
	m.program = program
}

// Init initializes the UI model.
func (m *UI) Init() tea.Cmd {
	var cmds []tea.Cmd
	if m.state == uiOnboarding {
		if cmd := m.openModelsDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	// load the user commands async
	cmds = append(cmds, m.loadCustomCommands())
	// Load MCP prompts async. Without this they are only ever picked up
	// from an mcp.EventStateChanged, which servers publish as they connect
	// — normally before this model is subscribed to the bus. The event is
	// then missed and m.mcpPrompts stays nil for the whole session, so the
	// commands dialog hides its MCP Prompts category outright
	// (commandsRadioView renders nothing when there are no user commands
	// and no prompts) and every server's prompts are unreachable.
	cmds = append(cmds, m.loadMCPrompts)
	// Prime the memoized LSP state off-thread.
	if cmd := m.requestLSPRefresh(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	// load initial session if specified
	initialSession := m.loadInitialSession()
	if initialSession != nil {
		cmds = append(cmds, initialSession)
	}
	// loadSessionMsg reloads history for whichever session arrives, so
	// doing it here too would be discarded — and with no session set yet
	// it reads every user message in the database, which the pending
	// session load then queues behind on the single connection.
	if initialSession == nil {
		cmds = append(cmds, m.loadPromptHistory())
	}
	// Prime the ChatGPT model catalog: a signed-in OpenAI provider
	// whose catalog is missing (the fetch at login failed, or the
	// credentials predate it) refills lazily, so the models dialog shows
	// the subscription section as soon as it is opened.
	cmds = append(cmds, m.updateAgentModelCmd(func() tea.Msg {
		_ = m.com.Workspace.UpdateAgentModel(context.TODO())
		return nil
	}))
	// Prime the memoized busy/permission state off-thread.
	if cmd := m.dispatchBusyRefresh(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	// The credits balance is shown from the first frame on, so fetch it
	// right away and keep polling it while Crush sits idle. The poll runs
	// for every provider: it is a no-op unless Hyper is selected.
	if m.com.IsHyper() {
		cmds = append(cmds, m.fetchHyperCredits())
	}
	// Same for a plan that reports its remaining quota: show it from the
	// first frame and keep it fresh. The fetch is a no-op unless the current
	// model's provider declares where to read it.
	cmds = append(cmds, m.fetchUsage(), m.usageTicker())
	// The branch is shown from the first frame on, so read it now and keep
	// polling for checkouts made outside Crush.
	cmds = append(cmds, m.fetchGitBranch(), m.gitBranchTicker())
	cmds = append(cmds, detectNerdFonts(m.com.Config().Options.TUI))
	cmds = append(cmds, m.hyperCreditsTicker())
	// Prime the memoized MCP state off-thread. There is deliberately no
	// wait for server-side MCP initialization: the init gate is
	// process-local and only armed where mcp.Initialize runs (the server),
	// so waiting here is a no-op in client/server mode. The retry loop and
	// TTL backstop in mcp.go converge on the settled states instead.
	if cmd := m.requestMCPRefresh(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	// Tell the user about any agent definition the config load could
	// not honor (#560); the load ran before anything could show it.
	cmds = append(cmds, m.loadDiagnosticsNotice)
	return tea.Batch(cmds...)
}

// loadInitialSession loads the initial session if one was specified on startup.
func (m *UI) loadInitialSession() tea.Cmd {
	switch {
	case m.state != uiLanding:
		// Only load if we're in landing state (i.e., fully configured)
		return nil
	case m.initialSessionID != "":
		return func() tea.Msg {
			sess, err := m.com.Workspace.GetSession(context.Background(), m.initialSessionID)
			if err != nil {
				return util.ReportError(err)
			}
			// Route through the picker handler (#413): a task session
			// loads its parent as the active session and opens in the
			// read-only inspect view; a top-level session loads as
			// active, as before.
			return m.handleSelectSession(sess)()
		}
	case m.continueLastSession:
		// The load is registered here, on the event loop; the command only
		// finds out which session it is for.
		ctx, seq := m.beginSessionLoad()
		return func() tea.Msg {
			sessions, err := m.com.Workspace.ListSessions(ctx)
			if err != nil || len(sessions) == 0 {
				return nil
			}
			return m.sessionLoadCmd(ctx, seq, sessions[0].ID)()
		}
	default:
		return nil
	}
}

// sendNotification returns a command that sends a notification if allowed by policy.
func (m *UI) sendNotification(n notification.Notification) tea.Cmd {
	if !m.shouldSendNotification() {
		return nil
	}

	return m.notifyBackend.Send(n)
}

// selectNotificationBackend chooses the appropriate notification backend based
// on terminal capabilities, environment, and user configuration. This is a pure
// function that should be called once during initialization or when capabilities
// change.
func selectNotificationBackend(caps common.Capabilities, cfg *config.Config) notification.Backend {
	// Check for explicit user preference first.
	if cfg != nil && cfg.Options != nil && cfg.Options.Notifications != "" {
		switch cfg.Options.Notifications {
		case "native":
			if !notification.NativeSupported {
				slog.Debug("Native notifications unavailable on this platform; using OSC backend", "osc99_supported", caps.OSC99Notifications)
				return notification.NewOSCBackend(notification.Icon, caps.OSC99Notifications)
			}
			slog.Debug("Using native backend (user preference)")
			return notification.NewNativeBackend(notification.Icon)
		case "osc":
			slog.Debug("Using OSC backend (user preference)", "osc99_supported", caps.OSC99Notifications)
			return notification.NewOSCBackend(notification.Icon, caps.OSC99Notifications)
		case "bell":
			slog.Debug("Using bell backend (user preference)")
			return notification.NewBellBackend()
		case "disabled":
			slog.Debug("Notifications disabled (user preference)")
			return notification.NoopBackend{}
		case "auto":
			// Fall through to auto-detection below.
		default:
			slog.Warn("Unknown notification style, using auto", "style", cfg.Options.Notifications)
		}
	}

	// Auto-detect based on environment and capabilities.
	_, isSSH := caps.Env.LookupEnv("SSH_TTY")

	// SSH sessions use terminal-based notifications (OSC 99 or 777).
	if isSSH {
		slog.Debug("Selected OSCBackend for SSH session", "osc99_supported", caps.OSC99Notifications)
		return notification.NewOSCBackend(notification.Icon, caps.OSC99Notifications)
	}

	// Local sessions: prefer OSC on macOS because the native backend (beeep)
	// uses terminal-notifier or AppleScript, which is slow and doesn't display
	// icons properly. Also prefer OSC where native notifications are unavailable
	// (illumos/solaris). OSC 99 provides a polished experience with icon support.
	if runtime.GOOS == "darwin" || !notification.NativeSupported {
		slog.Debug("Selected OSCBackend for local session", "osc99_supported", caps.OSC99Notifications, "native_supported", notification.NativeSupported)
		return notification.NewOSCBackend(notification.Icon, caps.OSC99Notifications)
	}

	// Non-macOS local sessions use native OS notifications if focus events are supported.
	// Without focus events, we can't suppress notifications when focused, so
	// we disable them entirely to avoid spamming the user.
	if caps.ReportFocusEvents {
		slog.Debug("Selected NativeBackend for local session")
		return notification.NewNativeBackend(notification.Icon)
	}

	slog.Debug("Selected NoopBackend (focus events not supported)")
	return notification.NoopBackend{}
}

func (m *UI) updateNotificationBackend() {
	cfg := m.com.Config()
	m.notifyBackend = selectNotificationBackend(m.caps, cfg)
}

// shouldSendNotification returns true if notifications should be sent based on
// current state. Focus reporting must be supported, window must not be
// focused, and notifications must not be disabled in config.
func (m *UI) shouldSendNotification() bool {
	cfg := m.com.Config()
	if cfg != nil && cfg.Options != nil && cfg.Options.Notifications == "disabled" {
		return false
	}
	return m.caps.ReportFocusEvents && !m.notifyWindowFocused
}

// setState changes the UI state and focus.
func (m *UI) setState(state uiState, focus uiFocusState) {
	if state == uiLanding {
		// Always turn off compact mode when going to landing
		m.isCompact = false
	}
	m.state = state
	m.focus = focus
	// Changing the state may change layout, so update it.
	m.updateLayoutAndSize()
}

// loadCustomCommands loads the custom commands asynchronously.
func (m *UI) loadCustomCommands() tea.Cmd {
	return func() tea.Msg {
		customCommands, err := commands.LoadCustomCommands(m.com.Config())
		if err != nil {
			slog.Error("Failed to load custom commands", "error", err)
		}
		// Append user-invocable skills as commands.
		skillEntries, err := m.com.Workspace.ListSkills(context.Background())
		if err != nil {
			slog.Error("Failed to load skill commands", "error", err)
		}
		customCommands = append(customCommands, commands.FromSkillCatalog(skillEntries)...)
		return userCommandsLoadedMsg{Commands: customCommands, SkillEntries: skillEntries}
	}
}

// scaledWheelLines converts a coalesced wheel delta into whole scroll lines
// using the configured scroll speed multiplier. Fractional results below one
// line are accumulated so sub-1 speeds still scroll over successive events.
// A change of scroll direction drops the leftover fraction, matching the
// wheel filter restarting its count on a direction flip.
func (m *UI) scaledWheelLines(delta float64) int {
	speed := config.DefaultScrollSpeed
	if cfg := m.com.Config(); cfg != nil && cfg.Options != nil {
		speed = cfg.Options.TUI.ScrollSpeedValue()
	}
	if m.wheelRemainder != 0 && (delta > 0) != (m.wheelRemainder > 0) {
		m.wheelRemainder = 0
	}
	scaled := delta*speed + m.wheelRemainder
	lines := int(scaled)
	m.wheelRemainder = scaled - float64(lines)
	return lines
}

// applyChatScroll scrolls the chat by lines and, if the selection is then
// outside the viewport, moves it to the nearest visible edge. The selection
// is moved rather than scrolled to so a large coalesced delta is applied in
// full instead of being rewound to the selected item.
func (m *UI) applyChatScroll(lines int) {
	m.chat.ScrollBy(lines)
	if m.chat.SelectedItemInView() {
		return
	}
	if lines > 0 && m.chat.AtBottom() {
		m.chat.SelectLast()
		return
	}
	m.chat.SelectNearestInView(lines < 0)
}

// loadMCPrompts loads the MCP prompts asynchronously.
func (m *UI) loadMCPrompts() tea.Msg {
	prompts, err := m.com.Workspace.ListMCPPrompts(context.Background())
	if err != nil {
		slog.Error("Failed to load MCP prompts", "error", err)
	}
	if prompts == nil {
		// flag them as loaded even if there is none or an error
		prompts = []commands.MCPPrompt{}
	}
	return mcpPromptsLoadedMsg{Prompts: prompts}
}

// Update handles updates to the UI model.
func (m *UI) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd
	m.beginFrameUpdate()
	// Update terminal capabilities
	m.caps.Update(msg)
	m.trackTurnOutcome(msg)
	switch msg := msg.(type) {
	case tea.EnvMsg:
		// Is this Windows Terminal?
		if !m.sendProgressBar {
			m.sendProgressBar = slices.Contains(msg, "WT_SESSION")
		}
		cmds = append(cmds, common.QueryCmd(uv.Environ(msg)))
	case tea.ModeReportMsg:
		m.updateNotificationBackend()
	case uv.UnknownOscEvent:
		m.updateNotificationBackend()
	case tea.FocusMsg:
		slowPoll := m.gitBranchPollDelay() == gitBranchBlurredPollInterval
		m.notifyWindowFocused = true
		if slowPoll {
			// The branch poll slowed down while unfocused: catch up on
			// checkouts made in the meantime and restart the poll at the
			// regular interval, superseding the slow timer.
			m.gitBranchPollGen++
			cmds = append(cmds, m.fetchGitBranch(), m.gitBranchTicker())
		}
	case tea.BlurMsg:
		m.notifyWindowFocused = false
	case dialog.CollapseInlineMsg:
		m.focusActiveInline(uiFocusMain)
	case pubsub.Event[notify.Notification]:
		if cmd := m.handleAgentNotification(msg.Payload); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case pubsub.Event[notify.RunComplete]:
		m.endPendingTurn(msg.Payload.SessionID)
		if cmd := m.handlePlanHandoff(msg.Payload); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case busyStateMsg:
		cmds = append(cmds, m.applyBusyState(msg)...)
	case promptQueueMsg:
		cmds = append(cmds, m.applyPromptQueue(msg)...)
	case lspStatesMsg:
		if cmd := m.applyLSPStates(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case agentModelChangedMsg:
		// The coordinator model changed (selection, thinking, reasoning):
		// re-fetch the memoized ready/model state off-thread.
		m.invalidateBusyCaches()
		m.invalidateSkillItems()
		if cmd := m.dispatchBusyRefresh(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case agentRunSubmittedMsg:
		// The fetch below shows the prompt if it was queued.
		m.promptQueue.Settle(msg.pendingID)
		if msg.err != nil {
			// The run never started, so no terminal event is coming to
			// retire its spinner.
			m.endPendingTurn(msg.sessionID)
			cmds = append(cmds, util.ReportError(msg.err))
		}
		// A prompt was just accepted (run started or enqueued): fetch the
		// authoritative busy/queue state to confirm the optimistic values
		// sendMessage wrote.
		m.invalidateBusyCaches()
		m.invalidatePromptQueue()
		if cmd := m.dispatchBusyRefresh(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if cmd := m.dispatchPromptQueueRefresh(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case loadSessionMsg:
		if msg.seq != m.sessionLoad.seq {
			// A newer load (or leaving the session) superseded this one;
			// applying it would show a session the user has moved away from.
			break
		}
		if m.forceCompactMode {
			m.isCompact = true
		}
		// The active session is changing: any inspect view belonged to
		// the previous transcript and must not survive the switch (#314).
		// A task session picked under this parent opens once it is on
		// screen.
		m.clearInspectState()
		inspectPending := m.takeInspectPending(msg.session.ID)
		// Plan mode is scoped to the session it was enabled in: switching
		// to another session falls back to code mode and drops any pending
		// plan handoff. (Loading the session that was just created for the
		// first plan-mode prompt is not a switch; the IDs match then.)
		if m.session == nil || m.session.ID != msg.session.ID {
			if cmd := m.resetPlanModeState(); cmd != nil {
				cmds = append(cmds, cmd)
			}
			m.turnOutcome = ""
		}
		m.setState(uiChat, m.focus)
		m.session = msg.session
		m.sessionFiles = msg.files
		// Session switch: the memoized busy state and queued prompts
		// belong to the previous session. Drop them and re-fetch
		// off-thread so the queue pill and esc behavior track the new
		// session instead of a stale one.
		m.invalidateBusyCaches()
		m.invalidatePromptQueue()
		m.promptQueue.Reset()
		m.promptQueueCheckedAt = time.Time{}
		m.cronTasks = nil
		if cmd := m.dispatchBusyRefresh(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if cmd := m.dispatchPromptQueueRefresh(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		cmds = append(cmds, m.startLSPs(msg.lspFilePaths()))
		msgs := msg.messages
		if cmd := m.setSessionMessagesWithBusy(msgs, msg.dispatchBusy); cmd != nil {
			cmds = append(cmds, cmd)
		}
		// The nested agent transcripts are read now, after the transcript
		// is up, and attached when they land.
		if cmd := m.loadNestedTranscriptsCmd(msgs); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if cmd := m.autoExpandPillsIfReasonable(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		// If a bang command was issued before the session finished
		// loading, start it now that the chat list is stable.
		if m.pendingBangCommand != "" {
			cmds = append(cmds, m.runShellCommandInternal(m.pendingBangCommand, true))
			m.pendingBangCommand = ""
		}
		if hasInProgressTodo(m.session.Todos) {
			// only start spinner if there is an in-progress todo
			if m.isAgentBusy() {
				m.todoIsSpinning = true
			}
			m.updateLayoutAndSize()
		}
		// Reload prompt history for the new session.
		m.historyReset()
		cmds = append(cmds, m.loadPromptHistory())
		m.refreshCronTasks()
		m.updateLayoutAndSize()
		if inspectPending != nil {
			cmds = append(cmds, m.enterInspect(agentBlockRef{sessionID: inspectPending.ID}))
		}

	case nestedTranscriptsMsg:
		if cmd := m.applyNestedTranscripts(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}

	case sessionFilesUpdatesMsg:
		cmds = append(cmds, m.startLSPs(newSessionFilePaths(m.sessionFiles, msg.sessionFiles)))
		m.sessionFiles = msg.sessionFiles

	case inspectSessionLoadedMsg:
		// Inspect mode (#314): the child transcript fetch came back.
		if cmd := m.handleInspectLoaded(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}

	case inspectRestoreMsg:
		// Inspect mode exit (#314): the parent transcript came back.
		if cmd := m.handleInspectRestore(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}

	case inspectFetchFailedMsg:
		// Inspect transition fetch failed (#406): close the pending
		// window so later events apply normally.
		if cmd := m.handleInspectFetchFailed(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}

	case modeSwitchedMsg:
		m.modeSwitching = false
		cmds = append(cmds, m.applyModeSwitch(msg)...)

	case sendMessageMsg:
		cmds = append(cmds, m.sendMessage(msg.Content, msg.Attachments...))

	case a2uievent.ButtonClicked:
		// A button on a live A2UI surface was activated (#45): retire the
		// surface and, unless the button reads as a cancel, turn the
		// submission into a new agent turn.
		if cmd := m.handleA2UIButtonClicked(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}

	case a2uiActionResultMsg:
		// An a2ui_action round-trip returned: update the originating
		// surface in place (or land plain text) without an agent turn.
		if cmd := m.handleA2UIActionResult(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}

	case userCommandsLoadedMsg:
		m.customCommands = msg.Commands
		m.skillCatalog = msg.SkillEntries
		m.refreshSkillNames()
		dia := m.dialog.Dialog(dialog.CommandsID)
		if dia == nil {
			break
		}

		commands, ok := dia.(*dialog.Commands)
		if ok {
			commands.SetCustomCommands(m.customCommands)
		}

	case mcpStateChangedMsg:
		if dia := m.dialog.Dialog(dialog.MCPTogglesID); dia != nil {
			if toggles, ok := dia.(*dialog.MCPToggles); ok {
				for name, info := range msg.states {
					toggles.SetItemStatus(name, mcpStatusText(info))
				}
			}
		}
		if channels, ok := m.dialog.Dialog(dialog.ChannelsID).(*dialog.Channels); ok {
			channels.SetStates(msg.states)
		}
		cmds = append(cmds, m.applyMCPStates(msg)...)
	case mcpStartingRetryMsg:
		// A server was still connecting when the last fetch landed; re-probe
		// so "starting..." converges without depending on state_changed
		// events (which can be missed in client/server mode).
		if cmd := m.requestMCPRefresh(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case promptResolveFailedMsg:
		m.removePromptToken(msg.start, msg.text)
		if msg.err != nil {
			cmds = append(cmds, util.ReportError(fmt.Errorf(
				"could not resolve /%s: %w", msg.name, msg.err,
			)))
		}
	case skillsOverridesLoadedMsg:
		m.skillsDisabledOverrides = msg.disabled
		m.skillsEnabledOverrides = msg.enabled
		m.invalidateSkillItems()
		if dia := m.dialog.Dialog(dialog.SkillsTogglesID); dia != nil {
			if toggles, ok := dia.(*dialog.SkillToggles); ok {
				toggles.SetItems(m.skillsTogglesList())
			}
		}
	case mcpPromptsLoadedMsg:
		m.mcpPrompts = msg.Prompts
		// Prompt names validate "/" tokens in the editor just as skill names
		// do, so the known-name set has to move when the prompts do.
		m.refreshSkillNames()
		dia := m.dialog.Dialog(dialog.CommandsID)
		if dia == nil {
			break
		}

		commands, ok := dia.(*dialog.Commands)
		if ok {
			commands.SetMCPPrompts(m.mcpPrompts)
		}

	case promptHistoryLoadedMsg:
		m.promptHistory.messages = msg.messages
		m.promptHistory.index = -1
		m.promptHistory.draft = ""

	case closeDialogMsg:
		m.dialog.CloseFrontDialog()

	case skillsRefreshedMsg:
		// Refresh the skills dialog in place (if it is still open) so the
		// toggled/reloaded state shows up without slamming the dialog shut.
		if skillsDialog, ok := m.dialog.Dialog(dialog.SkillsID).(*dialog.Skills); ok {
			skillsDialog.Refresh()
		}
		return m, util.ReportInfo(msg.info)

	case pubsub.Event[session.Session]:
		if msg.Type == pubsub.DeletedEvent {
			if m.session != nil && m.session.ID == msg.Payload.ID {
				if cmd := m.newSession(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
			break
		}
		if m.session != nil && msg.Payload.ID == m.session.ID {
			prevHasInProgress := hasInProgressTodo(m.session.Todos)
			prevPillsHeight := m.pillsAreaHeight()
			// Session rows update constantly during a run (token
			// accounting, title, todos); deliberately no busy/queue
			// refresh here — run boundaries are signaled by message
			// CreatedEvents and agent-finished notifications.
			m.updateHyperCredits()
			m.session = &msg.Payload
			if !prevHasInProgress && hasInProgressTodo(m.session.Todos) {
				m.todoIsSpinning = true
			}
			// The pills panel reserves vertical space that the chat area
			// must yield. Recompute the layout whenever that footprint
			// changes (todos appearing, the list growing, etc.) so the
			// box renders on first paint rather than waiting for a toggle.
			// When the footprint is unchanged we still re-render the pill
			// content so status changes (e.g. the in-progress spinner)
			// show up.
			if m.pillsAreaHeight() != prevPillsHeight {
				m.updateLayoutAndSize()
			} else {
				m.renderPills()
			}
			m.autoExpandPillsIfReasonable()
		}
	case pubsub.Event[message.Message]:
		// Check if this is a child session message for an agent tool.
		if m.session == nil {
			break
		}
		if m.inspectWindow != nil && msg.Payload.SessionID == m.inspectWindow.sessionID {
			// An inspect transition's snapshot is in flight (#406):
			// buffer the target's events and replay them when it lands,
			// so nothing races the transcript swap. Each kind keeps its
			// usual live feed while the window is open.
			switch {
			case msg.Payload.SessionID == m.session.ID:
				// Exit window: the chat still shows the child, so parent
				// events stay off screen until the restore lands. Busy
				// and queue state still refresh.
				if msg.Type == pubsub.CreatedEvent {
					m.invalidateBusyCaches()
					m.invalidatePromptQueue()
					if cmd := m.dispatchBusyRefresh(); cmd != nil {
						cmds = append(cmds, cmd)
					}
					if cmd := m.dispatchPromptQueueRefresh(); cmd != nil {
						cmds = append(cmds, cmd)
					}
				}
			case m.isInspecting() && msg.Payload.SessionID == m.inspectingSessionID():
				// Reloading the viewed child (a wrap in the cycle):
				// keep painting live.
				if cmd := m.handleInspectChildMessage(msg); cmd != nil {
					cmds = append(cmds, cmd)
				}
			default:
				// Entering, or cycling to another child: the chat shows
				// the parent or the previous child; the target's events
				// feed the parent's agent blocks as usual.
				if cmd := m.handleChildSessionMessage(msg); cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
			m.inspectWindow.events = append(m.inspectWindow.events, msg)
			break
		}
		if msg.Payload.SessionID != m.session.ID {
			// While inspecting, the viewed child's own messages feed the
			// chat (live follow, #314) instead of only nesting into the
			// parent's block.
			if m.isInspecting() && msg.Payload.SessionID == m.inspectingSessionID() {
				if cmd := m.handleInspectChildMessage(msg); cmd != nil {
					cmds = append(cmds, cmd)
				}
				break
			}
			// This might be a child session message from an agent tool.
			m.bufferChildSessionEvent(msg)
			if cmd := m.handleChildSessionMessage(msg); cmd != nil {
				cmds = append(cmds, cmd)
			}
			break
		}
		if m.isInspecting() {
			// Parent activity while inspecting: keep busy/queue state
			// fresh, but leave the chat alone. It shows the inspected
			// child; the parent transcript is rebuilt on exit.
			if msg.Type == pubsub.CreatedEvent {
				m.invalidateBusyCaches()
				m.invalidatePromptQueue()
				if cmd := m.dispatchBusyRefresh(); cmd != nil {
					cmds = append(cmds, cmd)
				}
				if cmd := m.dispatchPromptQueueRefresh(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
			break
		}
		switch msg.Type {
		case pubsub.CreatedEvent:
			cmds = append(cmds, m.appendSessionMessage(msg.Payload))
			// A new message is a run boundary — a user prompt starting
			// a turn or the agent replying/dequeueing. Drop the
			// memoized busy state and re-fetch it and the queue
			// off-thread. Per-chunk UpdatedEvents deliberately do NOT
			// trigger this: during streaming that would put workspace
			// probes on every token.
			m.invalidateBusyCaches()
			m.invalidatePromptQueue()
			if cmd := m.dispatchBusyRefresh(); cmd != nil {
				cmds = append(cmds, cmd)
			}
			if cmd := m.dispatchPromptQueueRefresh(); cmd != nil {
				cmds = append(cmds, cmd)
			}
		case pubsub.UpdatedEvent:
			cmds = append(cmds, m.updateSessionMessage(msg.Payload))
		case pubsub.DeletedEvent:
			m.chat.RemoveMessage(msg.Payload.ID)
		}
		// start the spinner if there is a new message
		if hasInProgressTodo(m.session.Todos) && m.isCurrentSessionBusy() && !m.todoIsSpinning {
			m.todoIsSpinning = true
		}
		// stop the spinner if the agent is not busy anymore
		if m.todoIsSpinning && !m.isCurrentSessionBusy() {
			m.todoIsSpinning = false
		}
		// there is a number of things that could change the pills here so we want to re-render
		m.renderPills()
	case pubsub.Event[history.File]:
		cmds = append(cmds, m.handleFileEvent(msg.Payload))
	case pubsub.Event[workspace.AgentTask]:
		// A dispatched agent's live state from the agent surface (#65,
		// #421): it updates the dispatch agent block wherever it renders,
		// not only for the loaded session.
		m.handleAgentTask(msg.Payload)
	case pubsub.Event[app.LSPEvent]:
		// Refresh the memoized LSP state off-thread: LSPGetStates is a
		// synchronous HTTP round-trip in client/server mode and diagnostics
		// events can arrive per edited file.
		if cmd := m.requestLSPRefresh(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case pubsub.Event[workspace.LSPEvent]:
		if cmd := m.requestLSPRefresh(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case pubsub.Event[skills.Event]:
		m.skillStates = msg.Payload.States
		// Discovery states carry no descriptions and no override/disable
		// resolution, so re-read the catalog too: a ctrl+r reload in the
		// skills dialog must move both the command palette and the '/'
		// completions popup.
		cmds = append(cmds, m.loadCustomCommands())
		m.invalidateSkillItems()
	case pubsub.Event[agenttools.ToolProgress]:
		if m.session == nil {
			break
		}
		if msg.Payload.SessionID != "" && msg.Payload.SessionID != m.session.ID {
			break
		}
		if item := m.chat.MessageItem(msg.Payload.ToolCallID); item != nil && item.ID() == msg.Payload.ToolCallID {
			if live, ok := item.(chat.LiveOutputItem); ok && live.SetLiveOutput(msg.Payload.Output) {
				if m.chat.Follow() {
					m.chat.ScrollToBottom()
				}
			}
		}
	case pubsub.Event[mcp.Event]:
		switch msg.Payload.Type {
		case mcp.EventStateChanged:
			return m, tea.Batch(m.handleStateChanged()...)
		case mcp.EventPromptsListChanged:
			return m, handleMCPPromptsEvent(m.com.Workspace, msg.Payload.Name)
		case mcp.EventToolsListChanged:
			return m, handleMCPToolsEvent(m.com.Workspace, msg.Payload.Name)
		case mcp.EventResourcesListChanged:
			return m, handleMCPResourcesEvent(m.com.Workspace, msg.Payload.Name)
		case mcp.EventChannelMessage:
			return m, m.handleChannelMessage(msg.Payload)
		}
	case pubsub.Event[permission.PermissionRequest]:
		// The server re-sends a pending request whenever a client reports
		// its session; keep the dialog already showing it, so its scroll,
		// diff mode, and selected button survive, and don't notify again.
		if d, ok := m.dialog.Dialog(dialog.PermissionsID).(*dialog.Permissions); ok && d.RequestID() == msg.Payload.ID {
			break
		}
		if cmd := m.openPermissionsDialog(msg.Payload); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if cmd := m.sendNotification(notification.Notification{
			Title:   "Crush is waiting...",
			Message: fmt.Sprintf("Permission required to execute \"%s\"", msg.Payload.ToolName),
		}); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case pubsub.Event[permission.PermissionNotification]:
		m.handlePermissionNotification(msg.Payload)
	case pubsub.Event[pinentry.Event]:
		cmds = append(cmds, m.handlePinentryEvent(msg.Payload))
	case pubsub.Event[pinentry.PromptRequest]:
		cmds = append(cmds, m.openPinentryDialog(msg.Payload))
	case pubsub.Event[pinentry.Notification]:
		m.handlePinentryNotification(msg.Payload)
	case pubsub.Event[question.Request]:
		// CRUSH_QUESTIONS_PIPED=1: another client (an editor Crush runs in)
		// shows the questions and answers them, so this UI doesn't ask twice.
		// Skip the scroll and notification too: the server re-sends a pending
		// batch whenever a client reports its session, so both would repeat.
		if piped, _ := strconv.ParseBool(os.Getenv("CRUSH_QUESTIONS_PIPED")); piped {
			break
		}
		if !m.openBatchFormDialog(msg.Payload) {
			break // a replay of the batch the form already shows
		}
		m.chat.ScrollToBottom()
		if cmd := m.sendNotification(notification.Notification{
			Title:   "Crush is waiting...",
			Message: fmt.Sprintf("%d questions need your input", len(msg.Payload.Questions)),
		}); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case pubsub.Event[question.Notification]:
		m.handleQuestionNotification(msg.Payload)
	case pubsub.Event[sshaskpass.PromptRequest]:
		cmds = append(cmds, m.handleSSHPrompt(msg.Payload)...)
	case pubsub.Event[sshaskpass.Notification]:
		m.handleSSHNotification(msg.Payload)
	case cancelTimerExpiredMsg:
		m.isCanceling = false
	case tea.TerminalVersionMsg:
		termVersion := strings.ToLower(msg.Name)
		// Only enable progress bar for the following terminals.
		if !m.sendProgressBar {
			m.sendProgressBar = xstrings.ContainsAnyOf(termVersion, "ghostty", "iterm2", "rio")
		}
		return m, nil
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		// Suppress the chat's full-height scan during the resize so a drag
		// only reflows visible items; it settles (and recomputes) shortly
		// after the last resize event.
		if m.state == uiChat {
			cmds = append(cmds, m.chat.BeginResize())
		}
		m.updateLayoutAndSize()
		if m.state == uiChat && m.chat.Follow() {
			m.chat.ScrollToBottom()
		}
	case tea.KeyboardEnhancementsMsg:
		m.keyenh = msg
		if msg.SupportsKeyDisambiguation() {
			m.keyMap.Models.SetHelp("ctrl+m", "models")
			m.keyMap.Editor.Newline.SetHelp("shift+enter", "newline")
		}
	case copyChatHighlightMsg:
		cmds = append(cmds, m.copyChatHighlight())
	case DelayedClickMsg:
		// Handle delayed single-click action (e.g., expansion, copy).
		if _, cmd := m.chat.HandleDelayedClick(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case tea.MouseClickMsg:
		// Pass mouse events to dialogs first if any are open.
		if m.dialog.HasDialogs() {
			if cmd := m.handleDialogMsg(msg); cmd != nil {
				cmds = append(cmds, cmd)
			}
			return m, tea.Batch(cmds...)
		}

		// Route clicks to inline editors that support mouse interaction.
		if m.activeInline != nil {
			if selectable, ok := m.activeInline.(dialog.MouseSelectableEditor); ok &&
				selectable.HandleMouseDown(msg.X, msg.Y) {
				return m, tea.Batch(cmds...)
			}
			if clickable, ok := m.activeInline.(dialog.MouseClickableEditor); ok {
				if done, handled := clickable.HandleMouseClick(msg.X, msg.Y); handled {
					if done {
						prev := m.activeInline
						m.activeInline = nil
						m.textarea.Focus()
						m.updateLayoutAndSize()
						if cod, ok := prev.(dialog.CmdOnDone); ok {
							if c := cod.PendingCmd(); c != nil {
								cmds = append(cmds, c)
							}
						}
					}
					return m, tea.Batch(cmds...)
				}
			}
		}

		if cmd := m.handleClickFocus(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}

		// Check if the click landed on an attachment's remove button.
		// The attachment chips are rendered on the first row of the
		// editor layout area, above the textarea.
		if m.activeInline == nil && msg.Button == uv.MouseLeft && len(m.attachments.List()) > 0 && msg.Y == m.layout.editor.Min.Y {
			relX := msg.X - m.layout.editor.Min.X
			if m.changeAttachments(func() bool { return m.attachments.HandleClick(relX) }) {
				return m, tea.Batch(cmds...)
			}
		}

		switch m.state {
		case uiChat:
			x, y := msg.X, msg.Y
			// Adjust for chat area position
			x -= m.layout.main.Min.X
			y -= m.layout.main.Min.Y
			if !image.Pt(msg.X, msg.Y).In(m.layout.sidebar) {
				if handled, cmd := m.chat.HandleMouseDown(x, y); handled {
					m.lastClickTime = time.Now()
					if cmd != nil {
						cmds = append(cmds, cmd)
					}
				}
			}
		}

	case tea.MouseMotionMsg:
		// Pass mouse events to dialogs first if any are open.
		if m.dialog.HasDialogs() {
			m.dialog.Update(msg)
			return m, tea.Batch(cmds...)
		}

		// Track hover position for inline editors.
		if m.activeInline != nil {
			if selectable, ok := m.activeInline.(dialog.MouseSelectableEditor); ok &&
				selectable.HandleMouseDrag(msg.X, msg.Y) {
				return m, tea.Batch(cmds...)
			}
			if m.hoverX != msg.X || m.hoverY != msg.Y {
				m.hoverX = msg.X
				m.hoverY = msg.Y
				if clickable, ok := m.activeInline.(dialog.MouseClickableEditor); ok {
					clickable.SetHover(msg.X, msg.Y)
				}
			}
		}

		switch m.state {
		case uiChat:
			// Skip chat edge-scrolling when an inline editor is
			// active to prevent accidental scrolling while hovering
			// over question forms or other inline components.
			if m.activeInline == nil || m.focus != uiFocusEditor {
				if msg.Y <= 0 {
					m.chat.ScrollBy(-1)
					if !m.chat.SelectedItemInView() {
						m.chat.SelectPrev()
						m.chat.ScrollToSelected()
					}
				} else if msg.Y >= m.chat.Height()-1 {
					m.chat.ScrollBy(1)
					if !m.chat.SelectedItemInView() {
						m.chat.SelectNext()
						m.chat.ScrollToSelected()
					}
				}
			}

			x, y := msg.X, msg.Y
			// Adjust for chat area position
			x -= m.layout.main.Min.X
			y -= m.layout.main.Min.Y
			m.chat.HandleMouseDrag(x, y)
		}

	case tea.MouseReleaseMsg:
		// Pass mouse events to dialogs first if any are open.
		if m.dialog.HasDialogs() {
			m.dialog.Update(msg)
			return m, tea.Batch(cmds...)
		}

		if m.activeInline != nil {
			if selectable, ok := m.activeInline.(dialog.MouseSelectableEditor); ok {
				if handled, cmd := selectable.HandleMouseRelease(msg.X, msg.Y); handled {
					if cmd != nil {
						cmds = append(cmds, cmd)
					}
					return m, tea.Batch(cmds...)
				}
			}
		}

		switch m.state {
		case uiChat:
			x, y := msg.X, msg.Y
			// Adjust for chat area position
			x -= m.layout.main.Min.X
			y -= m.layout.main.Min.Y
			if m.chat.HandleMouseUp(x, y) && m.chat.HasHighlight() {
				cmds = append(cmds, tea.Tick(doubleClickThreshold, func(t time.Time) tea.Msg {
					if time.Since(m.lastClickTime) >= doubleClickThreshold {
						return copyChatHighlightMsg{}
					}
					return nil
				}))
			}
		}
	case common.CoalescedWheelMsg:
		// Route wheel events to active inline editor only when the
		// mouse is over the editor area, so scrolling over the chat
		// still scrolls the chat.
		if m.activeInline != nil && image.Pt(msg.Mouse.X, msg.Mouse.Y).In(m.layout.editor) {
			if we, ok := m.activeInline.(common.WheelScrollable); ok {
				we.HandleWheel(msg.DeltaX, msg.DeltaY)
				return m, tea.Batch(cmds...)
			}
		}

		// Pass mouse events to dialogs first if any are open.
		if m.dialog.HasDialogs() {
			m.dialog.Update(msg)
			return m, tea.Batch(cmds...)
		}

		// Otherwise handle mouse wheel for chat. The coalesced delta is
		// scaled by the configured scroll speed before being used as the line
		// count. Terminals like Ghostty send DeltaY=3 per physical wheel tick
		// (matching their native scrollback), while others send DeltaY=1.
		switch m.state {
		case uiChat:
			// When sidebar is focused, route wheel events to sidebar scrolling.
			if m.focus == uiFocusSidebar {
				lines := m.scaledWheelLines(msg.DeltaY)
				if lines != 0 {
					m.sidebarOffset = max(0, min(m.sidebarOffset+lines, m.sidebarMaxOffsetVal))
					m.sidebarScrollbarSeq++
					m.sidebarScrollbarVisible = true
					cmds = append(cmds, sidebarScrollbarHideCmd(m.sidebarScrollbarSeq))
				}
				break
			}
			if msg.DeltaX != 0 {
				m.chat.ScrollSelectedShellHorizontal(int(msg.DeltaX))
			}
			lines := m.scaledWheelLines(msg.DeltaY)
			if lines == 0 {
				break
			}
			m.markScrollOnly()
			m.applyChatScroll(lines)
		}
	case frameGCMsg:
		m.handleFrameGC()
	case animTickMsg:
		m.handleAnimTick(msg)
	case scrollbarHideMsg:
		if m.state == uiChat {
			m.chat.HideScrollbar(msg.seq)
		}
	case chatWarmMsg:
		// A resize has settled; warm the message cache one batch at a time
		// so the scrollbar recompute never blocks the UI thread.
		if m.state == uiChat {
			cmd, done := m.chat.WarmStep(msg.seq)
			if cmd != nil {
				cmds = append(cmds, cmd)
			} else if done {
				// Heights are cached now, so the final layout pass (scrollbar
				// reservation) is cheap.
				m.updateLayoutAndSize()
			}
		}
	case spinner.TickMsg:
		if m.dialog.HasDialogs() {
			// route to dialog
			if cmd := m.handleDialogMsg(msg); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}

	case tea.KeyPressMsg:
		if cmd := m.handleKeyPressMsg(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case tea.PasteMsg:
		if m.activeInline != nil && m.focus == uiFocusEditor {
			if p, ok := m.activeInline.(dialog.PasteableEditor); ok {
				if cmd := p.HandlePaste(msg); cmd != nil {
					cmds = append(cmds, cmd)
				}
				return m, tea.Batch(cmds...)
			}
		}
		// The editor is read-only while inspecting (#415): pasted text
		// would land in the hidden parent's draft.
		if m.isInspecting() {
			return m, tea.Batch(cmds...)
		}
		if cmd := m.handlePasteMsg(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case openEditorMsg:
		prevHeight := m.textarea.Height()
		m.textarea.SetValue(msg.Text)
		m.textarea.MoveToEnd()
		m.syncBangModeFromTextarea()
		cmds = append(cmds, m.updateTextareaWithPrevHeight(msg, prevHeight))
	case shellStreamMsg:
		if item := m.chat.MessageItem(msg.PendingID); item != nil {
			if shellItem, ok := item.(*chat.ShellItem); ok {
				shellItem.AppendOutput(msg.Chunk)
				m.chat.ScrollToBottom()
			}
		}
		// Continue draining the stream channel.
		if msg.streamCh != nil {
			ch := msg.streamCh
			pid := msg.PendingID
			cmds = append(cmds, func() tea.Msg {
				chunk, ok := <-ch
				if !ok {
					return nil
				}
				return shellStreamMsg{PendingID: pid, Chunk: chunk, streamCh: ch}
			})
		}
	case shellResultMsg:
		// Clear the bang cancel func — command is done.
		if m.bangCancel != nil {
			m.bangCancel()
			m.bangCancel = nil
		}
		// Complete the pending shell item if it exists, otherwise create a new one.
		completed := false
		if msg.PendingID != "" {
			if item := m.chat.MessageItem(msg.PendingID); item != nil {
				if shellItem, ok := item.(*chat.ShellItem); ok {
					shellItem.Complete(msg.Output, msg.ExitCode)
					m.chat.ScrollToBottom()
					completed = true
				}
			}
		}
		if !completed {
			item := chat.NewShellItem(m.com.Styles, msg.Command, msg.Output, msg.ExitCode)
			m.chat.AppendMessages(item)
			m.chat.ScrollToBottom()
		}
		cmds = append(cmds, m.loadPromptHistory())
	case hyperRefreshDoneMsg:
		if cmd := m.handleSelectModel(msg.action); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case creditsUpdatedMsg:
		m.hyperCredits = msg.credits
	case modelsDiscoveryReloadedMsg:
		if msg.err != nil {
			cmds = append(cmds, util.ReportError(msg.err))
			break
		}
		if msg.added == 0 {
			// Nothing was added, so skip the list rebuild. (Enrichment
			// could in theory tweak metadata on existing models, but that
			// is not worth resetting the dialog's list state for.)
			cmds = append(cmds, util.ReportInfo("No new models found"))
			break
		}
		// Refresh the models dialog in place if it's still open.
		if d := m.dialog.Dialog(dialog.ModelsID); d != nil {
			if md, ok := d.(*dialog.Models); ok {
				if err := md.ReloadItems(); err != nil {
					cmds = append(cmds, util.ReportError(err))
					break
				}
			}
		}
		label := "models"
		if msg.added == 1 {
			label = "model"
		}
		cmds = append(cmds, util.ReportInfo(fmt.Sprintf("Discovered %d new %s", msg.added, label)))
	case hyperCreditsPollMsg:
		// While a session runs every response refreshes the balance, so
		// the poll only has to cover idle time. Re-arm it either way: the
		// next poll may well land after the agent went idle again.
		if m.com.IsHyper() && !m.isAgentBusy() {
			cmds = append(cmds, m.fetchHyperCredits())
		}
		cmds = append(cmds, m.hyperCreditsTicker())
	case usageUpdatedMsg:
		m.usageMeters = msg.meters
		m.usageProvider = msg.provider
	case usagePollMsg:
		// Quota moves as the plan is spent, which is during a session, so
		// this is not skipped while the agent is busy: one small read per
		// minute keeps the figures honest instead of stale until idle.
		cmds = append(cmds, m.fetchUsage())
		cmds = append(cmds, m.usageTicker())
	case gitBranchUpdatedMsg:
		m.gitBranch = msg.branch
	case nerdFontsMsg:
		m.nerdFonts = bool(msg)
	case gitBranchPollMsg:
		if cmd := m.handleGitBranchPoll(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case util.InfoMsg:
		if msg.Type == util.InfoTypeError {
			slog.Error("Error reported", "error", msg.Msg)
		}
		cmds = append(cmds, m.status.Show(msg))
	case app.UpdateAvailableMsg:
		text := fmt.Sprintf("Crush update available: v%s → v%s.", msg.CurrentVersion, msg.LatestVersion)
		if msg.IsDevelopment {
			text = fmt.Sprintf("This is a development version of Crush. The latest version is v%s.", msg.LatestVersion)
		}
		cmds = append(cmds, m.status.Show(util.InfoMsg{
			Type: util.InfoTypeUpdate,
			Msg:  text,
			TTL:  10 * time.Second,
		}))
	case workspace.ConnectionEvent:
		cmds = append(cmds, m.handleConnectionEvent(msg)...)
	case workspace.HostThemeEvent:
		if cmd := m.handleHostThemeEvent(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case hostThemeStylesMsg:
		if cmd := m.handleHostThemeStyles(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case transparencyToggledMsg:
		// The user's choice wins over a host theme's override.
		m.isTransparent = msg.transparent
		m.hostTheme.transparent = false
		status := "disabled"
		if msg.transparent {
			status = "enabled"
		}
		cmds = append(cmds, util.ReportInfo("Transparent background "+status))
	case util.ClearStatusMsg:
		m.status.ClearInfoMsg(msg.Seq)
	case completions.CompletionItemsLoadedMsg:
		// Guard against a stale async file load landing after the popup
		// switched to (or was reopened in) skill mode.
		if m.completionsOpen && m.completionsTrigger == completions.TriggerFile {
			m.completions.SetItems(msg.Files, msg.Resources, m.agentCompletionValues())
		}
	case uv.KittyGraphicsEvent:
		if !bytes.HasPrefix(msg.Payload, []byte("OK")) {
			slog.Warn("Unexpected Kitty graphics response",
				"response", string(msg.Payload),
				"options", msg.Options)
		}
	case dialog.ActionMCPAuthStarted:
		cmds = append(cmds, m.authenticateMCP(msg.Ctx, msg.Name))
	case dialog.ActionMCPAuthComplete, dialog.ActionMCPAuthErrored:
		// The OAuth flow finished server-side: refresh the memoized states
		// so the sidebar reflects the outcome even when the state_changed
		// event was missed.
		if cmd := m.requestMCPRefresh(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if m.dialog.HasDialogs() {
			if cmd := m.handleDialogMsg(msg); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
	default:
		if m.dialog.HasDialogs() {
			if cmd := m.handleDialogMsg(msg); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
	}

	// This logic gets triggered on any message type, but should it?
	prevPlaceholder := m.textarea.Placeholder
	switch m.focus {
	case uiFocusMain:
	case uiFocusEditor:
		// Textarea placeholder logic
		if m.bangMode {
			m.textarea.Placeholder = "Run a shell command"
		} else if m.isInspecting() {
			// Inspecting a sub-agent (#314): the editor is read-only
			// (#415), so the placeholder names the viewed agent and the
			// way back.
			m.textarea.Placeholder = m.inspectPlaceholder()
		} else if m.isAgentBusy() {
			m.textarea.Placeholder = m.workingPlaceholder
		} else if m.mode == uiInputModePlan {
			m.textarea.Placeholder = "Let's plan"
		} else {
			m.textarea.Placeholder = m.readyPlaceholder
		}
		if !m.bangMode && m.mode != uiInputModePlan {
			switch m.permModeCached() {
			case permission.PermissionModeYolo:
				m.textarea.Placeholder = "Go crazy"
			case permission.PermissionModeSysadmin:
				m.textarea.Placeholder = "Sysadmin mode!"
			}
		}
	}
	if m.textarea.Placeholder != prevPlaceholder {
		m.invalidateFrames()
	}

	// TTL backstop: schedule an off-thread re-probe for any memoized
	// workspace state that has gone stale. Never does IO on this
	// goroutine.
	cmds = append(cmds, m.staleWorkspaceRefreshCmds()...)

	// at this point this can only handle [message.Attachment] message, and we
	// should return all cmds anyway.
	//
	// A read that finishes after its mention was deleted is dropped: the
	// chip would otherwise appear with nothing in the prompt referring to
	// it, and no later edit could remove it.
	if att, ok := msg.(message.Attachment); ok && m.discardedMentions[att.FilePath] {
		delete(m.discardedMentions, att.FilePath)
		return m, tea.Batch(cmds...)
	}
	if m.attachments.Update(msg) {
		m.invalidateFrames()
	}
	// Any update may have put a spinner on screen (new message, tool update,
	// scroll, session load); make sure the clock is running. This is the
	// sole place the clock is armed so a tick never sits inside a caller's
	// tea.Sequence.
	m.subAgentsRunning = m.runningSubAgents()
	if m.state == uiChat {
		if cmd := m.ensureAnimating(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		// Same for the chat scrollbar's auto-hide: a scroll may be applied
		// from anywhere, so the deadline is armed here instead of being
		// handed back to each call site to forward.
		if cmd := m.chat.EnsureScrollbarHide(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	if cmd := m.endFrameUpdate(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	return m, tea.Batch(cmds...)
}

// ensureAnimating arms the shared clock while a visible transcript item is
// spinning, a subagent is running or the todo pill is spinning. The latter
// two spinners live in the chrome.
func (m *UI) ensureAnimating() tea.Cmd {
	return m.animClock.ensure(func() bool {
		return m.subAgentsRunning > 0 || m.chat.hasVisibleAnimation() || m.todoSpinnerVisible()
	})
}

// handleAnimTick advances every visible spinner by one frame. A tick that
// changed nothing visible is scroll-only so the frame cache survives; one
// that did keeps the view pinned to the bottom while following, since
// animated items can change height. The Update tail re-arms the clock.
func (m *UI) handleAnimTick(msg animTickMsg) {
	if !m.animClock.accept(msg) || m.state != uiChat {
		m.markScrollOnly()
		return
	}
	todoMoved := m.todoSpinnerVisible() && spinnerFrameIndex(m.animClock.clock()) != m.lastTodoSpinnerFrame
	if !m.chat.advanceVisible() && m.subAgentsRunning == 0 && !todoMoved {
		// Nothing moved on screen, so the frame can be reused. It cannot be
		// when the header or the todo pill is spinning: those spinners are
		// outside the list and reusing the frame would freeze them.
		m.markScrollOnly()
		return
	}
	if m.chat.Follow() {
		m.chat.ScrollToBottom()
	}
}

// setSessionMessages sets the messages for the current session in the chat,
// treating every dispatch as finished.
func (m *UI) setSessionMessages(msgs []message.Message) tea.Cmd {
	return m.setSessionMessagesWithBusy(msgs, nil)
}

// setSessionMessagesWithBusy sets the messages for the current session in
// the chat. dispatchBusy is what the session load probed off the event loop
// for the open dispatches (see probeOpenDispatches), so nothing here queries
// the workspace. The nested tools of agent tool calls are attached later,
// by applyNestedTranscripts.
func (m *UI) setSessionMessagesWithBusy(msgs []message.Message, dispatchBusy map[string]bool) tea.Cmd {
	var cmds []tea.Cmd
	// Build tool result map to link tool calls with their results
	msgPtrs := make([]*message.Message, len(msgs))
	for i := range msgs {
		msgPtrs[i] = &msgs[i]
	}
	toolResultMap := chat.BuildToolResultMap(msgPtrs)
	if len(msgPtrs) > 0 {
		m.lastUserMessageTime = msgPtrs[0].CreatedAt
	}

	// Add messages to chat with linked tool results
	items := make([]chat.MessageItem, 0, len(msgs)*2)
	for _, msg := range msgPtrs {
		switch msg.Role {
		case message.User:
			m.lastUserMessageTime = msg.CreatedAt
			items = append(items, chat.ExtractMessageItems(m.com.Styles, msg, toolResultMap, m.com.Workspace.WorkingDir())...)
		case message.Assistant:
			items = append(items, chat.ExtractMessageItems(m.com.Styles, msg, toolResultMap, m.com.Workspace.WorkingDir())...)
			if chat.ShouldShowAssistantInfo(msg) {
				infoItem := chat.NewAssistantInfoItem(m.com.Styles, msg, m.com.Config(), time.Unix(m.lastUserMessageTime, 0))
				items = append(items, infoItem)
			}
		default:
			items = append(items, chat.ExtractMessageItems(m.com.Styles, msg, toolResultMap, m.com.Workspace.WorkingDir())...)
		}
	}
	m.stampInspectAgentLabels(items...)

	m.setMessagePlanFlags(items)
	m.seedAgentTasks(items)
	replayDispatchReports(items, msgPtrs, func(messageID, toolCallID string) bool {
		return dispatchBusy[m.com.Workspace.CreateAgentToolSessionID(messageID, toolCallID)]
	})

	// If the user switches between sessions while the agent is working we
	// want to make sure the animations are shown. Gate on the agent actually
	// being busy: a session that was killed mid-generation can persist an
	// assistant message with no Finish part, which still reports Spinning()
	// even though nothing is running. Allowing the clock for it here would
	// leave a ghost "working" spinner (and a second one alongside any tool
	// spinner) after the session is reloaded. Messages arriving for the
	// session re-enable the clock.
	m.animClock.frozen = !m.isAgentBusy()

	if cmd := m.chat.SetMessages(items...); cmd != nil {
		cmds = append(cmds, cmd)
	}
	// SetMessages rebuilds the items from stored messages, which cannot
	// include the placeholder. Put it back when this session is still
	// waiting on one, so switching away and back does not lose the
	// spinner for the rest of the turn.
	if m.syncPendingItem() {
		m.animClock.frozen = false
	}
	m.chat.SelectLast()
	return tea.Sequence(cmds...)
}

// replayDispatchReports settles dispatch items whose subagent is no longer
// working.
//
// A dispatched subagent outlives its own tool result, so the report landing
// later is the only sign it finished. On a live run that report arrives as
// an event, but a session read back from storage has to recover it from the
// transcript: without this every subagent that finished long ago would look
// like it is still working, in the transcript, the sidebar, the header count
// and the warning shown when quitting.
//
// Only the latest dispatch under a label can still be working, and only if
// it has not reported since. Even then it may have been cut off when Crush
// last exited, so busy asks the backend whether its session is live.
func replayDispatchReports(items []chat.MessageItem, msgs []*message.Message, busy func(messageID, toolCallID string) bool) {
	latest := agent.LatestDispatches(msgs)
	forEachToolItem(items, func(item chat.ToolMessageItem) {
		dispatch, ok := item.(*chat.AgentToolMessageItem)
		if !ok || dispatch.DispatchLabel() == "" {
			return
		}
		state, ok := latest[dispatch.DispatchLabel()]
		callID := dispatch.ToolCall().ID
		if ok && state.CallID == callID && state.Open && busy(dispatch.MessageID(), callID) {
			return
		}
		dispatch.MarkDispatchReported()
	})
}

// forEachToolItem visits every tool item in items, including those nested
// inside another tool.
func forEachToolItem(items []chat.MessageItem, visit func(chat.ToolMessageItem)) {
	for _, item := range items {
		tool, ok := item.(chat.ToolMessageItem)
		if !ok {
			continue
		}
		visit(tool)
		if container, ok := item.(chat.NestedToolContainer); ok {
			nested := make([]chat.MessageItem, 0, len(container.NestedTools()))
			for _, n := range container.NestedTools() {
				nested = append(nested, n)
			}
			forEachToolItem(nested, visit)
		}
	}
}

// handleConnectionEvent reports the health of the client-server link and,
// once it recovers, reloads the open session. A reload is always needed
// after a degraded episode: events published while the stream was down are
// gone, and if the workspace itself was re-created any run died with it.
func (m *UI) handleConnectionEvent(msg workspace.ConnectionEvent) []tea.Cmd {
	info := util.InfoMsg{
		Type: util.InfoTypeWarn,
		Msg:  "Lost connection to the Crush server — reconnecting…",
		TTL:  30 * time.Second,
	}
	switch msg.State {
	case workspace.ConnectionDegraded:
		slog.Warn("Server connection degraded", "error", msg.Err, "stuck", msg.Stuck)
		if msg.Stuck {
			info.Type = util.InfoTypeError
			info.Msg = "Can't restore the connection to the Crush server. Restart Crush to recover."
			info.TTL = time.Minute
		}
	case workspace.ConnectionRecovered:
		info = util.InfoMsg{
			Type: util.InfoTypeSuccess,
			Msg:  "Reconnected to the Crush server.",
			TTL:  DefaultStatusTTL,
		}
	}
	cmds := []tea.Cmd{m.status.Show(info)}
	if msg.State == workspace.ConnectionRecovered {
		// Events published while the stream was down are gone: re-sync the
		// memoized MCP states alongside the session reload.
		if cmd := m.requestMCPRefresh(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if m.session != nil {
			cmds = append(cmds, m.loadSession(m.session.ID))
		}
	}
	return cmds
}

// loadNestedToolCalls recursively attaches nested tool calls to
// agent/agentic_fetch tools, building them from the nested transcripts the
// session load read off the event loop (see loadNestedTranscripts). A tool
// with no transcript keeps the nested tools it has.
//
// A dispatch nested inside another agent is never the latest dispatch of
// the session, so like replayDispatchReports it is settled here.
func (m *UI) loadNestedToolCalls(items []chat.MessageItem, transcripts map[string][]message.Message) {
	for _, item := range items {
		nestedContainer, ok := item.(chat.NestedToolContainer)
		if !ok {
			continue
		}
		toolItem, ok := item.(chat.ToolMessageItem)
		if !ok {
			continue
		}

		tc := toolItem.ToolCall()
		messageID := toolItem.MessageID()

		// Get the agent tool session ID.
		agentSessionID := m.com.Workspace.CreateAgentToolSessionID(messageID, tc.ID)

		nestedMsgs := transcripts[agentSessionID]
		if len(nestedMsgs) == 0 {
			continue
		}

		// Build tool result map for nested messages.
		nestedMsgPtrs := make([]*message.Message, len(nestedMsgs))
		for i := range nestedMsgs {
			nestedMsgPtrs[i] = &nestedMsgs[i]
		}
		nestedToolResultMap := chat.BuildToolResultMap(nestedMsgPtrs)

		// A dispatch block rebuilds its steer log from the persisted
		// child transcript (#410): Steer-marked user messages are steers,
		// so the record survives reloads, session switches, and inspect
		// round-trips.
		if dispatchBlock, ok := nestedContainer.(*chat.DispatchToolMessageItem); ok {
			dispatchBlock.RebuildSteers(nestedMsgs)
		}

		// Extract nested tool items.
		var nestedTools []chat.ToolMessageItem
		for _, nestedMsg := range nestedMsgPtrs {
			nestedItems := chat.ExtractMessageItems(m.com.Styles, nestedMsg, nestedToolResultMap, m.com.Workspace.WorkingDir())
			for _, nestedItem := range nestedItems {
				if nestedToolItem, ok := nestedItem.(chat.ToolMessageItem); ok {
					// Mark nested tools as simple (compact) rendering.
					if simplifiable, ok := nestedToolItem.(chat.Compactable); ok {
						simplifiable.SetCompact(true)
					}
					if dispatch, ok := nestedToolItem.(*chat.AgentToolMessageItem); ok && dispatch.DispatchLabel() != "" {
						dispatch.MarkDispatchReported()
					}
					nestedTools = append(nestedTools, nestedToolItem)
				}
			}
		}

		// Recursively load nested tool calls for any agent tools within.
		nestedMessageItems := make([]chat.MessageItem, len(nestedTools))
		for i, nt := range nestedTools {
			nestedMessageItems[i] = nt
		}
		m.loadNestedToolCalls(nestedMessageItems, transcripts)

		// Set nested tools on the parent.
		nestedContainer.SetNestedTools(nestedTools)
	}
}

// setMessagePlanFlags marks assistant message items as plan-agent output
// while the UI is in plan mode, so their streaming content renders as the
// open plan card. Finished non-plan messages ignore the flag, so reloading
// an old session in plan mode never grows spurious cards.
func (m *UI) setMessagePlanFlags(items []chat.MessageItem) {
	if m.mode != uiInputModePlan {
		return
	}
	for _, item := range items {
		if a, ok := item.(*chat.AssistantMessageItem); ok {
			a.SetPlanAgent(true)
		}
	}
}

// appendSessionMessage appends a new message to the current session in the chat
// if the message is a tool result it will update the corresponding tool call message
func (m *UI) appendSessionMessage(msg message.Message) tea.Cmd {
	var cmds []tea.Cmd

	// The real message carries its own spinner from here on.
	if msg.Role == message.Assistant && m.pending.sessionID == msg.SessionID {
		m.handOffPendingTurn()
	}
	defer m.syncPendingItem()

	existing := m.chat.MessageItem(msg.ID)
	if existing != nil {
		// message already exists, skip
		return nil
	}

	switch msg.Role {
	case message.User:
		if m.takeLiveBangRun(msg) {
			return nil
		}
		// A subagent report arrives on a user-role message but is not
		// the user speaking, so it does not move the last-user mark. It
		// does end the dispatch item's spinner, since the report landing
		// is the only signal that the subagent finished.
		if msg.HasSubAgentReport() {
			for _, report := range msg.DispatchReports() {
				m.markDispatchReported(report.Label)
			}
		} else {
			m.lastUserMessageTime = msg.CreatedAt
		}
		items := chat.ExtractMessageItems(m.com.Styles, &msg, nil, m.com.Workspace.WorkingDir())
		m.chat.AppendMessages(items...)
		// A subagent report leaves a scrolled-up reader where they are.
		if !msg.HasSubAgentReport() || m.chat.Follow() {
			m.chat.ScrollToBottom()
		}
	case message.Assistant:
		items := chat.ExtractMessageItems(m.com.Styles, &msg, nil, m.com.Workspace.WorkingDir())
		m.setMessagePlanFlags(items)
		m.chat.AppendMessages(items...)
		if m.chat.Follow() {
			m.chat.ScrollToBottom()
		}
		if chat.ShouldShowAssistantInfo(&msg) {
			infoItem := chat.NewAssistantInfoItem(m.com.Styles, &msg, m.com.Config(), time.Unix(m.lastUserMessageTime, 0))
			m.stampInspectAgentLabels(infoItem)
			m.chat.AppendMessages(infoItem)
			if m.chat.Follow() {
				m.chat.ScrollToBottom()
			}
		}
	case message.Tool:
		for _, tr := range msg.ToolResults() {
			toolItem := m.chat.MessageItem(tr.ToolCallID)
			if toolItem == nil {
				// we should have an item!
				continue
			}
			if toolMsgItem, ok := toolItem.(chat.ToolMessageItem); ok {
				toolMsgItem.SetResult(&tr)
				// Reopening a finished subagent puts it back to work, so
				// its dispatch item has to start spinning again.
				if tr.Name == agent.AgentSendToolName && tr.Metadata != "" {
					var meta agent.AgentSendResponseMetadata
					if json.Unmarshal([]byte(tr.Metadata), &meta) == nil && meta.Reopened {
						m.markDispatchRunning(meta.Label)
					}
				}
				if m.chat.Follow() {
					m.chat.ScrollToBottom()
				}
				// Refresh cron tasks after a cron tool result so the
				// pill stays current.
				toolName := toolMsgItem.ToolCall().Name
				if toolName == "CronCreate" || toolName == "CronList" || toolName == "CronDelete" {
					m.refreshCronTasks()
				}
			}
		}
	}
	return tea.Sequence(cmds...)
}

// takeLiveBangRun reports whether msg is the stored copy of a bang command
// this UI ran, and so already shows live, and if so stops waiting for it.
func (m *UI) takeLiveBangRun(msg message.Message) bool {
	cmds := msg.ShellCommands()
	if len(cmds) == 0 {
		return false
	}
	run := bangRun{msg.SessionID, cmds[0].Command}
	if m.liveBangRuns[run] == 0 {
		return false
	}
	m.liveBangRuns[run]--
	return true
}

func (m *UI) handleClickFocus(msg tea.MouseClickMsg) (cmd tea.Cmd) {
	switch {
	case m.state != uiChat:
		return nil
	case image.Pt(msg.X, msg.Y).In(m.layout.sidebar):
		m.focusSidebar()
		return nil
	case m.focus != uiFocusEditor && image.Pt(msg.X, msg.Y).In(m.layout.editor):
		if m.activeInline != nil {
			m.focusActiveInline(uiFocusEditor)
		} else {
			m.focus = uiFocusEditor
			cmd = m.textarea.Focus()
			m.chat.Blur()
		}
		m.chat.Blur()
	case m.focus != uiFocusMain && image.Pt(msg.X, msg.Y).In(m.layout.main):
		if m.activeInline != nil {
			m.focusActiveInline(uiFocusMain)
		} else {
			m.focus = uiFocusMain
			m.textarea.Blur()
			m.chat.Focus()
		}
	}
	return cmd
}

// focusActiveInline moves focus between an inline editor and the chat while
// preserving the editor and reconciling any collapsed layout.
func (m *UI) focusActiveInline(focus uiFocusState) {
	if m.activeInline == nil {
		return
	}

	m.focus = focus
	m.textarea.Blur()
	switch focus {
	case uiFocusEditor:
		m.activeInline.SetFocused(true)
		if m.chat != nil {
			m.chat.Blur()
		}
	case uiFocusMain:
		m.activeInline.SetFocused(false)
		if m.chat != nil {
			m.chat.Focus()
			m.chat.SetSelected(m.chat.Len() - 1)
		}
	}

	if m.status != nil && m.chat != nil {
		m.updateLayoutAndSize()
	}
}

// updateSessionMessage updates an existing message in the current session in
// the chat when an assistant message is updated it may include updated tool
// calls as well that is why we need to handle creating/updating each tool call
// message too.
func (m *UI) updateSessionMessage(msg message.Message) tea.Cmd {
	// A message update means work is active; the animation clock may have
	// been frozen by a non-busy session reload (ghost-spinner guard).
	m.animClock.frozen = false
	var cmds []tea.Cmd
	existingItem := m.chat.MessageItem(msg.ID)

	if existingItem != nil {
		if assistantItem, ok := existingItem.(*chat.AssistantMessageItem); ok {
			assistantItem.SetMessage(&msg)
			assistantItem.SetPlanAgent(m.mode == uiInputModePlan)
		}
	}

	shouldRenderAssistant := chat.ShouldRenderAssistantMessage(&msg)
	// If the message of the assistant does not have any response just tool
	// calls we need to remove it, but keep the info item per finished turn
	// renders so the footer (model/provider/duration) remains visible.
	if !shouldRenderAssistant && len(msg.ToolCalls()) > 0 && existingItem != nil {
		m.chat.RemoveMessage(msg.ID)
	}

	// The info item shows for every turn with a Prism-routed model, and
	// for the final turn of the prompt. It is removed again when the
	// turn no longer qualifies (e.g. a retry reset the stream).
	if infoItem := m.chat.MessageItem(chat.AssistantInfoID(msg.ID)); chat.ShouldShowAssistantInfo(&msg) {
		if infoItem == nil {
			newInfoItem := chat.NewAssistantInfoItem(m.com.Styles, &msg, m.com.Config(), time.Unix(m.lastUserMessageTime, 0))
			m.stampInspectAgentLabels(newInfoItem)
			m.chat.AppendMessages(newInfoItem)
		}
	} else if infoItem != nil {
		m.chat.RemoveMessage(chat.AssistantInfoID(msg.ID))
	}

	m.chat.RemoveStaleToolCalls(msg.ID, msg.ToolCalls())

	var items []chat.MessageItem
	for _, tc := range msg.ToolCalls() {
		existingToolItem := m.chat.MessageItem(tc.ID)
		if toolItem, ok := existingToolItem.(chat.ToolMessageItem); ok {
			existingToolCall := toolItem.ToolCall()
			// only update if finished state changed or input changed
			// to avoid clearing the cache
			if (tc.Finished && !existingToolCall.Finished) || tc.Input != existingToolCall.Input {
				toolItem.SetToolCall(tc)
				m.promoteIsolatedDispatch(msg.ID, tc, toolItem)
			}
		}
		if existingToolItem == nil {
			items = append(items, chat.NewToolMessageItem(m.com.Styles, msg.ID, tc, nil, false, m.com.Workspace.WorkingDir()))
		}
	}

	// A Tool-role update can carry results the card has never seen —
	// the dispatch terminal record stamped after the fact (#410) — so
	// apply them like the created path does, or a client/server card
	// would spin forever on a finished dispatch.
	for _, tr := range msg.ToolResults() {
		if toolItem, ok := m.chat.MessageItem(tr.ToolCallID).(chat.ToolMessageItem); ok && toolItem != nil {
			toolItem.SetResult(&tr)
		}
	}

	m.chat.AppendMessages(items...)
	if m.chat.Follow() {
		m.chat.ScrollToBottom()
		m.chat.SelectLast()
	}

	return tea.Sequence(cmds...)
}

// handleChildSessionMessage handles messages from child sessions (agent tools).
func (m *UI) handleChildSessionMessage(event pubsub.Event[message.Message]) tea.Cmd {
	var cmds []tea.Cmd

	// Check if this is an agent tool session and parse it.
	childSessionID := event.Payload.SessionID
	_, toolCallID, ok := m.com.Workspace.ParseAgentToolSessionID(childSessionID)
	if !ok {
		return nil
	}
	// Nested tool activity means the agent is running; the animation clock
	// may have been frozen by a non-busy session reload.
	m.animClock.frozen = false

	// Child sessions created by dispatch_agent also carry conversation —
	// injected steers and the running agent's replies (#312) — which the
	// dispatch block records alongside its nested tool activity.
	if item := m.chat.MessageItem(toolCallID); item != nil {
		if block, ok := item.(*chat.DispatchToolMessageItem); ok {
			m.feedDispatchConversation(block, event)
		}
	}

	// Only the tool-call machinery below needs tool calls or results.
	if len(event.Payload.ToolCalls()) == 0 && len(event.Payload.ToolResults()) == 0 {
		return nil
	}

	// Nested tool activity means the agent is running; the animation clock
	// may have been frozen by a non-busy session reload.

	// Find the parent agent tool item.
	var agentItem chat.NestedToolContainer
	for i := 0; i < m.chat.Len(); i++ {
		item := m.chat.MessageItem(toolCallID)
		if item == nil {
			continue
		}
		if agent, ok := item.(chat.NestedToolContainer); ok {
			if toolMessageItem, ok := item.(chat.ToolMessageItem); ok {
				if toolMessageItem.ToolCall().ID == toolCallID {
					// Verify this agent belongs to the correct parent message.
					// We can't directly check parentMessageID on the item, so we trust the session parsing.
					agentItem = agent
					break
				}
			}
		}
	}

	if agentItem == nil {
		return nil
	}

	// Get existing nested tools.
	nestedTools := agentItem.NestedTools()

	// Update or create nested tool calls.
	for _, tc := range event.Payload.ToolCalls() {
		found := false
		for _, existingTool := range nestedTools {
			if existingTool.ToolCall().ID == tc.ID {
				existingTool.SetToolCall(tc)
				found = true
				break
			}
		}
		if !found {
			// Create a new nested tool item.
			nestedItem := chat.NewToolMessageItem(m.com.Styles, event.Payload.ID, tc, nil, false, m.com.Workspace.WorkingDir())
			if simplifiable, ok := nestedItem.(chat.Compactable); ok {
				simplifiable.SetCompact(true)
			}
			nestedTools = append(nestedTools, nestedItem)
		}
	}

	// Update nested tool results.
	for _, tr := range event.Payload.ToolResults() {
		for _, nestedTool := range nestedTools {
			if nestedTool.ToolCall().ID == tr.ToolCallID {
				nestedTool.SetResult(&tr)
				break
			}
		}
	}

	// Update the agent item with the new nested tools.
	agentItem.SetNestedTools(nestedTools)

	// Update the chat so it updates the index map for animations to work as expected
	m.chat.UpdateNestedToolIDs(toolCallID)

	if m.chat.Follow() {
		m.chat.ScrollToBottom()
		m.chat.SelectLast()
	}

	return tea.Sequence(cmds...)
}

// feedDispatchConversation feeds child-session conversation events into
// the dispatch block (#312): a user message that is not the initial
// dispatch prompt is a steer — a message injected into the running agent
// — and each assistant message's text is the running agent's latest
// answer, streaming as the message grows. The steer and its answer are
// what "the response streams back to the parent chat" renders: the block
// is the only sub-agent surface.
func (m *UI) feedDispatchConversation(block *chat.DispatchToolMessageItem, event pubsub.Event[message.Message]) {
	msg := event.Payload
	switch msg.Role {
	case message.User:
		// Only Steer-marked messages are steers (#410): the dispatch's
		// initial prompt and persisted todo nudges are plain user
		// messages and must never appear on the card.
		content := msg.Content()
		if !content.Steer || content.Text == "" {
			return
		}
		block.AddSteer(content.Text)
	case message.Assistant:
		text := msg.Content().Text
		if text == "" {
			return
		}
		if !block.UpdateSteerAnswer(msg.ID, text) {
			return
		}
	default:
		return
	}
	// Live dispatch activity means the animation clock must run even when
	// the loaded session is idle.
	if m.chat.Follow() {
		m.chat.ScrollToBottom()
		m.chat.SelectLast()
	}
}

// handleAgentTask feeds one dispatched agent's live state (#65, #421)
// into the matching agent block. The task's session ID is the child task
// session the dispatch_agent tool call created, and it parses back to
// that tool call's ID — the block's list ID. The block lives in the
// parent session's transcript, so the state is applied even when the
// loaded session is not the parent.
func (m *UI) handleAgentTask(task workspace.AgentTask) {
	if m.session == nil || task.SessionID == "" {
		return
	}
	// Keep the inspect view's cached task fresh (#415): the placeholder,
	// the sidebar banner and new metadata lines name the viewed agent's
	// live state.
	if m.isInspecting() && task.SessionID == m.inspecting.ID {
		fresh := task
		m.inspectTask = &fresh
	}
	_, toolCallID, ok := m.com.Workspace.ParseAgentToolSessionID(task.SessionID)
	if !ok {
		return
	}
	item := m.chat.MessageItem(toolCallID)
	if item == nil {
		return
	}
	setter, ok := item.(chat.AgentTaskSetter)
	if !ok {
		return
	}
	// Live dispatch activity means the animation clock must run even
	// when the loaded session is idle — a reloaded parent session keeps
	// its dispatch blocks animating.
	setter.SetAgentTask(task)
	if m.chat.Follow() {
		m.chat.ScrollToBottom()
		m.chat.SelectLast()
	}
}

// promoteIsolatedDispatch swaps a plain agent_dispatch block for the
// dispatch card once its input says the workspace is isolated. The block
// is built when the call starts streaming, before there is any input to
// read the workspace from, so the card can only be chosen once the input
// arrives. That is before the tool runs, so there is no result to carry
// over; live state the card missed meanwhile is seeded on the swap.
func (m *UI) promoteIsolatedDispatch(messageID string, tc message.ToolCall, item chat.ToolMessageItem) {
	if tc.Name != agent.AgentDispatchToolName || !chat.IsIsolatedDispatch(tc, nil) {
		return
	}
	if _, ok := item.(*chat.DispatchToolMessageItem); ok {
		return
	}
	card := chat.NewToolMessageItem(m.com.Styles, messageID, tc, nil, false, m.com.Workspace.WorkingDir())
	m.chat.ReplaceMessage(card)
	m.seedAgentTasks([]chat.MessageItem{card})
}

// seedAgentTasks attaches live state to dispatch blocks built from
// persisted messages (#65, #421): a reloaded session's stored
// dispatch_agent result is the running handle, so without this the block
// would render its provisioning-time state forever. Dispatches the agent
// surface does not know — from an earlier process — keep their persisted
// state.
func (m *UI) seedAgentTasks(items []chat.MessageItem) {
	for _, item := range items {
		block, ok := item.(*chat.DispatchToolMessageItem)
		if !ok {
			continue
		}
		sessionID := block.DispatchSessionID()
		if sessionID == "" {
			continue
		}
		if task, ok := m.com.Workspace.AgentTask(sessionID); ok {
			block.SetAgentTask(task)
		}
	}
}

func (m *UI) handleDialogMsg(msg tea.Msg) tea.Cmd {
	var cmds []tea.Cmd
	action := m.dialog.Update(msg)
	if action == nil {
		return tea.Batch(cmds...)
	}

	isOnboarding := m.state == uiOnboarding

	switch msg := action.(type) {
	// Generic dialog messages
	case dialog.ActionClose:
		if isOnboarding && m.dialog.ContainsDialog(dialog.ModelsID) {
			break
		}

		if m.dialog.ContainsDialog(dialog.FilePickerID) {
			defer fimage.ResetCache()
		}

		m.dialog.CloseFrontDialog()

		// A cancelled prompt-arguments dialog leaves the "/query" the user
		// typed behind. Nothing was attached, so take it back out rather
		// than leave a token that looks resolved.
		if m.pendingPromptTrigger.text != "" {
			m.removePromptToken(m.pendingPromptTrigger.start, m.pendingPromptTrigger.text)
			m.pendingPromptTrigger.text = ""
		}

		if isOnboarding {
			if cmd := m.openModelsDialog(); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}

		if m.focus == uiFocusEditor {
			cmds = append(cmds, m.textarea.Focus())
		}
	case dialog.ActionCloseOAuth:
		// Same as ActionClose, but with a cleanup command that cancels
		// the in-flight authorization before the dialog goes away.
		m.dialog.CloseFrontDialog()

		if msg.Cmd != nil {
			cmds = append(cmds, msg.Cmd)
		}

		if isOnboarding {
			if cmd := m.openModelsDialog(); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}

		if m.focus == uiFocusEditor {
			cmds = append(cmds, m.textarea.Focus())
		}
	case dialog.ActionSelectAuthMethod:
		m.dialog.CloseDialog(dialog.AuthMethodID)
		if cmd := m.openAuthenticationDialogWithMethod(msg.Provider, msg.Model, msg.ModelType, msg.UseOAuth); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.ActionCmd:
		if msg.Cmd != nil {
			cmds = append(cmds, msg.Cmd)
		}

	// Session dialog messages.
	case dialog.ActionSelectSession:
		m.dialog.CloseDialog(dialog.SessionsID)
		cmds = append(cmds, m.handleSelectSession(msg.Session))

	// Open dialog message.
	case dialog.ActionOpenDialog:
		m.dialog.CloseDialog(dialog.CommandsID)
		if cmd := m.openDialog(msg.DialogID); cmd != nil {
			cmds = append(cmds, cmd)
		}

	// Command dialog messages.
	case dialog.ActionToggleYoloMode:
		if m.mode == uiInputModePlan {
			// Same as Ctrl+Y in plan mode: YOLO only exists as YOLO
			// coding, so activating it leaves plan mode.
			if cmd := m.switchPlanToYolo(); cmd != nil {
				cmds = append(cmds, cmd)
			}
		} else {
			cmds = append(cmds, m.toggleModeAndReport(permission.PermissionModeYolo))
		}
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionToggleSysadminMode:
		cmds = append(cmds, m.toggleModeAndReport(permission.PermissionModeSysadmin))
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionSelectNotificationStyle:
		cfg := m.com.Config()
		if cfg != nil && cfg.Options != nil {
			cfg.Options.Notifications = msg.Style
			if err := m.com.Workspace.SetConfigField(config.ScopeGlobal, "options.notifications", msg.Style); err != nil {
				cmds = append(cmds, util.ReportError(err))
			} else {
				cmds = append(cmds, util.CmdHandler(util.NewInfoMsg("Notifications set to: "+msg.Style)))
			}
			// Reinitialize notification backend with new style.
			m.notifyBackend = selectNotificationBackend(m.caps, cfg)
		}
		m.dialog.CloseDialog(dialog.NotificationsID)
	case dialog.ActionNewSession:
		if m.isAgentBusy() {
			cmds = append(cmds, util.ReportWarn("Agent is busy, please wait before starting a new session..."))
			break
		}
		if cmd := m.newSession(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionSummarize:
		if m.isAgentBusy() {
			cmds = append(cmds, util.ReportWarn("Agent is busy, please wait before summarizing session..."))
			break
		}
		cmds = append(cmds, func() tea.Msg {
			err := m.com.Workspace.AgentSummarize(context.Background(), msg.SessionID)
			if err != nil {
				return util.ReportError(err)()
			}
			return nil
		})
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionToggleHelp:
		m.status.ToggleHelp()
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionExternalEditor:
		if m.isAgentBusy() {
			cmds = append(cmds, util.ReportWarn("Agent is working, please wait..."))
			break
		}
		editorValue := m.textarea.Value()
		if m.bangMode {
			editorValue = "!" + editorValue
		}
		cmds = append(cmds, m.openEditor(editorValue))
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionToggleCompactMode:
		cmds = append(cmds, m.toggleCompactMode())
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionTogglePills:
		if cmd := m.togglePillsExpanded(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionToggleThinking:
		cmds = append(cmds, m.updateCoderModel(func(model *config.SelectedModel) string {
			model.Think = !model.Think
			if model.Think {
				return "Thinking mode enabled"
			}
			return "Thinking mode disabled"
		}))
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionToggleTransparentBackground:
		// Flip what is on screen, which a host theme may have overridden,
		// rather than the config value.
		newValue := !m.isTransparent
		ws := m.com.Workspace
		cmds = append(cmds, func() tea.Msg {
			if ws.Config() == nil {
				return util.ReportError(errors.New("configuration not found"))()
			}
			if err := ws.SetConfigField(config.ScopeGlobal, "options.tui.transparent", newValue); err != nil {
				return util.ReportError(err)()
			}
			return transparencyToggledMsg{transparent: newValue}
		})
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionSwitchTheme:
		themeName := msg.Theme
		newStyles, err := styles.LoadTheme(themeName)
		if err != nil {
			cmds = append(cmds, util.ReportError(err))
			break
		}
		if err := m.com.Workspace.SetConfigField(config.ScopeGlobal, "options.tui.active_theme", themeName); err != nil {
			if m.preThemeStyles != nil {
				m.applyTheme(*m.preThemeStyles)
				m.preThemeStyles = nil
			}
			cmds = append(cmds, util.ReportError(err))
			break
		}
		m.applyTheme(newStyles)
		m.preThemeStyles = nil
		m.userAppliedTheme()
		cmds = append(cmds, util.ReportInfo("Theme switched to "+themeName))
		m.userThemeSelected = true
		m.dialog.CloseDialog(dialog.ThemeID)
	case dialog.ActionPreviewTheme:
		if newStyles, err := styles.LoadTheme(msg.Theme); err == nil {
			m.previewTheme(newStyles)
		}
	case dialog.ActionRevertThemePreview:
		if m.preThemeStyles != nil {
			m.applyTheme(*m.preThemeStyles)
			m.preThemeStyles = nil
		}
		m.dialog.CloseDialog(dialog.ThemeID)
	case dialog.ActionPreviewThemePalette:
		if newStyles, err := styles.LoadPaletteTheme(msg.Base, msg.Palette); err == nil {
			m.previewTheme(newStyles)
		}
	case dialog.ActionSaveThemePalette:
		// The theme is stored under its own name; Base only identifies the
		// built-in palette its colors are derived from.
		themeName := msg.Name
		if themeName == "" {
			themeName = msg.Base
		}

		// Write the file before touching the UI so a failed save never
		// leaves colors applied that did not reach disk.
		savePath, err := styles.ThemePath(themeName)
		if err != nil {
			cmds = append(cmds, util.ReportError(err))
			break
		}
		tf := &styles.ThemeFile{Base: msg.Base, Palette: msg.Palette}
		if err := styles.SaveThemeFile(savePath, tf); err != nil {
			cmds = append(cmds, util.ReportError(err))
			break
		}

		// Only take over the whole UI when the saved theme is the active
		// one (or the implicit default). Otherwise the preview backup
		// stays intact so esc restores the user's real theme instead of
		// leaving the edited colors applied until restart.
		activeTheme := common.ThemeNameFromConfig(m.com.Config())
		isActive := strings.EqualFold(activeTheme, themeName)
		if activeTheme == "" {
			isActive = strings.EqualFold(themeName, "charmtone-panther")
		}
		if isActive {
			newStyles, err := styles.LoadTheme(themeName)
			if err != nil {
				cmds = append(cmds, util.ReportError(err))
				break
			}
			m.applyTheme(newStyles)
			m.preThemeStyles = nil
			m.userAppliedTheme()
		}
		cmds = append(cmds, util.ReportInfo("Theme saved"))
		m.dialog.CloseDialog(dialog.ThemeEditorID)
		if td, ok := m.dialog.Dialog(dialog.ThemeID).(*dialog.Theme); ok {
			td.RefreshThemes(themeName)
		}
	case dialog.ActionEditTheme:
		m.openThemeEditorDialog(msg.Name)
	case dialog.ActionRevertThemePalette:
		if m.preThemeStyles != nil {
			m.applyTheme(*m.preThemeStyles)
			m.preThemeStyles = nil
		}
		m.dialog.CloseDialog(dialog.ThemeEditorID)
	case dialog.ActionRevertOverriddenTheme:
		// Drop any user override layered on top of the built-in: the
		// shadowing theme file and the config palette entry.
		if path, err := styles.FindThemeFile(msg.Name); err == nil {
			if err := os.Remove(path); err != nil {
				cmds = append(cmds, util.ReportError(fmt.Errorf("revert theme: %w", err)))
				break
			}
		}
		// If the reverted theme is the active one, re-apply the pristine
		// built-in so the change is visible immediately.
		if strings.EqualFold(common.ThemeNameFromConfig(m.com.Config()), msg.Name) {
			if newStyles, err := styles.LoadTheme(msg.Name); err == nil {
				m.applyTheme(newStyles)
				// A preview snapshot holds the styles from before the
				// revert; esc must not bring them back.
				m.preThemeStyles = nil
				m.userAppliedTheme()
			}
		}
		cmds = append(cmds, util.ReportInfo("Reverted "+msg.Name+" to its built-in colors"))
		m.dialog.CloseDialog(dialog.ThemeID)
		m.openThemeDialog()
	case dialog.ActionCreateTheme:
		base := msg.Base
		if base == "" {
			base = "charmtone-panther"
		}
		name := msg.Name
		exported, err := styles.ExportResolvedPalette(base)
		if err != nil {
			// Fall back to the default theme when the base theme is no
			// longer resolvable (e.g. a user theme that was since deleted).
			base = "charmtone-panther"
			exported, err = styles.ExportResolvedPalette(base)
			if err != nil {
				cmds = append(cmds, util.ReportError(err))
				break
			}
		}
		savePath, err := styles.ThemePath(name)
		if err != nil {
			cmds = append(cmds, util.ReportError(err))
			break
		}
		// ExportResolvedPalette already pins Base to the built-in root the
		// palette was resolved from. Keep it so the new theme stays
		// loadable even if a user theme used as the source is later
		// deleted or renamed.
		if err := styles.SaveThemeFile(savePath, exported); err != nil {
			cmds = append(cmds, util.ReportError(err))
			break
		}
		if err := m.com.Workspace.SetConfigField(config.ScopeGlobal, "options.tui.active_theme", name); err != nil {
			cmds = append(cmds, util.ReportError(err))
			break
		}
		cmds = append(cmds, util.ReportInfo("Created new theme: "+name))
		m.dialog.CloseDialog(dialog.ThemeNewID)
		m.dialog.CloseDialog(dialog.ThemeID)
		m.openThemeEditorDialog(name)
	case dialog.ActionRenameTheme:
		oldName := msg.OldName
		newName := strings.ToLower(msg.NewName)
		oldPath, newPath, err := styles.RenameThemeFile(oldName, newName)
		if err != nil {
			cmds = append(cmds, util.ReportError(err))
			break
		}
		cfg := m.com.Config()
		if cfg != nil && cfg.Options != nil && cfg.Options.TUI != nil && strings.EqualFold(cfg.Options.TUI.ActiveTheme, oldName) {
			if err := m.com.Workspace.SetConfigField(config.ScopeGlobal, "options.tui.active_theme", newName); err != nil {
				if rollbackErr := os.Rename(newPath, oldPath); rollbackErr != nil {
					slog.Error("Failed to roll back theme rename", "error", rollbackErr)
				}
				cmds = append(cmds, util.ReportError(err))
				break
			}
		}
		cmds = append(cmds, util.ReportInfo("Renamed theme "+oldName+" to "+newName))
		m.dialog.CloseDialog(dialog.ThemeID)
		m.openThemeDialog()
	case dialog.ActionDeleteTheme:
		if err := styles.DeleteThemeFile(msg.Name); err != nil {
			cmds = append(cmds, util.ReportError(err))
			break
		}
		// If the deleted theme was active, reset to the default theme.
		if strings.EqualFold(common.ThemeNameFromConfig(m.com.Config()), msg.Name) {
			if err := m.com.Workspace.SetConfigField(config.ScopeGlobal, "options.tui.active_theme", "charmtone-panther"); err != nil {
				cmds = append(cmds, util.ReportError(err))
				break
			}
			newStyles, err := styles.LoadTheme("charmtone-panther")
			if err != nil {
				cmds = append(cmds, util.ReportError(err))
				break
			}
			m.applyTheme(newStyles)
			m.preThemeStyles = nil
			m.userAppliedTheme()
		}
		cmds = append(cmds, util.ReportInfo("Deleted theme "+msg.Name))
		m.dialog.CloseDialog(dialog.ThemeID)
		m.openThemeDialog()
	case dialog.ActionToggleMouseSupport:
		cfg := m.com.Config()
		if cfg == nil {
			cmds = append(cmds, util.ReportError(errors.New("configuration not found")))
			break
		}
		// Flip the field on the main update path so it never races with
		// View() reading m.mouseEnabled from a background command's
		// goroutine; only the (possibly slow) config write is deferred.
		mouseEnabled := cfg.Options == nil || cfg.Options.TUI.Mouse == nil || *cfg.Options.TUI.Mouse
		newValue := !mouseEnabled
		m.mouseEnabled = newValue
		cmds = append(cmds, func() tea.Msg {
			if err := m.com.Workspace.SetConfigField(config.ScopeGlobal, "options.tui.mouse", newValue); err != nil {
				return util.ReportError(err)()
			}

			status := "disabled"
			if newValue {
				status = "enabled"
			}
			return util.NewInfoMsg("Mouse support " + status)
		})
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionQuit:
		m.quitting = true
		cmds = append(cmds, tea.Quit)
	case dialog.ActionEnableDockerMCP:
		m.dialog.CloseDialog(dialog.CommandsID)
		cmds = append(cmds, m.enableDockerMCP)
	case dialog.ActionDisableDockerMCP:
		m.dialog.CloseDialog(dialog.CommandsID)
		cmds = append(cmds, m.disableDockerMCP)
	case dialog.ActionMCPReconnect:
		m.dialog.CloseDialog(dialog.MCPServersID)
		m.dialog.CloseDialog(dialog.ChannelsID)
		cmds = append(cmds, func() tea.Msg {
			ctx := context.Background()
			if err := m.com.Workspace.MCPReconnect(ctx, msg.ServerName); err != nil {
				return util.ReportError(err)()
			}
			return util.NewInfoMsg(fmt.Sprintf("MCP server %q reconnected", msg.ServerName))
		})
	case dialog.ActionMCPRefreshTools:
		m.dialog.CloseDialog(dialog.MCPServersID)
		cmds = append(cmds, func() tea.Msg {
			m.com.Workspace.RefreshMCPTools(context.Background(), msg.ServerName)
			return util.NewInfoMsg(fmt.Sprintf("Refreshed tools for MCP server %q", msg.ServerName))
		})
	case dialog.ActionMCPRefreshPrompts:
		m.dialog.CloseDialog(dialog.MCPServersID)
		cmds = append(cmds, func() tea.Msg {
			m.com.Workspace.MCPRefreshPrompts(context.Background(), msg.ServerName)
			return util.NewInfoMsg(fmt.Sprintf("Refreshed prompts for MCP server %q", msg.ServerName))
		})
	case dialog.ActionMCPRefreshResources:
		m.dialog.CloseDialog(dialog.MCPServersID)
		cmds = append(cmds, func() tea.Msg {
			m.com.Workspace.MCPRefreshResources(context.Background(), msg.ServerName)
			return util.NewInfoMsg(fmt.Sprintf("Refreshed resources for MCP server %q", msg.ServerName))
		})
	case dialog.ActionToggleMCP:
		cmds = append(cmds, m.applyMCPToggle(msg))
	case dialog.ActionToggleSkill:
		// Sequence apply then refresh: the refresh must read the
		// overrides after the toggle commits, or the dialog shows stale
		// state.
		cmds = append(cmds, tea.Sequence(m.applySkillToggle(msg), m.refreshSkillOverrides()))
	case dialog.ActionInitializeProject:
		if m.isAgentBusy() {
			cmds = append(cmds, util.ReportWarn("Agent is busy, please wait before summarizing session..."))
			break
		}
		cmds = append(cmds, m.initializeProject())
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionSkillsReload:
		cmds = append(cmds, func() tea.Msg {
			if err := m.com.Workspace.ReloadSkills(); err != nil {
				return util.ReportError(err)()
			}
			return skillsRefreshedMsg{info: "Skills reloaded"}
		})
	case dialog.ActionSkillToggle:
		cmds = append(cmds, m.toggleSkill(msg.SkillName))
	case dialog.ActionReloadModelDiscovery:
		// Keep the dialog open; run discovery in the background and refresh
		// the list when the result arrives (modelsDiscoveryReloadedMsg).
		cmds = append(cmds, util.ReportInfo("Reloading models…"))
		cmds = append(cmds, m.reloadModelDiscovery)

	case dialog.ActionSelectModel:
		if cmd := m.handleSelectModel(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.ActionSelectReasoningEffort:
		cmds = append(cmds, m.updateCoderModel(func(model *config.SelectedModel) string {
			model.ReasoningEffort = msg.Effort
			return "Reasoning effort set to " + msg.Effort
		}))
		m.dialog.CloseDialog(dialog.ReasoningID)
	case dialog.ActionPermissionResponse:
		m.dialog.CloseDialog(dialog.PermissionsID)
		switch msg.Action {
		case dialog.PermissionAllow:
			m.com.Workspace.PermissionGrant(msg.Permission)
		case dialog.PermissionAllowForSession:
			m.com.Workspace.PermissionGrantPersistent(msg.Permission)
		case dialog.PermissionDeny:
			m.com.Workspace.PermissionDeny(msg.Permission)
		}

	case dialog.ActionPinentrySubmit:
		m.dialog.CloseDialog(dialog.PinentryID)
		m.com.Workspace.PinentryRespond(msg.RequestID, msg.Secret)
	case dialog.ActionPinentryCancel:
		m.dialog.CloseDialog(dialog.PinentryID)
		m.com.Workspace.PinentryCancel(msg.RequestID)
	case dialog.ActionSSHSubmit:
		m.dialog.CloseDialog(dialog.SSHID)
		m.com.Workspace.SSHRespond(msg.RequestID, msg.Secret)
	case dialog.ActionSSHCancel:
		m.dialog.CloseDialog(dialog.SSHID)
		m.com.Workspace.SSHCancel(msg.RequestID)

	case dialog.ActionFilePickerSelected:
		cmds = append(cmds, tea.Sequence(
			msg.Cmd(),
			func() tea.Msg {
				m.dialog.CloseDialog(dialog.FilePickerID)
				return nil
			},
			func() tea.Msg {
				fimage.ResetCache()
				return nil
			},
		))

	case dialog.ActionRunCustomCommand:
		if len(msg.Arguments) > 0 && msg.Args == nil {
			m.dialog.CloseFrontDialog()
			argsDialog := dialog.NewArguments(
				m.com,
				"Custom Command Arguments",
				"",
				msg.Arguments,
				msg, // Pass the action as the result
			)
			m.dialog.OpenDialog(argsDialog)
			break
		}
		content := msg.Content
		if msg.Args != nil {
			content = substituteArgs(content, msg.Args)
		}
		// If this is a skill command, format it using the skill's FormatInvocation method
		if msg.Skill != nil {
			content = msg.Skill.FormatInvocation()
		}
		cmds = append(cmds, m.sendMessage(content))
		m.dialog.CloseFrontDialog()
	case dialog.ActionAttachSkill:
		m.dialog.CloseFrontDialog()
		cmds = append(cmds, m.attachSkill(msg.ID, msg.Name))
	case dialog.ActionInsertMCPPrompt:
		m.dialog.CloseFrontDialog()
		// Restore the splice point the popup was closed with; the insertion
		// replaces the trigger text, so it is no longer pending.
		m.completionsStartIndex = msg.StartIndex
		m.pendingPromptTrigger.text = ""
		cmds = append(cmds, m.attachMCPPrompt(msg.Name, msg.MCPName, msg.PromptID, msg.Args))
	case dialog.ActionRunMCPPrompt:
		if len(msg.Arguments) > 0 && msg.Args == nil {
			m.dialog.CloseFrontDialog()
			title := cmp.Or(msg.Title, "MCP Prompt Arguments")
			argsDialog := dialog.NewArguments(
				m.com,
				title,
				msg.Description,
				msg.Arguments,
				msg, // Pass the action as the result
			)
			m.dialog.OpenDialog(argsDialog)
			break
		}
		cmds = append(cmds, m.runMCPPrompt(msg.ClientID, msg.PromptID, msg.Args))
	default:
		cmds = append(cmds, util.CmdHandler(msg))
	}

	return tea.Batch(cmds...)
}

// substituteArgs replaces $ARG_NAME placeholders in content with actual values.
func substituteArgs(content string, args map[string]string) string {
	for name, value := range args {
		placeholder := "$" + name
		content = strings.ReplaceAll(content, placeholder, value)
	}
	return content
}

// refreshHyperAndRetrySelect returns a command that silently refreshes
// the Hyper OAuth token and then re-runs the model selection. If the
// refresh fails, the selection resumes with ReAuthenticate set so the
// OAuth dialog opens.
func (m *UI) refreshHyperAndRetrySelect(msg dialog.ActionSelectModel) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := m.com.Workspace.RefreshOAuthToken(ctx, config.ScopeGlobal, "hyper"); err != nil {
			slog.Warn("Hyper OAuth refresh failed, requesting re-auth", "error", err)
			msg.ReAuthenticate = true
		}
		return hyperRefreshDoneMsg{action: msg}
	}
}

// reloadModelDiscovery re-runs provider model discovery and reports the
// outcome back to the update loop as a modelsDiscoveryReloadedMsg. It is
// used as a tea.Cmd.
func (m *UI) reloadModelDiscovery() tea.Msg {
	added, err := m.com.Workspace.ReloadModelDiscovery(context.Background())
	return modelsDiscoveryReloadedMsg{added: added, err: err}
}

// updateHyperCredits refreshes the displayed Hyper balance from the most
// recent /v1/credits fetch. The balance is fetched on startup, polled
// while idle and refreshed on every response during a session, so reading
// the stored value here is enough: until the first fetch lands the
// balance is unknown and stays hidden.
func (m *UI) updateHyperCredits() {
	if !m.com.IsHyper() {
		return
	}
	m.hyperCredits = hyper.Balance()
}

// fetchHyperCredits returns a command that asynchronously fetches the
// remaining Hyper credits from the /v1/credits endpoint. An expired
// OAuth token is refreshed first so a long-running session keeps
// reporting a balance.
func (m *UI) fetchHyperCredits() tea.Cmd {
	return func() tea.Msg {
		var (
			apiKey      string
			cfg         *config.Config
			providerCfg config.ProviderConfig
		)
		getAPIKey := func() (ok bool) {
			if cfg = m.com.Config(); cfg == nil || cfg.Providers == nil {
				return false
			}
			if providerCfg, ok = cfg.Providers.Get(hyper.Name); !ok {
				return false
			}
			var err error
			apiKey, err = m.com.Workspace.Resolver().ResolveValue(providerCfg.APIKey)
			return err == nil && apiKey != ""
		}
		if !getAPIKey() {
			return nil
		}

		if providerCfg.OAuthToken != nil && providerCfg.OAuthToken.IsExpired() {
			ctxRefresh, cancelRefresh := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancelRefresh()
			if err := m.com.Workspace.RefreshOAuthToken(ctxRefresh, config.ScopeGlobal, hyper.Name); err != nil {
				slog.Warn("Hyper OAuth refresh failed before fetching credits, trying with existing token", "error", err)
			} else if !getAPIKey() {
				return nil
			}
		}

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		credits, err := hyper.FetchCredits(ctx, apiKey)
		if err != nil {
			slog.Warn("Failed to fetch Hyper credits", "error", err)
			return nil
		}
		return creditsUpdatedMsg{credits: credits}
	}
}

// hyperCreditsTicker schedules the next Hyper credits poll.
func (m *UI) hyperCreditsTicker() tea.Cmd {
	return tea.Tick(hyperCreditsPollInterval, func(time.Time) tea.Msg {
		return hyperCreditsPollMsg{}
	})
}

// fetchGitBranch reads the workspace's checked-out branch off the render
// path. A failed read keeps whatever the last poll reported.
func (m *UI) fetchGitBranch() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), gitBranchFetchTimeout)
		defer cancel()
		branch, err := m.com.Workspace.GitBranch(ctx)
		if err != nil {
			slog.Warn("Failed to read the git branch", "error", err)
			return nil
		}
		return gitBranchUpdatedMsg{branch: branch}
	}
}

// gitBranchTicker schedules the next git branch poll.
func (m *UI) gitBranchTicker() tea.Cmd {
	gen := m.gitBranchPollGen
	return tea.Tick(m.gitBranchPollDelay(), func(time.Time) tea.Msg {
		return gitBranchPollMsg{gen: gen}
	})
}

// handleGitBranchPoll reads the branch and re-arms the poll timer, unless
// the tick belongs to a superseded timer.
func (m *UI) handleGitBranchPoll(msg gitBranchPollMsg) tea.Cmd {
	if msg.gen != m.gitBranchPollGen {
		return nil
	}
	return tea.Batch(m.fetchGitBranch(), m.gitBranchTicker())
}

// gitBranchPollDelay is the delay before the next git branch poll. It is
// longer while the window is known to be unfocused; terminals that do not
// report focus always poll at the regular interval.
func (m *UI) gitBranchPollDelay() time.Duration {
	if m.caps.ReportFocusEvents && !m.notifyWindowFocused {
		return gitBranchBlurredPollInterval
	}
	return gitBranchPollInterval
}

// updateCoderModel applies change to the coder model's settings, saves them
// and rebuilds the agent's models. change returns the message to report.
func (m *UI) updateCoderModel(change func(*config.SelectedModel) string) tea.Cmd {
	current, ok := m.currentModel()
	if !ok {
		return util.ReportError(errors.New("agent configuration not found"))
	}

	model := current.ModelCfg
	info := change(&model)
	if err := saveModelPick(m.com.Workspace, m.currentSessionID(), config.SelectedModelTypeLarge, model); err != nil {
		return util.ReportError(err)
	}

	info += m.nextMessageNote()
	return m.updateAgentModelCmd(func() tea.Msg {
		if err := m.com.Workspace.UpdateAgentModel(context.TODO()); err != nil {
			return util.ReportError(err)()
		}
		return util.NewInfoMsg(info)
	})
}

// handleSelectModel performs the model selection after any provider
// pre-checks (such as a silent Hyper OAuth refresh) have completed.
func (m *UI) handleSelectModel(msg dialog.ActionSelectModel) tea.Cmd {
	var cmds []tea.Cmd

	cfg := m.com.Config()
	if cfg == nil {
		return util.ReportError(errors.New("configuration not found"))
	}

	var (
		providerID   = msg.Model.Provider
		isCopilot    = providerID == string(catwalk.InferenceProviderCopilot)
		isConfigured = func() bool { _, ok := cfg.Providers.Get(providerID); return ok }
		isOnboarding = m.state == uiOnboarding
	)

	// For Hyper, if the stored OAuth token is expired, try a silent
	// refresh before deciding whether the provider is configured. Keeps
	// users from hitting a 401 on their first message after the
	// short-lived access token ages out.
	if !msg.ReAuthenticate && providerID == "hyper" {
		if pc, ok := cfg.Providers.Get(providerID); ok && pc.OAuthToken != nil && pc.OAuthToken.IsExpired() {
			return m.refreshHyperAndRetrySelect(msg)
		}
	}

	// Attempt to import GitHub Copilot tokens from VSCode if available.
	if isCopilot && !isConfigured() && !msg.ReAuthenticate {
		m.com.Workspace.ImportCopilot()
	}

	// The OpenAI and xAI providers hold exactly one credential: an
	// account login or an API key. The empty model ID marks the OAuth
	// flow's hand-off message (sign-in completed, or the method choice
	// going to OAuth), and a catalog model needs one of the credentials
	// before it can serve.
	if providerID == string(catwalk.InferenceProviderOpenAI) ||
		providerID == string(catwalk.InferenceProviderXAI) {
		providerCfg, _ := cfg.Providers.Get(providerID)
		if msg.Model.Model == "" {
			m.dialog.CloseDialog(dialog.ModelsID)
			if providerCfg.OAuthToken != nil && !msg.ReAuthenticate {
				// A sign-in just completed: reopen the list so the user
				// can pick from the now-available catalog.
				m.dialog.CloseDialog(dialog.OAuthID)
				if cmd := m.openModelsDialog(); cmd != nil {
					return cmd
				}
				return nil
			}
			return m.openAuthenticationDialog(msg.Provider, msg.Model, msg.ModelType)
		}
		if providerCfg.OAuthToken == nil && !providerCfg.HasAPIKey(m.com.Workspace.Resolver()) {
			m.dialog.CloseDialog(dialog.ModelsID)
			return m.openAuthenticationDialog(msg.Provider, msg.Model, msg.ModelType)
		}
	}

	// A provider that declares an OAuth flow but has not signed in yet can
	// serve nothing: picking one of its models opens the sign-in rather than
	// trying to build a client with no credential.
	var needsSignIn bool
	if providerCfg, ok := cfg.Providers.Get(providerID); ok {
		needsSignIn = providerCfg.NeedsSignIn()
		// The placeholder picked from the list, not handed back by a
		// finished sign-in: the catalog is still locked, so sign in again.
		if msg.Model.Model == "" && !m.dialog.ContainsDialog(dialog.OAuthID) &&
			!slices.ContainsFunc(providerCfg.Models, func(model catwalk.Model) bool { return model.Name != "" }) {
			needsSignIn = true
		}
	}

	if !isConfigured() || needsSignIn || msg.ReAuthenticate {
		m.dialog.CloseDialog(dialog.ModelsID)
		if cmd := m.openAuthenticationDialog(msg.Provider, msg.Model, msg.ModelType); cmd != nil {
			cmds = append(cmds, cmd)
		}
		return tea.Batch(cmds...)
	}

	// The sign-in placeholder's hand-off: the login just completed, so
	// reopen the list to pick from the catalog it unlocked.
	if msg.Model.Model == "" {
		m.dialog.CloseDialog(dialog.ModelsID)
		m.dialog.CloseDialog(dialog.OAuthID)
		return m.openModelsDialog()
	}

	// A ChatGPT or Grok sign-in swaps the provider's catalog for the one
	// the account serves, so a model chosen before the flow may no longer
	// exist afterward. Apply the remembered choice only when the refreshed
	// catalog still offers it; otherwise reopen the list and say so rather
	// than silently falling back to a default.
	if providerID == string(catwalk.InferenceProviderOpenAI) ||
		providerID == string(catwalk.InferenceProviderXAI) {
		if !cfg.IsModelAvailable(providerID, msg.Model.Model) {
			m.dialog.CloseDialog(dialog.ModelsID)
			cmds = append(cmds, util.ReportError(fmt.Errorf(
				"%s isn't offered by your %s account; choose another model",
				msg.Model.Model, cmp.Or(msg.Provider.Name, providerID),
			)))
			if cmd := m.openModelsDialog(); cmd != nil {
				cmds = append(cmds, cmd)
			}
			return tea.Batch(cmds...)
		}
	}

	// A large pick also switches the session it was made in; other
	// sessions keep their models.
	sessionID := ""
	if msg.ModelType == config.SelectedModelTypeLarge && !isOnboarding {
		sessionID = m.currentSessionID()
	}
	if err := saveModelPick(m.com.Workspace, sessionID, msg.ModelType, msg.Model); err != nil {
		cmds = append(cmds, util.ReportError(err))
	} else {
		if msg.ModelType == config.SelectedModelTypeLarge {
			// The plan's limits belong to the model in use, so drop the
			// previous provider's figures at once and read the new
			// provider's rather than letting them sit until the next poll.
			// A sign-in ends here too, which is when the limits first
			// become readable at all.
			m.usageMeters, m.usageProvider = nil, ""
			cmds = append(cmds, m.fetchUsage())
			// Swap the theme live based on the newly selected large
			// model's provider. Skipped when the provider resolves to
			// the already-active theme, which avoids a full markdown
			// re-render of the transcript on every selection.
			m.applyThemeForProvider(providerID)
		}
		if _, ok := cfg.Models[config.SelectedModelTypeSmall]; !ok {
			// Ensure small model is set is unset.
			smallModel := m.com.Workspace.GetDefaultSmallModel(providerID)
			if err := m.com.Workspace.UpdatePreferredModel(config.ScopeGlobal, config.SelectedModelTypeSmall, smallModel); err != nil {
				cmds = append(cmds, util.ReportError(err))
			}
		}
	}

	note := m.nextMessageNote()
	cmds = append(cmds, m.updateAgentModelCmd(func() tea.Msg {
		if err := m.com.Workspace.UpdateAgentModel(context.TODO()); err != nil {
			return util.ReportError(err)()
		}

		var (
			modelType = stringext.Capitalize(string(msg.ModelType))
			modelName = msg.Model.Model
		)
		if catwalkModel := cfg.GetModel(msg.Model.Provider, msg.Model.Model); catwalkModel != nil && catwalkModel.Name != "" {
			modelName = catwalkModel.Name
		}
		modelMsg := fmt.Sprintf("%s model changed to %s%s", modelType, modelName, note)

		return util.NewInfoMsg(modelMsg)
	}))

	m.dialog.CloseDialog(dialog.APIKeyInputID)
	m.dialog.CloseDialog(dialog.OAuthID)
	m.dialog.CloseDialog(dialog.ModelsID)

	if isOnboarding {
		m.setState(uiLanding, uiFocusEditor)
		m.com.Config().SetupAgents()
		if err := m.com.Workspace.InitCoderAgent(context.TODO()); err != nil {
			cmds = append(cmds, util.ReportError(err))
		}
		// The agent just came up: re-fetch the memoized ready/model state
		// so the landing view shows the selected model without waiting for
		// the TTL backstop.
		m.invalidateBusyCaches()
		if cmd := m.dispatchBusyRefresh(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	} else if m.com.IsHyper() {
		cmds = append(cmds, m.fetchHyperCredits())
	}

	return tea.Batch(cmds...)
}

func (m *UI) openAuthenticationDialog(provider catwalk.Provider, model config.SelectedModel, modelType config.SelectedModelType) tea.Cmd {
	var (
		dlg dialog.Dialog
		cmd tea.Cmd

		isOnboarding = m.state == uiOnboarding
	)

	switch provider.ID {
	case "hyper":
		dlg, cmd = dialog.NewOAuthHyper(m.com, isOnboarding, provider, model, modelType)
	case catwalk.InferenceProviderCopilot:
		dlg, cmd = dialog.NewOAuthCopilot(m.com, isOnboarding, provider, model, modelType)
	case catwalk.InferenceProviderOpenAI:
		providerCfg, _ := m.com.Config().Providers.Get(string(provider.ID))
		hasAPIKey := providerCfg.HasAPIKey(m.com.Workspace.Resolver())
		switch {
		case model.Model == "" || providerCfg.OAuthToken != nil:
			// The sign-in placeholder, or a re-authentication while the
			// ChatGPT login is the credential in force.
			dlg, cmd = dialog.NewOAuthOpenAI(m.com, isOnboarding, provider, model, modelType)
		case !hasAPIKey:
			// No credential at all: let the user pick the method.
			dlg = dialog.NewAuthMethod(m.com, isOnboarding, provider, model, modelType)
		default:
			// An API key is the credential in force: edit it.
			dlg, cmd = dialog.NewAPIKeyInput(m.com, isOnboarding, provider, model, modelType)
		}
	case catwalk.InferenceProviderXAI:
		providerCfg, _ := m.com.Config().Providers.Get(string(provider.ID))
		hasAPIKey := providerCfg.HasAPIKey(m.com.Workspace.Resolver())
		switch {
		case model.Model == "" || providerCfg.OAuthToken != nil:
			// The sign-in flow's hand-off, or a re-authentication while
			// the Grok login is the credential in force.
			dlg, cmd = dialog.NewOAuthGrok(m.com, isOnboarding, provider, model, modelType)
		case !hasAPIKey:
			// No credential at all: let the user pick the method.
			dlg = dialog.NewAuthMethod(m.com, isOnboarding, provider, model, modelType)
		default:
			// An API key is the credential in force: edit it.
			dlg, cmd = dialog.NewAPIKeyInput(m.com, isOnboarding, provider, model, modelType)
		}
	default:
		// A provider that declares its own OAuth flow, which is how plugin
		// providers sign in, gets the generic dialog. One that is already
		// usable with an API key keeps the key editor.
		providerCfg, known := m.com.Config().Providers.Get(string(provider.ID))
		declaredOAuth := known && providerCfg.UsesOAuth()
		switch {
		case declaredOAuth && providerCfg.OAuthToken == nil &&
			providerCfg.HasAPIKey(m.com.Workspace.Resolver()):
			dlg, cmd = dialog.NewAPIKeyInput(m.com, isOnboarding, provider, model, modelType)
		case declaredOAuth:
			dlg, cmd = dialog.NewOAuthGeneric(m.com, isOnboarding, provider, model, modelType, providerCfg.Auth)
		default:
			dlg, cmd = dialog.NewAPIKeyInput(m.com, isOnboarding, provider, model, modelType)
		}
	}

	if m.dialog.ContainsDialog(dlg.ID()) {
		m.dialog.BringToFront(dlg.ID())
		return nil
	}

	m.dialog.OpenDialogWithGrace(dlg)
	return cmd
}

// openAuthenticationDialogWithMethod opens the authentication dialog for
// the method the user chose in the auth method picker. The model the
// user selected is carried through the OAuth flow so the choice persists;
// handleSelectModel applies it only when the signed-in catalog still
// offers it and errors otherwise.
func (m *UI) openAuthenticationDialogWithMethod(provider catwalk.Provider, model config.SelectedModel, modelType config.SelectedModelType, useOAuth bool) tea.Cmd {
	isOnboarding := m.state == uiOnboarding

	var (
		dlg dialog.Dialog
		cmd tea.Cmd
	)
	if useOAuth {
		switch provider.ID {
		case catwalk.InferenceProviderOpenAI:
			dlg, cmd = dialog.NewOAuthOpenAI(m.com, isOnboarding, provider, model, modelType)
		case catwalk.InferenceProviderXAI:
			dlg, cmd = dialog.NewOAuthGrok(m.com, isOnboarding, provider, model, modelType)
		default:
			if providerCfg, ok := m.com.Config().Providers.Get(string(provider.ID)); ok && providerCfg.UsesOAuth() {
				dlg, cmd = dialog.NewOAuthGeneric(m.com, isOnboarding, provider, model, modelType, providerCfg.Auth)
			}
		}
	} else {
		dlg, cmd = dialog.NewAPIKeyInput(m.com, isOnboarding, provider, model, modelType)
	}
	if dlg == nil {
		// No flow is configured for this provider, so there is nothing to
		// open: fall back to the key prompt rather than a missing dialog.
		dlg, cmd = dialog.NewAPIKeyInput(m.com, isOnboarding, provider, model, modelType)
	}

	if m.dialog.ContainsDialog(dlg.ID()) {
		m.dialog.BringToFront(dlg.ID())
		return nil
	}

	m.dialog.OpenDialogWithGrace(dlg)
	return cmd
}

func (m *UI) handleKeyPressMsg(msg tea.KeyPressMsg) tea.Cmd {
	var cmds []tea.Cmd

	handleGlobalKeys := func(msg tea.KeyPressMsg) bool {
		// Commands, models, and help/more are not meaningful from the sidebar,
		// so they are hidden from its help (see ShortHelp/FullHelp, #114) and
		// gated off here. The sidebar case in the focus switch below does not
		// currently route through this handler, so today this only matters as a
		// guarantee: when the interactive secondary-agent sidebar lands and
		// starts routing unhandled keys through handleGlobalKeys (like the
		// editor/main cases already do), these three stay inert unless the help
		// is deliberately updated to advertise them. Keep this in lockstep with
		// the sidebar help and TestSidebarSuppressesGlobalKeys.
		notSidebar := m.focus != uiFocusSidebar
		switch {
		case notSidebar && key.Matches(msg, m.keyMap.Help):
			m.status.ToggleHelp()
			m.updateLayoutAndSize()
			return true
		case notSidebar && key.Matches(msg, m.keyMap.Commands):
			if cmd := m.openCommandsDialog(); cmd != nil {
				cmds = append(cmds, cmd)
			}
			return true
		case notSidebar && key.Matches(msg, m.keyMap.Models):
			if cmd := m.openModelsDialog(); cmd != nil {
				cmds = append(cmds, cmd)
			}
			return true
		case key.Matches(msg, m.keyMap.Sessions):
			if cmd := m.openSessionsDialog(); cmd != nil {
				cmds = append(cmds, cmd)
			}
			return true
		case key.Matches(msg, m.keyMap.Chat.Details) && m.isCompact:
			m.detailsOpen = !m.detailsOpen
			m.updateLayoutAndSize()
			return true
		case key.Matches(msg, m.keyMap.Chat.ToggleSidebar):
			if m.canToggleSidebar() {
				cmds = append(cmds, m.toggleCompactMode())
				return true
			}
		case key.Matches(msg, m.keyMap.Chat.EndFollow):
			if m.state == uiChat && m.hasSession() {
				m.chat.ScrollToBottomAndSelectLast()
				return true
			}
		case key.Matches(msg, m.keyMap.Chat.TogglePills):
			if m.state == uiChat && m.hasSession() {
				if cmd := m.togglePillsExpanded(); cmd != nil {
					cmds = append(cmds, cmd)
				}
				return true
			}
		case key.Matches(msg, m.keyMap.Suspend):
			if m.isAgentBusy() {
				cmds = append(cmds, util.ReportWarn("Agent is busy, please wait..."))
				return true
			}
			cmds = append(cmds, tea.Suspend)
			return true
		case key.Matches(msg, m.keyMap.ToggleYolo):
			if m.mode == uiInputModePlan {
				// YOLO has no meaning while planning; activating it
				// switches straight to YOLO coding.
				if cmd := m.switchPlanToYolo(); cmd != nil {
					cmds = append(cmds, cmd)
				}
				return true
			}
			if m.toggleMode(permission.PermissionModeYolo) {
				cmds = append(cmds, util.CmdHandler(util.InfoMsg{Type: util.InfoTypeYolo, Msg: yoloModeBannerMsg}))
			} else {
				cmds = append(cmds, util.ReportInfo("Yolo mode disabled"))
			}
			return true
		}
		return false
	}

	if key.Matches(msg, m.keyMap.Quit) && !m.dialog.ContainsDialog(dialog.QuitID) {
		// Always handle quit keys first
		if cmd := m.openQuitDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}

		return tea.Batch(cmds...)
	}

	// Route all messages to dialog if one is open.
	if m.dialog.HasDialogs() {
		return m.handleDialogMsg(msg)
	}

	// Inspect mode navigation (#314): bound globally so it works from
	// both editor and chat focus, but never underneath a dialog.
	if handled, cmd := m.handleInspectKeys(msg); handled {
		if cmd != nil {
			cmds = append(cmds, cmd)
		}
		return tea.Batch(cmds...)
	}

	// Tab always toggles focus between editor and chat, even when
	// an inline editor is active. This lets users collapse the
	// question form to view chat.
	if m.activeInline != nil && key.Matches(msg, m.keyMap.Tab) {
		if m.focus == uiFocusEditor {
			m.focusActiveInline(uiFocusMain)
		} else {
			m.focusActiveInline(uiFocusEditor)
		}
		return tea.Batch(cmds...)
	}

	// Route keys to active inline editor if one is showing.
	if m.activeInline != nil && m.focus == uiFocusEditor {
		if done, cmd := m.activeInline.HandleKey(msg); done {
			prev := m.activeInline
			m.activeInline = nil
			m.textarea.Focus()
			m.updateLayoutAndSize()
			if cmd != nil {
				cmds = append(cmds, cmd)
			} else if cod, ok := prev.(dialog.CmdOnDone); ok {
				if c := cod.PendingCmd(); c != nil {
					cmds = append(cmds, c)
				}
			}
		} else {
			if cmd != nil {
				cmds = append(cmds, cmd)
			}
			if m.activeInline.HeightChanged() {
				m.updateLayoutAndSize()
			}
		}
		return tea.Batch(cmds...)
	}

	// Handle cancel key when agent is busy.
	if key.Matches(msg, m.keyMap.Chat.Cancel) && !m.isInspecting() {
		if m.isAgentBusy() {
			if cmd := m.cancelAgent(); cmd != nil {
				cmds = append(cmds, cmd)
			}
			return tea.Batch(cmds...)
		}
	}

	switch m.state {
	case uiOnboarding:
		return tea.Batch(cmds...)
	case uiInitialize:
		cmds = append(cmds, m.updateInitializeView(msg)...)
		return tea.Batch(cmds...)
	case uiChat, uiLanding:
		switch m.focus {
		case uiFocusEditor:
			// The editor is read-only while inspecting a sub-agent
			// (#415): the transcript on screen is the child's, and a
			// prompt typed here would land in the parent the user
			// cannot see. Inspect keys (esc, ctrl+], ctrl+x) were
			// routed earlier by handleInspectKeys; everything else —
			// typing, paste, submit, @ and / triggers — is swallowed,
			// except Tab: moving focus to the chat is the only keyboard
			// way to scroll the transcript.
			if m.isInspecting() && !key.Matches(msg, m.keyMap.Tab) {
				return tea.Batch(cmds...)
			}

			// Handle completions if open.
			if m.completionsOpen {
				if msg, ok := m.completions.Update(msg); ok {
					switch msg := msg.(type) {
					case completions.SelectionMsg[completions.SkillCompletionValue]:
						cmds = append(cmds, m.insertSkillCompletion(msg.Value))
						if !msg.KeepOpen {
							m.closeCompletions()
						}
					case completions.SelectionMsg[completions.PromptCompletionValue]:
						cmds = append(cmds, m.insertMCPPromptCompletion(msg.Value))
						if !msg.KeepOpen {
							m.closeCompletions()
						}
					case completions.SelectionMsg[completions.FileCompletionValue]:
						cmds = append(cmds, m.insertFileCompletion(msg.Value.Path))
						if !msg.KeepOpen {
							m.closeCompletions()
						}
					case completions.SelectionMsg[completions.AgentCompletionValue]:
						cmds = append(cmds, m.insertAgentCompletion(msg.Value.Handle))
						if !msg.KeepOpen {
							m.closeCompletions()
						}
					case completions.SelectionMsg[completions.ResourceCompletionValue]:
						cmds = append(cmds, m.insertMCPResourceCompletion(msg.Value))
						if !msg.KeepOpen {
							m.closeCompletions()
						}
					case completions.ClosedMsg:
						m.completionsOpen = false
						m.completionsTrigger = completions.TriggerNone
					}
					return tea.Batch(cmds...)
				}
			}

			if m.changeAttachments(func() bool { return m.attachments.Update(msg) }) {
				return tea.Batch(cmds...)
			}

			switch {
			case key.Matches(msg, m.keyMap.ShiftTab):
				if cmd := m.toggleInputMode(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			case key.Matches(msg, m.keyMap.Editor.AddImage):
				if cmd := m.openFilesDialog(); cmd != nil {
					cmds = append(cmds, cmd)
				}

			case key.Matches(msg, m.keyMap.Editor.PasteImage):
				if !m.currentModelSupportsImages() {
					cmds = append(cmds, util.ReportWarn(fmt.Sprintf("%s doesn't support images", m.currentModelName())))
					break
				}
				cmds = append(cmds, m.pasteImageFromClipboard)

			case key.Matches(msg, m.keyMap.Editor.SendMessage):
				if m.modeSwitching {
					cmds = append(cmds, util.ReportInfo("Switching input mode, one moment..."))
					break
				}
				prevHeight := m.textarea.Height()
				value := m.textarea.Value()
				if before, ok := strings.CutSuffix(value, "\\"); ok {
					// If the last character is a backslash, remove it and add a newline.
					m.textarea.SetValue(before)
					if cmd := m.handleTextareaHeightChange(prevHeight); cmd != nil {
						cmds = append(cmds, cmd)
					}
					break
				}

				// Otherwise, send the message. Keep the raw editor value
				// around: a leading @handle that is refused or fails to
				// deliver restores the pre-submit state (#414).
				savedValue := value
				m.textarea.Reset()
				if cmd := m.handleTextareaHeightChange(prevHeight); cmd != nil {
					cmds = append(cmds, cmd)
				}

				value = strings.TrimSpace(value)
				if value == "exit" || value == "quit" {
					return m.openQuitDialog()
				}

				// Bang mode wins over slash commands: a shell command that
				// happens to start with "/clear" or "/compact" must run in
				// the shell, not be hijacked as a slash command.
				if m.bangMode && value != "" {
					m.bangMode = false
					m.setEditorPrompt(m.permModeCached())
					m.randomizePlaceholders()
					m.historyReset()
					return tea.Batch(m.runShellCommand(value))
				}

				if cmd, ok := m.handleSlashCommand(value); ok {
					return cmd
				}

				attachments := m.attachments.List()
				savedMentionAttachments := m.mentionAttachments
				savedDiscardedMentions := m.discardedMentions
				m.changeAttachments(func() bool { m.attachments.Reset(); return true })
				m.resetMentionTracking()
				if len(value) == 0 && !message.ContainsTextAttachment(attachments) {
					// Enter on an empty editor while a ready plan is pending
					// reopens the dismissed handoff prompt.
					if m.mode == uiInputModePlan && m.hasSession() && m.planReadySessionID == m.session.ID {
						m.openPlanHandoff()
					}
					return nil
				}

				m.randomizePlaceholders()
				m.historyReset()

				// A prompt that opens with a live agent's @handle routes to
				// that agent's injection queue instead of starting a parent
				// turn (#313), the editor's attachments included (#414). A
				// steer that is refused or fails to deliver restores the
				// editor's pre-submit state: the typed text, the chips and
				// the mention tracking, with the warning or error still
				// shown.
				if cmd, handled, delivered := m.routeLeadingAgentHandle(value, attachments); handled {
					if !delivered {
						restoredHeight := m.textarea.Height()
						m.textarea.SetValue(savedValue)
						if cmd := m.handleTextareaHeightChange(restoredHeight); cmd != nil {
							cmds = append(cmds, cmd)
						}
						m.attachments.Set(attachments)
						m.mentionAttachments = savedMentionAttachments
						m.discardedMentions = savedDiscardedMentions
					}
					return tea.Batch(cmd, m.loadPromptHistory())
				}

				// Mid-sentence @handle mentions stay a normal parent turn —
				// verbatim text, plus an agent card per mentioned dispatch.
				attachments = append(attachments, m.agentMentionAttachments(value)...)

				return tea.Batch(m.sendMessage(value, attachments...), m.loadPromptHistory())
			case key.Matches(msg, m.keyMap.Chat.NewSession):
				if !m.hasSession() {
					break
				}
				if m.isCurrentSessionBusy() {
					cmds = append(cmds, util.ReportWarn("Agent is busy, please wait before starting a new session..."))
					break
				}
				if cmd := m.newSession(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			case key.Matches(msg, m.keyMap.Tab):
				if m.state != uiLanding {
					m.setState(m.state, uiFocusMain)
					m.textarea.Blur()
					m.chat.Focus()
					m.chat.SetSelected(m.chat.Len() - 1)
				}
			case key.Matches(msg, m.keyMap.Editor.OpenEditor):
				if m.isAgentBusy() {
					cmds = append(cmds, util.ReportWarn("Agent is working, please wait..."))
					break
				}
				editorValue := m.textarea.Value()
				if m.bangMode {
					editorValue = "!" + editorValue
				}
				cmds = append(cmds, m.openEditor(editorValue))
			case key.Matches(msg, m.keyMap.Editor.Newline):
				prevHeight := m.textarea.Height()
				m.textarea.InsertRune('\n')
				m.closeCompletions()
				cmds = append(cmds, m.updateTextareaWithPrevHeight(msg, prevHeight))
			case key.Matches(msg, m.keyMap.Editor.HistoryPrev):
				cmd := m.handleHistoryUp(msg)
				if cmd != nil {
					cmds = append(cmds, cmd)
				}
			case key.Matches(msg, m.keyMap.Editor.HistoryNext):
				cmd := m.handleHistoryDown(msg)
				if cmd != nil {
					cmds = append(cmds, cmd)
				}
			case key.Matches(msg, m.keyMap.Editor.Escape):
				cmd := m.handleHistoryEscape(msg)
				if cmd != nil {
					cmds = append(cmds, cmd)
				}
			case key.Matches(msg, m.keyMap.Editor.Commands) && m.textarea.Value() == "":
				if cmd := m.openCommandsDialog(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			default:
				if handleGlobalKeys(msg) {
					// Handle global keys first before passing to textarea.
					break
				}

				// Bang mode: backspace on already-empty prompt exits.
				if m.bangMode && m.bangWasEmpty && msg.Code == tea.KeyBackspace {
					m.bangMode = false
					m.bangWasEmpty = false
					m.setEditorPrompt(m.permModeCached())
					break
				}

				// Token backspace: a token the editor draws as one
				// highlighted unit deletes as one unit whenever the cursor
				// sits at its end. This is deliberately independent of the
				// insertion record below, which is armed by a completion and
				// disarmed by the next keystroke — so without this, coming
				// back to a mention after typing anything else deleted it a
				// character at a time despite still rendering as one chip.
				// Not while the completions popup is open: there the "token"
				// is the query the user is still typing, and eating the whole
				// thing on one backspace — plus closing the popup — makes a
				// single typo cost the entire mention, with no undo to get it
				// back.
				if msg.Code == tea.KeyBackspace && !m.bangMode && !m.completionsOpen {
					if start, ok := m.tokenEndingAtCursor(); ok {
						deleted := m.tokenTextAt(start)
						prevHeight := m.textarea.Height()
						val := m.textarea.Value()
						cur := m.textarea.ByteOffset()
						m.textarea.SetValue(val[:start] + val[cur:])
						m.textarea.SetCursorByteOffset(start)
						m.clearCompletionRange()
						m.dropMentionAttachment(deleted)
						if cmd := m.handleTextareaHeightChange(prevHeight); cmd != nil {
							cmds = append(cmds, cmd)
						}
						m.updateHistoryDraft(val)
						if m.completionsOpen {
							m.closeCompletions()
						}
						return tea.Batch(cmds...)
					}
				}

				// Atomic backspace: delete the entire last-inserted
				// completion text (file path, resource name) in one go
				// instead of character by character. Only fires when
				// backspace is pressed immediately after insertion with
				// no intervening edits.
				if msg.Code == tea.KeyBackspace && m.lastCompletionEnd > 0 {
					val := m.textarea.Value()
					// Require the recorded run to still be sitting where it
					// was inserted. Length alone would let a same-length
					// value from history recall or a paste be treated as the
					// completion and get its middle cut out.
					if len(val) == m.lastCompletionEnd &&
						val[m.lastCompletionStart:m.lastCompletionEnd] == m.lastCompletionText {
						prevHeight := m.textarea.Height()
						m.textarea.SetValue(val[:m.lastCompletionStart])
						m.textarea.MoveToEnd()
						// Remove the attachment that was added alongside
						// this @file mention, so the chip disappears with
						// the text.
						m.dropCompletionAttachment(val[:m.lastCompletionStart])
						m.clearCompletionRange()
						// Deleting a wrapped completion changes the editor's
						// height, and the deletion is a draft edit like any
						// other; skipping either left the layout stale until
						// the next keystroke.
						if cmd := m.handleTextareaHeightChange(prevHeight); cmd != nil {
							cmds = append(cmds, cmd)
						}
						m.updateHistoryDraft(val)
						// A keep-open insert (up/down-insert) leaves the popup
						// up; its query no longer matches anything now.
						if m.completionsOpen {
							m.closeCompletions()
						}
						return tea.Batch(cmds...)
					}
					// Text changed since insertion; invalidate.
					m.clearCompletionRange()
				}

				// Any non-backspace key clears the atomic-delete range.
				if msg.Code != tea.KeyBackspace {
					m.clearCompletionRange()
				}

				// Check for completion triggers before passing to textarea.
				curValue := m.textarea.Value()
				curIdx := len(curValue)

				// Trigger file completions on @.
				//
				// Bang mode is excluded for the same reason the '/' trigger
				// and the highlighter exclude it: the line is a shell
				// command, and a mention inserts a literal '@' the shell
				// would pass through to the program (`cat @main.go`).
				//
				// The cursor must also be at the end of the value, because
				// curIdx above is the value length rather than the cursor and
				// insertCompletionText splices at completionsStartIndex then
				// MoveToEnd()s — opening the popup with the cursor elsewhere
				// strands the typed '@' and appends the mention at the end.
				// Same guard the '/' trigger uses below.
				if msg.String() == "@" && !m.completionsOpen && !m.bangMode &&
					m.textarea.ByteOffset() == curIdx {
					// Only show if beginning of prompt or after whitespace.
					if curIdx == 0 || (curIdx > 0 && isWhitespace(curValue[curIdx-1])) {
						m.completionsOpen = true
						m.completionsTrigger = completions.TriggerFile
						m.completionsQuery = ""
						m.completionsStartIndex = curIdx
						m.completionsPositionStart = m.completionsPosition()
						depth, limit := m.com.Config().Options.TUI.Completions.Limits()
						cmds = append(cmds, m.completions.Open(depth, limit, hostOpenFiles(m.com.Workspace)))
					}
				}

				// Trigger skill completions on / mid-prompt. At the start of
				// an empty prompt the commands dialog handles '/' instead
				// (see the Editor.Commands binding above), so here we only
				// fire when the textarea already has content and '/' begins
				// a new word.
				//
				// curIdx is the length of the value, not the cursor, and
				// insertCompletionText splices at completionsStartIndex and
				// then MoveToEnd()s — so opening the popup with the cursor
				// anywhere but the end would append the chosen skill to the
				// end of the prompt and strand the '/' the user typed where
				// the cursor actually was. Requiring the two to agree keeps
				// the index honest; the '@' trigger above has the same
				// end-of-value assumption, and #250's atomic backspace
				// depends on it as well.
				if msg.String() == "/" && !m.completionsOpen && !m.bangMode &&
					m.textarea.ByteOffset() == curIdx {
					if curIdx > 0 && isWhitespace(curValue[curIdx-1]) {
						m.openSkillCompletions(curIdx)
					}
				}

				// remove the details if they are open when user starts typing
				if m.detailsOpen {
					m.detailsOpen = false
					m.updateLayoutAndSize()
				}

				prevHeight := m.textarea.Height()
				cmds = append(cmds, m.updateTextareaWithPrevHeight(msg, prevHeight))

				// Bang mode: enter when "!" is typed at the start of the
				// prompt, optionally preceded by whitespace (either on an
				// empty/whitespace-only prompt or prepended to existing text).
				// Exit on backspace clearing the last character.
				newVal := m.textarea.Value()
				trimmedNew := strings.TrimLeftFunc(newVal, unicode.IsSpace)
				trimmedCur := strings.TrimLeftFunc(curValue, unicode.IsSpace)
				if !m.bangMode && strings.HasPrefix(trimmedNew, "!") && !strings.HasPrefix(trimmedCur, "!") {
					m.bangMode = true
					m.bangWasEmpty = len(strings.TrimSpace(curValue)) == 0
					// Strip leading whitespace and the "!" from the textarea
					// while preserving the cursor position relative to the
					// command text.
					col := m.textarea.Column()
					line := m.textarea.Line()
					stripped := trimmedNew[1:]
					m.textarea.SetValue(stripped)
					m.textarea.SetCursorColumn(max(0, col-(len(newVal)-len(stripped))))
					_ = line // cursor line doesn't change; prefix removed
					m.setEditorPrompt(m.permModeCached())
				} else if m.bangMode && newVal == "" && curValue != "" {
					// Just cleared last character; mark empty, stay in bang mode.
					m.bangWasEmpty = true
				} else if m.bangMode && newVal != "" {
					m.bangWasEmpty = false
				}

				// Any text modification becomes the current draft.
				m.updateHistoryDraft(curValue)

				// After updating textarea, check if we need to filter completions.
				// Skip filtering on the initial trigger keystroke since items
				// are loading async.
				if m.completionsOpen && msg.String() != string(m.completionsTrigger) {
					newValue := m.textarea.Value()
					newIdx := len(newValue)

					// Close completions if cursor moved before start.
					if newIdx <= m.completionsStartIndex {
						m.closeCompletions()
					} else if msg.String() == "space" {
						// Close on space.
						m.closeCompletions()
					} else {
						// Extract current word and filter.
						word := m.textareaWord()
						switch {
						case !strings.HasPrefix(word, string(m.completionsTrigger)):
							m.closeCompletions()
						case m.completionsTrigger == completions.TriggerSkill &&
							!wordCanBeSkillToken(word):
							// '/' also begins every absolute path, and the
							// trigger cannot tell the two apart from the
							// slash alone. A second separator settles it:
							// skill names never contain one, so the user is
							// typing a path and the popup must get out of
							// the way.
							m.closeCompletions()
						default:
							m.completionsQuery = word[1:]
							m.completions.Filter(m.completionsQuery)
							// An open popup with nothing in it still swallows
							// enter and the arrow keys — the prompt cannot be
							// submitted until the user finds escape. Nothing
							// is drawn in that state either, so there is no
							// hint as to what is eating the key.
							//
							// Only the skill popup is closed on an empty
							// filter: its items are installed synchronously
							// by SetSkillItems, so empty really means "no
							// match". The file popup loads asynchronously and
							// is legitimately empty until the walk returns.
							if m.completionsTrigger == completions.TriggerSkill &&
								!m.completions.HasItems() {
								m.closeCompletions()
							}
						}
					}
				}
			}
		case uiFocusSidebar:
			// The sidebar is currently a read-only status panel, so it only
			// handles focus/scroll keys and intentionally does NOT fall through
			// to handleGlobalKeys — every other key is inert while it's focused.
			// When the interactive secondary-agent sidebar lands, route its keys
			// here (and add `default: handleGlobalKeys(msg)` to keep global keys
			// working, mirroring the editor/main cases). handleGlobalKeys already
			// gates commands/models/help for sidebar focus, so those stay inert
			// unless you also un-hide them from the sidebar help (#114).
			switch {
			case key.Matches(msg, m.keyMap.Tab), key.Matches(msg, m.keyMap.Editor.Escape):
				m.focus = uiFocusEditor
				cmds = append(cmds, m.textarea.Focus())
			case key.Matches(msg, m.keyMap.Chat.ToggleSidebar):
				// Hiding the sidebar is the one global key that belongs
				// here: toggleCompactMode hands focus back to the editor
				// itself, so nothing is left inert.
				if m.canToggleSidebar() {
					cmds = append(cmds, m.toggleCompactMode())
				}
			case key.Matches(msg, m.keyMap.Chat.Up):
				m.sidebarOffset = max(0, m.sidebarOffset-1)
				m.sidebarScrollbarSeq++
				m.sidebarScrollbarVisible = true
				cmds = append(cmds, sidebarScrollbarHideCmd(m.sidebarScrollbarSeq))
			case key.Matches(msg, m.keyMap.Chat.Down):
				m.sidebarOffset = min(m.sidebarOffset+1, m.sidebarMaxOffsetVal)
				m.sidebarScrollbarSeq++
				m.sidebarScrollbarVisible = true
				cmds = append(cmds, sidebarScrollbarHideCmd(m.sidebarScrollbarSeq))
			}
		case uiFocusMain:
			switch {
			case key.Matches(msg, m.keyMap.ShiftTab):
				if cmd := m.toggleInputMode(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			case key.Matches(msg, m.keyMap.Tab):
				// A selected live A2UI surface consumes Tab for its own
				// focus ring (#44); pane switching applies only when no
				// item claims the key.
				if ok, cmd := m.chat.HandleKeyMsg(msg); ok {
					cmds = append(cmds, cmd)
					break
				}
				if m.isCompact {
					m.focus = uiFocusEditor
					cmds = append(cmds, m.textarea.Focus())
					m.chat.Blur()
				} else {
					m.focusSidebar()
				}
			case key.Matches(msg, m.keyMap.Chat.NewSession):
				if !m.hasSession() {
					break
				}
				if m.isCurrentSessionBusy() {
					cmds = append(cmds, util.ReportWarn("Agent is busy, please wait before starting a new session..."))
					break
				}
				m.focus = uiFocusEditor
				if cmd := m.newSession(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			case key.Matches(msg, m.keyMap.Chat.Expand):
				m.chat.ToggleExpandedSelectedItem()
			case key.Matches(msg, m.keyMap.Chat.Up):
				m.markScrollOnly()
				m.chat.ScrollBy(-1)
				if !m.chat.SelectedItemInView() {
					m.chat.SelectPrev()
					m.chat.ScrollToSelected()
				}
			case key.Matches(msg, m.keyMap.Chat.Down):
				m.markScrollOnly()
				m.chat.ScrollBy(1)
				if !m.chat.SelectedItemInView() {
					m.chat.SelectNext()
					m.chat.ScrollToSelected()
				}
			case key.Matches(msg, m.keyMap.Chat.UpOneItem):
				m.chat.SelectPrev()
				m.chat.ScrollToSelected()
			case key.Matches(msg, m.keyMap.Chat.DownOneItem):
				m.chat.SelectNext()
				m.chat.ScrollToSelected()
			case key.Matches(msg, m.keyMap.Chat.HalfPageUp):
				m.markScrollOnly()
				m.chat.ScrollBy(-m.chat.Height() / 2)
				m.chat.SelectFirstInView()
			case key.Matches(msg, m.keyMap.Chat.HalfPageDown):
				m.markScrollOnly()
				m.chat.ScrollBy(m.chat.Height() / 2)
				m.chat.SelectLastInView()
			case key.Matches(msg, m.keyMap.Chat.PageUp):
				m.markScrollOnly()
				m.chat.ScrollBy(-m.chat.Height())
				m.chat.SelectFirstInView()
			case key.Matches(msg, m.keyMap.Chat.PageDown):
				m.markScrollOnly()
				m.chat.ScrollBy(m.chat.Height())
				m.chat.SelectLastInView()
			case key.Matches(msg, m.keyMap.Chat.Home):
				m.chat.ScrollToTop()
				m.chat.SelectFirst()
			case key.Matches(msg, m.keyMap.Chat.End):
				m.chat.ScrollToBottomAndSelectLast()
			default:
				if ok, cmd := m.chat.HandleKeyMsg(msg); ok {
					cmds = append(cmds, cmd)
				} else {
					handleGlobalKeys(msg)
				}
			}
		default:
			handleGlobalKeys(msg)
		}
	default:
		handleGlobalKeys(msg)
	}

	return tea.Sequence(cmds...)
}

// drawHeader draws the header section of the UI.
func (m *UI) drawHeader(scr uv.Screen, area uv.Rectangle) {
	m.header.drawHeader(
		scr,
		area,
		m.session,
		m.isCompact,
		m.detailsOpen,
		area.Dx(),
		m.lspErrorCount(),
		m.hyperCredits,
		m.usageForCurrentModel(),
		m.gitBranchLabel(),
		m.subAgentsRunning,
		m.backgroundJobs,
		m.currentContextWindow(),
	)
}

// Draw implements [uv.Drawable] and draws the UI model.
func (m *UI) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	layout := m.generateLayout(area.Dx(), area.Dy())

	if m.layout != layout {
		m.layout = layout
		m.updateSize()
	} else if m.state == uiChat && m.hasSession() {
		// Re-render pills on every draw so the box appears even when
		// the layout footprint hasn't changed (e.g. todos arrived
		// while the panel was collapsed). updateSize already calls
		// renderPills, but only when the layout actually differs;
		// this catches the steady-state case.
		m.renderPills()
	}

	if m.state == uiChat && m.hasSession() && !m.isCompact {
		m.updateSidebarScrollState()
	}

	// Clear the screen first. View reuses its canvas between frames, so
	// nothing may be drawn before this clear.
	screen.Clear(scr)

	switch m.state {
	case uiOnboarding:
		m.drawHeader(scr, layout.header)

		// NOTE: Onboarding flow will be rendered as dialogs below, but
		// positioned at the bottom left of the screen.

	case uiInitialize:
		m.drawHeader(scr, layout.header)

		main := uv.NewStyledString(m.initializeView())
		main.Draw(scr, layout.main)

	case uiLanding:
		m.drawHeader(scr, layout.header)
		main := uv.NewStyledString(m.landingView())
		main.Draw(scr, layout.main)

		if m.activeInline != nil {
			m.activeInline.SetFocused(m.focus == uiFocusEditor)
			if collapsed, ok := m.collapsedInlineEditor(); ok {
				collapsed.DrawCollapsed(scr, layout.editor)
				m.inlineCursor = nil
			} else {
				m.inlineCursor = m.activeInline.Draw(scr, layout.editor)
			}
		} else {
			editor := uv.NewStyledString(m.renderEditorView(layout.editor.Dx()))
			editor.Draw(scr, layout.editor)
			m.inlineCursor = nil
		}

	case uiChat:
		if m.isCompact {
			m.drawHeader(scr, layout.header)
		} else {
			m.drawSidebar(scr, layout.sidebar)
		}

		m.chat.Draw(scr, layout.main)
		if layout.pills.Dy() > 0 && m.pillsView != "" {
			uv.NewStyledString(m.pillsView).Draw(scr, layout.pills)
		}

		// Render at the draw rect's width so the attachment row's
		// overflow and hit-test bounds match what ends up on screen.
		if m.activeInline != nil {
			m.activeInline.SetFocused(m.focus == uiFocusEditor)
			if collapsed, ok := m.collapsedInlineEditor(); ok {
				collapsed.DrawCollapsed(scr, layout.editor)
				m.inlineCursor = nil
			} else {
				m.inlineCursor = m.activeInline.Draw(scr, layout.editor)
			}
		} else {
			editor := uv.NewStyledString(m.renderEditorView(layout.editor.Dx()))
			editor.Draw(scr, layout.editor)
			m.inlineCursor = nil
		}

		// Draw details overlay in compact mode when open
		if m.isCompact && m.detailsOpen {
			m.drawSessionDetails(scr, layout.sessionDetails)
		}
	}

	isOnboarding := m.state == uiOnboarding

	// Add status and help layer
	m.status.SetHideHelp(isOnboarding)
	m.status.SetMode(m.mode, m.permModeCached())
	m.status.Draw(scr, layout.status)

	// Draw completions popup if open
	if !isOnboarding && m.completionsOpen && m.completions.HasItems() {
		w, h := m.completions.Size()
		x := m.completionsPositionStart.X
		y := m.completionsPositionStart.Y - h

		screenW := area.Dx()
		if x+w > screenW {
			x = screenW - w
		}
		x = max(0, x)
		y = max(0, y+1) // Offset for attachments row

		completionsView := uv.NewStyledString(m.completions.Render())
		completionsView.Draw(scr, image.Rectangle{
			Min: image.Pt(x, y),
			Max: image.Pt(x+w, y+h),
		})
	}

	// Debugging rendering (visually see when the tui rerenders)
	if os.Getenv("CRUSH_UI_DEBUG") == "true" {
		debugView := lipgloss.NewStyle().Background(lipgloss.ANSIColor(rand.Intn(256))).Width(4).Height(2)
		debug := uv.NewStyledString(debugView.String())
		debug.Draw(scr, image.Rectangle{
			Min: image.Pt(4, 1),
			Max: image.Pt(8, 3),
		})
	}

	// This needs to come last to overlay on top of everything. We always pass
	// the full screen bounds because the dialogs will position themselves
	// accordingly.
	if m.dialog.HasDialogs() {
		return m.dialog.Draw(scr, scr.Bounds())
	}

	switch m.focus {
	case uiFocusEditor:
		if m.layout.editor.Dy() <= 0 {
			// Don't show cursor if editor is not visible
			return nil
		}
		if m.detailsOpen && m.isCompact {
			// Don't show cursor if details overlay is open
			return nil
		}

		if m.activeInline != nil {
			return m.inlineEditorCursor()
		}

		if m.textarea.Focused() {
			cur := m.textarea.Cursor()
			cur.X++                            // Adjust for app margins
			cur.Y += m.layout.editor.Min.Y + 1 // Offset for attachments row
			return cur
		}
	}
	return nil
}

// inlineEditorCursor places the cursor the active inline editor drew
// on screen, or returns nil when it falls outside the editor area, so a
// squeezed editor never shows its cursor on the help line or off screen.
func (m *UI) inlineEditorCursor() *tea.Cursor {
	cur := m.inlineCursor
	if cur == nil {
		return nil
	}
	editor := m.layout.editor
	if cur.X < 0 || cur.X >= editor.Dx() || cur.Y < 0 || cur.Y >= editor.Dy() {
		return nil
	}
	placed := *cur
	placed.X++               // Adjust for app margins
	placed.Y += editor.Min.Y // Inline editor draws from area top
	return &placed
}

// mouseMode determines the Bubble Tea mouse reporting mode to request for
// the current frame. When mouse support is disabled via configuration, no
// mouse mode is requested so the terminal emulator (or tmux) can handle
// text selection, copy/paste, and scrolling natively. Inline editors and
// hoverable dialogs need motion events even without a button pressed (e.g.
// for hover/drag), so they use MouseModeAllMotion; everything else only
// needs click/drag tracking via MouseModeCellMotion.
func mouseMode(enabled, wantsMotion bool) tea.MouseMode {
	switch {
	case !enabled:
		return tea.MouseModeNone
	case wantsMotion:
		return tea.MouseModeAllMotion
	default:
		return tea.MouseModeCellMotion
	}
}

// View renders the UI model's view.
func (m *UI) View() tea.View {
	var v tea.View
	v.AltScreen = true
	if !m.isTransparent {
		v.BackgroundColor = m.com.Styles.Background
	}
	v.MouseMode = mouseMode(m.mouseEnabled, m.activeInline != nil || m.dialog.HandlesHover())
	v.ReportFocus = m.caps.ReportFocusEvents
	v.WindowTitle = "crush " + home.Short(m.com.Workspace.WorkingDir())

	key, cacheable := m.currentFrameKey()
	if cacheable {
		if content, cursor, ok := m.frames.get(key); ok {
			v.Content = content
			v.Cursor = cursor
			m.applyTerminalStatus(&v)
			return v
		}
	}

	// Reuse the canvas between frames: a full-screen buffer is the largest
	// allocation of a frame. This relies on Draw clearing the screen
	// before it draws anything.
	if m.canvas.RenderBuffer == nil || m.canvas.Width() != m.width || m.canvas.Height() != m.height {
		m.canvas = uv.NewScreenBuffer(m.width, m.height)
	}
	canvas := m.canvas
	v.Cursor = m.Draw(canvas, canvas.Bounds())

	content := strings.ReplaceAll(canvas.Render(), "\r\n", "\n") // normalize newlines
	contentLines := strings.Split(content, "\n")
	for i, line := range contentLines {
		// Trim trailing spaces for concise rendering
		contentLines[i] = strings.TrimRight(line, " ")
	}

	content = strings.Join(contentLines, "\n")

	v.Content = content
	if cacheable {
		m.storeFrame(key, content, v.Cursor)
	}
	m.applyTerminalStatus(&v)

	return v
}

// applyTerminalStatus attaches the program status, how to resume Crush, and
// the terminal progress bar while the agent is busy. Kept outside the frame
// cache so the randomized progress value stays fresh.
func (m *UI) applyTerminalStatus(v *tea.View) {
	v.ProgramStatus = m.programStatus()
	v.ProgramResume = m.programResume()
	if m.progressBarEnabled && m.sendProgressBar && m.isAgentBusy() {
		// HACK: use a random percentage to prevent ghostty from hiding it
		// after a timeout.
		v.ProgressBar = tea.NewProgressBar(tea.ProgressBarIndeterminate, rand.Intn(100))
	}
}

// ShortHelp implements [help.KeyMap].
func (m *UI) ShortHelp() []key.Binding {
	var binds []key.Binding
	k := &m.keyMap

	// When an inline editor is active, show its help.
	if m.activeInline != nil {
		if m.focus == uiFocusEditor {
			return m.activeInline.ShortHelp()
		}
		return []key.Binding{
			m.inlineFocusHelp(),
			k.Chat.UpDown,
			k.Chat.PageUp,
			k.Chat.PageDown,
		}
	}

	tab := k.Tab
	commands := k.Commands
	if m.focus == uiFocusEditor && m.textarea.Value() == "" {
		commands.SetHelp("/ or ctrl+p", "commands")
	}

	switch m.state {
	case uiInitialize:
	case uiChat:
		// Show cancel binding if agent is busy.
		if m.isAgentBusy() && !m.isInspecting() {
			cancelBinding := k.Chat.Cancel
			if m.isCanceling {
				cancelBinding.SetHelp("esc", "press again to cancel")
			} else if m.promptQueue.ServerQueued() {
				cancelBinding.SetHelp("esc", "clear queue")
			}
			binds = append(binds, cancelBinding)
		}

		isSidebar := m.focus == uiFocusSidebar

		// Inspect mode (#412): while viewing a sub-agent, going back is
		// the primary action, so lead with it; with more than one live
		// agent in the entry ring, also advertise ctrl+] as "next agent".
		// The sidebar help stays exactly as it was.
		if m.isInspecting() && !isSidebar {
			binds = append(binds, k.InspectBack)
			if len(m.inspectRing) > 1 {
				next := k.InspectDrill
				next.SetHelp("ctrl+]", "next agent")
				binds = append(binds, next)
			}
		} else if m.focus == uiFocusMain && m.selectedAgentBlock() {
			// Entry hint (#412): the selected transcript item is an agent
			// block ctrl+] can drill into. Type check on the selected item
			// only; agentBlocks() walks the whole transcript and help is
			// rebuilt on every render.
			binds = append(binds, k.InspectDrill)
		}

		commonBinds := []key.Binding{tab}
		if !isSidebar {
			commonBinds = append(commonBinds, k.ShiftTab, commands, k.Models)
		}
		binds = append(binds, commonBinds...)

		if m.canToggleSidebar() {
			binds = append(binds, k.Chat.ToggleSidebar)
		}

		switch m.focus {
		case uiFocusEditor:
			binds = append(
				binds,
				k.Editor.Newline,
			)
		case uiFocusMain:
			binds = append(
				binds,
				k.Chat.UpDown,
				k.Chat.UpDownOneItem,
				k.Chat.PageUp,
				k.Chat.PageDown,
				k.Chat.Copy,
			)
			if m.pillsExpanded && hasIncompleteTodos(m.session.Todos) && m.promptQueue.Shown() > 0 {
				binds = append(binds, k.Chat.PillLeft)
			}
		case uiFocusSidebar:
			esc := k.Editor.Escape
			esc.SetHelp("esc", "back to editor")
			upDown := k.Chat.UpDown
			upDown.SetHelp("↑/↓", "scroll")
			binds = append(
				binds,
				upDown,
				esc,
			)
		}
	default:
		// TODO: other states
		// if m.session == nil {
		// no session selected
		binds = append(
			binds,
			k.Tab,
			commands,
			k.ShiftTab,
			k.Models,
			k.Editor.Newline,
		)
	}

	isSidebar := m.focus == uiFocusSidebar
	footerBinds := []key.Binding{k.Quit}
	if !isSidebar {
		footerBinds = append(footerBinds, k.Help)
	}
	binds = append(
		binds,
		footerBinds...,
	)

	return binds
}

// FullHelp implements [help.KeyMap].
func (m *UI) FullHelp() [][]key.Binding {
	// When an inline editor is active, show its help.
	if m.activeInline != nil {
		if m.focus == uiFocusEditor {
			return [][]key.Binding{m.activeInline.ShortHelp()}
		}
		return [][]key.Binding{
			{m.inlineFocusHelp()},
			{
				m.keyMap.Chat.UpDown,
				m.keyMap.Chat.UpDownOneItem,
				m.keyMap.Chat.PageUp,
				m.keyMap.Chat.PageDown,
			},
			{
				m.keyMap.Chat.HalfPageUp,
				m.keyMap.Chat.HalfPageDown,
				m.keyMap.Chat.Home,
				m.keyMap.Chat.End,
			},
		}
	}

	var binds [][]key.Binding
	k := &m.keyMap
	help := k.Help
	help.SetHelp("ctrl+g", "less")
	hasAttachments := len(m.attachments.List()) > 0
	hasSession := m.hasSession()
	commands := k.Commands
	if m.focus == uiFocusEditor && m.textarea.Value() == "" {
		commands.SetHelp("/ or ctrl+p", "commands")
	}

	switch m.state {
	case uiInitialize:
	case uiChat:
		// Show cancel binding if agent is busy.
		if m.isAgentBusy() && !m.isInspecting() {
			cancelBinding := k.Chat.Cancel
			if m.isCanceling {
				cancelBinding.SetHelp("esc", "press again to cancel")
			} else if m.promptQueue.ServerQueued() {
				cancelBinding.SetHelp("esc", "clear queue")
			}
			binds = append(binds, []key.Binding{cancelBinding})
		}

		mainBinds := []key.Binding{}
		tab := k.Tab

		isSidebar := m.focus == uiFocusSidebar

		mainBinds = append(mainBinds, tab)
		if !isSidebar {
			// The sidebar key handler only routes focus/scroll keys, so
			// don't advertise bindings that are inert while it's focused.
			mainBinds = append(mainBinds, k.ShiftTab, commands, k.Models, k.Sessions, k.ToggleYolo)
			if hasSession {
				mainBinds = append(mainBinds, k.Chat.NewSession, k.Chat.EndFollow)
			}
		}
		if sid := m.focusedLiveDispatchSessionID(); sid != "" {
			// A live dispatch is targeted: advertise the cancel binding
			// (#373). It rides the inspect handler, so unlike the rows
			// above it also works while the sidebar is focused.
			mainBinds = append(mainBinds, k.CancelAgent)
		}
		if m.canToggleSidebar() {
			mainBinds = append(mainBinds, k.Chat.ToggleSidebar)
		}

		binds = append(binds, mainBinds)

		// Inspect group (#412): drill-in and back, only while they
		// apply. Back leads while inspecting, matching ShortHelp.
		if !isSidebar {
			var inspectBinds []key.Binding
			if m.isInspecting() {
				inspectBinds = append(inspectBinds, k.InspectBack)
				if len(m.inspectRing) > 1 {
					next := k.InspectDrill
					next.SetHelp("ctrl+]", "next agent")
					inspectBinds = append(inspectBinds, next)
				}
			} else if m.selectedAgentBlock() {
				inspectBinds = append(inspectBinds, k.InspectDrill)
			}
			if len(inspectBinds) > 0 {
				binds = append(binds, inspectBinds)
			}
		}

		switch m.focus {
		case uiFocusEditor:
			editorBinds := []key.Binding{
				k.Editor.Newline,
				k.Editor.MentionFile,
				k.Editor.OpenEditor,
			}
			// AddImage (ctrl+f) opens the file picker, which now accepts text
			// files on any model, so its hint always shows. Only the clipboard
			// image paste stays gated to image-capable models.
			editorBinds = append(editorBinds, k.Editor.AddImage)
			if m.currentModelSupportsImages() {
				editorBinds = append(editorBinds, k.Editor.PasteImage)
			}
			binds = append(binds, editorBinds)
			if hasAttachments {
				binds = append(
					binds,
					[]key.Binding{
						k.Editor.AttachmentDeleteMode,
						k.Editor.DeleteAllAttachments,
						k.Editor.Escape,
					},
				)
			}
		case uiFocusSidebar:
			binds = append(
				binds,
				[]key.Binding{
					k.Chat.UpDown,
				},
				[]key.Binding{
					k.Chat.Home,
					k.Chat.End,
				},
			)
		case uiFocusMain:
			binds = append(
				binds,
				[]key.Binding{
					k.Chat.UpDown,
					k.Chat.UpDownOneItem,
					k.Chat.PageUp,
					k.Chat.PageDown,
				},
				[]key.Binding{
					k.Chat.HalfPageUp,
					k.Chat.HalfPageDown,
					k.Chat.Home,
					k.Chat.End,
					k.Chat.EndFollow,
					k.Chat.FocusSidebar,
				},
				[]key.Binding{
					k.Chat.Copy,
					k.Chat.ClearHighlight,
				},
			)
			if m.pillsExpanded && hasIncompleteTodos(m.session.Todos) && m.promptQueue.Shown() > 0 {
				binds = append(binds, []key.Binding{k.Chat.PillLeft})
			}
		}
	default:
		if m.session == nil {
			// no session selected
			binds = append(
				binds,
				[]key.Binding{
					k.ShiftTab,
					commands,
					k.Models,
					k.Sessions,
					k.ToggleYolo,
				},
			)
			editorBinds := []key.Binding{
				k.Editor.Newline,
				k.Editor.MentionFile,
				k.Editor.OpenEditor,
			}
			// AddImage (ctrl+f) opens the file picker, which now accepts text
			// files on any model, so its hint always shows. Only the clipboard
			// image paste stays gated to image-capable models.
			editorBinds = append(editorBinds, k.Editor.AddImage)
			if m.currentModelSupportsImages() {
				editorBinds = append(editorBinds, k.Editor.PasteImage)
			}
			binds = append(binds, editorBinds)
			if hasAttachments {
				binds = append(
					binds,
					[]key.Binding{
						k.Editor.AttachmentDeleteMode,
						k.Editor.DeleteAllAttachments,
						k.Editor.Escape,
					},
				)
			}
		}
	}

	isSidebar := m.focus == uiFocusSidebar
	footerBinds := []key.Binding{k.Quit}
	if !isSidebar {
		footerBinds = append([]key.Binding{help}, footerBinds...)
	}
	binds = append(
		binds,
		footerBinds,
	)

	return binds
}

// inlineFocusHelp returns the Tab binding used to restore a blurred inline
// editor. Collapsible editors provide context-specific wording.
func (m *UI) inlineFocusHelp() key.Binding {
	tab := m.keyMap.Tab
	description := "focus editor"
	if collapsed, ok := m.activeInline.(dialog.CollapsibleInlineEditor); ok {
		description = collapsed.CollapsedHelp()
	}
	tab.SetHelp("tab", description)
	return tab
}

// attachmentsLimitReached reports whether the current model's attachment
// limit is already exhausted by the pending attachments.
func (m *UI) attachmentsLimitReached() bool {
	max := m.currentModelMaxAttachments()
	return max > 0 && len(m.attachments.List()) >= max
}

// currentModelName returns the display name of the coder agent's current
// model for user-facing messages, falling back to "current model" when the
// selection cannot be resolved.
func (m *UI) currentModelName() string {
	cfg := m.com.Config()
	if cfg == nil {
		return "current model"
	}
	agentCfg, ok := cfg.Agents[config.AgentCoder]
	if !ok {
		return "current model"
	}
	selected, ok := cfg.Models[agentCfg.Model]
	if !ok || selected.Model == "" {
		return "current model"
	}
	return selected.Model
}

// toggleCompactMode toggles compact mode between uiChat and uiChatCompact states.
func (m *UI) toggleCompactMode() tea.Cmd {
	m.forceCompactMode = !m.forceCompactMode

	err := m.com.Workspace.SetCompactMode(config.ScopeGlobal, m.forceCompactMode)
	if err != nil {
		return util.ReportError(err)
	}

	var cmds []tea.Cmd
	if m.forceCompactMode && m.focus == uiFocusSidebar {
		// The sidebar is going away, so focus the editor again to keep key
		// events routed somewhere useful.
		if m.activeInline != nil {
			m.focusActiveInline(uiFocusEditor)
		} else {
			m.focus = uiFocusEditor
			cmds = append(cmds, m.textarea.Focus())
		}
	}

	m.updateLayoutAndSize()

	return tea.Batch(cmds...)
}

// canToggleSidebar reports whether the sidebar can be shown right now, i.e.
// a chat session is active and the terminal is large enough for the full
// layout.
func (m *UI) canToggleSidebar() bool {
	return m.state == uiChat && m.hasSession() &&
		m.width >= compactModeWidthBreakpoint &&
		m.height >= compactModeHeightBreakpoint
}

// updateLayoutAndSize updates the layout and sizes of UI components.
func (m *UI) updateLayoutAndSize() {
	// Determine if we should be in compact mode
	if m.state == uiChat {
		if m.forceCompactMode {
			m.isCompact = true
		} else if m.width < compactModeWidthBreakpoint || m.height < compactModeHeightBreakpoint {
			m.isCompact = true
		} else {
			m.isCompact = false
		}
		// The sidebar isn't drawn in compact mode; if it kept focus, its key
		// handler would keep swallowing input and help would keep showing
		// sidebar bindings. Return focus to the editor, mirroring the
		// sidebar's esc handler.
		if m.isCompact && m.focus == uiFocusSidebar {
			m.focus = uiFocusEditor
			m.textarea.Focus()
		}
	}

	// First pass sizes components from their current heights.
	previousInlineHeight := -1
	if m.activeInline != nil {
		previousInlineHeight = m.activeInline.Height(m.editorContentWidth())
	}
	m.layout = m.generateLayout(m.width, m.height)
	prevHeight := m.textarea.Height()
	m.updateSize()

	// SetWidth can change textarea or inline-editor height due to soft-wrap
	// recalculation. If that happens, reconcile once with the new height.
	inlineHeightChanged := m.activeInline != nil &&
		m.activeInline.Height(m.editorContentWidth()) != previousInlineHeight
	if m.textarea.Height() != prevHeight || inlineHeightChanged {
		m.layout = m.generateLayout(m.width, m.height)
		m.updateSize()
	}
}

// handleTextareaHeightChange checks whether the textarea height changed and,
// if so, recalculates the layout. When the chat is in follow mode it keeps
// the view scrolled to the bottom. The returned command, if non-nil, must be
// batched by the caller.
func (m *UI) handleTextareaHeightChange(prevHeight int) tea.Cmd {
	if m.textarea.Height() == prevHeight {
		return nil
	}
	m.updateLayoutAndSize()
	if m.state == uiChat && m.chat.Follow() {
		m.chat.ScrollToBottom()
	}
	return nil
}

// updateTextarea updates the textarea for msg and then reconciles layout if
// the textarea height changed as a result.
func (m *UI) updateTextarea(msg tea.Msg) tea.Cmd {
	return m.updateTextareaWithPrevHeight(msg, m.textarea.Height())
}

// updateTextareaWithPrevHeight is for cases when the height of the layout may
// have changed.
//
// Particularly, it's for cases where the textarea changes before
// textarea.Update is called (for example, SetValue, Reset, and InsertRune). We
// pass the height from before those changes took place so we can compare
// "before" vs "after" sizing and recalculate the layout if the textarea grew
// or shrank.
func (m *UI) updateTextareaWithPrevHeight(msg tea.Msg, prevHeight int) tea.Cmd {
	ta, cmd := m.textarea.Update(msg)
	m.textarea = ta
	return tea.Batch(cmd, m.handleTextareaHeightChange(prevHeight))
}

// updateSize updates the sizes of UI components based on the current layout.
func (m *UI) updateSize() {
	m.invalidateFrames()

	// Set status width
	m.status.SetWidth(m.layout.status.Dx())

	m.chat.SetSize(m.layout.main.Dx(), m.layout.main.Dy())
	m.textarea.MaxHeight = TextareaMaxHeight
	m.textarea.SetWidth(m.layout.editor.Dx())
	if resizable, ok := m.activeInline.(dialog.ResizableInlineEditor); ok {
		resizable.SetWidth(m.layout.editor.Dx())
	}
	m.renderPills()

	// Handle different app states
	switch m.state {
	case uiChat:
		if !m.isCompact {
			m.cacheSidebarLogo(m.layout.sidebar.Dx())
		}
	}
}

// generateLayout calculates the layout rectangles for all UI components based
// on the current UI state and terminal dimensions.
func (m *UI) generateLayout(w, h int) uiLayout {
	// The screen area we're working with
	area := image.Rect(0, 0, w, h)

	// The help height
	helpHeight := 1
	// The editor height: textarea height + margin for attachments and bottom spacing.
	// When an inline editor is active, use its height instead.
	editorHeight := m.textarea.Height() + editorHeightMargin
	if m.activeInline != nil {
		// The editor content width depends only on terminal width
		// and layout (not on editor height), so passing the current
		// frame's width to Height() keeps layout in sync with the
		// width Draw will use, preventing flicker during fast resize.
		editorWidth := m.editorContentWidth()
		if collapsed, ok := m.collapsedInlineEditor(); ok {
			editorHeight = collapsed.CollapsedHeight() + 1
		} else {
			editorHeight = m.activeInline.Height(editorWidth)
		}
	}
	// The sidebar width, budgeted right-to-left: the rightmost column is the
	// scrollbar gutter (flush to the terminal edge), then a 1-column right pad
	// keeps the scrollbar off the content, then sidebarContentWidth
	// (sidebarWidth-2), and 1 column of left padding separates the sidebar from
	// the main pane.
	sidebarWidth := 32
	// The header height
	const landingHeaderHeight = 4

	var helpKeyMap help.KeyMap = m
	if m.status != nil && m.status.ShowingAll() {
		for _, row := range helpKeyMap.FullHelp() {
			helpHeight = max(helpHeight, len(row))
		}
	}

	// Add app margins
	var appRect, helpRect image.Rectangle
	layout.Vertical(
		layout.Len(area.Dy()-helpHeight),
		layout.Fill(1),
	).Split(area).Assign(&appRect, &helpRect)
	appRect.Min.Y += 1
	appRect.Max.Y -= 1
	helpRect.Min.Y -= 1
	appRect.Min.X += 1
	appRect.Max.X -= 1

	if slices.Contains([]uiState{uiOnboarding, uiInitialize, uiLanding}, m.state) {
		// extra padding on left and right for these states
		appRect.Min.X += 1
		appRect.Max.X -= 1
	}

	uiLayout := uiLayout{
		area:   area,
		status: helpRect,
	}

	// Handle different app states
	switch m.state {
	case uiOnboarding, uiInitialize:
		// Layout
		//
		// header
		// ------
		// main
		// ------
		// help

		var headerRect, mainRect image.Rectangle
		layout.Vertical(
			layout.Len(landingHeaderHeight),
			layout.Fill(1),
		).Split(appRect).Assign(&headerRect, &mainRect)
		uiLayout.header = headerRect
		uiLayout.main = mainRect

	case uiLanding:
		// Layout
		//
		// header
		// ------
		// main
		// ------
		// editor
		// ------
		// help
		// The blank row above the header is the first thing a short
		// terminal gives up, before any landing content, and only when
		// the full landing layout does not fit without it.
		mainRows := appRect.Dy() - landingHeaderHeight - editorHeight
		modelRows := lipgloss.Height(m.modelInfo(appRect.Dx()))
		if appRect.Min.Y > area.Min.Y && mainRows < landingFullHeight(modelRows) {
			appRect.Min.Y--
		}
		var headerRect, mainRect image.Rectangle
		layout.Vertical(
			layout.Len(landingHeaderHeight),
			layout.Fill(1),
		).Split(appRect).Assign(&headerRect, &mainRect)
		var editorRect image.Rectangle
		editorHeight := m.fitInlineEditorHeight(editorHeight, mainRect.Dy(), 0)
		layout.Vertical(
			layout.Len(mainRect.Dy()-editorHeight),
			layout.Fill(1),
		).Split(mainRect).Assign(&mainRect, &editorRect)
		// Remove extra padding from editor (but keep it for header and main)
		editorRect.Min.X -= 1
		editorRect.Max.X += 1
		uiLayout.header = headerRect
		uiLayout.main = mainRect
		uiLayout.editor = editorRect

	case uiChat:
		if m.isCompact {
			// Layout
			//
			// compact-header
			// ------
			// main
			// ------
			// editor
			// ------
			// help
			const compactHeaderHeight = 1
			var headerRect, mainRect image.Rectangle
			layout.Vertical(
				layout.Len(compactHeaderHeight),
				layout.Fill(1),
			).Split(appRect).Assign(&headerRect, &mainRect)
			detailsHeight := min(sessionDetailsMaxHeight, area.Dy()-1) // One row for the header
			var sessionDetailsArea image.Rectangle
			layout.Vertical(
				layout.Len(detailsHeight),
				layout.Fill(1),
			).Split(appRect).Assign(&sessionDetailsArea, new(image.Rectangle))
			uiLayout.sessionDetails = sessionDetailsArea
			uiLayout.sessionDetails.Min.Y += compactHeaderHeight // adjust for header
			// Add one line gap between header and main content
			mainRect.Min.Y += 1
			var editorRect image.Rectangle
			editorHeight := m.fitInlineEditorHeight(editorHeight, mainRect.Dy(), inlineChatReserve)
			layout.Vertical(
				layout.Len(mainRect.Dy()-editorHeight),
				layout.Fill(1),
			).Split(mainRect).Assign(&mainRect, &editorRect)
			mainRect.Max.X -= 1 // Add padding right
			uiLayout.header = headerRect
			pillsHeight := m.pillsAreaHeight()
			if pillsHeight > 0 {
				pillsHeight = min(pillsHeight, mainRect.Dy())
				var chatRect, pillsRect image.Rectangle
				layout.Vertical(
					layout.Len(mainRect.Dy()-pillsHeight),
					layout.Fill(1),
				).Split(mainRect).Assign(&chatRect, &pillsRect)
				uiLayout.main = chatRect
				uiLayout.pills = pillsRect
			} else {
				uiLayout.main = mainRect
			}
			// Add bottom margin to main, without inverting a main pane
			// the editor already squeezed to nothing.
			uiLayout.main.Max.Y = max(uiLayout.main.Min.Y, uiLayout.main.Max.Y-1)
			uiLayout.editor = editorRect
		} else {
			// Layout
			//
			// ------|---
			// main  |
			// ------| side
			// editor|
			// ------|
			// help  |

			var mainRect, sideRect image.Rectangle
			layout.Horizontal(
				layout.Len(appRect.Dx()-sidebarWidth),
				layout.Fill(1),
			).Split(appRect).Assign(&mainRect, &sideRect)
			sideRect.Max.Y = helpRect.Max.Y - 1
			uiLayout.status.Max.X = mainRect.Max.X
			// Add padding left
			sideRect.Min.X += 1
			// The sidebar extends to the terminal's rightmost column so its
			// reserved scrollbar gutter is flush to the edge and content is
			// never clipped. The app-level right margin (appRect.Max.X -= 1)
			// applies to the main pane; the sidebar claims that column back.
			sideRect.Max.X = area.Max.X
			var editorRect image.Rectangle
			editorHeight := m.fitInlineEditorHeight(editorHeight, mainRect.Dy(), inlineChatReserve)
			layout.Vertical(
				layout.Len(mainRect.Dy()-editorHeight),
				layout.Fill(1),
			).Split(mainRect).Assign(&mainRect, &editorRect)
			mainRect.Max.X -= 1 // Add padding right
			uiLayout.sidebar = sideRect
			pillsHeight := m.pillsAreaHeight()
			if pillsHeight > 0 {
				pillsHeight = min(pillsHeight, mainRect.Dy())
				var chatRect, pillsRect image.Rectangle
				layout.Vertical(
					layout.Len(mainRect.Dy()-pillsHeight),
					layout.Fill(1),
				).Split(mainRect).Assign(&chatRect, &pillsRect)
				uiLayout.main = chatRect
				uiLayout.pills = pillsRect
			} else {
				uiLayout.main = mainRect
			}
			// Add bottom margin to main, without inverting a main pane
			// the editor already squeezed to nothing.
			uiLayout.main.Max.Y = max(uiLayout.main.Min.Y, uiLayout.main.Max.Y-1)
			uiLayout.editor = editorRect
		}
	}

	return uiLayout
}

const (
	// inlineChatReserve is the height kept for the chat above an inline
	// editor: two rows of messages plus the chat's bottom margin.
	inlineChatReserve = 3
	// inlineEditorMinHeight is the height an inline editor keeps before
	// it gives up rows to the chat reserve, so a question stays usable
	// on a very short terminal.
	inlineEditorMinHeight = 3
)

// fitInlineEditorHeight caps the height of an active inline editor so it
// never claims more than the space it shares with the pane above it. An
// editor that fits keeps its full height. One that does not has to scroll
// anyway, so the pane keeps reserve rows while the editor still has
// inlineEditorMinHeight; below that the editor wins, but never more than
// avail. The textarea is sized by its own limits and passes through
// unchanged.
func (m *UI) fitInlineEditorHeight(editorHeight, avail, reserve int) int {
	if m.activeInline == nil {
		return editorHeight
	}
	avail = max(0, avail)
	if editorHeight <= avail {
		return max(0, editorHeight)
	}
	limit := max(avail-reserve, min(avail, inlineEditorMinHeight))
	return max(0, min(editorHeight, limit))
}

// uiLayout defines the positioning of UI elements.
type uiLayout struct {
	// area is the overall available area.
	area uv.Rectangle

	// header is the header shown in special cases
	// e.x when the sidebar is collapsed
	// or when in the landing page
	// or in init/config
	header uv.Rectangle

	// main is the area for the main pane. (e.x chat, configure, landing)
	main uv.Rectangle

	// pills is the area for the pills panel.
	pills uv.Rectangle

	// editor is the area for the editor pane.
	editor uv.Rectangle

	// sidebar is the area for the sidebar.
	sidebar uv.Rectangle

	// status is the area for the status view.
	status uv.Rectangle

	// session details is the area for the session details overlay in compact mode.
	sessionDetails uv.Rectangle
}

func (m *UI) openEditor(value string) tea.Cmd {
	tmpfile, err := os.CreateTemp("", "msg_*.md")
	if err != nil {
		return util.ReportError(err)
	}
	tmpPath := tmpfile.Name()
	defer tmpfile.Close() //nolint:errcheck
	if _, err := tmpfile.WriteString(value); err != nil {
		return util.ReportError(err)
	}
	cmd, err := editor.Command(
		"crush",
		tmpPath,
		editor.AtPosition(
			m.textarea.Line()+1,
			m.textarea.Column()+1,
		),
	)
	if err != nil {
		return util.ReportError(err)
	}
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		defer func() {
			_ = os.Remove(tmpPath)
		}()

		if err != nil {
			return util.ReportError(err)
		}
		return editorFileMsg(tmpPath)
	})
}

// editorFileMsg reads the file the external editor was supposed to write and
// turns it into the message that replaces the composer text. An emptied buffer
// yields an empty Text, which clears the composer just like deleting every
// character in-app does.
func editorFileMsg(path string) tea.Msg {
	content, err := os.ReadFile(path)
	if err != nil {
		return util.ReportError(err)
	}
	return openEditorMsg{
		Text: strings.TrimSpace(string(content)),
	}
}

// setPermissionMode writes mode to the workspace and through the
// permission-mode cache (no re-probe needed), then refreshes the editor
// prompt. Every permission-mode write goes through here, so the cache is
// never left trailing the workspace.
func (m *UI) setPermissionMode(mode permission.PermissionMode) {
	m.com.Workspace.PermissionSetMode(mode)
	m.permModeCache.set(mode)
	// Supersede any in-flight busy/permission probe: its result carries the
	// old generation and would otherwise overwrite the value we just wrote.
	// Bump the generation (rather than invalidateBusyCaches, which would
	// clear the fresh value) so applyBusyState's guard discards and
	// re-dispatches the stale probe.
	m.busyFetchGen++
	m.setEditorPrompt(mode)
}

// setYolo turns YOLO on or off. Turning it off goes all the way back to
// normal, so a sysadmin session that declines YOLO really does get its
// prompts back rather than landing one rung down.
func (m *UI) setYolo(on bool) {
	mode := permission.PermissionModeNormal
	if on {
		mode = permission.PermissionModeYolo
	}
	m.setPermissionMode(mode)
}

// toggleMode flips the permission mode between target and Normal. It reports
// whether target is now the active mode.
func (m *UI) toggleMode(target permission.PermissionMode) (enabled bool) {
	mode := permission.PermissionModeNormal
	if m.com.Workspace.PermissionMode() != target {
		mode = target
		enabled = true
	}
	m.setPermissionMode(mode)
	return enabled
}

// permissionModeName is the human-readable name for a permission mode.
func permissionModeName(mode permission.PermissionMode) string {
	switch mode {
	case permission.PermissionModeYolo:
		return "yolo"
	case permission.PermissionModeSysadmin:
		return "sysadmin"
	default:
		return "normal"
	}
}

// toggleModeAndReport flips the permission mode and announces where it
// landed. Reaching a mode from the command palette shows the same badge
// banner as reaching it from the Shift+Tab cycle, so one mode does not
// announce itself two different ways depending on the road in. Dropping
// back to normal is ordinary news and reads as such: it names the mode
// rather than saying "disabled", which is a lie when the toggle landed
// somewhere rather than switching something off.
func (m *UI) toggleModeAndReport(target permission.PermissionMode) tea.Cmd {
	if !m.toggleMode(target) {
		return util.ReportInfo("Permission mode: " + permissionModeName(permission.PermissionModeNormal))
	}
	switch target {
	case permission.PermissionModeSysadmin:
		return util.CmdHandler(util.InfoMsg{Type: util.InfoTypeSysadmin, Msg: sysadminModeBannerMsg})
	case permission.PermissionModeYolo:
		return util.CmdHandler(util.InfoMsg{Type: util.InfoTypeYolo, Msg: yoloModeBannerMsg})
	default:
		return util.ReportInfo("Permission mode: " + permissionModeName(target))
	}
}

// setEditorPrompt configures the textarea prompt function based on the current
// permission mode, or whether plan or bang mode is enabled.
func (m *UI) setEditorPrompt(mode permission.PermissionMode) {
	if m.bangMode {
		m.textarea.SetPromptFunc(4, m.bangPromptFunc)
		return
	}
	if m.mode == uiInputModePlan {
		m.textarea.SetPromptFunc(4, m.planPromptFunc)
		return
	}
	switch mode {
	case permission.PermissionModeSysadmin:
		m.textarea.SetPromptFunc(4, m.sysadminPromptFunc)
	case permission.PermissionModeYolo:
		m.textarea.SetPromptFunc(4, m.yoloPromptFunc)
	default:
		m.textarea.SetPromptFunc(4, m.normalPromptFunc)
	}
}

// normalPromptFunc returns the normal editor prompt style ("> " on the
// first line, "::: " on subsequent lines).
func (m *UI) normalPromptFunc(info textarea.PromptInfo) string {
	t := m.com.Styles
	if info.LineNumber == 0 {
		if info.Focused {
			return t.Editor.PromptNormalIconFocused.Render()
		}
		return "::: "
	}
	if info.Focused {
		return t.Editor.PromptNormalFocused.Render()
	}
	return t.Editor.PromptNormalBlurred.Render()
}

// planPromptFunc marks planning with a badge beside the editor.
func (m *UI) planPromptFunc(info textarea.PromptInfo) string {
	t := m.com.Styles
	if info.LineNumber == 0 {
		if info.Focused {
			return t.Editor.PromptPlanIconFocused.Render()
		}
		return t.Editor.PromptPlanIconBlurred.Render()
	}
	if info.Focused {
		return t.Editor.PromptPlanDotsFocused.Render()
	}
	return t.Editor.PromptPlanDotsBlurred.Render()
}

// yoloPromptFunc returns the yolo mode editor prompt style with warning icon
// and colored dots.
func (m *UI) yoloPromptFunc(info textarea.PromptInfo) string {
	t := m.com.Styles
	if info.LineNumber == 0 {
		if info.Focused {
			return t.Editor.PromptYoloIconFocused.Render()
		} else {
			return t.Editor.PromptYoloIconBlurred.Render()
		}
	}
	if info.Focused {
		return t.Editor.PromptYoloDotsFocused.Render()
	}
	return t.Editor.PromptYoloDotsBlurred.Render()
}

// bangPromptFunc returns the bang mode editor prompt style with Turtle-colored
// icon and dots.
func (m *UI) bangPromptFunc(info textarea.PromptInfo) string {
	t := m.com.Styles
	if info.LineNumber == 0 {
		if info.Focused {
			return t.Editor.PromptBangIconFocused.Render()
		}
		return t.Editor.PromptBangIconBlurred.Render()
	}
	if info.Focused {
		return t.Editor.PromptBangDotsFocused.Render()
	}
	return t.Editor.PromptBangDotsBlurred.Render()
}

// toggleInputMode advances the Shift+Tab cycle (code -> plan -> YOLO -> code),
// reading the position off the current state. Sysadmin is palette-only.
func (m *UI) toggleInputMode() tea.Cmd {
	if m.isAgentBusy() || m.modeSwitching {
		return util.ReportWarn("Agent is busy, please wait before switching input mode...")
	}
	if m.mode == uiInputModePlan {
		// Second step: plan -> YOLO coding. A permissive mode carried into
		// plan keeps its rung rather than being knocked down to plain YOLO.
		if !m.yoloActive() {
			m.setYolo(true)
		}
		return m.setInputMode(uiInputModeCode)
	}
	if m.yoloActive() {
		// Third step: YOLO, or a palette-chosen sysadmin, back to code.
		m.setYolo(false)
		return util.CmdHandler(util.InfoMsg{Type: util.InfoTypeCode, Msg: codeModeBannerMsg})
	}
	return m.setInputMode(uiInputModePlan)
}

// switchPlanToYolo handles activating YOLO while in plan mode: YOLO is a
// coding concern, so instead of a "plan + yolo" state the UI switches
// straight to the coder with YOLO enabled. Activation is idempotent — YOLO
// carried into plan mode stays on, and the user ends up in full YOLO mode
// either way.
func (m *UI) switchPlanToYolo() tea.Cmd {
	if m.isAgentBusy() || m.modeSwitching {
		return util.ReportWarn("Agent is busy, please wait before switching input mode...")
	}
	// Idempotent by design: a sysadmin session carried into plan mode keeps
	// its mode rather than being knocked down to plain YOLO.
	if !m.yoloActive() {
		m.setYolo(true)
	}
	return m.setInputMode(uiInputModeCode)
}

// Mode banner copy shown in the status bar after switching modes.
const (
	planModeBannerMsg     = "Plan with Crush before generating any code."
	yoloModeBannerMsg     = "System level commands stay blocked. The rest run unprompted."
	sysadminModeBannerMsg = "All commands are unblocked. Use wisely."
	codeModeBannerMsg     = "Back to coding. Tools that need permission ask first."
)

func (m *UI) setInputMode(target uiInputMode) tea.Cmd {
	agentID := config.AgentPlan
	if target == uiInputModeCode {
		agentID = config.AgentCoder
	}

	// The permission mode is orthogonal to the input mode, so report it
	// alongside the mode instead of treating a YOLO-enabled coder as plain
	// "code".
	perm := permission.PermissionModeNormal
	if target == uiInputModeCode {
		perm = m.permModeCached()
	}

	// The agent switch is an HTTP round-trip in client/server mode, so it
	// runs off the update loop together with the model update. The mode and
	// editor prompt only change once the switch succeeds (applyModeSwitch),
	// so a failed switch never leaves the editor claiming a mode the
	// server's active agent does not match.
	m.modeSwitching = true
	return func() tea.Msg {
		err := m.com.Workspace.AgentSetMain(agentID)
		if err == nil {
			err = m.com.Workspace.UpdateAgentModel(context.Background())
		}
		return modeSwitchedMsg{
			mode: target,
			perm: perm,
			err:  err,
		}
	}
}

// applyModeSwitch finalizes an input-mode switch once the backend has
// settled. On error the previous mode is kept so the editor never claims a
// mode the server's active agent does not match.
func (m *UI) applyModeSwitch(msg modeSwitchedMsg) []tea.Cmd {
	if msg.err != nil {
		return []tea.Cmd{util.ReportError(msg.err)}
	}
	m.mode = msg.mode
	m.modeAdopted = false
	// Supersede any in-flight busy probe: it may have read the agent from
	// before this switch, and followMainAgent would then switch back.
	m.busyFetchGen++
	m.setEditorPrompt(m.permModeCached())
	var cmds []tea.Cmd
	if msg.continueSessionID != "" && m.session != nil && m.session.ID == msg.continueSessionID {
		cmds = append(cmds, m.sendMessageInternal("Implement the plan.", true))
	}
	switch {
	case msg.mode == uiInputModePlan:
		cmds = append(cmds, util.CmdHandler(util.InfoMsg{Type: util.InfoTypePlan, Msg: planModeBannerMsg}))
	case msg.perm == permission.PermissionModeSysadmin:
		cmds = append(cmds, util.CmdHandler(util.InfoMsg{Type: util.InfoTypeSysadmin, Msg: sysadminModeBannerMsg}))
	case msg.perm == permission.PermissionModeYolo:
		cmds = append(cmds, util.CmdHandler(util.InfoMsg{Type: util.InfoTypeYolo, Msg: yoloModeBannerMsg}))
	default:
		cmds = append(cmds, util.CmdHandler(util.InfoMsg{Type: util.InfoTypeCode, Msg: codeModeBannerMsg}))
	}
	return cmds
}

// modeSwitchedMsg reports that the async agent switch started by
// setInputMode has finished (successfully or not).
type modeSwitchedMsg struct {
	continueSessionID string
	mode              uiInputMode
	perm              permission.PermissionMode
	err               error
}

// followMainAgent adopts the input mode of the workspace's main agent and
// reports whether the mode changed. Every client of a server workspace
// shares that agent, so this is how a switch another client made shows
// here. It never switches the agent itself, and it leaves the mode alone
// while this client's own switch is in flight or when the agent is unknown,
// as with a server too old to report it.
func (m *UI) followMainAgent(agent string) bool {
	if m.modeSwitching {
		return false
	}
	mode := m.mode
	switch agent {
	case config.AgentCoder:
		mode = uiInputModeCode
	case config.AgentPlan:
		mode = uiInputModePlan
	}
	if mode == m.mode {
		return false
	}
	m.mode = mode
	m.modeAdopted = true
	return true
}

// sysadminPromptFunc returns the sysadmin mode editor prompt style with red
// warning icon and red dots.
func (m *UI) sysadminPromptFunc(info textarea.PromptInfo) string {
	t := m.com.Styles
	if info.LineNumber == 0 {
		if info.Focused {
			return t.Editor.PromptSysadminIconFocused.Render()
		} else {
			return t.Editor.PromptSysadminIconBlurred.Render()
		}
	}
	if info.Focused {
		return t.Editor.PromptSysadminDotsFocused.Render()
	}
	return t.Editor.PromptSysadminDotsBlurred.Render()
}

// closeCompletions closes the completions popup and resets state.
func (m *UI) closeCompletions() {
	m.completionsOpen = false
	m.completionsTrigger = completions.TriggerNone
	m.completionsQuery = ""
	m.completionsStartIndex = 0
	m.completions.Close()
}

// skillCompletionValues returns the skills offered by the '/' popup.
//
// The catalog is the right source: it is the effective, post-dedup,
// post-disable set, it includes the builtin skills the raw discovery states
// omit, and it carries each skill's frontmatter description. The discovery
// states are only a fallback for the window between startup and the first
// catalog load, where a name-only list still beats an empty popup.
func (m *UI) skillCompletionValues() []completions.SkillCompletionValue {
	var values []completions.SkillCompletionValue
	if len(m.skillCatalog) > 0 {
		for _, entry := range m.skillCatalog {
			if entry.Name == "" {
				continue
			}
			values = append(values, completions.SkillCompletionValue{
				Name:        entry.Name,
				Description: entry.Description,
				Path:        entry.ID,
			})
		}
	} else {
		seen := make(map[string]struct{}, len(m.skillStates))
		for _, s := range m.skillStates {
			if s == nil || s.Name == "" || s.State != skills.StateNormal {
				continue
			}
			if _, dup := seen[s.Name]; dup {
				continue
			}
			seen[s.Name] = struct{}{}
			values = append(values, completions.SkillCompletionValue{
				Name: s.Name,
				Path: s.Path,
			})
		}
	}
	slices.SortFunc(values, func(a, b completions.SkillCompletionValue) int {
		return strings.Compare(a.Name, b.Name)
	})
	return values
}

// openSkillCompletions opens the completions popup in skill mode at the
// given trigger index. Skills are already in memory, so no async load is
// needed.
// wordCanBeSkillToken reports whether word — the token beginning at the '/'
// that opened the skill popup — can still be a skill reference.
//
// '/' opens both a skill token and every absolute path, and at the moment it
// is typed the two are indistinguishable. They diverge on the next
// separator: a skill name is a single segment (plugin skills qualify with a
// colon, as in "sdd:plan"), so a second '/' means the user is typing a path
// like /tmp/out.log and the popup must stop claiming their keystrokes.
func wordCanBeSkillToken(word string) bool {
	return !strings.Contains(strings.TrimPrefix(word, "/"), "/")
}

func (m *UI) openSkillCompletions(startIndex int) {
	values := m.skillCompletionValues()
	prompts := m.promptCompletionValues()
	if len(values) == 0 && len(prompts) == 0 {
		// An open-but-empty popup still consumes enter and the arrow keys,
		// so a user with nothing configured could not submit a prompt
		// containing a '/'. Unlike '@' there is nothing to wait on here —
		// nothing to offer means no popup.
		return
	}

	m.completionsOpen = true
	m.completionsTrigger = completions.TriggerSkill
	m.completionsQuery = ""
	m.completionsStartIndex = startIndex
	m.completionsPositionStart = m.completionsPosition()
	m.completions.SetSkillItems(values, prompts)
}

// promptCompletionValues turns the loaded MCP prompts into popup items.
//
// Names are server-qualified ("gitea:review"), which is both how
// commands.LoadMCPPrompts already keys them and the only form that can be
// unambiguous: prompt names are unique per server, so two servers may each
// expose "review". Skills are not qualified — Crush skill names come
// straight from SKILL.md frontmatter and there is no namespace to qualify
// them with.
func (m *UI) promptCompletionValues() []completions.PromptCompletionValue {
	values := make([]completions.PromptCompletionValue, 0, len(m.mcpPrompts))
	for _, p := range m.mcpPrompts {
		if p.ClientID == "" || p.PromptID == "" {
			continue
		}
		args := make([]completions.PromptArgument, 0, len(p.Arguments))
		for _, a := range p.Arguments {
			args = append(args, completions.PromptArgument{
				ID:          a.ID,
				Title:       a.Title,
				Description: a.Description,
				Required:    a.Required,
			})
		}
		values = append(values, completions.PromptCompletionValue{
			Name:        p.ClientID + ":" + p.PromptID,
			Description: cmp.Or(p.Description, p.Title),
			MCPName:     p.ClientID,
			PromptID:    p.PromptID,
			Arguments:   args,
		})
	}
	slices.SortFunc(values, func(a, b completions.PromptCompletionValue) int {
		return strings.Compare(a.Name, b.Name)
	})
	return values
}

// insertCompletionText replaces the @query in the textarea with the given text.
// Returns false if the replacement cannot be performed.
func (m *UI) insertCompletionText(text string) bool {
	value := m.textarea.Value()
	if m.completionsStartIndex > len(value) {
		return false
	}

	word := m.textareaWord()
	endIdx := min(m.completionsStartIndex+len(word), len(value))
	newValue := value[:m.completionsStartIndex] + text + value[endIdx:]
	m.textarea.SetValue(newValue)
	m.textarea.MoveToEnd()
	m.textarea.InsertRune(' ')

	// Record the inserted range so backspace can delete it atomically.
	// The trailing space is part of the run: deleting the completion
	// should not leave a stray separator behind.
	m.lastCompletionText = text + " "
	m.lastCompletionStart = m.completionsStartIndex
	m.lastCompletionEnd = m.completionsStartIndex + len(m.lastCompletionText)
	// The attached path belongs to the run recorded above, so it is reset
	// here with the rest of the range and re-set by the callers that
	// actually attach something. Without this it survives into the next
	// completion: inserting @file.go and then /skill left the file's path
	// attached to the skill's range, so backspacing the skill removed the
	// unrelated file's chip.
	m.lastCompletionFilePath = ""
	return true
}

// dropCompletionAttachment removes the attachment that the just-deleted
// completion put on the prompt, given the prompt text that survives the
// deletion.
//
// Two guards make this safe, both of which the naive "remove by path" version
// got wrong:
//
// Repeat mentions share one attachment. insertFileCompletion's fileCmd
// dedupes on sessionFileReads, so mentioning the same file twice creates a
// single attachment owned, in effect, by the first mention. Removing on the
// second backspace deleted that shared attachment while its first mention was
// still sitting in the prompt — the chip vanished and the file was silently
// never sent. So the attachment only goes when nothing left in the prompt
// still mentions it.
//
// Removing it must also roll back the dedupe entry, or the file becomes
// un-attachable: re-mentioning it hits sessionFileReads, returns nil, and the
// user gets a mention with no attachment and no indication anything is wrong.
func (m *UI) dropCompletionAttachment(remaining string) {
	path := m.lastCompletionFilePath
	if path == "" {
		return
	}
	if promptMentions(remaining, path) {
		return
	}
	m.attachments.RemoveByFilePath(path)
	if absPath, err := filepath.Abs(path); err == nil {
		m.sessionFileReads = slices.DeleteFunc(m.sessionFileReads, func(p string) bool {
			return p == absPath
		})
	}
}

// promptMentions reports whether value still carries an "@target" token.
// Matching goes through the same tokenizer that highlights mentions, so what
// counts as a live mention here is exactly what the user sees highlighted.
func promptMentions(value, target string) bool {
	// ScanPromptTokens works a line at a time and reports rune offsets, so
	// slice the rune view of each line rather than the byte string.
	for _, line := range strings.Split(value, "\n") {
		runes := []rune(line)
		for _, tok := range common.ScanPromptTokens(runes) {
			if tok.Kind != common.PromptTokenFile {
				continue
			}
			if string(runes[tok.Start+1:tok.End]) == target {
				return true
			}
		}
	}
	return false
}

// trackMentionAttachment records which attachment a token in the prompt owns,
// so deleting that token can take the attachment with it. A token that
// already has an entry (the same prompt inserted twice, the same file
// mentioned twice) appends rather than overwrites, so each occurrence can be
// removed independently.
func (m *UI) trackMentionAttachment(key, token string) {
	if m.mentionAttachments == nil {
		m.mentionAttachments = map[string][]string{}
	}
	m.mentionAttachments[token] = append(m.mentionAttachments[token], key)
}

// dropMentionAttachment removes the attachment owned by a token that has just
// been deleted from the prompt.
//
// This is driven by the deletion itself rather than by reconciling the whole
// prompt after every keystroke. Reconciling looks more thorough and is much
// worse: an attachment's identity would have to be recoverable from the
// prompt text, and it often is not. A path or resource title containing a
// space does not tokenize back to what was inserted, and the tokenizer's
// known-name set is re-primed asynchronously when MCP servers reload — each
// of which made a live attachment disappear mid-composition while its
// mention sat on screen.
// Acting only where the token is known to have gone can miss a removal, which
// is a visible chip the user can delete; the alternative silently drops data
// the user believes they attached.
func (m *UI) dropMentionAttachment(token string) {
	if token == "" {
		return
	}
	keys, ok := m.mentionAttachments[token]
	if !ok || len(keys) == 0 {
		return
	}
	// A repeat mention shares one attachment (fileCmd dedupes), so it only
	// goes when nothing left in the prompt still names it.
	if slices.Contains(m.promptTokenTexts(), token) {
		return
	}
	// The token is gone. Drop one tracking entry and remove its attachment;
	// if more entries remain (a duplicate token was deleted earlier and the
	// rest of the prompt was edited away in the meantime), they go too, so
	// no orphan chip survives its token.
	key := keys[len(keys)-1]
	keys = keys[:len(keys)-1]
	if len(keys) == 0 {
		delete(m.mentionAttachments, token)
	} else {
		m.mentionAttachments[token] = keys
	}
	m.attachments.RemoveByFilePath(key)
	// A late-arriving read for a mention that is already gone would land as
	// an orphan chip with nothing referring to it.
	if m.discardedMentions == nil {
		m.discardedMentions = map[string]bool{}
	}
	m.discardedMentions[key] = true
	// The dedupe record has to go too, or re-mentioning the file silently
	// attaches nothing.
	if absPath, err := filepath.Abs(strings.TrimPrefix(token, "@")); err == nil {
		m.sessionFileReads = slices.DeleteFunc(m.sessionFileReads, func(p string) bool {
			return p == absPath
		})
	}
}

// resetMentionTracking forgets every token/attachment association. Called
// when the prompt's attachments are cleared — on send, and on a new session —
// so a stale entry cannot claim an attachment added later by another path.
func (m *UI) resetMentionTracking() {
	m.mentionAttachments = nil
	m.discardedMentions = nil
}

// promptTokenTexts is the list of token strings currently in the prompt.
func (m *UI) promptTokenTexts() []string {
	var out []string
	for _, line := range strings.Split(m.textarea.Value(), "\n") {
		runes := []rune(line)
		for _, tok := range common.ScanPromptTokens(runes) {
			out = append(out, string(runes[tok.Start:tok.End]))
		}
	}
	return out
}

// tokenTextAt returns the token beginning at the given byte offset and ending
// at the cursor.
func (m *UI) tokenTextAt(start int) string {
	value := m.textarea.Value()
	cur := m.textarea.ByteOffset()
	if start < 0 || cur > len(value) || start >= cur {
		return ""
	}
	return value[start:cur]
}

// tokenEndingAtCursor reports the byte offset where the prompt token under// tokenEndingAtCursor reports the byte offset where the prompt token under
// the cursor begins, when the cursor sits exactly at that token's end.
//
// This is what makes a highlighted token delete as a unit: the editor draws
// "@path", "/skill" and "/server:prompt(a=b)" as single chips, so backspacing
// into one has to take the whole thing. Anywhere else — mid-word, after a
// trailing space, on ordinary prose — it reports false and backspace behaves
// normally.
func (m *UI) tokenEndingAtCursor() (int, bool) {
	cur := m.textarea.ByteOffset()
	if cur <= 0 {
		return 0, false
	}
	value := m.textarea.Value()
	if cur > len(value) {
		return 0, false
	}
	// Tokens never span lines, so work within the cursor's line and convert
	// the line-relative rune offsets ScanPromptTokens reports back to byte
	// offsets in the whole value.
	lineStart := strings.LastIndexByte(value[:cur], '\n') + 1
	lineEnd := len(value)
	if i := strings.IndexByte(value[cur:], '\n'); i >= 0 {
		lineEnd = cur + i
	}
	line := []rune(value[lineStart:lineEnd])
	for _, tok := range common.ScanPromptTokens(line) {
		startByte := lineStart + len(string(line[:tok.Start]))
		endByte := lineStart + len(string(line[:tok.End]))
		if endByte == cur {
			return startByte, true
		}
	}
	return 0, false
}

// clearCompletionRange forgets the last inserted completion, so a later
// backspace deletes one character like any other.
func (m *UI) clearCompletionRange() {
	m.lastCompletionStart = 0
	m.lastCompletionEnd = 0
	m.lastCompletionText = ""
	m.lastCompletionFilePath = ""
}

// insertAgentCompletion inserts the selected live agent's @handle into
// the textarea, replacing the @query (#313). No attachment: the handle
// means routing (leading) or a card (mid-sentence), both decided at
// submit time by what the prompt looks like then.
func (m *UI) insertAgentCompletion(handle string) tea.Cmd {
	prevHeight := m.textarea.Height()
	if !m.insertCompletionText("@" + handle) {
		return nil
	}
	return m.handleTextareaHeightChange(prevHeight)
}

// insertFileCompletion inserts the selected file path into the textarea,
// replacing the @query, and adds the file as an attachment.
func (m *UI) insertFileCompletion(path string) tea.Cmd {
	prevHeight := m.textarea.Height()
	if !m.insertCompletionText("@" + path) {
		return nil
	}
	m.lastCompletionFilePath = path
	m.trackMentionAttachment(path, "@"+path)
	heightCmd := m.handleTextareaHeightChange(prevHeight)

	fileCmd := func() tea.Msg {
		if !m.currentModelSupportsImages() && common.IsImagePath(path) {
			return util.NewWarnMsg("The current model does not support image attachments")
		}
		if !m.currentModelSupportsAudio() && common.IsAudioPath(path) {
			return util.NewWarnMsg("The current model does not support audio attachments")
		}

		absPath, _ := filepath.Abs(path)

		if m.hasSession() {
			// Skip attachment if file was already read and hasn't been modified.
			lastRead := m.com.Workspace.FileTrackerLastReadTime(context.Background(), m.session.ID, absPath)
			if !lastRead.IsZero() {
				if info, err := os.Stat(path); err == nil && !info.ModTime().After(lastRead) {
					return nil
				}
			}
		} else if slices.Contains(m.sessionFileReads, absPath) {
			return nil
		}

		m.sessionFileReads = append(m.sessionFileReads, absPath)

		// Add file as attachment.
		content, err := os.ReadFile(path)
		if err != nil {
			// If it fails, let the LLM handle it later.
			return nil
		}

		mimeType, ok := common.SniffAttachmentMIME(content)
		if !ok {
			// Content sniffs as binary: skip the attachment. The
			// @-mention stays in the prompt, so the LLM can still
			// read the file through tools later.
			return nil
		}

		return message.Attachment{
			FilePath: path,
			FileName: filepath.Base(path),
			MimeType: mimeType,
			Content:  content,
		}
	}
	return tea.Batch(heightCmd, fileCmd)
}

// insertMCPResourceCompletion inserts the selected resource into the textarea,
// replacing the @query, and adds the resource as an attachment. An unexpanded
// resource template is only inserted as text: its URI still carries RFC 6570
// placeholders ("cairn://run/{id}"), so reading it now would send the literal
// braces to the server and fail — the read happens once someone (user or
// agent) has substituted real values.
func (m *UI) insertMCPResourceCompletion(item completions.ResourceCompletionValue) tea.Cmd {
	displayText := cmp.Or(item.Title, item.URI)
	if item.IsTemplate() {
		// Insert the raw template URI, not the title: the placeholders are
		// the point — they show what needs filling in.
		displayText = item.URI
	}

	prevHeight := m.textarea.Height()
	// Only prefix '@' when the text can actually read back as one mention.
	// ScanPromptTokens ends a token at the first space, so "@Daily Report
	// 2026" highlights as a mention of a file called "Daily" followed by
	// loose prose, and the model sees the same. A template URI is not a
	// path at all — "@cairn://run/{id}" invites the model to resolve
	// something that does not exist. Both keep the bare text they had
	// before mentions were prefixed.
	insertText := displayText
	if !item.IsTemplate() && !strings.ContainsAny(displayText, " \t") {
		insertText = "@" + displayText
	}
	if !m.insertCompletionText(insertText) {
		return nil
	}
	heightCmd := m.handleTextareaHeightChange(prevHeight)
	if item.IsTemplate() {
		return heightCmd
	}
	// The attachment this completion is about to add is keyed by the
	// resource URI, so record that — not displayText, which may be the
	// human-readable title. Without it, backspacing an MCP resource mention
	// removed the text and left the chip behind.
	m.lastCompletionFilePath = item.URI
	m.trackMentionAttachment(item.URI, insertText)

	resourceCmd := func() tea.Msg {
		contents, err := m.com.Workspace.ReadMCPResource(
			context.Background(),
			item.MCPName,
			item.URI,
		)
		if err != nil {
			slog.Warn("Failed to read MCP resource", "uri", item.URI, "error", err)
			return nil
		}
		if len(contents) == 0 {
			return nil
		}

		content := contents[0]
		var data []byte
		if content.Text != "" {
			data = []byte(content.Text)
		} else if len(content.Blob) > 0 {
			data = content.Blob
		}
		if len(data) == 0 {
			return nil
		}

		mimeType := item.MIMEType
		if mimeType == "" && content.MIMEType != "" {
			mimeType = content.MIMEType
		}
		if mimeType == "" {
			mimeType = "text/plain"
		}

		if !m.currentModelSupportsImages() && strings.HasPrefix(mimeType, "image/") {
			return util.NewWarnMsg("The current model does not support image attachments")
		}
		if !m.currentModelSupportsAudio() && strings.HasPrefix(mimeType, "audio/") {
			return util.NewWarnMsg("The current model does not support audio attachments")
		}

		return message.Attachment{
			FilePath: item.URI,
			FileName: displayText,
			MimeType: mimeType,
			Content:  data,
		}
	}
	return tea.Batch(heightCmd, resourceCmd)
}

// insertSkillCompletion inserts the selected skill name into the textarea,
// replacing the /query. Unlike files, skills are not attached — the
// "/skill-name" text in the prompt is the signal to load the skill.
func (m *UI) insertSkillCompletion(skill completions.SkillCompletionValue) tea.Cmd {
	prevHeight := m.textarea.Height()
	if !m.insertCompletionText("/" + skill.Name) {
		return nil
	}
	return m.handleTextareaHeightChange(prevHeight)
}

// insertMCPPromptCompletion handles picking an MCP prompt from the "/" popup.
//
// Prompts that declare arguments open the arguments dialog first; the
// insertion happens once the values come back, via promptArgsResolvedMsg.
func (m *UI) insertMCPPromptCompletion(p completions.PromptCompletionValue) tea.Cmd {
	if len(p.Arguments) == 0 {
		return m.attachMCPPrompt(p.Name, p.MCPName, p.PromptID, nil)
	}
	args := make([]commands.Argument, 0, len(p.Arguments))
	for _, a := range p.Arguments {
		args = append(args, commands.Argument{
			ID:          a.ID,
			Title:       cmp.Or(a.Title, a.ID),
			Description: a.Description,
			Required:    a.Required,
		})
	}
	// Capture the splice point before the popup closes: closeCompletions
	// zeroes completionsStartIndex, and the insertion does not happen until
	// the dialog resolves. Without carrying it on the action, the token was
	// spliced at index 0 and ate everything before the trigger.
	startIndex := m.completionsStartIndex
	m.pendingPromptTrigger.start = startIndex
	m.pendingPromptTrigger.text = m.textareaWord()
	m.closeCompletions()
	m.dialog.OpenDialog(dialog.NewArguments(m.com, "/"+p.Name, p.Description, args,
		dialog.ActionInsertMCPPrompt{
			Name:       p.Name,
			MCPName:    p.MCPName,
			PromptID:   p.PromptID,
			Arguments:  args,
			StartIndex: startIndex,
		}))
	return nil
}

// attachMCPPrompt resolves the prompt against its server and attaches the
// result.
//
// The resolved body becomes an attachment rather than text spliced into the
// editor: prompt templates run long, and dropping one into the prompt area
// would bury whatever the user was writing. The editor keeps a compact
// "/server:prompt" token — argument values stay out of it, so a long value
// cannot wrap the token across lines and no escaping scheme leaks into what
// the user reads — while the body rides along as an attachment the model
// receives, exactly like an @file mention. The chip under the composer
// carries the argument count, which is the only piece of argument
// information the composer needs to show.
func (m *UI) attachMCPPrompt(name, mcpName, promptID string, args map[string]string) tea.Cmd {
	// The dialog returns every declared argument, blank ones included. A
	// blank optional is "not supplied": it must not reach the server and
	// must not be counted on the chip.
	supplied := make(map[string]string, len(args))
	for k, v := range args {
		if strings.TrimSpace(v) != "" {
			supplied[k] = v
		}
	}

	token := "/" + name

	prevHeight := m.textarea.Height()
	if !m.insertCompletionText(token) {
		return nil
	}
	// Key the attachment uniquely per insertion. Keying by the prompt name
	// alone made RemoveByFilePath's first-match delete remove the wrong
	// entry when the same prompt was inserted twice — dropping one body
	// while its token was still in the editor.
	m.promptAttachSeq++
	attachKey := fmt.Sprintf("%s#%d", name, m.promptAttachSeq)
	m.lastCompletionFilePath = attachKey
	m.trackMentionAttachment(attachKey, token)
	heightCmd := m.handleTextareaHeightChange(prevHeight)

	argCount := len(supplied)
	insertedText := m.lastCompletionText
	insertedStart := m.lastCompletionStart
	promptCmd := func() tea.Msg {
		body, err := m.com.Workspace.GetMCPPrompt(mcpName, promptID, supplied)
		if err != nil || body == "" {
			if err != nil {
				slog.Warn("Failed to resolve MCP prompt", "prompt", name, "error", err)
			}
			// Roll the token back. Leaving it stranded would send the model
			// the literal "/server:prompt(...)" text with none of the body
			// behind it — a silently degraded turn rather than a blocked one.
			return promptResolveFailedMsg{
				name:  name,
				start: insertedStart,
				text:  insertedText,
				err:   err,
			}
		}
		return message.Attachment{
			FilePath:       attachKey,
			FileName:       "/" + name,
			MimeType:       "text/markdown",
			Content:        []byte(body),
			Kind:           message.AttachmentKindMCPPrompt,
			PromptArgCount: argCount,
		}
	}
	return tea.Batch(heightCmd, promptCmd)
}

// promptResolveFailedMsg asks the editor to take back a prompt token whose
// body could not be resolved.
type promptResolveFailedMsg struct {
	name  string
	start int
	text  string
	err   error
}

// removePromptToken deletes a previously inserted prompt token, provided the
// editor still holds exactly that run at exactly that offset. Anything else
// means the user has since edited around it, and silently cutting text out of
// the middle of their prompt would be worse than leaving the token.
func (m *UI) removePromptToken(start int, text string) {
	value := m.textarea.Value()
	end := start + len(text)
	if start < 0 || end > len(value) || value[start:end] != text {
		return
	}
	m.textarea.SetValue(value[:start] + value[end:])
	m.textarea.MoveToEnd()
	m.clearCompletionRange()
}

// completionsPosition returns the X and Y position for the completions popup.
func (m *UI) completionsPosition() image.Point {
	cur := m.textarea.Cursor()
	if cur == nil {
		return image.Point{
			X: m.layout.editor.Min.X,
			Y: m.layout.editor.Min.Y,
		}
	}
	return image.Point{
		X: cur.X + m.layout.editor.Min.X,
		Y: m.layout.editor.Min.Y + cur.Y,
	}
}

// textareaWord returns the current word at the cursor position.
func (m *UI) textareaWord() string {
	return m.textarea.Word()
}

// isWhitespace returns true if the byte is a whitespace character.
func isWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

// isAgentBusy returns true if the agent coordinator exists and is currently
// busy processing a request. It only reads the memoized state (it runs in
// per-message paths like the textarea placeholder, where a workspace probe
// would be an HTTP round-trip per keystroke in client/server mode); the
// value is refreshed off-thread, see workspace_cache.go.
func (m *UI) isAgentBusy() bool {
	if m.bangCancel != nil {
		return true
	}
	if m.com == nil || m.com.Workspace == nil {
		return false
	}
	return m.agentBusyCache.val
}

// nextMessageNote tells the user a model change made mid-run skips the
// running turn.
func (m *UI) nextMessageNote() string {
	if m.isAgentBusy() {
		return " (applies to your next message)"
	}
	return ""
}

// hasSession returns true if there is an active session with a valid ID.
func (m *UI) hasSession() bool {
	return m.session != nil && m.session.ID != ""
}

// refreshCronTasks fetches the current session's scheduled tasks from
// the workspace and re-renders the pills panel if the set changed.
func (m *UI) refreshCronTasks() {
	if !m.hasSession() {
		m.cronTasks = nil
		return
	}
	m.cronTasks = m.com.Workspace.AgentListCronTasks(m.session.ID)
	m.renderPills()
}

// CurrentSession returns the active session, or nil when there is none.
// It is safe to call after the TUI has exited.
func (m *UI) CurrentSession() *session.Session {
	return m.session
}

// focusSidebar moves focus to the sidebar panel, blurring the editor and chat.
func (m *UI) focusSidebar() {
	m.focus = uiFocusSidebar
	m.textarea.Blur()
	m.chat.Blur()
	m.updateLayoutAndSize()
}

// mimeOf detects the MIME type of the given content.
func mimeOf(content []byte) string {
	mimeBufferSize := min(512, len(content))
	return http.DetectContentType(content[:mimeBufferSize])
}

var readyPlaceholders = [...]string{
	"Ready!",
	"Ready...",
	"Ready?",
	"Ready for instructions",
}

var workingPlaceholders = [...]string{
	"Working!",
	"Working...",
	"Brrrrr...",
	"Prrrrrrrr...",
	"Processing...",
	"Thinking...",
}

// randomizePlaceholders selects random placeholder text for the textarea's
// ready and working states.
func (m *UI) randomizePlaceholders() {
	m.workingPlaceholder = workingPlaceholders[rand.Intn(len(workingPlaceholders))]
	m.readyPlaceholder = readyPlaceholders[rand.Intn(len(readyPlaceholders))]
}

// renderEditorView renders the editor view with attachments if any.
func (m *UI) renderEditorView(width int) string {
	var attachmentsView string
	if len(m.attachments.List()) > 0 {
		attachmentsView = m.attachments.Render(width)
	}
	// Retokenize @file and /skill tokens on every render. The scan is
	// linear in prompt length and render happens every frame anyway, so
	// this is the single seam that stays correct for every value-mutation
	// path (typing, paste, history, completion inserts). Bang mode is a
	// shell prompt — its slashes are paths, not skills — so tokens are
	// suppressed there.
	if m.promptHighlighter != nil {
		if m.bangMode {
			m.promptHighlighter.Rescan("")
		} else {
			m.promptHighlighter.Rescan(m.textarea.Value())
		}
	}
	return strings.Join([]string{
		attachmentsView,
		m.textarea.View(),
		"", // margin at bottom of editor
	}, "\n")
}

// cacheSidebarLogo renders and caches the sidebar logo. width is the full
// sidebar width; the logo is rendered at the content width (i.e. minus the
// reserved scrollbar gutter) so it matches drawSidebar and is never clipped
// when the gutter is drawn.
func (m *UI) cacheSidebarLogo(width int) {
	m.sidebarLogo = renderLogo(m.com.Styles, true, m.com.IsHyper(), width, m.com.AppName())
}

// applyThemeForProvider swaps the active theme to the one associated with
// the given provider, but only when that theme differs from the one
// already applied. Most providers share a single theme, so re-selecting a
// model from the same theme family would otherwise pay the full cost of
// invalidating the markdown renderer cache and re-rendering the entire
// transcript for no visible change.
// A theme explicitly selected in the config always wins, so provider
// changes never discard the user's choice. An active host theme wins too:
// the provider's theme is only recorded, to revert to once the host clears
// its theme.
func (m *UI) applyThemeForProvider(providerID string) {
	// A theme the user explicitly selected always wins over the
	// per-provider default, so provider or session changes never discard
	// their choice. The in-memory flag covers client/server mode, where
	// the config round-trip may not surface the selection right away.
	if m.userThemeSelected || common.ThemeNameFromConfig(m.com.Config()) != "" {
		return
	}
	key := styles.ThemeKeyForProvider(providerID)
	if key == m.themeKey {
		return
	}
	m.themeKey = key
	if m.hostTheme.active {
		return
	}
	m.applyTheme(styles.ThemeForKey(key))
}

// applyTheme replaces the active styles with the given theme, drops the
// shared style caches, and refreshes every component that caches style
// data.
func (m *UI) applyTheme(s styles.Styles) {
	*m.com.Styles = s
	common.InvalidateStyleCaches()
	m.refreshStyles()
	m.chat.Restyle()
}

// previewTheme shows a theme from an open theme dialog, saving the theme in
// effect beforehand so closing the dialog can restore it.
func (m *UI) previewTheme(s styles.Styles) {
	if m.preThemeStyles == nil {
		saved := m.com.Styles.Clone()
		m.preThemeStyles = &saved
	}
	m.applyTheme(s)
}

// refreshStyles pushes the current *m.com.Styles into every subcomponent
// that copies or pre-renders style-dependent values at construction time.
// Callers are responsible for invalidating chat render caches.
func (m *UI) refreshStyles() {
	t := m.com.Styles
	m.invalidateSkillItems()
	m.sidebarFiles = sidebarFilesCache{}
	m.header.refresh()
	if m.layout.sidebar.Dx() > 0 {
		m.cacheSidebarLogo(m.layout.sidebar.Dx())
	}
	m.textarea.SetStyles(t.Editor.Textarea)
	// The highlighter copies its styles at construction, so it needs the
	// same re-push every other value-copying subcomponent here gets.
	if m.promptHighlighter != nil {
		m.promptHighlighter.SetStyles(t.Editor.TokenFile, t.Editor.TokenSkill)
		m.promptHighlighter.Rescan(m.textarea.Value())
	}
	m.completions.SetStyles(t.Completions.Normal, t.Completions.Focused, t.Completions.Match, t.Completions.Agent)
	m.attachments.Renderer().SetStyles(t.Attachments)
	m.status.help.Styles = t.Help
	m.dialog.RefreshStyles()
	if r, ok := m.activeInline.(dialog.StyleRefresher); ok {
		r.RefreshStyles()
	}
}

// attachSkill reads a skill's content by ID and returns it as a markdown
// attachment to be added to the attachment toolbar. The user can then
// compose a message and send it with the skill attached.
// The name parameter is used as a fallback when the server does not
// return one.
func (m *UI) attachSkill(skillID, name string) tea.Cmd {
	return func() tea.Msg {
		content, result, err := m.com.Workspace.ReadSkill(context.Background(), skillID)
		if err != nil {
			return util.NewErrorMsg(err)
		}
		fileName := result.Name
		if fileName == "" {
			fileName = name
		}
		return message.Attachment{
			FilePath: fileName,
			FileName: fileName,
			MimeType: "text/markdown",
			Content:  content,
		}
	}
}

// ensureSession makes sure a session is active, creating one if none is. It
// returns a command that loads the freshly created session (nil when a session
// already existed) and an error if creation failed. It mutates UI state, so
// callers must run on the Update goroutine.
func (m *UI) ensureSession() (tea.Cmd, error) {
	if m.hasSession() {
		return nil, nil
	}
	newSession, err := m.com.Workspace.CreateSession(context.Background(), "New Session")
	if err != nil {
		return nil, err
	}
	if m.forceCompactMode {
		m.isCompact = true
	}
	var cmd tea.Cmd
	if newSession.ID != "" {
		m.session = &newSession
		cmd = m.loadSession(newSession.ID)
	}
	m.setState(uiChat, m.focus)
	return cmd, nil
}

// openThemeNewDialog opens the new theme naming dialog. The new theme
// inherits its palette from the currently active theme.
func (m *UI) openThemeNewDialog() {
	if m.dialog.ContainsDialog(dialog.ThemeNewID) {
		m.dialog.BringToFront(dialog.ThemeNewID)
		return
	}
	base := common.ThemeNameFromConfig(m.com.Config())
	m.dialog.OpenDialog(dialog.NewThemeNew(m.com, base))
}

// openThemeDialog opens the theme picker dialog.
func (m *UI) openThemeDialog() {
	if m.dialog.ContainsDialog(dialog.ThemeID) {
		m.dialog.BringToFront(dialog.ThemeID)
		return
	}
	themeDialog := dialog.NewTheme(m.com)
	m.dialog.OpenDialog(themeDialog)
}

// openThemeEditorDialog opens the theme editor dialog for the given theme.
// An empty themeName edits the currently active theme.
func (m *UI) openThemeEditorDialog(themeName string) {
	if m.dialog.ContainsDialog(dialog.ThemeEditorID) {
		m.dialog.BringToFront(dialog.ThemeEditorID)
		return
	}
	themeDialog := dialog.NewThemeEditor(m.com, themeName)
	m.dialog.OpenDialog(themeDialog)
}

// sendMessage sends a message with the given content and attachments.
func (m *UI) sendMessage(content string, attachments ...message.Attachment) tea.Cmd {
	return m.sendMessageInternal(content, false, attachments...)
}

// sendMessageInternal can hide a generated continuation from the chat.
func (m *UI) sendMessageInternal(content string, hidden bool, attachments ...message.Attachment) tea.Cmd {
	if err := m.com.Workspace.AgentReadyErr(); err != nil {
		return util.ReportError(err)
	}

	// Any new prompt supersedes a pending, unconfirmed plan.
	m.setPlanReadyPending("")
	m.turnOutcome = ""

	var cmds []tea.Cmd
	loadCmd, err := m.ensureSession()
	if err != nil {
		return util.ReportError(err)
	}
	if loadCmd != nil {
		cmds = append(cmds, loadCmd)
	}

	// A queued prompt belongs in the queue pill and keeps the running
	// turn's spinner and clock. A fresh turn gets its own, from now.
	sessionID := m.currentSessionID()
	queued := m.turnInFlight(sessionID)
	// Loading an idle session freezes ghost spinners; sending unfreezes.
	m.animClock.frozen = false
	if !queued {
		common.StartTurn(sessionID)
		echo := content
		echoAttachments := attachments
		if hidden {
			echo, echoAttachments = "", nil
		}
		if m.showPendingTurn(sessionID, echo, echoAttachments) {
			m.chat.ScrollToBottom()
		}
	}

	ctx := context.Background()
	cmds = append(cmds, func() tea.Msg {
		for _, path := range m.sessionFileReads {
			m.com.Workspace.FileTrackerRecordRead(ctx, m.session.ID, path)
			m.com.Workspace.LSPStart(ctx, path)
		}
		return nil
	})

	// The turn's content width hint: tools that read width-sensitive remote
	// content (A2UI surfaces with server-pre-rendered bar geometry) get the
	// surface card's interior width so the server sizes its rows to fill
	// the card. The chat package owns the computation — it must track the
	// real render chain, not constants copied here.
	contentWidth := chat.ToolA2UISurfaceWidth(m.layout.main.Dx())
	// Optimistically mark the agent busy: the prompt we are about to submit
	// either starts a run or is enqueued behind one. This keeps esc pressed
	// right after enter routing to cancelAgent instead of reading a stale
	// idle value; the authoritative state arrives via agentRunSubmittedMsg.
	// Bump the busy/queue generations so any probe started before this
	// optimistic write is discarded rather than reverting us to idle.
	m.agentBusyCache.set(true)
	m.busyFetchGen++
	m.invalidatePromptQueue()
	// A prompt sent behind a busy turn shows in the queue pill right away
	// rather than once the agent has built its run and enqueued it. Hidden
	// prompts never show, matching the server's list.
	var pendingID uint64
	if queued && !hidden {
		pendingID = m.promptQueue.Add(content)
		m.updateLayoutAndSize()
	}
	cmds = append(cmds, func() tea.Msg {
		// AgentRun is fire-and-forget: it returns once the prompt has
		// been accepted (HTTP 202) or synchronously with a validation
		// or transport error. Run failures and cancellation surface
		// through SSE-derived events, not this return value.
		runCtx := agent.WithContentWidth(context.Background(), contentWidth)
		if hidden {
			runCtx = message.WithHiddenUserMessage(runCtx)
		}
		err := m.com.Workspace.AgentRun(runCtx, sessionID, content, attachments...)
		if errors.Is(err, context.Canceled) {
			err = nil
		}
		return agentRunSubmittedMsg{sessionID: sessionID, pendingID: pendingID, err: err}
	})
	return tea.Batch(cmds...)
}

// handleA2UIButtonClicked turns an activated A2UI button into an agent turn
// (#45). The surface that emitted the event is retired first — its field
// values are read and it stops accepting focus and keys, so the form cannot
// be re-submitted. A button that reads as a cancel (see
// chat.A2UIButtonIsCancel) only dismisses; any other button starts a new
// turn carrying the button and the gathered field values, through the same
// prompt path a typed message uses (sendMessage → AgentRun, which enqueues
// behind a running turn).
//
// While a sub-agent transcript is being inspected (#407) the click is
// refused outright: the parent never asked the question, so the surface is
// left live and nothing is sent anywhere.
//
// The retire lookup may miss — e.g. the message content was rescanned and
// the surface rebuilt without an ID — in which case the submission still
// goes out with just the button identity rather than being dropped.
func (m *UI) handleA2UIButtonClicked(clicked a2uievent.ButtonClicked) tea.Cmd {
	// A surface in an inspected transcript is read-only (#407): the click
	// must not retire the surface, start a parent turn, or round-trip to
	// an MCP server.
	if m.isInspecting() {
		return util.ReportInfo("This form belongs to a sub-agent transcript and is read-only")
	}
	// A cancel/dismiss button only ever dismisses the surface locally —
	// it never starts an agent turn nor round-trips to an MCP server.
	// Checked first, before any provenance branch.
	if chat.A2UIButtonIsCancel(clicked) {
		m.chat.RetireA2UISurface(clicked.SurfaceID)
		return nil
	}
	// MCP-served surface: route the interaction back to the owning server
	// when it speaks the action round-trip, instead of starting an agent
	// turn. The button press is itself the consent, so the a2ui_action
	// call is not gated on permission. The surface is long-lived — it is
	// NOT retired, and a surface payload in the response updates it in
	// place.
	// Provenance resolves through the item that owns the surface, falling
	// back to the global surfaceID-keyed registry only when no live item
	// claims it: surface IDs are server-scoped (typically "default"), so two
	// servers would otherwise clobber each other in that registry and route
	// one another's clicks.
	// An assistant-authored surface is never MCP-owned, whatever the
	// registries say. It is checked first because assistant items are
	// invisible to both lookups below — they do not implement
	// A2UISurfaceItem, and the global registry is keyed by surface ID alone
	// — so a shared ID would otherwise route this submission to a server
	// that has nothing to do with it.
	mcpName, isMCP := "", false
	if !m.chat.HasAssistantA2UISurface(clicked.SurfaceID) {
		mcpName, isMCP = m.chat.A2UISurfaceOwner(clicked.SurfaceID)
		if !isMCP {
			mcpName, isMCP = chat.A2UISurfaceProvenance(clicked.SurfaceID)
		}
	}
	if isMCP && clicked.Action != nil {
		if m.mcpServesTool(mcpName, "a2ui_action") {
			return m.runA2UIAction(mcpName, clicked)
		}
		// The server serves surfaces but not the action round-trip: keep
		// today's behavior so a dumb server still works.
	}
	// RetireA2UISurface only matches assistant items, so an MCP surface's
	// values must be read from the tool item that holds it — otherwise the
	// fallback submits the button identity with everything the user typed
	// silently dropped.
	values, ok := m.chat.RetireA2UISurface(clicked.SurfaceID)
	if !ok {
		values, _ = m.chat.A2UISurfaceFieldValues(clicked.SurfaceID)
	}
	return m.sendMessage(chat.A2UISubmissionPrompt(clicked, values))
}

// mcpServesTool reports whether the named MCP server exposes toolName.
//
// It reads the workspace's published MCP state rather than mcp.HasTool: that
// registry is only populated in the process that owns the MCP sessions, so
// in client/server mode it is permanently empty and every HasTool gate is
// false — which silently disabled the whole A2UI action round-trip on a
// remote client and left its /mcp/call-tool route unreachable.
func (m *UI) mcpServesTool(mcpName, toolName string) bool {
	if mcpName == "" {
		return false
	}
	info, ok := m.com.Workspace.MCPGetStates()[mcpName]
	if !ok {
		return false
	}
	return info.ServesA2UITool(toolName)
}

// a2uiActionResultMsg carries the outcome of an a2ui_action round-trip back
// to the UI so the surface updates in place (or a plain-text reply lands as
// tool output) without an agent turn.
type a2uiActionResultMsg struct {
	surfaceID string
	mcpName   string
	// surfaces holds any A2UI payloads the response embedded, applied to
	// the surface in place. content holds plain text from the response.
	surfaces []string
	content  string
	err      error
}

// runA2UIAction calls the owning server's a2ui_action tool with the
// button's action name and the surface's resolved input values as the
// context. The call runs off the UI goroutine; the result returns as an
// a2uiActionResultMsg.
func (m *UI) runA2UIAction(mcpName string, clicked a2uievent.ButtonClicked) tea.Cmd {
	values, _ := m.chat.A2UISurfaceFieldValues(clicked.SurfaceID)
	if values == nil {
		values = map[string]any{}
	}
	args := map[string]any{
		"name":    clicked.Action.Name,
		"context": values,
	}
	surfaceID := clicked.SurfaceID
	return func() tea.Msg {
		res, err := m.com.Workspace.CallMCPTool(context.Background(), mcpName, "a2ui_action", args)
		if err != nil {
			return a2uiActionResultMsg{surfaceID: surfaceID, mcpName: mcpName, err: err}
		}
		out := a2uiActionResultMsg{surfaceID: surfaceID, mcpName: mcpName, content: res.Content}
		for _, s := range res.Surfaces {
			out.surfaces = append(out.surfaces, s.Payload)
		}
		return out
	}
}

// handleA2UIActionResult applies an a2ui_action response: any A2UI payload
// updates the originating surface in place (the surface stays live), and any
// plain text lands as an informational note. A transport/server error is
// surfaced as an error note — the surface is left untouched.
func (m *UI) handleA2UIActionResult(msg a2uiActionResultMsg) tea.Cmd {
	if msg.err != nil {
		return util.ReportError(fmt.Errorf("A2UI action failed: %w", msg.err))
	}
	var cmds []tea.Cmd
	for _, payload := range msg.surfaces {
		if cmd := m.applyA2UIPayloadToSurface(msg.mcpName, msg.surfaceID, payload); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	if msg.content != "" {
		cmds = append(cmds, util.ReportInfo(msg.content))
	}
	if len(cmds) == 0 {
		return nil
	}
	return tea.Batch(cmds...)
}

// applyA2UIPayloadToSurface scans an A2UI payload and feeds its server
// messages into the surface the payload targets, which updates in place. A
// payload that does not scan, or that targets a surface nothing holds, is
// reported back to the owning server as an a2ui_error when it exposes that
// tool. clickedID is the surface the interaction came from — the fallback
// target for a payload that declares no surface of its own — and mcpName is
// the server that sent it, which is who any error is reported to.
func (m *UI) applyA2UIPayloadToSurface(mcpName, clickedID, payload string) tea.Cmd {
	msgs, err := chat.A2UIMessagesFromPayload(payload)
	if err != nil {
		return m.reportA2UIError(mcpName, clickedID, "INVALID_JSON",
			"Failed to parse A2UI payload.")
	}
	if len(msgs) == 0 {
		// The payload parsed but carried no server messages — it scanned
		// as prose, not A2UI. Applying it would be a silent no-op, which
		// looks to the user like a dead button.
		return m.reportA2UIError(mcpName, clickedID, "INVALID_PAYLOAD",
			"Payload carried no A2UI server messages.")
	}
	// Honor the surface the payload itself declares: a server may answer an
	// action by updating a sibling surface, not the clicked one. Forcing
	// every payload onto the clicked ID would corrupt that surface instead.
	target := chat.A2UIMessagesSurfaceID(msgs)
	if target == "" {
		target = clickedID
	}
	if !m.chat.ApplyA2UISurfaceUpdate(target, msgs) {
		// Either nothing holds that surface, or the server just deleted
		// it. A delete is the expected end of a surface's life; a payload
		// aimed at a surface we never had is a real mismatch worth
		// reporting back.
		if !chat.A2UIMessagesDeleteSurface(msgs) {
			return m.reportA2UIError(mcpName, target, "SURFACE_NOT_FOUND",
				fmt.Sprintf("No live surface %q to apply the payload to.", target))
		}
	}
	return nil
}

// reportA2UIError reports a render failure to mcpName via its a2ui_error
// tool, when it exposes one. Otherwise the failure is only shown to the user
// (the existing render-failure alert path). mcpName may be empty when the
// caller only holds a surface ID, in which case the owner is resolved from
// the surface — item-scoped first, same as the action path, because the
// global registry is keyed by surface ID alone and two servers sharing an ID
// clobber each other there.
func (m *UI) reportA2UIError(mcpName, surfaceID, code, message string) tea.Cmd {
	ok := mcpName != ""
	if !ok {
		if mcpName, ok = m.chat.A2UISurfaceOwner(surfaceID); !ok {
			mcpName, ok = chat.A2UISurfaceProvenance(surfaceID)
		}
	}
	if !ok || !m.mcpServesTool(mcpName, "a2ui_error") {
		return nil
	}
	args := map[string]any{"code": code, "message": message, "surfaceId": surfaceID}
	return func() tea.Msg {
		_, err := m.com.Workspace.CallMCPTool(context.Background(), mcpName, "a2ui_error", args)
		if err != nil {
			return util.InfoMsg{Type: util.InfoTypeError, Msg: fmt.Sprintf("A2UI error report failed: %v", err)}
		}
		return nil
	}
}

// handleChannelMessage injects a channel event pushed by an MCP server into a
// session so the agent reacts to it on its next turn. The rendered <channel>
// element is already validated and escaped by the mcp package. If no session is
// active yet, one is created so a pushed event is never silently dropped; if the
// agent is busy, AgentRun enqueues the message and it is picked up on the next
// step.
//
// Injection is skipped entirely when the workspace routes channel events
// itself (client/server mode): the server injects each event exactly once,
// and injecting here as well would duplicate the turn once per attached
// client. The injected turn still reaches this client through the normal
// session/message event stream.
func (m *UI) handleChannelMessage(ev mcp.Event) tea.Cmd {
	if m.com.Workspace.RoutesChannelEvents() {
		return nil
	}
	if ev.ChannelMessage == "" || !m.com.Workspace.AgentIsReady() {
		return nil
	}
	loadCmd, err := m.ensureSession()
	if err != nil {
		slog.Warn("Failed to create session for channel message", "error", err, "channel", ev.Name)
		return channelErrorCmd(ev.Name, fmt.Errorf("create session: %w", err))
	}
	if !m.hasSession() {
		return loadCmd
	}
	// The coordinator binds the session to its channel during the turn
	// (syncSessionChannel), so it is not written here: a second write
	// would race the coordinator's and publish a duplicate session
	// update.
	sessionID := m.session.ID
	channel := ev.Name
	content := ev.ChannelMessage
	runCmd := func() tea.Msg {
		// The prompt may have been enqueued behind a running turn;
		// re-fetch busy/queue state.
		submitted := func() tea.Msg { return agentRunSubmittedMsg{} }
		err := m.com.Workspace.AgentRunChannel(context.Background(), channel, sessionID, content)
		if err == nil {
			return submitted()
		}
		slog.Warn("Failed to inject channel message", "error", err, "session", sessionID, "channel", channel)
		if errors.Is(err, context.Canceled) {
			return submitted()
		}
		// Surface the failure the way a typed prompt's does. Without
		// this a channel-driven session that fails every turn looks
		// healthy in the TUI.
		return tea.BatchMsg{submitted, channelErrorCmd(channel, err)}
	}
	if loadCmd != nil {
		return tea.Batch(loadCmd, runCmd)
	}
	return runCmd
}

// channelErrorCmd reports a failure handling a channel event to the UI,
// prefixed with the channel name so it reads as coming from that channel
// rather than from something the user typed.
func channelErrorCmd(channel string, err error) tea.Cmd {
	if channel == "" {
		channel = "channel"
	}
	return util.ReportError(fmt.Errorf("%s: %w", channel, err))
}

// runShellCommand executes a shell command server-side without triggering
// the LLM. The result is displayed as a tool-style item in the chat.
func (m *UI) runShellCommand(command string) tea.Cmd {
	return m.runShellCommandInternal(command, false)
}

// runShellCommandInternal is the shared implementation for bang-mode shell
// execution. isFirstMessage indicates the command is the first user message
// in a newly created session, which triggers title generation.
func (m *UI) runShellCommandInternal(command string, isFirstMessage bool) tea.Cmd {
	var cmds []tea.Cmd
	if !m.hasSession() {
		newSession, err := m.com.Workspace.CreateSession(context.Background(), "New Session")
		if err != nil {
			return util.ReportError(err)
		}
		if m.forceCompactMode {
			m.isCompact = true
		}
		if newSession.ID != "" {
			m.session = &newSession
			cmds = append(cmds, m.loadSession(newSession.ID))
		}
		m.setState(uiChat, m.focus)
		// Defer shell execution until loadSessionMsg fires so the chat
		// list is stable before we add items or start streaming.
		m.pendingBangCommand = command
		return tea.Batch(cmds...)
	}

	sessionID := m.session.ID
	contentWidth := min(m.layout.main.Dx()-2, 120)

	if m.liveBangRuns == nil {
		m.liveBangRuns = make(map[bangRun]int)
	}
	m.liveBangRuns[bangRun{sessionID, command}]++

	// Append a pending shell item immediately so the user sees feedback.
	pendingItem := chat.NewPendingShellItem(m.com.Styles, command)
	// Bang mode runs without the agent, so re-enable the animation clock
	// that a non-busy session reload may have frozen.
	m.animClock.frozen = false
	m.chat.AppendMessages(pendingItem)
	m.chat.ScrollToBottom()

	// Stream output via channel. The progress callback writes chunks
	// to streamCh; a reader cmd converts them to shellStreamMsg values.
	streamCh := make(chan string, 64)
	pendingID := pendingItem.ID()

	onProgress := func(chunk string) {
		select {
		case streamCh <- chunk:
		default:
			// Drop if UI can't keep up.
		}
	}

	// Reader cmd: drains streamCh into shellStreamMsg until closed.
	cmds = append(cmds, func() tea.Msg {
		chunk, ok := <-streamCh
		if !ok {
			return nil
		}
		return shellStreamMsg{PendingID: pendingID, Chunk: chunk, streamCh: streamCh}
	})

	ctx, cancel := context.WithCancel(context.Background())
	m.bangCancel = cancel
	m.turnOutcome = ""

	cmds = append(cmds, func() tea.Msg {
		resp, err := m.com.Workspace.AgentRunShellCommand(ctx, sessionID, command, contentWidth, onProgress, isFirstMessage)
		close(streamCh)
		if err != nil && !errors.Is(err, context.Canceled) {
			return util.InfoMsg{
				Type: util.InfoTypeError,
				Msg:  fmt.Sprintf("shell: %v", err),
			}
		}
		exitCode := resp.ExitCode
		if errors.Is(err, context.Canceled) {
			exitCode = 130 // conventional SIGINT exit code
		}
		return shellResultMsg{
			PendingID: pendingID,
			Command:   command,
			Output:    resp.Output,
			ExitCode:  exitCode,
		}
	})
	return tea.Batch(cmds...)
}

const cancelTimerDuration = 2 * time.Second

// cancelTimerCmd creates a command that expires the cancel timer.
func cancelTimerCmd() tea.Cmd {
	return tea.Tick(cancelTimerDuration, func(time.Time) tea.Msg {
		return cancelTimerExpiredMsg{}
	})
}

// cancelAgent handles the cancel key press. The first press sets isCanceling to true
// and starts a timer. The second press (before the timer expires) actually
// cancels the agent.
func (m *UI) cancelAgent() tea.Cmd {
	if !m.hasSession() {
		return nil
	}

	// Gate on the memoized ready state: esc is a hot key and AgentIsReady
	// is a synchronous HTTP round-trip in client/server mode.
	if !m.agentReady {
		return nil
	}

	if m.isCanceling {
		// Second escape press — actually cancel.
		m.isCanceling = false

		// Cancel a running bang command if one is in progress.
		if m.bangCancel != nil {
			m.bangCancel()
			m.bangCancel = nil
		}

		m.com.Workspace.AgentCancel(m.session.ID)
		// Stop the spinning todo indicator and drop the memoized busy
		// state the cancel just changed; the pill re-renders now from
		// last-known state and again when the off-thread refresh (and
		// the agent's own events) land.
		m.todoIsSpinning = false
		m.invalidateBusyCaches()
		m.renderPills()
		return m.dispatchBusyRefresh()
	}

	// Queued prompts pending: esc clears the queue, decided from the cached
	// queue rather than a synchronous workspace probe.
	if m.promptQueue.ServerQueued() {
		m.com.Workspace.AgentClearQueue(m.session.ID)
		m.promptQueue.ClearServer()
		m.promptQueueCheckedAt = time.Now()
		// Bump the queue generation so a fetch started before this clear
		// cannot land and repopulate the pill we just emptied.
		m.invalidatePromptQueue()
		m.updateLayoutAndSize()
		return nil
	}

	// First escape press - set canceling state and start timer.
	m.isCanceling = true
	return cancelTimerCmd()
}

// openDialog opens a dialog by its ID.
func (m *UI) openDialog(id string) tea.Cmd {
	var cmds []tea.Cmd
	switch id {
	case dialog.SessionsID:
		if cmd := m.openSessionsDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.ModelsID:
		if cmd := m.openModelsDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.CommandsID:
		if cmd := m.openCommandsDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.ReasoningID:
		if cmd := m.openReasoningDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.NotificationsID:
		if cmd := m.openNotificationsDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.MCPTogglesID:
		if cmd := m.openMCPTogglesDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.SkillsTogglesID:
		if cmd := m.openSkillsTogglesDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.FilePickerID:
		if cmd := m.openFilesDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.MCPServersID:
		m.openMCPServersDialog()
	case dialog.ChannelsID:
		m.openChannelsDialog()
	case dialog.ThemeID:
		m.openThemeDialog()
	case dialog.ThemeNewID:
		m.openThemeNewDialog()
	case dialog.ThemeEditorID:
		m.openThemeEditorDialog("")
	case dialog.QuitID:
		if cmd := m.openQuitDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.SkillsID:
		m.openSkillsDialog()
	default:
		// Unknown dialog
		break
	}
	return tea.Batch(cmds...)
}

// openQuitDialog opens the quit confirmation dialog.
func (m *UI) openQuitDialog() tea.Cmd {
	if m.dialog.ContainsDialog(dialog.QuitID) {
		// Bring to front
		m.dialog.BringToFront(dialog.QuitID)
		return nil
	}

	quitDialog := dialog.NewQuit(m.com, m.runningSubAgents())
	m.dialog.OpenDialog(quitDialog)
	return nil
}

// openModelsDialog opens the models dialog.
func (m *UI) openModelsDialog() tea.Cmd {
	if m.dialog.ContainsDialog(dialog.ModelsID) {
		// Bring to front
		m.dialog.BringToFront(dialog.ModelsID)
		return nil
	}

	isOnboarding := m.state == uiOnboarding
	modelsDialog, err := dialog.NewModels(m.com, isOnboarding)
	if err != nil {
		return util.ReportError(err)
	}

	m.dialog.OpenDialog(modelsDialog)

	return nil
}

// openCommandsDialog opens the commands dialog.
func (m *UI) openCommandsDialog() tea.Cmd {
	if m.dialog.ContainsDialog(dialog.CommandsID) {
		// Bring to front
		m.dialog.BringToFront(dialog.CommandsID)
		return nil
	}

	var sessionID string
	hasSession := m.session != nil
	if hasSession {
		sessionID = m.session.ID
	}
	hasTodos := hasSession && hasIncompleteTodos(m.session.Todos)
	hasQueue := m.promptQueue.Shown() > 0

	commands, err := dialog.NewCommands(m.com, sessionID, hasSession, hasTodos, hasQueue, false, m.isTransparent, m.customCommands, m.mcpPrompts)
	if err != nil {
		return util.ReportError(err)
	}

	m.dialog.OpenDialog(commands)

	return commands.InitialCmd()
}

// openReasoningDialog opens the reasoning effort dialog.
func (m *UI) openReasoningDialog() tea.Cmd {
	if m.dialog.ContainsDialog(dialog.ReasoningID) {
		m.dialog.BringToFront(dialog.ReasoningID)
		return nil
	}

	reasoningDialog, err := dialog.NewReasoning(m.com)
	if err != nil {
		return util.ReportError(err)
	}

	m.dialog.OpenDialog(reasoningDialog)
	return nil
}

// openNotificationsDialog opens the notification style picker dialog.
func (m *UI) openNotificationsDialog() tea.Cmd {
	if m.dialog.ContainsDialog(dialog.NotificationsID) {
		m.dialog.BringToFront(dialog.NotificationsID)
		return nil
	}

	notificationsDialog := dialog.NewNotifications(m.com)
	m.dialog.OpenDialog(notificationsDialog)
	return nil
}

// openMCPServersDialog opens the MCP servers management dialog.
func (m *UI) openMCPServersDialog() {
	if m.dialog.ContainsDialog(dialog.MCPServersID) {
		m.dialog.BringToFront(dialog.MCPServersID)
		return
	}
	mcpDialog := dialog.NewMCPServers(m.com, m.com.Workspace)
	m.dialog.OpenDialog(mcpDialog)
}

// openChannelsDialog opens the channels management dialog.
func (m *UI) openChannelsDialog() {
	if m.dialog.ContainsDialog(dialog.ChannelsID) {
		m.dialog.BringToFront(dialog.ChannelsID)
		return
	}
	channelsDialog := dialog.NewChannels(m.com, m.mcpStates)
	m.dialog.OpenDialog(channelsDialog)
}

// openSkillsDialog opens the skills management dialog.
func (m *UI) openSkillsDialog() {
	if m.dialog.ContainsDialog(dialog.SkillsID) {
		m.dialog.BringToFront(dialog.SkillsID)
		return
	}
	skillsDialog := dialog.NewSkills(m.com, m.com.Workspace)
	m.dialog.OpenDialog(skillsDialog)
}

// openSessionsDialog opens the sessions dialog. If the dialog is already open,
// it brings it to the front. Otherwise, it lists the sessions and opens the
// dialog.
func (m *UI) openSessionsDialog() tea.Cmd {
	if m.dialog.ContainsDialog(dialog.SessionsID) {
		// Bring to front
		m.dialog.BringToFront(dialog.SessionsID)
		return nil
	}

	selectedSessionID := ""
	if m.session != nil {
		selectedSessionID = m.session.ID
	}

	dialog, err := dialog.NewSessions(m.com, selectedSessionID)
	if err != nil {
		return util.ReportError(err)
	}

	m.dialog.OpenDialog(dialog)
	return nil
}

// openFilesDialog opens the file picker dialog.
func (m *UI) openFilesDialog() tea.Cmd {
	if !m.currentModelSupportsImages() {
		return util.ReportWarn("The current model does not support image attachments")
	}
	if m.dialog.ContainsDialog(dialog.FilePickerID) {
		// Bring to front
		m.dialog.BringToFront(dialog.FilePickerID)
		return nil
	}

	filePicker, cmd := dialog.NewFilePicker(m.com)
	filePicker.SetImageCapabilities(&m.caps)
	m.dialog.OpenDialog(filePicker)
	event.FilePickerOpened()

	return cmd
}

// openPermissionsDialog opens the permissions dialog for a permission request.
func (m *UI) openPermissionsDialog(perm permission.PermissionRequest) tea.Cmd {
	// CRUSH_PERMISSIONS_PIPED=1: another client (an editor Crush runs in)
	// shows the prompts and answers them, so this UI doesn't ask twice.
	if piped, _ := strconv.ParseBool(os.Getenv("CRUSH_PERMISSIONS_PIPED")); piped {
		return nil
	}
	// Close any existing permissions dialog first.
	m.dialog.CloseDialog(dialog.PermissionsID)

	// Get diff mode from config.
	var opts []dialog.PermissionsOption
	if diffMode := m.com.Config().Options.TUI.DiffMode; diffMode != "" {
		opts = append(opts, dialog.WithDiffMode(diffMode == "split"))
	}

	permDialog := dialog.NewPermissions(m.com, perm, opts...)
	m.dialog.OpenDialogWithGrace(permDialog)
	return nil
}

// openBatchFormDialog activates a tabbed multi-question form in
// the editor area. Single questions render without tabs or confirm.
// It reports whether it opened a form, which it doesn't for a batch
// the open form already shows.
func (m *UI) openBatchFormDialog(batch question.Request) bool {
	// Close any existing question form first to prevent stacking.
	if qf, ok := m.activeInline.(*dialog.QuestionForm); ok && qf != nil {
		// The server re-sends a pending batch whenever a client reports
		// its session; keep the form already showing it so the answers
		// typed so far survive.
		if qf.BatchID == batch.ID {
			return false
		}
		m.activeInline = nil
	}

	form := dialog.NewQuestionForm(m.com.Styles, batch)
	form.OnAnswer = func(responses []question.Answer) {
		m.com.Workspace.QuestionAnswer(batch.ID, responses)
	}
	form.OnCancel = func() {
		m.com.Workspace.QuestionCancel(batch.ID)
	}
	m.activeInline = form
	m.textarea.Blur()
	m.focus = uiFocusEditor
	m.activeInline.SetFocused(true)
	m.updateLayoutAndSize()
	return true
}

// handleQuestionNotification dismisses an open question form when
// any client resolved the pending batch. Only one question can be
// pending at a time, so any notification means the current form
// is stale regardless of BatchID.
func (m *UI) handleQuestionNotification(_ question.Notification) {
	if _, ok := m.activeInline.(*dialog.QuestionForm); ok {
		m.activeInline = nil
		m.textarea.Focus()
		m.updateLayoutAndSize()
	}
}

// editorContentWidth returns the content width available to the
// editor area for the current state. It depends only on terminal
// width and layout (not on editor height), so it can be computed
// before the editor's height is known. This is the single source
// of truth for the inline editor width used by both layout sizing
// and Height() queries.
func (m *UI) editorContentWidth() int {
	width := m.width - 2 // appRect horizontal margins
	if m.state == uiChat && !m.isCompact {
		width -= 30 // sidebar column
	}
	return max(0, width)
}

// collapsedInlineEditor returns the active inline editor when it should use
// its compact representation while chat has focus.
func (m *UI) collapsedInlineEditor() (dialog.CollapsibleInlineEditor, bool) {
	if m.focus == uiFocusEditor {
		return nil, false
	}
	collapsible, ok := m.activeInline.(dialog.CollapsibleInlineEditor)
	if !ok || !collapsible.ShouldCollapse(m.editorContentWidth(), m.height) {
		return nil, false
	}
	return collapsible, true
}

// handlePermissionNotification updates tool items when permission state changes.
func (m *UI) handlePermissionNotification(notification permission.PermissionNotification) {
	if toolItem := m.chat.MessageItem(notification.ToolCallID); toolItem != nil {
		if permItem, ok := toolItem.(chat.ToolMessageItem); ok {
			if notification.Granted {
				permItem.SetStatus(chat.ToolStatusRunning)
			} else if !notification.Cancelled {
				permItem.SetStatus(chat.ToolStatusAwaitingPermission)
			}
		}
	}

	// If this notification reflects a final resolution (granted or denied),
	// dismiss any open permissions dialog whose tool call ID matches. This
	// covers the case where another client resolved the request remotely.
	if !notification.Granted && !notification.Denied && !notification.Cancelled {
		return
	}
	if d := m.dialog.Dialog(dialog.PermissionsID); d != nil {
		if perm, ok := d.(*dialog.Permissions); ok && perm.ToolCallID() == notification.ToolCallID {
			m.dialog.CloseDialog(dialog.PermissionsID)
		}
	}
}

// handlePlanHandoff checks whether a completed run in plan mode contained the
// plan-ready sentinel marker and, if so, opens the plan handoff dialog.
func (m *UI) handlePlanHandoff(rc notify.RunComplete) tea.Cmd {
	if m.mode != uiInputModePlan {
		return nil
	}
	if rc.Error != "" || rc.Cancelled {
		return nil
	}
	if m.session == nil || rc.SessionID != m.session.ID {
		return nil
	}
	if !common.PlanReadyMarkerPresent(rc.Text) {
		slog.Debug("Plan run completed without ready marker", "session_id", rc.SessionID)
		return nil
	}
	m.setPlanReadyPending(rc.SessionID)
	if _, ok := m.activeInline.(*dialog.PlanHandoffInline); ok {
		return nil
	}
	m.openPlanHandoff()
	return nil
}

// resetPlanModeState drops any pending plan handoff and switches back to the
// default input mode (code, or plan when options.default_mode says so). Used
// when the UI moves to a different session, since plan mode is scoped to the
// session it was enabled in. A mode followed from another client is kept:
// the agent is shared, so switching it back would end planning in the
// client that enabled it.
func (m *UI) resetPlanModeState() tea.Cmd {
	m.setPlanReadyPending("")
	if _, ok := m.activeInline.(*dialog.PlanHandoffInline); ok {
		m.activeInline = nil
		m.textarea.Focus()
	}
	target := uiInputModeCode
	if cfg := m.com.Config(); cfg != nil && cfg.Options.StartsInPlanMode() {
		target = uiInputModePlan
	}
	if m.mode == target || m.modeAdopted {
		return nil
	}
	// The backend rejects agent switches while a run is active (409). When
	// one is, keep the mode as-is: the server's active agent still matches
	// what the editor shows, and the next Shift+Tab lands back in code mode
	// once the run finishes.
	if m.isAgentBusy() {
		return nil
	}
	return m.setInputMode(target)
}

// setPlanReadyPending records (or clears, with an empty ID) the session that
// has an unconfirmed ready plan.
func (m *UI) setPlanReadyPending(sessionID string) {
	m.planReadySessionID = sessionID
}

// openPlanHandoff replaces the textarea with the inline "switch to code"
// prompt. Dismissing it keeps the pending plan, so the prompt can be reopened
// by pressing enter on an empty editor while still in plan mode.
func (m *UI) openPlanHandoff() {
	inline := dialog.NewPlanHandoffInline(m.com)
	inline.OnConfirm = func(yolo bool) tea.Cmd {
		// The handoff asks a yes/no question about YOLO, so answer it
		// literally: declining drops the session back to normal.
		if m.yoloActive() != yolo {
			m.setYolo(yolo)
		}
		m.setPlanReadyPending("")
		sessionID := m.session.ID
		cmd := m.setInputMode(uiInputModeCode)
		return func() tea.Msg {
			result := cmd()
			if switched, ok := result.(modeSwitchedMsg); ok {
				switched.continueSessionID = sessionID
				return switched
			}
			return result
		}
	}
	inline.OnRequestChanges = func(feedback string) tea.Cmd {
		return m.sendMessage(feedback)
	}
	m.activeInline = inline
	m.textarea.Blur()
	m.focus = uiFocusEditor
	m.activeInline.SetFocused(true)
	if m.status != nil {
		m.updateLayoutAndSize()
	}
}

// handleAgentNotification translates domain agent events into desktop
// notifications using the UI notification backend.
func (m *UI) handleAgentNotification(n notify.Notification) tea.Cmd {
	var cmds []tea.Cmd
	switch n.Type {
	case notify.TypeAgentFinished:
		cmds = append(cmds, m.sendNotification(notification.Notification{
			Title:   "Crush is waiting...",
			Message: fmt.Sprintf("Agent's turn completed in \"%s\"", n.SessionTitle),
		}))
		// Show what the stored balance says right away, and fetch again:
		// the refresh for the turn's last response is only kicked off once
		// its request finishes, so it may still be in flight here.
		m.updateHyperCredits()
		if m.com.IsHyper() {
			cmds = append(cmds, m.fetchHyperCredits())
		}
	case notify.TypeAgentError:
		// Terminal edge like TypeAgentFinished; fall through to the
		// busy/queue refresh below.
		m.endPendingTurn(n.SessionID)
	case notify.TypeReAuthenticate:
		return m.handleReAuthenticate(n.ProviderID)
	case notify.TypeAWSSSOAuth:
		return m.handleAWSSSOAuth(n.AWSSOCommand, n.AWSSOURL)
	case notify.TypeAWSSSOAuthResult:
		return m.handleAWSSSOAuthResult(n.Message)
	default:
		return nil
	}
	// TypeAgentFinished / TypeAgentError are the busy→idle edge: the agent
	// clears its active request before publishing precisely so observers
	// can re-probe. Drop the memoized busy state and re-fetch it and the
	// prompt queue off-thread.
	m.invalidateBusyCaches()
	m.invalidatePromptQueue()
	if cmd := m.dispatchBusyRefresh(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if cmd := m.dispatchPromptQueueRefresh(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	return tea.Batch(cmds...)
}

func (m *UI) handleReAuthenticate(providerID string) tea.Cmd {
	cfg := m.com.Config()
	if cfg == nil {
		return nil
	}
	providerCfg, ok := cfg.Providers.Get(providerID)
	if !ok {
		return nil
	}
	agentCfg, ok := cfg.Agents[config.AgentCoder]
	if !ok {
		return nil
	}
	return m.openAuthenticationDialog(providerCfg.ToProvider(), cfg.Models[agentCfg.Model], agentCfg.Model)
}

// handleSlashCommand processes slash commands typed in the editor. If the
// input matches a known slash command it executes the command and returns
// (cmd, true); otherwise it returns (nil, false) so the caller can continue
// normal message processing.
func (m *UI) handleSlashCommand(value string) (tea.Cmd, bool) {
	switch value {
	case "/clear":
		m.randomizePlaceholders()
		if m.isCurrentSessionBusy() {
			m.historyReset()
			return util.ReportWarn("Agent is busy, please wait before starting a new session..."), true
		}
		if !m.hasSession() {
			// No active session to start fresh from, but /clear should still
			// reset the input history/draft — matching /compact and the prior
			// behaviour. newSession would early-return without resetting.
			m.historyReset()
			return nil, true
		}
		return m.newSession(), true

	case "/compact":
		m.randomizePlaceholders()
		m.historyReset()
		if m.isCurrentSessionBusy() {
			return util.ReportWarn("Agent is busy, please wait before summarizing session..."), true
		}
		if !m.hasSession() {
			return nil, true
		}
		sessionID := m.session.ID
		return func() tea.Msg {
			err := m.com.Workspace.AgentSummarize(context.Background(), sessionID)
			if err != nil {
				return util.ReportError(err)()
			}
			return nil
		}, true

	default:
		// Match bare "/search" too: without this, typing the command with
		// no query falls through as an unknown command rather than
		// explaining that it is not configured yet.
		if value == "/search" || strings.HasPrefix(value, "/search ") {
			return util.ReportWarn("Semantic search is not yet configured. Add an embedding provider to crush.json to enable /search."), true
		}
		return nil, false
	}
}

// handleAWSSSOAuth opens the AWS SSO progress dialog (or updates the SSO URL
// on an already-open one). The refresh command runs in the coordinator; this
// dialog is a display surface driven by agent notifications.
func (m *UI) handleAWSSSOAuth(command, url string) tea.Cmd {
	// Update the URL on an already-open dialog.
	if existing := m.dialog.Dialog(dialog.AWSSSOID); existing != nil {
		if awsDlg, ok := existing.(*dialog.AWSSSO); ok && url != "" {
			awsDlg.SetURL(url)
		}
		m.dialog.BringToFront(dialog.AWSSSOID)
		return nil
	}
	if command == "" {
		return nil
	}
	dlg, cmd := dialog.NewAWSSSO(m.com, command)
	if url != "" {
		dlg.SetURL(url)
	}
	m.dialog.OpenDialogWithGrace(dlg)
	return cmd
}

// handleAWSSSOAuthResult finishes the AWS SSO dialog once the refresh command
// exits: it closes on success or shows the error so the user can dismiss it.
func (m *UI) handleAWSSSOAuthResult(errMsg string) tea.Cmd {
	existing := m.dialog.Dialog(dialog.AWSSSOID)
	if existing == nil {
		return nil
	}
	awsDlg, ok := existing.(*dialog.AWSSSO)
	if !ok {
		return nil
	}
	if errMsg == "" {
		// Success: the turn retries transparently, so no need to linger.
		m.dialog.CloseDialog(dialog.AWSSSOID)
		return nil
	}
	awsDlg.Finish(errMsg)
	return nil
}

// newSession clears the current session state and prepares for a new session.
// The actual session creation happens when the user sends their first message.
// Returns a command to reload prompt history.
func (m *UI) newSession() tea.Cmd {
	if !m.hasSession() {
		return nil
	}

	planCmd := m.resetPlanModeState()
	m.turnOutcome = ""
	// A load still in flight must not bring the session back.
	m.abandonSessionLoad()
	m.session = nil
	m.clearInspectState()
	m.inspectPending = nil
	m.sidebarOffset = 0
	m.sessionFiles = nil
	m.sessionFileReads = nil
	m.resetMentionTracking()
	m.setState(uiLanding, uiFocusEditor)
	m.textarea.Focus()
	m.chat.Blur()
	m.chat.ClearMessages()
	m.pillsExpanded = false
	m.pillsAutoExpanded = false
	m.promptQueue.Reset()
	m.promptQueueCheckedAt = time.Now()
	m.invalidateBusyCaches()
	m.invalidatePromptQueue()
	m.pillsView = ""
	m.historyReset()
	agenttools.ResetCache()
	return tea.Batch(
		planCmd,
		func() tea.Msg {
			m.com.Workspace.LSPStopAll(context.Background())
			return nil
		},
		m.loadPromptHistory(),
		m.reportCurrentSession(""),
	)
}

// checkBangModeAfterPaste engages bang mode when pasted text starts with
// optional whitespace followed by "!". It strips the prefix and adjusts
// the cursor, mirroring the keypress bang-mode entry logic.
func (m *UI) checkBangModeAfterPaste() {
	if m.bangMode {
		return
	}
	val := m.textarea.Value()
	trimmed := strings.TrimLeftFunc(val, unicode.IsSpace)
	if !strings.HasPrefix(trimmed, "!") {
		return
	}
	m.bangMode = true
	m.bangWasEmpty = true
	stripped := trimmed[1:]
	m.textarea.SetValue(stripped)
	col := m.textarea.Column()
	m.textarea.SetCursorColumn(max(0, col-(len(val)-len(stripped))))
	m.setEditorPrompt(m.permModeCached())
}

// handlePasteMsg handles a paste message.
func (m *UI) handlePasteMsg(msg tea.PasteMsg) tea.Cmd {
	// Normalize \r\n before the textarea sanitizer sees it.
	msg.Content = strings.ReplaceAll(msg.Content, "\r\n", "\n")

	if m.dialog.HasDialogs() {
		return m.handleDialogMsg(msg)
	}

	if m.focus != uiFocusEditor {
		return nil
	}

	// When the pasted content is strictly empty, the clipboard likely holds
	// a non-text format (e.g. an image copied from Preview on macOS). On
	// macOS, terminal emulators intercept CMD+V and send the clipboard's
	// text via bracketed paste; if the clipboard has an image instead of
	// text, the resulting PasteMsg is empty. Fall back to reading image data
	// from the native clipboard so the paste is not silently swallowed.
	// (GitHub issue #197)
	//
	// The check is a strict == "" rather than TrimSpace: the #197 repro
	// produces a strictly empty message, and trimming would also swallow
	// genuine whitespace-only pastes (silently dropping them when no image is
	// found). Mirroring the key-bound path (ui.go:2476-2480), the fallback is
	// gated to image-capable models so a text-only model doesn't attach an
	// image chip that preparePrompt then silently drops at send time.
	if msg.Content == "" {
		if m.currentModelSupportsImages() {
			return m.pasteImageFromClipboard
		}
		// An empty paste on an image-incapable model means the clipboard
		// holds something the model can't use (most commonly an image) or
		// nothing at all; either way the paste would otherwise vanish with
		// zero feedback, which made #197 undiagnosable from the UX. Warn
		// instead of returning nil so the user knows why nothing landed.
		return util.ReportWarn(fmt.Sprintf("Paste ignored: %s doesn't support images", m.currentModelName()))
	}

	if hasPasteExceededThreshold(msg) {
		return func() tea.Msg {
			content := []byte(msg.Content)
			if int64(len(content)) > common.MaxAttachmentSize {
				return util.ReportWarn("Paste is too big (>5mb)")
			}
			name := fmt.Sprintf("paste_%d.txt", m.pasteIdx())
			mimeType, ok := common.SniffAttachmentMIME(content)
			if !ok {
				return util.ReportWarn(fmt.Sprintf("Paste looks binary (%s), not attaching", mimeType))
			}
			return message.Attachment{
				FileName: name,
				FilePath: name,
				MimeType: mimeType,
				Content:  content,
			}
		}
	}

	// Attempt to parse pasted content as file paths. If possible to parse,
	// all files exist and are valid, add as attachments.
	// Otherwise, paste as text.
	paths := fsext.ParsePastedFiles(msg.Content)
	allExistsAndValid := func() bool {
		if len(paths) == 0 {
			return false
		}
		for _, path := range paths {
			if _, err := os.Stat(path); os.IsNotExist(err) {
				return false
			}

			if !common.IsAllowedAttachmentType(path) {
				return false
			}
		}
		return true
	}
	if !allExistsAndValid() {
		prevHeight := m.textarea.Height()
		cmd := m.updateTextareaWithPrevHeight(msg, prevHeight)
		m.checkBangModeAfterPaste()
		return cmd
	}
	if !m.currentModelSupportsImages() && slices.ContainsFunc(paths, common.IsImagePath) {
		return util.ReportWarn("The current model does not support image attachments")
	}
	if !m.currentModelSupportsAudio() && slices.ContainsFunc(paths, common.IsAudioPath) {
		return util.ReportWarn("The current model does not support audio attachments")
	}

	var cmds []tea.Cmd
	for _, path := range paths {
		cmds = append(cmds, m.handleFilePathPaste(path))
	}
	return tea.Batch(cmds...)
}

func hasPasteExceededThreshold(msg tea.PasteMsg) bool {
	var (
		lineCount = 0
		colCount  = 0
	)
	for line := range strings.SplitSeq(msg.Content, "\n") {
		lineCount++
		colCount = max(colCount, len(line))

		if lineCount > pasteLinesThreshold || colCount > pasteColsThreshold {
			return true
		}
	}
	return false
}

// handleFilePathPaste handles a pasted file path.
func (m *UI) handleFilePathPaste(path string) tea.Cmd {
	return func() tea.Msg {
		fileInfo, err := os.Stat(path)
		if err != nil {
			return util.ReportError(err)
		}
		if fileInfo.IsDir() {
			return util.ReportWarn("Cannot attach a directory")
		}
		if fileInfo.Size() > common.MaxAttachmentSize {
			return util.ReportWarn("File is too big (>5mb)")
		}

		content, err := os.ReadFile(path)
		if err != nil {
			return util.ReportError(err)
		}

		fileName := filepath.Base(path)
		mimeType, ok := common.SniffAttachmentMIME(content)
		if !ok {
			// Allowed by extension but the content sniffs as binary —
			// attaching would inline byte soup or send a file part
			// providers reject.
			return util.ReportWarn(fmt.Sprintf("%s looks binary (%s), not attaching", fileName, mimeType))
		}
		return message.Attachment{
			FilePath: path,
			FileName: fileName,
			MimeType: mimeType,
			Content:  content,
		}
	}
}

// pasteImageFromClipboard reads image data from the system clipboard and
// creates an attachment. If no image data is found, it falls back to
// interpreting clipboard text as a file path.
func (m *UI) pasteImageFromClipboard() tea.Msg {
	if !m.currentModelSupportsImages() {
		return util.NewWarnMsg("The current model does not support image attachments")
	}
	imageData, err := clipboard.Read(clipboard.FormatImage)
	if int64(len(imageData)) > common.MaxAttachmentSize {
		return util.InfoMsg{
			Type: util.InfoTypeError,
			Msg:  "File too large, max 5MB",
		}
	}
	name := fmt.Sprintf("paste_%d.png", m.pasteIdx())
	if err == nil {
		return message.Attachment{
			FilePath: name,
			FileName: name,
			MimeType: mimeOf(imageData),
			Content:  imageData,
		}
	}

	textData, textErr := clipboard.Read(clipboard.FormatText)
	if textErr != nil || len(textData) == 0 {
		return nil // Clipboard is empty or does not contain an image
	}

	path := strings.TrimSpace(string(textData))
	path = strings.ReplaceAll(path, "\\ ", " ")
	if _, statErr := os.Stat(path); statErr != nil {
		return nil // Clipboard does not contain an image or valid file path
	}

	if !common.IsAllowedAttachmentType(path) {
		return util.NewInfoMsg("File type is not supported")
	}

	// Same pipeline as pasting a path into the terminal: stat, size cap,
	// and the binary-content sniff. Duplicating it here previously let a
	// binary file attach through the PasteImage key that the terminal
	// paste path would have rejected.
	return m.handleFilePathPaste(path)()
}

var pasteRE = regexp.MustCompile(`paste_(\d+).txt`)

func (m *UI) pasteIdx() int {
	result := 0
	for _, at := range m.attachments.List() {
		found := pasteRE.FindStringSubmatch(at.FileName)
		if len(found) == 0 {
			continue
		}
		idx, err := strconv.Atoi(found[1])
		if err == nil {
			result = max(result, idx)
		}
	}
	return result + 1
}

// drawSessionDetails draws the session details in compact mode.
func (m *UI) drawSessionDetails(scr uv.Screen, area uv.Rectangle) {
	if m.session == nil {
		return
	}

	s := m.com.Styles

	width := area.Dx() - s.CompactDetails.View.GetHorizontalFrameSize()
	height := area.Dy() - s.CompactDetails.View.GetVerticalFrameSize()

	title := s.CompactDetails.Title.Width(width).MaxHeight(2).Render(m.session.Title)
	version := s.CompactDetails.Version.Width(width).AlignHorizontal(lipgloss.Right).Render(version.Version)

	// Spacers go first when the terminal is short, so the sections keep
	// as many rows as possible. The sections normally leave a spare row
	// so the panel stops short of the editor; a short terminal spends it
	// on an item too.
	detailsHeader := lipgloss.JoinVertical(lipgloss.Left, title, "", m.modelInfo(width), "")
	remainingHeight := height - lipgloss.Height(detailsHeader) - lipgloss.Height(version)
	sectionChrome := 3 // section title, spacing and the spare row
	if remainingHeight < 3 {
		detailsHeader = lipgloss.JoinVertical(lipgloss.Left, title, m.modelInfo(width))
		remainingHeight = height - lipgloss.Height(detailsHeader) - lipgloss.Height(version)
		sectionChrome = 2
	}

	const maxSectionWidth = 50
	// Subagents take the leading column when any exist, since a running
	// subagent is the one thing here that changes while you watch.
	subAgents := m.subAgentStatuses()
	columns := 4
	if len(subAgents) > 0 {
		columns++
	}
	sectionWidth := max(1, min(maxSectionWidth, (width-(columns-1))/columns)) // one space between columns
	maxItemsPerSection := remainingHeight - sectionChrome

	var sections string
	if maxItemsPerSection >= 1 {
		lspSection := m.lspInfo(sectionWidth, maxItemsPerSection, false)
		mcpSection := m.mcpInfo(sectionWidth, maxItemsPerSection, false)
		skillsSection := m.skillsInfo(sectionWidth, maxItemsPerSection, false)
		filesSection := m.filesInfo(m.com.Workspace.WorkingDir(), sectionWidth, maxItemsPerSection, false)
		sections = lipgloss.JoinHorizontal(lipgloss.Top, filesSection, " ", lspSection, " ", mcpSection, " ", skillsSection)
		if len(subAgents) > 0 {
			sections = lipgloss.JoinHorizontal(lipgloss.Top, m.subAgentsInfo(subAgents, sectionWidth, maxItemsPerSection, false), " ", sections)
		}
		sections = lipgloss.NewStyle().MaxWidth(width).MaxHeight(remainingHeight).Render(sections)
	}
	body := []string{detailsHeader, version}
	if sections != "" {
		body = []string{detailsHeader, sections, version}
	}
	uv.NewStyledString(
		s.CompactDetails.View.
			Width(area.Dx()).
			Render(lipgloss.JoinVertical(lipgloss.Left, body...)),
	).Draw(scr, area)
}

func (m *UI) runMCPPrompt(clientID, promptID string, arguments map[string]string) tea.Cmd {
	load := func() tea.Msg {
		prompt, err := m.com.Workspace.GetMCPPrompt(clientID, promptID, arguments)
		if err != nil {
			// TODO: make this better
			return util.ReportError(err)()
		}

		if prompt == "" {
			return nil
		}
		return sendMessageMsg{
			Content: prompt,
		}
	}

	var cmds []tea.Cmd
	if cmd := m.dialog.StartLoading(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	cmds = append(cmds, load, func() tea.Msg {
		return closeDialogMsg{}
	})

	return tea.Sequence(cmds...)
}

// handleStateChanged reacts to an MCP state change: the memoized sidebar
// states refresh off-thread (an authoritative re-fetch rather than the event
// payload, so a missed field cannot drift), the coordinator rebuilds to pick
// up newly registered tools, and the MCP prompts reload.
func (m *UI) handleStateChanged() []tea.Cmd {
	return []tea.Cmd{
		m.requestMCPRefresh(),
		m.updateAgentModelCmd(func() tea.Msg {
			m.com.Workspace.UpdateAgentModel(context.Background())
			return nil
		}),
		m.loadMCPrompts,
	}
}

func handleMCPPromptsEvent(ws workspace.Workspace, name string) tea.Cmd {
	return func() tea.Msg {
		ws.MCPRefreshPrompts(context.Background(), name)
		return nil
	}
}

func handleMCPToolsEvent(ws workspace.Workspace, name string) tea.Cmd {
	return func() tea.Msg {
		ws.RefreshMCPTools(context.Background(), name)
		return nil
	}
}

func handleMCPResourcesEvent(ws workspace.Workspace, name string) tea.Cmd {
	return func() tea.Msg {
		ws.MCPRefreshResources(context.Background(), name)
		return nil
	}
}

func (m *UI) copyChatHighlight() tea.Cmd {
	text := m.chat.HighlightContent()
	return common.CopyToClipboardWithCallback(
		text,
		"Selected text copied to clipboard",
		func() tea.Msg {
			m.chat.ClearMouse()
			return nil
		},
	)
}

func (m *UI) enableDockerMCP() tea.Msg {
	ctx := context.Background()
	if err := m.com.Workspace.EnableDockerMCP(ctx); err != nil {
		return util.ReportError(err)()
	}

	return util.NewInfoMsg("Docker MCP enabled and started successfully")
}

func (m *UI) disableDockerMCP() tea.Msg {
	if err := m.com.Workspace.DisableDockerMCP(); err != nil {
		return util.ReportError(err)()
	}

	return util.NewInfoMsg("Docker MCP disabled successfully")
}

// toggleSkill enables or disables a skill by name, persisting the change
// to config and reloading skills so the change takes effect immediately.
func (m *UI) toggleSkill(skillName string) tea.Cmd {
	if skillName == "" {
		// Never persist an empty name to disabled_skills. Broken skill
		// files produce states with no name; toggling them is meaningless.
		slog.Warn("Ignoring skill toggle with empty skill name")
		return nil
	}
	return func() tea.Msg {
		cfg := m.com.Config()
		if cfg == nil || cfg.Options == nil {
			return util.NewErrorMsg(fmt.Errorf("no config available"))
		}

		disabled := cfg.Options.DisabledSkills
		found := false
		var newList []string
		for _, name := range disabled {
			if name == skillName {
				found = true
				continue
			}
			newList = append(newList, name)
		}

		action := "enabled"
		if !found {
			newList = append(newList, skillName)
			action = "disabled"
		}

		if err := m.com.Workspace.SetConfigField(config.ScopeGlobal, "options.disabled_skills", newList); err != nil {
			return util.ReportError(err)()
		}

		// Reload skills so the change takes effect immediately.
		if err := m.com.Workspace.ReloadSkills(); err != nil {
			return util.ReportError(err)()
		}

		return skillsRefreshedMsg{info: fmt.Sprintf("Skill %q %s", skillName, action)}
	}
}

// renderLogo renders the Crush logo with the given styles and dimensions.
func renderLogo(t *styles.Styles, compact, hyper bool, width int, appName string) string {
	return logo.Render(t.Logo.GradCanvas, version.Version, compact, logo.Opts{
		FieldColor:   t.Logo.FieldColor,
		TitleColorA:  t.Logo.TitleColorA,
		TitleColorB:  t.Logo.TitleColorB,
		CharmColor:   t.Logo.CharmColor,
		VersionColor: t.Logo.VersionColor,
		Width:        width,
		Hyper:        hyper,
		Name:         appName,
	})
}

// markDispatchRunning puts the dispatch item for this label back into its
// working state after its subagent was reopened with a follow-up. A label
// can be reused, and only its latest dispatch is the one reopened.
func (m *UI) markDispatchRunning(label string) {
	if label == "" {
		return
	}
	for i := m.chat.Len() - 1; i >= 0; i-- {
		item, ok := m.chat.MessageItemAt(i).(*chat.AgentToolMessageItem)
		if ok && item.DispatchLabel() == label {
			item.MarkDispatchRunning()
			break
		}
	}
	m.animClock.frozen = false
}

// markDispatchReported stops the spinner on the agent_dispatch item that
// launched the subagent with this label.
func (m *UI) markDispatchReported(label string) {
	if label == "" {
		return
	}
	for i := range m.chat.Len() {
		item, ok := m.chat.MessageItemAt(i).(*chat.AgentToolMessageItem)
		if ok && item.DispatchLabel() == label {
			item.MarkDispatchReported()
		}
	}
}
