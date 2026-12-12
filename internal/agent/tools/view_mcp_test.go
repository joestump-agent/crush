// View tool: MCP-served skill reads (mcp:// paths)
//
// readMCPSkillFile routes an mcp:// path through the skills package's
// reader hook. The hook is a process global, so this test installs a fake
// and does not run in parallel with the rest of the file.
//
// @joestump 12/08/2026 - Added while reviewing #605: the view-tool branch
// had no coverage of its own.

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/skills"
	"github.com/stretchr/testify/require"
)

func TestReadMCPSkillFile(t *testing.T) {
	const server = "srv-view"
	const body = "---\nname: demo-view\ndescription: Served over MCP.\n---\n\nline one\nline two\nline three\n"
	uri := "skill://demo-view/" + skills.SkillFileName
	path := skills.MCPSkillPath(server, uri)

	skill := &skills.Skill{
		Name:          "demo-view",
		Description:   "Served over MCP.",
		Path:          strings.TrimSuffix(path, "/"+skills.SkillFileName),
		SkillFilePath: path,
		MCPSkill: &skills.MCPSkillRef{
			Server:      server,
			URI:         uri,
			Frontmatter: map[string]any{"name": "demo-view", "description": "Served over MCP."},
			Resources:   []skills.MCPSkillResource{{URI: uri, Digest: "sha256:" + strings.Repeat("0", 64), Size: int64(len(body))}},
		},
	}
	skills.RegisterMCPSkills(server, []*skills.Skill{skill})
	t.Cleanup(func() {
		skills.UnregisterMCPSkills(server)
		skills.SetMCPSkillReader(nil)
	})

	readErr := errors.New("digest mismatch")
	skills.SetMCPSkillReader(func(_ context.Context, _ *skills.MCPSkillRef, got string) ([]byte, error) {
		if got != uri {
			return nil, readErr
		}
		return []byte(body), nil
	})

	t.Run("reads and marks the skill loaded", func(t *testing.T) {
		tracker := skills.NewTracker([]*skills.Skill{skill})
		resp, err := readMCPSkillFile(context.Background(), ViewParams{FilePath: path}, tracker)
		require.NoError(t, err)
		require.False(t, resp.IsError)
		require.Contains(t, resp.Content, "line one")

		var meta ViewResponseMetadata
		require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
		require.Equal(t, ViewResourceSkill, meta.ResourceType)
		require.Equal(t, "demo-view", meta.ResourceName)
		require.Equal(t, path, meta.FilePath)
		require.True(t, tracker.IsLoaded("demo-view"))
	})

	t.Run("respects offset and limit", func(t *testing.T) {
		resp, err := readMCPSkillFile(context.Background(), ViewParams{FilePath: path, Offset: 5, Limit: 1}, nil)
		require.NoError(t, err)
		require.NotContains(t, resp.Content, "     1|")
		require.Contains(t, resp.Content, "line one")
		require.NotContains(t, resp.Content, "line two")
		require.Contains(t, resp.Content, "File has more lines")
	})

	t.Run("verification failure is a tool error, not a crash", func(t *testing.T) {
		resp, err := readMCPSkillFile(context.Background(), ViewParams{FilePath: "mcp://" + server + "/demo-view/evil.md"}, nil)
		require.NoError(t, err)
		require.True(t, resp.IsError)
		require.Contains(t, resp.Content, readErr.Error())
	})

	t.Run("unknown skill is a tool error", func(t *testing.T) {
		resp, err := readMCPSkillFile(context.Background(), ViewParams{FilePath: "mcp://" + server + "/nope/SKILL.md"}, nil)
		require.NoError(t, err)
		require.True(t, resp.IsError)
	})
}
