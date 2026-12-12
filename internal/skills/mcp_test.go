// MCP-served skill registry, merge, and read routing
//
// Covers the skills-package half of SEP-2640 support: the mcp:// path
// scheme, the per-server skill registry, collision-safe merging into the
// local skill set, and the reader-hook routing that ReadContent and the
// view tool go through. The wire side (listing, fetching, verification) is
// tested in internal/agent/tools/mcp/skills_test.go.
//
// @joestump-agent 12/08/2026 - Initial tests for MCP-served skills.

package skills

import (
	"context"
	"strings"
	"testing"
)

func fakeMCPSkill(server, name string) *Skill {
	uri := "skill://" + name + "/" + SkillFileName
	path := MCPSkillPath(server, uri)
	return &Skill{
		Name:          name,
		Description:   "Test skill " + name,
		Path:          strings.TrimSuffix(path, "/"+SkillFileName),
		SkillFilePath: path,
		MCPSkill: &MCPSkillRef{
			Server:      server,
			URI:         uri,
			Frontmatter: map[string]any{"name": name, "description": "Test skill " + name},
			Resources: []MCPSkillResource{
				{URI: uri, Digest: "sha256:" + strings.Repeat("0", 64), Size: 10},
			},
		},
	}
}

func TestMCPSkillPathRoundTrip(t *testing.T) {
	path := MCPSkillPath("signal-cli", "skill://signal-messaging/SKILL.md")
	if path != "mcp://signal-cli/signal-messaging/SKILL.md" {
		t.Fatalf("unexpected path: %s", path)
	}
	server, uri, ok := ParseMCPSkillPath(path)
	if !ok || server != "signal-cli" || uri != "skill://signal-messaging/SKILL.md" {
		t.Fatalf("parse round trip failed: %q %q %v", server, uri, ok)
	}

	server, uri, ok = ParseMCPSkillPath("mcp://srv/demo/references/guide.md")
	if !ok || server != "srv" || uri != "skill://demo/references/guide.md" {
		t.Fatalf("supporting file parse failed: %q %q %v", server, uri, ok)
	}

	for _, bad := range []string{"", "mcp://", "mcp:///x", "mcp://onlyauthority", "/abs/path", "skill://demo/SKILL.md"} {
		if IsMCPSkillPath(bad) && !strings.HasPrefix(bad, MCPSkillPrefix) {
			t.Errorf("IsMCPSkillPath(%q) disagrees with the prefix", bad)
		}
		if _, _, ok := ParseMCPSkillPath(bad); ok {
			t.Errorf("expected ParseMCPSkillPath(%q) to fail", bad)
		}
	}
}

func TestRegisterAndUnregisterMCPSkills(t *testing.T) {
	t.Cleanup(func() {
		UnregisterMCPSkills("srv-a")
		UnregisterMCPSkills("srv-b")
	})

	RegisterMCPSkills("srv-a", []*Skill{fakeMCPSkill("srv-a", "alpha")})
	RegisterMCPSkills("srv-b", []*Skill{fakeMCPSkill("srv-b", "beta")})
	if got := len(MCPSkills()); got != 2 {
		t.Fatalf("expected 2 registered skills, got %d", got)
	}

	// Re-registering one server replaces only that server's set.
	RegisterMCPSkills("srv-a", []*Skill{fakeMCPSkill("srv-a", "alpha-v2")})
	var names []string
	for _, s := range MCPSkills() {
		names = append(names, s.Name)
	}
	if len(names) != 2 || !contains(names, "alpha-v2") || !contains(names, "beta") {
		t.Fatalf("expected [alpha-v2 beta], got %v", names)
	}

	UnregisterMCPSkills("srv-a")
	names = names[:0]
	for _, s := range MCPSkills() {
		names = append(names, s.Name)
	}
	if len(names) != 1 || names[0] != "beta" {
		t.Fatalf("expected [beta] after unregister, got %v", names)
	}
}

func TestMergeMCPSkillsSkipsNameCollisions(t *testing.T) {
	t.Cleanup(func() { UnregisterMCPSkills("srv-m") })

	local := []*Skill{{Name: "alpha", Description: "local alpha"}}
	RegisterMCPSkills("srv-m", []*Skill{
		fakeMCPSkill("srv-m", "alpha"), // collides with the local skill
		fakeMCPSkill("srv-m", "gamma"), // unique, joins
	})

	merged := MergeMCPSkills(local)
	if len(local) != 1 {
		t.Fatalf("MergeMCPSkills mutated the local slice: %d entries", len(local))
	}
	if len(merged) != 2 {
		t.Fatalf("expected 2 merged skills, got %d", len(merged))
	}
	if merged[0].Name != "alpha" || merged[0].MCPSkill != nil {
		t.Fatalf("the local alpha must win the collision, got %+v", merged[0])
	}
	if merged[1].Name != "gamma" || merged[1].MCPSkill == nil {
		t.Fatalf("expected the unique MCP skill to join, got %+v", merged[1])
	}
}

func TestReadMCPSkillContentRoutesThroughHook(t *testing.T) {
	const srv = "srv-read"
	t.Cleanup(func() {
		UnregisterMCPSkills(srv)
		SetMCPSkillReader(nil)
	})

	skill := fakeMCPSkill(srv, "demo")
	RegisterMCPSkills(srv, []*Skill{skill})

	var gotServer string
	var gotURI string
	SetMCPSkillReader(func(_ context.Context, ref *MCPSkillRef, uri string) ([]byte, error) {
		gotServer, gotURI = ref.Server, uri
		return []byte("content"), nil
	})

	data, err := ReadMCPSkillContent(context.Background(), skill.SkillFilePath)
	if err != nil {
		t.Fatalf("read failed: %v", err)
	}
	if string(data) != "content" || gotServer != srv || gotURI != skill.MCPSkill.URI {
		t.Fatalf("unexpected read: %q server=%q uri=%q", data, gotServer, gotURI)
	}

	// A supporting file routes with its own URI against the same manifest.
	_, err = ReadMCPSkillContent(context.Background(), MCPSkillPath(srv, "skill://demo/references/guide.md"))
	if err != nil {
		t.Fatalf("supporting file read failed: %v", err)
	}
	if gotURI != "skill://demo/references/guide.md" {
		t.Fatalf("supporting file URI wrong: %q", gotURI)
	}

	if _, err := ReadMCPSkillContent(context.Background(), "mcp://srv/nope/SKILL.md"); err == nil {
		t.Fatal("expected unknown skill to fail")
	}

	SetMCPSkillReader(nil)
	if _, err := ReadMCPSkillContent(context.Background(), skill.SkillFilePath); err == nil {
		t.Fatal("expected missing reader hook to fail")
	}
}

func TestReadContentMCPSkillBranch(t *testing.T) {
	const srv = "srv-cat"
	t.Cleanup(func() {
		UnregisterMCPSkills(srv)
		SetMCPSkillReader(nil)
	})

	skill := fakeMCPSkill(srv, "demo")
	RegisterMCPSkills(srv, []*Skill{skill})
	SetMCPSkillReader(func(_ context.Context, _ *MCPSkillRef, _ string) ([]byte, error) {
		return []byte("body"), nil
	})

	content, result, err := ReadContent(context.Background(), []*Skill{skill}, nil, "", skill.SkillFilePath)
	if err != nil {
		t.Fatalf("ReadContent failed: %v", err)
	}
	if string(content) != "body" {
		t.Fatalf("unexpected content: %q", content)
	}
	if result.Source != SourceMCP {
		t.Fatalf("expected source mcp, got %q", result.Source)
	}
}

func TestMCPSkillValidatePathCheck(t *testing.T) {
	skill := fakeMCPSkill("srv", "demo")
	if err := skill.Validate(); err != nil {
		t.Fatalf("valid MCP skill failed validation: %v", err)
	}

	mismatched := fakeMCPSkill("srv", "demo")
	mismatched.Name = "other"
	if err := mismatched.Validate(); err == nil {
		t.Fatal("expected name/directory mismatch to fail validation")
	}
}

func TestToPromptXMLMarksMCPSkill(t *testing.T) {
	skill := fakeMCPSkill("srv", "demo")
	xml := ToPromptXML([]*Skill{skill})
	if !strings.Contains(xml, "<type>mcp</type>") {
		t.Fatalf("expected an mcp type marker, got:\n%s", xml)
	}
	if !strings.Contains(xml, skill.SkillFilePath) {
		t.Fatalf("expected the mcp:// location, got:\n%s", xml)
	}
}

func TestActiveSkillsMergesMCPSkills(t *testing.T) {
	const srv = "srv-disc"
	t.Cleanup(func() { UnregisterMCPSkills(srv) })

	RegisterMCPSkills(srv, []*Skill{fakeMCPSkill(srv, "demo")})

	local := &Skill{
		Name:          "local-one",
		Description:   "local",
		Path:          "/tmp/x/local-one",
		SkillFilePath: "/tmp/x/local-one/" + SkillFileName,
	}

	// Registered after construction: the merge is live, so the MCP skill
	// shows up without a reload.
	mgr := NewManager([]*Skill{local}, []*Skill{local}, nil)
	active := mgr.ActiveSkills()
	if !containsSkill(active, "demo") || !containsSkill(active, "local-one") {
		t.Fatalf("expected both skills active, got %d", len(active))
	}

	// DisabledSkills applies to MCP skills like any other.
	disabledMgr := NewManager([]*Skill{local}, []*Skill{local}, nil, WithDisabledSkills([]string{"demo"}))
	active = disabledMgr.ActiveSkills()
	if containsSkill(active, "demo") || !containsSkill(active, "local-one") {
		t.Fatal("expected the disabled MCP skill filtered from the active set")
	}

	// A local skill with the same name wins the collision; the MCP entry
	// is skipped, not stacked.
	collide := &Skill{
		Name:          "demo",
		Description:   "local demo",
		Path:          "/tmp/x/demo",
		SkillFilePath: "/tmp/x/demo/" + SkillFileName,
	}
	collideMgr := NewManager([]*Skill{collide}, []*Skill{collide}, nil)
	active = collideMgr.ActiveSkills()
	demos := 0
	for _, s := range active {
		if s.Name == "demo" {
			demos++
			if s.MCPSkill != nil {
				t.Fatal("the local skill must win the collision")
			}
		}
	}
	if demos != 1 {
		t.Fatalf("expected exactly one demo skill, got %d", demos)
	}
}

func contains(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}
	return false
}

func containsSkill(skills []*Skill, name string) bool {
	for _, s := range skills {
		if s.Name == name {
			return true
		}
	}
	return false
}
