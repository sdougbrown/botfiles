package main

import (
	"bytes"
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
	for _, cmd := range cliCommands {
		if !strings.Contains(usage, "botfiles "+cmd.name) {
			t.Errorf("usage missing command %q from cliCommands", cmd.name)
		}
	}
}

func TestBashCompletionFunctionalCases(t *testing.T) {
	bashBin, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}
	script := renderBashCompletion()

	// Exercise split '=' (--source = /root --harnesses = claude,p), --version,
	// and completion shell positional arg without requiring a real botfiles binary.
	harness := script + `
botfiles() {
  if [[ "$1" == "__complete" && "$2" == "--source" && "$3" == "/tmp/my root" && "$4" == "harnesses" ]]; then
    printf '%s\n' claude codex poo
  fi
}

COMP_WORDS=(botfiles install --source = "/tmp/my root" --harnesses = "claude,p")
COMP_CWORD=7
_botfiles_completions
printf 'split=%s\n' "${COMPREPLY[*]}"

COMP_WORDS=(botfiles self-update --version "")
COMP_CWORD=3
_botfiles_completions
printf 'ver=%s\n' "${COMPREPLY[*]}"

COMP_WORDS=(botfiles completion zsh "")
COMP_CWORD=3
_botfiles_completions
printf 'comp3=%s\n' "${COMPREPLY[*]}"
`
	cmd := exec.Command(bashBin, "-c", harness)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("bash harness failed: %v\n%s", err, string(out))
	}
	got := string(out)
	if !strings.Contains(got, "split=claude,poo\n") {
		t.Errorf("split '=' completion failed:\n%s", got)
	}
	if !strings.Contains(got, "ver=\n") {
		t.Errorf("--version should not suggest flag names:\n%s", got)
	}
	if !strings.Contains(got, "comp3=\n") {
		t.Errorf("completion arg 3 should be empty:\n%s", got)
	}
}
