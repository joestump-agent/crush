package model

import (
	"testing"

	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/stretchr/testify/require"
)

func dispatchCallTurn(input string, finished bool) message.Message {
	return message.Message{
		ID:        "a1",
		SessionID: "s1",
		Role:      message.Assistant,
		Parts: []message.ContentPart{
			message.ToolCall{ID: "before", Name: "bash", Input: "{}", Finished: true},
			message.ToolCall{ID: "tc1", Name: agent.AgentDispatchToolName, Input: input, Finished: finished},
		},
	}
}

// An agent_dispatch call joins the chat when it starts streaming, before
// any input says which workspace it runs in, so it starts as a plain
// subagent block. Once the input says isolated, the block becomes the
// dispatch card in place; a shared dispatch stays a plain block.
func TestUpdateSessionMessage_IsolatedDispatchBecomesCard(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		workspace string
		card      bool
	}{
		{workspace: agent.WorkspaceIsolated, card: true},
		{workspace: agent.WorkspaceShared, card: false},
	} {
		t.Run(tc.workspace, func(t *testing.T) {
			t.Parallel()
			m := newPrismTestUI()

			_ = m.appendSessionMessage(dispatchCallTurn("", false))
			_, isCard := m.chat.MessageItem("tc1").(*chat.DispatchToolMessageItem)
			require.False(t, isCard, "no input yet: nothing says the dispatch is isolated")
			before := m.chat.idInxMap["tc1"]

			_ = m.updateSessionMessage(dispatchCallTurn(`{"prompt":"p","label":"tester","workspace":"`+tc.workspace+`"}`, true))
			item := m.chat.MessageItem("tc1")
			require.NotNil(t, item)
			_, isCard = item.(*chat.DispatchToolMessageItem)
			require.Equal(t, tc.card, isCard)
			require.Equal(t, before, m.chat.idInxMap["tc1"], "the block keeps its place in the chat")
			require.Same(t, item, m.chat.MessageItemAt(before), "the list holds the item the index names")
			require.True(t, item.(chat.ToolMessageItem).ToolCall().Finished, "the item carries the finished call")
		})
	}
}
