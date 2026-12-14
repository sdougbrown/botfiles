package botfiles

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// applyFixture builds a root with one file, one dir tree, and two skills.
func applyFixture(t *testing.T) (*Manifest, string) {
	t.Helper()
	root := newTree(t, map[string]string{
		"rules/AGENTS.md":                "# agents\n",
		"rules/extra/nested.md":          "# nested\n",
		"rules/run.sh":                   "#!/bin/sh\necho hi\n",
		"skills/core/SKILL.md":           "core\n",
		"skills/core/assets/data.json":   `{"x":1}`,
		"skills/review/SKILL.md":         "review\n",
		"harnesses/claude/settings.json": `{"theme":"dark"}`,
	})
	if err := os.Chmod(filepath.Join(root, "rules", "run.sh"), 0o700); err != nil {
		t.Fatal(err)
	}
	m := writeManifest(t, root, `
version = 1

[shared]
skills_dir = ".agents/skills"
skill_sets = ["core"]
files = { "rules/AGENTS.md" = ".agents/AGENTS.md" }
dirs = { "rules" = ".agents/rules" }

[skill_sets]
core = ["core", "review"]

[[shared.compose]]
dest = ".agents/settings.json"
sources = ["harnesses/claude/settings.json"]
`)
	return m, root
}

func TestApplyLinkSymlinksAndComposes(t *testing.T) {
	m, root := applyFixture(t)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	home := t.TempDir()
	out, err := res.Apply(home, ModeLink, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if len(out.Links) != 4 {
		t.Fatalf("links = %v, want 4", out.Links)
	}

	link := filepath.Join(home, ".agents", "AGENTS.md")
	info, err := os.Lstat(link)
	if err != nil {
		t.Fatalf("stat link: %v", err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("%s is not a symlink", link)
	}
	wantTarget, err := filepath.EvalSymlinks(filepath.Join(root, "rules", "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	if target, _ := os.Readlink(link); filepath.Clean(target) != wantTarget {
		t.Errorf("link target = %q, want %q", target, wantTarget)
	}

	skill := filepath.Join(home, ".agents", "skills", "core")
	if info, err := os.Lstat(skill); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("%s should be a symlinked skill directory (%v)", skill, err)
	}

	composed := filepath.Join(home, ".agents", "settings.json")
	info, err = os.Lstat(composed)
	if err != nil {
		t.Fatalf("stat composed: %v", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		t.Fatal("composed JSON must be a real file, never a symlink")
	}
	if info.Mode().Perm() != 0o644 {
		t.Errorf("composed perm = %v, want 0644", info.Mode().Perm())
	}
	if data, _ := os.ReadFile(composed); !strings.Contains(string(data), `"theme": "dark"`) {
		t.Errorf("composed content = %s", data)
	}
}

func TestApplyLinkIsIdempotent(t *testing.T) {
	m, _ := applyFixture(t)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	home := t.TempDir()
	if _, err := res.Apply(home, ModeLink, ApplyOptions{}); err != nil {
		t.Fatalf("first Apply: %v", err)
	}
	second, err := res.Apply(home, ModeLink, ApplyOptions{})
	if err != nil {
		t.Fatalf("second Apply: %v", err)
	}
	if len(second.Links) != 0 {
		t.Errorf("second Apply relinked %v", second.Links)
	}
	if len(second.Composed) != 0 {
		t.Errorf("second Apply rewrote %v", second.Composed)
	}
	if len(second.Skipped) != 5 {
		t.Errorf("skipped = %v", second.Skipped)
	}
}

func TestApplyLinkRefusesToReplaceRegularFile(t *testing.T) {
	m, _ := applyFixture(t)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	home := t.TempDir()
	dest := filepath.Join(home, ".agents", "AGENTS.md")
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := res.Apply(home, ModeLink, ApplyOptions{}); err == nil || !strings.Contains(err.Error(), "not a symlink") {
		t.Fatalf("Apply error = %v, want a refusal to clobber a real file", err)
	}
	if data, _ := os.ReadFile(dest); string(data) != "mine" {
		t.Errorf("real file was modified: %q", data)
	}
}

func TestApplyLinkPrunesOnlyOrphanedBotfilesSkills(t *testing.T) {
	root := newTree(t, map[string]string{
		"skills/core/SKILL.md":   "core\n",
		"skills/review/SKILL.md": "review\n",
		"skills/old/SKILL.md":    "old\n",
	})
	manifest := `
version = 1

[shared]
skills_dir = ".agents/skills"
skill_sets = ["core"]

[skill_sets]
core = ["core", "review"]
`
	m := writeManifest(t, root, manifest)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	home := t.TempDir()
	if _, err := res.Apply(home, ModeLink, ApplyOptions{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	skillsDir := filepath.Join(home, ".agents", "skills")
	// An orphan symlink back into the botfiles skills tree.
	if err := os.Symlink(filepath.Join(root, "skills", "old"), filepath.Join(skillsDir, "old")); err != nil {
		t.Fatal(err)
	}
	// A regular file that must survive.
	if err := os.WriteFile(filepath.Join(skillsDir, "notes.md"), []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A symlink to somewhere outside the botfiles skills tree.
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(skillsDir, "external")); err != nil {
		t.Fatal(err)
	}

	narrowed := writeManifest(t, root, strings.Replace(manifest, `["core", "review"]`, `["core"]`, 1))
	narrowedRes, err := narrowed.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve narrowed: %v", err)
	}
	out, err := narrowedRes.Apply(home, ModeLink, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply narrowed: %v", err)
	}
	if len(out.Pruned) != 2 {
		t.Fatalf("pruned = %v, want the stale skill link and the orphan", out.Pruned)
	}
	if _, err := os.Lstat(filepath.Join(skillsDir, "review")); !os.IsNotExist(err) {
		t.Errorf("stale skill link should be gone: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(skillsDir, "old")); !os.IsNotExist(err) {
		t.Errorf("orphan botfiles link should be gone: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(skillsDir, "notes.md")); err != nil || string(data) != "keep me" {
		t.Errorf("regular file was disturbed: %q %v", data, err)
	}
	if _, err := os.Lstat(filepath.Join(skillsDir, "external")); err != nil {
		t.Errorf("external symlink was removed: %v", err)
	}
}

func TestApplyCopyIsStatelessAndPrivate(t *testing.T) {
	m, root := applyFixture(t)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	home := t.TempDir()
	out, err := res.Apply(home, ModeCopy, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if len(out.Links) != 4 {
		t.Fatalf("links = %v", out.Links)
	}

	file := filepath.Join(home, ".agents", "AGENTS.md")
	info, err := os.Lstat(file)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		t.Fatal("copy mode wrote a symlink")
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("file perm = %v, want 0600", info.Mode().Perm())
	}

	script := filepath.Join(home, ".agents", "rules", "run.sh")
	if info, err := os.Stat(script); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("script perm = %v (%v), want 0700", info.Mode().Perm(), err)
	}

	dirInfo, err := os.Stat(filepath.Join(home, ".agents", "rules"))
	if err != nil {
		t.Fatalf("stat dir: %v", err)
	}
	if dirInfo.Mode().Perm() != 0o700 {
		t.Errorf("dir perm = %v, want 0700", dirInfo.Mode().Perm())
	}

	composed := filepath.Join(home, ".agents", "settings.json")
	if info, err := os.Stat(composed); err != nil {
		t.Fatalf("stat composed: %v", err)
	} else if info.Mode().Perm() != 0o600 {
		t.Errorf("composed perm = %v, want 0600", info.Mode().Perm())
	}

	// Nothing in the copied home may point back at the source.
	var escapes []string
	filepath.Walk(home, func(path string, fi os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			escapes = append(escapes, path)
			return nil
		}
		if data, err := os.ReadFile(path); err == nil && strings.Contains(string(data), root) {
			escapes = append(escapes, path)
		}
		return nil
	})
	if len(escapes) > 0 {
		t.Errorf("copy left host references: %v", escapes)
	}
}

func TestApplyCopyRejectsSymlinksInsideTrees(t *testing.T) {
	root := newTree(t, map[string]string{
		"skills/core/SKILL.md": "core\n",
		"rules/AGENTS.md":      "# agents\n",
	})
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret"), filepath.Join(root, "rules", "leak")); err != nil {
		t.Fatal(err)
	}
	// The dirs mapping points at a tree that contains a symlink; the file map
	// keeps the escape check away from botfiles' own source validation.
	m := writeManifest(t, root, `
version = 1

[shared]
dirs = { "rules" = ".agents/rules" }
`)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	home := t.TempDir()
	if _, err := res.Apply(home, ModeCopy, ApplyOptions{}); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("Apply error = %v, want a symlink refusal", err)
	}
}

func TestApplyCopyOverwritesManagedEntries(t *testing.T) {
	m, _ := applyFixture(t)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	home := t.TempDir()
	dest := filepath.Join(home, ".agents", "AGENTS.md")
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/tmp/anything", dest); err != nil {
		t.Fatal(err)
	}
	if _, err := res.Apply(home, ModeCopy, ApplyOptions{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	info, err := os.Lstat(dest)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		t.Fatal("copy mode left a symlink in place")
	}
}

func TestApplyDryRunWritesNothing(t *testing.T) {
	m, _ := applyFixture(t)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	home := filepath.Join(t.TempDir(), "new-home")
	out, err := res.Apply(home, ModeLink, ApplyOptions{DryRun: true})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if len(out.Links) == 0 || len(out.Composed) == 0 {
		t.Fatalf("dry run reported nothing: %+v", out)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Errorf("dry run created %s", home)
	}
}

func TestApplyCopyDryRunWritesNothing(t *testing.T) {
	m, _ := applyFixture(t)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	home := filepath.Join(t.TempDir(), "new-home")
	if _, err := res.Apply(home, ModeCopy, ApplyOptions{DryRun: true}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Errorf("dry run created %s", home)
	}
}

func TestApplyPreservesExistingComposedTargetInLinkMode(t *testing.T) {
	root := newTree(t, map[string]string{
		"harnesses/claude/settings.json": `{"permissions":{"additionalDirectories":["/a"]},"model":"sonnet"}`,
	})
	m := writeManifest(t, root, `
version = 1

[[shared.compose]]
dest = ".claude/settings.json"
preserve_existing = true
sources = ["harnesses/claude/settings.json"]
union = ["permissions.additionalDirectories"]
`)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	home := t.TempDir()
	dest := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		t.Fatal(err)
	}
	host := `{"permissions":{"additionalDirectories":["/b","/a"]},"hostManaged":true}`
	if err := os.WriteFile(dest, []byte(host), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := res.Apply(home, ModeLink, ApplyOptions{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	data, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	for _, want := range []string{"hostManaged", `"/b"`, `"/a"`, "sonnet"} {
		if !strings.Contains(got, want) {
			t.Errorf("composed output missing %s:\n%s", want, got)
		}
	}
	if strings.Count(got, `"/a"`) != 1 {
		t.Errorf("union duplicated entries:\n%s", got)
	}
}

func TestParseMode(t *testing.T) {
	for _, name := range []string{"link", "copy", "LINK", " copy "} {
		if _, err := ParseMode(name); err != nil {
			t.Errorf("ParseMode(%q): %v", name, err)
		}
	}
	if _, err := ParseMode("move"); err == nil {
		t.Error("ParseMode accepted an unknown mode")
	}
}

func TestApplyCopyIsRepeatable(t *testing.T) {
	m, _ := applyFixture(t)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	home := t.TempDir()
	if _, err := res.Apply(home, ModeCopy, ApplyOptions{}); err != nil {
		t.Fatalf("first Apply: %v", err)
	}
	if _, err := res.Apply(home, ModeCopy, ApplyOptions{}); err != nil {
		t.Fatalf("second Apply: %v", err)
	}
}

func TestApplyCopyRefusesSymlinkedParent(t *testing.T) {
	m, _ := applyFixture(t)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	home := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(home, ".agents")); err != nil {
		t.Fatal(err)
	}
	if _, err := res.Apply(home, ModeCopy, ApplyOptions{}); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("Apply error = %v, want a symlinked-parent refusal", err)
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Errorf("copy wrote through a symlink: %v %v", entries, err)
	}
}

func TestApplyPrunesSkillLinkWhoseSourceWasDeleted(t *testing.T) {
	root := newTree(t, map[string]string{
		"skills/core/SKILL.md": "core\n",
		"skills/gone/SKILL.md": "gone\n",
	})
	m := writeManifest(t, root, `
version = 1

[shared]
skills_dir = ".agents/skills"
skill_sets = ["both"]

[skill_sets]
both = ["core", "gone"]
`)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	home := t.TempDir()
	if _, err := res.Apply(home, ModeLink, ApplyOptions{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if err := os.RemoveAll(filepath.Join(root, "skills", "gone")); err != nil {
		t.Fatal(err)
	}
	narrowed := writeManifest(t, root, strings.Replace(`version = 1

[shared]
skills_dir = ".agents/skills"
skill_sets = ["both"]

[skill_sets]
both = ["core", "gone"]
`, `["core", "gone"]`, `["core"]`, 1))
	narrowedRes, err := narrowed.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve narrowed: %v", err)
	}
	out, err := narrowedRes.Apply(home, ModeLink, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply narrowed: %v", err)
	}
	if len(out.Pruned) != 1 || out.Pruned[0] != ".agents/skills/gone" {
		t.Errorf("pruned = %v, want the dangling skill link", out.Pruned)
	}
}

func TestApplyCopyDereferencesIntraRootSymlinks(t *testing.T) {
	root := newTree(t, map[string]string{
		"prompts/shared.md":        "# shared prompt\n",
		"prompts/refs/a.md":        "ref-a\n",
		"skills/review/SKILL.md":   "# review\n",
		"opencode/prompts/plan.md": "# plan\n",
	})
	if err := os.Symlink("../../prompts/shared.md", filepath.Join(root, "skills", "review", "prompt.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../prompts/refs", filepath.Join(root, "skills", "review", "refs")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../prompts/shared.md", filepath.Join(root, "opencode", "prompts", "shared.md")); err != nil {
		t.Fatal(err)
	}
	m := writeManifest(t, root, `
version = 1

[shared]
skills_dir = ".agents/skills"
skill_sets = ["r"]
dirs = { "opencode/prompts" = ".config/opencode/prompts" }

[skill_sets]
r = ["review"]
`)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	home := t.TempDir()
	if _, err := res.Apply(home, ModeCopy, ApplyOptions{}); err != nil {
		t.Fatalf("Apply copy: %v", err)
	}
	for _, rel := range []string{
		".agents/skills/review/prompt.md",
		".agents/skills/review/refs/a.md",
		".config/opencode/prompts/shared.md",
	} {
		full := filepath.Join(home, filepath.FromSlash(rel))
		info, err := os.Lstat(full)
		if err != nil {
			t.Fatalf("stat %s: %v", rel, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			t.Errorf("%s is a symlink; copy mode must materialize real files", rel)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("%s mode = %o, want 0600", rel, info.Mode().Perm())
		}
	}
	got, err := os.ReadFile(filepath.Join(home, ".agents/skills/review/prompt.md"))
	if err != nil || string(got) != "# shared prompt\n" {
		t.Fatalf("copied prompt = %q (%v)", got, err)
	}

	// A symlink cycle inside the tree must fail closed.
	cycleRoot := newTree(t, map[string]string{"tree/sub/file.txt": "x\n"})
	if err := os.Symlink("..", filepath.Join(cycleRoot, "tree", "sub", "loop")); err != nil {
		t.Fatal(err)
	}
	cm := writeManifest(t, cycleRoot, "version = 1\n[shared]\ndirs = { \"tree\" = \".tree\" }\n")
	cres, err := cm.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve cycle: %v", err)
	}
	if _, err := cres.Apply(t.TempDir(), ModeCopy, ApplyOptions{}); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("Apply cycle error = %v, want cycle refusal", err)
	}
}

func TestApplyLinkRefusesSymlinkedSkillsDir(t *testing.T) {
	root := newTree(t, map[string]string{
		"skills/core/SKILL.md": "# core\n",
	})
	m := writeManifest(t, root, `
version = 1

[shared]
skills_dir = ".claude/skills"
skill_sets = ["c"]

[skill_sets]
c = ["core"]
`)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Legacy whole-dir symlink pointing directly at <root>/skills.
	if err := os.Symlink(filepath.Join(root, "skills"), filepath.Join(home, ".claude", "skills")); err != nil {
		t.Fatal(err)
	}
	if _, err := res.Apply(home, ModeLink, ApplyOptions{}); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("Apply link error = %v, want symlinked skills_dir refusal", err)
	}
	// Ensure <root>/skills/core was never clobbered into a symlink.
	info, err := os.Lstat(filepath.Join(root, "skills", "core"))
	if err != nil || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("source skill was corrupted: info=%v err=%v", info, err)
	}
	// Check must also flag the symlinked skills_dir as an error.
	findings := Check(m, CheckOptions{TargetHome: home})
	found := false
	for _, f := range findings {
		if f.Level == "error" && f.Where == ".claude/skills" && strings.Contains(f.Message, "symlink") {
			found = true
		}
	}
	if !found {
		t.Fatalf("Check findings = %v, want symlinked .claude/skills error", findings)
	}
}
