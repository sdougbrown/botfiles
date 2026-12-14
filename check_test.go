package botfiles

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckCleanManifestHasNoFindings(t *testing.T) {
	root := baseTree(t)
	m := writeManifest(t, root, baseManifest)
	findings := Check(m, CheckOptions{Harnesses: []string{"poo", "claude"}, Variant: "work"})
	if len(findings) != 0 {
		t.Fatalf("findings = %v", findings)
	}
}

func TestCheckReportsMissingSkillDirectory(t *testing.T) {
	root := baseTree(t)
	m := writeManifest(t, root, `
version = 1

[shared]
skills_dir = ".agents/skills"
skill_sets = ["broken"]

[skill_sets]
broken = ["core", "ghost"]
`)
	findings := Check(m, CheckOptions{})
	if len(findings) == 0 {
		t.Fatal("Check reported nothing for a missing skill")
	}
	var found bool
	for _, f := range findings {
		if f.Level == "error" && strings.Contains(f.Message, "ghost") {
			found = true
		}
	}
	if !found {
		t.Fatalf("findings = %v", findings)
	}
}

func TestCheckReportsSkillSetCycle(t *testing.T) {
	root := baseTree(t)
	m := writeManifest(t, root, `
version = 1

[skill_sets]
a = { include = ["@b"] }

[skill_sets.b]
include = ["@a"]
`)
	findings := Check(m, CheckOptions{})
	var sawCycle bool
	for _, f := range findings {
		if strings.Contains(f.Message, "cycle") {
			sawCycle = true
		}
	}
	if !sawCycle {
		t.Fatalf("findings = %v, want a cycle error", findings)
	}
}

func TestCheckReportsUnknownSavedState(t *testing.T) {
	root := baseTree(t)
	m := writeManifest(t, root, baseManifest)
	st := &State{
		Version:   StateVersion,
		Source:    m.Dir(),
		Harnesses: []string{"ghost-harness"},
		Variants:  []string{"ghost-variant"},
		SkillSets: []string{"ghost-set"},
	}
	findings := Check(m, CheckOptions{State: st, Harnesses: []string{"poo"}})
	joined := ""
	for _, f := range findings {
		joined += f.String() + "\n"
	}
	for _, want := range []string{"ghost-harness", "ghost-variant", "ghost-set"} {
		if !strings.Contains(joined, want) {
			t.Errorf("findings missing %q:\n%s", want, joined)
		}
	}
}

func TestCheckTargetReportsUninstalledAndDeadLinks(t *testing.T) {
	root := baseTree(t)
	m := writeManifest(t, root, baseManifest)
	home := t.TempDir()

	findings := Check(m, CheckOptions{Harnesses: []string{"poo"}, TargetHome: home})
	if len(findings) == 0 {
		t.Fatal("Check reported nothing for an empty target home")
	}

	res, err := m.Resolve(Select{Harnesses: []string{"poo"}})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if _, err := res.Apply(home, ModeLink, ApplyOptions{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if findings := Check(m, CheckOptions{Harnesses: []string{"poo"}, TargetHome: home}); len(findings) != 0 {
		t.Fatalf("findings after install = %v", findings)
	}

	// Break one link by removing its source.
	if err := os.Remove(filepath.Join(root, "rules", "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	findings = Check(m, CheckOptions{Harnesses: []string{"poo"}, TargetHome: home})
	var sawDead bool
	for _, f := range findings {
		if f.Level == "error" && strings.Contains(f.Message, "AGENTS.md") {
			sawDead = true
		}
	}
	if !sawDead {
		t.Fatalf("findings = %v, want a dead-source finding", findings)
	}
}

func TestCheckReportsComposedSymlink(t *testing.T) {
	root := baseTree(t)
	m := writeManifest(t, root, baseManifest)
	res, err := m.Resolve(Select{Harnesses: []string{"claude"}})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	home := t.TempDir()
	dest := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "harnesses", "claude", "settings.json"), dest); err != nil {
		t.Fatal(err)
	}
	findings := Check(m, CheckOptions{Harnesses: []string{"claude"}, TargetHome: home})
	var sawSymlink bool
	for _, f := range findings {
		if f.Where == ".claude/settings.json" && strings.Contains(f.Message, "symlink") {
			sawSymlink = true
		}
	}
	if !sawSymlink {
		t.Fatalf("findings = %v, want a symlinked compose finding", findings)
	}
	if len(res.Composed) != 1 {
		t.Errorf("composed = %+v", res.Composed)
	}
}

func TestCheckReportsStaleSkillLinks(t *testing.T) {
	root := newTree(t, map[string]string{
		"skills/core/SKILL.md": "core\n",
		"skills/old/SKILL.md":  "old\n",
	})
	m := writeManifest(t, root, `
version = 1

[shared]
skills_dir = ".agents/skills"
skill_sets = ["core"]

[skill_sets]
core = ["core"]
`)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	home := t.TempDir()
	if _, err := res.Apply(home, ModeLink, ApplyOptions{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if err := os.Symlink(filepath.Join(root, "skills", "old"), filepath.Join(home, ".agents", "skills", "old")); err != nil {
		t.Fatal(err)
	}
	findings := Check(m, CheckOptions{TargetHome: home})
	var sawStale bool
	for _, f := range findings {
		if strings.Contains(f.Message, "stale skill links: old") {
			sawStale = true
		}
	}
	if !sawStale {
		t.Fatalf("findings = %v, want a stale skill finding", findings)
	}
}

func TestParseCommaList(t *testing.T) {
	got := ParseCommaList([]string{"a, b", "", "c", ",d,"})
	want := "a,b,c,d"
	if strings.Join(got, ",") != want {
		t.Errorf("ParseCommaList = %v, want %s", got, want)
	}
}

func TestCheckNilManifest(t *testing.T) {
	findings := Check(nil, CheckOptions{})
	if len(findings) != 1 || findings[0].Level != "error" {
		t.Fatalf("findings = %v", findings)
	}
}
