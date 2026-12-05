package model

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/scheduler"
	uv "github.com/charmbracelet/ultraviolet"

	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/history"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/skills"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/workspace"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// sidebarHeightTestWorkspace implements just enough of [workspace.Workspace]
// for drawSidebar.
type sidebarHeightTestWorkspace struct {
	workspace.Workspace
	cfg *config.Config
}

func (w *sidebarHeightTestWorkspace) Config() *config.Config { return w.cfg }
func (w *sidebarHeightTestWorkspace) WorkingDir() string     { return "/tmp/project" }
func (w *sidebarHeightTestWorkspace) AgentIsReady() bool     { return false }
func (w *sidebarHeightTestWorkspace) AgentReadyErr() error   { return nil }
func (w *sidebarHeightTestWorkspace) LSPGetStates() map[string]workspace.LSPClientInfo {
	return nil
}

func (w *sidebarHeightTestWorkspace) LSPGetDiagnosticCounts(string) lsp.DiagnosticCounts {
	return lsp.DiagnosticCounts{}
}

// newSidebarHeightTestUI builds a UI whose sidebar has every section
// populated with more items than the dynamic limits will allow, so the
// height budget arithmetic — not the item counts — decides what is visible.
func newSidebarHeightTestUI(t *testing.T) *UI {
	t.Helper()

	mcps := config.MCPs{}
	mcpStates := map[string]mcp.ClientInfo{}
	for i := range 4 {
		name := fmt.Sprintf("mcp-%d", i)
		mcps[name] = config.MCPConfig{}
		mcpStates[name] = mcp.ClientInfo{Name: name, State: mcp.StateConnected}

		chName := fmt.Sprintf("chan-%d", i)
		mcps[chName] = config.MCPConfig{}
		mcpStates[chName] = mcp.ClientInfo{Name: chName, State: mcp.StateConnected, Channel: true}
	}

	var files []SessionFile
	for i := range 4 {
		files = append(files, SessionFile{
			FirstVersion: history.File{Path: fmt.Sprintf("/tmp/project/file-%d.go", i)},
			Additions:    1,
		})
	}

	lspStates := map[string]workspace.LSPClientInfo{}
	for i := range 4 {
		name := fmt.Sprintf("lsp-%d", i)
		lspStates[name] = workspace.LSPClientInfo{Name: name}
	}

	var skillStates []*skills.SkillState
	for i := range 4 {
		name := fmt.Sprintf("skill-%d", i)
		skillStates = append(skillStates, &skills.SkillState{
			Name: name,
			Path: fmt.Sprintf("/skills/%s/SKILL.md", name),
		})
	}

	s := styles.CharmtonePantera()
	com := &common.Common{
		Workspace: &sidebarHeightTestWorkspace{cfg: &config.Config{MCP: mcps, Options: &config.Options{}}},
		Styles:    &s,
	}
	return &UI{
		com: com,
		// The sidebar reads sub-agent statuses from the transcript, so
		// the fixture needs a chat even when it holds no messages.
		chat:         NewChat(com, config.ScrollbarDefault),
		state:        uiChat,
		focus:        uiFocusEditor, // unfocused sidebar: dynamic limits apply
		session:      &session.Session{ID: "s1", Title: "Test Session"},
		sessionFiles: files,
		lspStates:    lspStates,
		mcpStates:    mcpStates,
		skillStates:  skillStates,
	}
}

// sidebarContent returns the sidebar's full, unscrolled content: upstream's
// sidebar virtual-scrolls, so a section below the fold is still rendered,
// just not on screen at a tight height.
func sidebarContent(m *UI) string {
	m.layout.sidebar = uv.Rect(0, 0, 32, 40)
	m.updateSidebarScrollState()
	return ansi.Strip(m.sidebarContent)
}

// TestSidebarHidesEmptyOptionalSections pins the hide-when-empty rule for
// the opt-in sections: with no channels and no dispatch agents, neither
// title renders, while the always-on sections keep theirs.
func TestSidebarHidesEmptyOptionalSections(t *testing.T) {
	t.Parallel()

	m := newSidebarHeightTestUI(t)
	ws := m.com.Workspace.(*sidebarHeightTestWorkspace)

	mcps := config.MCPs{}
	states := map[string]mcp.ClientInfo{}
	for i := range 4 {
		name := fmt.Sprintf("mcp-%d", i)
		mcps[name] = config.MCPConfig{}
		states[name] = mcp.ClientInfo{Name: name, State: mcp.StateConnected}
	}
	ws.cfg.MCP = mcps
	m.mcpStates = states

	out := sidebarContent(m)

	for _, title := range []string{"Modified Files", "LSPs", "MCPs", "Skills"} {
		require.Contains(t, out, title, "always-on section title %q must be visible", title)
	}
	require.NotContains(t, out, "Channels", "an empty Channels section must hide entirely")
	require.NotContains(t, out, "Agents", "an empty Agents section must hide entirely")
}

// TestSidebarKeepsEmptyAlwaysOnSections pins the other half of the
// hide-when-empty rule: an always-on section with nothing to list still
// renders its title and "None" placeholder, while the optional ones
// (Agents, Channels) stay hidden.
func TestSidebarKeepsEmptyAlwaysOnSections(t *testing.T) {
	t.Parallel()

	m := newSidebarHeightTestUI(t)
	ws := m.com.Workspace.(*sidebarHeightTestWorkspace)
	m.lspStates = nil
	m.skillStates = nil
	m.sessionFiles = nil

	ws.cfg.MCP = config.MCPs{"mcp-0": {}}
	m.mcpStates = map[string]mcp.ClientInfo{"mcp-0": {Name: "mcp-0", State: mcp.StateConnected}}

	out := sidebarContent(m)

	for _, title := range []string{"Modified Files", "LSPs", "MCPs", "Skills"} {
		require.Contains(t, out, title, "always-on section title %q must stay visible when empty", title)
	}
	require.NotContains(t, out, "Agents", "an empty Agents section must hide entirely")
	require.NotContains(t, out, "Channels", "an empty Channels section must hide entirely")
}

// TestSidebarAgentSectionListsConfiguredAgents pins that the dispatch
// roster is a sidebar section once agents are configured: every
// configured agent renders, under an "Agents" title, in the scrollable
// content rather than as a separate column.
func TestSidebarAgentSectionListsConfiguredAgents(t *testing.T) {
	t.Parallel()

	m := newSidebarHeightTestUI(t)
	ws := m.com.Workspace.(*sidebarHeightTestWorkspace)
	ws.cfg.Agents = map[string]config.Agent{
		config.AgentWorker: {ID: config.AgentWorker, Name: "Worker", Role: config.AgentRoleDispatch, Runtime: config.AgentRuntimeBuiltin},
		"reviewer":         {ID: "reviewer", Name: "Reviewer", Role: config.AgentRoleDispatch, Runtime: config.AgentRuntimeA2A},
	}

	out := sidebarContent(m)

	require.Contains(t, out, "Agents", "a configured dispatch roster gets an Agents section")
	for _, name := range []string{"Worker", "Reviewer"} {
		require.Contains(t, out, name, "configured agent %q must be listed", name)
	}
}

// TestSidebarInspectBannerNamesTheViewedAgent pins the inspect banner
// (#415): while a sub-agent's transcript is on screen, the sidebar under
// the title names it, and it disappears again on exit.
func TestSidebarInspectBannerNamesTheViewedAgent(t *testing.T) {
	t.Parallel()

	m := newSidebarHeightTestUI(t)
	m.inspecting = &session.Session{ID: "child", Title: "Dispatched Agent"}

	out := sidebarContent(m)
	require.Contains(t, out, "Dispatched Agent", "the banner must name the inspected sub-agent")

	m.inspecting = nil
	out = sidebarContent(m)
	require.NotContains(t, out, "Dispatched Agent", "the banner must go away on exit")
}

// Workspace methods these tests never drive, stubbed so the fake keeps
// satisfying the interface as it grows.
func (w *sidebarHeightTestWorkspace) CreateSession(_ context.Context, _ string) (session.Session, error) {
	return session.Session{}, nil
}

func (w *sidebarHeightTestWorkspace) GetSession(_ context.Context, _ string) (session.Session, error) {
	return session.Session{}, nil
}

func (w *sidebarHeightTestWorkspace) ListSessions(_ context.Context) ([]session.Session, error) {
	return nil, nil
}

func (w *sidebarHeightTestWorkspace) ListChildSessions(_ context.Context, _ string) ([]session.Session, error) {
	return nil, nil
}

func (w *sidebarHeightTestWorkspace) ListAllChildSessions(_ context.Context) ([]session.Session, error) {
	return nil, nil
}

func (w *sidebarHeightTestWorkspace) SaveSession(_ context.Context, _ session.Session) (session.Session, error) {
	return session.Session{}, nil
}

func (w *sidebarHeightTestWorkspace) SetSessionChannel(_ context.Context, _ string, _ string) (session.Session, error) {
	return session.Session{}, nil
}

func (w *sidebarHeightTestWorkspace) DeleteSession(_ context.Context, _ string) error { return nil }

func (w *sidebarHeightTestWorkspace) CreateAgentToolSessionID(_ string, _ string) string { return "" }

func (w *sidebarHeightTestWorkspace) ParseAgentToolSessionID(_ string) (string, string, bool) {
	return "", "", false
}

func (w *sidebarHeightTestWorkspace) SetCurrentSession(_ context.Context, _ string) error { return nil }

func (w *sidebarHeightTestWorkspace) ListMessages(_ context.Context, _ string) ([]message.Message, error) {
	return nil, nil
}

func (w *sidebarHeightTestWorkspace) ListUserMessages(_ context.Context, _ string) ([]message.Message, error) {
	return nil, nil
}

func (w *sidebarHeightTestWorkspace) ListAllUserMessages(_ context.Context) ([]message.Message, error) {
	return nil, nil
}
func (w *sidebarHeightTestWorkspace) RoutesChannelEvents() bool { return false }
func (w *sidebarHeightTestWorkspace) AgentRun(_ context.Context, _ string, _ string, _ ...message.Attachment) error {
	return nil
}

func (w *sidebarHeightTestWorkspace) AgentRunChannel(_ context.Context, _ string, _ string, _ string, _ ...message.Attachment) error {
	return nil
}

func (w *sidebarHeightTestWorkspace) AgentRunShellCommand(_ context.Context, _ string, _ string, _ int, _ func(string), _ bool) (proto.ShellCommandResponse, error) {
	return proto.ShellCommandResponse{}, nil
}

func (w *sidebarHeightTestWorkspace) AgentIsBusy() bool { return false }

func (w *sidebarHeightTestWorkspace) AgentIsSessionBusy(_ string) bool { return false }

func (w *sidebarHeightTestWorkspace) AgentModel() workspace.AgentModel             { return workspace.AgentModel{} }
func (w *sidebarHeightTestWorkspace) AgentQueuedPrompts(_ string) int              { return 0 }
func (w *sidebarHeightTestWorkspace) AgentQueuedPromptsList(_ string) []string     { return nil }
func (w *sidebarHeightTestWorkspace) AgentRunningBackgroundJobs(_ string) int      { return 0 }
func (w *sidebarHeightTestWorkspace) AgentListCronTasks(_ string) []scheduler.Task { return nil }

func (w *sidebarHeightTestWorkspace) AgentSetMain(_ string) error { return nil }

func (w *sidebarHeightTestWorkspace) AgentSummarize(_ context.Context, _ string) error { return nil }

func (w *sidebarHeightTestWorkspace) UpdateAgentModel(_ context.Context) error { return nil }

func (w *sidebarHeightTestWorkspace) SetSessionModel(_ context.Context, _ string, _ config.SelectedModel) error {
	return nil
}

func (w *sidebarHeightTestWorkspace) AgentSessionStatus(_ string) (bool, workspace.AgentModel) {
	return false, workspace.AgentModel{}
}
func (w *sidebarHeightTestWorkspace) InitCoderAgent(_ context.Context) error { return nil }
func (w *sidebarHeightTestWorkspace) InitCoderAgentNonInteractive(_ context.Context) error {
	return nil
}

func (w *sidebarHeightTestWorkspace) GetDefaultSmallModel(_ string) config.SelectedModel {
	return config.SelectedModel{}
}

func (w *sidebarHeightTestWorkspace) PermissionGrant(_ permission.PermissionRequest) bool {
	return false
}

func (w *sidebarHeightTestWorkspace) PermissionGrantPersistent(_ permission.PermissionRequest) bool {
	return false
}

func (w *sidebarHeightTestWorkspace) PermissionDeny(_ permission.PermissionRequest) bool {
	return false
}

func (w *sidebarHeightTestWorkspace) PermissionMode() permission.PermissionMode {
	return permission.PermissionModeNormal
}

func (w *sidebarHeightTestWorkspace) HostContext(_ context.Context) (proto.HostContext, error) {
	return proto.HostContext{}, nil
}

func (w *sidebarHeightTestWorkspace) QuestionAnswer(_ string, _ []question.Answer) bool { return false }

func (w *sidebarHeightTestWorkspace) QuestionCancel(_ string) bool { return false }

func (w *sidebarHeightTestWorkspace) PinentryRespond(_ string, _ string) bool { return false }

func (w *sidebarHeightTestWorkspace) PinentryCancel(_ string) bool { return false }

func (w *sidebarHeightTestWorkspace) SSHRespond(_ string, _ string) bool { return false }

func (w *sidebarHeightTestWorkspace) SSHCancel(_ string) bool { return false }

func (w *sidebarHeightTestWorkspace) FileTrackerLastReadTime(_ context.Context, _ string, _ string) time.Time {
	return time.Time{}
}

func (w *sidebarHeightTestWorkspace) FileTrackerListReadFiles(_ context.Context, _ string) ([]string, error) {
	return nil, nil
}

func (w *sidebarHeightTestWorkspace) ListSessionHistory(_ context.Context, _ string) ([]history.File, error) {
	return nil, nil
}
func (w *sidebarHeightTestWorkspace) ListAgentTasks(_ string) []workspace.AgentTask { return nil }
func (w *sidebarHeightTestWorkspace) AgentTask(_ string) (workspace.AgentTask, bool) {
	return workspace.AgentTask{}, false
}

func (w *sidebarHeightTestWorkspace) AgentTaskByHandle(_ string, _ string) (workspace.AgentTask, bool) {
	return workspace.AgentTask{}, false
}

func (w *sidebarHeightTestWorkspace) SendAgentMessage(_ context.Context, _ string, _ string, _ string, _ []message.Attachment) error {
	return nil
}

func (w *sidebarHeightTestWorkspace) CancelAgentTask(_ context.Context, _ string) error { return nil }

func (w *sidebarHeightTestWorkspace) ShouldOnboard() bool { return false }

func (w *sidebarHeightTestWorkspace) GitBranch(_ context.Context) (string, error) { return "", nil }

func (w *sidebarHeightTestWorkspace) Resolver() config.VariableResolver { return nil }

func (w *sidebarHeightTestWorkspace) LoadDiagnostics() []config.LoadDiagnostic { return nil }

func (w *sidebarHeightTestWorkspace) UpdatePreferredModel(_ config.Scope, _ config.SelectedModelType, _ config.SelectedModel) error {
	return nil
}
func (w *sidebarHeightTestWorkspace) SetCompactMode(_ config.Scope, _ bool) error { return nil }
func (w *sidebarHeightTestWorkspace) SetProviderAPIKey(_ config.Scope, _ string, _ any) error {
	return nil
}

func (w *sidebarHeightTestWorkspace) SetConfigField(_ config.Scope, _ string, _ any) error {
	return nil
}

func (w *sidebarHeightTestWorkspace) SetConfigFields(_ config.Scope, _ map[string]any) error {
	return nil
}

func (w *sidebarHeightTestWorkspace) RemoveConfigField(_ config.Scope, _ string) error { return nil }

func (w *sidebarHeightTestWorkspace) ImportCopilot() (*oauth.Token, bool) { return nil, false }

func (w *sidebarHeightTestWorkspace) RefreshOAuthToken(_ context.Context, _ config.Scope, _ string) error {
	return nil
}

func (w *sidebarHeightTestWorkspace) ProjectNeedsInitialization() (bool, error) { return false, nil }
func (w *sidebarHeightTestWorkspace) MarkProjectInitialized() error             { return nil }
func (w *sidebarHeightTestWorkspace) InitializePrompt() (string, error)         { return "", nil }
func (w *sidebarHeightTestWorkspace) ListSkills(_ context.Context) ([]skills.CatalogEntry, error) {
	return nil, nil
}

func (w *sidebarHeightTestWorkspace) ReadSkill(_ context.Context, _ string) ([]byte, skills.SkillReadResult, error) {
	return nil, skills.SkillReadResult{}, nil
}
func (w *sidebarHeightTestWorkspace) ReloadSkills() error { return nil }
func (w *sidebarHeightTestWorkspace) ReloadModelDiscovery(_ context.Context) (int, error) {
	return 0, nil
}
func (w *sidebarHeightTestWorkspace) GetSkillStates() []*skills.SkillState { return nil }
func (w *sidebarHeightTestWorkspace) MCPGetStates() map[string]mcp.ClientInfo {
	return map[string]mcp.ClientInfo{}
}

func (w *sidebarHeightTestWorkspace) ReadMCPResource(_ context.Context, _ string, _ string) ([]workspace.MCPResourceContents, error) {
	return nil, nil
}

func (w *sidebarHeightTestWorkspace) ListMCPPrompts(_ context.Context) ([]commands.MCPPrompt, error) {
	return nil, nil
}

func (w *sidebarHeightTestWorkspace) CallMCPTool(_ context.Context, _ string, _ string, _ map[string]any) (workspace.MCPToolCallResult, error) {
	return workspace.MCPToolCallResult{}, nil
}

func (w *sidebarHeightTestWorkspace) GetMCPPrompt(_ string, _ string, _ map[string]string) (string, error) {
	return "", nil
}
func (w *sidebarHeightTestWorkspace) EnableDockerMCP(_ context.Context) error        { return nil }
func (w *sidebarHeightTestWorkspace) DisableDockerMCP() error                        { return nil }
func (w *sidebarHeightTestWorkspace) MCPReconnect(_ context.Context, _ string) error { return nil }
func (w *sidebarHeightTestWorkspace) MCPServersDisabled(_ context.Context) ([]string, error) {
	return nil, nil
}

func (w *sidebarHeightTestWorkspace) MCPSetServerDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}

func (w *sidebarHeightTestWorkspace) MCPSetServerConfigDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}

func (w *sidebarHeightTestWorkspace) MCPServersEnabled(_ context.Context) ([]string, error) {
	return nil, nil
}

func (w *sidebarHeightTestWorkspace) MCPStartServer(_ context.Context, _ string) error { return nil }

func (w *sidebarHeightTestWorkspace) MCPAuthenticate(_ context.Context, _ string) error { return nil }

func (w *sidebarHeightTestWorkspace) MCPPendingAuth() []mcp.PendingAuthServer { return nil }

func (w *sidebarHeightTestWorkspace) MCPAuthURL(_ string) string { return "" }

func (w *sidebarHeightTestWorkspace) SkillsDisabled(_ context.Context) ([]string, error) {
	return nil, nil
}

func (w *sidebarHeightTestWorkspace) SkillSetDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}

func (w *sidebarHeightTestWorkspace) SkillsEnabled(_ context.Context) ([]string, error) {
	return nil, nil
}

func (w *sidebarHeightTestWorkspace) SkillSetConfigDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}
