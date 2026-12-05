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
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/skills"

	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/charmbracelet/crush/internal/workspace"
)

// diagnosticsWorkspace is a workspace.Workspace stub that serves fixed
// load diagnostics; the embedded interface panics on anything else.
type diagnosticsWorkspace struct {
	workspace.Workspace
	diags []config.LoadDiagnostic
}

func (w *diagnosticsWorkspace) LoadDiagnostics() []config.LoadDiagnostic { return w.diags }

// newDiagnosticsUI builds the smallest UI the notice reads: a Common
// around the stub, without DefaultCommon's theme lookup through
// Workspace.Config.
func newDiagnosticsUI(ws workspace.Workspace) *UI {
	return &UI{com: &common.Common{Workspace: ws}}
}

// The config load's agent-definition diagnostics become one startup
// warning in the status bar (#560): the first in full, the rest counted,
// and nothing at all when the load was clean.
func TestLoadDiagnosticsNotice(t *testing.T) {
	t.Parallel()

	rev := config.LoadDiagnostic{
		Severity: config.DiagnosticWarning,
		Agent:    "rev",
		Message:  "cannot be dispatched: agents.rev.card: must use https; plain http is allowed only for loopback hosts",
	}
	worker := config.LoadDiagnostic{
		Severity: config.DiagnosticWarning,
		Agent:    "worker",
		Message:  "agents.worker.workspace: parsed but not honored by a builtin-runtime agent",
	}

	t.Run("no diagnostics, no notice", func(t *testing.T) {
		t.Parallel()
		m := newDiagnosticsUI(&diagnosticsWorkspace{})
		require.Nil(t, m.loadDiagnosticsNotice())
	})

	t.Run("no workspace, no notice", func(t *testing.T) {
		t.Parallel()
		m := newDiagnosticsUI(nil)
		require.Nil(t, m.loadDiagnosticsNotice())
	})

	t.Run("one diagnostic is shown in full", func(t *testing.T) {
		t.Parallel()
		m := newDiagnosticsUI(&diagnosticsWorkspace{diags: []config.LoadDiagnostic{rev}})
		msg, ok := m.loadDiagnosticsNotice().(util.InfoMsg)
		require.True(t, ok, "the notice is a status-bar info message")
		require.Equal(t, util.InfoTypeWarn, msg.Type)
		require.Equal(t, loadDiagnosticsTTL, msg.TTL)
		require.Equal(t, `Agent "rev": cannot be dispatched: agents.rev.card: must use https; plain http is allowed only for loopback hosts (see crush.log)`, msg.Msg)
	})

	t.Run("several diagnostics show the first and count the rest", func(t *testing.T) {
		t.Parallel()
		m := newDiagnosticsUI(&diagnosticsWorkspace{diags: []config.LoadDiagnostic{rev, worker, worker}})
		msg, ok := m.loadDiagnosticsNotice().(util.InfoMsg)
		require.True(t, ok)
		require.Equal(t, util.InfoTypeWarn, msg.Type)
		require.Equal(t, `Agent "rev": cannot be dispatched: agents.rev.card: must use https; plain http is allowed only for loopback hosts (+2 more in crush.log)`, msg.Msg)
	})

	t.Run("a diagnostic that names no agent is shown without an agent", func(t *testing.T) {
		t.Parallel()
		allowed := config.LoadDiagnostic{
			Severity: config.DiagnosticWarning,
			Message:  "ignoring allow-commands entries not in the default banned list: shh",
		}
		m := newDiagnosticsUI(&diagnosticsWorkspace{diags: []config.LoadDiagnostic{allowed}})
		msg, ok := m.loadDiagnosticsNotice().(util.InfoMsg)
		require.True(t, ok, "the notice is a status-bar info message")
		require.Equal(t, util.InfoTypeWarn, msg.Type)
		require.Equal(t, `ignoring allow-commands entries not in the default banned list: shh (see crush.log)`, msg.Msg)
	})
}

// Workspace methods these tests never drive, stubbed so the fake keeps
// satisfying the interface as it grows.
func (w *diagnosticsWorkspace) CreateSession(_ context.Context, _ string) (session.Session, error) {
	return session.Session{}, nil
}

func (w *diagnosticsWorkspace) GetSession(_ context.Context, _ string) (session.Session, error) {
	return session.Session{}, nil
}

func (w *diagnosticsWorkspace) ListSessions(_ context.Context) ([]session.Session, error) {
	return nil, nil
}

func (w *diagnosticsWorkspace) ListChildSessions(_ context.Context, _ string) ([]session.Session, error) {
	return nil, nil
}

func (w *diagnosticsWorkspace) ListAllChildSessions(_ context.Context) ([]session.Session, error) {
	return nil, nil
}

func (w *diagnosticsWorkspace) SaveSession(_ context.Context, _ session.Session) (session.Session, error) {
	return session.Session{}, nil
}

func (w *diagnosticsWorkspace) SetSessionChannel(_ context.Context, _ string, _ string) (session.Session, error) {
	return session.Session{}, nil
}
func (w *diagnosticsWorkspace) DeleteSession(_ context.Context, _ string) error    { return nil }
func (w *diagnosticsWorkspace) CreateAgentToolSessionID(_ string, _ string) string { return "" }
func (w *diagnosticsWorkspace) ParseAgentToolSessionID(_ string) (string, string, bool) {
	return "", "", false
}
func (w *diagnosticsWorkspace) SetCurrentSession(_ context.Context, _ string) error { return nil }
func (w *diagnosticsWorkspace) ListMessages(_ context.Context, _ string) ([]message.Message, error) {
	return nil, nil
}

func (w *diagnosticsWorkspace) ListUserMessages(_ context.Context, _ string) ([]message.Message, error) {
	return nil, nil
}

func (w *diagnosticsWorkspace) ListAllUserMessages(_ context.Context) ([]message.Message, error) {
	return nil, nil
}
func (w *diagnosticsWorkspace) RoutesChannelEvents() bool { return false }
func (w *diagnosticsWorkspace) AgentRun(_ context.Context, _ string, _ string, _ ...message.Attachment) error {
	return nil
}

func (w *diagnosticsWorkspace) AgentRunChannel(_ context.Context, _ string, _ string, _ string, _ ...message.Attachment) error {
	return nil
}

func (w *diagnosticsWorkspace) AgentRunShellCommand(_ context.Context, _ string, _ string, _ int, _ func(string), _ bool) (proto.ShellCommandResponse, error) {
	return proto.ShellCommandResponse{}, nil
}
func (w *diagnosticsWorkspace) AgentIsBusy() bool                                { return false }
func (w *diagnosticsWorkspace) AgentIsSessionBusy(_ string) bool                 { return false }
func (w *diagnosticsWorkspace) AgentModel() workspace.AgentModel                 { return workspace.AgentModel{} }
func (w *diagnosticsWorkspace) AgentIsReady() bool                               { return false }
func (w *diagnosticsWorkspace) AgentReadyErr() error                             { return nil }
func (w *diagnosticsWorkspace) AgentQueuedPrompts(_ string) int                  { return 0 }
func (w *diagnosticsWorkspace) AgentQueuedPromptsList(_ string) []string         { return nil }
func (w *diagnosticsWorkspace) AgentRunningBackgroundJobs(_ string) int          { return 0 }
func (w *diagnosticsWorkspace) AgentListCronTasks(_ string) []scheduler.Task     { return nil }
func (w *diagnosticsWorkspace) AgentSetMain(_ string) error                      { return nil }
func (w *diagnosticsWorkspace) AgentSummarize(_ context.Context, _ string) error { return nil }
func (w *diagnosticsWorkspace) UpdateAgentModel(_ context.Context) error         { return nil }
func (w *diagnosticsWorkspace) SetSessionModel(_ context.Context, _ string, _ config.SelectedModel) error {
	return nil
}

func (w *diagnosticsWorkspace) AgentSessionStatus(_ string) (bool, workspace.AgentModel) {
	return false, workspace.AgentModel{}
}
func (w *diagnosticsWorkspace) InitCoderAgent(_ context.Context) error               { return nil }
func (w *diagnosticsWorkspace) InitCoderAgentNonInteractive(_ context.Context) error { return nil }
func (w *diagnosticsWorkspace) GetDefaultSmallModel(_ string) config.SelectedModel {
	return config.SelectedModel{}
}
func (w *diagnosticsWorkspace) PermissionGrant(_ permission.PermissionRequest) bool { return false }
func (w *diagnosticsWorkspace) PermissionGrantPersistent(_ permission.PermissionRequest) bool {
	return false
}
func (w *diagnosticsWorkspace) PermissionDeny(_ permission.PermissionRequest) bool { return false }
func (w *diagnosticsWorkspace) PermissionMode() permission.PermissionMode {
	return permission.PermissionModeNormal
}

func (w *diagnosticsWorkspace) HostContext(_ context.Context) (proto.HostContext, error) {
	return proto.HostContext{}, nil
}
func (w *diagnosticsWorkspace) QuestionAnswer(_ string, _ []question.Answer) bool { return false }
func (w *diagnosticsWorkspace) QuestionCancel(_ string) bool                      { return false }
func (w *diagnosticsWorkspace) PinentryRespond(_ string, _ string) bool           { return false }
func (w *diagnosticsWorkspace) PinentryCancel(_ string) bool                      { return false }
func (w *diagnosticsWorkspace) SSHRespond(_ string, _ string) bool                { return false }
func (w *diagnosticsWorkspace) SSHCancel(_ string) bool                           { return false }
func (w *diagnosticsWorkspace) FileTrackerLastReadTime(_ context.Context, _ string, _ string) time.Time {
	return time.Time{}
}

func (w *diagnosticsWorkspace) FileTrackerListReadFiles(_ context.Context, _ string) ([]string, error) {
	return nil, nil
}

func (w *diagnosticsWorkspace) ListSessionHistory(_ context.Context, _ string) ([]history.File, error) {
	return nil, nil
}
func (w *diagnosticsWorkspace) ListAgentTasks(_ string) []workspace.AgentTask { return nil }
func (w *diagnosticsWorkspace) AgentTask(_ string) (workspace.AgentTask, bool) {
	return workspace.AgentTask{}, false
}

func (w *diagnosticsWorkspace) AgentTaskByHandle(_ string, _ string) (workspace.AgentTask, bool) {
	return workspace.AgentTask{}, false
}

func (w *diagnosticsWorkspace) SendAgentMessage(_ context.Context, _ string, _ string, _ string, _ []message.Attachment) error {
	return nil
}
func (w *diagnosticsWorkspace) CancelAgentTask(_ context.Context, _ string) error { return nil }
func (w *diagnosticsWorkspace) LSPGetStates() map[string]workspace.LSPClientInfo {
	return map[string]workspace.LSPClientInfo{}
}

func (w *diagnosticsWorkspace) LSPGetDiagnosticCounts(_ string) lsp.DiagnosticCounts {
	return lsp.DiagnosticCounts{}
}
func (w *diagnosticsWorkspace) Config() *config.Config                      { return nil }
func (w *diagnosticsWorkspace) ShouldOnboard() bool                         { return false }
func (w *diagnosticsWorkspace) WorkingDir() string                          { return "" }
func (w *diagnosticsWorkspace) GitBranch(_ context.Context) (string, error) { return "", nil }
func (w *diagnosticsWorkspace) Resolver() config.VariableResolver           { return nil }
func (w *diagnosticsWorkspace) UpdatePreferredModel(_ config.Scope, _ config.SelectedModelType, _ config.SelectedModel) error {
	return nil
}

func (w *diagnosticsWorkspace) SetCompactMode(_ config.Scope, _ bool) error { return nil }

func (w *diagnosticsWorkspace) SetProviderAPIKey(_ config.Scope, _ string, _ any) error { return nil }

func (w *diagnosticsWorkspace) SetConfigField(_ config.Scope, _ string, _ any) error { return nil }

func (w *diagnosticsWorkspace) SetConfigFields(_ config.Scope, _ map[string]any) error { return nil }

func (w *diagnosticsWorkspace) RemoveConfigField(_ config.Scope, _ string) error { return nil }

func (w *diagnosticsWorkspace) ImportCopilot() (*oauth.Token, bool) { return nil, false }

func (w *diagnosticsWorkspace) RefreshOAuthToken(_ context.Context, _ config.Scope, _ string) error {
	return nil
}
func (w *diagnosticsWorkspace) ProjectNeedsInitialization() (bool, error) { return false, nil }
func (w *diagnosticsWorkspace) MarkProjectInitialized() error             { return nil }
func (w *diagnosticsWorkspace) InitializePrompt() (string, error)         { return "", nil }
func (w *diagnosticsWorkspace) ListSkills(_ context.Context) ([]skills.CatalogEntry, error) {
	return nil, nil
}

func (w *diagnosticsWorkspace) ReadSkill(_ context.Context, _ string) ([]byte, skills.SkillReadResult, error) {
	return nil, skills.SkillReadResult{}, nil
}
func (w *diagnosticsWorkspace) ReloadSkills() error                                 { return nil }
func (w *diagnosticsWorkspace) ReloadModelDiscovery(_ context.Context) (int, error) { return 0, nil }
func (w *diagnosticsWorkspace) GetSkillStates() []*skills.SkillState                { return nil }
func (w *diagnosticsWorkspace) MCPGetStates() map[string]mcptools.ClientInfo {
	return map[string]mcptools.ClientInfo{}
}

func (w *diagnosticsWorkspace) ReadMCPResource(_ context.Context, _ string, _ string) ([]workspace.MCPResourceContents, error) {
	return nil, nil
}

func (w *diagnosticsWorkspace) ListMCPPrompts(_ context.Context) ([]commands.MCPPrompt, error) {
	return nil, nil
}

func (w *diagnosticsWorkspace) CallMCPTool(_ context.Context, _ string, _ string, _ map[string]any) (workspace.MCPToolCallResult, error) {
	return workspace.MCPToolCallResult{}, nil
}

func (w *diagnosticsWorkspace) GetMCPPrompt(_ string, _ string, _ map[string]string) (string, error) {
	return "", nil
}
func (w *diagnosticsWorkspace) EnableDockerMCP(_ context.Context) error        { return nil }
func (w *diagnosticsWorkspace) DisableDockerMCP() error                        { return nil }
func (w *diagnosticsWorkspace) MCPReconnect(_ context.Context, _ string) error { return nil }
func (w *diagnosticsWorkspace) MCPServersDisabled(_ context.Context) ([]string, error) {
	return nil, nil
}

func (w *diagnosticsWorkspace) MCPSetServerDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}

func (w *diagnosticsWorkspace) MCPSetServerConfigDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}

func (w *diagnosticsWorkspace) MCPServersEnabled(_ context.Context) ([]string, error) {
	return nil, nil
}
func (w *diagnosticsWorkspace) MCPStartServer(_ context.Context, _ string) error   { return nil }
func (w *diagnosticsWorkspace) MCPAuthenticate(_ context.Context, _ string) error  { return nil }
func (w *diagnosticsWorkspace) MCPPendingAuth() []mcptools.PendingAuthServer       { return nil }
func (w *diagnosticsWorkspace) MCPAuthURL(_ string) string                         { return "" }
func (w *diagnosticsWorkspace) SkillsDisabled(_ context.Context) ([]string, error) { return nil, nil }

func (w *diagnosticsWorkspace) SkillSetDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}

func (w *diagnosticsWorkspace) SkillsEnabled(_ context.Context) ([]string, error) { return nil, nil }

func (w *diagnosticsWorkspace) SkillSetConfigDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}
