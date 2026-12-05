package model

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/history"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/scheduler"
	"github.com/charmbracelet/crush/internal/skills"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/ui/textarea"

	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/charmbracelet/crush/internal/workspace"
)

// channelWorkspace is a workspace.Workspace stub that records the calls
// handleChannelMessage makes. Only the methods that path touches are
// implemented; the embedded interface panics on anything else, which keeps the
// stub honest about what the code under test depends on.
type channelWorkspace struct {
	workspace.Workspace
	ready        bool
	routesRemote bool
	createErr    error
	newSession   session.Session
	createCalls  int
	runCalls     []channelRun
	runErr       error
	channelErr   error
	channels     []string
}

type channelRun struct {
	channel   string
	sessionID string
	prompt    string
}

func (w *channelWorkspace) AgentIsReady() bool        { return w.ready }
func (w *channelWorkspace) RoutesChannelEvents() bool { return w.routesRemote }

func (w *channelWorkspace) CreateSession(context.Context, string) (session.Session, error) {
	w.createCalls++
	if w.createErr != nil {
		return session.Session{}, w.createErr
	}
	return w.newSession, nil
}

func (w *channelWorkspace) AgentRun(_ context.Context, sessionID, prompt string, _ ...message.Attachment) error {
	w.runCalls = append(w.runCalls, channelRun{sessionID: sessionID, prompt: prompt})
	return w.runErr
}

func (w *channelWorkspace) AgentRunChannel(_ context.Context, channel, sessionID, prompt string, _ ...message.Attachment) error {
	w.runCalls = append(w.runCalls, channelRun{channel: channel, sessionID: sessionID, prompt: prompt})
	return w.runErr
}

func (w *channelWorkspace) SetSessionChannel(_ context.Context, sessionID, channel string) (session.Session, error) {
	w.channels = append(w.channels, channel)
	if w.channelErr != nil {
		return session.Session{}, w.channelErr
	}
	return session.Session{ID: sessionID, Channel: channel}, nil
}

func (w *channelWorkspace) Config() *config.Config { return nil }

// newChannelUI builds a UI initialized enough that ensureSession's setState /
// layout path is safe to exercise.
func newChannelUI(ws *channelWorkspace) *UI {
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

func TestHandleChannelMessageExistingSession(t *testing.T) {
	t.Parallel()
	ws := &channelWorkspace{ready: true}
	m := newChannelUI(ws)
	m.session = &session.Session{ID: "sess-1"}

	cmd := m.handleChannelMessage(mcp.Event{Name: "s", ChannelMessage: "<channel source=\"s\">hi</channel>"})
	if cmd == nil {
		t.Fatal("expected a command for an active-session channel event")
	}
	// No session creation when one is already active.
	if ws.createCalls != 0 {
		t.Errorf("CreateSession calls = %d, want 0", ws.createCalls)
	}
	// Running the command drives the AgentRun injection.
	cmd()
	if len(ws.runCalls) != 1 {
		t.Fatalf("AgentRun calls = %d, want 1", len(ws.runCalls))
	}
	if ws.runCalls[0].channel != "s" {
		t.Errorf("AgentRun channel = %q, want s", ws.runCalls[0].channel)
	}
	if ws.runCalls[0].sessionID != "sess-1" {
		t.Errorf("AgentRun sessionID = %q, want sess-1", ws.runCalls[0].sessionID)
	}
	if ws.runCalls[0].prompt != "<channel source=\"s\">hi</channel>" {
		t.Errorf("AgentRun prompt = %q", ws.runCalls[0].prompt)
	}
}

func TestHandleChannelMessageCreatesSessionWhenNoneActive(t *testing.T) {
	t.Parallel()
	ws := &channelWorkspace{ready: true, newSession: session.Session{ID: "new-sess"}}
	m := newChannelUI(ws)
	// No active session: a pushed event must not be dropped.

	cmd := m.handleChannelMessage(mcp.Event{Name: "s", ChannelMessage: "<channel source=\"s\">hi</channel>"})
	if cmd == nil {
		t.Fatal("expected a command when auto-creating a session")
	}
	if ws.createCalls != 1 {
		t.Errorf("CreateSession calls = %d, want 1", ws.createCalls)
	}
	if !m.hasSession() || m.session.ID != "new-sess" {
		t.Fatalf("expected active session new-sess, got %+v", m.session)
	}
}

// TestHandleChannelMessageSkipsWhenServerRoutes verifies the client/server
// split: when the workspace routes channel events itself (ClientWorkspace),
// the TUI must not inject — the server injects exactly once and per-client
// injection would duplicate the turn.
func TestHandleChannelMessageSkipsWhenServerRoutes(t *testing.T) {
	t.Parallel()
	ws := &channelWorkspace{ready: true, routesRemote: true}
	m := newChannelUI(ws)
	m.session = &session.Session{ID: "sess-1"}

	if cmd := m.handleChannelMessage(mcp.Event{ChannelMessage: "<channel source=\"s\">hi</channel>"}); cmd != nil {
		t.Error("expected no command when the server owns channel routing")
	}
	if ws.createCalls != 0 || len(ws.runCalls) != 0 {
		t.Errorf("server-routed event must not create sessions or run the agent locally; got %d creates, %d runs", ws.createCalls, len(ws.runCalls))
	}
}

func TestHandleChannelMessageDropsWhenNotReadyOrEmpty(t *testing.T) {
	t.Parallel()

	t.Run("empty content", func(t *testing.T) {
		t.Parallel()
		ws := &channelWorkspace{ready: true}
		m := newChannelUI(ws)
		if cmd := m.handleChannelMessage(mcp.Event{ChannelMessage: ""}); cmd != nil {
			t.Error("empty channel message should be a no-op")
		}
		if ws.createCalls != 0 {
			t.Error("empty message should not create a session")
		}
	})

	t.Run("agent not ready", func(t *testing.T) {
		t.Parallel()
		ws := &channelWorkspace{ready: false}
		m := newChannelUI(ws)
		if cmd := m.handleChannelMessage(mcp.Event{ChannelMessage: "<channel source=\"s\">hi</channel>"}); cmd != nil {
			t.Error("event should be dropped when the agent is not ready")
		}
		if ws.createCalls != 0 {
			t.Error("not-ready event should not create a session")
		}
	})
}

// channelErrorMsgs returns the error InfoMsgs among msgs.
func channelErrorMsgs(msgs []tea.Msg) []util.InfoMsg {
	var out []util.InfoMsg
	for _, msg := range msgs {
		if info, ok := msg.(util.InfoMsg); ok && info.Type == util.InfoTypeError {
			out = append(out, info)
		}
	}
	return out
}

// TestHandleChannelMessageReportsRunError verifies that a failed
// channel-driven turn surfaces in the TUI the way a failed typed prompt
// does, instead of only being logged, and that busy/queue state is still
// refreshed.
func TestHandleChannelMessageReportsRunError(t *testing.T) {
	t.Parallel()
	ws := &channelWorkspace{ready: true, runErr: errors.New("context window exceeded")}
	m := newChannelUI(ws)
	m.session = &session.Session{ID: "sess-1"}

	cmd := m.handleChannelMessage(mcp.Event{Name: "s", ChannelMessage: "<channel source=\"s\">hi</channel>"})
	require.NotNil(t, cmd)
	msgs := runCmdTree(cmd)

	errs := channelErrorMsgs(msgs)
	require.Len(t, errs, 1, "run error must be reported to the UI; got %#v", msgs)
	require.Equal(t, "s: context window exceeded", errs[0].Msg)
	require.Contains(t, msgs, tea.Msg(agentRunSubmittedMsg{}), "busy/queue state must still refresh")
}

// TestHandleChannelMessageCanceledRunIsQuiet verifies a canceled
// channel-driven turn is not reported as an error, matching the typed
// prompt path.
func TestHandleChannelMessageCanceledRunIsQuiet(t *testing.T) {
	t.Parallel()
	ws := &channelWorkspace{ready: true, runErr: context.Canceled}
	m := newChannelUI(ws)
	m.session = &session.Session{ID: "sess-1"}

	msgs := runCmdTree(m.handleChannelMessage(mcp.Event{Name: "s", ChannelMessage: "<channel source=\"s\">hi</channel>"}))
	require.Empty(t, channelErrorMsgs(msgs))
	require.Contains(t, msgs, tea.Msg(agentRunSubmittedMsg{}))
}

// TestHandleChannelMessageReportsSetupErrors verifies that failures before
// the run starts, which drop the event, are reported rather than only
// logged.
func TestHandleChannelMessageReportsSetupErrors(t *testing.T) {
	t.Parallel()

	t.Run("session create fails", func(t *testing.T) {
		t.Parallel()
		ws := &channelWorkspace{ready: true, createErr: errors.New("disk full")}
		m := newChannelUI(ws)

		msgs := runCmdTree(m.handleChannelMessage(mcp.Event{Name: "s", ChannelMessage: "<channel source=\"s\">hi</channel>"}))
		errs := channelErrorMsgs(msgs)
		require.Len(t, errs, 1, "got %#v", msgs)
		require.Contains(t, errs[0].Msg, "s: ")
		require.Contains(t, errs[0].Msg, "disk full")
		require.Empty(t, ws.runCalls)
	})
}

// Workspace methods these tests never drive, stubbed so the fake keeps
// satisfying the interface as it grows.
func (w *channelWorkspace) GetSession(_ context.Context, _ string) (session.Session, error) {
	return session.Session{}, nil
}

func (w *channelWorkspace) ListSessions(_ context.Context) ([]session.Session, error) {
	return nil, nil
}

func (w *channelWorkspace) ListChildSessions(_ context.Context, _ string) ([]session.Session, error) {
	return nil, nil
}

func (w *channelWorkspace) ListAllChildSessions(_ context.Context) ([]session.Session, error) {
	return nil, nil
}

func (w *channelWorkspace) SaveSession(_ context.Context, _ session.Session) (session.Session, error) {
	return session.Session{}, nil
}
func (w *channelWorkspace) DeleteSession(_ context.Context, _ string) error    { return nil }
func (w *channelWorkspace) CreateAgentToolSessionID(_ string, _ string) string { return "" }
func (w *channelWorkspace) ParseAgentToolSessionID(_ string) (string, string, bool) {
	return "", "", false
}
func (w *channelWorkspace) SetCurrentSession(_ context.Context, _ string) error { return nil }
func (w *channelWorkspace) ListMessages(_ context.Context, _ string) ([]message.Message, error) {
	return nil, nil
}

func (w *channelWorkspace) ListUserMessages(_ context.Context, _ string) ([]message.Message, error) {
	return nil, nil
}

func (w *channelWorkspace) ListAllUserMessages(_ context.Context) ([]message.Message, error) {
	return nil, nil
}

func (w *channelWorkspace) AgentRunShellCommand(_ context.Context, _ string, _ string, _ int, _ func(string), _ bool) (proto.ShellCommandResponse, error) {
	return proto.ShellCommandResponse{}, nil
}
func (w *channelWorkspace) AgentIsBusy() bool                                { return false }
func (w *channelWorkspace) AgentIsSessionBusy(_ string) bool                 { return false }
func (w *channelWorkspace) AgentModel() workspace.AgentModel                 { return workspace.AgentModel{} }
func (w *channelWorkspace) AgentReadyErr() error                             { return nil }
func (w *channelWorkspace) AgentQueuedPrompts(_ string) int                  { return 0 }
func (w *channelWorkspace) AgentQueuedPromptsList(_ string) []string         { return nil }
func (w *channelWorkspace) AgentRunningBackgroundJobs(_ string) int          { return 0 }
func (w *channelWorkspace) AgentListCronTasks(_ string) []scheduler.Task     { return nil }
func (w *channelWorkspace) AgentSetMain(_ string) error                      { return nil }
func (w *channelWorkspace) AgentSummarize(_ context.Context, _ string) error { return nil }
func (w *channelWorkspace) UpdateAgentModel(_ context.Context) error         { return nil }
func (w *channelWorkspace) SetSessionModel(_ context.Context, _ string, _ config.SelectedModel) error {
	return nil
}

func (w *channelWorkspace) AgentSessionStatus(_ string) (bool, workspace.AgentModel) {
	return false, workspace.AgentModel{}
}
func (w *channelWorkspace) InitCoderAgent(_ context.Context) error               { return nil }
func (w *channelWorkspace) InitCoderAgentNonInteractive(_ context.Context) error { return nil }
func (w *channelWorkspace) GetDefaultSmallModel(_ string) config.SelectedModel {
	return config.SelectedModel{}
}
func (w *channelWorkspace) PermissionGrant(_ permission.PermissionRequest) bool { return false }
func (w *channelWorkspace) PermissionGrantPersistent(_ permission.PermissionRequest) bool {
	return false
}
func (w *channelWorkspace) PermissionDeny(_ permission.PermissionRequest) bool { return false }
func (w *channelWorkspace) PermissionMode() permission.PermissionMode {
	return permission.PermissionModeNormal
}

func (w *channelWorkspace) HostContext(_ context.Context) (proto.HostContext, error) {
	return proto.HostContext{}, nil
}
func (w *channelWorkspace) QuestionAnswer(_ string, _ []question.Answer) bool { return false }
func (w *channelWorkspace) QuestionCancel(_ string) bool                      { return false }
func (w *channelWorkspace) PinentryRespond(_ string, _ string) bool           { return false }
func (w *channelWorkspace) PinentryCancel(_ string) bool                      { return false }
func (w *channelWorkspace) SSHRespond(_ string, _ string) bool                { return false }
func (w *channelWorkspace) SSHCancel(_ string) bool                           { return false }
func (w *channelWorkspace) FileTrackerLastReadTime(_ context.Context, _ string, _ string) time.Time {
	return time.Time{}
}

func (w *channelWorkspace) FileTrackerListReadFiles(_ context.Context, _ string) ([]string, error) {
	return nil, nil
}

func (w *channelWorkspace) ListSessionHistory(_ context.Context, _ string) ([]history.File, error) {
	return nil, nil
}
func (w *channelWorkspace) ListAgentTasks(_ string) []workspace.AgentTask { return nil }
func (w *channelWorkspace) AgentTask(_ string) (workspace.AgentTask, bool) {
	return workspace.AgentTask{}, false
}

func (w *channelWorkspace) AgentTaskByHandle(_ string, _ string) (workspace.AgentTask, bool) {
	return workspace.AgentTask{}, false
}

func (w *channelWorkspace) SendAgentMessage(_ context.Context, _ string, _ string, _ string, _ []message.Attachment) error {
	return nil
}
func (w *channelWorkspace) CancelAgentTask(_ context.Context, _ string) error { return nil }
func (w *channelWorkspace) LSPGetStates() map[string]workspace.LSPClientInfo {
	return map[string]workspace.LSPClientInfo{}
}

func (w *channelWorkspace) LSPGetDiagnosticCounts(_ string) lsp.DiagnosticCounts {
	return lsp.DiagnosticCounts{}
}
func (w *channelWorkspace) ShouldOnboard() bool                         { return false }
func (w *channelWorkspace) WorkingDir() string                          { return "" }
func (w *channelWorkspace) GitBranch(_ context.Context) (string, error) { return "", nil }
func (w *channelWorkspace) Resolver() config.VariableResolver           { return nil }
func (w *channelWorkspace) LoadDiagnostics() []config.LoadDiagnostic    { return nil }
func (w *channelWorkspace) UpdatePreferredModel(_ config.Scope, _ config.SelectedModelType, _ config.SelectedModel) error {
	return nil
}
func (w *channelWorkspace) SetCompactMode(_ config.Scope, _ bool) error             { return nil }
func (w *channelWorkspace) SetProviderAPIKey(_ config.Scope, _ string, _ any) error { return nil }
func (w *channelWorkspace) SetConfigField(_ config.Scope, _ string, _ any) error    { return nil }
func (w *channelWorkspace) SetConfigFields(_ config.Scope, _ map[string]any) error  { return nil }
func (w *channelWorkspace) RemoveConfigField(_ config.Scope, _ string) error        { return nil }
func (w *channelWorkspace) ImportCopilot() (*oauth.Token, bool)                     { return nil, false }

func (w *channelWorkspace) RefreshOAuthToken(_ context.Context, _ config.Scope, _ string) error {
	return nil
}
func (w *channelWorkspace) ProjectNeedsInitialization() (bool, error) { return false, nil }
func (w *channelWorkspace) MarkProjectInitialized() error             { return nil }
func (w *channelWorkspace) InitializePrompt() (string, error)         { return "", nil }
func (w *channelWorkspace) ListSkills(_ context.Context) ([]skills.CatalogEntry, error) {
	return nil, nil
}

func (w *channelWorkspace) ReadSkill(_ context.Context, _ string) ([]byte, skills.SkillReadResult, error) {
	return nil, skills.SkillReadResult{}, nil
}
func (w *channelWorkspace) ReloadSkills() error                                 { return nil }
func (w *channelWorkspace) ReloadModelDiscovery(_ context.Context) (int, error) { return 0, nil }
func (w *channelWorkspace) GetSkillStates() []*skills.SkillState                { return nil }
func (w *channelWorkspace) MCPGetStates() map[string]mcp.ClientInfo {
	return map[string]mcp.ClientInfo{}
}

func (w *channelWorkspace) ReadMCPResource(_ context.Context, _ string, _ string) ([]workspace.MCPResourceContents, error) {
	return nil, nil
}

func (w *channelWorkspace) ListMCPPrompts(_ context.Context) ([]commands.MCPPrompt, error) {
	return nil, nil
}

func (w *channelWorkspace) CallMCPTool(_ context.Context, _ string, _ string, _ map[string]any) (workspace.MCPToolCallResult, error) {
	return workspace.MCPToolCallResult{}, nil
}

func (w *channelWorkspace) GetMCPPrompt(_ string, _ string, _ map[string]string) (string, error) {
	return "", nil
}
func (w *channelWorkspace) EnableDockerMCP(_ context.Context) error                { return nil }
func (w *channelWorkspace) DisableDockerMCP() error                                { return nil }
func (w *channelWorkspace) MCPReconnect(_ context.Context, _ string) error         { return nil }
func (w *channelWorkspace) MCPServersDisabled(_ context.Context) ([]string, error) { return nil, nil }

func (w *channelWorkspace) MCPSetServerDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}

func (w *channelWorkspace) MCPSetServerConfigDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}

func (w *channelWorkspace) MCPServersEnabled(_ context.Context) ([]string, error) { return nil, nil }

func (w *channelWorkspace) MCPStartServer(_ context.Context, _ string) error { return nil }

func (w *channelWorkspace) MCPAuthenticate(_ context.Context, _ string) error { return nil }

func (w *channelWorkspace) MCPPendingAuth() []mcp.PendingAuthServer            { return nil }
func (w *channelWorkspace) MCPAuthURL(_ string) string                         { return "" }
func (w *channelWorkspace) SkillsDisabled(_ context.Context) ([]string, error) { return nil, nil }

func (w *channelWorkspace) SkillSetDisabled(_ context.Context, _ string, _ bool) error { return nil }

func (w *channelWorkspace) SkillsEnabled(_ context.Context) ([]string, error) { return nil, nil }

func (w *channelWorkspace) SkillSetConfigDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}
