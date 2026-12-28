// Command botfiles installs an agent home from a botfiles.toml manifest.
//
// It is a thin CLI over package botfiles: parse flags, load the manifest,
// resolve a selection, and apply it.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/sdougbrown/botfiles"
)

// version is the CLI version, overridable at build time with
// -ldflags "-X main.version=1.2.3".
var version = "0.2.0"

const usage = `botfiles - install an agent home from botfiles.toml

Usage:
  botfiles install     [flags]      install the selected layers into a target home
  botfiles fetch       [flags]      clone or update declared [skill_sources] repos
  botfiles status      [flags]      print the saved workstation selection
  botfiles check       [flags]      validate the manifest, skills, and installed links
  botfiles tools       [flags]      print the merged mise.toml for a selection
  botfiles self-update [flags]      update the botfiles CLI binary
  botfiles completion  <shell>      generate shell completion script (zsh, bash, fish)
  botfiles version                  print the version

Run "botfiles <command> -h" for the flags of one command.
`

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "botfiles: %v\n", err)
		var exit exitError
		if errors.As(err, &exit) {
			os.Exit(exit.code)
		}
		os.Exit(1)
	}
}

// exitError carries a specific process exit status.
type exitError struct {
	code int
	err  error
}

func (e exitError) Error() string { return e.err.Error() }
func (e exitError) Unwrap() error { return e.err }

func exitf(code int, format string, args ...any) error {
	return exitError{code: code, err: fmt.Errorf(format, args...)}
}

func run(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(stdout, usage)
		return nil
	}
	switch args[0] {
	case "install":
		return runInstall(args[1:], stdout, stderr)
	case "fetch":
		return runFetch(args[1:], stdout, stderr)
	case "status":
		return runStatus(args[1:], stdout)
	case "check":
		return runCheck(args[1:], stdout)
	case "tools":
		return runTools(args[1:], stdout)
	case "self-update":
		return runSelfUpdate(args[1:], stdout, stderr)
	case "completion":
		return runCompletion(args[1:], stdout, stderr)
	case "__complete":
		return runCompleteHelper(args[1:], stdout)
	case "version", "--version", "-v":
		fmt.Fprintf(stdout, "botfiles %s\n", version)
		return nil
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return nil
	}
	return exitf(2, "unknown command %q\n\n%s", args[0], usage)
}

// flagSet builds a flag set that reports errors without exiting.
func flagSet(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

// stringList is a repeatable, comma-splitting flag value.
type stringList struct{ values []string }

func (s *stringList) String() string { return strings.Join(s.values, ",") }

func (s *stringList) Set(v string) error {
	s.values = append(s.values, botfiles.ParseCommaList([]string{v})...)
	return nil
}

func (s *stringList) list() []string { return append([]string(nil), s.values...) }

type installFlags struct {
	source    string
	harnesses stringList
	skillSets stringList
	variant   string
	variants  stringList
	link      bool
	copyMode  bool
	target    string
	stateFile string
	dryRun    bool
	quiet     bool
	noHooks   bool
	// provided records which flags the caller actually passed, so a bare run
	// can fall back to saved state per field.
	provided map[string]bool
}

func (f *installFlags) given(name string) bool { return f.provided[name] }

func newInstallFlagSet(stderr io.Writer) (*flag.FlagSet, *installFlags) {
	f := &installFlags{}
	fs := flagSet("install", stderr)
	fs.StringVar(&f.source, "source", "", "botfiles directory containing botfiles.toml")
	fs.Var(&f.harnesses, "harnesses", "comma-separated harnesses, applied in this order")
	fs.Var(&f.skillSets, "skill-sets", "comma-separated skill sets overriding every layer's list")
	fs.StringVar(&f.variant, "variant", "", "variant to apply last (v1 single-variant form)")
	fs.Var(&f.variants, "variants", "comma-separated variants applied in this order")
	fs.BoolVar(&f.link, "link", false, "symlink into the target home (workstation default)")
	fs.BoolVar(&f.copyMode, "copy", false, "copy into the target home (disposable, stateless)")
	fs.StringVar(&f.target, "target", "", "target home (default: $HOME)")
	fs.StringVar(&f.stateFile, "state-file", "", "workstation state file (default: XDG state dir)")
	fs.BoolVar(&f.dryRun, "dry-run", false, "report actions without writing")
	fs.BoolVar(&f.quiet, "quiet", false, "suppress per-action output")
	fs.BoolVar(&f.noHooks, "no-hooks", false, "skip [workstation] post_install scripts")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: botfiles install [flags]\n\n")
		fs.PrintDefaults()
	}
	return fs, f
}

func parseInstallFlags(args []string, stderr io.Writer) (*installFlags, error) {
	fs, f := newInstallFlagSet(stderr)
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	if fs.NArg() > 0 {
		return nil, exitf(2, "install: unexpected argument %q", fs.Arg(0))
	}
	f.provided = map[string]bool{}
	fs.Visit(func(fl *flag.Flag) { f.provided[fl.Name] = true })
	if f.link && f.copyMode {
		return nil, exitf(2, "install: --link and --copy are mutually exclusive")
	}
	if f.given("variant") && f.given("variants") {
		return nil, exitf(2, "install: --variant and --variants are mutually exclusive")
	}
	return f, nil
}

func runInstall(args []string, stdout, stderr io.Writer) error {
	f, err := parseInstallFlags(args, stderr)
	if err != nil {
		return err
	}
	mode := botfiles.ModeLink
	if f.copyMode {
		mode = botfiles.ModeCopy
	}

	target := expandLeadingTilde(f.target)
	if target == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return fmt.Errorf("install: locate home directory: %w", err)
		}
		target = home
	}
	target, err = filepath.Abs(target)
	if err != nil {
		return fmt.Errorf("install: resolve target %q: %w", target, err)
	}

	statePath := expandLeadingTilde(f.stateFile)
	if mode == botfiles.ModeLink && statePath == "" {
		statePath, err = botfiles.StatePath()
		if err != nil {
			return fmt.Errorf("install: %w", err)
		}
	}

	// Copy mode is stateless: it never reads the workstation state file.
	var saved *botfiles.State
	if mode == botfiles.ModeLink {
		saved, err = botfiles.LoadState(statePath)
		if err != nil {
			return fmt.Errorf("install: %w", err)
		}
	}

	source, err := resolveSourceDir(f.source, saved)
	if err != nil {
		return fmt.Errorf("install: %w", err)
	}

	sel := botfiles.Select{
		Harnesses:         f.harnesses.list(),
		Variant:           f.variant,
		Variants:          f.variants.list(),
		SkillSetsOverride: f.skillSets.list(),
	}
	if saved != nil {
		if !f.given("harnesses") {
			sel.Harnesses = append([]string(nil), saved.Harnesses...)
		}
		if !f.given("variant") && !f.given("variants") {
			sel.Variants = append([]string(nil), saved.Variants...)
		}
		if !f.given("skill-sets") {
			sel.SkillSetsOverride = append([]string(nil), saved.SkillSets...)
		}
	}

	m, err := botfiles.Load(source)
	if err != nil {
		return fmt.Errorf("install: %w", err)
	}
	resolved, err := m.Resolve(sel)
	if err != nil {
		return fmt.Errorf("install: %w", err)
	}
	if mode == botfiles.ModeLink && !f.dryRun {
		linked, err := m.LinkLocalSkillSources(resolved.SkillSources...)
		if err != nil {
			return fmt.Errorf("install: %w", err)
		}
		if len(linked) > 0 {
			if !f.quiet {
				for _, name := range linked {
					fmt.Fprintf(stdout, "link .skill-sources/%s (local)\n", name)
				}
			}
			resolved, err = m.Resolve(sel)
			if err != nil {
				if rerr := m.RemoveSkillSourceLinks(linked...); rerr != nil {
					return fmt.Errorf("install: %w (rollback: %v)", err, rerr)
				}
				return fmt.Errorf("install: %w", err)
			}
		}
	}

	opts := botfiles.ApplyOptions{DryRun: f.dryRun, SkipHooks: f.noHooks}
	if !f.quiet {
		opts.Logf = func(format string, args ...any) {
			fmt.Fprintf(stdout, format+"\n", args...)
		}
	}
	result, err := resolved.Apply(target, mode, opts)
	if err != nil {
		return fmt.Errorf("install: %w", err)
	}

	if mode == botfiles.ModeLink && !f.dryRun {
		next := &botfiles.State{
			Version:    botfiles.StateVersion,
			Source:     m.Dir(),
			Harnesses:  append([]string(nil), sel.Harnesses...),
			Variants:   append([]string(nil), resolved.Select.Variants...),
			SkillSets:  append([]string(nil), sel.SkillSetsOverride...),
			Mode:       mode.String(),
			TargetHome: target,
		}
		if statePath != "" {
			if err := botfiles.SaveStateAt(statePath, next); err != nil {
				return fmt.Errorf("install: %w", err)
			}
		}
	}

	if f.dryRun {
		fmt.Fprintf(stdout, "dry run: %d link(s), %d composed file(s), %d pruned, %d hook(s)\n",
			len(result.Links), len(result.Composed), len(result.Pruned), result.SkippedHooks)
	} else {
		fmt.Fprintf(stdout, "installed %d link(s), %d composed file(s), pruned %d, ran %d hook(s)\n",
			len(result.Links), len(result.Composed), len(result.Pruned), len(result.Hooks))
	}
	return nil
}

// defaultSource picks the conventional manifest location: ~/.botfiles.
func defaultSource() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locate home directory: %w", err)
	}
	return filepath.Join(home, ".botfiles"), nil
}

// expandLeadingTilde expands "~" and "~/..." against os.UserHomeDir so flags
// passed literally (for example via quotes or shell completion) resolve
// consistently across commands.
func expandLeadingTilde(p string) string {
	if p == "" {
		return ""
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if p == "~" {
				return home
			}
			return filepath.Join(home, filepath.FromSlash(strings.TrimPrefix(p, "~/")))
		}
	}
	return p
}

// resolveSourceDir resolves the manifest directory from an explicit flag, a
// loaded workstation state, or the default ~/.botfiles path.
func resolveSourceDir(explicit string, saved *botfiles.State) (string, error) {
	if explicit != "" {
		return expandLeadingTilde(explicit), nil
	}
	if saved != nil && saved.Source != "" {
		return expandLeadingTilde(saved.Source), nil
	}
	return defaultSource()
}

// resolveSourceFromState resolves the manifest directory by consulting
// stateFile when explicit is empty, then falling back to defaultSource.
func resolveSourceFromState(explicit, stateFile string) (string, error) {
	if explicit != "" {
		return expandLeadingTilde(explicit), nil
	}
	saved, err := botfiles.LoadState(expandLeadingTilde(stateFile))
	if err != nil {
		return "", err
	}
	return resolveSourceDir("", saved)
}

type fetchFlags struct {
	source    string
	stateFile string
	dryRun    bool
	quiet     bool
}

func newFetchFlagSet(stderr io.Writer) (*flag.FlagSet, *fetchFlags) {
	f := &fetchFlags{}
	fs := flagSet("fetch", stderr)
	fs.StringVar(&f.source, "source", "", "botfiles directory containing botfiles.toml")
	fs.StringVar(&f.stateFile, "state-file", "", "workstation state file (default: XDG state dir)")
	fs.BoolVar(&f.dryRun, "dry-run", false, "report actions without cloning or updating")
	fs.BoolVar(&f.quiet, "quiet", false, "suppress per-source output")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: botfiles fetch [flags] [source ...]\n\n")
		fs.PrintDefaults()
	}
	return fs, f
}

func runFetch(args []string, stdout, stderr io.Writer) error {
	fs, f := newFetchFlagSet(stderr)
	if err := fs.Parse(args); err != nil {
		return err
	}
	source, err := resolveSourceFromState(f.source, f.stateFile)
	if err != nil {
		return fmt.Errorf("fetch: %w", err)
	}
	m, err := botfiles.Load(source)
	if err != nil {
		return fmt.Errorf("fetch: %w", err)
	}
	opts := botfiles.FetchOptions{
		Sources: fs.Args(),
		DryRun:  f.dryRun,
	}
	if !f.quiet {
		opts.Logf = func(format string, args ...any) {
			fmt.Fprintf(stdout, format+"\n", args...)
		}
	}
	res, err := m.Fetch(opts)
	if err != nil {
		return fmt.Errorf("fetch: %w", err)
	}
	if len(res.Cloned) == 0 && len(res.Updated) == 0 && len(res.Linked) == 0 && len(res.Skipped) == 0 {
		fmt.Fprintln(stdout, "no skill sources declared")
		return nil
	}
	if f.dryRun {
		fmt.Fprintf(stdout, "dry run: %d clone(s), %d update(s), %d link(s), %d skipped\n",
			len(res.Cloned), len(res.Updated), len(res.Linked), len(res.Skipped))
	} else {
		fmt.Fprintf(stdout, "fetched: %d cloned, %d updated, %d linked, %d skipped\n",
			len(res.Cloned), len(res.Updated), len(res.Linked), len(res.Skipped))
	}
	return nil
}

func newStatusFlagSet(stderr io.Writer) (*flag.FlagSet, *string) {
	stateFile := ""
	fs := flagSet("status", stderr)
	fs.StringVar(&stateFile, "state-file", "", "workstation state file (default: XDG state dir)")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: botfiles status [flags]\n\n")
		fs.PrintDefaults()
	}
	return fs, &stateFile
}

func runStatus(args []string, stdout io.Writer) error {
	fs, stateFilePtr := newStatusFlagSet(os.Stderr)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return exitf(2, "status: unexpected argument %q", fs.Arg(0))
	}
	stateFile := expandLeadingTilde(*stateFilePtr)
	st, err := botfiles.LoadState(stateFile)
	if err != nil {
		return fmt.Errorf("status: %w", err)
	}
	if st == nil {
		path := stateFile
		if path == "" {
			path, err = botfiles.StatePath()
			if err != nil {
				return fmt.Errorf("status: %w", err)
			}
		}
		fmt.Fprintf(stdout, "no saved selection at %s\n", path)
		return nil
	}
	fmt.Fprint(stdout, st.Summary())
	return nil
}

type checkFlags struct {
	source    string
	target    string
	stateFile string
	variant   string
	harnesses stringList
	skillSets stringList
	variants  stringList
}

func newCheckFlagSet(stderr io.Writer) (*flag.FlagSet, *checkFlags) {
	f := &checkFlags{}
	fs := flagSet("check", stderr)
	fs.StringVar(&f.source, "source", "", "botfiles directory containing botfiles.toml")
	fs.StringVar(&f.target, "target", "", "target home to verify installed links in")
	fs.StringVar(&f.stateFile, "state-file", "", "workstation state file to validate")
	fs.StringVar(&f.variant, "variant", "", "variant to check (v1 single-variant form)")
	fs.Var(&f.variants, "variants", "comma-separated variants to check, in order")
	fs.Var(&f.harnesses, "harnesses", "comma-separated harnesses to check (default: all)")
	fs.Var(&f.skillSets, "skill-sets", "comma-separated skill sets overriding every layer's list")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: botfiles check [flags]\n\n")
		fs.PrintDefaults()
	}
	return fs, f
}

func runCheck(args []string, stdout io.Writer) error {
	fs, f := newCheckFlagSet(os.Stderr)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return exitf(2, "check: unexpected argument %q", fs.Arg(0))
	}
	source := expandLeadingTilde(f.source)
	target := expandLeadingTilde(f.target)
	stateFile := expandLeadingTilde(f.stateFile)
	variant := f.variant
	variants := f.variants
	harnesses := f.harnesses
	skillSets := f.skillSets
	if source == "" {
		var err error
		source, err = defaultSource()
		if err != nil {
			return fmt.Errorf("check: %w", err)
		}
	}
	m, err := botfiles.Load(source)
	if err != nil {
		return fmt.Errorf("check: %w", err)
	}
	if len(variants.values) > 0 && variant != "" {
		return exitf(2, "check: --variant and --variants are mutually exclusive")
	}
	opts := botfiles.CheckOptions{
		Harnesses:         harnesses.list(),
		Variant:           variant,
		Variants:          variants.list(),
		SkillSetsOverride: skillSets.list(),
		TargetHome:        target,
	}
	// Validate the saved workstation selection too, and inherit omitted
	// selectors when checking the saved target home so `botfiles check --target $HOME`
	// checks what was actually installed.
	var st *botfiles.State
	if stateFile != "" || target == "" {
		loaded, err := botfiles.LoadState(stateFile)
		if err != nil {
			return fmt.Errorf("check: %w", err)
		}
		st = loaded
		opts.State = st
	} else if loaded, err := botfiles.LoadState(""); err == nil && loaded != nil && loaded.TargetHome != "" {
		if absTarget, aerr := filepath.Abs(target); aerr == nil && filepath.Clean(absTarget) == filepath.Clean(loaded.TargetHome) {
			st = loaded
			opts.State = st
		}
	}
	if target != "" && st != nil {
		if len(opts.Harnesses) == 0 && len(st.Harnesses) > 0 {
			opts.Harnesses = append([]string(nil), st.Harnesses...)
		}
		if opts.Variant == "" && len(opts.Variants) == 0 && len(st.Variants) > 0 {
			opts.Variants = append([]string(nil), st.Variants...)
		}
		if len(opts.SkillSetsOverride) == 0 && len(st.SkillSets) > 0 {
			opts.SkillSetsOverride = append([]string(nil), st.SkillSets...)
		}
	}
	findings := botfiles.Check(m, opts)
	errorCount := 0
	for _, finding := range findings {
		fmt.Fprintln(stdout, finding.String())
		if finding.Level == "error" {
			errorCount++
		}
	}
	if errorCount > 0 {
		return exitf(1, "check: %d error(s), %d finding(s)", errorCount, len(findings))
	}
	if len(findings) == 0 {
		fmt.Fprintln(stdout, "manifest is consistent")
	}
	return nil
}

type toolsFlags struct {
	source    string
	variant   string
	harnesses stringList
	variants  stringList
}

func newToolsFlagSet(stderr io.Writer) (*flag.FlagSet, *toolsFlags) {
	f := &toolsFlags{}
	fs := flagSet("tools", stderr)
	fs.StringVar(&f.source, "source", "", "botfiles directory containing botfiles.toml")
	fs.StringVar(&f.variant, "variant", "", "variant whose tools to merge (v1 single-variant form)")
	fs.Var(&f.variants, "variants", "comma-separated variants whose tools to merge, in order")
	fs.Var(&f.harnesses, "harnesses", "comma-separated harnesses whose tools to merge")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: botfiles tools [flags]\n\n")
		fs.PrintDefaults()
	}
	return fs, f
}

func runTools(args []string, stdout io.Writer) error {
	fs, f := newToolsFlagSet(os.Stderr)
	if err := fs.Parse(args); err != nil {
		return err
	}
	source := expandLeadingTilde(f.source)
	variant := f.variant
	variants := f.variants
	harnesses := f.harnesses
	if fs.NArg() > 0 {
		return exitf(2, "tools: unexpected argument %q", fs.Arg(0))
	}
	if len(variants.values) > 0 && variant != "" {
		return exitf(2, "tools: --variant and --variants are mutually exclusive")
	}
	if source == "" {
		var err error
		source, err = defaultSource()
		if err != nil {
			return fmt.Errorf("tools: %w", err)
		}
	}
	m, err := botfiles.Load(source)
	if err != nil {
		return fmt.Errorf("tools: %w", err)
	}
	resolved, err := m.Resolve(botfiles.Select{Harnesses: harnesses.list(), Variant: variant, Variants: variants.list()})
	if err != nil {
		return fmt.Errorf("tools: %w", err)
	}
	out := resolved.MiseTOML()
	if out == nil {
		fmt.Fprintln(stdout, "[tools]")
		return nil
	}
	_, err = stdout.Write(out)
	return err
}
