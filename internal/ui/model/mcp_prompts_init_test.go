package model

import (
	"context"
	"testing"
	"time"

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

	tea "charm.land/bubbletea/v2"

	mcptools "github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/textarea"
	"github.com/charmbracelet/crush/internal/workspace"
	"github.com/stretchr/testify/require"
)

// mcpPromptWorkspace serves a fixed set of MCP prompts, standing in for
// connected servers that advertise them.
type mcpPromptWorkspace struct {
	workspace.Workspace
	prompts []commands.MCPPrompt
	dataDir string
	calls   int
}

func (w *mcpPromptWorkspace) AgentIsReady() bool   { return true }
func (w *mcpPromptWorkspace) AgentReadyErr() error { return nil }

// Init fans out to the other loaders too, and loadCustomCommands reads
// Options.DataDirectory, so this has to be a real (if empty) config.
func (w *mcpPromptWorkspace) Config() *config.Config {
	return &config.Config{Options: &config.Options{DataDirectory: w.dataDir}}
}

func (w *mcpPromptWorkspace) ListMCPPrompts(context.Context) ([]commands.MCPPrompt, error) {
	w.calls++
	return w.prompts, nil
}

// The rest of what Init touches, stubbed to their empty results.
func (w *mcpPromptWorkspace) LSPGetStates() map[string]workspace.LSPClientInfo {
	return nil
}

func (w *mcpPromptWorkspace) MCPGetStates() map[string]mcptools.ClientInfo {
	return nil
}

// TestInitLoadsMCPPrompts pins MCP prompt loading into startup.
//
// m.mcpPrompts used to be populated from exactly one place — the
// mcp.EventStateChanged branch of the pubsub handler. Servers publish that
// event as they connect, which normally happens before this model is
// subscribed to the bus, so the event was missed and the field stayed nil for
// the entire session. The commands dialog then hid its MCP Prompts category
// outright, because commandsRadioView renders an empty string when there are
// no user commands and no prompts, and every server's prompts were
// unreachable from the UI even though the whole pipeline behind them worked.
func TestInitLoadsMCPPrompts(t *testing.T) {
	t.Parallel()

	ws := &mcpPromptWorkspace{
		dataDir: t.TempDir(),
		prompts: []commands.MCPPrompt{
			{ID: "cairn:run_capture", PromptID: "run_capture", ClientID: "cairn"},
			{ID: "gitea:review", PromptID: "review", ClientID: "gitea"},
		},
	}
	com := common.DefaultCommon(ws)
	m := &UI{
		com:      com,
		status:   NewStatus(com, nil),
		chat:     NewChat(com, config.ScrollbarDefault),
		textarea: textarea.New(),
		state:    uiChat,
		focus:    uiFocusEditor,
		width:    140,
		height:   45,
	}

	require.Empty(t, m.mcpPrompts, "precondition: nothing loaded before Init")

	// Init must schedule the load without depending on any MCP event.
	runInitCmds(t, m, m.Init())

	require.Positive(t, ws.calls, "Init must ask the workspace for MCP prompts")
	require.Len(t, m.mcpPrompts, 2,
		"prompts must be available without waiting for an mcp.EventStateChanged")
}

// runInitCmds executes the commands Init returned and feeds any
// mcpPromptsLoadedMsg back through Update, mirroring the runtime loop.
func runInitCmds(t *testing.T, m *UI, cmd tea.Cmd) {
	t.Helper()
	if cmd == nil {
		return
	}
	var run func(tea.Cmd)
	run = func(c tea.Cmd) {
		if c == nil {
			return
		}
		// Init fans out to every startup loader, and the others want a far
		// fuller workspace than this fixture builds. Isolate each command so
		// a sibling's missing stub cannot mask the one assertion here —
		// which is that Init asks for MCP prompts at all.
		var msg tea.Msg
		func() {
			defer func() { _ = recover() }()
			msg = c()
		}()
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, sub := range batch {
				run(sub)
			}
			return
		}
		if loaded, ok := msg.(mcpPromptsLoadedMsg); ok {
			m.mcpPrompts = loaded.Prompts
		}
	}
	run(cmd)
}

// Workspace methods these tests never drive, stubbed so the fake keeps
// satisfying the interface as it grows.
func (w *mcpPromptWorkspace) CreateSession(_ context.Context, _ string) (session.Session, error) {
	return session.Session{}, nil
}

func (w *mcpPromptWorkspace) GetSession(_ context.Context, _ string) (session.Session, error) {
	return session.Session{}, nil
}

func (w *mcpPromptWorkspace) ListSessions(_ context.Context) ([]session.Session, error) {
	return nil, nil
}

func (w *mcpPromptWorkspace) ListChildSessions(_ context.Context, _ string) ([]session.Session, error) {
	return nil, nil
}

func (w *mcpPromptWorkspace) ListAllChildSessions(_ context.Context) ([]session.Session, error) {
	return nil, nil
}

func (w *mcpPromptWorkspace) SaveSession(_ context.Context, _ session.Session) (session.Session, error) {
	return session.Session{}, nil
}

func (w *mcpPromptWorkspace) SetSessionChannel(_ context.Context, _ string, _ string) (session.Session, error) {
	return session.Session{}, nil
}
func (w *mcpPromptWorkspace) DeleteSession(_ context.Context, _ string) error    { return nil }
func (w *mcpPromptWorkspace) CreateAgentToolSessionID(_ string, _ string) string { return "" }
func (w *mcpPromptWorkspace) ParseAgentToolSessionID(_ string) (string, string, bool) {
	return "", "", false
}
func (w *mcpPromptWorkspace) SetCurrentSession(_ context.Context, _ string) error { return nil }
func (w *mcpPromptWorkspace) ListMessages(_ context.Context, _ string) ([]message.Message, error) {
	return nil, nil
}

func (w *mcpPromptWorkspace) ListUserMessages(_ context.Context, _ string) ([]message.Message, error) {
	return nil, nil
}

func (w *mcpPromptWorkspace) ListAllUserMessages(_ context.Context) ([]message.Message, error) {
	return nil, nil
}
func (w *mcpPromptWorkspace) RoutesChannelEvents() bool { return false }
func (w *mcpPromptWorkspace) AgentRun(_ context.Context, _ string, _ string, _ ...message.Attachment) error {
	return nil
}

func (w *mcpPromptWorkspace) AgentRunChannel(_ context.Context, _ string, _ string, _ string, _ ...message.Attachment) error {
	return nil
}

func (w *mcpPromptWorkspace) AgentRunShellCommand(_ context.Context, _ string, _ string, _ int, _ func(string), _ bool) (proto.ShellCommandResponse, error) {
	return proto.ShellCommandResponse{}, nil
}
func (w *mcpPromptWorkspace) AgentIsBusy() bool                                { return false }
func (w *mcpPromptWorkspace) AgentIsSessionBusy(_ string) bool                 { return false }
func (w *mcpPromptWorkspace) AgentModel() workspace.AgentModel                 { return workspace.AgentModel{} }
func (w *mcpPromptWorkspace) AgentQueuedPrompts(_ string) int                  { return 0 }
func (w *mcpPromptWorkspace) AgentQueuedPromptsList(_ string) []string         { return nil }
func (w *mcpPromptWorkspace) AgentRunningBackgroundJobs(_ string) int          { return 0 }
func (w *mcpPromptWorkspace) AgentListCronTasks(_ string) []scheduler.Task     { return nil }
func (w *mcpPromptWorkspace) AgentSetMain(_ string) error                      { return nil }
func (w *mcpPromptWorkspace) AgentSummarize(_ context.Context, _ string) error { return nil }
func (w *mcpPromptWorkspace) UpdateAgentModel(_ context.Context) error         { return nil }
func (w *mcpPromptWorkspace) SetSessionModel(_ context.Context, _ string, _ config.SelectedModel) error {
	return nil
}

func (w *mcpPromptWorkspace) AgentSessionStatus(_ string) (bool, workspace.AgentModel) {
	return false, workspace.AgentModel{}
}
func (w *mcpPromptWorkspace) InitCoderAgent(_ context.Context) error               { return nil }
func (w *mcpPromptWorkspace) InitCoderAgentNonInteractive(_ context.Context) error { return nil }
func (w *mcpPromptWorkspace) GetDefaultSmallModel(_ string) config.SelectedModel {
	return config.SelectedModel{}
}
func (w *mcpPromptWorkspace) PermissionGrant(_ permission.PermissionRequest) bool { return false }
func (w *mcpPromptWorkspace) PermissionGrantPersistent(_ permission.PermissionRequest) bool {
	return false
}
func (w *mcpPromptWorkspace) PermissionDeny(_ permission.PermissionRequest) bool { return false }
func (w *mcpPromptWorkspace) PermissionMode() permission.PermissionMode {
	return permission.PermissionModeNormal
}

func (w *mcpPromptWorkspace) HostContext(_ context.Context) (proto.HostContext, error) {
	return proto.HostContext{}, nil
}
func (w *mcpPromptWorkspace) QuestionAnswer(_ string, _ []question.Answer) bool { return false }
func (w *mcpPromptWorkspace) QuestionCancel(_ string) bool                      { return false }
func (w *mcpPromptWorkspace) PinentryRespond(_ string, _ string) bool           { return false }
func (w *mcpPromptWorkspace) PinentryCancel(_ string) bool                      { return false }
func (w *mcpPromptWorkspace) SSHRespond(_ string, _ string) bool                { return false }
func (w *mcpPromptWorkspace) SSHCancel(_ string) bool                           { return false }
func (w *mcpPromptWorkspace) FileTrackerLastReadTime(_ context.Context, _ string, _ string) time.Time {
	return time.Time{}
}

func (w *mcpPromptWorkspace) FileTrackerListReadFiles(_ context.Context, _ string) ([]string, error) {
	return nil, nil
}

func (w *mcpPromptWorkspace) ListSessionHistory(_ context.Context, _ string) ([]history.File, error) {
	return nil, nil
}
func (w *mcpPromptWorkspace) ListAgentTasks(_ string) []workspace.AgentTask { return nil }
func (w *mcpPromptWorkspace) AgentTask(_ string) (workspace.AgentTask, bool) {
	return workspace.AgentTask{}, false
}

func (w *mcpPromptWorkspace) AgentTaskByHandle(_ string, _ string) (workspace.AgentTask, bool) {
	return workspace.AgentTask{}, false
}

func (w *mcpPromptWorkspace) SendAgentMessage(_ context.Context, _ string, _ string, _ string, _ []message.Attachment) error {
	return nil
}
func (w *mcpPromptWorkspace) CancelAgentTask(_ context.Context, _ string) error { return nil }
func (w *mcpPromptWorkspace) LSPGetDiagnosticCounts(_ string) lsp.DiagnosticCounts {
	return lsp.DiagnosticCounts{}
}
func (w *mcpPromptWorkspace) ShouldOnboard() bool                         { return false }
func (w *mcpPromptWorkspace) WorkingDir() string                          { return "" }
func (w *mcpPromptWorkspace) GitBranch(_ context.Context) (string, error) { return "", nil }
func (w *mcpPromptWorkspace) Resolver() config.VariableResolver           { return nil }
func (w *mcpPromptWorkspace) LoadDiagnostics() []config.LoadDiagnostic    { return nil }
func (w *mcpPromptWorkspace) UpdatePreferredModel(_ config.Scope, _ config.SelectedModelType, _ config.SelectedModel) error {
	return nil
}
func (w *mcpPromptWorkspace) SetCompactMode(_ config.Scope, _ bool) error             { return nil }
func (w *mcpPromptWorkspace) SetProviderAPIKey(_ config.Scope, _ string, _ any) error { return nil }
func (w *mcpPromptWorkspace) SetConfigField(_ config.Scope, _ string, _ any) error    { return nil }
func (w *mcpPromptWorkspace) SetConfigFields(_ config.Scope, _ map[string]any) error  { return nil }
func (w *mcpPromptWorkspace) RemoveConfigField(_ config.Scope, _ string) error        { return nil }
func (w *mcpPromptWorkspace) ImportCopilot() (*oauth.Token, bool)                     { return nil, false }

func (w *mcpPromptWorkspace) RefreshOAuthToken(_ context.Context, _ config.Scope, _ string) error {
	return nil
}
func (w *mcpPromptWorkspace) ProjectNeedsInitialization() (bool, error) { return false, nil }
func (w *mcpPromptWorkspace) MarkProjectInitialized() error             { return nil }
func (w *mcpPromptWorkspace) InitializePrompt() (string, error)         { return "", nil }
func (w *mcpPromptWorkspace) ListSkills(_ context.Context) ([]skills.CatalogEntry, error) {
	return nil, nil
}

func (w *mcpPromptWorkspace) ReadSkill(_ context.Context, _ string) ([]byte, skills.SkillReadResult, error) {
	return nil, skills.SkillReadResult{}, nil
}
func (w *mcpPromptWorkspace) ReloadSkills() error                                 { return nil }
func (w *mcpPromptWorkspace) ReloadModelDiscovery(_ context.Context) (int, error) { return 0, nil }
func (w *mcpPromptWorkspace) GetSkillStates() []*skills.SkillState                { return nil }
func (w *mcpPromptWorkspace) ReadMCPResource(_ context.Context, _ string, _ string) ([]workspace.MCPResourceContents, error) {
	return nil, nil
}

func (w *mcpPromptWorkspace) CallMCPTool(_ context.Context, _ string, _ string, _ map[string]any) (workspace.MCPToolCallResult, error) {
	return workspace.MCPToolCallResult{}, nil
}

func (w *mcpPromptWorkspace) GetMCPPrompt(_ string, _ string, _ map[string]string) (string, error) {
	return "", nil
}
func (w *mcpPromptWorkspace) EnableDockerMCP(_ context.Context) error                { return nil }
func (w *mcpPromptWorkspace) DisableDockerMCP() error                                { return nil }
func (w *mcpPromptWorkspace) MCPReconnect(_ context.Context, _ string) error         { return nil }
func (w *mcpPromptWorkspace) MCPServersDisabled(_ context.Context) ([]string, error) { return nil, nil }

func (w *mcpPromptWorkspace) MCPSetServerDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}

func (w *mcpPromptWorkspace) MCPSetServerConfigDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}

func (w *mcpPromptWorkspace) MCPServersEnabled(_ context.Context) ([]string, error) { return nil, nil }

func (w *mcpPromptWorkspace) MCPStartServer(_ context.Context, _ string) error { return nil }

func (w *mcpPromptWorkspace) MCPAuthenticate(_ context.Context, _ string) error { return nil }

func (w *mcpPromptWorkspace) MCPPendingAuth() []mcptools.PendingAuthServer { return nil }

func (w *mcpPromptWorkspace) MCPAuthURL(_ string) string { return "" }

func (w *mcpPromptWorkspace) SkillsDisabled(_ context.Context) ([]string, error) { return nil, nil }

func (w *mcpPromptWorkspace) SkillSetDisabled(_ context.Context, _ string, _ bool) error { return nil }

func (w *mcpPromptWorkspace) SkillsEnabled(_ context.Context) ([]string, error) { return nil, nil }

func (w *mcpPromptWorkspace) SkillSetConfigDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}
