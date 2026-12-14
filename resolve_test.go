package botfiles

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// baseTree is the fixture every resolve test starts from.
func baseTree(t *testing.T) string {
	t.Helper()
	return newTree(t, map[string]string{
		"rules/AGENTS.md":                  "# shared\n",
		"rules/rules.md":                   "# rules\n",
		"skills/core/":                     "",
		"skills/core/SKILL.md":             "core\n",
		"skills/review/":                   "",
		"skills/review/SKILL.md":           "review\n",
		"skills/blast-radius/":             "",
		"skills/blast-radius/SKILL.md":     "blast\n",
		"skills/wip-experiment/":           "",
		"skills/personal-only/":            "",
		"skill-sets/core.txt":              "# core set\n\ncore\n",
		"harnesses/claude/settings.json":   `{"theme":"dark"}`,
		"harnesses/claude/local.json":      `{"model":"opus"}`,
		"harnesses/poo/settings.yaml":      "theme: night\n",
		"assignments/work/roster.json":     `{"work":true}`,
		"assignments/personal/roster.json": `{"work":false}`,
	})
}

const baseManifest = `
version = 1

[tools]
rg = "14"
"github:sdougbrown/avenor" = "0.55.0"

[shared]
skills_dir = ".agents/skills"
skill_sets = ["core"]
files = { "rules/AGENTS.md" = ".agents/AGENTS.md" }
dirs = { "rules" = ".agents/rules" }

[skill_sets]
review = ["review", "blast-radius"]
core = { file = "skill-sets/core.txt" }
personal = ["personal-only"]

[skill_sets.work-all]
include = ["*"]
exclude = ["@personal", "wip-*"]

[harnesses.poo]
tools = { "github:sdougbrown/poo" = "0.26.1" }
files = { "harnesses/poo/settings.yaml" = ".config/poo/settings.yaml" }

[harnesses.claude]
tools = { "npm:@anthropic-ai/claude-code" = "latest", rg = "15" }
skills_dir = ".claude/skills"
skill_sets = ["core"]
files = { "rules/AGENTS.md" = ".claude/CLAUDE.md" }

[[harnesses.claude.compose]]
dest = ".claude/settings.json"
preserve_existing = true
sources = ["harnesses/claude/settings.json"]
local_overlay = "harnesses/claude/local.json"
union = ["permissions.additionalDirectories"]

[variants.work]
tools = { rg = "15" }
skill_sets_add = ["review"]
files = { "assignments/work/roster.json" = ".config/avenor/roster.json" }

[variants.personal]
skill_sets_add = ["personal"]
files = { "assignments/personal/roster.json" = ".config/avenor/roster.json" }
`

func TestResolveLayersInOrder(t *testing.T) {
	root := baseTree(t)
	m := writeManifest(t, root, baseManifest)

	res, err := m.Resolve(Select{Harnesses: []string{"poo", "claude"}, Variant: "work"})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}

	want := map[string]string{
		".agents/AGENTS.md":           "rules/AGENTS.md",
		".agents/rules":               "rules",
		".agents/skills/core":         "skills/core",
		".agents/skills/review":       "skills/review",
		".agents/skills/blast-radius": "skills/blast-radius",
		".claude/CLAUDE.md":           "rules/AGENTS.md",
		".claude/skills/core":         "skills/core",
		".claude/skills/review":       "skills/review",
		".claude/skills/blast-radius": "skills/blast-radius",
		".config/poo/settings.yaml":   "harnesses/poo/settings.yaml",
		".config/avenor/roster.json":  "assignments/work/roster.json",
	}
	got := map[string]string{}
	for _, link := range res.Links {
		rel, err := filepath.Rel(m.Root(), link.Source)
		if err != nil {
			t.Fatalf("rel %s: %v", link.Source, err)
		}
		got[link.Dest] = filepath.ToSlash(rel)
	}
	for dest, src := range want {
		if got[dest] != src {
			t.Errorf("dest %q -> %q, want %q", dest, got[dest], src)
		}
	}
	if len(res.Links) != len(want) {
		t.Errorf("got %d links, want %d: %v", len(res.Links), len(want), sortedKeys(got))
	}

	if len(res.Composed) != 1 || res.Composed[0].Dest != ".claude/settings.json" {
		t.Fatalf("composed = %+v", res.Composed)
	}
	if !res.Composed[0].PreserveExisting {
		t.Error("preserve_existing was dropped")
	}

	if len(res.SkillsDirs) != 2 || res.SkillsDirs[0] != ".agents/skills" || res.SkillsDirs[1] != ".claude/skills" {
		t.Errorf("skills dirs = %v", res.SkillsDirs)
	}

	if res.Tools["rg"] != "15" {
		t.Errorf("tools[rg] = %q, want variant override 15", res.Tools["rg"])
	}
	if res.Tools["github:sdougbrown/poo"] != "0.26.1" {
		t.Errorf("tools[poo] = %q", res.Tools["github:sdougbrown/poo"])
	}
}

func TestResolveLinksAreSortedByDest(t *testing.T) {
	root := baseTree(t)
	m := writeManifest(t, root, baseManifest)
	res, err := m.Resolve(Select{Harnesses: []string{"claude", "poo"}})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	for i := 1; i < len(res.Links); i++ {
		if res.Links[i-1].Dest >= res.Links[i].Dest {
			t.Fatalf("links not sorted: %q then %q", res.Links[i-1].Dest, res.Links[i].Dest)
		}
	}
}

func TestResolveSkillSetShapes(t *testing.T) {
	root := baseTree(t)
	m := writeManifest(t, root, baseManifest)

	// Inline list.
	names, err := m.expandSkillSet("review", nil)
	if err != nil {
		t.Fatalf("review: %v", err)
	}
	if strings.Join(names, ",") != "review,blast-radius" {
		t.Errorf("review = %v", names)
	}

	// External file with comments and blank lines.
	names, err = m.expandSkillSet("core", nil)
	if err != nil {
		t.Fatalf("core: %v", err)
	}
	if strings.Join(names, ",") != "core" {
		t.Errorf("core = %v", names)
	}

	// Glob include with a set reference and a pattern exclusion.
	names, err = m.expandSkillSet("work-all", nil)
	if err != nil {
		t.Fatalf("work-all: %v", err)
	}
	if strings.Join(names, ",") != "blast-radius,core,review" {
		t.Errorf("work-all = %v, want blast-radius,core,review", names)
	}
}

func TestResolveSkillSetCycleFailsClosed(t *testing.T) {
	root := baseTree(t)
	m := writeManifest(t, root, `
version = 1

[shared]
skills_dir = ".agents/skills"
skill_sets = ["a"]

[skill_sets]
a = { include = ["@b"] }

[skill_sets.b]
include = ["@a"]
`)
	if _, err := m.Resolve(Select{}); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("Resolve error = %v, want a cycle error", err)
	}
}

func TestResolveSkillSetsOverrideNarrowsEveryLayer(t *testing.T) {
	root := baseTree(t)
	m := writeManifest(t, root, baseManifest)

	res, err := m.Resolve(Select{
		Harnesses:         []string{"claude"},
		Variant:           "personal",
		SkillSetsOverride: []string{"review"},
	})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	for _, link := range res.Links {
		if link.Kind != KindSkill {
			continue
		}
		base := filepath.Base(link.Dest)
		if base != "review" && base != "blast-radius" {
			t.Errorf("override leaked skill %q", base)
		}
	}
	// The variant's skill_sets_add must not survive an override either.
	for _, link := range res.Links {
		if strings.Contains(link.Dest, "personal-only") {
			t.Errorf("variant skill_sets_add survived the override: %s", link.Dest)
		}
	}
}

func TestResolveUnknownSelectionFailsClosed(t *testing.T) {
	root := baseTree(t)
	m := writeManifest(t, root, baseManifest)

	cases := []struct {
		name string
		sel  Select
		want string
	}{
		{"harness", Select{Harnesses: []string{"nope"}}, "unknown harness"},
		{"variant", Select{Variant: "nope"}, "unknown variant"},
		{"skill set", Select{SkillSetsOverride: []string{"nope"}}, "unknown skill set"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := m.Resolve(tc.sel)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Resolve error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestResolveDuplicateHarnessFailsClosed(t *testing.T) {
	root := baseTree(t)
	m := writeManifest(t, root, baseManifest)
	if _, err := m.Resolve(Select{Harnesses: []string{"poo", "poo"}}); err == nil {
		t.Fatal("Resolve accepted a repeated harness")
	}
}

func TestResolveMissingSkillDirectoryFailsClosed(t *testing.T) {
	root := baseTree(t)
	m := writeManifest(t, root, `
version = 1

[shared]
skills_dir = ".agents/skills"
skill_sets = ["core"]

[skill_sets]
core = ["core", "ghost"]
`)
	_, err := m.Resolve(Select{})
	if err == nil || !strings.Contains(err.Error(), "ghost") {
		t.Fatalf("Resolve error = %v, want a missing skill error naming ghost", err)
	}
}

func TestResolveVariantOverridesFileDestination(t *testing.T) {
	root := baseTree(t)
	m := writeManifest(t, root, baseManifest)

	personal, err := m.Resolve(Select{Harnesses: []string{"poo"}, Variant: "personal"})
	if err != nil {
		t.Fatalf("Resolve personal: %v", err)
	}
	work, err := m.Resolve(Select{Harnesses: []string{"poo"}, Variant: "work"})
	if err != nil {
		t.Fatalf("Resolve work: %v", err)
	}
	find := func(res *Resolved, dest string) string {
		for _, link := range res.Links {
			if link.Dest == dest {
				rel, _ := filepath.Rel(m.Root(), link.Source)
				return filepath.ToSlash(rel)
			}
		}
		return ""
	}
	if got := find(personal, ".config/avenor/roster.json"); got != "assignments/personal/roster.json" {
		t.Errorf("personal roster = %q", got)
	}
	if got := find(work, ".config/avenor/roster.json"); got != "assignments/work/roster.json" {
		t.Errorf("work roster = %q", got)
	}
}

func TestResolveDuplicateComposeDestInOneLayerFailsClosed(t *testing.T) {
	root := baseTree(t)
	_, err := Parse([]byte(`
version = 1

[[shared.compose]]
dest = ".claude/settings.json"
sources = ["harnesses/claude/settings.json"]
union = ["permissions.additionalDirectories"]

[[shared.compose]]
dest = ".claude/settings.json"
sources = ["harnesses/claude/local.json"]
`), root)
	if err == nil || !strings.Contains(err.Error(), "duplicate destination") {
		t.Fatalf("Parse error = %v, want a duplicate destination failure", err)
	}
}

func TestResolveComposeMergesAcrossLayers(t *testing.T) {
	root := newTree(t, map[string]string{
		"harnesses/base.json":   `{"a":1,"list":["x"]}`,
		"harnesses/second.json": `{"b":2,"list":["y"]}`,
	})
	m := writeManifest(t, root, `
version = 1

[[shared.compose]]
dest = ".settings.json"
sources = ["harnesses/base.json"]
union = ["list"]

[harnesses.claude]

[[harnesses.claude.compose]]
dest = ".settings.json"
preserve_existing = true
sources = ["harnesses/second.json"]
union = ["list"]
`)
	res, err := m.Resolve(Select{Harnesses: []string{"claude"}})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(res.Composed) != 1 {
		t.Fatalf("composed = %+v", res.Composed)
	}
	c := res.Composed[0]
	if len(c.Sources) != 2 {
		t.Fatalf("sources = %v, want both layers", c.Sources)
	}
	if !c.PreserveExisting {
		t.Error("preserve_existing from the later layer was dropped")
	}
	if len(c.Union) != 1 || c.Union[0] != "list" {
		t.Errorf("union = %v", c.Union)
	}
	if !strings.Contains(c.Label, "shared") || !strings.Contains(c.Label, "harnesses.claude") {
		t.Errorf("label = %q", c.Label)
	}
}

func TestResolveMissingLocalOverlayIsSkipped(t *testing.T) {
	root := baseTree(t)
	m := writeManifest(t, root, `
version = 1

[harnesses.claude]

[[harnesses.claude.compose]]
dest = ".settings.json"
sources = ["harnesses/claude/settings.json"]
local_overlay = "harnesses/claude/absent.json"
`)
	res, err := m.Resolve(Select{Harnesses: []string{"claude"}})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(res.Composed) != 1 || res.Composed[0].LocalOverlay != "" {
		t.Fatalf("composed = %+v, want a clean skip of the absent overlay", res.Composed)
	}
}

func TestResolveSourceSymlinkEscapeFailsClosed(t *testing.T) {
	root := baseTree(t)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "evil.md"), []byte("evil"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "evil.md"), filepath.Join(root, "rules", "evil.md")); err != nil {
		t.Fatal(err)
	}
	m := writeManifest(t, root, `
version = 1

[shared]
files = { "rules/evil.md" = ".agents/evil.md" }
`)
	_, err := m.Resolve(Select{})
	if err == nil || !strings.Contains(err.Error(), "outside the botfiles root") {
		t.Fatalf("Resolve error = %v, want a symlink escape failure", err)
	}
}

func TestResolveRejectsFileDirKindMismatch(t *testing.T) {
	root := baseTree(t)
	m := writeManifest(t, root, `
version = 1

[shared]
files = { "rules" = ".agents/rules" }
`)
	if _, err := m.Resolve(Select{}); err == nil || !strings.Contains(err.Error(), "is a directory") {
		t.Fatalf("Resolve error = %v, want a directory-in-files failure", err)
	}

	m2 := writeManifest(t, root, `
version = 1

[shared]
dirs = { "rules/AGENTS.md" = ".agents/AGENTS.md" }
`)
	if _, err := m2.Resolve(Select{}); err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("Resolve error = %v, want a file-in-dirs failure", err)
	}
}

func TestResolveNestedDestinationsFailClosed(t *testing.T) {
	root := baseTree(t)
	m := writeManifest(t, root, `
version = 1

[shared]
files = { "rules/AGENTS.md" = ".agents/AGENTS.md" }
dirs = { "rules" = ".agents" }
`)
	_, err := m.Resolve(Select{})
	if err == nil || !strings.Contains(err.Error(), "nested under") {
		t.Fatalf("Resolve error = %v, want a nesting failure", err)
	}
}

func TestResolveCrossLayerNestingFailsClosed(t *testing.T) {
	root := baseTree(t)
	m := writeManifest(t, root, `
version = 1

[shared]
dirs = { "rules" = ".agents/rules" }

[harnesses.claude]
files = { "rules/AGENTS.md" = ".agents/rules/AGENTS.md" }
`)
	_, err := m.Resolve(Select{Harnesses: []string{"claude"}})
	if err == nil || !strings.Contains(err.Error(), "nested under") {
		t.Fatalf("Resolve error = %v, want a nesting failure", err)
	}
}

func TestResolveDuplicateDestInHarnessLayerFailsClosed(t *testing.T) {
	root := baseTree(t)
	_, err := Parse([]byte(`
version = 1

[harnesses.claude]
files = { "rules/AGENTS.md" = ".claude/AGENTS.md" }

[[harnesses.claude.compose]]
dest = ".claude/AGENTS.md"
sources = ["harnesses/claude/settings.json"]
`), root)
	if err == nil || !strings.Contains(err.Error(), "duplicate destination") {
		t.Fatalf("Parse error = %v, want a duplicate destination failure", err)
	}
}

func TestResolveLaterLayerOverridesSharedDestination(t *testing.T) {
	root := baseTree(t)
	m := writeManifest(t, root, `
version = 1

[shared]
files = { "rules/AGENTS.md" = ".agents/AGENTS.md" }

[harnesses.claude]
files = { "rules/rules.md" = ".agents/AGENTS.md" }
`)
	res, err := m.Resolve(Select{Harnesses: []string{"claude"}})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(res.Links) != 1 {
		t.Fatalf("links = %+v", res.Links)
	}
	if got := filepath.Base(res.Links[0].Source); got != "rules.md" {
		t.Errorf("source = %q, want the harness override", got)
	}
}

func TestResolveNoHarnessStillInstallsShared(t *testing.T) {
	root := baseTree(t)
	m := writeManifest(t, root, baseManifest)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(res.Links) == 0 || len(res.SkillsDirs) != 1 {
		t.Fatalf("links = %v, skills dirs = %v", res.Links, res.SkillsDirs)
	}
	for _, link := range res.Links {
		if strings.HasPrefix(link.Dest, ".claude/") {
			t.Errorf("unselected harness leaked %s", link.Dest)
		}
	}
}

func TestGlobSkillSetSkipsHiddenDirs(t *testing.T) {
	root := baseTree(t)
	if err := os.MkdirAll(filepath.Join(root, "skills", ".trash", "old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "skills", ".trash", "old", "SKILL.md"), []byte("# trash\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := writeManifest(t, root, `
version = 1

[shared]
skills_dir = ".agents/skills"
skill_sets = ["all"]

[skill_sets]
all = { include = ["*"] }
`)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	for _, link := range res.Links {
		if strings.Contains(link.Dest, ".trash") {
			t.Fatalf("hidden dir leaked into glob skill set: %s", link.Dest)
		}
	}
}
