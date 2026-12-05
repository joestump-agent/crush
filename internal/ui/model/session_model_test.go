package model

import (
	"context"
	"errors"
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
	"github.com/charmbracelet/crush/internal/workspace"
	"github.com/stretchr/testify/require"
)

// saveModelWorkspace records the order saveModelPick touches the workspace.
type saveModelWorkspace struct {
	workspace.Workspace
	calls  []string
	pinErr error
}

func (w *saveModelWorkspace) SetSessionModel(_ context.Context, sessionID string, _ config.SelectedModel) error {
	w.calls = append(w.calls, "pin:"+sessionID)
	return w.pinErr
}

func (w *saveModelWorkspace) UpdatePreferredModel(config.Scope, config.SelectedModelType, config.SelectedModel) error {
	w.calls = append(w.calls, "default")
	return nil
}

// A pick lands on the current session before it becomes the default, so a
// model that cannot serve changes nothing.
func TestSaveModelPickPinsSessionFirst(t *testing.T) {
	t.Parallel()
	sel := config.SelectedModel{Provider: "p", Model: "m", Think: true}
	large := config.SelectedModelTypeLarge

	ws := &saveModelWorkspace{}
	require.NoError(t, saveModelPick(ws, "s1", large, sel))
	require.Equal(t, []string{"pin:s1", "default"}, ws.calls)

	ws = &saveModelWorkspace{}
	require.NoError(t, saveModelPick(ws, "", large, sel))
	require.Equal(t, []string{"default"}, ws.calls, "with no session only the default changes")

	ws = &saveModelWorkspace{}
	require.NoError(t, saveModelPick(ws, "s1", config.SelectedModelTypeSmall, sel))
	require.Equal(t, []string{"default"}, ws.calls, "the small model is not per session")

	ws = &saveModelWorkspace{pinErr: errors.New("cannot build")}
	require.Error(t, saveModelPick(ws, "s1", large, sel))
	require.Equal(t, []string{"pin:s1"}, ws.calls, "a refused pin leaves the default alone")
}

// Workspace methods these tests never drive, stubbed so the fake keeps
// satisfying the interface as it grows.
func (w *saveModelWorkspace) CreateSession(_ context.Context, _ string) (session.Session, error) {
	return session.Session{}, nil
}

func (w *saveModelWorkspace) GetSession(_ context.Context, _ string) (session.Session, error) {
	return session.Session{}, nil
}

func (w *saveModelWorkspace) ListSessions(_ context.Context) ([]session.Session, error) {
	return nil, nil
}

func (w *saveModelWorkspace) ListChildSessions(_ context.Context, _ string) ([]session.Session, error) {
	return nil, nil
}

func (w *saveModelWorkspace) ListAllChildSessions(_ context.Context) ([]session.Session, error) {
	return nil, nil
}

func (w *saveModelWorkspace) SaveSession(_ context.Context, _ session.Session) (session.Session, error) {
	return session.Session{}, nil
}

func (w *saveModelWorkspace) SetSessionChannel(_ context.Context, _ string, _ string) (session.Session, error) {
	return session.Session{}, nil
}
func (w *saveModelWorkspace) DeleteSession(_ context.Context, _ string) error    { return nil }
func (w *saveModelWorkspace) CreateAgentToolSessionID(_ string, _ string) string { return "" }
func (w *saveModelWorkspace) ParseAgentToolSessionID(_ string) (string, string, bool) {
	return "", "", false
}
func (w *saveModelWorkspace) SetCurrentSession(_ context.Context, _ string) error { return nil }
func (w *saveModelWorkspace) ListMessages(_ context.Context, _ string) ([]message.Message, error) {
	return nil, nil
}

func (w *saveModelWorkspace) ListUserMessages(_ context.Context, _ string) ([]message.Message, error) {
	return nil, nil
}

func (w *saveModelWorkspace) ListAllUserMessages(_ context.Context) ([]message.Message, error) {
	return nil, nil
}
func (w *saveModelWorkspace) RoutesChannelEvents() bool { return false }
func (w *saveModelWorkspace) AgentRun(_ context.Context, _ string, _ string, _ ...message.Attachment) error {
	return nil
}

func (w *saveModelWorkspace) AgentRunChannel(_ context.Context, _ string, _ string, _ string, _ ...message.Attachment) error {
	return nil
}

func (w *saveModelWorkspace) AgentRunShellCommand(_ context.Context, _ string, _ string, _ int, _ func(string), _ bool) (proto.ShellCommandResponse, error) {
	return proto.ShellCommandResponse{}, nil
}
func (w *saveModelWorkspace) AgentIsBusy() bool                                { return false }
func (w *saveModelWorkspace) AgentIsSessionBusy(_ string) bool                 { return false }
func (w *saveModelWorkspace) AgentModel() workspace.AgentModel                 { return workspace.AgentModel{} }
func (w *saveModelWorkspace) AgentIsReady() bool                               { return false }
func (w *saveModelWorkspace) AgentReadyErr() error                             { return nil }
func (w *saveModelWorkspace) AgentQueuedPrompts(_ string) int                  { return 0 }
func (w *saveModelWorkspace) AgentQueuedPromptsList(_ string) []string         { return nil }
func (w *saveModelWorkspace) AgentRunningBackgroundJobs(_ string) int          { return 0 }
func (w *saveModelWorkspace) AgentListCronTasks(_ string) []scheduler.Task     { return nil }
func (w *saveModelWorkspace) AgentSetMain(_ string) error                      { return nil }
func (w *saveModelWorkspace) AgentSummarize(_ context.Context, _ string) error { return nil }
func (w *saveModelWorkspace) UpdateAgentModel(_ context.Context) error         { return nil }
func (w *saveModelWorkspace) AgentSessionStatus(_ string) (bool, workspace.AgentModel) {
	return false, workspace.AgentModel{}
}
func (w *saveModelWorkspace) InitCoderAgent(_ context.Context) error               { return nil }
func (w *saveModelWorkspace) InitCoderAgentNonInteractive(_ context.Context) error { return nil }
func (w *saveModelWorkspace) GetDefaultSmallModel(_ string) config.SelectedModel {
	return config.SelectedModel{}
}
func (w *saveModelWorkspace) PermissionGrant(_ permission.PermissionRequest) bool { return false }
func (w *saveModelWorkspace) PermissionGrantPersistent(_ permission.PermissionRequest) bool {
	return false
}
func (w *saveModelWorkspace) PermissionDeny(_ permission.PermissionRequest) bool { return false }
func (w *saveModelWorkspace) PermissionMode() permission.PermissionMode {
	return permission.PermissionModeNormal
}

func (w *saveModelWorkspace) HostContext(_ context.Context) (proto.HostContext, error) {
	return proto.HostContext{}, nil
}
func (w *saveModelWorkspace) QuestionAnswer(_ string, _ []question.Answer) bool { return false }
func (w *saveModelWorkspace) QuestionCancel(_ string) bool                      { return false }
func (w *saveModelWorkspace) PinentryRespond(_ string, _ string) bool           { return false }
func (w *saveModelWorkspace) PinentryCancel(_ string) bool                      { return false }
func (w *saveModelWorkspace) SSHRespond(_ string, _ string) bool                { return false }
func (w *saveModelWorkspace) SSHCancel(_ string) bool                           { return false }
func (w *saveModelWorkspace) FileTrackerLastReadTime(_ context.Context, _ string, _ string) time.Time {
	return time.Time{}
}

func (w *saveModelWorkspace) FileTrackerListReadFiles(_ context.Context, _ string) ([]string, error) {
	return nil, nil
}

func (w *saveModelWorkspace) ListSessionHistory(_ context.Context, _ string) ([]history.File, error) {
	return nil, nil
}
func (w *saveModelWorkspace) ListAgentTasks(_ string) []workspace.AgentTask { return nil }
func (w *saveModelWorkspace) AgentTask(_ string) (workspace.AgentTask, bool) {
	return workspace.AgentTask{}, false
}

func (w *saveModelWorkspace) AgentTaskByHandle(_ string, _ string) (workspace.AgentTask, bool) {
	return workspace.AgentTask{}, false
}

func (w *saveModelWorkspace) SendAgentMessage(_ context.Context, _ string, _ string, _ string, _ []message.Attachment) error {
	return nil
}
func (w *saveModelWorkspace) CancelAgentTask(_ context.Context, _ string) error { return nil }
func (w *saveModelWorkspace) LSPGetStates() map[string]workspace.LSPClientInfo {
	return map[string]workspace.LSPClientInfo{}
}

func (w *saveModelWorkspace) LSPGetDiagnosticCounts(_ string) lsp.DiagnosticCounts {
	return lsp.DiagnosticCounts{}
}
func (w *saveModelWorkspace) Config() *config.Config                                  { return nil }
func (w *saveModelWorkspace) ShouldOnboard() bool                                     { return false }
func (w *saveModelWorkspace) WorkingDir() string                                      { return "" }
func (w *saveModelWorkspace) GitBranch(_ context.Context) (string, error)             { return "", nil }
func (w *saveModelWorkspace) Resolver() config.VariableResolver                       { return nil }
func (w *saveModelWorkspace) LoadDiagnostics() []config.LoadDiagnostic                { return nil }
func (w *saveModelWorkspace) SetCompactMode(_ config.Scope, _ bool) error             { return nil }
func (w *saveModelWorkspace) SetProviderAPIKey(_ config.Scope, _ string, _ any) error { return nil }
func (w *saveModelWorkspace) SetConfigField(_ config.Scope, _ string, _ any) error    { return nil }
func (w *saveModelWorkspace) SetConfigFields(_ config.Scope, _ map[string]any) error  { return nil }
func (w *saveModelWorkspace) RemoveConfigField(_ config.Scope, _ string) error        { return nil }
func (w *saveModelWorkspace) ImportCopilot() (*oauth.Token, bool)                     { return nil, false }

func (w *saveModelWorkspace) RefreshOAuthToken(_ context.Context, _ config.Scope, _ string) error {
	return nil
}
func (w *saveModelWorkspace) ProjectNeedsInitialization() (bool, error) { return false, nil }
func (w *saveModelWorkspace) MarkProjectInitialized() error             { return nil }
func (w *saveModelWorkspace) InitializePrompt() (string, error)         { return "", nil }
func (w *saveModelWorkspace) ListSkills(_ context.Context) ([]skills.CatalogEntry, error) {
	return nil, nil
}

func (w *saveModelWorkspace) ReadSkill(_ context.Context, _ string) ([]byte, skills.SkillReadResult, error) {
	return nil, skills.SkillReadResult{}, nil
}
func (w *saveModelWorkspace) ReloadSkills() error                                 { return nil }
func (w *saveModelWorkspace) ReloadModelDiscovery(_ context.Context) (int, error) { return 0, nil }
func (w *saveModelWorkspace) GetSkillStates() []*skills.SkillState                { return nil }
func (w *saveModelWorkspace) MCPGetStates() map[string]mcptools.ClientInfo {
	return map[string]mcptools.ClientInfo{}
}

func (w *saveModelWorkspace) ReadMCPResource(_ context.Context, _ string, _ string) ([]workspace.MCPResourceContents, error) {
	return nil, nil
}

func (w *saveModelWorkspace) ListMCPPrompts(_ context.Context) ([]commands.MCPPrompt, error) {
	return nil, nil
}

func (w *saveModelWorkspace) CallMCPTool(_ context.Context, _ string, _ string, _ map[string]any) (workspace.MCPToolCallResult, error) {
	return workspace.MCPToolCallResult{}, nil
}

func (w *saveModelWorkspace) GetMCPPrompt(_ string, _ string, _ map[string]string) (string, error) {
	return "", nil
}
func (w *saveModelWorkspace) EnableDockerMCP(_ context.Context) error                { return nil }
func (w *saveModelWorkspace) DisableDockerMCP() error                                { return nil }
func (w *saveModelWorkspace) MCPReconnect(_ context.Context, _ string) error         { return nil }
func (w *saveModelWorkspace) MCPServersDisabled(_ context.Context) ([]string, error) { return nil, nil }

func (w *saveModelWorkspace) MCPSetServerDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}

func (w *saveModelWorkspace) MCPSetServerConfigDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}

func (w *saveModelWorkspace) MCPServersEnabled(_ context.Context) ([]string, error) { return nil, nil }

func (w *saveModelWorkspace) MCPStartServer(_ context.Context, _ string) error { return nil }

func (w *saveModelWorkspace) MCPAuthenticate(_ context.Context, _ string) error { return nil }

func (w *saveModelWorkspace) MCPPendingAuth() []mcptools.PendingAuthServer { return nil }

func (w *saveModelWorkspace) MCPAuthURL(_ string) string { return "" }

func (w *saveModelWorkspace) SkillsDisabled(_ context.Context) ([]string, error) { return nil, nil }

func (w *saveModelWorkspace) SkillSetDisabled(_ context.Context, _ string, _ bool) error { return nil }

func (w *saveModelWorkspace) SkillsEnabled(_ context.Context) ([]string, error) { return nil, nil }

func (w *saveModelWorkspace) SkillSetConfigDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}
