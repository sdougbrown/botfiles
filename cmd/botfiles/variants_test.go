package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// cliVariantsManifest declares two variants that layer on each other, plus a
// workstation hook so the CLI can be checked for --no-hooks.
const cliVariantsManifest = `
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
deploy = ["deploy"]

[harnesses.claude]
skills_dir = ".claude/skills"
skill_sets = ["core"]

[variants.work]
skill_sets_add = ["review"]
files = { "variants/work.json" = ".config/roster.json" }

[variants.team]
skill_sets_add = ["deploy"]
files = { "variants/team.json" = ".config/roster.json" }

[workstation]
files = { "host/gitconfig" = ".gitconfig" }
post_install = ["hooks/hook.sh"]
`

// cliVariantsFixture writes the tree above and returns its root.
func cliVariantsFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"botfiles.toml":          cliVariantsManifest,
		"rules/AGENTS.md":        "# agents\n",
		"skills/core/SKILL.md":   "core\n",
		"skills/review/SKILL.md": "review\n",
		"skills/deploy/SKILL.md": "deploy\n",
		"variants/work.json":     `{"roster":"work"}`,
		"variants/team.json":     `{"roster":"team"}`,
		"host/gitconfig":         "[user]\nname = \"me\"\n",
		"hooks/hook.sh":          "#!/bin/sh\nprintf 'ran\\n' > \"$BOTFILES_TARGET/hook.log\"\n",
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
	if err := os.Chmod(filepath.Join(root, "hooks", "hook.sh"), 0o700); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestCLIInstallVariantsInOrder(t *testing.T) {
	root := cliVariantsFixture(t)
	home := t.TempDir()
	stateFile := filepath.Join(t.TempDir(), "state.json")

	if _, _, err := runCLI(t, "install", "--source", root,
		"--harnesses", "claude", "--variants", "work,team",
		"--link", "--target", home, "--state-file", stateFile,
		"--no-hooks"); err != nil {
		t.Fatalf("install: %v", err)
	}

	// The later variant wins the shared destination.
	data, err := os.ReadFile(filepath.Join(home, ".config", "roster.json"))
	if err != nil {
		t.Fatalf("read roster: %v", err)
	}
	if !strings.Contains(string(data), "team") {
		t.Errorf("roster = %s, want the later variant", data)
	}
	// Both variants' skill additions landed.
	for _, skill := range []string{"review", "deploy"} {
		if _, err := os.Lstat(filepath.Join(home, ".agents", "skills", skill)); err != nil {
			t.Errorf("skill %q missing: %v", skill, err)
		}
	}
}

func TestCLIStatusShowsVariants(t *testing.T) {
	root := cliVariantsFixture(t)
	home := t.TempDir()
	stateFile := filepath.Join(t.TempDir(), "state.json")
	if _, _, err := runCLI(t, "install", "--source", root,
		"--variants", "team,work", "--target", home,
		"--state-file", stateFile, "--no-hooks"); err != nil {
		t.Fatalf("install: %v", err)
	}
	status, _, err := runCLI(t, "status", "--state-file", stateFile)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if !strings.Contains(status, "variants:   team, work") {
		t.Errorf("status = %s", status)
	}
}

func TestCLIBareInstallReloadsSavedVariants(t *testing.T) {
	root := cliVariantsFixture(t)
	home := t.TempDir()
	stateFile := filepath.Join(t.TempDir(), "state.json")
	if _, _, err := runCLI(t, "install", "--source", root,
		"--variants", "work,team", "--target", home,
		"--state-file", stateFile, "--no-hooks"); err != nil {
		t.Fatalf("install: %v", err)
	}
	// A bare run reuses the saved ordered variant list.
	stdout, _, err := runCLI(t, "install", "--link", "--target", home,
		"--state-file", stateFile, "--no-hooks")
	if err != nil {
		t.Fatalf("bare install: %v", err)
	}
	if !strings.Contains(stdout, "installed") {
		t.Errorf("stdout = %q", stdout)
	}
	status, _, err := runCLI(t, "status", "--state-file", stateFile)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if !strings.Contains(status, "variants:   work, team") {
		t.Errorf("status = %s", status)
	}
}

func TestCLIRejectsVariantAndVariantsTogether(t *testing.T) {
	root := cliVariantsFixture(t)
	for _, args := range [][]string{
		{"install", "--source", root, "--variant", "work", "--variants", "team"},
		{"tools", "--source", root, "--variant", "work", "--variants", "team"},
		{"check", "--source", root, "--variant", "work", "--variants", "team"},
	} {
		if _, _, err := runCLI(t, args...); err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
			t.Errorf("%v error = %v, want a mutual-exclusion failure", args, err)
		}
	}
}

func TestCLIToolsVariantsMergeLaterWins(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"botfiles.toml": `
version = 1

[tools]
rg = "14"

[variants.a]
tools = { bat = "0.24" }

[variants.b]
tools = { rg = "15" }
`,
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
	stdout, _, err := runCLI(t, "tools", "--source", root, "--variants", "a,b")
	if err != nil {
		t.Fatalf("tools: %v", err)
	}
	want := `[tools]
bat = "0.24"
rg = "15"
`
	if stdout != want {
		t.Errorf("tools =\n%s\nwant\n%s", stdout, want)
	}
}

func TestCLINoHooksSkipsWorkstationScripts(t *testing.T) {
	root := cliVariantsFixture(t)
	home := t.TempDir()
	stateFile := filepath.Join(t.TempDir(), "state.json")
	stdout, _, err := runCLI(t, "install", "--source", root,
		"--link", "--target", home, "--state-file", stateFile, "--no-hooks")
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(home, "hook.log")); !os.IsNotExist(err) {
		t.Errorf("--no-hooks ran the hook")
	}
	if !strings.Contains(stdout, "ran 0 hook(s)") {
		t.Errorf("stdout = %q", stdout)
	}
	// The workstation file still landed.
	if _, err := os.Lstat(filepath.Join(home, ".gitconfig")); err != nil {
		t.Errorf("--no-hooks skipped workstation files: %v", err)
	}
}

func TestCLIHooksRunInLinkMode(t *testing.T) {
	root := cliVariantsFixture(t)
	home := t.TempDir()
	stateFile := filepath.Join(t.TempDir(), "state.json")
	stdout, _, err := runCLI(t, "install", "--source", root,
		"--link", "--target", home, "--state-file", stateFile)
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(home, "hook.log")); err != nil {
		t.Errorf("hook did not run: %v", err)
	}
	if !strings.Contains(stdout, "ran 1 hook(s)") {
		t.Errorf("stdout = %q", stdout)
	}
}

func TestCLIHooksNeverRunInCopyMode(t *testing.T) {
	root := cliVariantsFixture(t)
	home := t.TempDir()
	stdout, _, err := runCLI(t, "install", "--source", root,
		"--copy", "--target", home,
		"--state-file", filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatalf("copy install: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(home, "hook.log")); !os.IsNotExist(err) {
		t.Errorf("copy mode ran a workstation hook")
	}
	if _, err := os.Lstat(filepath.Join(home, ".gitconfig")); !os.IsNotExist(err) {
		t.Errorf("copy mode wrote a workstation file")
	}
	if !strings.Contains(stdout, "ran 0 hook(s)") {
		t.Errorf("stdout = %q", stdout)
	}
}

func TestCLIDryRunLogsHookWithoutRunning(t *testing.T) {
	root := cliVariantsFixture(t)
	home := filepath.Join(t.TempDir(), "home")
	stdout, _, err := runCLI(t, "install", "--source", root,
		"--link", "--target", home, "--dry-run",
		"--state-file", filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if !strings.Contains(stdout, "would run hooks/hook.sh") {
		t.Errorf("dry run did not log the hook:\n%s", stdout)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Errorf("dry run created %s", home)
	}
}

func TestCLIInstallUnknownVariantInListFails(t *testing.T) {
	root := cliVariantsFixture(t)
	if _, _, err := runCLI(t, "install", "--source", root,
		"--variants", "work,ghost", "--target", t.TempDir(),
		"--state-file", filepath.Join(t.TempDir(), "s.json")); err == nil {
		t.Fatal("install accepted an unknown variant in the list")
	}
}
