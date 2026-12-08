// MCP-Served Agent Skills (SEP-2640)
//
// MCP servers can publish Agent Skills over the Skills extension
// (io.modelcontextprotocol/skills). The MCP layer (internal/agent/tools/mcp)
// lists a server's skills right after connecting and registers them here;
// discovery merges them into the local skill set (a name collision with a
// local skill skips the MCP entry, loudly), and reading one routes through a
// hook the MCP layer installs: fetch over resources/read, then verify size,
// SHA-256 digest, and — for SKILL.md — frontmatter against the manifest the
// server published with its entry.
//
// MCP skills are identified by an "mcp://" path that encodes the server name
// ahead of the skill's resource URI, so same-URI skills from different
// servers stay distinct and the origin is always recoverable from the path
// (SEP-2640 Skill URIs). The skills package stays free of any MCP import:
// the wire work lives behind the MCPSkillReader hook.
//
// @joestump-agent 12/07/2026 - Initial implementation of MCP-served skills.

package skills

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

// MCPSkillPrefix is the path prefix identifying an MCP-served skill file.
// It is used by the View tool and ReadContent to route reads through the
// MCP reader hook instead of the filesystem.
const MCPSkillPrefix = "mcp://"

// MCPSkillResource is one file in an MCP skill's manifest: a resource URI
// with the SHA-256 digest and byte size of its content.
type MCPSkillResource struct {
	URI    string `json:"uri"`
	Digest string `json:"digest"`
	Size   int64  `json:"size"`
}

// MCPSkillRef carries everything the reader hook needs to fetch and verify
// one file of an MCP-served skill: which server serves it, the entry's
// verbatim frontmatter, and the complete file manifest (empty when Dynamic).
type MCPSkillRef struct {
	// Server is the MCP server name — the origin half of the skill's
	// identity per SEP-2640.
	Server string
	// URI is the skill's SKILL.md resource URI (skill://<path>/SKILL.md).
	URI string
	// Frontmatter is the entry's frontmatter, verbatim.
	Frontmatter map[string]any
	// Resources is the complete manifest. Empty when Dynamic is set.
	Resources []MCPSkillResource
	// Dynamic reports a server-published skill whose content is generated
	// such that stable digests cannot be published; no integrity data is
	// available for it.
	Dynamic bool
}

// MCPSkillPath builds the synthetic identification path for one file of an
// MCP-served skill: the server name as authority, then the resource URI's
// path under skill://. The server identity and the URI are both recoverable
// from it, which SEP-2640 requires for any path a host materializes skill
// content at.
func MCPSkillPath(server, skillURI string) string {
	return MCPSkillPrefix + server + "/" + strings.TrimPrefix(skillURI, "skill://")
}

// ParseMCPSkillPath splits an MCP skill path back into the server name and
// the full resource URI.
func ParseMCPSkillPath(path string) (server, skillURI string, ok bool) {
	if !IsMCPSkillPath(path) {
		return "", "", false
	}
	rest := strings.TrimPrefix(path, MCPSkillPrefix)
	idx := strings.Index(rest, "/")
	if idx <= 0 || idx == len(rest)-1 {
		return "", "", false
	}
	return rest[:idx], "skill://" + rest[idx+1:], true
}

// IsMCPSkillPath reports whether path identifies an MCP-served skill file.
func IsMCPSkillPath(path string) bool {
	return strings.HasPrefix(path, MCPSkillPrefix)
}

var (
	mcpMu     sync.RWMutex
	mcpSkills []*Skill
)

// RegisterMCPSkills replaces the skill set registered for one MCP server.
// Reconnecting or renewing a session calls it again with the fresh listing;
// skills from other servers are untouched.
func RegisterMCPSkills(server string, registered []*Skill) {
	mcpMu.Lock()
	defer mcpMu.Unlock()
	kept := mcpSkills[:0:0]
	for _, s := range mcpSkills {
		if s.MCPSkill != nil && s.MCPSkill.Server == server {
			continue
		}
		kept = append(kept, s)
	}
	mcpSkills = append(kept, registered...)
}

// UnregisterMCPSkills drops every skill registered for one MCP server, so a
// disconnected or removed server stops contributing skills.
func UnregisterMCPSkills(server string) {
	mcpMu.Lock()
	defer mcpMu.Unlock()
	kept := mcpSkills[:0:0]
	for _, s := range mcpSkills {
		if s.MCPSkill != nil && s.MCPSkill.Server == server {
			continue
		}
		kept = append(kept, s)
	}
	mcpSkills = kept
}

// MCPSkills returns a snapshot of all registered MCP-served skills.
func MCPSkills() []*Skill {
	mcpMu.RLock()
	defer mcpMu.RUnlock()
	return append([]*Skill(nil), mcpSkills...)
}

// MergeMCPSkills appends the registered MCP skills whose names do not
// collide with a local skill. SEP-2640 forbids an MCP-served skill from
// silently shadowing — or being silently substituted for by — a same-named
// skill from another origin, so a colliding MCP entry is skipped with an
// explicit warning instead of winning or losing quietly.
func MergeMCPSkills(local []*Skill) []*Skill {
	merged := local
	seen := make(map[string]bool, len(local)+len(mcpSkills))
	for _, s := range local {
		seen[s.Name] = true
	}
	mcpMu.RLock()
	registered := append([]*Skill(nil), mcpSkills...)
	mcpMu.RUnlock()
	for _, s := range registered {
		if seen[s.Name] {
			slog.Warn("MCP skill skipped: name collides with a local skill",
				"name", s.Name, "server", s.MCPSkill.Server)
			continue
		}
		seen[s.Name] = true
		merged = append(merged, s)
	}
	return merged
}

// MCPSkillReader fetches one file of an MCP-served skill and returns its raw
// bytes. Implementations (installed by the MCP layer) must verify the bytes
// against the skill's manifest before returning them.
type MCPSkillReader func(ctx context.Context, ref *MCPSkillRef, uri string) ([]byte, error)

var (
	readerMu  sync.RWMutex
	mcpReader MCPSkillReader
)

// SetMCPSkillReader installs the reader hook. The MCP layer installs it once
// at init; tests may replace it.
func SetMCPSkillReader(fn MCPSkillReader) {
	readerMu.Lock()
	defer readerMu.Unlock()
	mcpReader = fn
}

// ReadMCPSkillContent fetches the file identified by an mcp:// path through
// the installed reader hook. The path may name the skill's SKILL.md or any
// supporting file the server listed in the skill's manifest.
func ReadMCPSkillContent(ctx context.Context, path string) ([]byte, error) {
	server, uri, ok := ParseMCPSkillPath(path)
	if !ok {
		return nil, fmt.Errorf("not an MCP skill path: %s", path)
	}
	mcpMu.RLock()
	var ref *MCPSkillRef
	for _, s := range mcpSkills {
		if s.MCPSkill == nil || s.MCPSkill.Server != server {
			continue
		}
		if path == s.SkillFilePath || strings.HasPrefix(path, strings.TrimSuffix(s.SkillFilePath, "/"+SkillFileName)+"/") {
			ref = s.MCPSkill
			break
		}
	}
	mcpMu.RUnlock()
	if ref == nil {
		return nil, fmt.Errorf("unknown MCP skill: %s", path)
	}
	readerMu.RLock()
	reader := mcpReader
	readerMu.RUnlock()
	if reader == nil {
		return nil, errors.New("MCP skill reader not installed")
	}
	return reader(ctx, ref, uri)
}

// ParseSkillFrontmatter parses the YAML frontmatter block of a SKILL.md's
// raw content into a map, for the reader hook's frontmatter verification.
func ParseSkillFrontmatter(data []byte) (map[string]any, error) {
	frontmatter, _, err := splitFrontmatter(string(data))
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := yaml.Unmarshal([]byte(frontmatter), &out); err != nil {
		return nil, fmt.Errorf("parsing frontmatter: %w", err)
	}
	return out, nil
}
