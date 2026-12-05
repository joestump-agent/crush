package model

import (
	"context"
	"testing"
	"time"

	mcptools "github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/history"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/scheduler"
	"github.com/charmbracelet/crush/internal/skills"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/workspace"
	"github.com/stretchr/testify/require"
)

// prismWorkspace is a minimal [workspace.Workspace] stub providing the
// methods the assistant-info rendering path needs.
type prismWorkspace struct {
	workspace.Workspace
}

func (w *prismWorkspace) Config() *config.Config { return &config.Config{} }
func (w *prismWorkspace) WorkingDir() string     { return "/" }

func newPrismTestUI() *UI {
	com := common.DefaultCommon(&prismWorkspace{})
	return &UI{
		com:     com,
		status:  NewStatus(com, nil),
		chat:    NewChat(com, config.ScrollbarDefault),
		state:   uiChat,
		focus:   uiFocusEditor,
		width:   140,
		height:  45,
		session: &session.Session{ID: "s1"},
		keyMap:  DefaultKeyMap(),
		dialog:  dialog.NewOverlay(),
	}
}

func prismToolTurn(finished bool, prismName string) message.Message {
	parts := []message.ContentPart{
		message.ToolCall{ID: "tc1", Name: "bash", Input: "{}", Finished: true},
	}
	if finished {
		parts = append(parts, message.Finish{Reason: message.FinishReasonToolUse, Time: 1735689600})
	}
	return message.Message{
		ID:             "a1",
		SessionID:      "s1",
		Role:           message.Assistant,
		Model:          "prism-model",
		Provider:       "hyper",
		Parts:          parts,
		PrismModelName: prismName,
	}
}

// TestUpdateSessionMessage_PrismInfoBetweenTurns reproduces the between-turn
// flow: an assistant message streams without a finish part, then the turn
// finishes as a tool-use turn with a Prism-routed model name. The info item
// must appear once the routed name is available.
func TestUpdateSessionMessage_PrismInfoBetweenTurns(t *testing.T) {
	m := newPrismTestUI()

	// Turn streams: no finish part, no prism info item yet.
	_ = m.appendSessionMessage(prismToolTurn(false, ""))
	require.Nil(t, m.chat.MessageItem(chat.AssistantInfoID("a1")))

	// An update mid-stream changes nothing.
	_ = m.updateSessionMessage(prismToolTurn(false, ""))
	require.Nil(t, m.chat.MessageItem(chat.AssistantInfoID("a1")))

	// Turn finishes as a tool-use turn with a routed model name: the
	// info item must be appended.
	_ = m.updateSessionMessage(prismToolTurn(true, "GLM 5.3"))
	require.NotNil(t, m.chat.MessageItem(chat.AssistantInfoID("a1")), "expected assistant info item between turns")

	// A later update for the same turn must not remove it.
	_ = m.updateSessionMessage(prismToolTurn(true, "GLM 5.3"))
	require.NotNil(t, m.chat.MessageItem(chat.AssistantInfoID("a1")))
}

// TestUpdateSessionMessage_NoPrismInfoWithoutName ensures intermediate turns
// without a Prism-routed model name do not get an info item.
func TestUpdateSessionMessage_NoPrismInfoWithoutName(t *testing.T) {
	m := newPrismTestUI()

	_ = m.appendSessionMessage(prismToolTurn(false, ""))
	_ = m.updateSessionMessage(prismToolTurn(true, ""))
	require.Nil(t, m.chat.MessageItem(chat.AssistantInfoID("a1")))
}

// Workspace methods these tests never drive, stubbed so the fake keeps
// satisfying the interface as it grows.
func (w *prismWorkspace) CreateSession(_ context.Context, _ string) (session.Session, error) {
	return session.Session{}, nil
}

func (w *prismWorkspace) GetSession(_ context.Context, _ string) (session.Session, error) {
	return session.Session{}, nil
}

func (w *prismWorkspace) ListSessions(_ context.Context) ([]session.Session, error) { return nil, nil }

func (w *prismWorkspace) ListChildSessions(_ context.Context, _ string) ([]session.Session, error) {
	return nil, nil
}

func (w *prismWorkspace) ListAllChildSessions(_ context.Context) ([]session.Session, error) {
	return nil, nil
}

func (w *prismWorkspace) SaveSession(_ context.Context, _ session.Session) (session.Session, error) {
	return session.Session{}, nil
}

func (w *prismWorkspace) SetSessionChannel(_ context.Context, _ string, _ string) (session.Session, error) {
	return session.Session{}, nil
}
func (w *prismWorkspace) DeleteSession(_ context.Context, _ string) error    { return nil }
func (w *prismWorkspace) CreateAgentToolSessionID(_ string, _ string) string { return "" }
func (w *prismWorkspace) ParseAgentToolSessionID(_ string) (string, string, bool) {
	return "", "", false
}
func (w *prismWorkspace) SetCurrentSession(_ context.Context, _ string) error { return nil }
func (w *prismWorkspace) ListMessages(_ context.Context, _ string) ([]message.Message, error) {
	return nil, nil
}

func (w *prismWorkspace) ListUserMessages(_ context.Context, _ string) ([]message.Message, error) {
	return nil, nil
}

func (w *prismWorkspace) ListAllUserMessages(_ context.Context) ([]message.Message, error) {
	return nil, nil
}
func (w *prismWorkspace) RoutesChannelEvents() bool { return false }
func (w *prismWorkspace) AgentRun(_ context.Context, _ string, _ string, _ ...message.Attachment) error {
	return nil
}

func (w *prismWorkspace) AgentRunChannel(_ context.Context, _ string, _ string, _ string, _ ...message.Attachment) error {
	return nil
}

func (w *prismWorkspace) AgentRunShellCommand(_ context.Context, _ string, _ string, _ int, _ func(string), _ bool) (proto.ShellCommandResponse, error) {
	return proto.ShellCommandResponse{}, nil
}
func (w *prismWorkspace) AgentIsBusy() bool                                { return false }
func (w *prismWorkspace) AgentIsSessionBusy(_ string) bool                 { return false }
func (w *prismWorkspace) AgentModel() workspace.AgentModel                 { return workspace.AgentModel{} }
func (w *prismWorkspace) AgentIsReady() bool                               { return false }
func (w *prismWorkspace) AgentReadyErr() error                             { return nil }
func (w *prismWorkspace) AgentQueuedPrompts(_ string) int                  { return 0 }
func (w *prismWorkspace) AgentQueuedPromptsList(_ string) []string         { return nil }
func (w *prismWorkspace) AgentRunningBackgroundJobs(_ string) int          { return 0 }
func (w *prismWorkspace) AgentListCronTasks(_ string) []scheduler.Task     { return nil }
func (w *prismWorkspace) AgentSetMain(_ string) error                      { return nil }
func (w *prismWorkspace) AgentSummarize(_ context.Context, _ string) error { return nil }
func (w *prismWorkspace) UpdateAgentModel(_ context.Context) error         { return nil }
func (w *prismWorkspace) SetSessionModel(_ context.Context, _ string, _ config.SelectedModel) error {
	return nil
}

func (w *prismWorkspace) AgentSessionStatus(_ string) (bool, workspace.AgentModel) {
	return false, workspace.AgentModel{}
}
func (w *prismWorkspace) InitCoderAgent(_ context.Context) error               { return nil }
func (w *prismWorkspace) InitCoderAgentNonInteractive(_ context.Context) error { return nil }
func (w *prismWorkspace) GetDefaultSmallModel(_ string) config.SelectedModel {
	return config.SelectedModel{}
}

func (w *prismWorkspace) PermissionGrant(_ permission.PermissionRequest) bool { return false }

func (w *prismWorkspace) PermissionGrantPersistent(_ permission.PermissionRequest) bool { return false }

func (w *prismWorkspace) PermissionDeny(_ permission.PermissionRequest) bool { return false }

func (w *prismWorkspace) PermissionMode() permission.PermissionMode {
	return permission.PermissionModeNormal
}

func (w *prismWorkspace) HostContext(_ context.Context) (proto.HostContext, error) {
	return proto.HostContext{}, nil
}
func (w *prismWorkspace) QuestionAnswer(_ string, _ []question.Answer) bool { return false }
func (w *prismWorkspace) QuestionCancel(_ string) bool                      { return false }
func (w *prismWorkspace) PinentryRespond(_ string, _ string) bool           { return false }
func (w *prismWorkspace) PinentryCancel(_ string) bool                      { return false }
func (w *prismWorkspace) SSHRespond(_ string, _ string) bool                { return false }
func (w *prismWorkspace) SSHCancel(_ string) bool                           { return false }
func (w *prismWorkspace) FileTrackerLastReadTime(_ context.Context, _ string, _ string) time.Time {
	return time.Time{}
}

func (w *prismWorkspace) FileTrackerListReadFiles(_ context.Context, _ string) ([]string, error) {
	return nil, nil
}

func (w *prismWorkspace) ListSessionHistory(_ context.Context, _ string) ([]history.File, error) {
	return nil, nil
}
func (w *prismWorkspace) ListAgentTasks(_ string) []workspace.AgentTask { return nil }
func (w *prismWorkspace) AgentTask(_ string) (workspace.AgentTask, bool) {
	return workspace.AgentTask{}, false
}

func (w *prismWorkspace) AgentTaskByHandle(_ string, _ string) (workspace.AgentTask, bool) {
	return workspace.AgentTask{}, false
}

func (w *prismWorkspace) SendAgentMessage(_ context.Context, _ string, _ string, _ string, _ []message.Attachment) error {
	return nil
}
func (w *prismWorkspace) CancelAgentTask(_ context.Context, _ string) error { return nil }
func (w *prismWorkspace) LSPGetStates() map[string]workspace.LSPClientInfo {
	return map[string]workspace.LSPClientInfo{}
}

func (w *prismWorkspace) LSPGetDiagnosticCounts(_ string) lsp.DiagnosticCounts {
	return lsp.DiagnosticCounts{}
}
func (w *prismWorkspace) ShouldOnboard() bool                         { return false }
func (w *prismWorkspace) GitBranch(_ context.Context) (string, error) { return "", nil }
func (w *prismWorkspace) Resolver() config.VariableResolver           { return nil }
func (w *prismWorkspace) LoadDiagnostics() []config.LoadDiagnostic    { return nil }
func (w *prismWorkspace) UpdatePreferredModel(_ config.Scope, _ config.SelectedModelType, _ config.SelectedModel) error {
	return nil
}
func (w *prismWorkspace) SetCompactMode(_ config.Scope, _ bool) error             { return nil }
func (w *prismWorkspace) SetProviderAPIKey(_ config.Scope, _ string, _ any) error { return nil }
func (w *prismWorkspace) SetConfigField(_ config.Scope, _ string, _ any) error    { return nil }
func (w *prismWorkspace) SetConfigFields(_ config.Scope, _ map[string]any) error  { return nil }
func (w *prismWorkspace) RemoveConfigField(_ config.Scope, _ string) error        { return nil }
func (w *prismWorkspace) ImportCopilot() (*oauth.Token, bool)                     { return nil, false }

func (w *prismWorkspace) RefreshOAuthToken(_ context.Context, _ config.Scope, _ string) error {
	return nil
}
func (w *prismWorkspace) ProjectNeedsInitialization() (bool, error) { return false, nil }
func (w *prismWorkspace) MarkProjectInitialized() error             { return nil }
func (w *prismWorkspace) InitializePrompt() (string, error)         { return "", nil }
func (w *prismWorkspace) ListSkills(_ context.Context) ([]skills.CatalogEntry, error) {
	return nil, nil
}

func (w *prismWorkspace) ReadSkill(_ context.Context, _ string) ([]byte, skills.SkillReadResult, error) {
	return nil, skills.SkillReadResult{}, nil
}
func (w *prismWorkspace) ReloadSkills() error                                 { return nil }
func (w *prismWorkspace) ReloadModelDiscovery(_ context.Context) (int, error) { return 0, nil }
func (w *prismWorkspace) GetSkillStates() []*skills.SkillState                { return nil }
func (w *prismWorkspace) MCPGetStates() map[string]mcptools.ClientInfo {
	return map[string]mcptools.ClientInfo{}
}

func (w *prismWorkspace) ReadMCPResource(_ context.Context, _ string, _ string) ([]workspace.MCPResourceContents, error) {
	return nil, nil
}

func (w *prismWorkspace) ListMCPPrompts(_ context.Context) ([]commands.MCPPrompt, error) {
	return nil, nil
}

func (w *prismWorkspace) CallMCPTool(_ context.Context, _ string, _ string, _ map[string]any) (workspace.MCPToolCallResult, error) {
	return workspace.MCPToolCallResult{}, nil
}

func (w *prismWorkspace) GetMCPPrompt(_ string, _ string, _ map[string]string) (string, error) {
	return "", nil
}

func (w *prismWorkspace) EnableDockerMCP(_ context.Context) error { return nil }

func (w *prismWorkspace) DisableDockerMCP() error { return nil }

func (w *prismWorkspace) MCPReconnect(_ context.Context, _ string) error { return nil }

func (w *prismWorkspace) MCPServersDisabled(_ context.Context) ([]string, error) { return nil, nil }

func (w *prismWorkspace) MCPSetServerDisabled(_ context.Context, _ string, _ bool) error { return nil }

func (w *prismWorkspace) MCPSetServerConfigDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}

func (w *prismWorkspace) MCPServersEnabled(_ context.Context) ([]string, error)      { return nil, nil }
func (w *prismWorkspace) MCPStartServer(_ context.Context, _ string) error           { return nil }
func (w *prismWorkspace) MCPAuthenticate(_ context.Context, _ string) error          { return nil }
func (w *prismWorkspace) MCPPendingAuth() []mcptools.PendingAuthServer               { return nil }
func (w *prismWorkspace) MCPAuthURL(_ string) string                                 { return "" }
func (w *prismWorkspace) SkillsDisabled(_ context.Context) ([]string, error)         { return nil, nil }
func (w *prismWorkspace) SkillSetDisabled(_ context.Context, _ string, _ bool) error { return nil }
func (w *prismWorkspace) SkillsEnabled(_ context.Context) ([]string, error)          { return nil, nil }

func (w *prismWorkspace) SkillSetConfigDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}
