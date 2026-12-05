// Package workspace defines the Workspace interface used by all
// frontends (TUI, CLI) to interact with a running workspace. Two
// implementations exist: one wrapping a local app.App instance and one
// wrapping the HTTP client SDK.
package workspace

import (
	"context"
	"errors"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	mcptools "github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/config"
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
)

// Reasons the coder agent may be unavailable, returned by
// Workspace.AgentReadyErr so callers can tell a genuinely
// uninitialized agent apart from a lost server connection.
var (
	// ErrAgentNotInitialized means the workspace exists but its coder
	// agent has not been configured/initialized (e.g. no model set).
	ErrAgentNotInitialized = errors.New("coder agent is not initialized")
	// ErrServerUnreachable means the client could not reach the server
	// to determine the agent's status (server down, or the workspace was
	// torn down out from under the client).
	ErrServerUnreachable = errors.New("lost connection to the crush server")
	// ErrWorkspaceGone means the server is reachable but no longer knows
	// this client's workspace: it was torn down, or the server was
	// replaced underneath the client. The subscription loop re-registers
	// the workspace in the background when it sees this.
	ErrWorkspaceGone = errors.New("the server reset this workspace; reconnecting")
	// ErrStreamClosed means an established event stream ended.
	// Resubscribing usually succeeds immediately, but events published in
	// the meantime are lost for good, so the client treats it as a
	// degraded link that requires a resync.
	ErrStreamClosed = errors.New("the event stream closed; reconnecting")
)

// ConnectionState describes the health of the client-server link as
// reported by the [ClientWorkspace] subscription loop.
type ConnectionState int

const (
	// ConnectionDegraded means the event stream is down (or the workspace
	// was lost server-side) and the client is retrying or re-registering
	// in the background.
	ConnectionDegraded ConnectionState = iota
	// ConnectionRecovered means the event stream was re-established,
	// possibly against a re-created workspace.
	ConnectionRecovered
)

// ConnectionEvent is delivered to the TUI as a tea.Msg on degraded and
// recovered transitions of the client-server link. Local (in-process)
// workspaces never emit it.
type ConnectionEvent struct {
	State ConnectionState
	// Err is the most recent failure, set when State is
	// ConnectionDegraded.
	Err error
	// Stuck marks a degraded connection that has resisted repeated
	// recovery attempts. The loop keeps retrying regardless; the UI
	// should escalate from a transient notice to a persistent error.
	Stuck bool
}

// HostThemeEvent is delivered to the TUI as a tea.Msg when the host
// application running Crush in a pane (an editor, for example) sets or
// clears its theme on the server. Clients also receive the current theme
// when their event stream attaches, and the current theme or its absence
// after a reconnect, so the same theme can arrive more than once. Local
// (in-process) workspaces never emit it.
type HostThemeEvent struct {
	// Theme is the host's theme, or nil when the host cleared it.
	Theme *proto.HostTheme
}

// LSPClientInfo holds information about an LSP client's state. This is
// the frontend-facing type; implementations translate from the
// underlying app or proto representation.
type LSPClientInfo struct {
	Name            string
	State           lsp.ServerState
	Error           error
	DiagnosticCount int
	ConnectedAt     time.Time
}

// LSPEventType represents the type of LSP event.
type LSPEventType string

const (
	LSPEventStateChanged       LSPEventType = "state_changed"
	LSPEventDiagnosticsChanged LSPEventType = "diagnostics_changed"
)

// LSPEvent represents an LSP event forwarded to the TUI.
type LSPEvent struct {
	Type            LSPEventType
	Name            string
	State           lsp.ServerState
	Error           error
	DiagnosticCount int
}

// AgentStatus is the agent's readiness, busy state and model taken from a
// single snapshot. Busy and Model are only set when ReadyErr is nil.
type AgentStatus struct {
	ReadyErr error
	Busy     bool
	Model    AgentModel
}

// AgentModel holds the active agent and its model, as exposed to the UI.
type AgentModel struct {
	// Agent names the active agent (config.AgentCoder or config.AgentPlan),
	// which every client of a server workspace shares. Empty when unknown,
	// as with a server too old to report it.
	Agent      string
	CatwalkCfg catwalk.Model
	ModelCfg   config.SelectedModel
}

// Workspace is the main abstraction consumed by the TUI and CLI. It
// groups every operation a frontend needs to perform against a running
// workspace, regardless of whether the workspace is in-process or
// remote.
type Workspace interface {
	// Sessions
	CreateSession(ctx context.Context, title string) (session.Session, error)
	GetSession(ctx context.Context, sessionID string) (session.Session, error)
	ListSessions(ctx context.Context) ([]session.Session, error)
	// ListChildSessions returns the child sessions of the given
	// session, oldest first (creation order) (#314): the task sessions the
	// sessions picker nests under their parent. Includes every child
	// kind; callers filter.
	ListChildSessions(ctx context.Context, parentSessionID string) ([]session.Session, error)
	// ListAllChildSessions returns every child session of every
	// parent in one grouped query (#408), grouped by parent and
	// oldest-created first. Includes every child kind; callers
	// filter.
	ListAllChildSessions(ctx context.Context) ([]session.Session, error)
	SaveSession(ctx context.Context, sess session.Session) (session.Session, error)
	SetSessionChannel(ctx context.Context, sessionID, channel string) (session.Session, error)
	DeleteSession(ctx context.Context, sessionID string) error
	CreateAgentToolSessionID(messageID, toolCallID string) string
	ParseAgentToolSessionID(sessionID string) (messageID string, toolCallID string, ok bool)
	// SetCurrentSession reports the session this client is currently
	// viewing. Empty sessionID clears the entry (e.g. landing screen).
	// In single-client local mode this is a no-op. In client/server
	// mode it informs the server's per-client presence map so other
	// observers can compute attached-client counts per session.
	SetCurrentSession(ctx context.Context, sessionID string) error

	// Messages
	ListMessages(ctx context.Context, sessionID string) ([]message.Message, error)
	ListUserMessages(ctx context.Context, sessionID string) ([]message.Message, error)
	ListAllUserMessages(ctx context.Context) ([]message.Message, error)

	// RoutesChannelEvents reports whether the workspace's backing
	// process routes MCP channel events into sessions itself. When
	// true (client/server mode), frontends must not inject channel
	// messages on EventChannelMessage — the server injects each event
	// exactly once and the resulting turn arrives through the normal
	// session/message event stream. When false (in-process mode), the
	// frontend owns injection.
	RoutesChannelEvents() bool

	// Agent
	AgentRun(ctx context.Context, sessionID, prompt string, attachments ...message.Attachment) error
	AgentRunChannel(ctx context.Context, channel, sessionID, prompt string, attachments ...message.Attachment) error
	AgentRunShellCommand(ctx context.Context, sessionID, command string, termWidth int, onProgress func(string), isFirstMessage bool) (proto.ShellCommandResponse, error)
	AgentCancel(sessionID string)
	AgentIsBusy() bool
	AgentIsSessionBusy(sessionID string) bool
	AgentModel() AgentModel
	AgentIsReady() bool
	// AgentReadyErr reports nil when the coder agent is ready to accept
	// work, or a descriptive error otherwise: ErrAgentNotInitialized
	// when the agent simply isn't set up, or ErrServerUnreachable
	// (wrapped) when the client could not reach the server to find out.
	// It lets the UI show an actionable message instead of collapsing
	// both cases into "agent offline".
	AgentReadyErr() error
	AgentQueuedPrompts(sessionID string) int
	AgentQueuedPromptsList(sessionID string) []string
	// AgentRunningBackgroundJobs reports how many background shells the
	// agent has running for the session's tree.
	AgentRunningBackgroundJobs(sessionID string) int
	AgentClearQueue(sessionID string)
	AgentListCronTasks(sessionID string) []scheduler.Task
	AgentSetMain(agentID string) error
	AgentSummarize(ctx context.Context, sessionID string) error
	UpdateAgentModel(ctx context.Context) error
	SetSessionModel(ctx context.Context, sessionID string, model config.SelectedModel) error
	// AgentSessionStatus reports whether a session is busy and the model
	// it runs on, which may differ from AgentModel's default. The model is
	// zero when unknown.
	AgentSessionStatus(sessionID string) (busy bool, model AgentModel)
	InitCoderAgent(ctx context.Context) error
	InitCoderAgentNonInteractive(ctx context.Context) error
	GetDefaultSmallModel(providerID string) config.SelectedModel

	// Permissions
	//
	// PermissionGrant, PermissionGrantPersistent, and PermissionDeny
	// return true if the call resolved the pending request and false if
	// it had already been resolved by another subscriber (or is no
	// longer pending). A false return is not an error; the modal can
	// still close locally because the resolution will arrive via the
	// PermissionNotification event stream regardless of which client
	// won the race.
	PermissionGrant(perm permission.PermissionRequest) bool
	PermissionGrantPersistent(perm permission.PermissionRequest) bool
	PermissionDeny(perm permission.PermissionRequest) bool
	PermissionMode() permission.PermissionMode
	PermissionSetMode(mode permission.PermissionMode)

	// HostContext returns what the host application has in view, such
	// as its open files, or the zero context when there is no host.
	HostContext(ctx context.Context) (proto.HostContext, error)

	// Questions
	//
	// QuestionAnswer submits responses to the pending question batch
	// with the given ID.
	QuestionAnswer(batchID string, responses []question.Answer) bool

	// QuestionCancel cancels the pending question batch with the
	// given ID.
	QuestionCancel(batchID string) bool

	// Pinentry
	//
	// PinentryRespond resolves the pending GPG credential prompt with
	// the secret; PinentryCancel dismisses it. Both return false when
	// no matching prompt is pending.
	PinentryRespond(id, secret string) bool
	PinentryCancel(id string) bool
	// SSH prompts
	//
	// SSHRespond resolves the pending integrated SSH credential or
	// confirmation prompt with the secret ("yes" for confirmations);
	// SSHCancel dismisses it. Both return false when no matching prompt
	// is pending.
	SSHRespond(id, secret string) bool
	SSHCancel(id string) bool

	// FileTracker
	FileTrackerRecordRead(ctx context.Context, sessionID, path string)
	FileTrackerLastReadTime(ctx context.Context, sessionID, path string) time.Time
	FileTrackerListReadFiles(ctx context.Context, sessionID string) ([]string, error)

	// History
	ListSessionHistory(ctx context.Context, sessionID string) ([]history.File, error)

	// Agent tasks (#421)
	//
	// The dispatched-agent surface over A2A: every method reads or acts
	// through the A2A host's agent index and the A2A protocol, never the
	// dispatch registry, so both workspace modes serve it the same way.
	// Changes reach the TUI as pubsub.Event[AgentTask] messages once
	// Subscribe has run.
	//
	// ListAgentTasks returns the agents dispatched from sessionID (#399),
	// finished ones included, oldest first.
	ListAgentTasks(sessionID string) []AgentTask
	// AgentTask returns the agent whose child session is sessionID: the
	// session a dispatch card is for.
	AgentTask(sessionID string) (AgentTask, bool)
	// AgentTaskByHandle resolves an @handle among the agents dispatched
	// from sessionID (#313, #399).
	AgentTaskByHandle(sessionID, handle string) (AgentTask, bool)
	// SendAgentMessage steers the running agent dispatched from sessionID
	// under handle (#313), with the editor's attachments (#414). A
	// finished, unknown or foreign agent is refused.
	SendAgentMessage(ctx context.Context, sessionID, handle, text string, attachments []message.Attachment) error
	// CancelAgentTask stops one running dispatched agent (#373) through
	// tasks/cancel (#348); ref is a dispatch id, an @handle, or the
	// child session id.
	CancelAgentTask(ctx context.Context, ref string) error

	// LSP
	LSPStart(ctx context.Context, path string)
	LSPStopAll(ctx context.Context)
	LSPGetStates() map[string]LSPClientInfo
	LSPGetDiagnosticCounts(name string) lsp.DiagnosticCounts

	// Config (read-only data)
	Config() *config.Config
	ShouldOnboard() bool
	WorkingDir() string
	GitBranch(ctx context.Context) (string, error)
	Resolver() config.VariableResolver
	// LoadDiagnostics returns the load diagnostics the config load
	// collected and the command recorded (#560, #578): the problems
	// that did not fail the load but that the user should hear about,
	// such as an external agent that cannot be dispatched or an
	// allow-commands entry that subtracts nothing from the banned
	// list. A client workspace returns nil; the server process that
	// loaded the config logs them itself.
	LoadDiagnostics() []config.LoadDiagnostic

	// Config mutations (proxied to server in client mode)
	UpdatePreferredModel(scope config.Scope, modelType config.SelectedModelType, model config.SelectedModel) error
	SetCompactMode(scope config.Scope, enabled bool) error
	SetProviderAPIKey(scope config.Scope, providerID string, apiKey any) error
	SetConfigField(scope config.Scope, key string, value any) error
	SetConfigFields(scope config.Scope, fields map[string]any) error
	RemoveConfigField(scope config.Scope, key string) error
	ImportCopilot() (*oauth.Token, bool)
	RefreshOAuthToken(ctx context.Context, scope config.Scope, providerID string) error

	// Project lifecycle
	ProjectNeedsInitialization() (bool, error)
	MarkProjectInitialized() error
	InitializePrompt() (string, error)
	ListSkills(ctx context.Context) ([]skills.CatalogEntry, error)
	ReadSkill(ctx context.Context, skillID string) ([]byte, skills.SkillReadResult, error)
	// ReloadSkills re-discovers skills from disk and publishes updated
	// states to all subscribers (sidebar, commands dialog, etc.).
	ReloadSkills() error
	// ReloadModelDiscovery re-runs model discovery for custom providers and
	// merges any newly found models into the in-memory config. It returns
	// the number of models added across all providers.
	ReloadModelDiscovery(ctx context.Context) (int, error)
	// GetSkillStates returns the current per-skill discovery states.
	GetSkillStates() []*skills.SkillState

	// MCP operations (server-side in client mode)
	MCPGetStates() map[string]mcptools.ClientInfo
	MCPRefreshPrompts(ctx context.Context, name string)
	MCPRefreshResources(ctx context.Context, name string)
	RefreshMCPTools(ctx context.Context, name string)
	ReadMCPResource(ctx context.Context, name, uri string) ([]MCPResourceContents, error)
	ListMCPPrompts(ctx context.Context) ([]commands.MCPPrompt, error)
	// CallMCPTool invokes a tool on a named MCP server and returns its
	// text content plus any A2UI surface payload it embedded. It backs the
	// A2UI action round-trip: a button press on an MCP-served surface
	// routes back to the owning server as an a2ui_action (or a render
	// failure as an a2ui_error) without an agent turn.
	CallMCPTool(ctx context.Context, name, toolName string, args map[string]any) (MCPToolCallResult, error)
	GetMCPPrompt(clientID, promptID string, args map[string]string) (string, error)
	EnableDockerMCP(ctx context.Context) error
	DisableDockerMCP() error
	// MCPReconnect restarts a single MCP server by name. It reloads the
	// config from disk so changes to crush.json (e.g., updated args or
	// flags) are picked up, then re-resolves env vars (including
	// OAuth/OIDC token refresh commands) and is the mechanism for
	// refreshing expired credentials.
	MCPReconnect(ctx context.Context, name string) error
	MCPServersDisabled(ctx context.Context) ([]string, error)
	MCPSetServerDisabled(ctx context.Context, name string, disabled bool) error
	MCPSetServerConfigDisabled(ctx context.Context, name string, disabled bool) error
	MCPServersEnabled(ctx context.Context) ([]string, error)
	MCPStartServer(ctx context.Context, name string) error
	MCPAuthenticate(ctx context.Context, name string) error
	MCPPendingAuth() []mcptools.PendingAuthServer
	MCPAuthURL(name string) string

	// Skills toggles
	SkillsDisabled(ctx context.Context) ([]string, error)
	SkillSetDisabled(ctx context.Context, name string, disabled bool) error
	SkillsEnabled(ctx context.Context) ([]string, error)
	SkillSetConfigDisabled(ctx context.Context, name string, disabled bool) error

	// Events
	Subscribe(program *tea.Program)
	Shutdown()
}

// MCPResourceContents holds the contents of an MCP resource.
type MCPResourceContents struct {
	URI      string `json:"uri"`
	MIMEType string `json:"mime_type,omitempty"`
	Text     string `json:"text,omitempty"`
	Blob     []byte `json:"blob,omitempty"`
}

// MCPToolCallResult holds the model-facing text and any A2UI surface
// payloads from an MCP tool call.
type MCPToolCallResult struct {
	// Content is the result's text (its TextContent, joined).
	Content string `json:"content"`
	// Surfaces carries any A2UI surface payloads the result embedded.
	Surfaces []MCPToolCallSurface `json:"surfaces,omitempty"`
}

// MCPToolCallSurface is a single A2UI surface payload from a tool call.
type MCPToolCallSurface struct {
	Payload string `json:"payload"`
	URI     string `json:"uri"`
}
