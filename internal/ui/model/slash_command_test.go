package model

import (
	"context"
	"testing"
	"time"

	mcptools "github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/history"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/scheduler"
	"github.com/charmbracelet/crush/internal/skills"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/textarea"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/attachments"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/workspace"
)

// slashCommandWorkspace is a minimal workspace stub for slash command tests.
type slashCommandWorkspace struct {
	workspace.Workspace
	ready    bool
	busy     map[string]bool
	summErr  error
	summCall string
}

func (w *slashCommandWorkspace) AgentIsReady() bool { return w.ready }

// ListAgentTasks reports no dispatched agents: the slash-command stub has
// no agent surface (#313's completion source stays empty in these tests).
func (w *slashCommandWorkspace) ListAgentTasks(sessionID string) []workspace.AgentTask {
	return nil
}

func (w *slashCommandWorkspace) AgentIsBusy() bool {
	for _, b := range w.busy {
		if b {
			return true
		}
	}
	return false
}

func (w *slashCommandWorkspace) AgentIsSessionBusy(sessionID string) bool {
	return w.busy[sessionID]
}

func (w *slashCommandWorkspace) Config() *config.Config { return nil }

func (w *slashCommandWorkspace) AgentSummarize(_ context.Context, sessionID string) error {
	w.summCall = sessionID
	return w.summErr
}

func (w *slashCommandWorkspace) PermissionSkipRequests() bool { return false }

func (w *slashCommandWorkspace) CreateSession(context.Context, string) (session.Session, error) {
	return session.Session{}, nil
}

func newSlashCommandUI(ws *slashCommandWorkspace) *UI {
	com := common.DefaultCommon(ws)
	return &UI{
		com:      com,
		status:   NewStatus(com, nil),
		chat:     NewChat(com, config.ScrollbarDefault),
		textarea: textarea.New(),
		state:    uiChat,
		focus:    uiFocusEditor,
		width:    140,
		height:   45,
	}
}

// TestSlashCommandNotMatched verifies that non-slash input returns false so
// normal message processing continues.
func TestSlashCommandNotMatched(t *testing.T) {
	t.Parallel()

	m := newSlashCommandUI(&slashCommandWorkspace{ready: true})
	m.session = &session.Session{ID: "s1"}

	cases := []string{"hello", "/unknown", "  /clear extra", "/compact now", ""}
	for _, tc := range cases {
		_, ok := m.handleSlashCommand(tc)
		if ok {
			t.Fatalf("handleSlashCommand(%q) should not match", tc)
		}
	}
}

// TestSlashClearStartsNewSession verifies /clear resets to landing state.
func TestSlashClearStartsNewSession(t *testing.T) {
	t.Parallel()

	m := newSlashCommandUI(&slashCommandWorkspace{ready: true})
	m.session = &session.Session{ID: "s1"}

	_, ok := m.handleSlashCommand("/clear")
	if !ok {
		t.Fatal("handleSlashCommand(/clear) should match")
	}
	if m.session != nil {
		t.Fatal("expected session to be nil after /clear")
	}
	if m.state != uiLanding {
		t.Fatal("expected state to be uiLanding after /clear")
	}
}

// TestSlashClearBlockedWhenAgentBusy verifies /clear warns when busy, keeps
// the session, and still resets the prompt history.
func TestSlashClearBlockedWhenAgentBusy(t *testing.T) {
	t.Parallel()

	m := newSlashCommandUI(&slashCommandWorkspace{ready: true, busy: map[string]bool{"s1": true}})
	m.session = &session.Session{ID: "s1"}
	// The gate is a pure cache read of the session-scoped busy state
	// (workspace probes happen off-thread); seed it the way a refresh would.
	m.probedSession, m.probedSessionBusy = "s1", true
	m.promptHistory.index = 3
	m.promptHistory.draft = "wip"

	_, ok := m.handleSlashCommand("/clear")
	if !ok {
		t.Fatal("handleSlashCommand(/clear) should still match when busy")
	}
	if m.session == nil {
		t.Fatal("session should not be cleared when agent is busy")
	}
	if m.promptHistory.index != -1 || m.promptHistory.draft != "" {
		t.Fatalf("prompt history not reset on busy /clear: index=%d draft=%q", m.promptHistory.index, m.promptHistory.draft)
	}
}

// TestSlashClearNotBlockedByOtherSessionBusy verifies the busy gate is
// session-scoped: agent activity in a different session must not block
// /clear for the session the user is viewing.
func TestSlashClearNotBlockedByOtherSessionBusy(t *testing.T) {
	t.Parallel()

	m := newSlashCommandUI(&slashCommandWorkspace{ready: true, busy: map[string]bool{"other": true}})
	m.session = &session.Session{ID: "s1"}
	// A busy value cached for a DIFFERENT session must not gate this one.
	m.probedSession, m.probedSessionBusy = "other", true

	_, ok := m.handleSlashCommand("/clear")
	if !ok {
		t.Fatal("handleSlashCommand(/clear) should match")
	}
	if m.session != nil {
		t.Fatal("busy state of another session must not block /clear")
	}
	if m.state != uiLanding {
		t.Fatal("expected state to be uiLanding after /clear")
	}
}

// TestSlashClearNoSessionResetsHistory verifies /clear with no active session
// is a no-op for session state but still resets the prompt history/draft —
// newSession early-returns without resetting, so /clear handles it directly.
func TestSlashClearNoSessionResetsHistory(t *testing.T) {
	t.Parallel()

	m := newSlashCommandUI(&slashCommandWorkspace{ready: true})
	m.promptHistory.index = 3
	m.promptHistory.draft = "wip"

	cmd, ok := m.handleSlashCommand("/clear")
	if !ok {
		t.Fatal("handleSlashCommand(/clear) should match without a session")
	}
	if cmd != nil {
		t.Fatal("expected no command when there is no session to clear")
	}
	if m.promptHistory.index != -1 || m.promptHistory.draft != "" {
		t.Fatalf("prompt history not reset on no-session /clear: index=%d draft=%q", m.promptHistory.index, m.promptHistory.draft)
	}
}

// TestSlashCompactTriggersSummarize verifies /compact calls AgentSummarize.
func TestSlashCompactTriggersSummarize(t *testing.T) {
	t.Parallel()

	ws := &slashCommandWorkspace{ready: true}
	m := newSlashCommandUI(ws)
	m.session = &session.Session{ID: "s1"}

	cmd, ok := m.handleSlashCommand("/compact")
	if !ok {
		t.Fatal("handleSlashCommand(/compact) should match")
	}
	if cmd == nil {
		t.Fatal("expected a command to be returned")
	}
	cmd()
	if ws.summCall != "s1" {
		t.Fatalf("expected AgentSummarize called with s1, got %q", ws.summCall)
	}
}

// TestSlashCompactNoSession verifies /compact is a no-op without a session.
func TestSlashCompactNoSession(t *testing.T) {
	t.Parallel()

	m := newSlashCommandUI(&slashCommandWorkspace{ready: true})

	_, ok := m.handleSlashCommand("/compact")
	if !ok {
		t.Fatal("handleSlashCommand(/compact) should still match without session")
	}
}

// TestSlashCompactNotBlockedByOtherSessionBusy verifies the busy gate is
// session-scoped: agent activity in a different session must not block
// /compact for the session the user is viewing.
func TestSlashCompactNotBlockedByOtherSessionBusy(t *testing.T) {
	t.Parallel()

	ws := &slashCommandWorkspace{ready: true, busy: map[string]bool{"other": true}}
	m := newSlashCommandUI(ws)
	m.session = &session.Session{ID: "s1"}
	// A busy value cached for a DIFFERENT session must not gate this one.
	m.probedSession, m.probedSessionBusy = "other", true

	cmd, ok := m.handleSlashCommand("/compact")
	if !ok {
		t.Fatal("handleSlashCommand(/compact) should match")
	}
	if cmd == nil {
		t.Fatal("expected a summarize command despite another session being busy")
	}
	cmd()
	if ws.summCall != "s1" {
		t.Fatalf("expected AgentSummarize called with s1, got %q", ws.summCall)
	}
}

// TestNewSessionKeyNotBlockedByOtherSessionBusy verifies the ctrl+n
// new-session gate is session-scoped like /clear (both run newSession):
// agent activity in a different session must not block it.
func TestNewSessionKeyNotBlockedByOtherSessionBusy(t *testing.T) {
	t.Parallel()

	m := newSlashCommandUI(&slashCommandWorkspace{ready: true, busy: map[string]bool{"other": true}})
	m.keyMap = DefaultKeyMap()
	m.dialog = dialog.NewOverlay()
	m.attachments = attachments.New(nil, attachments.Keymap{})
	m.session = &session.Session{ID: "s1"}
	// A busy value cached for a DIFFERENT session must not gate this one.
	m.probedSession, m.probedSessionBusy = "other", true

	m.handleKeyPressMsg(tea.KeyPressMsg{Code: 'n', Mod: tea.ModCtrl})

	if m.session != nil {
		t.Fatal("busy state of another session must not block ctrl+n new session")
	}
	if m.state != uiLanding {
		t.Fatal("expected state to be uiLanding after new session")
	}
}

// TestBangModeWinsOverSlashCommands verifies that in bang (!) shell mode a
// command that is literally "/clear" is executed in the shell instead of
// being hijacked by the slash-command handler.
func TestBangModeWinsOverSlashCommands(t *testing.T) {
	t.Parallel()

	m := newSlashCommandUI(&slashCommandWorkspace{ready: true})
	m.keyMap = DefaultKeyMap()
	m.dialog = dialog.NewOverlay()
	m.attachments = attachments.New(nil, attachments.Keymap{})
	m.bangMode = true
	m.textarea.SetValue("/clear")

	m.handleKeyPressMsg(tea.KeyPressMsg{Code: tea.KeyEnter})

	if m.bangMode {
		t.Fatal("bang mode should be consumed by Enter")
	}
	if m.pendingBangCommand != "/clear" {
		t.Fatalf("bang-mode input should run as a shell command, got pending %q", m.pendingBangCommand)
	}
}

// TestSlashCompactBlockedWhenAgentBusy verifies /compact warns when busy and
// does not call AgentSummarize even if the returned cmd is executed.
func TestSlashCompactBlockedWhenAgentBusy(t *testing.T) {
	t.Parallel()

	ws := &slashCommandWorkspace{ready: true, busy: map[string]bool{"s1": true}}
	m := newSlashCommandUI(ws)
	m.session = &session.Session{ID: "s1"}
	// The gate is a pure cache read of the session-scoped busy state
	// (workspace probes happen off-thread); seed it the way a refresh would.
	m.probedSession, m.probedSessionBusy = "s1", true

	cmd, ok := m.handleSlashCommand("/compact")
	if !ok {
		t.Fatal("handleSlashCommand(/compact) should still match when busy")
	}
	if cmd != nil {
		cmd()
	}
	if ws.summCall != "" {
		t.Fatal("AgentSummarize should not be called when agent is busy")
	}
}

// Workspace methods these tests never drive, stubbed so the fake keeps
// satisfying the interface as it grows.
func (w *slashCommandWorkspace) GetSession(_ context.Context, _ string) (session.Session, error) {
	return session.Session{}, nil
}

func (w *slashCommandWorkspace) ListSessions(_ context.Context) ([]session.Session, error) {
	return nil, nil
}

func (w *slashCommandWorkspace) ListChildSessions(_ context.Context, _ string) ([]session.Session, error) {
	return nil, nil
}

func (w *slashCommandWorkspace) ListAllChildSessions(_ context.Context) ([]session.Session, error) {
	return nil, nil
}

func (w *slashCommandWorkspace) SaveSession(_ context.Context, _ session.Session) (session.Session, error) {
	return session.Session{}, nil
}

func (w *slashCommandWorkspace) SetSessionChannel(_ context.Context, _ string, _ string) (session.Session, error) {
	return session.Session{}, nil
}
func (w *slashCommandWorkspace) DeleteSession(_ context.Context, _ string) error    { return nil }
func (w *slashCommandWorkspace) CreateAgentToolSessionID(_ string, _ string) string { return "" }
func (w *slashCommandWorkspace) ParseAgentToolSessionID(_ string) (string, string, bool) {
	return "", "", false
}
func (w *slashCommandWorkspace) SetCurrentSession(_ context.Context, _ string) error { return nil }
func (w *slashCommandWorkspace) ListMessages(_ context.Context, _ string) ([]message.Message, error) {
	return nil, nil
}

func (w *slashCommandWorkspace) ListUserMessages(_ context.Context, _ string) ([]message.Message, error) {
	return nil, nil
}

func (w *slashCommandWorkspace) ListAllUserMessages(_ context.Context) ([]message.Message, error) {
	return nil, nil
}
func (w *slashCommandWorkspace) RoutesChannelEvents() bool { return false }
func (w *slashCommandWorkspace) AgentRun(_ context.Context, _ string, _ string, _ ...message.Attachment) error {
	return nil
}

func (w *slashCommandWorkspace) AgentRunChannel(_ context.Context, _ string, _ string, _ string, _ ...message.Attachment) error {
	return nil
}

func (w *slashCommandWorkspace) AgentRunShellCommand(_ context.Context, _ string, _ string, _ int, _ func(string), _ bool) (proto.ShellCommandResponse, error) {
	return proto.ShellCommandResponse{}, nil
}

func (w *slashCommandWorkspace) AgentModel() workspace.AgentModel             { return workspace.AgentModel{} }
func (w *slashCommandWorkspace) AgentReadyErr() error                         { return nil }
func (w *slashCommandWorkspace) AgentQueuedPrompts(_ string) int              { return 0 }
func (w *slashCommandWorkspace) AgentQueuedPromptsList(_ string) []string     { return nil }
func (w *slashCommandWorkspace) AgentRunningBackgroundJobs(_ string) int      { return 0 }
func (w *slashCommandWorkspace) AgentListCronTasks(_ string) []scheduler.Task { return nil }
func (w *slashCommandWorkspace) AgentSetMain(_ string) error                  { return nil }
func (w *slashCommandWorkspace) UpdateAgentModel(_ context.Context) error     { return nil }
func (w *slashCommandWorkspace) SetSessionModel(_ context.Context, _ string, _ config.SelectedModel) error {
	return nil
}

func (w *slashCommandWorkspace) AgentSessionStatus(_ string) (bool, workspace.AgentModel) {
	return false, workspace.AgentModel{}
}
func (w *slashCommandWorkspace) InitCoderAgent(_ context.Context) error               { return nil }
func (w *slashCommandWorkspace) InitCoderAgentNonInteractive(_ context.Context) error { return nil }
func (w *slashCommandWorkspace) GetDefaultSmallModel(_ string) config.SelectedModel {
	return config.SelectedModel{}
}

func (w *slashCommandWorkspace) PermissionGrant(_ permission.PermissionRequest) bool { return false }

func (w *slashCommandWorkspace) PermissionGrantPersistent(_ permission.PermissionRequest) bool {
	return false
}
func (w *slashCommandWorkspace) PermissionDeny(_ permission.PermissionRequest) bool { return false }
func (w *slashCommandWorkspace) PermissionMode() permission.PermissionMode {
	return permission.PermissionModeNormal
}

func (w *slashCommandWorkspace) HostContext(_ context.Context) (proto.HostContext, error) {
	return proto.HostContext{}, nil
}
func (w *slashCommandWorkspace) QuestionAnswer(_ string, _ []question.Answer) bool { return false }
func (w *slashCommandWorkspace) QuestionCancel(_ string) bool                      { return false }
func (w *slashCommandWorkspace) PinentryRespond(_ string, _ string) bool           { return false }
func (w *slashCommandWorkspace) PinentryCancel(_ string) bool                      { return false }
func (w *slashCommandWorkspace) SSHRespond(_ string, _ string) bool                { return false }
func (w *slashCommandWorkspace) SSHCancel(_ string) bool                           { return false }
func (w *slashCommandWorkspace) FileTrackerLastReadTime(_ context.Context, _ string, _ string) time.Time {
	return time.Time{}
}

func (w *slashCommandWorkspace) FileTrackerListReadFiles(_ context.Context, _ string) ([]string, error) {
	return nil, nil
}

func (w *slashCommandWorkspace) ListSessionHistory(_ context.Context, _ string) ([]history.File, error) {
	return nil, nil
}

func (w *slashCommandWorkspace) AgentTask(_ string) (workspace.AgentTask, bool) {
	return workspace.AgentTask{}, false
}

func (w *slashCommandWorkspace) AgentTaskByHandle(_ string, _ string) (workspace.AgentTask, bool) {
	return workspace.AgentTask{}, false
}

func (w *slashCommandWorkspace) SendAgentMessage(_ context.Context, _ string, _ string, _ string, _ []message.Attachment) error {
	return nil
}
func (w *slashCommandWorkspace) CancelAgentTask(_ context.Context, _ string) error { return nil }
func (w *slashCommandWorkspace) LSPGetStates() map[string]workspace.LSPClientInfo {
	return map[string]workspace.LSPClientInfo{}
}

func (w *slashCommandWorkspace) LSPGetDiagnosticCounts(_ string) lsp.DiagnosticCounts {
	return lsp.DiagnosticCounts{}
}
func (w *slashCommandWorkspace) ShouldOnboard() bool                         { return false }
func (w *slashCommandWorkspace) WorkingDir() string                          { return "" }
func (w *slashCommandWorkspace) GitBranch(_ context.Context) (string, error) { return "", nil }
func (w *slashCommandWorkspace) Resolver() config.VariableResolver           { return nil }
func (w *slashCommandWorkspace) LoadDiagnostics() []config.LoadDiagnostic    { return nil }
func (w *slashCommandWorkspace) UpdatePreferredModel(_ config.Scope, _ config.SelectedModelType, _ config.SelectedModel) error {
	return nil
}

func (w *slashCommandWorkspace) SetCompactMode(_ config.Scope, _ bool) error { return nil }

func (w *slashCommandWorkspace) SetProviderAPIKey(_ config.Scope, _ string, _ any) error { return nil }

func (w *slashCommandWorkspace) SetConfigField(_ config.Scope, _ string, _ any) error { return nil }

func (w *slashCommandWorkspace) SetConfigFields(_ config.Scope, _ map[string]any) error { return nil }

func (w *slashCommandWorkspace) RemoveConfigField(_ config.Scope, _ string) error { return nil }

func (w *slashCommandWorkspace) ImportCopilot() (*oauth.Token, bool) { return nil, false }

func (w *slashCommandWorkspace) RefreshOAuthToken(_ context.Context, _ config.Scope, _ string) error {
	return nil
}
func (w *slashCommandWorkspace) ProjectNeedsInitialization() (bool, error) { return false, nil }
func (w *slashCommandWorkspace) MarkProjectInitialized() error             { return nil }
func (w *slashCommandWorkspace) InitializePrompt() (string, error)         { return "", nil }
func (w *slashCommandWorkspace) ListSkills(_ context.Context) ([]skills.CatalogEntry, error) {
	return nil, nil
}

func (w *slashCommandWorkspace) ReadSkill(_ context.Context, _ string) ([]byte, skills.SkillReadResult, error) {
	return nil, skills.SkillReadResult{}, nil
}
func (w *slashCommandWorkspace) ReloadSkills() error                                 { return nil }
func (w *slashCommandWorkspace) ReloadModelDiscovery(_ context.Context) (int, error) { return 0, nil }
func (w *slashCommandWorkspace) GetSkillStates() []*skills.SkillState                { return nil }
func (w *slashCommandWorkspace) MCPGetStates() map[string]mcptools.ClientInfo {
	return map[string]mcptools.ClientInfo{}
}

func (w *slashCommandWorkspace) ReadMCPResource(_ context.Context, _ string, _ string) ([]workspace.MCPResourceContents, error) {
	return nil, nil
}

func (w *slashCommandWorkspace) ListMCPPrompts(_ context.Context) ([]commands.MCPPrompt, error) {
	return nil, nil
}

func (w *slashCommandWorkspace) CallMCPTool(_ context.Context, _ string, _ string, _ map[string]any) (workspace.MCPToolCallResult, error) {
	return workspace.MCPToolCallResult{}, nil
}

func (w *slashCommandWorkspace) GetMCPPrompt(_ string, _ string, _ map[string]string) (string, error) {
	return "", nil
}
func (w *slashCommandWorkspace) EnableDockerMCP(_ context.Context) error        { return nil }
func (w *slashCommandWorkspace) DisableDockerMCP() error                        { return nil }
func (w *slashCommandWorkspace) MCPReconnect(_ context.Context, _ string) error { return nil }
func (w *slashCommandWorkspace) MCPServersDisabled(_ context.Context) ([]string, error) {
	return nil, nil
}

func (w *slashCommandWorkspace) MCPSetServerDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}

func (w *slashCommandWorkspace) MCPSetServerConfigDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}

func (w *slashCommandWorkspace) MCPServersEnabled(_ context.Context) ([]string, error) {
	return nil, nil
}
func (w *slashCommandWorkspace) MCPStartServer(_ context.Context, _ string) error   { return nil }
func (w *slashCommandWorkspace) MCPAuthenticate(_ context.Context, _ string) error  { return nil }
func (w *slashCommandWorkspace) MCPPendingAuth() []mcptools.PendingAuthServer       { return nil }
func (w *slashCommandWorkspace) MCPAuthURL(_ string) string                         { return "" }
func (w *slashCommandWorkspace) SkillsDisabled(_ context.Context) ([]string, error) { return nil, nil }

func (w *slashCommandWorkspace) SkillSetDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}

func (w *slashCommandWorkspace) SkillsEnabled(_ context.Context) ([]string, error) { return nil, nil }

func (w *slashCommandWorkspace) SkillSetConfigDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}
