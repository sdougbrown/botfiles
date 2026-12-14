package botfiles

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newTree builds a temporary botfiles root from a path->content map. A
// directory entry is spelled with a trailing slash and an empty body. The map
// key is a slash-separated path relative to the root.
func newTree(t *testing.T, entries map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range entries {
		full := filepath.Join(root, filepath.FromSlash(strings.TrimSuffix(name, "/")))
		if strings.HasSuffix(name, "/") {
			if err := os.MkdirAll(full, 0o700); err != nil {
				t.Fatalf("mkdir %s: %v", name, err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatalf("mkdir parent of %s: %v", name, err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	return root
}

func writeManifest(t *testing.T, root, body string) *Manifest {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, ManifestName), []byte(body), 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	m, err := Load(root)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return m
}

func TestParseManifestShapes(t *testing.T) {
	root := newTree(t, map[string]string{
		"skills/review/":       "",
		"skills/blast-radius/": "",
		"skills/wip-one/":      "",
	})
	m := writeManifest(t, root, `
version = 1

[tools]
rg = "14"
"github:sdougbrown/avenor" = "0.55.0"

[shared]
skills_dir = ".agents/skills"
skill_sets = ["core", "review", "work-all"]
files = { "rules/AGENTS.md" = ".agents/AGENTS.md" }

[skill_sets]
review = ["review", "blast-radius"]
core = { file = "skill-sets/core.txt" }

[skill_sets.work-all]
include = ["*"]
exclude = ["wip-*"]

[harnesses.claude]
skills_dir = ".claude/skills"
skill_sets = ["core"]
files = { "rules/AGENTS.md" = ".claude/CLAUDE.md" }

[variants.work]
skill_sets_add = ["review"]
`)
	if m.Version != 1 {
		t.Fatalf("version = %d, want 1", m.Version)
	}
	if got := m.SkillSets["review"].Names; strings.Join(got, ",") != "review,blast-radius" {
		t.Fatalf("review = %v", got)
	}
	if got := m.SkillSets["core"].File; got != "skill-sets/core.txt" {
		t.Fatalf("core.file = %q", got)
	}
	if got := m.SkillSets["work-all"].Exclude; len(got) != 1 || got[0] != "wip-*" {
		t.Fatalf("work-all.exclude = %v", got)
	}
	if got := m.Harnesses["claude"].SkillsDir; got != ".claude/skills" {
		t.Fatalf("claude.skills_dir = %q", got)
	}
	if got := m.Variants["work"].SkillSetsAdd; len(got) != 1 || got[0] != "review" {
		t.Fatalf("work.skill_sets_add = %v", got)
	}
}

func TestParseRejectsUnknownFields(t *testing.T) {
	cases := map[string]string{
		"top level":       "version = 1\nbogus = true\n",
		"shared":          "version = 1\n[shared]\nbogus = 1\n",
		"harness":         "version = 1\n[harnesses.claude]\nbogus = 1\n",
		"variant":         "version = 1\n[variants.work]\nbogus = 1\n",
		"compose":         "version = 1\n[[shared.compose]]\ndest = \".x.json\"\nsources = [\"a.json\"]\nbogus = 1\n",
		"skill set table": "version = 1\n[skill_sets]\ncore = { file = \"x\", bogus = 1 }\n",
		"skill set block": "version = 1\n[skill_sets.core]\nfile = \"x\"\nbogus = 1\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(body), ""); err == nil {
				t.Fatalf("Parse(%s) accepted an unknown field", name)
			}
		})
	}
}

func TestParseRequiresVersionOne(t *testing.T) {
	for _, body := range []string{"\n", "version = 2\n", "version = 0\n"} {
		if _, err := Parse([]byte(body), ""); err == nil {
			t.Fatalf("Parse(%q) accepted a bad version", body)
		}
	}
}

func TestParseRejectsUnsafePaths(t *testing.T) {
	cases := map[string]string{
		"escape source": "version = 1\n[shared]\nfiles = { \"../secret\" = \".a\" }\n",
		"abs source":    "version = 1\n[shared]\nfiles = { \"/etc/passwd\" = \".a\" }\n",
		"unclean src":   "version = 1\n[shared]\nfiles = { \"rules//a\" = \".a\" }\n",
		"abs dest":      "version = 1\n[shared]\nfiles = { \"rules/a\" = \"/etc/a\" }\n",
		"escape dest":   "version = 1\n[shared]\nfiles = { \"rules/a\" = \"../a\" }\n",
		"dot dest":      "version = 1\n[shared]\nfiles = { \"rules/a\" = \".\" }\n",
		"empty dest":    "version = 1\n[shared]\nfiles = { \"rules/a\" = \"\" }\n",
		"home dest":     "version = 1\n[shared]\nfiles = { \"rules/a\" = \"~/a\" }\n",
		"unclean dest":  "version = 1\n[shared]\nfiles = { \"rules/a\" = \".a//b\" }\n",
		"skills escape": "version = 1\n[shared]\nskills_dir = \"../skills\"\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(body), ""); err == nil {
				t.Fatalf("Parse accepted unsafe path in %s", name)
			}
		})
	}
}

func TestParseRejectsDuplicateDestinationInOneLayer(t *testing.T) {
	body := `version = 1

[shared]
files = { "rules/a" = ".agents/a" }

[[shared.compose]]
dest = ".agents/a"
sources = ["rules/b.json"]
`
	_, err := Parse([]byte(body), "")
	if err == nil || !strings.Contains(err.Error(), "duplicate destination") {
		t.Fatalf("Parse error = %v, want duplicate destination", err)
	}
}

func TestParseRejectsSkillSetShapeMixups(t *testing.T) {
	cases := map[string]string{
		"file and include": "version = 1\n[skill_sets]\na = { file = \"x\", include = [\"*\"] }\n",
		"exclude only":     "version = 1\n[skill_sets]\na = { exclude = [\"x\"] }\n",
		"empty list":       "version = 1\n[skill_sets]\na = []\n",
		"empty table":      "version = 1\n[skill_sets]\na = {}\n",
		"slash in name":    "version = 1\n[skill_sets]\na = [\"core/sub\"]\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(body), ""); err == nil {
				t.Fatalf("Parse accepted %s", name)
			}
		})
	}
}

func TestLoadMissingManifest(t *testing.T) {
	if _, err := Load(t.TempDir()); err == nil {
		t.Fatal("Load accepted a directory without botfiles.toml")
	}
}
