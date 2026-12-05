package model

import (
	"context"
	"fmt"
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

	"github.com/charmbracelet/crush/internal/pubsub"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/skills"
	"github.com/charmbracelet/crush/internal/ui/common"
	uistyles "github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/workspace"
	"github.com/stretchr/testify/require"
)

// TestSkillStatusItemsIncludesBuiltinSkills verifies sidebar skills include
// both runtime-discovered skill states and builtin skills that may not have
// emitted a SkillState event yet.
func TestSkillStatusItemsIncludesBuiltinSkills(t *testing.T) {
	t.Parallel()

	st := uistyles.CharmtonePantera()
	ui := &UI{
		com: &common.Common{Styles: &st},
		skillStates: []*skills.SkillState{
			{Name: "go-doc", Path: "/tmp/go-doc/SKILL.md", State: skills.StateNormal},
		},
	}

	items := ui.skillStatusItems()
	require.NotEmpty(t, items)

	var hasGoDoc bool
	for _, item := range items {
		if item.title == st.Resource.Name.Render("go-doc") {
			hasGoDoc = true
			break
		}
	}
	require.True(t, hasGoDoc)

	builtinSkills := skills.DiscoverBuiltin()
	require.NotEmpty(t, builtinSkills)

	var hasBuiltin bool
	for _, skill := range builtinSkills {
		if skill.Name == "go-doc" {
			continue
		}
		expected := st.Resource.Name.Render(skill.Name)
		for _, item := range items {
			if item.title == expected {
				hasBuiltin = true
				break
			}
		}
		if hasBuiltin {
			break
		}
	}
	require.True(t, hasBuiltin)
}

// toggleSkillWorkspace records config writes and skill reloads so tests can
// assert on what toggleSkill persists.
type toggleSkillWorkspace struct {
	workspace.Workspace
	cfg         *config.Config
	setKeys     []string
	setValues   []any
	reloadCalls int
}

func (w *toggleSkillWorkspace) Config() *config.Config { return w.cfg }

func (w *toggleSkillWorkspace) SetConfigField(_ config.Scope, key string, value any) error {
	w.setKeys = append(w.setKeys, key)
	w.setValues = append(w.setValues, value)
	return nil
}

func (w *toggleSkillWorkspace) ReloadSkills() error {
	w.reloadCalls++
	return nil
}

// TestToggleSkillRejectsEmptyName verifies an empty skill name (as produced
// by broken SKILL.md files) never reaches config persistence.
func TestToggleSkillRejectsEmptyName(t *testing.T) {
	t.Parallel()

	ws := &toggleSkillWorkspace{cfg: &config.Config{Options: &config.Options{}}}
	ui := &UI{com: &common.Common{Workspace: ws}}

	cmd := ui.toggleSkill("")
	require.Nil(t, cmd, "toggleSkill with an empty name must be a no-op")
	require.Empty(t, ws.setKeys, "no config field should be written")
	require.Zero(t, ws.reloadCalls, "skills should not be reloaded")
	require.Empty(t, ws.cfg.Options.DisabledSkills)
}

// TestToggleSkillPersistsAndRefreshes verifies a normal toggle still writes
// disabled_skills, reloads skills, and requests a dialog refresh.
func TestToggleSkillPersistsAndRefreshes(t *testing.T) {
	t.Parallel()

	ws := &toggleSkillWorkspace{cfg: &config.Config{Options: &config.Options{}}}
	ui := &UI{com: &common.Common{Workspace: ws}}

	cmd := ui.toggleSkill("alpha")
	require.NotNil(t, cmd)

	msg := cmd()
	_, ok := msg.(skillsRefreshedMsg)
	require.True(t, ok, "toggle should request a skills dialog refresh")
	require.Equal(t, []string{"options.disabled_skills"}, ws.setKeys)
	require.Equal(t, 1, ws.reloadCalls)
	require.Len(t, ws.setValues, 1)
	require.Equal(t, []string{"alpha"}, ws.setValues[0])
}

func TestSkillStatusItemsExcludesDisabledSkills(t *testing.T) {
	t.Parallel()

	st := uistyles.CharmtonePantera()
	ui := &UI{
		com: &common.Common{
			Styles:    &st,
			Workspace: &testWorkspace{cfg: &config.Config{Options: &config.Options{DisabledSkills: []string{"go-doc", "crush-config"}}}},
		},
		skillStates: []*skills.SkillState{
			{Name: "go-doc", Path: "/tmp/go-doc/SKILL.md", State: skills.StateNormal},
		},
	}

	items := ui.skillStatusItems()

	for _, item := range items {
		require.NotEqual(t, "go-doc", item.name)
		require.NotEqual(t, "crush-config", item.name)
	}
}

func TestSkillStatusItemsShowsErroredSkillWithRedDot(t *testing.T) {
	t.Parallel()

	st := uistyles.CharmtonePantera()
	ui := &UI{
		com: &common.Common{Styles: &st},
		skillStates: []*skills.SkillState{
			{Name: "go-doc", Path: "/tmp/go-doc/SKILL.md", State: skills.StateNormal},
			// Parse failures carry no name; the sidebar derives it from
			// the skill directory.
			{Path: "/tmp/broken/SKILL.md", State: skills.StateError, Err: fmt.Errorf("yaml: cannot unmarshal")},
			{Name: "invalid", Path: "/tmp/invalid/SKILL.md", State: skills.StateError, Err: fmt.Errorf("missing description")},
		},
	}

	items := ui.skillStatusItems()

	byName := make(map[string]skillStatusItem, len(items))
	for _, item := range items {
		byName[item.name] = item
	}

	broken, ok := byName["broken"]
	require.True(t, ok, "a parse-failed skill must still appear in the sidebar")
	require.Contains(t, broken.icon, st.Resource.ErrorIcon.String(), "errored skills must show the red dot")

	invalid, ok := byName["invalid"]
	require.True(t, ok, "a validation-failed skill must appear in the sidebar")
	require.Contains(t, invalid.icon, st.Resource.ErrorIcon.String())
}

// TestSkillStatusItemsFollowsInputs checks that each change the UI applies
// to the skill list's inputs rebuilds it, including an in-place theme swap.
func TestSkillStatusItemsFollowsInputs(t *testing.T) {
	t.Parallel()

	ui := newHostThemeTestUI(t, nil)
	ws := ui.com.Workspace.(*themeTestWorkspace).testWorkspace
	find := func(name string) (skillStatusItem, bool) {
		for _, item := range ui.skillStatusItems() {
			if item.name == name {
				return item, true
			}
		}
		return skillStatusItem{}, false
	}

	first := ui.skillStatusItems()
	require.Equal(t, &first[0], &ui.skillStatusItems()[0], "an unchanged frame reuses the list")

	ui.Update(pubsub.Event[skills.Event]{Payload: skills.Event{States: []*skills.SkillState{{Name: "fresh-skill", Path: "/tmp/fresh-skill/SKILL.md"}}}})
	_, ok := find("fresh-skill")
	require.True(t, ok, "new skill states rebuild the list")

	ui.Update(skillsOverridesLoadedMsg{disabled: map[string]bool{"fresh-skill": true}})
	_, ok = find("fresh-skill")
	require.False(t, ok, "a repository override rebuilds the list")

	ui.Update(skillsOverridesLoadedMsg{})
	ws.cfg = &config.Config{Options: &config.Options{TUI: &config.TUIOptions{}, DisabledSkills: []string{"fresh-skill"}}}
	_, ok = find("fresh-skill")
	require.False(t, ok, "a new config rebuilds the list")

	ws.cfg = &config.Config{Options: &config.Options{TUI: &config.TUIOptions{}}}
	before, _ := find("fresh-skill")
	theme := uistyles.CharmtonePantera()
	theme.Resource.Name = theme.Resource.Name.Bold(true).Underline(true)
	ui.applyTheme(theme)
	after, _ := find("fresh-skill")
	require.NotEqual(t, before.title, after.title, "a theme applied in place rebuilds the list")

	ui.skillStates = nil
	ui.Update(agentModelChangedMsg{})
	_, ok = find("fresh-skill")
	require.False(t, ok, "rebuilding the agent rebuilds the list")
}

// Workspace methods these tests never drive, stubbed so the fake keeps
// satisfying the interface as it grows.
func (w *toggleSkillWorkspace) CreateSession(_ context.Context, _ string) (session.Session, error) {
	return session.Session{}, nil
}

func (w *toggleSkillWorkspace) GetSession(_ context.Context, _ string) (session.Session, error) {
	return session.Session{}, nil
}

func (w *toggleSkillWorkspace) ListSessions(_ context.Context) ([]session.Session, error) {
	return nil, nil
}

func (w *toggleSkillWorkspace) ListChildSessions(_ context.Context, _ string) ([]session.Session, error) {
	return nil, nil
}

func (w *toggleSkillWorkspace) ListAllChildSessions(_ context.Context) ([]session.Session, error) {
	return nil, nil
}

func (w *toggleSkillWorkspace) SaveSession(_ context.Context, _ session.Session) (session.Session, error) {
	return session.Session{}, nil
}

func (w *toggleSkillWorkspace) SetSessionChannel(_ context.Context, _ string, _ string) (session.Session, error) {
	return session.Session{}, nil
}
func (w *toggleSkillWorkspace) DeleteSession(_ context.Context, _ string) error    { return nil }
func (w *toggleSkillWorkspace) CreateAgentToolSessionID(_ string, _ string) string { return "" }
func (w *toggleSkillWorkspace) ParseAgentToolSessionID(_ string) (string, string, bool) {
	return "", "", false
}
func (w *toggleSkillWorkspace) SetCurrentSession(_ context.Context, _ string) error { return nil }
func (w *toggleSkillWorkspace) ListMessages(_ context.Context, _ string) ([]message.Message, error) {
	return nil, nil
}

func (w *toggleSkillWorkspace) ListUserMessages(_ context.Context, _ string) ([]message.Message, error) {
	return nil, nil
}

func (w *toggleSkillWorkspace) ListAllUserMessages(_ context.Context) ([]message.Message, error) {
	return nil, nil
}
func (w *toggleSkillWorkspace) RoutesChannelEvents() bool { return false }
func (w *toggleSkillWorkspace) AgentRun(_ context.Context, _ string, _ string, _ ...message.Attachment) error {
	return nil
}

func (w *toggleSkillWorkspace) AgentRunChannel(_ context.Context, _ string, _ string, _ string, _ ...message.Attachment) error {
	return nil
}

func (w *toggleSkillWorkspace) AgentRunShellCommand(_ context.Context, _ string, _ string, _ int, _ func(string), _ bool) (proto.ShellCommandResponse, error) {
	return proto.ShellCommandResponse{}, nil
}
func (w *toggleSkillWorkspace) AgentIsBusy() bool                                { return false }
func (w *toggleSkillWorkspace) AgentIsSessionBusy(_ string) bool                 { return false }
func (w *toggleSkillWorkspace) AgentModel() workspace.AgentModel                 { return workspace.AgentModel{} }
func (w *toggleSkillWorkspace) AgentIsReady() bool                               { return false }
func (w *toggleSkillWorkspace) AgentReadyErr() error                             { return nil }
func (w *toggleSkillWorkspace) AgentQueuedPrompts(_ string) int                  { return 0 }
func (w *toggleSkillWorkspace) AgentQueuedPromptsList(_ string) []string         { return nil }
func (w *toggleSkillWorkspace) AgentRunningBackgroundJobs(_ string) int          { return 0 }
func (w *toggleSkillWorkspace) AgentListCronTasks(_ string) []scheduler.Task     { return nil }
func (w *toggleSkillWorkspace) AgentSetMain(_ string) error                      { return nil }
func (w *toggleSkillWorkspace) AgentSummarize(_ context.Context, _ string) error { return nil }
func (w *toggleSkillWorkspace) UpdateAgentModel(_ context.Context) error         { return nil }
func (w *toggleSkillWorkspace) SetSessionModel(_ context.Context, _ string, _ config.SelectedModel) error {
	return nil
}

func (w *toggleSkillWorkspace) AgentSessionStatus(_ string) (bool, workspace.AgentModel) {
	return false, workspace.AgentModel{}
}
func (w *toggleSkillWorkspace) InitCoderAgent(_ context.Context) error               { return nil }
func (w *toggleSkillWorkspace) InitCoderAgentNonInteractive(_ context.Context) error { return nil }
func (w *toggleSkillWorkspace) GetDefaultSmallModel(_ string) config.SelectedModel {
	return config.SelectedModel{}
}
func (w *toggleSkillWorkspace) PermissionGrant(_ permission.PermissionRequest) bool { return false }
func (w *toggleSkillWorkspace) PermissionGrantPersistent(_ permission.PermissionRequest) bool {
	return false
}
func (w *toggleSkillWorkspace) PermissionDeny(_ permission.PermissionRequest) bool { return false }
func (w *toggleSkillWorkspace) PermissionMode() permission.PermissionMode {
	return permission.PermissionModeNormal
}

func (w *toggleSkillWorkspace) HostContext(_ context.Context) (proto.HostContext, error) {
	return proto.HostContext{}, nil
}
func (w *toggleSkillWorkspace) QuestionAnswer(_ string, _ []question.Answer) bool { return false }
func (w *toggleSkillWorkspace) QuestionCancel(_ string) bool                      { return false }
func (w *toggleSkillWorkspace) PinentryRespond(_ string, _ string) bool           { return false }
func (w *toggleSkillWorkspace) PinentryCancel(_ string) bool                      { return false }
func (w *toggleSkillWorkspace) SSHRespond(_ string, _ string) bool                { return false }
func (w *toggleSkillWorkspace) SSHCancel(_ string) bool                           { return false }
func (w *toggleSkillWorkspace) FileTrackerLastReadTime(_ context.Context, _ string, _ string) time.Time {
	return time.Time{}
}

func (w *toggleSkillWorkspace) FileTrackerListReadFiles(_ context.Context, _ string) ([]string, error) {
	return nil, nil
}

func (w *toggleSkillWorkspace) ListSessionHistory(_ context.Context, _ string) ([]history.File, error) {
	return nil, nil
}
func (w *toggleSkillWorkspace) ListAgentTasks(_ string) []workspace.AgentTask { return nil }
func (w *toggleSkillWorkspace) AgentTask(_ string) (workspace.AgentTask, bool) {
	return workspace.AgentTask{}, false
}

func (w *toggleSkillWorkspace) AgentTaskByHandle(_ string, _ string) (workspace.AgentTask, bool) {
	return workspace.AgentTask{}, false
}

func (w *toggleSkillWorkspace) SendAgentMessage(_ context.Context, _ string, _ string, _ string, _ []message.Attachment) error {
	return nil
}
func (w *toggleSkillWorkspace) CancelAgentTask(_ context.Context, _ string) error { return nil }
func (w *toggleSkillWorkspace) LSPGetStates() map[string]workspace.LSPClientInfo {
	return map[string]workspace.LSPClientInfo{}
}

func (w *toggleSkillWorkspace) LSPGetDiagnosticCounts(_ string) lsp.DiagnosticCounts {
	return lsp.DiagnosticCounts{}
}
func (w *toggleSkillWorkspace) ShouldOnboard() bool                         { return false }
func (w *toggleSkillWorkspace) WorkingDir() string                          { return "" }
func (w *toggleSkillWorkspace) GitBranch(_ context.Context) (string, error) { return "", nil }
func (w *toggleSkillWorkspace) Resolver() config.VariableResolver           { return nil }
func (w *toggleSkillWorkspace) LoadDiagnostics() []config.LoadDiagnostic    { return nil }
func (w *toggleSkillWorkspace) UpdatePreferredModel(_ config.Scope, _ config.SelectedModelType, _ config.SelectedModel) error {
	return nil
}

func (w *toggleSkillWorkspace) SetCompactMode(_ config.Scope, _ bool) error { return nil }

func (w *toggleSkillWorkspace) SetProviderAPIKey(_ config.Scope, _ string, _ any) error { return nil }

func (w *toggleSkillWorkspace) SetConfigFields(_ config.Scope, _ map[string]any) error { return nil }

func (w *toggleSkillWorkspace) RemoveConfigField(_ config.Scope, _ string) error { return nil }

func (w *toggleSkillWorkspace) ImportCopilot() (*oauth.Token, bool) { return nil, false }

func (w *toggleSkillWorkspace) RefreshOAuthToken(_ context.Context, _ config.Scope, _ string) error {
	return nil
}
func (w *toggleSkillWorkspace) ProjectNeedsInitialization() (bool, error) { return false, nil }
func (w *toggleSkillWorkspace) MarkProjectInitialized() error             { return nil }
func (w *toggleSkillWorkspace) InitializePrompt() (string, error)         { return "", nil }
func (w *toggleSkillWorkspace) ListSkills(_ context.Context) ([]skills.CatalogEntry, error) {
	return nil, nil
}

func (w *toggleSkillWorkspace) ReadSkill(_ context.Context, _ string) ([]byte, skills.SkillReadResult, error) {
	return nil, skills.SkillReadResult{}, nil
}

func (w *toggleSkillWorkspace) ReloadModelDiscovery(_ context.Context) (int, error) { return 0, nil }
func (w *toggleSkillWorkspace) GetSkillStates() []*skills.SkillState                { return nil }
func (w *toggleSkillWorkspace) MCPGetStates() map[string]mcptools.ClientInfo {
	return map[string]mcptools.ClientInfo{}
}

func (w *toggleSkillWorkspace) ReadMCPResource(_ context.Context, _ string, _ string) ([]workspace.MCPResourceContents, error) {
	return nil, nil
}

func (w *toggleSkillWorkspace) ListMCPPrompts(_ context.Context) ([]commands.MCPPrompt, error) {
	return nil, nil
}

func (w *toggleSkillWorkspace) CallMCPTool(_ context.Context, _ string, _ string, _ map[string]any) (workspace.MCPToolCallResult, error) {
	return workspace.MCPToolCallResult{}, nil
}

func (w *toggleSkillWorkspace) GetMCPPrompt(_ string, _ string, _ map[string]string) (string, error) {
	return "", nil
}
func (w *toggleSkillWorkspace) EnableDockerMCP(_ context.Context) error        { return nil }
func (w *toggleSkillWorkspace) DisableDockerMCP() error                        { return nil }
func (w *toggleSkillWorkspace) MCPReconnect(_ context.Context, _ string) error { return nil }
func (w *toggleSkillWorkspace) MCPServersDisabled(_ context.Context) ([]string, error) {
	return nil, nil
}

func (w *toggleSkillWorkspace) MCPSetServerDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}

func (w *toggleSkillWorkspace) MCPSetServerConfigDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}

func (w *toggleSkillWorkspace) MCPServersEnabled(_ context.Context) ([]string, error) {
	return nil, nil
}
func (w *toggleSkillWorkspace) MCPStartServer(_ context.Context, _ string) error   { return nil }
func (w *toggleSkillWorkspace) MCPAuthenticate(_ context.Context, _ string) error  { return nil }
func (w *toggleSkillWorkspace) MCPPendingAuth() []mcptools.PendingAuthServer       { return nil }
func (w *toggleSkillWorkspace) MCPAuthURL(_ string) string                         { return "" }
func (w *toggleSkillWorkspace) SkillsDisabled(_ context.Context) ([]string, error) { return nil, nil }

func (w *toggleSkillWorkspace) SkillSetDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}

func (w *toggleSkillWorkspace) SkillsEnabled(_ context.Context) ([]string, error) { return nil, nil }

func (w *toggleSkillWorkspace) SkillSetConfigDisabled(_ context.Context, _ string, _ bool) error {
	return nil
}
