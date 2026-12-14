package botfiles

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// workstationFixture writes a host-only tree: one file, one dir, one composed
// TOML target, and two hook scripts (one executable, one shell-only).
func workstationFixture(t *testing.T) (*Manifest, string, string) {
	t.Helper()
	root := newTree(t, map[string]string{
		"rules/AGENTS.md":         "# agents\n",
		"host/gitconfig":          "[user]\nname = \"me\"\n",
		"host/bin/tool":           "#!/bin/sh\necho tool\n",
		"host/terminal.toml":      "shell = \"{HOME}/bin/sh\"\n",
		"hooks/record-exec.sh":    "#!/bin/sh\nprintf 'exec:%s|%s|%s|%s|%s\\n' \"$BOTFILES_DIR\" \"$BOTFILES_TARGET\" \"$BOTFILES_HARNESSES\" \"$BOTFILES_VARIANTS\" \"$BOTFILES_MODE\" > \"$BOTFILES_TARGET/hook-exec.log\"\n",
		"hooks/record-shonly.sh":  "printf 'sh:%s\\n' \"$BOTFILES_MODE\" > \"$BOTFILES_TARGET/hook-sh.log\"\n",
		"host/config/claude.json": `{"theme":"dark"}`,
	})
	if err := os.Chmod(filepath.Join(root, "hooks", "record-exec.sh"), 0o700); err != nil {
		t.Fatal(err)
	}
	// Deliberately leave the second script non-executable but *.sh so it runs
	// through /bin/sh.
	if err := os.Chmod(filepath.Join(root, "hooks", "record-shonly.sh"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := writeManifest(t, root, `
version = 1

[shared]
files = { "rules/AGENTS.md" = ".agents/AGENTS.md" }

[harnesses.claude]
tools = { "npm:@anthropic-ai/claude-code" = "latest" }

[variants.work]
files = { "rules/AGENTS.md" = ".agents/AGENTS-WORK.md" }

[workstation]
files = { "host/gitconfig" = ".gitconfig" }
dirs = { "host/bin" = ".local/bin" }
post_install = ["hooks/record-exec.sh", "hooks/record-shonly.sh"]

[[workstation.compose]]
dest = ".config/terminal.toml"
expand_home = true
sources = ["host/terminal.toml"]
`)
	return m, root, filepath.Join(root, "host", "bin")
}

func TestWorkstationAppliesInLinkMode(t *testing.T) {
	m, _, _ := workstationFixture(t)
	res, err := m.Resolve(Select{Harnesses: []string{"claude"}, Variants: []string{"work"}})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	home := t.TempDir()
	out, err := res.Apply(home, ModeLink, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}

	// Files, dirs, and the composed TOML all landed.
	if _, err := os.Lstat(filepath.Join(home, ".gitconfig")); err != nil {
		t.Errorf("workstation file not linked: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(home, ".local", "bin", "tool")); err != nil {
		t.Errorf("workstation dir not linked: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(home, ".config", "terminal.toml"))
	if err != nil {
		t.Fatalf("read workstation compose: %v", err)
	}
	if !strings.Contains(string(data), filepath.Join(home, "bin", "sh")) {
		t.Errorf("workstation compose did not expand {HOME}: %q", data)
	}

	// Both hooks ran, in order, and recorded the environment.
	if got := strings.Join(out.Hooks, ","); got != "hooks/record-exec.sh,hooks/record-shonly.sh" {
		t.Errorf("hooks = %q", got)
	}
	execLog, err := os.ReadFile(filepath.Join(home, "hook-exec.log"))
	if err != nil {
		t.Fatalf("exec hook did not run: %v", err)
	}
	fields := strings.Split(strings.TrimSpace(string(execLog)), "|")
	if len(fields) != 5 {
		t.Fatalf("hook env = %q", execLog)
	}
	wantDir := mustEval(t, m.Root())
	if fields[0] != "exec:"+wantDir {
		t.Errorf("BOTFILES_DIR = %q, want %q", fields[0], wantDir)
	}
	if mustEval(t, fields[1]) != mustEval(t, home) {
		t.Errorf("BOTFILES_TARGET = %q, want %q", fields[1], mustEval(t, home))
	}
	if fields[2] != "claude" {
		t.Errorf("BOTFILES_HARNESSES = %q", fields[2])
	}
	if fields[3] != "work" {
		t.Errorf("BOTFILES_VARIANTS = %q", fields[3])
	}
	if fields[4] != "link" {
		t.Errorf("BOTFILES_MODE = %q", fields[4])
	}
	if _, err := os.Lstat(filepath.Join(home, "hook-sh.log")); err != nil {
		t.Errorf("sh-only hook did not run through /bin/sh: %v", err)
	}
}

func TestWorkstationIgnoredInCopyMode(t *testing.T) {
	m, _, _ := workstationFixture(t)
	res, err := m.Resolve(Select{Harnesses: []string{"claude"}, Variants: []string{"work"}})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	home := t.TempDir()
	out, err := res.Apply(home, ModeCopy, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if len(out.Hooks) != 0 {
		t.Errorf("copy mode ran hooks: %v", out.Hooks)
	}
	for _, name := range []string{".gitconfig", ".local/bin/tool", ".config/terminal.toml", "hook-exec.log", "hook-sh.log"} {
		if _, err := os.Lstat(filepath.Join(home, filepath.FromSlash(name))); !os.IsNotExist(err) {
			t.Errorf("copy mode leaked workstation entry %s (%v)", name, err)
		}
	}
	// The shared plan still landed.
	if _, err := os.Lstat(filepath.Join(home, ".agents", "AGENTS-WORK.md")); err != nil {
		t.Errorf("copy mode dropped the normal plan: %v", err)
	}
}

func TestWorkstationDryRunLogsHooksWithoutRunning(t *testing.T) {
	m, _, _ := workstationFixture(t)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	home := filepath.Join(t.TempDir(), "home")
	var lines []string
	out, err := res.Apply(home, ModeLink, ApplyOptions{
		DryRun: true,
		Logf:   func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) },
	})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if len(out.Hooks) != 0 {
		t.Errorf("dry run reported hooks as run: %v", out.Hooks)
	}
	if out.SkippedHooks != 2 {
		t.Errorf("SkippedHooks = %d, want 2", out.SkippedHooks)
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "would run hooks/record-exec.sh") {
		t.Errorf("dry run did not log the hook:\n%s", joined)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Errorf("dry run created %s", home)
	}
}

func TestWorkstationSkipHooksRunsNothing(t *testing.T) {
	m, _, _ := workstationFixture(t)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	home := t.TempDir()
	out, err := res.Apply(home, ModeLink, ApplyOptions{SkipHooks: true})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if len(out.Hooks) != 0 || out.SkippedHooks != 2 {
		t.Errorf("hooks = %v, skipped = %d", out.Hooks, out.SkippedHooks)
	}
	if _, err := os.Lstat(filepath.Join(home, "hook-exec.log")); !os.IsNotExist(err) {
		t.Errorf("--no-hooks still ran a script")
	}
	// The rest of the link plan still applied.
	if _, err := os.Lstat(filepath.Join(home, ".gitconfig")); err != nil {
		t.Errorf("workstation files were skipped along with hooks: %v", err)
	}
}

func TestWorkstationHookFailureStopsApply(t *testing.T) {
	root := newTree(t, map[string]string{
		"hook.sh": "#!/bin/sh\nexit 3\n",
	})
	if err := os.Chmod(filepath.Join(root, "hook.sh"), 0o700); err != nil {
		t.Fatal(err)
	}
	m := writeManifest(t, root, `
version = 1

[workstation]
post_install = ["hook.sh"]
`)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if _, err := res.Apply(t.TempDir(), ModeLink, ApplyOptions{}); err == nil || !strings.Contains(err.Error(), "post_install") {
		t.Fatalf("Apply error = %v, want a post_install failure", err)
	}
}

func TestWorkstationPostInstallPathEscapeFailsClosed(t *testing.T) {
	if _, err := Parse([]byte(`
version = 1

[workstation]
post_install = ["../evil.sh"]
`), ""); err == nil || !strings.Contains(err.Error(), "stay inside the botfiles root") {
		t.Fatalf("Parse error = %v, want a path escape failure", err)
	}
}

func TestWorkstationPostInstallAbsolutePathFailsClosed(t *testing.T) {
	if _, err := Parse([]byte(`
version = 1

[workstation]
post_install = ["/etc/evil.sh"]
`), ""); err == nil {
		t.Fatal("Parse accepted an absolute post_install path")
	}
}

func TestWorkstationPostInstallDuplicateFailsClosed(t *testing.T) {
	if _, err := Parse([]byte(`
version = 1

[workstation]
post_install = ["hook.sh", "hook.sh"]
`), ""); err == nil || !strings.Contains(err.Error(), "more than once") {
		t.Fatalf("Parse error = %v, want a duplicate post_install failure", err)
	}
}

func TestWorkstationPostInstallNonExecutableFailsClearly(t *testing.T) {
	root := newTree(t, map[string]string{"hook": "#!/bin/sh\nexit 0\n"})
	if err := os.Chmod(filepath.Join(root, "hook"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := writeManifest(t, root, `
version = 1

[workstation]
post_install = ["hook"]
`)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if _, err := res.Apply(t.TempDir(), ModeLink, ApplyOptions{}); err == nil || !strings.Contains(err.Error(), "not executable") {
		t.Fatalf("Apply error = %v, want a clear non-executable failure", err)
	}
}

func TestWorkstationPostInstallMissingScriptFailsClosed(t *testing.T) {
	root := newTree(t, map[string]string{"other": "x"})
	m := writeManifest(t, root, `
version = 1

[workstation]
post_install = ["ghost.sh"]
`)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if _, err := res.Apply(t.TempDir(), ModeLink, ApplyOptions{}); err == nil {
		t.Fatal("Apply ran a plan with a missing post_install script")
	}
}

func TestWorkstationConflictWithMainPlanFailsClosed(t *testing.T) {
	root := newTree(t, map[string]string{
		"rules/AGENTS.md": "# agents\n",
		"host/other.md":   "# other\n",
	})
	m := writeManifest(t, root, `
version = 1

[shared]
files = { "rules/AGENTS.md" = ".agents/AGENTS.md" }

[workstation]
files = { "host/other.md" = ".agents/AGENTS.md" }
`)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if _, err := res.Apply(t.TempDir(), ModeLink, ApplyOptions{}); err == nil || !strings.Contains(err.Error(), "already mapped") {
		t.Fatalf("Apply error = %v, want a workstation conflict failure", err)
	}
}

func TestWorkstationCopyModeToleratesMissingSource(t *testing.T) {
	root := newTree(t, map[string]string{"rules/AGENTS.md": "# agents\n"})
	m := writeManifest(t, root, `
version = 1

[shared]
files = { "rules/AGENTS.md" = ".agents/AGENTS.md" }

[workstation]
files = { "host/gitconfig" = ".gitconfig" }
post_install = ["hooks/absent.sh"]
`)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	// The host-only source does not exist. Copy mode must not care.
	home := t.TempDir()
	if _, err := res.Apply(home, ModeCopy, ApplyOptions{}); err != nil {
		t.Fatalf("copy Apply: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(home, ".gitconfig")); !os.IsNotExist(err) {
		t.Errorf("copy mode wrote a workstation file")
	}
	// Link mode still fails closed on the missing host source.
	if _, err := res.Apply(t.TempDir(), ModeLink, ApplyOptions{}); err == nil {
		t.Fatal("link Apply accepted a missing workstation source")
	}
}

func TestOnlyIfExistsSkipsAbsentHarnessInLinkMode(t *testing.T) {
	root := newTree(t, map[string]string{
		"harnesses/claude/settings.json": `{"theme":"dark"}`,
		"harnesses/claude/CLAUDE.md":     "# claude\n",
	})
	m := writeManifest(t, root, `
version = 1

[harnesses.claude]
only_if_exists = ".claude"
files = { "harnesses/claude/CLAUDE.md" = ".claude/CLAUDE.md" }

[variants.work]
files = { "harnesses/claude/settings.json" = ".config/roster.json" }
`)
	res, err := m.Resolve(Select{Harnesses: []string{"claude"}})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	home := t.TempDir()
	out, err := res.Apply(home, ModeLink, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if got := strings.Join(out.SkippedHarnesses, ","); got != "claude" {
		t.Errorf("SkippedHarnesses = %v", out.SkippedHarnesses)
	}
	if _, err := os.Lstat(filepath.Join(home, ".claude")); !os.IsNotExist(err) {
		t.Errorf("an absent harness's config dir was created")
	}
}

func TestOnlyIfExistsAppliesPresentHarnessInLinkMode(t *testing.T) {
	root := newTree(t, map[string]string{
		"harnesses/claude/CLAUDE.md": "# claude\n",
	})
	// The skills tree must exist for the harness's skill set to resolve.
	if err := os.MkdirAll(filepath.Join(root, "skills", "core"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "skills", "core", "SKILL.md"), []byte("core\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := writeManifest(t, root, `
version = 1

[harnesses.claude]
only_if_exists = ".claude"
skills_dir = ".claude/skills"
skill_sets = ["core"]
files = { "harnesses/claude/CLAUDE.md" = ".claude/CLAUDE.md" }

[skill_sets]
core = ["core"]
`)
	res, err := m.Resolve(Select{Harnesses: []string{"claude"}})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	out, err := res.Apply(home, ModeLink, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if len(out.SkippedHarnesses) != 0 {
		t.Errorf("skipped a present harness: %v", out.SkippedHarnesses)
	}
	if _, err := os.Lstat(filepath.Join(home, ".claude", "CLAUDE.md")); err != nil {
		t.Errorf("present harness not linked: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(home, ".claude", "skills", "core")); err != nil {
		t.Errorf("present harness skills not linked: %v", err)
	}
}

func TestOnlyIfExistsIgnoresGateInCopyMode(t *testing.T) {
	root := newTree(t, map[string]string{
		"harnesses/gemini/GEMINI.md": "# gemini\n",
	})
	m := writeManifest(t, root, `
version = 1

[harnesses.gemini]
only_if_exists = ".gemini"
files = { "harnesses/gemini/GEMINI.md" = ".gemini/GEMINI.md" }
`)
	res, err := m.Resolve(Select{Harnesses: []string{"gemini"}})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	home := t.TempDir() // empty, no .gemini on purpose
	out, err := res.Apply(home, ModeCopy, ApplyOptions{})
	if err != nil {
		t.Fatalf("copy Apply: %v", err)
	}
	if len(out.SkippedHarnesses) != 0 {
		t.Errorf("copy mode honoured only_if_exists: %v", out.SkippedHarnesses)
	}
	if _, err := os.Lstat(filepath.Join(home, ".gemini", "GEMINI.md")); err != nil {
		t.Errorf("copy mode skipped a gated harness: %v", err)
	}
}

func TestOnlyIfExistsDropsEveryHarnessContribution(t *testing.T) {
	root := newTree(t, map[string]string{
		"harnesses/hermes/config.json": `{"a":1}`,
		"harnesses/hermes/extra.json":  `{"b":2}`,
		"harnesses/hermes/HERMES.md":   "# hermes\n",
	})
	m := writeManifest(t, root, `
version = 1

[harnesses.hermes]
only_if_exists = ".hermes"
tools = { "npm:hermes" = "1" }
files = { "harnesses/hermes/HERMES.md" = ".hermes/HERMES.md" }

[[harnesses.hermes.compose]]
dest = ".hermes/config.json"
preserve_existing = true
sources = ["harnesses/hermes/config.json"]
union = ["list"]

[[harnesses.hermes.compose]]
dest = ".hermes/extra.json"
sources = ["harnesses/hermes/extra.json"]
`)
	res, err := m.Resolve(Select{Harnesses: []string{"hermes"}})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	view, err := res.Plan(t.TempDir(), ModeLink)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if len(view.Links) != 0 {
		t.Errorf("gated harness leaked links: %+v", view.Links)
	}
	if len(view.Composed) != 0 {
		t.Errorf("gated harness leaked composed targets: %+v", view.Composed)
	}
	if len(view.SkippedHarnesses) != 1 || view.SkippedHarnesses[0] != "hermes" {
		t.Errorf("SkippedHarnesses = %v", view.SkippedHarnesses)
	}
}

func TestOnlyIfExistsPreservesOtherLayersComposeContribution(t *testing.T) {
	root := newTree(t, map[string]string{
		"shared.json": `{"shared":true}`,
		"hermes.json": `{"hermes":true}`,
	})
	m := writeManifest(t, root, `
version = 1

[[shared.compose]]
dest = ".config/agents.json"
sources = ["shared.json"]

[harnesses.hermes]
only_if_exists = ".hermes"

[[harnesses.hermes.compose]]
dest = ".config/agents.json"
sources = ["hermes.json"]
`)
	res, err := m.Resolve(Select{Harnesses: []string{"hermes"}})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	home := t.TempDir()
	if _, err := res.Apply(home, ModeLink, ApplyOptions{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	data := string(mustRead(t, filepath.Join(home, ".config", "agents.json")))
	if !strings.Contains(data, "shared") {
		t.Errorf("shared compose contribution was dropped:\n%s", data)
	}
	if strings.Contains(data, "hermes") {
		t.Errorf("gated harness compose contribution leaked:\n%s", data)
	}
}

func TestOnlyIfExistsValidationRejectsEscape(t *testing.T) {
	if _, err := Parse([]byte(`
version = 1

[harnesses.claude]
only_if_exists = "../.claude"
`), ""); err == nil {
		t.Fatal("Parse accepted an escaping only_if_exists path")
	}
}

func TestCheckTargetHonoursOnlyIfExists(t *testing.T) {
	root := newTree(t, map[string]string{
		"harnesses/claude/CLAUDE.md": "# claude\n",
	})
	m := writeManifest(t, root, `
version = 1

[harnesses.claude]
only_if_exists = ".claude"
files = { "harnesses/claude/CLAUDE.md" = ".claude/CLAUDE.md" }
`)
	home := t.TempDir()
	if findings := Check(m, CheckOptions{Harnesses: []string{"claude"}, TargetHome: home}); len(findings) != 0 {
		t.Fatalf("findings = %v, want none for a skipped harness", findings)
	}
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	findings := Check(m, CheckOptions{Harnesses: []string{"claude"}, TargetHome: home})
	if len(findings) == 0 {
		t.Fatal("Check reported nothing for a present harness that is not installed")
	}
}

// mustEval resolves symlinks so a macOS /var -> /private/var temp path compares
// equal to the path the child process reports.
func mustEval(t *testing.T, p string) string {
	t.Helper()
	out, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatalf("EvalSymlinks %s: %v", p, err)
	}
	return out
}

func TestWorkstationPostInstallSymlinkEscapeFailsClosed(t *testing.T) {
	root := newTree(t, map[string]string{"placeholder": "x"})
	outside := t.TempDir()
	evil := filepath.Join(outside, "evil.sh")
	if err := os.WriteFile(evil, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(evil, filepath.Join(root, "hook.sh")); err != nil {
		t.Fatal(err)
	}
	m := writeManifest(t, root, `
version = 1

[workstation]
post_install = ["hook.sh"]
`)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if _, err := res.Apply(t.TempDir(), ModeLink, ApplyOptions{}); err == nil || !strings.Contains(err.Error(), "outside the botfiles root") {
		t.Fatalf("Apply error = %v, want a symlink-escape refusal", err)
	}
}
