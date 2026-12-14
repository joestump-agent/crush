package mcp

import (
	"context"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// livePromptSession spins up an in-memory MCP server that exposes a single
// prompt (which templates its "name" argument) and returns a connected
// *ClientSession, mirroring liveSession in lifecycle_test.go.
func livePromptSession(t *testing.T) *ClientSession {
	t.Helper()

	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	server := mcp.NewServer(&mcp.Implementation{Name: "srv"}, nil)
	server.AddPrompt(
		&mcp.Prompt{
			Name:        "greet",
			Description: "Greet someone by name",
			Arguments: []*mcp.PromptArgument{
				{Name: "name", Description: "Who to greet", Required: true},
			},
		},
		func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
			who := req.Params.Arguments["name"]
			return &mcp.GetPromptResult{
				Messages: []*mcp.PromptMessage{
					{Role: "user", Content: &mcp.TextContent{Text: "Hello, " + who + "!"}},
				},
			}, nil
		},
	)
	serverSession, err := server.Connect(context.Background(), serverTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = serverSession.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	client := mcp.NewClient(&mcp.Implementation{Name: "crush-test"}, nil)
	clientSession, err := client.Connect(ctx, clientTransport, nil)
	require.NoError(t, err)

	return &ClientSession{ClientSession: clientSession, cancel: cancel}
}

func TestListPrompts_ReturnsServerPrompts(t *testing.T) {
	const name = "test-list-prompts"
	t.Cleanup(func() {
		sessions.Del(name)
		allPrompts.Del(name)
		states.Del(name)
	})

	sess := livePromptSession(t)
	t.Cleanup(func() { _ = sess.Close() })
	sessions.Set(name, sess)

	cfg := config.NewTestStore(&config.Config{MCP: config.MCPs{name: {Type: config.MCPStdio}}})

	prompts, err := ListPrompts(context.Background(), cfg, name)
	require.NoError(t, err)
	require.Len(t, prompts, 1)
	require.Equal(t, "greet", prompts[0].Name)
	require.Equal(t, "Greet someone by name", prompts[0].Description)
	require.Len(t, prompts[0].Arguments, 1)
	require.Equal(t, "name", prompts[0].Arguments[0].Name)
	require.True(t, prompts[0].Arguments[0].Required)

	// ListPrompts should have refreshed the cache and the prompt count.
	cached, ok := allPrompts.Get(name)
	require.True(t, ok)
	require.Len(t, cached, 1)
	info, ok := GetState(name)
	require.True(t, ok)
	require.Equal(t, 1, info.Counts.Prompts)
}

func TestGetPromptMessages_RendersArguments(t *testing.T) {
	const name = "test-get-prompt"
	t.Cleanup(func() {
		sessions.Del(name)
		allPrompts.Del(name)
		states.Del(name)
	})

	sess := livePromptSession(t)
	t.Cleanup(func() { _ = sess.Close() })
	sessions.Set(name, sess)

	cfg := config.NewTestStore(&config.Config{MCP: config.MCPs{name: {Type: config.MCPStdio}}})

	messages, err := GetPromptMessages(context.Background(), cfg, name, "greet", map[string]string{"name": "Ada"})
	require.NoError(t, err)
	require.Equal(t, []string{"Hello, Ada!"}, messages)
}

// promptSessionWithMessages spins up an in-memory MCP server exposing a
// single prompt "p" that returns the given messages, registers it under
// name, and returns its config store.
func promptSessionWithMessages(t *testing.T, name string, msgs ...*mcp.PromptMessage) *config.ConfigStore {
	t.Helper()
	t.Cleanup(func() {
		sessions.Del(name)
		allPrompts.Del(name)
		states.Del(name)
	})

	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	server := mcp.NewServer(&mcp.Implementation{Name: "srv"}, nil)
	server.AddPrompt(
		&mcp.Prompt{Name: "p"},
		func(context.Context, *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
			return &mcp.GetPromptResult{Messages: msgs}, nil
		},
	)
	serverSession, err := server.Connect(context.Background(), serverTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = serverSession.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	client := mcp.NewClient(&mcp.Implementation{Name: "crush-test"}, nil)
	clientSession, err := client.Connect(ctx, clientTransport, nil)
	require.NoError(t, err)
	sess := &ClientSession{ClientSession: clientSession, cancel: cancel}
	t.Cleanup(func() { _ = sess.Close() })
	sessions.Set(name, sess)

	return config.NewTestStore(&config.Config{MCP: config.MCPs{name: {Type: config.MCPStdio}}})
}

// A server that advertises the prompts capability but answers prompts/list
// with "Method not found" must degrade to no prompts, as the resources path
// does, instead of failing the listing.
func TestListPrompts_MethodNotFoundReturnsEmpty(t *testing.T) {
	const name = "test-prompts-method-not-found"
	t.Cleanup(func() {
		sessions.Del(name)
		allPrompts.Del(name)
		states.Del(name)
	})

	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	server := mcp.NewServer(&mcp.Implementation{Name: "srv"}, nil)
	// A registered prompt makes the server advertise the prompts capability;
	// otherwise getPrompts returns before ever calling prompts/list.
	server.AddPrompt(
		&mcp.Prompt{Name: "stub"},
		func(context.Context, *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
			return &mcp.GetPromptResult{}, nil
		},
	)
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == "prompts/list" {
				return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "prompts not supported"}
			}
			return next(ctx, method, req)
		}
	})
	serverSession, err := server.Connect(context.Background(), serverTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = serverSession.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	client := mcp.NewClient(&mcp.Implementation{Name: "crush-test"}, nil)
	clientSession, err := client.Connect(ctx, clientTransport, nil)
	require.NoError(t, err)
	sess := &ClientSession{ClientSession: clientSession, cancel: cancel}
	t.Cleanup(func() { _ = sess.Close() })
	sessions.Set(name, sess)
	require.NotNil(t, sess.InitializeResult().Capabilities.Prompts)

	cfg := config.NewTestStore(&config.Config{MCP: config.MCPs{name: {Type: config.MCPStdio}}})
	prompts, err := ListPrompts(context.Background(), cfg, name)
	require.NoError(t, err, "method-not-found from prompts/list must degrade to empty, not an error")
	require.Empty(t, prompts)
	info, ok := GetState(name)
	require.True(t, ok)
	require.Equal(t, StateConnected, info.State)
}

// Errors other than method-not-found must still surface.
func TestListPrompts_OtherErrorsSurface(t *testing.T) {
	const name = "test-prompts-other-error"
	t.Cleanup(func() {
		sessions.Del(name)
		allPrompts.Del(name)
		states.Del(name)
	})

	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	server := mcp.NewServer(&mcp.Implementation{Name: "srv"}, nil)
	server.AddPrompt(
		&mcp.Prompt{Name: "stub"},
		func(context.Context, *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
			return &mcp.GetPromptResult{}, nil
		},
	)
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == "prompts/list" {
				return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "boom"}
			}
			return next(ctx, method, req)
		}
	})
	serverSession, err := server.Connect(context.Background(), serverTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = serverSession.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	client := mcp.NewClient(&mcp.Implementation{Name: "crush-test"}, nil)
	clientSession, err := client.Connect(ctx, clientTransport, nil)
	require.NoError(t, err)
	sess := &ClientSession{ClientSession: clientSession, cancel: cancel}
	t.Cleanup(func() { _ = sess.Close() })
	sessions.Set(name, sess)

	cfg := config.NewTestStore(&config.Config{MCP: config.MCPs{name: {Type: config.MCPStdio}}})
	_, err = ListPrompts(context.Background(), cfg, name)
	require.Error(t, err)
}

// Text from every role is kept; the MCP spec lets a prompt seed assistant
// turns too.
func TestGetPromptMessages_IncludesAllRoles(t *testing.T) {
	cfg := promptSessionWithMessages(t, "test-prompt-multi-role",
		&mcp.PromptMessage{Role: "user", Content: &mcp.TextContent{Text: "Here is the style guide."}},
		&mcp.PromptMessage{Role: "assistant", Content: &mcp.TextContent{Text: "Understood, I will follow it."}},
		&mcp.PromptMessage{Role: "user", Content: &mcp.TextContent{Text: "Great."}},
	)

	got, err := GetPromptMessages(context.Background(), cfg, "test-prompt-multi-role", "p", nil)
	require.NoError(t, err)
	require.Equal(t, []string{
		"Here is the style guide.",
		"Understood, I will follow it.",
		"Great.",
	}, got)
}

// Non-text content is skipped on its own; it must not take text messages
// down with it, and a prompt of only non-text content yields no messages.
func TestGetPromptMessages_SkipsNonTextContent(t *testing.T) {
	cfg := promptSessionWithMessages(t, "test-prompt-non-text",
		&mcp.PromptMessage{Role: "user", Content: &mcp.TextContent{Text: "look at this"}},
		&mcp.PromptMessage{Role: "assistant", Content: &mcp.ImageContent{Data: []byte("fakepng"), MIMEType: "image/png"}},
	)

	got, err := GetPromptMessages(context.Background(), cfg, "test-prompt-non-text", "p", nil)
	require.NoError(t, err)
	require.Equal(t, []string{"look at this"}, got)

	cfg = promptSessionWithMessages(t, "test-prompt-image-only",
		&mcp.PromptMessage{Role: "user", Content: &mcp.ImageContent{Data: []byte("fakepng"), MIMEType: "image/png"}},
	)
	got, err = GetPromptMessages(context.Background(), cfg, "test-prompt-image-only", "p", nil)
	require.NoError(t, err)
	require.Empty(t, got)
}
