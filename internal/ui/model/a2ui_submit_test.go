package model

import (
	"context"
	"strings"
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

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/textarea"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/workspace"
	"github.com/joestump-agent/a2tea/event"
	"github.com/stretchr/testify/require"
)

// a2uiWorkspace stubs the workspace calls the A2UI submission path touches.
// The embedded interface panics on anything else, keeping the stub honest.
type a2uiWorkspace struct {
	workspace.Workspace
	prompts []string
}

func (w *a2uiWorkspace) AgentIsReady() bool     { return true }
func (w *a2uiWorkspace) AgentReadyErr() error   { return nil }
func (w *a2uiWorkspace) Config() *config.Config { return nil }

func (w *a2uiWorkspace) AgentRun(_ context.Context, _, prompt string, _ ...message.Attachment) error {
	w.prompts = append(w.prompts, prompt)
	return nil
}

// a2uiSubmitForm carries a submit and a cancel button plus a pre-filled
// TextField, mirroring the form shape the a2ui skill teaches the model.
const a2uiSubmitForm = `<a2ui-json>{"version":"v0.9","updateComponents":{"surfaceId":"form","components":[` +
	`{"component":"Card","id":"root","child":"col"},` +
	`{"component":"Column","id":"col","children":["name","btn-send","btn-cancel"]},` +
	`{"component":"TextField","id":"name","label":"Name","value":"Joe"},` +
	`{"component":"Button","id":"btn-send","child":"btn-send-t"},` +
	`{"component":"Text","id":"btn-send-t","text":"Send"},` +
	`{"component":"Button","id":"btn-cancel","child":"btn-cancel-t"},` +
	`{"component":"Text","id":"btn-cancel-t","text":"Cancel"}` +
	`]}}</a2ui-json>`

// newA2UISubmitUI builds a UI with an active session and a chat list holding
// one assistant message with a live A2UI form surface.
func newA2UISubmitUI(t *testing.T, ws *a2uiWorkspace) *UI {
	t.Helper()
	com := common.DefaultCommon(ws)
	m := &UI{
		com:      com,
		status:   NewStatus(com, nil),
		chat:     NewChat(com, config.ScrollbarDefault),
		textarea: textarea.New(),
		state:    uiChat,
		focus:    uiFocusMain,
		width:    140,
		height:   45,
		session:  &session.Session{ID: "sess-1"},
	}
	msg := &message.Message{
		ID:   "a2ui-msg",
		Role: message.Assistant,
		Parts: []message.ContentPart{
			message.TextContent{Text: "Fill this in:\n\n" + a2uiSubmitForm},
		},
	}
	item, ok := chat.NewAssistantMessageItem(com.Styles, msg).(*chat.AssistantMessageItem)
	require.True(t, ok)
	m.chat.AppendMessages(item)
	// Render once so the item builds its live surface models.
	_ = item.RawRender(80)
	return m
}

// runCmdTree executes a cmd (and any tea.BatchMsg it fans out into),
// collecting the produced messages.
func runCmdTree(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		var msgs []tea.Msg
		for _, c := range batch {
			msgs = append(msgs, runCmdTree(c)...)
		}
		return msgs
	}
	return []tea.Msg{msg}
}

func TestHandleA2UIButtonClickedStartsAgentTurn(t *testing.T) {
	t.Parallel()

	ws := &a2uiWorkspace{}
	m := newA2UISubmitUI(t, ws)

	cmd := m.handleA2UIButtonClicked(event.ButtonClicked{
		Source: event.Source{ComponentID: "btn-send", SurfaceID: "form"},
		ID:     "btn-send",
	})
	require.NotNil(t, cmd, "a submit button must start a turn")
	runCmdTree(cmd)

	require.Len(t, ws.prompts, 1, "exactly one agent turn must start")
	prompt := ws.prompts[0]
	require.Contains(t, prompt, `"btn-send"`, "the prompt must name the pressed button")
	require.Contains(t, prompt, `"form"`, "the prompt must name the surface")
	require.True(t, strings.Contains(prompt, `name: "Joe"`),
		"the prompt must carry the collected field values, got: %q", prompt)

	// The surface is retired: a second click of the same surface finds no
	// live surface, and the submission goes out with the button identity
	// only (never blocked, never re-reading stale values).
	_, ok := m.chat.RetireA2UISurface("form")
	require.False(t, ok, "the surface must be retired after submission")
}

func TestHandleA2UIButtonClickedCancelDismissesWithoutTurn(t *testing.T) {
	t.Parallel()

	ws := &a2uiWorkspace{}
	m := newA2UISubmitUI(t, ws)

	cmd := m.handleA2UIButtonClicked(event.ButtonClicked{
		Source: event.Source{ComponentID: "btn-cancel", SurfaceID: "form"},
		ID:     "btn-cancel",
	})
	require.Nil(t, cmd, "a cancel button must not start a turn")
	require.Empty(t, ws.prompts)

	// Cancel still retires the surface so it cannot be re-submitted.
	_, ok := m.chat.RetireA2UISurface("form")
	require.False(t, ok, "cancel must retire the surface")
}

// Workspace methods these tests never drive, stubbed so the fake keeps
// satisfying the interface as it grows.
func (w *a2uiWorkspace) CreateSession(_ context.Context, _ string) (session.Session, error) {
	return session.Session{}, nil
}

func (w *a2uiWorkspace) GetSession(_ context.Context, _ string) (session.Session, error) {
	return session.Session{}, nil
}

func (w *a2uiWorkspace) ListSessions(_ context.Context) ([]session.Session, error) { return nil, nil }

func (w *a2uiWorkspace) ListChildSessions(_ context.Context, _ string) ([]session.Session, error) {
	return nil, nil
}

func (w *a2uiWorkspace) ListAllChildSessions(_ context.Context) ([]session.Session, error) {
	return nil, nil
}

func (w *a2uiWorkspace) SaveSession(_ context.Context, _ session.Session) (session.Session, error) {
	return session.Session{}, nil
}

func (w *a2uiWorkspace) SetSessionChannel(_ context.Context, _ string, _ string) (session.Session, error) {
	return session.Session{}, nil
}
func (w *a2uiWorkspace) DeleteSession(_ context.Context, _ string) error    { return nil }
func (w *a2uiWorkspace) CreateAgentToolSessionID(_ string, _ string) string { return "" }
func (w *a2uiWorkspace) ParseAgentToolSessionID(_ string) (string, string, bool) {
	return "", "", false
}
func (w *a2uiWorkspace) SetCurrentSession(_ context.Context, _ string) error { return nil }
func (w *a2uiWorkspace) ListMessages(_ context.Context, _ string) ([]message.Message, error) {
	return nil, nil
}

func (w *a2uiWorkspace) ListUserMessages(_ context.Context, _ string) ([]message.Message, error) {
	return nil, nil
}

func (w *a2uiWorkspace) ListAllUserMessages(_ context.Context) ([]message.Message, error) {
	return nil, nil
}
func (w *a2uiWorkspace) RoutesChannelEvents() bool { return false }
func (w *a2uiWorkspace) AgentRunChannel(_ context.Context, _ string, _ string, _ string, _ ...message.Attachment) error {
	return nil
}

func (w *a2uiWorkspace) AgentRunShellCommand(_ context.Context, _ string, _ string, _ int, _ func(string), _ bool) (proto.ShellCommandResponse, error) {
	return proto.ShellCommandResponse{}, nil
}
func (w *a2uiWorkspace) AgentIsBusy() bool                                { return false }
func (w *a2uiWorkspace) AgentIsSessionBusy(_ string) bool                 { return false }
func (w *a2uiWorkspace) AgentModel() workspace.AgentModel                 { return workspace.AgentModel{} }
func (w *a2uiWorkspace) AgentQueuedPrompts(_ string) int                  { return 0 }
func (w *a2uiWorkspace) AgentQueuedPromptsList(_ string) []string         { return nil }
func (w *a2uiWorkspace) AgentRunningBackgroundJobs(_ string) int          { return 0 }
func (w *a2uiWorkspace) AgentListCronTasks(_ string) []scheduler.Task     { return nil }
func (w *a2uiWorkspace) AgentSetMain(_ string) error                      { return nil }
func (w *a2uiWorkspace) AgentSummarize(_ context.Context, _ string) error { return nil }
func (w *a2uiWorkspace) UpdateAgentModel(_ context.Context) error         { return nil }
func (w *a2uiWorkspace) SetSessionModel(_ context.Context, _ string, _ config.SelectedModel) error {
	return nil
}

func (w *a2uiWorkspace) AgentSessionStatus(_ string) (bool, workspace.AgentModel) {
	return false, workspace.AgentModel{}
}
func (w *a2uiWorkspace) InitCoderAgent(_ context.Context) error               { return nil }
func (w *a2uiWorkspace) InitCoderAgentNonInteractive(_ context.Context) error { return nil }
func (w *a2uiWorkspace) GetDefaultSmallModel(_ string) config.SelectedModel {
	return config.SelectedModel{}
}

func (w *a2uiWorkspace) PermissionGrant(_ permission.PermissionRequest) bool { return false }

func (w *a2uiWorkspace) PermissionGrantPersistent(_ permission.PermissionRequest) bool { return false }

func (w *a2uiWorkspace) PermissionDeny(_ permission.PermissionRequest) bool { return false }

func (w *a2uiWorkspace) PermissionMode() permission.PermissionMode {
	return permission.PermissionModeNormal
}

func (w *a2uiWorkspace) HostContext(_ context.Context) (proto.HostContext, error) {
	return proto.HostContext{}, nil
}
func (w *a2uiWorkspace) QuestionAnswer(_ string, _ []question.Answer) bool { return false }
func (w *a2uiWorkspace) QuestionCancel(_ string) bool                      { return false }
func (w *a2uiWorkspace) PinentryRespond(_ string, _ string) bool           { return false }
func (w *a2uiWorkspace) PinentryCancel(_ string) bool                      { return false }
func (w *a2uiWorkspace) SSHRespond(_ string, _ string) bool                { return false }
func (w *a2uiWorkspace) SSHCancel(_ string) bool                           { return false }
func (w *a2uiWorkspace) FileTrackerLastReadTime(_ context.Context, _ string, _ string) time.Time {
	return time.Time{}
}

func (w *a2uiWorkspace) FileTrackerListReadFiles(_ context.Context, _ string) ([]string, error) {
	return nil, nil
}

func (w *a2uiWorkspace) ListSessionHistory(_ context.Context, _ string) ([]history.File, error) {
	return nil, nil
}
func (w *a2uiWorkspace) ListAgentTasks(_ string) []workspace.AgentTask { return nil }
func (w *a2uiWorkspace) AgentTask(_ string) (workspace.AgentTask, bool) {
	return workspace.AgentTask{}, false
}

func (w *a2uiWorkspace) AgentTaskByHandle(_ string, _ string) (workspace.AgentTask, bool) {
	return workspace.AgentTask{}, false
}

func (w *a2uiWorkspace) SendAgentMessage(_ context.Context, _ string, _ string, _ string, _ []message.Attachment) error {
	return nil
}
func (w *a2uiWorkspace) CancelAgentTask(_ context.Context, _ string) error { return nil }
func (w *a2uiWorkspace) LSPGetStates() map[string]workspace.LSPClientInfo {
	return map[string]workspace.LSPClientInfo{}
}

func (w *a2uiWorkspace) LSPGetDiagnosticCounts(_ string) lsp.DiagnosticCounts {
	return lsp.DiagnosticCounts{}
}
func (w *a2uiWorkspace) ShouldOnboard() bool                         { return false }
func (w *a2uiWorkspace) WorkingDir() string                          { return "" }
func (w *a2uiWorkspace) GitBranch(_ context.Context) (string, error) { return "", nil }
func (w *a2uiWorkspace) Resolver() config.VariableResolver           { return nil }
func (w *a2uiWorkspace) LoadDiagnostics() []config.LoadDiagnostic    { return nil }
func (w *a2uiWorkspace) UpdatePreferredModel(_ config.Scope, _ config.SelectedModelType, _ config.SelectedModel) error {
	return nil
}
func (w *a2uiWorkspace) SetCompactMode(_ config.Scope, _ bool) error             { return nil }
func (w *a2uiWorkspace) SetProviderAPIKey(_ config.Scope, _ string, _ any) error { return nil }
func (w *a2uiWorkspace) SetConfigField(_ config.Scope, _ string, _ any) error    { return nil }
func (w *a2uiWorkspace) SetConfigFields(_ config.Scope, _ map[string]any) error  { return nil }
func (w *a2uiWorkspace) RemoveConfigField(_ config.Scope, _ string) error        { return nil }
func (w *a2uiWorkspace) ImportCopilot() (*oauth.Token, bool)                     { return nil, false }

func (w *a2uiWorkspace) RefreshOAuthToken(_ context.Context, _ config.Scope, _ string) error {
	return nil
}

func (w *a2uiWorkspace) ProjectNeedsInitialization() (bool, error) { return false, nil }
func (w *a2uiWorkspace) MarkProjectInitialized() error             { return nil }
func (w *a2uiWorkspace) InitializePrompt() (string, error)         { return "", nil }

func (w *a2uiWorkspace) ListSkills(_ context.Context) ([]skills.CatalogEntry, error) { return nil, nil }

func (w *a2uiWorkspace) ReadSkill(_ context.Context, _ string) ([]byte, skills.SkillReadResult, error) {
	return nil, skills.SkillReadResult{}, nil
}
func (w *a2uiWorkspace) ReloadSkills() error                                 { return nil }
func (w *a2uiWorkspace) ReloadModelDiscovery(_ context.Context) (int, error) { return 0, nil }
func (w *a2uiWorkspace) GetSkillStates() []*skills.SkillState                { return nil }
func (w *a2uiWorkspace) MCPGetStates() map[string]mcptools.ClientInfo {
	return map[string]mcptools.ClientInfo{}
}

func (w *a2uiWorkspace) ReadMCPResource(_ context.Context, _ string, _ string) ([]workspace.MCPResourceContents, error) {
	return nil, nil
}

func (w *a2uiWorkspace) ListMCPPrompts(_ context.Context) ([]commands.MCPPrompt, error) {
	return nil, nil
}

func (w *a2uiWorkspace) CallMCPTool(_ context.Context, _ string, _ string, _ map[string]any) (workspace.MCPToolCallResult, error) {
	return workspace.MCPToolCallResult{}, nil
}

func (w *a2uiWorkspace) GetMCPPrompt(_ string, _ string, _ map[string]string) (string, error) {
	return "", nil
}

func (w *a2uiWorkspace) EnableDockerMCP(_ context.Context) error { return nil }

func (w *a2uiWorkspace) DisableDockerMCP() error { return nil }

func (w *a2uiWorkspace) MCPReconnect(_ context.Context, _ string) error { return nil }

func (w *a2uiWorkspace) MCPServersDisabled(_ context.Context) ([]string, error) { return nil, nil }

func (w *a2uiWorkspace) MCPSetServerDisabled(_ context.Context, _ string, _ bool) error { return nil }

func (w *a2uiWorkspace) MCPSetServerConfigDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}

func (w *a2uiWorkspace) MCPServersEnabled(_ context.Context) ([]string, error) { return nil, nil }

func (w *a2uiWorkspace) MCPStartServer(_ context.Context, _ string) error { return nil }

func (w *a2uiWorkspace) MCPAuthenticate(_ context.Context, _ string) error { return nil }

func (w *a2uiWorkspace) MCPPendingAuth() []mcptools.PendingAuthServer { return nil }

func (w *a2uiWorkspace) MCPAuthURL(_ string) string { return "" }

func (w *a2uiWorkspace) SkillsDisabled(_ context.Context) ([]string, error) { return nil, nil }

func (w *a2uiWorkspace) SkillSetDisabled(_ context.Context, _ string, _ bool) error { return nil }

func (w *a2uiWorkspace) SkillsEnabled(_ context.Context) ([]string, error) { return nil, nil }

func (w *a2uiWorkspace) SkillSetConfigDisabled(_ context.Context, _ string, _ bool) error { return nil }
