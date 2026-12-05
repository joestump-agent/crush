package agent

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The fork's dispatch_agent family folded into agent_dispatch (#600). A
// model-facing description that still names a retired tool sends the
// model after a tool its palette no longer has, so none may.
func TestToolDescriptionsNameNoRetiredTools(t *testing.T) {
	t.Parallel()
	descriptions := map[string]string{
		AgentDispatchToolName:   agentDispatchToolDescription + isolatedDispatchDescription,
		AgentSendToolName:       agentSendToolDescription,
		AgentStatusToolName:     agentStatusToolDescription,
		AgentStopToolName:       agentStopToolDescription,
		AgentToolName:           agentToolDescription,
		ApplyDispatchToolName:   applyDispatchToolDescription,
		DismissDispatchToolName: dismissDispatchToolDescription,
	}
	for name, description := range descriptions {
		for _, retired := range []string{"dispatch_agent", "message_agent", "cancel_dispatch"} {
			require.NotContains(t, description, retired, "%s's description names the retired %s tool", name, retired)
		}
	}
}
