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
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/scheduler"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/skills"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/workspace"
	"github.com/stretchr/testify/require"
)

type historyWorkspace struct {
	workspace.Workspace
}

func (historyWorkspace) Config() *config.Config {
	return &config.Config{}
}

func (historyWorkspace) PermissionMode() permission.PermissionMode {
	return permission.PermissionModeNormal
}

func TestHistoryBangCommandStripsPrefixWhileAlreadyInBangMode(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.com.Workspace = &historyWorkspace{}
	u.promptHistory.messages = []string{"!echo one", "!echo two"}
	u.promptHistory.index = -1

	require.True(t, u.historyPrev())
	require.True(t, u.bangMode)
	require.Equal(t, "echo one", u.textarea.Value())

	require.True(t, u.historyPrev())
	require.True(t, u.bangMode)
	require.Equal(t, "echo two", u.textarea.Value())
}

// Workspace methods these tests never drive, stubbed so the fake keeps
// satisfying the interface as it grows.
func (w *historyWorkspace) CreateSession(_ context.Context, _ string) (session.Session, error) {
	return session.Session{}, nil
}

func (w *historyWorkspace) GetSession(_ context.Context, _ string) (session.Session, error) {
	return session.Session{}, nil
}

func (w *historyWorkspace) ListSessions(_ context.Context) ([]session.Session, error) {
	return nil, nil
}

func (w *historyWorkspace) ListChildSessions(_ context.Context, _ string) ([]session.Session, error) {
	return nil, nil
}

func (w *historyWorkspace) ListAllChildSessions(_ context.Context) ([]session.Session, error) {
	return nil, nil
}

func (w *historyWorkspace) SaveSession(_ context.Context, _ session.Session) (session.Session, error) {
	return session.Session{}, nil
}

func (w *historyWorkspace) SetSessionChannel(_ context.Context, _ string, _ string) (session.Session, error) {
	return session.Session{}, nil
}
func (w *historyWorkspace) DeleteSession(_ context.Context, _ string) error    { return nil }
func (w *historyWorkspace) CreateAgentToolSessionID(_ string, _ string) string { return "" }
func (w *historyWorkspace) ParseAgentToolSessionID(_ string) (string, string, bool) {
	return "", "", false
}
func (w *historyWorkspace) SetCurrentSession(_ context.Context, _ string) error { return nil }
func (w *historyWorkspace) ListMessages(_ context.Context, _ string) ([]message.Message, error) {
	return nil, nil
}

func (w *historyWorkspace) ListUserMessages(_ context.Context, _ string) ([]message.Message, error) {
	return nil, nil
}

func (w *historyWorkspace) ListAllUserMessages(_ context.Context) ([]message.Message, error) {
	return nil, nil
}
func (w *historyWorkspace) RoutesChannelEvents() bool { return false }
func (w *historyWorkspace) AgentRun(_ context.Context, _ string, _ string, _ ...message.Attachment) error {
	return nil
}

func (w *historyWorkspace) AgentRunChannel(_ context.Context, _ string, _ string, _ string, _ ...message.Attachment) error {
	return nil
}

func (w *historyWorkspace) AgentRunShellCommand(_ context.Context, _ string, _ string, _ int, _ func(string), _ bool) (proto.ShellCommandResponse, error) {
	return proto.ShellCommandResponse{}, nil
}
func (w *historyWorkspace) AgentIsBusy() bool                                { return false }
func (w *historyWorkspace) AgentIsSessionBusy(_ string) bool                 { return false }
func (w *historyWorkspace) AgentModel() workspace.AgentModel                 { return workspace.AgentModel{} }
func (w *historyWorkspace) AgentIsReady() bool                               { return false }
func (w *historyWorkspace) AgentReadyErr() error                             { return nil }
func (w *historyWorkspace) AgentQueuedPrompts(_ string) int                  { return 0 }
func (w *historyWorkspace) AgentQueuedPromptsList(_ string) []string         { return nil }
func (w *historyWorkspace) AgentRunningBackgroundJobs(_ string) int          { return 0 }
func (w *historyWorkspace) AgentListCronTasks(_ string) []scheduler.Task     { return nil }
func (w *historyWorkspace) AgentSetMain(_ string) error                      { return nil }
func (w *historyWorkspace) AgentSummarize(_ context.Context, _ string) error { return nil }
func (w *historyWorkspace) UpdateAgentModel(_ context.Context) error         { return nil }
func (w *historyWorkspace) SetSessionModel(_ context.Context, _ string, _ config.SelectedModel) error {
	return nil
}

func (w *historyWorkspace) AgentSessionStatus(_ string) (bool, workspace.AgentModel) {
	return false, workspace.AgentModel{}
}
func (w *historyWorkspace) InitCoderAgent(_ context.Context) error               { return nil }
func (w *historyWorkspace) InitCoderAgentNonInteractive(_ context.Context) error { return nil }
func (w *historyWorkspace) GetDefaultSmallModel(_ string) config.SelectedModel {
	return config.SelectedModel{}
}
func (w *historyWorkspace) PermissionGrant(_ permission.PermissionRequest) bool { return false }
func (w *historyWorkspace) PermissionGrantPersistent(_ permission.PermissionRequest) bool {
	return false
}
func (w *historyWorkspace) PermissionDeny(_ permission.PermissionRequest) bool { return false }
func (w *historyWorkspace) HostContext(_ context.Context) (proto.HostContext, error) {
	return proto.HostContext{}, nil
}
func (w *historyWorkspace) QuestionAnswer(_ string, _ []question.Answer) bool { return false }
func (w *historyWorkspace) QuestionCancel(_ string) bool                      { return false }
func (w *historyWorkspace) PinentryRespond(_ string, _ string) bool           { return false }
func (w *historyWorkspace) PinentryCancel(_ string) bool                      { return false }
func (w *historyWorkspace) SSHRespond(_ string, _ string) bool                { return false }
func (w *historyWorkspace) SSHCancel(_ string) bool                           { return false }
func (w *historyWorkspace) FileTrackerLastReadTime(_ context.Context, _ string, _ string) time.Time {
	return time.Time{}
}

func (w *historyWorkspace) FileTrackerListReadFiles(_ context.Context, _ string) ([]string, error) {
	return nil, nil
}

func (w *historyWorkspace) ListSessionHistory(_ context.Context, _ string) ([]history.File, error) {
	return nil, nil
}
func (w *historyWorkspace) ListAgentTasks(_ string) []workspace.AgentTask { return nil }
func (w *historyWorkspace) AgentTask(_ string) (workspace.AgentTask, bool) {
	return workspace.AgentTask{}, false
}

func (w *historyWorkspace) AgentTaskByHandle(_ string, _ string) (workspace.AgentTask, bool) {
	return workspace.AgentTask{}, false
}

func (w *historyWorkspace) SendAgentMessage(_ context.Context, _ string, _ string, _ string, _ []message.Attachment) error {
	return nil
}
func (w *historyWorkspace) CancelAgentTask(_ context.Context, _ string) error { return nil }
func (w *historyWorkspace) LSPGetStates() map[string]workspace.LSPClientInfo {
	return map[string]workspace.LSPClientInfo{}
}

func (w *historyWorkspace) LSPGetDiagnosticCounts(_ string) lsp.DiagnosticCounts {
	return lsp.DiagnosticCounts{}
}
func (w *historyWorkspace) ShouldOnboard() bool                         { return false }
func (w *historyWorkspace) WorkingDir() string                          { return "" }
func (w *historyWorkspace) GitBranch(_ context.Context) (string, error) { return "", nil }
func (w *historyWorkspace) Resolver() config.VariableResolver           { return nil }
func (w *historyWorkspace) LoadDiagnostics() []config.LoadDiagnostic    { return nil }
func (w *historyWorkspace) UpdatePreferredModel(_ config.Scope, _ config.SelectedModelType, _ config.SelectedModel) error {
	return nil
}
func (w *historyWorkspace) SetCompactMode(_ config.Scope, _ bool) error             { return nil }
func (w *historyWorkspace) SetProviderAPIKey(_ config.Scope, _ string, _ any) error { return nil }
func (w *historyWorkspace) SetConfigField(_ config.Scope, _ string, _ any) error    { return nil }
func (w *historyWorkspace) SetConfigFields(_ config.Scope, _ map[string]any) error  { return nil }
func (w *historyWorkspace) RemoveConfigField(_ config.Scope, _ string) error        { return nil }
func (w *historyWorkspace) ImportCopilot() (*oauth.Token, bool)                     { return nil, false }

func (w *historyWorkspace) RefreshOAuthToken(_ context.Context, _ config.Scope, _ string) error {
	return nil
}
func (w *historyWorkspace) ProjectNeedsInitialization() (bool, error) { return false, nil }
func (w *historyWorkspace) MarkProjectInitialized() error             { return nil }
func (w *historyWorkspace) InitializePrompt() (string, error)         { return "", nil }
func (w *historyWorkspace) ListSkills(_ context.Context) ([]skills.CatalogEntry, error) {
	return nil, nil
}

func (w *historyWorkspace) ReadSkill(_ context.Context, _ string) ([]byte, skills.SkillReadResult, error) {
	return nil, skills.SkillReadResult{}, nil
}
func (w *historyWorkspace) ReloadSkills() error                                 { return nil }
func (w *historyWorkspace) ReloadModelDiscovery(_ context.Context) (int, error) { return 0, nil }
func (w *historyWorkspace) GetSkillStates() []*skills.SkillState                { return nil }
func (w *historyWorkspace) MCPGetStates() map[string]mcptools.ClientInfo {
	return map[string]mcptools.ClientInfo{}
}

func (w *historyWorkspace) ReadMCPResource(_ context.Context, _ string, _ string) ([]workspace.MCPResourceContents, error) {
	return nil, nil
}

func (w *historyWorkspace) ListMCPPrompts(_ context.Context) ([]commands.MCPPrompt, error) {
	return nil, nil
}

func (w *historyWorkspace) CallMCPTool(_ context.Context, _ string, _ string, _ map[string]any) (workspace.MCPToolCallResult, error) {
	return workspace.MCPToolCallResult{}, nil
}

func (w *historyWorkspace) GetMCPPrompt(_ string, _ string, _ map[string]string) (string, error) {
	return "", nil
}
func (w *historyWorkspace) EnableDockerMCP(_ context.Context) error                { return nil }
func (w *historyWorkspace) DisableDockerMCP() error                                { return nil }
func (w *historyWorkspace) MCPReconnect(_ context.Context, _ string) error         { return nil }
func (w *historyWorkspace) MCPServersDisabled(_ context.Context) ([]string, error) { return nil, nil }

func (w *historyWorkspace) MCPSetServerDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}

func (w *historyWorkspace) MCPSetServerConfigDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}

func (w *historyWorkspace) MCPServersEnabled(_ context.Context) ([]string, error) { return nil, nil }

func (w *historyWorkspace) MCPStartServer(_ context.Context, _ string) error { return nil }

func (w *historyWorkspace) MCPAuthenticate(_ context.Context, _ string) error { return nil }

func (w *historyWorkspace) MCPPendingAuth() []mcptools.PendingAuthServer       { return nil }
func (w *historyWorkspace) MCPAuthURL(_ string) string                         { return "" }
func (w *historyWorkspace) SkillsDisabled(_ context.Context) ([]string, error) { return nil, nil }

func (w *historyWorkspace) SkillSetDisabled(_ context.Context, _ string, _ bool) error { return nil }

func (w *historyWorkspace) SkillsEnabled(_ context.Context) ([]string, error) { return nil, nil }

func (w *historyWorkspace) SkillSetConfigDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}
