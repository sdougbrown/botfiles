package botfiles

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// variantsTree is a fixture with two extra variants that layer on each other.
func variantsTree(t *testing.T) string {
	t.Helper()
	return newTree(t, map[string]string{
		"rules/AGENTS.md":              "# shared\n",
		"skills/core/SKILL.md":         "core\n",
		"skills/review/SKILL.md":       "review\n",
		"skills/blast-radius/SKILL.md": "blast\n",
		"skills/deploy/SKILL.md":       "deploy\n",
		"variants/base.json":           `{"base":true}`,
		"variants/team.json":           `{"team":true}`,
		"variants/work-roster.json":    `{"roster":"work"}`,
		"variants/team-roster.json":    `{"roster":"team"}`,
	})
}

const variantsManifest = `
version = 1

[tools]
rg = "14"
bat = "0.24"

[shared]
skills_dir = ".agents/skills"
skill_sets = ["core"]
files = { "rules/AGENTS.md" = ".agents/AGENTS.md" }

[skill_sets]
core = ["core"]
review = ["review", "blast-radius"]
deploy = ["deploy"]

[harnesses.claude]
tools = { rg = "15" }
files = { "rules/AGENTS.md" = ".claude/CLAUDE.md" }

[variants.work]
tools = { bat = "0.25" }
skill_sets_add = ["review"]
files = { "variants/work-roster.json" = ".config/roster.json" }

[variants.team]
skill_sets_add = ["deploy"]
files = { "variants/team-roster.json" = ".config/roster.json" }

[[variants.work.compose]]
dest = ".config/agents.json"
sources = ["variants/base.json"]

[[variants.team.compose]]
dest = ".config/agents.json"
sources = ["variants/team.json"]
`

func linkSources(t *testing.T, m *Manifest, res *Resolved) map[string]string {
	t.Helper()
	got := map[string]string{}
	for _, link := range res.Links {
		rel, err := filepath.Rel(m.Root(), link.Source)
		if err != nil {
			t.Fatalf("rel %s: %v", link.Source, err)
		}
		got[link.Dest] = filepath.ToSlash(rel)
	}
	return got
}

func TestVariantsApplyInCallerOrder(t *testing.T) {
	root := variantsTree(t)
	m := writeManifest(t, root, variantsManifest)

	workThenTeam, err := m.Resolve(Select{Variants: []string{"work", "team"}})
	if err != nil {
		t.Fatalf("Resolve work,team: %v", err)
	}
	teamThenWork, err := m.Resolve(Select{Variants: []string{"team", "work"}})
	if err != nil {
		t.Fatalf("Resolve team,work: %v", err)
	}

	if got := linkSources(t, m, workThenTeam)[".config/roster.json"]; got != "variants/team-roster.json" {
		t.Errorf("work,team roster = %q, want the later team override", got)
	}
	if got := linkSources(t, m, teamThenWork)[".config/roster.json"]; got != "variants/work-roster.json" {
		t.Errorf("team,work roster = %q, want the later work override", got)
	}
}

func TestVariantsMergeToolsLaterWins(t *testing.T) {
	root := variantsTree(t)
	m := writeManifest(t, root, variantsManifest)

	res, err := m.Resolve(Select{Harnesses: []string{"claude"}, Variants: []string{"work", "team"}})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if res.Tools["rg"] != "15" {
		t.Errorf("tools[rg] = %q, want the harness override 15", res.Tools["rg"])
	}
	if res.Tools["bat"] != "0.25" {
		t.Errorf("tools[bat] = %q, want the work variant override", res.Tools["bat"])
	}
}

func TestVariantsAppendSkillSetsAddInOrder(t *testing.T) {
	root := variantsTree(t)
	m := writeManifest(t, root, variantsManifest)

	res, err := m.Resolve(Select{Variants: []string{"work", "team"}})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	got := map[string]bool{}
	for _, link := range res.Links {
		if link.Kind == KindSkill {
			got[filepath.Base(link.Dest)] = true
		}
	}
	for _, want := range []string{"core", "review", "blast-radius", "deploy"} {
		if !got[want] {
			t.Errorf("skill %q missing from %v", want, sortedKeys(got))
		}
	}
}

func TestVariantsComposeLayersAccumulate(t *testing.T) {
	root := variantsTree(t)
	m := writeManifest(t, root, variantsManifest)

	res, err := m.Resolve(Select{Variants: []string{"work", "team"}})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(res.Composed) != 1 {
		t.Fatalf("composed = %+v", res.Composed)
	}
	c := res.Composed[0]
	if len(c.Sources) != 2 {
		t.Fatalf("sources = %v, want both variants' sources", c.Sources)
	}
	if !strings.HasSuffix(c.Sources[0], "base.json") || !strings.HasSuffix(c.Sources[1], "team.json") {
		t.Errorf("sources order = %v, want base then team", c.Sources)
	}
	if !strings.Contains(c.Label, "variants.work") || !strings.Contains(c.Label, "variants.team") {
		t.Errorf("label = %q", c.Label)
	}
}

func TestVariantsRejectDuplicates(t *testing.T) {
	root := variantsTree(t)
	m := writeManifest(t, root, variantsManifest)
	_, err := m.Resolve(Select{Variants: []string{"work", "work"}})
	if err == nil || !strings.Contains(err.Error(), "more than once") {
		t.Fatalf("Resolve error = %v, want a duplicate variant failure", err)
	}
}

func TestVariantsRejectUnknown(t *testing.T) {
	root := variantsTree(t)
	m := writeManifest(t, root, variantsManifest)
	_, err := m.Resolve(Select{Variants: []string{"work", "ghost"}})
	if err == nil || !strings.Contains(err.Error(), "unknown variant") {
		t.Fatalf("Resolve error = %v, want an unknown variant failure", err)
	}
}

func TestVariantsRejectEmptyName(t *testing.T) {
	root := variantsTree(t)
	m := writeManifest(t, root, variantsManifest)
	_, err := m.Resolve(Select{Variants: []string{"work", " "}})
	if err == nil || !strings.Contains(err.Error(), "empty name") {
		t.Fatalf("Resolve error = %v, want an empty variant name failure", err)
	}
}

func TestVariantsRejectVariantAndVariantsTogether(t *testing.T) {
	root := variantsTree(t)
	m := writeManifest(t, root, variantsManifest)
	_, err := m.Resolve(Select{Variant: "work", Variants: []string{"team"}})
	if err == nil || !strings.Contains(err.Error(), "both set") {
		t.Fatalf("Resolve error = %v, want the ambiguous selection to fail closed", err)
	}
}

func TestVariantBackwardCompatibleWithVariants(t *testing.T) {
	root := variantsTree(t)
	m := writeManifest(t, root, variantsManifest)

	legacy, err := m.Resolve(Select{Variant: "work"})
	if err != nil {
		t.Fatalf("Resolve legacy: %v", err)
	}
	list, err := m.Resolve(Select{Variants: []string{"work"}})
	if err != nil {
		t.Fatalf("Resolve list: %v", err)
	}
	legacyLinks := linkSources(t, m, legacy)
	listLinks := linkSources(t, m, list)
	if len(legacyLinks) != len(listLinks) {
		t.Fatalf("legacy %d links, list %d links", len(legacyLinks), len(listLinks))
	}
	for dest, src := range legacyLinks {
		if listLinks[dest] != src {
			t.Errorf("dest %q: legacy %q, list %q", dest, src, listLinks[dest])
		}
	}
	if strings.Join(legacy.Select.Variants, ",") != "work" {
		t.Errorf("resolved Select.Variants = %v", legacy.Select.Variants)
	}
}

func TestVariantsSkillSetsOverrideWinsOverAllAdditions(t *testing.T) {
	root := variantsTree(t)
	m := writeManifest(t, root, variantsManifest)

	res, err := m.Resolve(Select{
		Variants:          []string{"work", "team"},
		SkillSetsOverride: []string{"review"},
	})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	got := map[string]bool{}
	for _, link := range res.Links {
		if link.Kind == KindSkill {
			got[filepath.Base(link.Dest)] = true
		}
	}
	for _, leaked := range []string{"deploy", "core"} {
		if got[leaked] {
			t.Errorf("override leaked skill %q", leaked)
		}
	}
	if !got["review"] || !got["blast-radius"] {
		t.Errorf("skills = %v, want only the override set", sortedKeys(got))
	}
}

func TestVariantsEmptySelectionInstallsSharedOnly(t *testing.T) {
	root := variantsTree(t)
	m := writeManifest(t, root, variantsManifest)
	res, err := m.Resolve(Select{Variants: nil})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	for _, link := range res.Links {
		if strings.Contains(link.Dest, "roster") {
			t.Errorf("variant entry leaked without a variant: %s", link.Dest)
		}
	}
}

func TestVariantsComposeFormatConflictFailsClosed(t *testing.T) {
	root := newTree(t, map[string]string{
		"a.json": `{"a":1}`,
		"b.toml": "b = 1\n",
	})
	m := writeManifest(t, root, `
version = 1

[[shared.compose]]
dest = ".config/x.json"
format = "json"
sources = ["a.json"]

[harnesses.claude]

[[harnesses.claude.compose]]
dest = ".config/x.json"
format = "toml"
sources = ["b.toml"]
`)
	_, err := m.Resolve(Select{Harnesses: []string{"claude"}})
	if err == nil || !strings.Contains(err.Error(), "disagree on format") {
		t.Fatalf("Resolve error = %v, want a format conflict", err)
	}
}

func TestVariantsStateRecordsNormalizedList(t *testing.T) {
	root := variantsTree(t)
	m := writeManifest(t, root, variantsManifest)
	res, err := m.Resolve(Select{Variants: []string{"work", "team"}})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if strings.Join(res.Select.Variants, ",") != "work,team" {
		t.Errorf("resolved variants = %v", res.Select.Variants)
	}
	if res.Select.Variant != "" {
		t.Errorf("resolved legacy Variant = %q, want empty", res.Select.Variant)
	}
}

func TestParseRejectsDuplicateDestInsideOneVariant(t *testing.T) {
	root := newTree(t, map[string]string{"rules/a": "a", "rules/b.json": "{}"})
	_, err := Parse([]byte(`
version = 1

[variants.work]
files = { "rules/a" = ".config/a" }

[[variants.work.compose]]
dest = ".config/a"
sources = ["rules/b.json"]
`), root)
	if err == nil || !strings.Contains(err.Error(), "duplicate destination") {
		t.Fatalf("Parse error = %v, want a duplicate destination failure", err)
	}
}

func TestParseRejectsUnknownComposeFormat(t *testing.T) {
	if _, err := Parse([]byte(`
version = 1

[[shared.compose]]
dest = ".config/a.json"
format = "yaml"
sources = ["a.json"]
`), ""); err == nil || !strings.Contains(err.Error(), "format") {
		t.Fatalf("Parse error = %v, want an unknown format failure", err)
	}
}

func TestResolveAutoFormatNeedsKnownExtension(t *testing.T) {
	root := newTree(t, map[string]string{"a.json": `{"a":1}`})
	m := writeManifest(t, root, `
version = 1

[[shared.compose]]
dest = ".config/settings.conf"
sources = ["a.json"]
`)
	_, err := m.Resolve(Select{})
	if err == nil || !strings.Contains(err.Error(), "cannot infer a format") {
		t.Fatalf("Resolve error = %v, want an inference failure", err)
	}
}

func TestResolveAutoFormatInfersFromExtension(t *testing.T) {
	root := newTree(t, map[string]string{
		"a.toml": "title = \"t\"\n",
	})
	m := writeManifest(t, root, `
version = 1

[[shared.compose]]
dest = ".config/a.toml"
sources = ["a.toml"]
`)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if res.Composed[0].Format != "" {
		t.Errorf("resolved format = %q, want auto inferred at render time", res.Composed[0].Format)
	}
	home := t.TempDir()
	if _, err := res.Apply(home, ModeLink, ApplyOptions{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(home, ".config", "a.toml"))
	if err != nil {
		t.Fatalf("read composed TOML: %v", err)
	}
	if !strings.Contains(string(data), `title = 't'`) {
		t.Errorf("composed TOML = %q", data)
	}
}

func TestVariantsOverlaysAppendInLayerOrder(t *testing.T) {
	root := newTree(t, map[string]string{
		"shared.json":    `{"base":1}`,
		"overlay-a.json": `{"fromA":true}`,
		"overlay-b.json": `{"fromB":true}`,
	})
	m := writeManifest(t, root, `
version = 1

[[shared.compose]]
dest = ".config/agents.json"
sources = ["shared.json"]

[harnesses.claude]

[[harnesses.claude.compose]]
dest = ".config/agents.json"
sources = ["shared.json"]
local_overlay = "overlay-a.json"

[variants.work]

[[variants.work.compose]]
dest = ".config/agents.json"
sources = ["shared.json"]
local_overlay = "overlay-b.json"
`)
	res, err := m.Resolve(Select{Harnesses: []string{"claude"}, Variants: []string{"work"}})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	c := res.Composed[0]
	if len(c.LocalOverlays) != 2 {
		t.Fatalf("LocalOverlays = %v, want both layers' overlays", c.LocalOverlays)
	}
	if !strings.HasSuffix(c.LocalOverlays[0], "overlay-a.json") || !strings.HasSuffix(c.LocalOverlays[1], "overlay-b.json") {
		t.Errorf("overlay order = %v", c.LocalOverlays)
	}
	home := t.TempDir()
	if _, err := res.Apply(home, ModeLink, ApplyOptions{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	data := string(mustRead(t, filepath.Join(home, ".config", "agents.json")))
	for _, want := range []string{"base", "fromA", "fromB"} {
		if !strings.Contains(data, want) {
			t.Errorf("composed output missing %q:\n%s", want, data)
		}
	}
}

func TestResolvedSelectionCanBeResolvedAgain(t *testing.T) {
	root := variantsTree(t)
	m := writeManifest(t, root, variantsManifest)
	res, err := m.Resolve(Select{Harnesses: []string{"claude"}, Variant: "work"})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	again, err := m.Resolve(res.Select)
	if err != nil {
		t.Fatalf("Resolve(res.Select): %v", err)
	}
	a := linkSources(t, m, res)
	b := linkSources(t, m, again)
	if len(a) != len(b) {
		t.Fatalf("%d links then %d links", len(a), len(b))
	}
	for dest, src := range a {
		if b[dest] != src {
			t.Errorf("dest %q: %q then %q", dest, src, b[dest])
		}
	}
}
