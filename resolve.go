package botfiles

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// Select names the layers to resolve on top of [shared].
type Select struct {
	// Harnesses are applied in caller order after [shared]. Every name must
	// be declared in [harnesses.<name>].
	Harnesses []string
	// Variant, when set, is applied last and may override any destination or
	// add compose sources to an existing target.
	Variant string
	// SkillSetsOverride, when non-empty, replaces every declared skill-set
	// list (shared, each selected harness, and variant additions) with this
	// one list. It is how Paddock narrows a disposable home to one task.
	SkillSetsOverride []string
}

// Kind distinguishes what one resolved link installs.
type Kind int

const (
	// KindFile is a single file.
	KindFile Kind = iota
	// KindDir is a whole directory tree.
	KindDir
	// KindSkill is one skill directory inside a managed skills_dir.
	KindSkill
)

func (k Kind) String() string {
	switch k {
	case KindFile:
		return "file"
	case KindDir:
		return "dir"
	case KindSkill:
		return "skill"
	}
	return "unknown"
}

// Link maps one home-relative destination to one source inside the botfiles root.
type Link struct {
	// Dest is a clean, home-relative destination path.
	Dest string
	// Source is the absolute source path inside the botfiles root.
	Source string
	// Kind says whether Source is a file, a directory, or a skill directory.
	Kind Kind
	// SkillsDir, for KindSkill, is the home-relative managed skills directory.
	SkillsDir string
	// Label names the manifest entry that produced the link, for diagnostics.
	Label string
}

// Compose is one resolved JSON composition target.
type Compose struct {
	// Dest is a clean, home-relative destination path.
	Dest string
	// PreserveExisting loads the current target as the lowest layer in link mode.
	PreserveExisting bool
	// Sources are absolute source paths, applied in order.
	Sources []string
	// LocalOverlay is an optional absolute host-only overlay path.
	LocalOverlay string
	// Union lists dotted paths whose string slices are unioned instead of replaced.
	Union []string
	// Label names the manifest entries that produced this target.
	Label string
}

// Resolved is a fully expanded install plan. Applying it never reads the
// manifest again.
type Resolved struct {
	Manifest *Manifest
	Select   Select
	// Links are sorted by destination.
	Links []Link
	// Composed are sorted by destination.
	Composed []Compose
	// SkillsDirs are the managed home-relative skill directories, sorted.
	SkillsDirs []string
	// Tools merges [tools], the harness tools, and the variant tools.
	Tools map[string]string
}

type layer struct {
	label    string
	files    map[string]string
	dirs     map[string]string
	compose  []ComposeSpec
	skillsFn func() (skillsDir string, sets []string, ok bool)
}

// Resolve expands the manifest for one selection into a concrete install plan.
func (m *Manifest) Resolve(sel Select) (*Resolved, error) {
	if m.dir == "" {
		return nil, errors.New("botfiles: manifest has no directory; load it with Load to resolve")
	}
	if err := m.checkSelection(sel); err != nil {
		return nil, err
	}

	layers := make([]layer, 0, len(sel.Harnesses)+2)
	layers = append(layers, layer{
		label:   "shared",
		files:   m.Shared.Files,
		dirs:    m.Shared.Dirs,
		compose: m.Shared.Compose,
		skillsFn: func() (string, []string, bool) {
			return m.Shared.SkillsDir, m.effectiveSkillSets(m.Shared, sel), m.Shared.SkillsDir != ""
		},
	})
	for _, name := range sel.Harnesses {
		h := m.Harnesses[name]
		layers = append(layers, layer{
			label:   "harnesses." + name,
			files:   h.Files,
			dirs:    h.Dirs,
			compose: h.Compose,
			skillsFn: func() (string, []string, bool) {
				return h.SkillsDir, m.effectiveSkillSets(h.Layer, sel), h.SkillsDir != ""
			},
		})
	}
	if sel.Variant != "" {
		v := m.Variants[sel.Variant]
		layers = append(layers, layer{
			label:   "variants." + sel.Variant,
			files:   v.Files,
			dirs:    v.Dirs,
			compose: v.Compose,
		})
	}

	res := &Resolved{
		Manifest: m,
		Select:   Select{Harnesses: append([]string(nil), sel.Harnesses...), Variant: sel.Variant, SkillSetsOverride: append([]string(nil), sel.SkillSetsOverride...)},
		Tools:    map[string]string{},
	}

	links := map[string]Link{}
	compose := map[string]*Compose{}
	skillsDirs := map[string]bool{}

	setLink := func(l Link) {
		links[l.Dest] = l
	}

	for _, lay := range layers {
		for _, src := range sortedKeys(lay.files) {
			dest := lay.files[src]
			abs, err := m.sourcePath(src)
			if err != nil {
				return nil, fmt.Errorf("%s: files[%q]: %w", lay.label, src, err)
			}
			info, err := os.Stat(abs)
			if err != nil {
				return nil, fmt.Errorf("%s: files[%q]: %w", lay.label, src, err)
			}
			if info.IsDir() {
				return nil, fmt.Errorf("%s: files[%q] is a directory; map it under dirs", lay.label, src)
			}
			setLink(Link{Dest: dest, Source: abs, Kind: KindFile, Label: lay.label})
		}
		for _, src := range sortedKeys(lay.dirs) {
			dest := lay.dirs[src]
			abs, err := m.sourcePath(src)
			if err != nil {
				return nil, fmt.Errorf("%s: dirs[%q]: %w", lay.label, src, err)
			}
			info, err := os.Stat(abs)
			if err != nil {
				return nil, fmt.Errorf("%s: dirs[%q]: %w", lay.label, src, err)
			}
			if !info.IsDir() {
				return nil, fmt.Errorf("%s: dirs[%q] is not a directory; map it under files", lay.label, src)
			}
			setLink(Link{Dest: dest, Source: abs, Kind: KindDir, Label: lay.label})
		}
		for _, spec := range lay.compose {
			absSources := make([]string, 0, len(spec.Sources))
			for _, src := range spec.Sources {
				abs, err := m.sourcePath(src)
				if err != nil {
					return nil, fmt.Errorf("%s: compose[%q].sources: %w", lay.label, spec.Dest, err)
				}
				if err := requireRegularFile(abs, "compose source"); err != nil {
					return nil, fmt.Errorf("%s: compose[%q].sources: %w", lay.label, spec.Dest, err)
				}
				absSources = append(absSources, abs)
			}
			overlay := ""
			if spec.LocalOverlay != "" {
				abs, err := m.sourcePath(spec.LocalOverlay)
				switch {
				case err == nil:
					overlay = abs
				case errors.Is(err, os.ErrNotExist):
					// A gitignored host overlay that is not present is a clean
					// skip; the rest of the compose target still builds.
				default:
					return nil, fmt.Errorf("%s: compose[%q].local_overlay: %w", lay.label, spec.Dest, err)
				}
			}
			existing, ok := compose[spec.Dest]
			if !ok {
				existing = &Compose{Dest: spec.Dest, Label: lay.label}
				compose[spec.Dest] = existing
			}
			existing.PreserveExisting = existing.PreserveExisting || spec.PreserveExisting
			existing.Sources = append(existing.Sources, absSources...)
			if overlay != "" {
				existing.LocalOverlay = overlay
			}
			if existing.Label != lay.label {
				existing.Label = existing.Label + ", " + lay.label
			}
			existing.Union = unionStrings(existing.Union, spec.Union)
		}
		if lay.skillsFn == nil {
			continue
		}
		skillsDir, sets, ok := lay.skillsFn()
		if !ok {
			continue
		}
		if skillsDir == "" {
			// A layer without its own skills directory installs no skills; the
			// shared tree already covers harnesses that read ~/.agents/skills.
			continue
		}
		if err := validateDestPath(skillsDir); err != nil {
			return nil, fmt.Errorf("%s: skills_dir: %w", lay.label, err)
		}
		skillsDirs[skillsDir] = true
		if len(sets) == 0 {
			continue
		}
		names, err := m.expandSkillSets(sets, nil)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", lay.label, err)
		}
		for _, name := range names {
			abs, err := m.skillSource(name)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", lay.label, err)
			}
			dest := path.Join(skillsDir, name)
			if prev, ok := links[dest]; ok && prev.Kind != KindSkill {
				return nil, fmt.Errorf("%s: skill %q wants destination %q already mapped by %s", lay.label, name, dest, prev.Label)
			}
			setLink(Link{Dest: dest, Source: abs, Kind: KindSkill, SkillsDir: skillsDir, Label: lay.label})
		}
	}

	if err := checkDestConflicts(links, compose); err != nil {
		return nil, err
	}

	for _, dest := range sortedKeys(links) {
		res.Links = append(res.Links, links[dest])
	}
	for _, dest := range sortedKeys(compose) {
		c := *compose[dest]
		c.Sources = dedupeStrings(c.Sources)
		res.Composed = append(res.Composed, c)
	}
	res.SkillsDirs = sortedKeys(skillsDirs)

	tools := map[string]string{}
	for k, v := range m.Tools {
		tools[k] = v
	}
	for _, name := range sel.Harnesses {
		for k, v := range m.Harnesses[name].Tools {
			tools[k] = v
		}
	}
	if sel.Variant != "" {
		for k, v := range m.Variants[sel.Variant].Tools {
			tools[k] = v
		}
	}
	if len(tools) > 0 {
		res.Tools = tools
	}
	return res, nil
}

func (m *Manifest) checkSelection(sel Select) error {
	seen := map[string]bool{}
	for _, name := range sel.Harnesses {
		if _, ok := m.Harnesses[name]; !ok {
			return fmt.Errorf("botfiles: unknown harness %q (declared: %s)", name, strings.Join(m.HarnessNames(), ", "))
		}
		if seen[name] {
			return fmt.Errorf("botfiles: harness %q selected more than once", name)
		}
		seen[name] = true
	}
	if sel.Variant != "" {
		if _, ok := m.Variants[sel.Variant]; !ok {
			return fmt.Errorf("botfiles: unknown variant %q (declared: %s)", sel.Variant, strings.Join(m.VariantNames(), ", "))
		}
	}
	for _, name := range sel.SkillSetsOverride {
		if _, ok := m.SkillSets[name]; !ok {
			return fmt.Errorf("botfiles: unknown skill set %q (declared: %s)", name, strings.Join(m.SkillSetNames(), ", "))
		}
	}
	return nil
}

// effectiveSkillSets returns the skill sets one layer installs. An explicit
// override replaces every layer's list; otherwise the variant's
// skill_sets_add extends the list. A layer that manages skills but declares no
// set of its own stays empty rather than inheriting the variant's additions.
func (m *Manifest) effectiveSkillSets(l Layer, sel Select) []string {
	if len(sel.SkillSetsOverride) > 0 {
		return append([]string(nil), sel.SkillSetsOverride...)
	}
	sets := append([]string(nil), l.SkillSets...)
	if len(sets) > 0 && sel.Variant != "" {
		sets = append(sets, m.Variants[sel.Variant].SkillSetsAdd...)
	}
	return dedupeStrings(sets)
}

// sourcePath turns a manifest-relative source into an absolute path and proves
// it stays inside the botfiles root, following symlinks.
func (m *Manifest) sourcePath(rel string) (string, error) {
	if err := validateSourcePath(rel); err != nil {
		return "", err
	}
	abs := filepath.Join(m.root, filepath.FromSlash(rel))
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("%s: %w", rel, err)
	}
	inside, err := isInside(m.root, real)
	if err != nil {
		return "", err
	}
	if !inside {
		return "", fmt.Errorf("%s resolves outside the botfiles root (%s)", rel, real)
	}
	return real, nil
}

func (m *Manifest) skillSource(name string) (string, error) {
	if err := validateSkillRef(name); err != nil {
		return "", err
	}
	rel := path.Join("skills", name)
	dir := filepath.Join(m.root, "skills", name)
	info, err := os.Stat(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("skill %q has no directory at %s", name, filepath.ToSlash(filepath.Join(m.dir, "skills", name)))
		}
		return "", fmt.Errorf("skill %q: %w", name, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("skill %q: %s is not a directory", name, dir)
	}
	return m.sourcePath(rel)
}

// expandSkillSets resolves a list of set names into skill directory names,
// following @set references and detecting cycles.
func (m *Manifest) expandSkillSets(sets []string, stack []string) ([]string, error) {
	out := make([]string, 0, len(sets))
	seen := map[string]bool{}
	for _, name := range sets {
		names, err := m.expandSkillSet(name, stack)
		if err != nil {
			return nil, err
		}
		for _, n := range names {
			if seen[n] {
				continue
			}
			seen[n] = true
			out = append(out, n)
		}
	}
	return out, nil
}

func (m *Manifest) expandSkillSet(name string, stack []string) ([]string, error) {
	for _, s := range stack {
		if s == name {
			return nil, fmt.Errorf("skill set cycle: %s -> %s", strings.Join(stack, " -> "), name)
		}
	}
	ss, ok := m.SkillSets[name]
	if !ok {
		return nil, fmt.Errorf("unknown skill set %q (declared: %s)", name, strings.Join(m.SkillSetNames(), ", "))
	}
	stack = append(stack, name)

	var names []string
	switch {
	case len(ss.Names) > 0:
		for _, ref := range ss.Names {
			if strings.HasPrefix(ref, "@") {
				sub, err := m.expandSkillSet(strings.TrimPrefix(ref, "@"), stack)
				if err != nil {
					return nil, err
				}
				names = append(names, sub...)
				continue
			}
			names = append(names, ref)
		}
	case ss.File != "":
		entries, err := m.readSkillSetFile(ss.File)
		if err != nil {
			return nil, fmt.Errorf("skill set %q: %w", name, err)
		}
		for _, ref := range entries {
			if strings.HasPrefix(ref, "@") {
				sub, err := m.expandSkillSet(strings.TrimPrefix(ref, "@"), stack)
				if err != nil {
					return nil, err
				}
				names = append(names, sub...)
				continue
			}
			names = append(names, ref)
		}
	case len(ss.Include) > 0:
		expanded, err := m.expandGlobSet(name, ss, stack)
		if err != nil {
			return nil, err
		}
		names = expanded
	default:
		return nil, fmt.Errorf("skill set %q declares no skills", name)
	}

	deduped := make([]string, 0, len(names))
	seen := map[string]bool{}
	for _, n := range names {
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		deduped = append(deduped, n)
	}
	return deduped, nil
}

func (m *Manifest) expandGlobSet(name string, ss *SkillSet, stack []string) ([]string, error) {
	// Exclusions may name other sets and/or glob patterns.
	excluded := map[string]bool{}
	excludePatterns := []string{}
	for _, ex := range ss.Exclude {
		if strings.HasPrefix(ex, "@") {
			names, err := m.expandSkillSet(strings.TrimPrefix(ex, "@"), stack)
			if err != nil {
				return nil, fmt.Errorf("skill set %q: exclude: %w", name, err)
			}
			for _, n := range names {
				excluded[n] = true
			}
			continue
		}
		excludePatterns = append(excludePatterns, ex)
	}

	candidates := []string{}
	seen := map[string]bool{}
	addCandidate := func(n string) {
		if n == "" || seen[n] {
			return
		}
		seen[n] = true
		candidates = append(candidates, n)
	}

	skillsRoot := filepath.Join(m.root, "skills")
	for _, pattern := range ss.Include {
		if strings.HasPrefix(pattern, "@") {
			names, err := m.expandSkillSet(strings.TrimPrefix(pattern, "@"), stack)
			if err != nil {
				return nil, fmt.Errorf("skill set %q: include: %w", name, err)
			}
			for _, n := range names {
				addCandidate(n)
			}
			continue
		}
		entries, err := os.ReadDir(skillsRoot)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("skill set %q: no skills directory at %s", name, filepath.ToSlash(filepath.Join(m.dir, "skills")))
			}
			return nil, fmt.Errorf("skill set %q: %w", name, err)
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			ok, err := path.Match(pattern, entry.Name())
			if err != nil {
				return nil, fmt.Errorf("skill set %q: bad pattern %q: %w", name, pattern, err)
			}
			if ok {
				addCandidate(entry.Name())
			}
		}
	}

	names := make([]string, 0, len(candidates))
	for _, n := range candidates {
		if excluded[n] {
			continue
		}
		skip := false
		for _, pattern := range excludePatterns {
			ok, err := path.Match(pattern, n)
			if err != nil {
				return nil, fmt.Errorf("skill set %q: bad exclude pattern %q: %w", name, pattern, err)
			}
			if ok {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		names = append(names, n)
	}
	sort.Strings(names)
	return names, nil
}

func (m *Manifest) readSkillSetFile(rel string) ([]string, error) {
	if err := validateSourcePath(rel); err != nil {
		return nil, err
	}
	abs, err := m.sourcePath(rel)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return nil, err
	}
	entries := []string{}
	for _, line := range strings.Split(string(data), "\n") {
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if err := validateSkillRef(line); err != nil {
			return nil, err
		}
		entries = append(entries, line)
	}
	return entries, nil
}

// checkDestConflicts rejects plans where one destination would have to be both
// a file and a directory, or where a link sits beneath another link's
// destination (which would write through it).
func checkDestConflicts(links map[string]Link, compose map[string]*Compose) error {
	type owner struct {
		what      string
		kind      Kind
		isCompose bool
	}
	owners := map[string]owner{}
	for _, dest := range sortedKeys(links) {
		l := links[dest]
		owners[dest] = owner{what: l.Label, kind: l.Kind}
	}
	for _, dest := range sortedKeys(compose) {
		if prev, ok := owners[dest]; ok {
			return fmt.Errorf("destination %q is both a %s mapping (%s) and a composed JSON target", dest, prev.kind, prev.what)
		}
		owners[dest] = owner{what: "compose"}
	}
	dests := sortedKeys(owners)
	for i, dest := range dests {
		for _, other := range dests[i+1:] {
			if !strings.HasPrefix(other, dest+"/") {
				continue
			}
			return fmt.Errorf("destination %q (%s) is nested under destination %q; map the tree instead of overlapping it", other, owners[other].what, dest)
		}
	}
	return nil
}

func requireRegularFile(abs, what string) error {
	info, err := os.Stat(abs)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("%s %s is a directory", what, abs)
	}
	return nil
}

// isInside reports whether child is parent or below it, comparing resolved paths.
func isInside(parent, child string) (bool, error) {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false, err
	}
	if rel == "." {
		return true, nil
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false, nil
	}
	return true, nil
}

// unionStrings appends values from add that are not already present, keeping
// order.
func unionStrings(base, add []string) []string {
	seen := make(map[string]bool, len(base)+len(add))
	out := make([]string, 0, len(base)+len(add))
	for _, v := range append(append([]string{}, base...), add...) {
		if seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

// dedupeStrings drops empty and repeated values, preserving order.
func dedupeStrings(values []string) []string {
	out := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, v := range values {
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}
