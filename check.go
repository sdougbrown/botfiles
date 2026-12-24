package botfiles

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// CheckFinding is one problem (or note) that Check reports.
type CheckFinding struct {
	// Level is "error" or "warning".
	Level string
	// Where names the manifest entry, state file, or destination at fault.
	Where string
	// Message is the human-readable explanation.
	Message string
}

func (f CheckFinding) String() string {
	return fmt.Sprintf("%-7s %s: %s", f.Level, f.Where, f.Message)
}

// CheckOptions tunes a Check run.
type CheckOptions struct {
	// Harnesses, Variant, Variants, and SkillSetsOverride drive the resolution
	// that is checked. When Harnesses is empty, every declared harness is
	// checked in declared-name order.
	Harnesses         []string
	Variant           string
	Variants          []string
	SkillSetsOverride []string
	// TargetHome, when set, adds installed-link and stale-skill findings.
	TargetHome string
	// State, when set, adds findings about a persisted workstation selection.
	State *State
}

// Check validates a manifest against the filesystem: skill sets, missing skill
// directories, source existence, and (with a target home) installed links. It
// returns findings sorted by level then location; an empty slice means the
// manifest is consistent.
func Check(m *Manifest, opts CheckOptions) []CheckFinding {
	findings := []CheckFinding{}
	add := func(level, where, format string, args ...any) {
		findings = append(findings, CheckFinding{Level: level, Where: where, Message: fmt.Sprintf(format, args...)})
	}

	if m == nil {
		add("error", "manifest", "no manifest loaded")
		return sortFindings(findings)
	}

	for _, name := range m.SkillSourceNames() {
		if _, _, err := m.skillSourceRoot(name); err != nil {
			add("error", "skill_sources."+name, "%v", err)
		}
	}

	for _, name := range m.SkillSetNames() {
		if err := m.checkSkillSet(name); err != nil {
			add("error", "skill_sets."+name, "%v", err)
		}
	}

	harnesses := opts.Harnesses
	if len(harnesses) == 0 {
		harnesses = m.HarnessNames()
	}
	sel := Select{Harnesses: harnesses, Variant: opts.Variant, Variants: opts.Variants, SkillSetsOverride: opts.SkillSetsOverride}
	r, err := m.Resolve(sel)
	if err != nil {
		add("error", "resolve", "%v", err)
		return sortFindings(findings)
	}

	view := r
	targetHome := ""
	if opts.TargetHome != "" {
		home, err := filepath.Abs(opts.TargetHome)
		if err != nil {
			add("error", "target", "%v", err)
		} else {
			// Verify the same gated view an install would land here.
			filtered, ferr := r.Plan(home, ModeLink)
			if ferr != nil {
				add("error", "target", "%v", ferr)
			} else {
				view = &Resolved{Manifest: r.Manifest, Links: filtered.Links, Composed: filtered.Composed, SkillsDirs: filtered.SkillsDirs}
				targetHome = home
			}
		}
	}

	for _, link := range view.Links {
		if _, err := os.Stat(link.Source); err != nil {
			add("error", link.Dest, "source %s: %v", link.Source, err)
		}
	}
	for _, c := range view.Composed {
		for _, src := range c.Sources {
			if err := requireRegularFile(src, "compose source"); err != nil {
				add("error", c.Dest, "%v", err)
			}
		}
	}

	if targetHome != "" {
		checkTarget(targetHome, view, add)
	}

	if opts.State != nil {
		for _, v := range opts.State.Variants {
			if _, ok := m.Variants[v]; !ok {
				add("error", "state", "saved variant %q is not declared", v)
			}
		}
		for _, h := range opts.State.Harnesses {
			if _, ok := m.Harnesses[h]; !ok {
				add("error", "state", "saved harness %q is not declared", h)
			}
		}
		for _, ss := range opts.State.SkillSets {
			if _, ok := m.SkillSets[ss]; !ok {
				add("error", "state", "saved skill set %q is not declared", ss)
			}
		}
		if opts.State.Source != "" && m.dir != "" {
			saved, err := filepath.Abs(opts.State.Source)
			if err == nil && saved != m.dir {
				add("warning", "state", "saved source %s differs from manifest directory %s", saved, m.dir)
			}
		}
	}

	return sortFindings(findings)
}

// checkSkillSet expands one set and proves every named skill directory exists.
func (m *Manifest) checkSkillSet(name string) error {
	refs, err := m.expandSkillSetRefs(name, nil)
	if err != nil {
		return err
	}
	if len(refs) == 0 {
		return fmt.Errorf("expands to no skills")
	}
	var missing []string
	for _, ref := range refs {
		if _, _, err := m.skillSourcePath(ref); err != nil {
			if strings.Contains(err.Error(), "has no directory") {
				missing = append(missing, ref.name)
				continue
			}
			return err
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return fmt.Errorf("missing skill directories: %s", strings.Join(missing, ", "))
	}
	return nil
}

func checkTarget(home string, r *Resolved, add func(string, string, string, ...any)) {
	for _, link := range r.Links {
		dest := filepath.Join(home, filepath.FromSlash(link.Dest))
		info, err := os.Lstat(dest)
		if err != nil {
			if os.IsNotExist(err) {
				add("warning", link.Dest, "not installed at %s", dest)
				continue
			}
			add("error", link.Dest, "%v", err)
			continue
		}
		if info.Mode()&os.ModeSymlink == 0 {
			add("warning", link.Dest, "present but not a symlink; botfiles does not manage it")
			continue
		}
		current, err := os.Readlink(dest)
		if err != nil {
			add("error", link.Dest, "read link: %v", err)
			continue
		}
		if filepath.Clean(current) != filepath.Clean(link.Source) {
			add("warning", link.Dest, "points at %s, want %s", current, link.Source)
			continue
		}
		if _, err := os.Stat(dest); err != nil {
			add("error", link.Dest, "dead link to %s", current)
		}
	}
	for _, c := range r.Composed {
		dest := filepath.Join(home, filepath.FromSlash(c.Dest))
		if info, err := os.Lstat(dest); err != nil {
			if os.IsNotExist(err) {
				add("warning", c.Dest, "composed target is missing at %s", dest)
			} else {
				add("error", c.Dest, "%v", err)
			}
		} else if info.Mode()&os.ModeSymlink != 0 {
			add("error", c.Dest, "composed target is a symlink; it must be a real file")
		}
	}
	for _, dir := range r.SkillsDirs {
		keep := map[string]bool{}
		for _, link := range r.Links {
			if link.Kind == KindSkill && link.SkillsDir == dir {
				keep[filepath.Base(filepath.FromSlash(link.Dest))] = true
			}
		}
		target := filepath.Join(home, filepath.FromSlash(dir))
		if info, lerr := os.Lstat(target); lerr == nil && info.Mode()&os.ModeSymlink != 0 {
			add("error", dir, "managed skills directory is a symlink; replace it with a real directory so botfiles can manage per-skill links")
			continue
		}
		entries, err := os.ReadDir(target)
		if err != nil {
			if os.IsNotExist(err) {
				if len(keep) > 0 {
					add("warning", dir, "managed skills directory is missing")
				}
				continue
			}
			add("error", dir, "%v", err)
			continue
		}
		orphans := []string{}
		managedRoots := managedSkillRoots(r.Manifest.root)
		for _, entry := range entries {
			if keep[entry.Name()] || entry.Type()&os.ModeSymlink == 0 {
				continue
			}
			if linkTargetsManagedSkills(managedRoots, target, entry.Name()) {
				orphans = append(orphans, entry.Name())
			}
		}
		if len(orphans) > 0 {
			sort.Strings(orphans)
			add("warning", dir, "stale skill links: %s", strings.Join(orphans, ", "))
		}
	}
}

func sortFindings(findings []CheckFinding) []CheckFinding {
	sort.SliceStable(findings, func(i, j int) bool {
		if findings[i].Level != findings[j].Level {
			return findings[i].Level < findings[j].Level
		}
		if findings[i].Where != findings[j].Where {
			return findings[i].Where < findings[j].Where
		}
		return findings[i].Message < findings[j].Message
	})
	return findings
}

// ParseCommaList flattens repeated comma-separated CLI flag values, dropping
// blanks.
func ParseCommaList(values []string) []string {
	out := []string{}
	for _, value := range values {
		for _, part := range strings.Split(value, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			out = append(out, part)
		}
	}
	return out
}
