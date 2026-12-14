package botfiles

import (
	"bytes"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

func TestMiseTOMLMergesLayersAndSorts(t *testing.T) {
	root := baseTree(t)
	m := writeManifest(t, root, baseManifest)
	res, err := m.Resolve(Select{Harnesses: []string{"claude", "poo"}, Variant: "work"})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	out := res.MiseTOML()
	if out == nil {
		t.Fatal("MiseTOML returned nil")
	}
	got := string(out)
	want := `[tools]
"github:sdougbrown/avenor" = "0.55.0"
"github:sdougbrown/poo" = "0.26.1"
"npm:@anthropic-ai/claude-code" = "latest"
rg = "15"
`
	if got != want {
		t.Errorf("MiseTOML =\n%s\nwant\n%s", got, want)
	}

	var decoded struct {
		Tools map[string]string `toml:"tools"`
	}
	if err := toml.Unmarshal(out, &decoded); err != nil {
		t.Fatalf("emitted TOML does not parse: %v", err)
	}
	if decoded.Tools["rg"] != "15" {
		t.Errorf("variant tool override lost: %v", decoded.Tools)
	}
	if len(decoded.Tools) != 4 {
		t.Errorf("tools = %v", decoded.Tools)
	}
}

func TestMiseTOMLNilWhenNoTools(t *testing.T) {
	root := newTree(t, map[string]string{"skills/core/": ""})
	m := writeManifest(t, root, `
version = 1

[shared]
skills_dir = ".agents/skills"
skill_sets = ["core"]

[skill_sets.core]
include = ["*"]
`)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if out := res.MiseTOML(); out != nil && len(bytes.TrimSpace(out)) != 0 {
		t.Errorf("MiseTOML = %q, want nil", out)
	}
	var nilRes *Resolved
	if out := nilRes.MiseTOML(); out != nil {
		t.Errorf("nil Resolved MiseTOML = %q", out)
	}
}

func TestMiseTOMLIsDeterministic(t *testing.T) {
	root := baseTree(t)
	m := writeManifest(t, root, baseManifest)
	var first []byte
	for i := 0; i < 20; i++ {
		res, err := m.Resolve(Select{Harnesses: []string{"poo", "claude"}})
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		out := res.MiseTOML()
		if i == 0 {
			first = out
			continue
		}
		if !bytes.Equal(first, out) {
			t.Fatalf("MiseTOML changed between runs:\n%s\n%s", first, out)
		}
	}
}

func TestMiseTOMLHarnessOverrideWins(t *testing.T) {
	root := baseTree(t)
	m := writeManifest(t, root, `
version = 1

[tools]
rg = "14"

[harnesses.claude]
tools = { rg = "latest" }
`)
	res, err := m.Resolve(Select{Harnesses: []string{"claude"}})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !strings.Contains(string(res.MiseTOML()), `rg = "latest"`) {
		t.Errorf("harness override lost:\n%s", res.MiseTOML())
	}
}

func TestManifestMiseTOMLReturnsOnlyTopLevelTools(t *testing.T) {
	root := baseTree(t)
	m := writeManifest(t, root, baseManifest)
	want := `[tools]
"github:sdougbrown/avenor" = "0.55.0"
rg = "14"
`
	if got := string(m.MiseTOML()); got != want {
		t.Errorf("Manifest.MiseTOML =\n%s\nwant\n%s", got, want)
	}
}

func TestManifestMiseTOMLNilWithoutTools(t *testing.T) {
	root := baseTree(t)
	m := writeManifest(t, root, "version = 1\n")
	if out := m.MiseTOML(); out != nil {
		t.Errorf("Manifest.MiseTOML = %q, want nil", out)
	}
	var nilManifest *Manifest
	if out := nilManifest.MiseTOML(); out != nil {
		t.Errorf("nil Manifest.MiseTOML = %q", out)
	}
}
