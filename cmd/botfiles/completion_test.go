package main

import (
	"bytes"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLICompletionGenerators(t *testing.T) {
	for _, shell := range []string{"zsh", "bash", "fish"} {
		t.Run(shell, func(t *testing.T) {
			stdout, _, err := runCLI(t, "completion", shell)
			if err != nil {
				t.Fatalf("completion %s: %v", shell, err)
			}
			for _, cmd := range cliCommands {
				if !strings.Contains(stdout, cmd.name) {
					t.Errorf("%s completion missing command %q", shell, cmd.name)
				}
			}
			// Syntax-check generated shell scripts when the shell is installed.
			if shell == "bash" {
				if bin, err := exec.LookPath("bash"); err == nil {
					cmd := exec.Command(bin, "-n")
					cmd.Stdin = strings.NewReader(stdout)
					if out, err := cmd.CombinedOutput(); err != nil {
						t.Fatalf("bash -n failed: %v\n%s", err, string(out))
					}
				}
			}
			if shell == "zsh" {
				if !strings.HasPrefix(stdout, "#compdef botfiles\n") {
					t.Errorf("zsh completion missing #compdef header")
				}
				if strings.Contains(stdout, `\[skill_sources\]`) {
					t.Errorf("zsh _describe leaked bracket escapes into command description")
				}
				if bin, err := exec.LookPath("zsh"); err == nil {
					cmd := exec.Command(bin, "-n")
					cmd.Stdin = strings.NewReader(stdout)
					if out, err := cmd.CombinedOutput(); err != nil {
						t.Fatalf("zsh -n failed: %v\n%s", err, string(out))
					}
				}
			}
			if shell == "fish" {
				if bin, err := exec.LookPath("fish"); err == nil {
					cmd := exec.Command(bin, "-n")
					cmd.Stdin = strings.NewReader(stdout)
					if out, err := cmd.CombinedOutput(); err != nil {
						t.Fatalf("fish -n failed: %v\n%s", err, string(out))
					}
				}
			}
		})
	}

	// Missing, extra, or unsupported shell names fail with usage error.
	for _, args := range [][]string{
		{"completion"},
		{"completion", "powershell"},
		{"completion", "zsh", "extra"},
	} {
		if _, _, err := runCLI(t, args...); err == nil {
			t.Errorf("runCLI(%v) succeeded, want error", args)
		}
	}
}

func TestCLICompleteHelperDynamicValues(t *testing.T) {
	root := cliFixture(t)
	manifest := cliManifest + `
[skill_sources.umpire]
repo = "github:umpire-tools/umpire-skills"
ref = "main"
`
	if err := os.WriteFile(filepath.Join(root, "botfiles.toml"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := map[string]string{
		"harnesses":     "claude\npoo\n",
		"variants":      "work\n",
		"skill-sets":    "core\nreview\n",
		"skill-sources": "umpire\n",
	}
	for kind, want := range cases {
		stdout, _, err := runCLI(t, "__complete", "--source", root, kind)
		if err != nil {
			t.Fatalf("__complete %s: %v", kind, err)
		}
		if stdout != want {
			t.Errorf("__complete %s = %q, want %q", kind, stdout, want)
		}
	}

	// Saved workstation state supplies --source when omitted.
	stateFile := filepath.Join(t.TempDir(), "state.json")
	if _, _, err := runCLI(t, "install", "--source", root, "--harnesses", "poo",
		"--target", t.TempDir(), "--state-file", stateFile); err != nil {
		t.Fatalf("install: %v", err)
	}
	stdout, _, err := runCLI(t, "__complete", "--state-file", stateFile, "skill-sources")
	if err != nil || stdout != "umpire\n" {
		t.Fatalf("__complete via state = (%q, %v), want umpire", stdout, err)
	}

	// Leading "~" and "~/..." expand consistently in __complete and install.
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	tildeSub := filepath.Join(fakeHome, "root")
	for _, dir := range []string{fakeHome, tildeSub} {
		if err := os.MkdirAll(filepath.Join(dir, "rules"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "rules", "AGENTS.md"), []byte("# a\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, "skills", "core"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "skills", "core", "SKILL.md"), []byte("c\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "botfiles.toml"), []byte(cliManifest), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if out, _, err := runCLI(t, "__complete", "--source", "~/root", "harnesses"); err != nil || out != "claude\npoo\n" {
		t.Fatalf("__complete --source ~/root = (%q, %v), want claude/poo", out, err)
	}
	if out, _, err := runCLI(t, "__complete", "--source", "~", "harnesses"); err != nil || out != "claude\npoo\n" {
		t.Fatalf("__complete --source ~ = (%q, %v), want claude/poo", out, err)
	}
	if _, _, err := runCLI(t, "install", "--source", "~/root", "--harnesses", "poo",
		"--copy", "--target", "~/sandbox"); err != nil {
		t.Fatalf("install --source ~/root --target ~/sandbox failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(fakeHome, "sandbox", ".agents", "AGENTS.md")); err != nil {
		t.Fatalf("install --target ~/sandbox did not expand tilde: %v", err)
	}

	// Missing manifest or unknown kind exits cleanly with empty output.
	for _, args := range [][]string{
		{"__complete", "--source", t.TempDir(), "harnesses"},
		{"__complete", "--source", root, "unknown"},
	} {
		var out, errBuf bytes.Buffer
		if err := run(args, &out, &errBuf); err != nil || out.Len() != 0 {
			t.Errorf("run(%v) = (%q, %v), want empty nil", args, out.String(), err)
		}
	}
}

func TestCompletionCommandsMatchUsage(t *testing.T) {
	inCompletion := map[string]bool{}
	for _, cmd := range cliCommands {
		inCompletion[cmd.name] = true
		if !strings.Contains(usage, "botfiles "+cmd.name) {
			t.Errorf("usage missing command %q from cliCommands", cmd.name)
		}
	}
	foundInUsage := 0
	for _, line := range strings.Split(usage, "\n") {
		if !strings.HasPrefix(line, "  botfiles ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		foundInUsage++
		name := fields[1]
		if !inCompletion[name] {
			t.Errorf("cliCommands missing command %q listed in usage", name)
		}
	}
	if foundInUsage != len(cliCommands) {
		t.Errorf("parsed %d commands from usage, want %d", foundInUsage, len(cliCommands))
	}
}

func TestCompletionFlagsMatchFlagSets(t *testing.T) {
	usedHints := map[string]bool{}
	for _, cmd := range cliCommands {
		fs := commandFlagSet(cmd.name)
		if fs == nil {
			if len(cmd.flags) != 0 {
				t.Errorf("command %q has completion flags but no FlagSet", cmd.name)
			}
			continue
		}
		got := map[string]string{}
		for _, fl := range cmd.flags {
			got[fl.name] = fl.desc
			if _, ok := flagCompletionHints[fl.name]; ok {
				usedHints[fl.name] = true
			}
		}
		count := 0
		fs.VisitAll(func(fl *flag.Flag) {
			count++
			desc, ok := got[fl.Name]
			if !ok {
				t.Errorf("command %q missing completion flag --%s", cmd.name, fl.Name)
				return
			}
			if desc != fl.Usage {
				t.Errorf("command %q flag --%s desc = %q, want %q", cmd.name, fl.Name, desc, fl.Usage)
			}
		})
		if len(cmd.flags) != count {
			t.Errorf("command %q completion flags len = %d, FlagSet has %d", cmd.name, len(cmd.flags), count)
		}
	}
	bashScript := renderBashCompletion()
	for name := range flagCompletionHints {
		if !usedHints[name] {
			t.Errorf("stale flagCompletionHints entry %q matches no command flag", name)
		}
		if !strings.Contains(bashScript, "    --"+name+")\n") {
			t.Errorf("bash completion missing value branch for hinted flag --%s", name)
		}
	}
}

func TestCompletionForwardsAllCompleteFlags(t *testing.T) {
	flags := completeForwardFlags()
	if len(flags) == 0 {
		t.Fatal("completeForwardFlags returned empty")
	}
	shells := []struct {
		name   string
		script string
		marker func(flagName string) string
	}{
		{"zsh", renderZshCompletion(), func(n string) string { return `opt_args[--` + n + `]` }},
		{"bash", renderBashCompletion(), func(n string) string { return `fwd_args+=(--` + n + ` ` }},
		{"fish", renderFishCompletion(), func(n string) string { return `set -a args --` + n + ` ` }},
	}
	for _, s := range shells {
		for _, name := range flags {
			if !strings.Contains(s.script, s.marker(name)) {
				t.Errorf("%s completion does not forward __complete flag --%s", s.name, name)
			}
		}
	}

	// Exercise the zsh forwarding helper directly when zsh is installed.
	if zshBin, err := exec.LookPath("zsh"); err == nil {
		// Strip the compdef footer so we can invoke _botfiles_complete_dynamic directly.
		zshScript := renderZshCompletion()
		if idx := strings.Index(zshScript, "\nif [[ \"${funcstack[1]:-}\""); idx >= 0 {
			zshScript = zshScript[:idx]
		}
		callLog := filepath.Join(t.TempDir(), "calls.txt")
		harness := zshScript + `
typeset -A opt_args
opt_args=('--source' '"/tmp/my root"' '--state-file' '/tmp/s.json')
botfiles() {
  printf '%s\n' "$@" >> "` + callLog + `"
  printf 'claude\npoo\n'
}
compadd() {
  shift
  printf 'ADDED:%s\n' "$*"
}
_botfiles_complete_dynamic harnesses 0
`
		cmd := exec.Command(zshBin, "-c", harness)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("zsh forwarding harness failed: %v\n%s", err, string(out))
		}
		got := string(out)
		logged, err := os.ReadFile(callLog)
		if err != nil {
			t.Fatalf("read zsh call log: %v", err)
		}
		wantArgs := "__complete\n--source\n/tmp/my root\n--state-file\n/tmp/s.json\nharnesses\n"
		if string(logged) != wantArgs {
			t.Errorf("zsh forwarded argv:\n%q\nwant:\n%q", string(logged), wantArgs)
		}
		if !strings.Contains(got, "ADDED:claude poo\n") {
			t.Errorf("zsh did not pass candidates to compadd:\n%s", got)
		}
	}
}

func TestBashCompletionFunctionalCases(t *testing.T) {
	bashBin, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}
	script := renderBashCompletion()

	tmpDir := t.TempDir()
	subDir := filepath.Join(tmpDir, "my target")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(tmpDir, "state file.json")
	if err := os.WriteFile(statePath, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}

	harness := script + `
botfiles() {
  if [[ "$1" != "__complete" ]]; then return 1; fi
  shift
  local src=""
  while [[ $# -gt 1 ]]; do
    if [[ "$1" == "--source" ]]; then
      src="$2"
      shift 2
    elif [[ "$1" == "--state-file" ]]; then
      shift 2
    else
      shift
    fi
  done
  case "$1" in
    harnesses)
      [[ "$src" == "/tmp/my root" ]] && printf '%s\n' claude codex poo
      ;;
    variants)
      printf '%s\n' hybrid work
      ;;
    skill-sets)
      printf '%s\n' core review umpire
      ;;
    skill-sources)
      printf '%s\n' umpire
      ;;
  esac
}

# 1. Top-level command completion (COMP_CWORD=1)
COMP_WORDS=(botfiles "")
COMP_CWORD=1
_botfiles_completions
printf 'cmds=%s\n' "${COMPREPLY[*]}"

# 2. completion shell enum (COMP_CWORD=2) and arg 3 negative
COMP_WORDS=(botfiles completion "")
COMP_CWORD=2
_botfiles_completions
printf 'comp2=%s\n' "${COMPREPLY[*]}"

COMP_WORDS=(botfiles completion zsh "")
COMP_CWORD=3
_botfiles_completions
printf 'comp3=%s\n' "${COMPREPLY[*]}"

# 3. Split '=' (--source = /root --harnesses = claude,p)
COMP_WORDS=(botfiles install --source = "/tmp/my root" --harnesses = "claude,p")
COMP_CWORD=7
_botfiles_completions
printf 'split=%s\n' "${COMPREPLY[*]}"

# 4. Single-token --flag=val (--source=/root --harnesses=claude,p)
COMP_WORDS=(botfiles install "--source=/tmp/my root" "--harnesses=claude,p")
COMP_CWORD=3
_botfiles_completions
printf 'unsplit=%s\n' "${COMPREPLY[*]}"

# 5. Non-comma --variant and comma --skill-sets
COMP_WORDS=(botfiles install --variant "w")
COMP_CWORD=3
_botfiles_completions
printf 'variant=%s\n' "${COMPREPLY[*]}"

COMP_WORDS=(botfiles install --skill-sets "core,u")
COMP_CWORD=3
_botfiles_completions
printf 'skillsets=%s\n' "${COMPREPLY[*]}"

# 6. Path completions (--target dir and --state-file file, with spaces)
COMP_WORDS=(botfiles install --target "` + tmpDir + `/my")
COMP_CWORD=3
_botfiles_completions
printf 'target=%s\n' "${COMPREPLY[0]}"

COMP_WORDS=(botfiles status --state-file "` + tmpDir + `/state")
COMP_CWORD=3
_botfiles_completions
printf 'statefile=%s\n' "${COMPREPLY[0]}"

# 7. fetch positional skill-sources completion
COMP_WORDS=(botfiles fetch "")
COMP_CWORD=2
_botfiles_completions
printf 'fetcharg=%s\n' "${COMPREPLY[*]}"

# 8. self-update --version yields empty (no flag suggestions)
COMP_WORDS=(botfiles self-update --version "")
COMP_CWORD=3
_botfiles_completions
printf 'ver=%s\n' "${COMPREPLY[*]}"
`
	cmd := exec.Command(bashBin, "-c", harness)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("bash harness failed: %v\n%s", err, string(out))
	}
	got := string(out)
	for _, want := range []string{
		"cmds=install fetch status check tools self-update completion version\n",
		"comp2=zsh bash fish\n",
		"comp3=\n",
		"split=claude,poo\n",
		"unsplit=--harnesses=claude,poo\n",
		"variant=work\n",
		"skillsets=core,umpire\n",
		"target=" + subDir + "\n",
		"statefile=" + statePath + "\n",
		"fetcharg=umpire\n",
		"ver=\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("bash completion output missing %q:\n%s", want, got)
		}
	}
}
