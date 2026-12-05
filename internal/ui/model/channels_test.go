package model

import (
	"context"
	"errors"
	"image"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/history"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/scheduler"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/skills"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/workspace"
	uv "github.com/charmbracelet/ultraviolet"
)

type channelsTestWorkspace struct {
	workspace.Workspace
	cfg *config.Config
}

func (w *channelsTestWorkspace) Config() *config.Config { return w.cfg }

func (w *channelsTestWorkspace) MCPPendingAuth() []mcp.PendingAuthServer { return nil }

// newChannelsTestUI builds a UI whose Config lists the given MCP names and
// whose mcpStates map holds the given per-server ClientInfo.
func newChannelsTestUI(t *testing.T, mcpNames []string, states map[string]mcp.ClientInfo) *UI {
	t.Helper()
	mcps := config.MCPs{}
	for _, n := range mcpNames {
		mcps[n] = config.MCPConfig{}
	}
	com := &common.Common{
		Workspace: &channelsTestWorkspace{cfg: &config.Config{MCP: mcps}},
		Styles:    common.DefaultCommon(nil).Styles,
	}
	return &UI{com: com, mcpStates: states, chat: NewChat(com, config.ScrollbarDefault)}
}

// TestChannelStatusItems_FiltersSortsAndMapsState covers the core logic:
// servers opted in as channels are listed whatever their connection state,
// in name order, and each state maps to the expected status text (including
// the error message). Servers that are merely channel-capable, or plain MCP
// servers, are not listed.
func TestChannelStatusItems_FiltersSortsAndMapsState(t *testing.T) {
	t.Parallel()

	states := map[string]mcp.ClientInfo{
		"zeta-chan": {Name: "zeta-chan", State: mcp.StateConnected, Channel: true, ChannelOptIn: true},
		// Opted in but crashed: Channel is false, yet it must stay listed.
		"alpha-chan": {Name: "alpha-chan", State: mcp.StateError, ChannelOptIn: true, Error: errors.New("boom")},
		// Opted in and connected, but the server never declared claude/channel.
		"mid-chan":  {Name: "mid-chan", State: mcp.StateConnected, ChannelOptIn: true},
		"capable":   {Name: "capable", State: mcp.StateConnected, ChannelCapable: true}, // not opted in
		"plain-mcp": {Name: "plain-mcp", State: mcp.StateConnected},                     // not a channel
		// "orphan" has an MCP config but no entry in mcpStates → excluded.
	}
	m := newChannelsTestUI(t, []string{"zeta-chan", "alpha-chan", "mid-chan", "capable", "plain-mcp", "orphan"}, states)

	items := m.channelStatusItems()

	require.Len(t, items, 3, "only opted-in channels with a known state are listed")
	require.Equal(t, "alpha-chan", items[0].name)
	require.Equal(t, "mid-chan", items[1].name)
	require.Equal(t, "zeta-chan", items[2].name)

	require.Contains(t, ansi.Strip(items[0].description), "error: boom")
	require.Contains(t, ansi.Strip(items[1].description), "no channel capability")
	require.Contains(t, ansi.Strip(items[2].description), "connected")
}

// TestChannelStatusItems_StateVariants exercises the remaining state → text
// mappings for opted-in channels (starting, needs auth, a bare error, and an
// unknown state → offline).
func TestChannelStatusItems_StateVariants(t *testing.T) {
	t.Parallel()

	states := map[string]mcp.ClientInfo{
		"starting":  {Name: "starting", State: mcp.StateStarting, ChannelOptIn: true},
		"auth":      {Name: "auth", State: mcp.StateNeedsAuth, ChannelOptIn: true},
		"errorless": {Name: "errorless", State: mcp.StateError, ChannelOptIn: true}, // error state, nil Error
		"unknown":   {Name: "unknown", State: mcp.State(99), ChannelOptIn: true},    // out-of-range → offline
	}
	m := newChannelsTestUI(t, []string{"starting", "auth", "errorless", "unknown"}, states)

	got := map[string]string{}
	for _, it := range m.channelStatusItems() {
		got[it.name] = ansi.Strip(it.description)
	}
	require.Contains(t, got["starting"], "starting")
	require.Contains(t, got["auth"], "needs authentication")
	require.Equal(t, "error", got["errorless"], "error state with no Error shows bare 'error'")
	require.Contains(t, got["unknown"], "offline", "unknown state falls back to offline")
}

// TestChannelsInfo_EmptyShowsNone verifies an empty list renders the section
// title plus "None" rather than a blank section.
func TestChannelsInfo_EmptyShowsNone(t *testing.T) {
	t.Parallel()

	m := newChannelsTestUI(t, nil, nil)

	out := ansi.Strip(m.channelsInfo(nil, 40, 10, false))
	require.Contains(t, out, "Channels")
	require.Contains(t, out, "None")
}

// TestChannelList_Truncation covers the "…and N more" overflow behavior and the
// maxItems<=0 guard.
func TestChannelList_Truncation(t *testing.T) {
	t.Parallel()

	styles := common.DefaultCommon(nil).Styles
	items := []channelStatusItem{
		{name: "a", title: "a"},
		{name: "b", title: "b"},
		{name: "c", title: "c"},
	}

	// maxItems=2 with 3 items → one item shown plus a "…and 2 more" line.
	out := ansi.Strip(channelList(styles, items, 80, 2))
	require.Contains(t, out, "and 2 more")

	// Non-positive budget renders nothing.
	require.Empty(t, channelList(styles, items, 80, 0))
}

// TestMCPStateChangeRefreshesOpenChannelsDialog drives a real state-change
// message through Update and checks the open Channels dialog picks it up,
// covering the wiring rather than just the dialog's own SetStates.
func TestMCPStateChangeRefreshesOpenChannelsDialog(t *testing.T) {
	t.Parallel()

	m := newChannelsTestUI(t, []string{"signal"}, nil)
	m.dialog = dialog.NewOverlay()
	m.mcpStates = map[string]mcp.ClientInfo{
		"signal": {Name: "signal", State: mcp.StateStarting, ChannelOptIn: true},
	}
	d := dialog.NewChannels(m.com, m.mcpStates)
	m.dialog.OpenDialog(d)

	m.Update(mcpStateChangedMsg{states: map[string]mcp.ClientInfo{
		"signal":  {Name: "signal", State: mcp.StateConnected, Channel: true, ChannelOptIn: true},
		"webhook": {Name: "webhook", State: mcp.StateConnected, ChannelCapable: true},
	}})

	scr := uv.NewScreenBuffer(100, 30)
	d.Draw(scr, image.Rect(0, 0, 100, 30))
	out := ansi.Strip(scr.String())
	require.Contains(t, out, "webhook", "a server that appeared after opening should be listed")
	require.Contains(t, out, "connected", "signal's refreshed state should be shown")
}

// Workspace methods these tests never drive, stubbed so the fake keeps
// satisfying the interface as it grows.
func (w *channelsTestWorkspace) CreateSession(_ context.Context, _ string) (session.Session, error) {
	return session.Session{}, nil
}

func (w *channelsTestWorkspace) GetSession(_ context.Context, _ string) (session.Session, error) {
	return session.Session{}, nil
}

func (w *channelsTestWorkspace) ListSessions(_ context.Context) ([]session.Session, error) {
	return nil, nil
}

func (w *channelsTestWorkspace) ListChildSessions(_ context.Context, _ string) ([]session.Session, error) {
	return nil, nil
}

func (w *channelsTestWorkspace) ListAllChildSessions(_ context.Context) ([]session.Session, error) {
	return nil, nil
}

func (w *channelsTestWorkspace) SaveSession(_ context.Context, _ session.Session) (session.Session, error) {
	return session.Session{}, nil
}

func (w *channelsTestWorkspace) SetSessionChannel(_ context.Context, _ string, _ string) (session.Session, error) {
	return session.Session{}, nil
}
func (w *channelsTestWorkspace) DeleteSession(_ context.Context, _ string) error    { return nil }
func (w *channelsTestWorkspace) CreateAgentToolSessionID(_ string, _ string) string { return "" }
func (w *channelsTestWorkspace) ParseAgentToolSessionID(_ string) (string, string, bool) {
	return "", "", false
}
func (w *channelsTestWorkspace) SetCurrentSession(_ context.Context, _ string) error { return nil }
func (w *channelsTestWorkspace) ListMessages(_ context.Context, _ string) ([]message.Message, error) {
	return nil, nil
}

func (w *channelsTestWorkspace) ListUserMessages(_ context.Context, _ string) ([]message.Message, error) {
	return nil, nil
}

func (w *channelsTestWorkspace) ListAllUserMessages(_ context.Context) ([]message.Message, error) {
	return nil, nil
}
func (w *channelsTestWorkspace) RoutesChannelEvents() bool { return false }
func (w *channelsTestWorkspace) AgentRun(_ context.Context, _ string, _ string, _ ...message.Attachment) error {
	return nil
}

func (w *channelsTestWorkspace) AgentRunChannel(_ context.Context, _ string, _ string, _ string, _ ...message.Attachment) error {
	return nil
}

func (w *channelsTestWorkspace) AgentRunShellCommand(_ context.Context, _ string, _ string, _ int, _ func(string), _ bool) (proto.ShellCommandResponse, error) {
	return proto.ShellCommandResponse{}, nil
}
func (w *channelsTestWorkspace) AgentIsBusy() bool                                { return false }
func (w *channelsTestWorkspace) AgentIsSessionBusy(_ string) bool                 { return false }
func (w *channelsTestWorkspace) AgentModel() workspace.AgentModel                 { return workspace.AgentModel{} }
func (w *channelsTestWorkspace) AgentIsReady() bool                               { return false }
func (w *channelsTestWorkspace) AgentReadyErr() error                             { return nil }
func (w *channelsTestWorkspace) AgentQueuedPrompts(_ string) int                  { return 0 }
func (w *channelsTestWorkspace) AgentQueuedPromptsList(_ string) []string         { return nil }
func (w *channelsTestWorkspace) AgentRunningBackgroundJobs(_ string) int          { return 0 }
func (w *channelsTestWorkspace) AgentListCronTasks(_ string) []scheduler.Task     { return nil }
func (w *channelsTestWorkspace) AgentSetMain(_ string) error                      { return nil }
func (w *channelsTestWorkspace) AgentSummarize(_ context.Context, _ string) error { return nil }
func (w *channelsTestWorkspace) UpdateAgentModel(_ context.Context) error         { return nil }
func (w *channelsTestWorkspace) SetSessionModel(_ context.Context, _ string, _ config.SelectedModel) error {
	return nil
}

func (w *channelsTestWorkspace) AgentSessionStatus(_ string) (bool, workspace.AgentModel) {
	return false, workspace.AgentModel{}
}
func (w *channelsTestWorkspace) InitCoderAgent(_ context.Context) error               { return nil }
func (w *channelsTestWorkspace) InitCoderAgentNonInteractive(_ context.Context) error { return nil }
func (w *channelsTestWorkspace) GetDefaultSmallModel(_ string) config.SelectedModel {
	return config.SelectedModel{}
}

func (w *channelsTestWorkspace) PermissionGrant(_ permission.PermissionRequest) bool { return false }

func (w *channelsTestWorkspace) PermissionGrantPersistent(_ permission.PermissionRequest) bool {
	return false
}
func (w *channelsTestWorkspace) PermissionDeny(_ permission.PermissionRequest) bool { return false }
func (w *channelsTestWorkspace) PermissionMode() permission.PermissionMode {
	return permission.PermissionModeNormal
}

func (w *channelsTestWorkspace) HostContext(_ context.Context) (proto.HostContext, error) {
	return proto.HostContext{}, nil
}
func (w *channelsTestWorkspace) QuestionAnswer(_ string, _ []question.Answer) bool { return false }
func (w *channelsTestWorkspace) QuestionCancel(_ string) bool                      { return false }
func (w *channelsTestWorkspace) PinentryRespond(_ string, _ string) bool           { return false }
func (w *channelsTestWorkspace) PinentryCancel(_ string) bool                      { return false }
func (w *channelsTestWorkspace) SSHRespond(_ string, _ string) bool                { return false }
func (w *channelsTestWorkspace) SSHCancel(_ string) bool                           { return false }
func (w *channelsTestWorkspace) FileTrackerLastReadTime(_ context.Context, _ string, _ string) time.Time {
	return time.Time{}
}

func (w *channelsTestWorkspace) FileTrackerListReadFiles(_ context.Context, _ string) ([]string, error) {
	return nil, nil
}

func (w *channelsTestWorkspace) ListSessionHistory(_ context.Context, _ string) ([]history.File, error) {
	return nil, nil
}
func (w *channelsTestWorkspace) ListAgentTasks(_ string) []workspace.AgentTask { return nil }
func (w *channelsTestWorkspace) AgentTask(_ string) (workspace.AgentTask, bool) {
	return workspace.AgentTask{}, false
}

func (w *channelsTestWorkspace) AgentTaskByHandle(_ string, _ string) (workspace.AgentTask, bool) {
	return workspace.AgentTask{}, false
}

func (w *channelsTestWorkspace) SendAgentMessage(_ context.Context, _ string, _ string, _ string, _ []message.Attachment) error {
	return nil
}
func (w *channelsTestWorkspace) CancelAgentTask(_ context.Context, _ string) error { return nil }
func (w *channelsTestWorkspace) LSPGetStates() map[string]workspace.LSPClientInfo {
	return map[string]workspace.LSPClientInfo{}
}

func (w *channelsTestWorkspace) LSPGetDiagnosticCounts(_ string) lsp.DiagnosticCounts {
	return lsp.DiagnosticCounts{}
}
func (w *channelsTestWorkspace) ShouldOnboard() bool                         { return false }
func (w *channelsTestWorkspace) WorkingDir() string                          { return "" }
func (w *channelsTestWorkspace) GitBranch(_ context.Context) (string, error) { return "", nil }
func (w *channelsTestWorkspace) Resolver() config.VariableResolver           { return nil }
func (w *channelsTestWorkspace) LoadDiagnostics() []config.LoadDiagnostic    { return nil }
func (w *channelsTestWorkspace) UpdatePreferredModel(_ config.Scope, _ config.SelectedModelType, _ config.SelectedModel) error {
	return nil
}

func (w *channelsTestWorkspace) SetCompactMode(_ config.Scope, _ bool) error { return nil }

func (w *channelsTestWorkspace) SetProviderAPIKey(_ config.Scope, _ string, _ any) error { return nil }

func (w *channelsTestWorkspace) SetConfigField(_ config.Scope, _ string, _ any) error { return nil }

func (w *channelsTestWorkspace) SetConfigFields(_ config.Scope, _ map[string]any) error { return nil }

func (w *channelsTestWorkspace) RemoveConfigField(_ config.Scope, _ string) error { return nil }

func (w *channelsTestWorkspace) ImportCopilot() (*oauth.Token, bool) { return nil, false }

func (w *channelsTestWorkspace) RefreshOAuthToken(_ context.Context, _ config.Scope, _ string) error {
	return nil
}
func (w *channelsTestWorkspace) ProjectNeedsInitialization() (bool, error) { return false, nil }
func (w *channelsTestWorkspace) MarkProjectInitialized() error             { return nil }
func (w *channelsTestWorkspace) InitializePrompt() (string, error)         { return "", nil }
func (w *channelsTestWorkspace) ListSkills(_ context.Context) ([]skills.CatalogEntry, error) {
	return nil, nil
}

func (w *channelsTestWorkspace) ReadSkill(_ context.Context, _ string) ([]byte, skills.SkillReadResult, error) {
	return nil, skills.SkillReadResult{}, nil
}
func (w *channelsTestWorkspace) ReloadSkills() error                                 { return nil }
func (w *channelsTestWorkspace) ReloadModelDiscovery(_ context.Context) (int, error) { return 0, nil }
func (w *channelsTestWorkspace) GetSkillStates() []*skills.SkillState                { return nil }
func (w *channelsTestWorkspace) MCPGetStates() map[string]mcp.ClientInfo {
	return map[string]mcp.ClientInfo{}
}

func (w *channelsTestWorkspace) ReadMCPResource(_ context.Context, _ string, _ string) ([]workspace.MCPResourceContents, error) {
	return nil, nil
}

func (w *channelsTestWorkspace) ListMCPPrompts(_ context.Context) ([]commands.MCPPrompt, error) {
	return nil, nil
}

func (w *channelsTestWorkspace) CallMCPTool(_ context.Context, _ string, _ string, _ map[string]any) (workspace.MCPToolCallResult, error) {
	return workspace.MCPToolCallResult{}, nil
}

func (w *channelsTestWorkspace) GetMCPPrompt(_ string, _ string, _ map[string]string) (string, error) {
	return "", nil
}
func (w *channelsTestWorkspace) EnableDockerMCP(_ context.Context) error        { return nil }
func (w *channelsTestWorkspace) DisableDockerMCP() error                        { return nil }
func (w *channelsTestWorkspace) MCPReconnect(_ context.Context, _ string) error { return nil }
func (w *channelsTestWorkspace) MCPServersDisabled(_ context.Context) ([]string, error) {
	return nil, nil
}

func (w *channelsTestWorkspace) MCPSetServerDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}

func (w *channelsTestWorkspace) MCPSetServerConfigDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}

func (w *channelsTestWorkspace) MCPServersEnabled(_ context.Context) ([]string, error) {
	return nil, nil
}
func (w *channelsTestWorkspace) MCPStartServer(_ context.Context, _ string) error   { return nil }
func (w *channelsTestWorkspace) MCPAuthenticate(_ context.Context, _ string) error  { return nil }
func (w *channelsTestWorkspace) MCPAuthURL(_ string) string                         { return "" }
func (w *channelsTestWorkspace) SkillsDisabled(_ context.Context) ([]string, error) { return nil, nil }

func (w *channelsTestWorkspace) SkillSetDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}

func (w *channelsTestWorkspace) SkillsEnabled(_ context.Context) ([]string, error) { return nil, nil }

func (w *channelsTestWorkspace) SkillSetConfigDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}
