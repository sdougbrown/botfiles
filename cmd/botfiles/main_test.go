package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const cliManifest = `
version = 1

[tools]
rg = "14"

[shared]
skills_dir = ".agents/skills"
skill_sets = ["core"]
files = { "rules/AGENTS.md" = ".agents/AGENTS.md" }

[skill_sets]
core = ["core"]
review = ["review"]

[harnesses.poo]
tools = { "github:sdougbrown/poo" = "0.26.1" }
files = { "rules/AGENTS.md" = ".config/poo/AGENTS.md" }

[harnesses.claude]
skills_dir = ".claude/skills"
skill_sets = ["core"]
tools = { "npm:@anthropic-ai/claude-code" = "latest" }

[variants.work]
skill_sets_add = ["review"]
`

// cliFixture writes a manifest tree and returns its root.
func cliFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"botfiles.toml":          cliManifest,
		"rules/AGENTS.md":        "# agents\n",
		"skills/core/SKILL.md":   "core\n",
		"skills/review/SKILL.md": "review\n",
	}
	for name, body := range files {
		full := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func runCLI(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	err := run(args, &stdout, &stderr)
	return stdout.String(), stderr.String(), err
}

func TestCLIInstallLinkThenStatus(t *testing.T) {
	root := cliFixture(t)
	stateDir := t.TempDir()
	home := t.TempDir()
	stateFile := filepath.Join(stateDir, "state.json")

	stdout, _, err := runCLI(t, "install",
		"--source", root,
		"--harnesses", "poo,claude",
		"--variant", "work",
		"--skill-sets", "core",
		"--link",
		"--target", home,
		"--state-file", stateFile,
	)
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if !strings.Contains(stdout, "installed") {
		t.Errorf("stdout = %q", stdout)
	}
	if _, err := os.Lstat(filepath.Join(home, ".agents", "skills", "core")); err != nil {
		t.Errorf("shared skill not linked: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(home, ".claude", "skills", "core")); err != nil {
		t.Errorf("claude skill not linked: %v", err)
	}
	// skill-sets override narrowed the variant's addition away.
	if _, err := os.Lstat(filepath.Join(home, ".agents", "skills", "review")); !os.IsNotExist(err) {
		t.Errorf("override leaked the review skill: %v", err)
	}
	if _, err := os.Stat(stateFile); err != nil {
		t.Fatalf("state file not written: %v", err)
	}

	status, _, err := runCLI(t, "status", "--state-file", stateFile)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	for _, want := range []string{"poo, claude", "variants:   work", "skill sets: core", "mode:       link"} {
		if !strings.Contains(status, want) {
			t.Errorf("status missing %q:\n%s", want, status)
		}
	}
}

func TestCLIInstallReloadsSavedState(t *testing.T) {
	root := cliFixture(t)
	home := t.TempDir()
	stateFile := filepath.Join(t.TempDir(), "state.json")

	if _, _, err := runCLI(t, "install", "--source", root,
		"--harnesses", "poo", "--variant", "work",
		"--target", home, "--state-file", stateFile); err != nil {
		t.Fatalf("install: %v", err)
	}

	// A bare install reuses the saved source, harness, and variant.
	stdout, _, err := runCLI(t, "install", "--link", "--target", home, "--state-file", stateFile)
	if err != nil {
		t.Fatalf("bare install: %v", err)
	}
	if !strings.Contains(stdout, "installed") {
		t.Errorf("stdout = %q", stdout)
	}
	if _, err := os.Lstat(filepath.Join(home, ".config", "poo", "AGENTS.md")); err != nil {
		t.Errorf("saved harness selection was not reapplied: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(home, ".agents", "skills", "review")); err != nil {
		t.Errorf("saved variant was not reapplied: %v", err)
	}
}

func TestCLIInstallExplicitFlagOverridesSavedState(t *testing.T) {
	root := cliFixture(t)
	home := t.TempDir()
	stateFile := filepath.Join(t.TempDir(), "state.json")

	if _, _, err := runCLI(t, "install", "--source", root,
		"--harnesses", "poo", "--target", home, "--state-file", stateFile); err != nil {
		t.Fatalf("install: %v", err)
	}
	if _, _, err := runCLI(t, "install", "--source", root,
		"--harnesses", "claude", "--target", home, "--state-file", stateFile); err != nil {
		t.Fatalf("install override: %v", err)
	}

	status, _, err := runCLI(t, "status", "--state-file", stateFile)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if !strings.Contains(status, "harnesses:  claude") {
		t.Errorf("state did not record the override:\n%s", status)
	}
	if strings.Contains(status, "poo") {
		t.Errorf("state kept the old harness:\n%s", status)
	}
}

func TestCLICopyModeNeverTouchesState(t *testing.T) {
	root := cliFixture(t)
	home := t.TempDir()
	stateFile := filepath.Join(t.TempDir(), "state.json")

	if _, _, err := runCLI(t, "install", "--source", root,
		"--harnesses", "poo", "--copy",
		"--target", home, "--state-file", stateFile); err != nil {
		t.Fatalf("copy install: %v", err)
	}
	if _, err := os.Stat(stateFile); !os.IsNotExist(err) {
		t.Fatalf("copy mode wrote state: %v", err)
	}
	if info, err := os.Lstat(filepath.Join(home, ".agents", "AGENTS.md")); err != nil {
		t.Fatalf("stat: %v", err)
	} else if info.Mode()&os.ModeSymlink != 0 {
		t.Error("copy mode linked")
	}

	// A later link install with the same state file must not read a stale
	// selection written by copy, so it starts from an empty home.
	linkHome := t.TempDir()
	if _, _, err := runCLI(t, "install", "--source", root,
		"--harnesses", "claude", "--link",
		"--target", linkHome, "--state-file", stateFile); err != nil {
		t.Fatalf("link install: %v", err)
	}
	status, _, err := runCLI(t, "status", "--state-file", stateFile)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if !strings.Contains(status, "harnesses:  claude") {
		t.Errorf("status = %s", status)
	}
}

func TestCLIInstallRejectsConflictingModes(t *testing.T) {
	if _, _, err := runCLI(t, "install", "--link", "--copy"); err == nil {
		t.Fatal("install accepted --link and --copy together")
	}
}

func TestCLIInstallDryRun(t *testing.T) {
	root := cliFixture(t)
	home := filepath.Join(t.TempDir(), "home")
	stdout, _, err := runCLI(t, "install", "--source", root, "--harnesses", "poo",
		"--link", "--target", home, "--dry-run",
		"--state-file", filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if !strings.Contains(stdout, "dry run") {
		t.Errorf("stdout = %q", stdout)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Errorf("dry run created %s", home)
	}
}

func TestCLIStatusWithoutState(t *testing.T) {
	stdout, _, err := runCLI(t, "status", "--state-file", filepath.Join(t.TempDir(), "absent.json"))
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if !strings.Contains(stdout, "no saved selection") {
		t.Errorf("stdout = %q", stdout)
	}
}

func TestCLIToolsEmitsMergedMise(t *testing.T) {
	root := cliFixture(t)
	stdout, _, err := runCLI(t, "tools", "--source", root, "--harnesses", "poo,claude")
	if err != nil {
		t.Fatalf("tools: %v", err)
	}
	want := `[tools]
"github:sdougbrown/poo" = "0.26.1"
"npm:@anthropic-ai/claude-code" = "latest"
rg = "14"
`
	if stdout != want {
		t.Errorf("tools =\n%s\nwant\n%s", stdout, want)
	}

	stdout, _, err = runCLI(t, "tools", "--source", root, "--harnesses", "claude")
	if err != nil {
		t.Fatalf("tools: %v", err)
	}
	if strings.Contains(stdout, "poo") {
		t.Errorf("tools leaked an unselected harness:\n%s", stdout)
	}
}

func TestCLIToolsEmptySelection(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "botfiles.toml"), []byte("version = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout, _, err := runCLI(t, "tools", "--source", root)
	if err != nil {
		t.Fatalf("tools: %v", err)
	}
	if strings.TrimSpace(stdout) != "[tools]" {
		t.Errorf("tools = %q", stdout)
	}
}

func TestCLICheckCleanAndBroken(t *testing.T) {
	root := cliFixture(t)
	home := t.TempDir()
	if _, _, err := runCLI(t, "install", "--source", root, "--harnesses", "poo",
		"--target", home, "--state-file", filepath.Join(t.TempDir(), "s.json")); err != nil {
		t.Fatalf("install: %v", err)
	}
	stdout, _, err := runCLI(t, "check", "--source", root, "--harnesses", "poo", "--target", home)
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if !strings.Contains(stdout, "consistent") {
		t.Errorf("check stdout = %q", stdout)
	}

	// Checking with --target and --state-file inherits saved harnesses/variants.
	stateFile := filepath.Join(t.TempDir(), "state.json")
	home2 := t.TempDir()
	if _, _, err := runCLI(t, "install", "--source", root, "--harnesses", "poo", "--variant", "work",
		"--target", home2, "--state-file", stateFile); err != nil {
		t.Fatalf("install variant: %v", err)
	}
	stdout, _, err = runCLI(t, "check", "--source", root, "--target", home2, "--state-file", stateFile)
	if err != nil {
		t.Fatalf("check with saved state: %v", err)
	}
	if !strings.Contains(stdout, "consistent") {
		t.Errorf("check with saved state stdout = %q", stdout)
	}

	if err := os.WriteFile(filepath.Join(root, "botfiles.toml"),
		[]byte(strings.Replace(cliManifest, `core = ["core"]`, `core = ["core", "ghost"]`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if err := run([]string{"check", "--source", root}, &bytes.Buffer{}, &stderr); err == nil {
		t.Fatal("check passed with a missing skill")
	}
}

func TestCLIVersionAndUsage(t *testing.T) {
	stdout, _, err := runCLI(t, "version")
	if err != nil {
		t.Fatalf("version: %v", err)
	}
	if !strings.HasPrefix(stdout, "botfiles ") {
		t.Errorf("version = %q", stdout)
	}

	stdout, _, err = runCLI(t)
	if err != nil {
		t.Fatalf("no args: %v", err)
	}
	if !strings.Contains(stdout, "Usage:") {
		t.Errorf("usage = %q", stdout)
	}

	if _, _, err := runCLI(t, "nonsense"); err == nil {
		t.Fatal("unknown command was accepted")
	}
}

func TestCLIInstallPerFlagStateOverride(t *testing.T) {
	root := cliFixture(t)
	home := t.TempDir()
	stateFile := filepath.Join(t.TempDir(), "state.json")

	if _, _, err := runCLI(t, "install", "--source", root,
		"--harnesses", "poo", "--variant", "work", "--skill-sets", "core",
		"--target", home, "--state-file", stateFile); err != nil {
		t.Fatalf("install: %v", err)
	}
	// Passing only --variant keeps the saved harnesses and skill sets.
	if _, _, err := runCLI(t, "install", "--source", root, "--link",
		"--target", home, "--state-file", stateFile); err != nil {
		t.Fatalf("bare install: %v", err)
	}
	status, _, err := runCLI(t, "status", "--state-file", stateFile)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	for _, want := range []string{"harnesses:  poo", "variants:   work", "skill sets: core"} {
		if !strings.Contains(status, want) {
			t.Errorf("status missing %q:\n%s", want, status)
		}
	}
}

func TestCLIInstallQuiet(t *testing.T) {
	root := cliFixture(t)
	stdout, _, err := runCLI(t, "install", "--source", root, "--harnesses", "poo",
		"--target", t.TempDir(), "--state-file", filepath.Join(t.TempDir(), "s.json"),
		"--quiet")
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if strings.Contains(stdout, "link ") {
		t.Errorf("quiet install narrated actions:\n%s", stdout)
	}
	if !strings.Contains(stdout, "installed") {
		t.Errorf("quiet install hid its summary:\n%s", stdout)
	}
}

func TestCLIInstallUnknownSelectorsFail(t *testing.T) {
	root := cliFixture(t)
	for _, args := range [][]string{
		{"--source", root, "--harnesses", "ghost", "--target", t.TempDir()},
		{"--source", root, "--variant", "ghost", "--target", t.TempDir()},
		{"--source", root, "--skill-sets", "ghost", "--target", t.TempDir()},
	} {
		if _, _, err := runCLI(t, append([]string{"install"}, append(args,
			"--state-file", filepath.Join(t.TempDir(), "s.json"))...)...); err == nil {
			t.Errorf("install accepted %v", args)
		}
	}
}

func TestCLIFetch(t *testing.T) {
	// Manifest without skill_sources reports cleanly.
	root := cliFixture(t)
	stdout, _, err := runCLI(t, "fetch", "--source", root)
	if err != nil {
		t.Fatalf("fetch empty: %v", err)
	}
	if !strings.Contains(stdout, "no skill sources declared") {
		t.Errorf("stdout = %q", stdout)
	}

	// Manifest with a symlinked external source skips it cleanly.
	devRepo := t.TempDir()
	skillFile := filepath.Join(devRepo, "skills", "ext", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skillFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skillFile, []byte("ext\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	manifest := cliManifest + `
[skill_sources.ext]
repo = "github:example/ext"
ref = "main"
`
	if err := os.WriteFile(filepath.Join(root, "botfiles.toml"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".skill-sources"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(devRepo, filepath.Join(root, ".skill-sources", "ext")); err != nil {
		t.Fatal(err)
	}

	stdout, _, err = runCLI(t, "fetch", "--source", root, "ext")
	if err != nil {
		t.Fatalf("fetch ext: %v", err)
	}
	if !strings.Contains(stdout, "fetched: 0 cloned, 0 updated, 0 linked, 1 skipped") {
		t.Errorf("stdout = %q", stdout)
	}

	// Quiet mode suppresses per-source lines, keeps summary.
	stdout, _, err = runCLI(t, "fetch", "--source", root, "--quiet", "ext")
	if err != nil {
		t.Fatalf("fetch quiet: %v", err)
	}
	if strings.Contains(stdout, "skip ext") || !strings.Contains(stdout, "fetched:") {
		t.Errorf("quiet stdout = %q", stdout)
	}

	// Saved workstation state supplies --source when omitted.
	stateFile := filepath.Join(t.TempDir(), "state.json")
	if _, _, err := runCLI(t, "install", "--source", root, "--harnesses", "poo",
		"--target", t.TempDir(), "--state-file", stateFile); err != nil {
		t.Fatalf("install: %v", err)
	}
	stdout, _, err = runCLI(t, "fetch", "--state-file", stateFile, "ext")
	if err != nil {
		t.Fatalf("fetch via saved state: %v", err)
	}
	if !strings.Contains(stdout, "1 skipped") {
		t.Errorf("saved-state fetch stdout = %q", stdout)
	}

	// Corrupt state file fails closed instead of falling back to ~/.botfiles.
	badState := filepath.Join(t.TempDir(), "bad-state.json")
	if err := os.WriteFile(badState, []byte("{not valid json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runCLI(t, "fetch", "--state-file", badState, "ext"); err == nil || !strings.Contains(err.Error(), "parse state") {
		t.Fatalf("fetch with corrupt state = %v, want parse state error", err)
	}

	// Unknown source fails closed.
	if _, _, err := runCLI(t, "fetch", "--source", root, "ghost"); err == nil {
		t.Fatal("fetch accepted unknown source")
	}
}

func TestCLIInstallAutoLinksLocalSkillSource(t *testing.T) {
	root := cliFixture(t)
	devRepo := t.TempDir()
	skillFile := filepath.Join(devRepo, "skills", "ext", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skillFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skillFile, []byte("ext\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(devRepo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := strings.Replace(cliManifest, "skill_sets = [\"core\"]", "skill_sets = [\"core\", \"ext\"]", 1)
	manifest = strings.Replace(manifest, "review = [\"review\"]", "review = [\"review\"]\next = { source = \"ext\", include = [\"*\"] }", 1)
	manifest += "\n[skill_sources.ext]\nrepo = \"github:example/ext\"\nlocal = \"" + filepath.ToSlash(devRepo) + "\"\n"
	notRepo := t.TempDir()
	manifest += "\n[skill_sources.broken]\nrepo = \"github:example/broken\"\nlocal = \"" + filepath.ToSlash(notRepo) + "\"\n"
	if err := os.WriteFile(filepath.Join(root, "botfiles.toml"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}

	// Dry run resolves the local checkout without creating .skill-sources.
	dryHome := filepath.Join(t.TempDir(), "home")
	if _, _, err := runCLI(t, "install", "--source", root, "--harnesses", "poo",
		"--link", "--target", dryHome, "--dry-run",
		"--state-file", filepath.Join(t.TempDir(), "state.json")); err != nil {
		t.Fatalf("dry-run install with local source: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".skill-sources")); !os.IsNotExist(err) {
		t.Fatalf("dry-run install created .skill-sources: %v", err)
	}

	// A real link install materializes .skill-sources/ext and links the skill.
	home := t.TempDir()
	stdout, _, err := runCLI(t, "install", "--source", root, "--harnesses", "poo",
		"--link", "--target", home,
		"--state-file", filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if !strings.Contains(stdout, "link .skill-sources/ext (local)") {
		t.Errorf("stdout = %q", stdout)
	}
	extLink := filepath.Join(root, ".skill-sources", "ext")
	target, err := os.Readlink(extLink)
	if err != nil {
		t.Fatalf("read .skill-sources/ext: %v", err)
	}
	if filepath.Clean(target) != filepath.Clean(devRepo) {
		t.Errorf("target = %q, want %q", target, devRepo)
	}
	if _, err := os.Lstat(filepath.Join(root, ".skill-sources", "broken")); !os.IsNotExist(err) {
		t.Fatalf("unselected broken source was linked: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(home, ".agents", "skills", "ext", "SKILL.md"))
	if err != nil || string(data) != "ext\n" {
		t.Fatalf("linked ext skill = %q, %v", string(data), err)
	}
}

func TestCLIInstallLinkAllowsSymlinkedBaseDirWithoutLocal(t *testing.T) {
	root := cliFixture(t)
	shared := t.TempDir()
	skillFile := filepath.Join(shared, "ext", "skills", "ext", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skillFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skillFile, []byte("ext\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(shared, filepath.Join(root, ".skill-sources")); err != nil {
		t.Fatal(err)
	}
	manifest := strings.Replace(cliManifest, "skill_sets = [\"core\"]", "skill_sets = [\"core\", \"ext\"]", 1)
	manifest = strings.Replace(manifest, "review = [\"review\"]", "review = [\"review\"]\next = { source = \"ext\", include = [\"*\"] }", 1)
	manifest += "\n[skill_sources.ext]\nrepo = \"github:example/ext\"\n"
	if err := os.WriteFile(filepath.Join(root, "botfiles.toml"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	if _, _, err := runCLI(t, "install", "--source", root, "--harnesses", "poo",
		"--link", "--target", home,
		"--state-file", filepath.Join(t.TempDir(), "state.json")); err != nil {
		t.Fatalf("install with symlinked base dir: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(home, ".agents", "skills", "ext", "SKILL.md"))
	if err != nil || string(data) != "ext\n" {
		t.Fatalf("linked ext skill = %q, %v", string(data), err)
	}
}
