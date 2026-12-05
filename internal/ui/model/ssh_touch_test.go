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

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/sshaskpass"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/workspace"
	"github.com/stretchr/testify/require"
)

type sshTouchWorkspace struct {
	workspace.Workspace
	responded *bool
}

func (w sshTouchWorkspace) SSHRespond(string, string) bool {
	*w.responded = true
	return true
}

func (sshTouchWorkspace) Config() *config.Config { return nil }

// TestSSHTouchWarningLastsUntilTouchLands verifies the security key touch
// warning is not answered or timed out early, and clears only when the
// prompt server reports that same touch resolved.
func TestSSHTouchWarningLastsUntilTouchLands(t *testing.T) {
	t.Parallel()
	ui := newTestUI()
	ui.dialog = dialog.NewOverlay()
	var responded bool
	ui.com.Workspace = &sshTouchWorkspace{responded: &responded}

	ui.handleSSHPrompt(sshaskpass.PromptRequest{ID: "t", Prompt: "Confirm user presence for key ED25519-SK"})
	require.False(t, responded, "touch notices are never answered")
	require.NotEmpty(t, ui.status.msg.Msg)
	require.Greater(t, ui.status.msg.TTL, DefaultStatusTTL)

	ui.handleSSHNotification(sshaskpass.Notification{RequestID: "other"})
	require.NotEmpty(t, ui.status.msg.Msg, "another prompt resolving keeps the warning")

	ui.handleSSHNotification(sshaskpass.Notification{RequestID: "t"})
	require.Empty(t, ui.status.msg.Msg, "the touch landing clears the warning")
}

// Workspace methods these tests never drive, stubbed so the fake keeps
// satisfying the interface as it grows.
func (w *sshTouchWorkspace) CreateSession(_ context.Context, _ string) (session.Session, error) {
	return session.Session{}, nil
}

func (w *sshTouchWorkspace) GetSession(_ context.Context, _ string) (session.Session, error) {
	return session.Session{}, nil
}

func (w *sshTouchWorkspace) ListSessions(_ context.Context) ([]session.Session, error) {
	return nil, nil
}

func (w *sshTouchWorkspace) ListChildSessions(_ context.Context, _ string) ([]session.Session, error) {
	return nil, nil
}

func (w *sshTouchWorkspace) ListAllChildSessions(_ context.Context) ([]session.Session, error) {
	return nil, nil
}

func (w *sshTouchWorkspace) SaveSession(_ context.Context, _ session.Session) (session.Session, error) {
	return session.Session{}, nil
}

func (w *sshTouchWorkspace) SetSessionChannel(_ context.Context, _ string, _ string) (session.Session, error) {
	return session.Session{}, nil
}
func (w *sshTouchWorkspace) DeleteSession(_ context.Context, _ string) error    { return nil }
func (w *sshTouchWorkspace) CreateAgentToolSessionID(_ string, _ string) string { return "" }
func (w *sshTouchWorkspace) ParseAgentToolSessionID(_ string) (string, string, bool) {
	return "", "", false
}
func (w *sshTouchWorkspace) SetCurrentSession(_ context.Context, _ string) error { return nil }
func (w *sshTouchWorkspace) ListMessages(_ context.Context, _ string) ([]message.Message, error) {
	return nil, nil
}

func (w *sshTouchWorkspace) ListUserMessages(_ context.Context, _ string) ([]message.Message, error) {
	return nil, nil
}

func (w *sshTouchWorkspace) ListAllUserMessages(_ context.Context) ([]message.Message, error) {
	return nil, nil
}
func (w *sshTouchWorkspace) RoutesChannelEvents() bool { return false }
func (w *sshTouchWorkspace) AgentRun(_ context.Context, _ string, _ string, _ ...message.Attachment) error {
	return nil
}

func (w *sshTouchWorkspace) AgentRunChannel(_ context.Context, _ string, _ string, _ string, _ ...message.Attachment) error {
	return nil
}

func (w *sshTouchWorkspace) AgentRunShellCommand(_ context.Context, _ string, _ string, _ int, _ func(string), _ bool) (proto.ShellCommandResponse, error) {
	return proto.ShellCommandResponse{}, nil
}
func (w *sshTouchWorkspace) AgentIsBusy() bool                                { return false }
func (w *sshTouchWorkspace) AgentIsSessionBusy(_ string) bool                 { return false }
func (w *sshTouchWorkspace) AgentModel() workspace.AgentModel                 { return workspace.AgentModel{} }
func (w *sshTouchWorkspace) AgentIsReady() bool                               { return false }
func (w *sshTouchWorkspace) AgentReadyErr() error                             { return nil }
func (w *sshTouchWorkspace) AgentQueuedPrompts(_ string) int                  { return 0 }
func (w *sshTouchWorkspace) AgentQueuedPromptsList(_ string) []string         { return nil }
func (w *sshTouchWorkspace) AgentRunningBackgroundJobs(_ string) int          { return 0 }
func (w *sshTouchWorkspace) AgentListCronTasks(_ string) []scheduler.Task     { return nil }
func (w *sshTouchWorkspace) AgentSetMain(_ string) error                      { return nil }
func (w *sshTouchWorkspace) AgentSummarize(_ context.Context, _ string) error { return nil }
func (w *sshTouchWorkspace) UpdateAgentModel(_ context.Context) error         { return nil }
func (w *sshTouchWorkspace) SetSessionModel(_ context.Context, _ string, _ config.SelectedModel) error {
	return nil
}

func (w *sshTouchWorkspace) AgentSessionStatus(_ string) (bool, workspace.AgentModel) {
	return false, workspace.AgentModel{}
}
func (w *sshTouchWorkspace) InitCoderAgent(_ context.Context) error               { return nil }
func (w *sshTouchWorkspace) InitCoderAgentNonInteractive(_ context.Context) error { return nil }
func (w *sshTouchWorkspace) GetDefaultSmallModel(_ string) config.SelectedModel {
	return config.SelectedModel{}
}
func (w *sshTouchWorkspace) PermissionGrant(_ permission.PermissionRequest) bool { return false }
func (w *sshTouchWorkspace) PermissionGrantPersistent(_ permission.PermissionRequest) bool {
	return false
}
func (w *sshTouchWorkspace) PermissionDeny(_ permission.PermissionRequest) bool { return false }
func (w *sshTouchWorkspace) PermissionMode() permission.PermissionMode {
	return permission.PermissionModeNormal
}

func (w *sshTouchWorkspace) HostContext(_ context.Context) (proto.HostContext, error) {
	return proto.HostContext{}, nil
}
func (w *sshTouchWorkspace) QuestionAnswer(_ string, _ []question.Answer) bool { return false }
func (w *sshTouchWorkspace) QuestionCancel(_ string) bool                      { return false }
func (w *sshTouchWorkspace) PinentryRespond(_ string, _ string) bool           { return false }
func (w *sshTouchWorkspace) PinentryCancel(_ string) bool                      { return false }
func (w *sshTouchWorkspace) SSHCancel(_ string) bool                           { return false }
func (w *sshTouchWorkspace) FileTrackerLastReadTime(_ context.Context, _ string, _ string) time.Time {
	return time.Time{}
}

func (w *sshTouchWorkspace) FileTrackerListReadFiles(_ context.Context, _ string) ([]string, error) {
	return nil, nil
}

func (w *sshTouchWorkspace) ListSessionHistory(_ context.Context, _ string) ([]history.File, error) {
	return nil, nil
}
func (w *sshTouchWorkspace) ListAgentTasks(_ string) []workspace.AgentTask { return nil }
func (w *sshTouchWorkspace) AgentTask(_ string) (workspace.AgentTask, bool) {
	return workspace.AgentTask{}, false
}

func (w *sshTouchWorkspace) AgentTaskByHandle(_ string, _ string) (workspace.AgentTask, bool) {
	return workspace.AgentTask{}, false
}

func (w *sshTouchWorkspace) SendAgentMessage(_ context.Context, _ string, _ string, _ string, _ []message.Attachment) error {
	return nil
}
func (w *sshTouchWorkspace) CancelAgentTask(_ context.Context, _ string) error { return nil }
func (w *sshTouchWorkspace) LSPGetStates() map[string]workspace.LSPClientInfo {
	return map[string]workspace.LSPClientInfo{}
}

func (w *sshTouchWorkspace) LSPGetDiagnosticCounts(_ string) lsp.DiagnosticCounts {
	return lsp.DiagnosticCounts{}
}
func (w *sshTouchWorkspace) ShouldOnboard() bool                         { return false }
func (w *sshTouchWorkspace) WorkingDir() string                          { return "" }
func (w *sshTouchWorkspace) GitBranch(_ context.Context) (string, error) { return "", nil }
func (w *sshTouchWorkspace) Resolver() config.VariableResolver           { return nil }
func (w *sshTouchWorkspace) LoadDiagnostics() []config.LoadDiagnostic    { return nil }
func (w *sshTouchWorkspace) UpdatePreferredModel(_ config.Scope, _ config.SelectedModelType, _ config.SelectedModel) error {
	return nil
}
func (w *sshTouchWorkspace) SetCompactMode(_ config.Scope, _ bool) error             { return nil }
func (w *sshTouchWorkspace) SetProviderAPIKey(_ config.Scope, _ string, _ any) error { return nil }
func (w *sshTouchWorkspace) SetConfigField(_ config.Scope, _ string, _ any) error    { return nil }
func (w *sshTouchWorkspace) SetConfigFields(_ config.Scope, _ map[string]any) error  { return nil }
func (w *sshTouchWorkspace) RemoveConfigField(_ config.Scope, _ string) error        { return nil }
func (w *sshTouchWorkspace) ImportCopilot() (*oauth.Token, bool)                     { return nil, false }

func (w *sshTouchWorkspace) RefreshOAuthToken(_ context.Context, _ config.Scope, _ string) error {
	return nil
}
func (w *sshTouchWorkspace) ProjectNeedsInitialization() (bool, error) { return false, nil }
func (w *sshTouchWorkspace) MarkProjectInitialized() error             { return nil }
func (w *sshTouchWorkspace) InitializePrompt() (string, error)         { return "", nil }
func (w *sshTouchWorkspace) ListSkills(_ context.Context) ([]skills.CatalogEntry, error) {
	return nil, nil
}

func (w *sshTouchWorkspace) ReadSkill(_ context.Context, _ string) ([]byte, skills.SkillReadResult, error) {
	return nil, skills.SkillReadResult{}, nil
}
func (w *sshTouchWorkspace) ReloadSkills() error                                 { return nil }
func (w *sshTouchWorkspace) ReloadModelDiscovery(_ context.Context) (int, error) { return 0, nil }
func (w *sshTouchWorkspace) GetSkillStates() []*skills.SkillState                { return nil }
func (w *sshTouchWorkspace) MCPGetStates() map[string]mcptools.ClientInfo {
	return map[string]mcptools.ClientInfo{}
}

func (w *sshTouchWorkspace) ReadMCPResource(_ context.Context, _ string, _ string) ([]workspace.MCPResourceContents, error) {
	return nil, nil
}

func (w *sshTouchWorkspace) ListMCPPrompts(_ context.Context) ([]commands.MCPPrompt, error) {
	return nil, nil
}

func (w *sshTouchWorkspace) CallMCPTool(_ context.Context, _ string, _ string, _ map[string]any) (workspace.MCPToolCallResult, error) {
	return workspace.MCPToolCallResult{}, nil
}

func (w *sshTouchWorkspace) GetMCPPrompt(_ string, _ string, _ map[string]string) (string, error) {
	return "", nil
}
func (w *sshTouchWorkspace) EnableDockerMCP(_ context.Context) error                { return nil }
func (w *sshTouchWorkspace) DisableDockerMCP() error                                { return nil }
func (w *sshTouchWorkspace) MCPReconnect(_ context.Context, _ string) error         { return nil }
func (w *sshTouchWorkspace) MCPServersDisabled(_ context.Context) ([]string, error) { return nil, nil }

func (w *sshTouchWorkspace) MCPSetServerDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}

func (w *sshTouchWorkspace) MCPSetServerConfigDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}

func (w *sshTouchWorkspace) MCPServersEnabled(_ context.Context) ([]string, error) { return nil, nil }

func (w *sshTouchWorkspace) MCPStartServer(_ context.Context, _ string) error { return nil }

func (w *sshTouchWorkspace) MCPAuthenticate(_ context.Context, _ string) error { return nil }

func (w *sshTouchWorkspace) MCPPendingAuth() []mcptools.PendingAuthServer { return nil }

func (w *sshTouchWorkspace) MCPAuthURL(_ string) string { return "" }

func (w *sshTouchWorkspace) SkillsDisabled(_ context.Context) ([]string, error) { return nil, nil }

func (w *sshTouchWorkspace) SkillSetDisabled(_ context.Context, _ string, _ bool) error { return nil }

func (w *sshTouchWorkspace) SkillsEnabled(_ context.Context) ([]string, error) { return nil, nil }

func (w *sshTouchWorkspace) SkillSetConfigDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}
