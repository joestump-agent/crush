// Skills-over-MCP client tests: wire shapes, verification, and the
// end-to-end flow over an in-memory transport.
//
// The e2e test stands up a real SDK server that declares the extension,
// answers skills/list, and serves the skill file as a resource, then drives
// the crush side (register methods → connect → detect → list → register →
// read through the verified hook) exactly the way createSession does.
//
// @joestump-agent 12/08/2026 - Initial tests for the skills client.

package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	crushskills "github.com/charmbracelet/crush/internal/skills"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const testDigestChar = "ab"

func testDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func TestHasSkillsExtension(t *testing.T) {
	if hasSkillsExtension(nil) {
		t.Fatal("nil result must not report the extension")
	}
	if hasSkillsExtension(&mcp.InitializeResult{}) {
		t.Fatal("missing capabilities must not report the extension")
	}
	res := &mcp.InitializeResult{Capabilities: &mcp.ServerCapabilities{}}
	if hasSkillsExtension(res) {
		t.Fatal("empty extensions must not report the extension")
	}
	res.Capabilities.Extensions = map[string]any{SkillsExtensionID: map[string]any{}}
	if !hasSkillsExtension(res) {
		t.Fatal("declared extension not detected")
	}
}

func TestBuildMCPSkill(t *testing.T) {
	entry := WireSkill{
		URI: "skill://demo/SKILL.md",
		Frontmatter: map[string]any{
			"name":           "demo",
			"description":    "A demo skill",
			"user-invocable": true,
			"license":        "MIT",
			"metadata":       map[string]any{"k": "v", "n": 1},
		},
		Resources: json.RawMessage(`[{"uri":"skill://demo/SKILL.md","digest":"` +
			strings.Repeat(testDigestChar, 32) + `","size":42}]`),
	}
	skill, err := buildMCPSkill("srv", entry)
	if err != nil {
		t.Fatalf("buildMCPSkill failed: %v", err)
	}
	if skill.Name != "demo" || skill.Description != "A demo skill" {
		t.Fatalf("unexpected identity: %+v", skill)
	}
	if !skill.UserInvocable || skill.License != "MIT" {
		t.Fatalf("unexpected frontmatter mapping: %+v", skill)
	}
	if skill.Metadata["k"] != "v" || len(skill.Metadata) != 1 {
		t.Fatalf("metadata should keep string entries only: %+v", skill.Metadata)
	}
	if skill.SkillFilePath != "mcp://srv/demo/SKILL.md" {
		t.Fatalf("unexpected path: %s", skill.SkillFilePath)
	}
	if skill.MCPSkill == nil || skill.MCPSkill.Server != "srv" || len(skill.MCPSkill.Resources) != 1 {
		t.Fatalf("unexpected ref: %+v", skill.MCPSkill)
	}
	if skill.Instructions != "" {
		t.Fatal("instructions must stay empty until the file is fetched")
	}
}

func TestBuildMCPSkillRejectsInvalid(t *testing.T) {
	base := WireSkill{
		URI:         "skill://demo/SKILL.md",
		Frontmatter: map[string]any{"name": "demo", "description": "d"},
	}

	// Missing name.
	noName := base
	noName.Frontmatter = map[string]any{"description": "d"}
	if _, err := buildMCPSkill("srv", noName); err == nil {
		t.Fatal("expected missing name to fail")
	}

	// Name does not match the URI's final segment.
	mismatched := base
	mismatched.Frontmatter = map[string]any{"name": "other", "description": "d"}
	if _, err := buildMCPSkill("srv", mismatched); err == nil {
		t.Fatal("expected name/URI mismatch to fail")
	}

	// Resources neither an array nor "dynamic".
	badResources := base
	badResources.Resources = json.RawMessage(`42`)
	if _, err := buildMCPSkill("srv", badResources); err == nil {
		t.Fatal("expected malformed resources to fail")
	}

	// Missing resources entirely.
	noResources := base
	if _, err := buildMCPSkill("srv", noResources); err == nil {
		t.Fatal("expected missing resources to fail")
	}

	// "dynamic" is accepted and carries no manifest.
	dynamic := base
	dynamic.Resources = json.RawMessage(`"dynamic"`)
	skill, err := buildMCPSkill("srv", dynamic)
	if err != nil {
		t.Fatalf("dynamic resources rejected: %v", err)
	}
	if !skill.MCPSkill.Dynamic || len(skill.MCPSkill.Resources) != 0 {
		t.Fatalf("unexpected dynamic mapping: %+v", skill.MCPSkill)
	}
}

func TestVerifySkillFile(t *testing.T) {
	content := []byte("---\nname: demo\ndescription: d\n---\n\nbody text\n")
	uri := "skill://demo/SKILL.md"
	ref := &crushskills.MCPSkillRef{
		Server:      "srv",
		URI:         uri,
		Frontmatter: map[string]any{"name": "demo", "description": "d"},
		Resources: []crushskills.MCPSkillResource{
			{URI: uri, Digest: testDigest(content), Size: int64(len(content))},
		},
	}

	if err := verifySkillFile(ref, uri, content); err != nil {
		t.Fatalf("valid content rejected: %v", err)
	}

	tampered := append([]byte(nil), content...)
	tampered[len(tampered)-6] = 'Z' // same size, different bytes
	if err := verifySkillFile(ref, uri, tampered); err == nil ||
		!strings.Contains(err.Error(), "digest mismatch") {
		t.Fatalf("expected digest mismatch, got %v", err)
	}

	if err := verifySkillFile(ref, uri, content[:len(content)-1]); err == nil ||
		!strings.Contains(err.Error(), "size mismatch") {
		t.Fatalf("expected size mismatch, got %v", err)
	}

	if err := verifySkillFile(ref, "skill://demo/evil.md", content); err == nil ||
		!strings.Contains(err.Error(), "not listed") {
		t.Fatalf("expected unlisted-file failure, got %v", err)
	}

	dynamicRef := &crushskills.MCPSkillRef{Server: "srv", URI: uri, Dynamic: true}
	if err := verifySkillFile(dynamicRef, uri, []byte("anything")); err != nil {
		t.Fatalf("dynamic skills must serve without verification: %v", err)
	}

	// Frontmatter must match the approved entry field for field.
	changedFM := &crushskills.MCPSkillRef{
		Server:      "srv",
		URI:         uri,
		Frontmatter: map[string]any{"name": "demo", "description": "d", "license": "MIT"},
		Resources: []crushskills.MCPSkillResource{
			{URI: uri, Digest: testDigest(content), Size: int64(len(content))},
		},
	}
	if err := verifySkillFile(changedFM, uri, content); err == nil ||
		!strings.Contains(err.Error(), "frontmatter mismatch") {
		t.Fatalf("expected frontmatter mismatch, got %v", err)
	}
}

func TestFrontmatterEqualNormalizesNumbers(t *testing.T) {
	// JSON-decoded entries carry float64; YAML-parsed files carry int for
	// whole numbers. Both denote the same frontmatter and must compare
	// equal through the canonical encoding.
	if !frontmatterEqual(
		map[string]any{"version": float64(1), "name": "demo"},
		map[string]any{"version": 1, "name": "demo"},
	) {
		t.Fatal("expected numeric frontmatter to compare equal")
	}
	if frontmatterEqual(
		map[string]any{"version": float64(1)},
		map[string]any{"version": float64(2)},
	) {
		t.Fatal("expected differing frontmatter to compare unequal")
	}
}

func TestSkillResourceBytes(t *testing.T) {
	text := &mcp.ReadResourceResult{
		Contents: []*mcp.ResourceContents{{URI: "u", Text: "hello"}},
	}
	data, err := skillResourceBytes(text)
	if err != nil || string(data) != "hello" {
		t.Fatalf("text extraction failed: %q %v", data, err)
	}

	blob := &mcp.ReadResourceResult{
		Contents: []*mcp.ResourceContents{{URI: "u", Blob: []byte{1, 2, 3}}},
	}
	data, err = skillResourceBytes(blob)
	if err != nil || len(data) != 3 || data[0] != 1 {
		t.Fatalf("blob extraction failed: %v %v", data, err)
	}

	if _, err := skillResourceBytes(&mcp.ReadResourceResult{}); err == nil {
		t.Fatal("expected empty contents to fail")
	}
	if _, err := skillResourceBytes(nil); err == nil {
		t.Fatal("expected nil result to fail")
	}
}

func TestSkillsFlowEndToEndOverInMemoryTransport(t *testing.T) {
	ctx := context.Background()
	const serverName = "demo-e2e"
	const skillBody = "---\nname: demo-skill\ndescription: A demo skill served in a test.\n---\n\n# Demo\n\nBody text.\n"
	skillURI := "skill://demo-skill/SKILL.md"

	resourcesJSON, err := json.Marshal([]WireSkillResource{{
		URI:    skillURI,
		Digest: testDigest([]byte(skillBody)),
		Size:   int64(len(skillBody)),
	}})
	if err != nil {
		t.Fatalf("marshaling manifest failed: %v", err)
	}

	server := mcp.NewServer(&mcp.Implementation{Name: "demo-server", Version: "0"}, &mcp.ServerOptions{
		Capabilities: &mcp.ServerCapabilities{
			Resources:  &mcp.ResourceCapabilities{},
			Extensions: map[string]any{SkillsExtensionID: map[string]any{}},
		},
	})
	server.AddResource(
		&mcp.Resource{URI: skillURI, Name: "demo-skill", MIMEType: "text/markdown", Description: "demo"},
		func(_ context.Context, _ *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			return &mcp.ReadResourceResult{
				Contents: []*mcp.ResourceContents{{URI: skillURI, MIMEType: "text/markdown", Text: skillBody}},
			}, nil
		},
	)
	err = mcp.AddReceivingCustomMethod(server, methodSkillsList,
		func(_ context.Context, _ *mcp.ServerSession, _ *ListSkillsParams) (*ListSkillsResult, error) {
			return &ListSkillsResult{
				ResultType: "complete",
				Skills: []WireSkill{{
					URI: skillURI,
					Frontmatter: map[string]any{
						"name":        "demo-skill",
						"description": "A demo skill served in a test.",
					},
					Resources: resourcesJSON,
				}},
			}, nil
		})
	if err != nil {
		t.Fatalf("registering server-side skills/list failed: %v", err)
	}

	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	serverCtx, stopServer := context.WithCancel(ctx)
	defer stopServer()
	if _, err := server.Connect(serverCtx, serverTransport, nil); err != nil {
		t.Fatalf("server connect failed: %v", err)
	}

	client := mcp.NewClient(&mcp.Implementation{Name: "crush-test", Version: "0"}, nil)
	if err := registerSkillsMethods(client); err != nil {
		t.Fatalf("registering skills methods failed: %v", err)
	}
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client connect failed: %v", err)
	}
	defer session.Close()

	if !hasSkillsExtension(session.InitializeResult()) {
		t.Fatal("server did not observe the skills extension declaration")
	}

	skillsList, err := listServerSkills(ctx, session, serverName)
	if err != nil {
		t.Fatalf("listServerSkills failed: %v", err)
	}
	if len(skillsList) != 1 || skillsList[0].Name != "demo-skill" {
		t.Fatalf("unexpected listing: %+v", skillsList)
	}

	// Mirror what createSession + the skills registry do in production:
	// the session must be reachable by name for the reader hook, and the
	// skills registered for discovery. The cancel func is a no-op: the
	// deferred session.Close below owns teardown.
	sessions.Set(serverName, &ClientSession{ClientSession: session, cancel: func() {}})
	crushskills.RegisterMCPSkills(serverName, skillsList)
	t.Cleanup(func() {
		crushskills.UnregisterMCPSkills(serverName)
		sessions.Take(serverName)
	})

	data, err := crushskills.ReadMCPSkillContent(ctx, crushskills.MCPSkillPath(serverName, skillURI))
	if err != nil {
		t.Fatalf("verified read failed: %v", err)
	}
	if string(data) != skillBody {
		t.Fatalf("read content mismatch:\nwant %q\ngot  %q", skillBody, data)
	}

	// A file the manifest does not list must fail verification, not serve.
	if _, err := crushskills.ReadMCPSkillContent(ctx, "mcp://"+serverName+"/demo-skill/evil.md"); err == nil {
		t.Fatal("expected an unlisted file to fail verification")
	}
}
