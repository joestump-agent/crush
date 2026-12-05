package agent

import (
	"context"

	"charm.land/fantasy"
)

// dispatchTool is agent_dispatch's isolated branch as a tool the dispatch
// tests drive directly: the fork's handle and role ride the call the way
// they did on the retired dispatch_agent tool, and the response is the
// running handle. Production reaches the same code through agent_dispatch
// with workspace "isolated".
func (c *coordinator) dispatchTool() fantasy.AgentTool {
	return fantasy.NewParallelAgentTool(
		AgentDispatchToolName,
		"isolated dispatch, for tests",
		func(ctx context.Context, params DispatchAgentParams, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			return c.dispatchIsolated(ctx, params, call)
		},
	)
}

// The retired fork tool names, as fixtures name them: the isolated
// dispatch is agent_dispatch's workspace "isolated", its steer is
// agent_send, and its cancel is agent_stop.
const (
	DispatchAgentToolName  = AgentDispatchToolName
	MessageAgentToolName   = AgentSendToolName
	CancelDispatchToolName = AgentStopToolName
)
