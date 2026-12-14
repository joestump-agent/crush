package cmd

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestServeResolvesFromRoot checks that `crush serve` resolves to the server
// command through the lookup rootCmd performs, not only that the alias is
// declared. Cobra does no prefix matching, so without the alias that
// invocation fails with `unknown command "serve" for "crush"`.
func TestServeResolvesFromRoot(t *testing.T) {
	t.Parallel()

	require.Equal(t, "server", serverCmd.Name(), "the canonical name stays `server`")

	for _, name := range []string{"server", "serve"} {
		cmd, _, err := rootCmd.Find([]string{name})
		require.NoError(t, err, "rootCmd should resolve %q", name)
		require.Equal(t, serverCmd, cmd, "%q should resolve to the server command", name)
	}
}
