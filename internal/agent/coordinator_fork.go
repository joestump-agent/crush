package agent

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"charm.land/fantasy"
	"golang.org/x/sync/errgroup"

	"github.com/charmbracelet/crush/internal/agent/prompt"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/dispatch"
	"github.com/charmbracelet/crush/internal/scheduler"
	"github.com/charmbracelet/crush/internal/semantic"
	"github.com/charmbracelet/crush/internal/symbols"
)

// liveDispatch is the coordinator's record of one running dispatch
// (#371): the cancel for the dispatch's root context, the task session
// and agent behind the run, the wander-kill state, and a done channel
// closed when the run's teardown drops the record. #372 (cancel at
// shutdown) and #373 (user-initiated cancel) build on it.
type liveDispatch struct {
	cancel    context.CancelFunc
	sessionID string
	agent     SessionAgent
	kill      *dispatchKill
	done      chan struct{}
}

// forkState carries the coordinator's dispatch, scheduling and semantic
// search wiring. It is embedded in the coordinator, so the fork's
// dispatch code reads these as plain coordinator fields while the
// upstream-shaped coordinator struct stays recognizable.
type forkState struct {
	cronStore *scheduler.Store

	liveDispatchMu sync.Mutex
	// dispatchReg, dispatchProvider and dispatchAgentBuilder are the
	// dispatch_agent tool's collaborators: the registry of live handles,
	// the worktree provider, and the builder a test substitutes for the
	// agent a dispatch runs.
	dispatchReg              *dispatch.AgentRegistry
	dispatchProvider         *dispatch.GitWorktreeProvider
	dispatchProviderErr      error
	dispatchAgentBuilder     func(context.Context, dispatchAgentOptions) (*dispatchAgent, error)
	spawnDispatch            func(func())
	pendingResults           map[string][]dispatch.DispatchResult
	dispatchCollector        *dispatch.TodoCollector
	liveDispatches           map[string]*liveDispatch
	shuttingDown             atomic.Bool
	dispatchShutdownWait     time.Duration
	dispatchShutdownRootWait time.Duration
	dispatchSlots            int
	dispatchCtx              context.Context
	dispatchSinks            []dispatch.TodoSink
	dispatchHost             DispatchHost
	dispatchQuestions        chan struct{}
	dispatchPersistWindow    time.Duration
	dispatchRecords          dispatch.DispatchRecords

	semanticStore   *semantic.Store
	semanticClient  *semantic.Client
	semanticSymbols *symbols.Extractor
}

// isInteractive reports the current tool-palette mode. Reads take the
// lock because SetInteractive flips the flag from attach goroutines.
func (c *coordinator) isInteractive() bool {
	c.agentMu.RLock()
	defer c.agentMu.RUnlock()
	return c.interactive
}

// SetInteractive implements Coordinator.
func (c *coordinator) SetInteractive(ctx context.Context, interactive bool) error {
	c.agentMu.Lock()
	if c.interactive == interactive {
		c.agentMu.Unlock()
		return nil
	}
	c.interactive = interactive
	c.agentMu.Unlock()

	// The flag flips before the rebuild so a run interleaving mid-flight
	// picks up the new palette on its own updateAgentModels pass, and so
	// a partially-failed rebuild self-heals on the next run. Rebuild
	// without agentMu held (run and UpdateModels call it the same way),
	// and cover every main agent. The dispatch registry, the injection
	// targets, the cron scheduler and the sweep are deliberately
	// untouched: they belong to the coordinator, not to either palette
	// (#420).
	c.agentMu.RLock()
	names := make([]string, 0, len(c.agents))
	for name, agent := range c.agents {
		if agent != nil {
			names = append(names, name)
		}
	}
	c.agentMu.RUnlock()
	for _, name := range names {
		c.agentMu.RLock()
		agent := c.agents[name]
		c.agentMu.RUnlock()
		if err := c.updateAgentModels(ctx, agent, name); err != nil {
			return err
		}
	}
	return nil
}

// fireScheduledTask runs a due scheduled task's prompt against its
// session. The prompt is injected as a normal user turn so it respects
// the session's busy queue: it fires between turns, never mid-response,
// matching Claude Code's scheduler semantics.
func (c *coordinator) fireScheduledTask(ctx context.Context, task scheduler.Task) error {
	if _, err := c.sessions.Get(ctx, task.SessionID); err != nil {
		// The session is gone (deleted or never persisted), so nothing
		// this task fires can ever land. Drop the whole session's tasks,
		// durable ones included: leaving them behind means the scheduler
		// retries a dead session on every fire, forever.
		c.cronStore.DropSession(task.SessionID)
		return fmt.Errorf("session %s for scheduled task %s no longer exists", task.SessionID, task.ID)
	}

	prompt := task.Prompt
	go func() {
		if _, err := c.Run(ctx, task.SessionID, prompt); err != nil {
			slog.Error("Scheduled task run failed", "id", task.ID, "session_id", task.SessionID, "error", err)
		}
	}()
	return nil
}

// ListCronTasks returns the scheduled tasks belonging to sessionID.
func (c *coordinator) ListCronTasks(sessionID string) []scheduler.Task {
	return c.cronStore.List(sessionID)
}

// filterDisabledTools computes an agent's effective tool list: the
// definition's resolved allow list minus the user's disabled tools,
// applied last so a definition can never widen user policy (#432).
// The returned slice is a fresh copy; the definition's list is shared.
func filterDisabledTools(allowed, disabled []string) []string {
	return slices.DeleteFunc(slices.Clone(allowed), func(name string) bool {
		return slices.Contains(disabled, name)
	})
}

// hasEnabledDispatchAgent reports whether any builtin dispatch-role
// agent is enabled (#432). With none, the dispatch and message tools
// have nothing to act on and stay off the palette.
func hasEnabledDispatchAgent(c *config.Config) bool {
	for _, a := range c.Agents {
		if a.Role == config.AgentRoleDispatch && a.Runtime == config.AgentRuntimeBuiltin && !a.Disabled {
			return true
		}
	}
	return false
}

// mcpAgentTool is the slice of *tools.Tool filterMCPTools reads: the
// tool itself plus the server and tool names it is filtered by.
type mcpAgentTool interface {
	fantasy.AgentTool
	Name() string
	MCP() string
	MCPToolName() string
}

// filterMCPTools keeps the MCP tools an agent's definition allows
// (#432): a nil AllowedMCP means no restriction, an empty one allows
// no MCP tools, and entries allow a whole server or named tools on it
// (the config resolves server:tool pairs on load).
func filterMCPTools[T mcpAgentTool](agent config.Agent, mcpTools []T) []fantasy.AgentTool {
	var filtered []fantasy.AgentTool
	for _, tool := range mcpTools {
		if agent.AllowedMCP == nil {
			// No MCP restrictions
			filtered = append(filtered, tool)
			continue
		}
		if len(agent.AllowedMCP) == 0 {
			// No MCPs allowed
			slog.Debug("No MCPs allowed", "tool", tool.Name(), "agent", agent.Name)
			break
		}

		for mcp, names := range agent.AllowedMCP {
			if mcp != tool.MCP() {
				continue
			}
			if len(names) == 0 || slices.Contains(names, tool.MCPToolName()) {
				filtered = append(filtered, tool)
				break
			}
			slog.Debug("MCP not allowed", "tool", tool.Name(), "agent", agent.Name)
		}
	}
	return filtered
}

// definitionModels is the model set an agent definition runs on (#432).
// The session agent runs on its large slot, so a definition naming the
// small slot gets the small model there, and a definition pinned to an
// explicit provider and model gets the pin; the small slot stays the
// user's small model for auxiliary work either way. A shared build serves
// each selection, so credential refreshes reach the definition's agents
// like every other.
func (c *coordinator) definitionModels(agent config.Agent, isSubAgent bool) func() ModelSet {
	switch {
	case agent.ModelRef != nil:
		sel := config.SelectedModel{Provider: agent.ModelRef.Provider, Model: agent.ModelRef.Model}
		return func() ModelSet {
			large, err := c.selectionModel(sel, isSubAgent)
			if err != nil {
				slog.Warn("Failed to build an agent's pinned model", "agent", agent.ID, "error", err)
			}
			small, _ := c.slotModel(config.SelectedModelTypeSmall, true)
			return ModelSet{Large: large, Small: small}
		}
	case agent.Model == config.SelectedModelTypeSmall:
		return c.smallOnlyModels
	default:
		if isSubAgent {
			return c.subAgentModels
		}
		return c.mainModels
	}
}

// buildAgentFor builds one agent from its resolved definition (#432):
// the prompt renders from the definition's prompt reference with the
// definition's context paths and skills, the model set comes from the
// definition, and the tools build from the definition's allow list.
// extraOpts carry caller-owned prompt sections, the coder-only
// scheduling guidance and A2UI; a file-based template that does not
// reference those fields is unaffected by them.
//
// The agent's build work joins a group of its own: a shared group must
// not gain work while a Wait is in flight (see buildAgentWithModels).
// The group is waited on by the agent's WaitReady, through its
// readiness latch.
func (c *coordinator) buildAgentFor(ctx context.Context, agent config.Agent, isSubAgent bool, extraOpts ...prompt.Option) (SessionAgent, error) {
	p, err := c.agentPrompt(agent, append([]prompt.Option{prompt.WithWorkingDir(c.cfg.WorkingDir())}, append(extraOpts, agentPromptOptions(agent)...)...)...)
	if err != nil {
		return nil, err
	}
	var ready errgroup.Group
	built, err := c.buildAgentWithModels(ctx, &ready, p, agent, isSubAgent, c.definitionModels(agent, isSubAgent))
	if err != nil {
		return nil, err
	}
	// The fork's callers (dispatch, the definition tests) take the agent
	// as ready: its prompt and tools are set before it is handed out.
	if err := ready.Wait(); err != nil {
		return nil, err
	}
	if err := c.appendDefinitionPrompt(built, agent); err != nil {
		return nil, err
	}
	return built, nil
}

// appendDefinitionPrompt lands a definition's prompt_append file after
// its rendered system prompt, verbatim (#432).
func (c *coordinator) appendDefinitionPrompt(agent SessionAgent, def config.Agent) error {
	if def.PromptAppend == "" {
		return nil
	}
	path, ok := strings.CutPrefix(def.PromptAppend, "file:")
	if !ok || path == "" {
		return fmt.Errorf("invalid prompt_append %q: want file:<path>", def.PromptAppend)
	}
	content, err := readPromptFile(c.cfg.WorkingDir(), path)
	if err != nil {
		return fmt.Errorf("read prompt_append: %w", err)
	}
	sa, ok := agent.(*sessionAgent)
	if !ok {
		return nil
	}
	sa.SetSystemPrompt(strings.TrimRight(sa.systemPrompt.Get(), "\n") + "\n\n" + content)
	return nil
}

// agentPrompt resolves an agent definition's prompt (#432): a builtin
// reference goes through the coordinator's loaded texts so a user's
// prompt override applies to it, and a file reference is read from the
// working directory.
func (c *coordinator) agentPrompt(agent config.Agent, opts ...prompt.Option) (*prompt.Prompt, error) {
	spec := agent.Prompt
	switch {
	case spec == "":
		id := agent.ID
		if _, ok := builtinPromptTemplates[id]; !ok && agent.Role == config.AgentRoleDispatch {
			id = "dispatch"
		}
		tmpl, ok := builtinPromptTemplates[id]
		if !ok {
			return nil, fmt.Errorf("agent %q has no builtin prompt", agent.ID)
		}
		if text, ok := c.promptTexts[id]; ok {
			tmpl = text
		}
		return prompt.NewPrompt(id, tmpl, opts...)
	case strings.HasPrefix(spec, "builtin:"):
		id := strings.TrimPrefix(spec, "builtin:")
		tmpl, ok := builtinPromptTemplates[id]
		if !ok {
			return nil, fmt.Errorf("unknown builtin prompt %q", id)
		}
		if text, ok := c.promptTexts[id]; ok {
			tmpl = text
		}
		return prompt.NewPrompt(id, tmpl, opts...)
	default:
		return agentPrompt(agent, c.cfg.WorkingDir(), opts...)
	}
}

// bashPermissions is the permission policy the bash tool enforces for
// an agent running against the parent config: the config's own block
// lists plus the runtime allow-commands override, which lives on the
// store so it survives config reloads.
func (c *coordinator) bashPermissions(perms *config.Permissions) *config.Permissions {
	opts := c.cfg.Config().Options
	overrides := c.cfg.Overrides()
	var configured []string
	if opts != nil {
		configured = opts.AllowedCommands
	}
	if len(configured) == 0 && len(overrides.AllowedCommands) == 0 {
		return perms
	}
	merged := new(config.Permissions)
	if perms != nil {
		*merged = *perms
	}
	merged.AllowedCommands = append(slices.Clone(merged.AllowedCommands), configured...)
	merged.AllowedCommands = append(merged.AllowedCommands, overrides.AllowedCommands...)
	return merged
}

// bashAllowAllCommands reports whether the runtime allow-all-commands
// override is on, so every bash tool the coordinator builds drops its
// command blocks.
func (c *coordinator) bashAllowAllCommands() bool {
	opts := c.cfg.Config().Options
	return (opts != nil && opts.AllowAllCommands) || c.cfg.Overrides().AllowAllCommands
}
