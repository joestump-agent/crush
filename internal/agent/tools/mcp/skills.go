// Skills over MCP client (SEP-2640, io.modelcontextprotocol/skills)
//
// MCP servers can publish Agent Skills alongside their tools. This file is
// the client half: it registers the two required wire methods on every
// client, detects the extension in the server's initialize capabilities,
// pages skills/list into skills.Skill objects (registered in the skills
// package's MCP registry), and installs the reader hook that fetches a
// skill file over resources/read and verifies it — size, SHA-256 digest,
// and for SKILL.md the frontmatter against the manifest — before the bytes
// reach a model or a user.
//
// The go-sdk pins at v1.8.0 expose the extension seam (AddSendingCustom-
// Method/CallCustomMethod with ParamsBase/ResultBase), so no SDK fork or
// upgrade is needed; the SDK's own extensions/skills client package is not
// in any release yet and would only be adopted when one ships.
//
// A failed listing degrades to "no skills from this server": the server's
// tools keep working, and the next connect (or renewal) retries.
//
// @joestump-agent 12/07/2026 - Initial implementation of the skills client.

package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	crushskills "github.com/charmbracelet/crush/internal/skills"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	// SkillsExtensionID identifies the Skills extension (SEP-2640) in a
	// server's capabilities.extensions.
	SkillsExtensionID = "io.modelcontextprotocol/skills"

	methodSkillsList = "skills/list"
	methodSkillsGet  = "skills/get"
)

func init() {
	// Install the fetch-and-verify reader the skills package routes mcp://
	// skill reads through. Tests may replace it via SetMCPSkillReader.
	crushskills.SetMCPSkillReader(fetchMCPSkillFile)
}

// ---------------------------------------------------------------------------
// Wire types (SEP-2640)
// ---------------------------------------------------------------------------

type ListSkillsParams struct {
	mcp.ParamsBase
	Cursor string `json:"cursor,omitempty"`
}

type ListSkillsResult struct {
	mcp.ResultBase
	ResultType string      `json:"resultType,omitempty"`
	Skills     []WireSkill `json:"skills"`
	NextCursor string      `json:"nextCursor,omitempty"`
	TTLMS      int64       `json:"ttlMs,omitempty"`
	CacheScope string      `json:"cacheScope,omitempty"`
}

type WireSkillResource struct {
	URI    string `json:"uri"`
	Digest string `json:"digest"`
	Size   int64  `json:"size"`
}

// WireSkill is one skills/list entry. Resources is kept raw because the
// spec unions an array of manifests with the string "dynamic".
type WireSkill struct {
	URI         string          `json:"uri"`
	Frontmatter map[string]any  `json:"frontmatter"`
	Resources   json.RawMessage `json:"resources"`
}

type GetSkillParams struct {
	mcp.ParamsBase
	URI string `json:"uri"`
}

type GetSkillResult struct {
	mcp.ResultBase
	ResultType string     `json:"resultType,omitempty"`
	Skill      *WireSkill `json:"skill"`
	TTLMS      int64      `json:"ttlMs,omitempty"`
	CacheScope string     `json:"cacheScope,omitempty"`
}

// registerSkillsMethods registers the extension's methods on a client
// before it connects. CallCustomMethod refuses unregistered methods, so
// this must run on every client construction.
func registerSkillsMethods(client *mcp.Client) error {
	if err := mcp.AddSendingCustomMethod[*ListSkillsParams, *ListSkillsResult](client, methodSkillsList); err != nil {
		return err
	}
	return mcp.AddSendingCustomMethod[*GetSkillParams, *GetSkillResult](client, methodSkillsGet)
}

// hasSkillsExtension reports whether a server declared the Skills extension
// in its initialize capabilities. Clients must only issue skills/* against
// a server that declared it.
func hasSkillsExtension(res *mcp.InitializeResult) bool {
	if res == nil || res.Capabilities == nil {
		return false
	}
	_, ok := res.Capabilities.Extensions[SkillsExtensionID]
	return ok
}

// ---------------------------------------------------------------------------
// Listing
// ---------------------------------------------------------------------------

// listServerSkills pages through skills/list and converts every valid entry
// into a skills.Skill. Invalid entries are skipped with a warning: one
// malformed entry must not cost the server its whole skill set.
func listServerSkills(ctx context.Context, session *mcp.ClientSession, server string) ([]*crushskills.Skill, error) {
	var out []*crushskills.Skill
	cursor := ""
	for {
		params := &ListSkillsParams{}
		if cursor != "" {
			params.Cursor = cursor
		}
		result, err := mcp.CallCustomMethod[*ListSkillsParams, *ListSkillsResult](ctx, session, methodSkillsList, params)
		if err != nil {
			return nil, fmt.Errorf("skills/list: %w", err)
		}
		for _, entry := range result.Skills {
			skill, err := buildMCPSkill(server, entry)
			if err != nil {
				slog.Warn("Skipping invalid MCP skill entry",
					"server", server, "uri", entry.URI, "error", err)
				continue
			}
			out = append(out, skill)
		}
		// An entry is atomic and a skill's resources are never split across
		// pages; a cursor repeating the previous one would spin, so stop.
		if result.NextCursor == "" || result.NextCursor == cursor {
			break
		}
		cursor = result.NextCursor
	}
	return out, nil
}

// buildMCPSkill converts one wire entry into a skills.Skill. The registry
// half of the skill (name, description) comes from the entry's frontmatter
// alone — SEP-2640 explicitly allows building a registry without fetching
// any SKILL.md, and the body is fetched lazily through the reader hook.
func buildMCPSkill(server string, entry WireSkill) (*crushskills.Skill, error) {
	name, _ := entry.Frontmatter["name"].(string)
	description, _ := entry.Frontmatter["description"].(string)
	resources, dynamic, err := parseWireResources(entry.Resources)
	if err != nil {
		return nil, err
	}
	ref := &crushskills.MCPSkillRef{
		Server:      server,
		URI:         entry.URI,
		Frontmatter: entry.Frontmatter,
		Resources:   resources,
		Dynamic:     dynamic,
	}
	path := crushskills.MCPSkillPath(server, entry.URI)
	skill := &crushskills.Skill{
		Name:                   name,
		Description:            description,
		UserInvocable:          frontmatterBool(entry.Frontmatter, "user-invocable"),
		DisableModelInvocation: frontmatterBool(entry.Frontmatter, "disable-model-invocation"),
		License:                frontmatterString(entry.Frontmatter, "license"),
		Compatibility:          frontmatterString(entry.Frontmatter, "compatibility"),
		Metadata:               frontmatterMetadata(entry.Frontmatter),
		Path:                   strings.TrimSuffix(path, "/"+crushskills.SkillFileName),
		SkillFilePath:          path,
		MCPSkill:               ref,
	}
	if err := skill.Validate(); err != nil {
		return nil, err
	}
	return skill, nil
}

func parseWireResources(raw json.RawMessage) ([]crushskills.MCPSkillResource, bool, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, false, fmt.Errorf("resources is required (array or \"dynamic\")")
	}
	if trimmed == `"dynamic"` {
		return nil, true, nil
	}
	var resources []WireSkillResource
	if err := json.Unmarshal(raw, &resources); err != nil {
		return nil, false, fmt.Errorf("resources must be an array or \"dynamic\": %w", err)
	}
	out := make([]crushskills.MCPSkillResource, 0, len(resources))
	for _, r := range resources {
		out = append(out, crushskills.MCPSkillResource{URI: r.URI, Digest: r.Digest, Size: r.Size})
	}
	return out, false, nil
}

func frontmatterString(fm map[string]any, key string) string {
	v, _ := fm[key].(string)
	return v
}

func frontmatterBool(fm map[string]any, key string) bool {
	v, _ := fm[key].(bool)
	return v
}

func frontmatterMetadata(fm map[string]any) map[string]string {
	raw, ok := fm["metadata"].(map[string]any)
	if !ok {
		return nil
	}
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		s, ok := v.(string)
		if !ok {
			continue
		}
		out[k] = s
	}
	return out
}

// ---------------------------------------------------------------------------
// Fetch and verify
// ---------------------------------------------------------------------------

// fetchMCPSkillFile implements the skills package's reader hook: it reads
// one file of an MCP-served skill over resources/read and verifies the
// bytes against the manifest the server published with the entry. A file
// the manifest does not list is a verification failure, not a read error —
// SEP-2640 treats unlisted content inside a skill as tampering or drift.
func fetchMCPSkillFile(ctx context.Context, ref *crushskills.MCPSkillRef, uri string) ([]byte, error) {
	session, ok := sessions.Get(ref.Server)
	if !ok {
		return nil, fmt.Errorf("MCP server %q is not connected", ref.Server)
	}
	result, err := session.ReadResource(ctx, &mcp.ReadResourceParams{URI: uri})
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", uri, err)
	}
	data, err := skillResourceBytes(result)
	if err != nil {
		return nil, err
	}
	if err := verifySkillFile(ref, uri, data); err != nil {
		return nil, err
	}
	return data, nil
}

func skillResourceBytes(result *mcp.ReadResourceResult) ([]byte, error) {
	if result == nil || len(result.Contents) == 0 {
		return nil, fmt.Errorf("resource read returned no contents")
	}
	contents := result.Contents[0]
	if len(contents.Blob) > 0 {
		return contents.Blob, nil
	}
	return []byte(contents.Text), nil
}

func verifySkillFile(ref *crushskills.MCPSkillRef, uri string, data []byte) error {
	if ref.Dynamic {
		// A dynamic skill publishes no digests, so there is nothing to
		// verify against. Nothing else bounds the content either: the
		// bytes are whatever resources/read returned, so the warning is
		// the only signal that this skill is served unverified.
		slog.Warn("MCP skill resource is dynamic; serving without integrity verification",
			"server", ref.Server, "uri", uri)
		return nil
	}
	var manifest *crushskills.MCPSkillResource
	for i := range ref.Resources {
		if ref.Resources[i].URI == uri {
			manifest = &ref.Resources[i]
			break
		}
	}
	if manifest == nil {
		return fmt.Errorf("resource %s is not listed in the skill manifest", uri)
	}
	if int64(len(data)) != manifest.Size {
		return fmt.Errorf("size mismatch for %s: manifest says %d bytes, got %d",
			uri, manifest.Size, len(data))
	}
	sum := sha256.Sum256(data)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	// Hex digests are case-insensitive; a server that publishes uppercase
	// hex is still describing the same bytes.
	if !strings.EqualFold(digest, manifest.Digest) {
		return fmt.Errorf("digest mismatch for %s: manifest says %s, content hashes to %s",
			uri, manifest.Digest, digest)
	}
	if uri == ref.URI {
		// The SKILL.md a host loads must carry exactly the frontmatter the
		// entry described — field for field — or the content is not what
		// was approved.
		fileFrontmatter, err := crushskills.ParseSkillFrontmatter(data)
		if err != nil {
			return fmt.Errorf("parsing frontmatter of %s: %w", uri, err)
		}
		if !frontmatterEqual(ref.Frontmatter, fileFrontmatter) {
			return fmt.Errorf("frontmatter mismatch for %s: content differs from the listed entry", uri)
		}
	}
	return nil
}

// frontmatterEqual compares two frontmatter maps through their canonical
// JSON encoding: json.Marshal sorts map keys, and numeric scalars decoded
// from YAML (int, float) and from JSON (float64) encode identically when
// they denote the same value.
func frontmatterEqual(a, b map[string]any) bool {
	ja, err := json.Marshal(a)
	if err != nil {
		return false
	}
	jb, err := json.Marshal(b)
	if err != nil {
		return false
	}
	return string(ja) == string(jb)
}
