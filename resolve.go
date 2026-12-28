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
	// Variant is the v1 single-variant selector. It is applied after every
	// selected harness and is equivalent to Variants holding one name. Setting
	// both Variant and Variants is ambiguous and fails closed.
	Variant string
	// Variants are applied in caller order after every harness: later variants
	// override earlier destinations, merge tools (later wins), and append
	// compose sources, overlays, and skill_sets_add.
	Variants []string
	// SkillSetsOverride, when non-empty, replaces every declared skill-set
	// list (shared, each selected harness, and variant additions) with this
	// one list. It is how Paddock narrows a disposable home to one task.
	SkillSetsOverride []string
}

// selectedVariants normalizes Variant and Variants into the ordered variant
// list one resolution applies. It rejects the ambiguous case where both are
// set, and any duplicate or unknown variant name.
func (m *Manifest) selectedVariants(sel Select) ([]string, error) {
	if sel.Variant != "" && len(sel.Variants) > 0 {
		return nil, errors.New("botfiles: variant and variants are both set; pass one or the other")
	}
	names := append([]string(nil), sel.Variants...)
	if sel.Variant != "" {
		names = []string{sel.Variant}
	}
	seen := map[string]bool{}
	for _, name := range names {
		if strings.TrimSpace(name) == "" {
			return nil, errors.New("botfiles: variants contains an empty name")
		}
		if _, ok := m.Variants[name]; !ok {
			return nil, fmt.Errorf("botfiles: unknown variant %q (declared: %s)", name, strings.Join(m.VariantNames(), ", "))
		}
		if seen[name] {
			return nil, fmt.Errorf("botfiles: variant %q selected more than once", name)
		}
		seen[name] = true
	}
	return names, nil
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

// Link maps one home-relative destination to one source inside the botfiles
// root (or inside a declared skill source root).
type Link struct {
	// Dest is a clean, home-relative destination path.
	Dest string
	// Source is the absolute source path.
	Source string
	// Kind says whether Source is a file, a directory, or a skill directory.
	Kind Kind
	// SkillsDir, for KindSkill, is the home-relative managed skills directory.
	SkillsDir string
	// Label names the manifest entry that produced the link, for diagnostics.
	Label string

	// sourceRoot is the symlink-containment root enforced by ModeCopy when
	// copying Source. Empty defaults to the manifest root.
	sourceRoot string

	// origins records every layer that mapped this destination, in order, so a
	// skipped harness can be dropped without losing an earlier layer.
	origins []linkOrigin
}

// linkOrigin is one layer's contribution to a link destination.
type linkOrigin struct {
	Label      string
	Source     string
	Kind       Kind
	SkillsDir  string
	SourceRoot string
}

// without returns the link with the given layer labels dropped. The last
// surviving origin wins, matching layer precedence; false means no layer is
// left and the destination disappears.
func (l Link) without(skip func(label string) bool) (Link, bool) {
	if skip == nil {
		return l, true
	}
	var kept *linkOrigin
	for i := range l.origins {
		if skip(l.origins[i].Label) {
			continue
		}
		kept = &l.origins[i]
	}
	if kept == nil {
		return Link{}, false
	}
	out := l
	out.origins = l.origins
	out.Source = kept.Source
	out.Kind = kept.Kind
	out.SkillsDir = kept.SkillsDir
	out.Label = kept.Label
	out.sourceRoot = kept.SourceRoot
	return out, true
}

// Compose is one resolved structured-document composition target.
type Compose struct {
	// Dest is a clean, home-relative destination path.
	Dest string
	// PreserveExisting loads the current target as the lowest layer in link mode.
	PreserveExisting bool
	// Sources are absolute source paths, applied in order.
	Sources []string
	// LocalOverlay is the highest-precedence host overlay path, or empty.
	LocalOverlay string
	// LocalOverlays are every layer's host overlay in layer order; each is
	// applied right after that layer's sources.
	LocalOverlays []string
	// Union lists dotted paths whose arrays are unioned instead of replaced.
	Union []string
	// Format is "json", "toml", or "" (auto, inferred from Dest's extension).
	Format string
	// ExpandHome replaces the literal {HOME} token in every string value with
	// the target home.
	ExpandHome bool
	// Label names the manifest entries that produced this target.
	Label string

	// layers records each contributing manifest entry, so a skipped layer can
	// be dropped without losing the rest of the target.
	layers []composeLayer
}

// composeLayer is one manifest entry's contribution to a composed target.
type composeLayer struct {
	label            string
	sources          []string
	overlay          string
	preserveExisting bool
	expandHome       bool
	union            []string
	format           string
}

// mergeComposeLayer folds one manifest entry into c and re-derives the public
// fields. Two layers that name different explicit formats for one target fail
// closed.
func (c *Compose) mergeComposeLayer(l composeLayer) error {
	for _, existing := range c.layers {
		if existing.format != "" && l.format != "" && !strings.EqualFold(existing.format, l.format) {
			return fmt.Errorf("compose %q: layers disagree on format (%q and %q)", c.Dest, existing.format, l.format)
		}
	}
	c.layers = append(c.layers, l)
	c.rebuild()
	return nil
}

// rebuild re-derives the public fields from the recorded layers.
func (c *Compose) rebuild() {
	c.PreserveExisting = false
	c.ExpandHome = false
	c.Sources = c.Sources[:0]
	c.LocalOverlay = ""
	c.LocalOverlays = c.LocalOverlays[:0]
	c.Union = c.Union[:0]
	c.Format = ""
	c.Label = ""
	for _, l := range c.layers {
		if c.Format == "" && l.format != "" {
			c.Format = strings.ToLower(strings.TrimSpace(l.format))
		}
		c.PreserveExisting = c.PreserveExisting || l.preserveExisting
		c.ExpandHome = c.ExpandHome || l.expandHome
		c.Sources = append(c.Sources, l.sources...)
		if l.overlay != "" {
			c.LocalOverlay = l.overlay
			c.LocalOverlays = append(c.LocalOverlays, l.overlay)
		}
		c.Union = unionStrings(c.Union, l.union)
		if c.Label == "" {
			c.Label = l.label
		} else if !strings.Contains(c.Label, l.label) {
			c.Label = c.Label + ", " + l.label
		}
	}
	c.Sources = dedupeStrings(c.Sources)
}

// without returns a copy of c with the given layer labels dropped. A target
// whose every layer is dropped reports false so the caller can skip it whole.
func (c Compose) without(skip func(label string) bool) (Compose, bool) {
	if skip == nil {
		return c, true
	}
	kept := make([]composeLayer, 0, len(c.layers))
	for _, l := range c.layers {
		if !skip(l.label) {
			kept = append(kept, l)
		}
	}
	if len(kept) == 0 {
		return Compose{}, false
	}
	out := Compose{Dest: c.Dest, layers: kept}
	out.rebuild()
	return out, true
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
	// SkillSources names the external skill sources the selected skill sets
	// reference, sorted.
	SkillSources []string
	// Tools merges [tools], the harness tools, and the variant tools.
	Tools map[string]string
	// gates maps a harness layer label to its only_if_exists path.
	gates map[string]string
	// skillsDirLayers records which layers declared each managed skills dir.
	skillsDirLayers map[string][]string
}

// ResolvedWorkstation is the [workstation] table expanded into absolute paths,
// ready to apply in link mode only.
type ResolvedWorkstation struct {
	// Links are the workstation-only files and dirs, sorted by destination.
	Links []Link
	// Composed are the workstation-only compose targets, sorted by destination.
	Composed []Compose
	// PostInstall are absolute paths to scripts run after everything else.
	PostInstall []string
}

type layer struct {
	label    string
	files    map[string]string
	dirs     map[string]string
	compose  []ComposeSpec
	skillsFn func() (skillsDir string, sets []string, ok bool)
}

// Resolve expands the manifest for one selection into a concrete install plan.
// The plan is mode-agnostic except for [workstation], which is resolved into
// Resolved.Workstation and applied by Apply in link mode only.
func (m *Manifest) Resolve(sel Select) (*Resolved, error) {
	if m.dir == "" {
		return nil, errors.New("botfiles: manifest has no directory; load it with Load to resolve")
	}
	if err := m.checkSelection(sel); err != nil {
		return nil, err
	}
	variants, err := m.selectedVariants(sel)
	if err != nil {
		return nil, err
	}

	layers := make([]layer, 0, len(sel.Harnesses)+len(variants)+1)
	layers = append(layers, layer{
		label:   "shared",
		files:   m.Shared.Files,
		dirs:    m.Shared.Dirs,
		compose: m.Shared.Compose,
		skillsFn: func() (string, []string, bool) {
			return m.Shared.SkillsDir, m.effectiveSkillSets(m.Shared, variants, sel), m.Shared.SkillsDir != ""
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
				return h.SkillsDir, m.effectiveSkillSets(h.Layer, variants, sel), h.SkillsDir != ""
			},
		})
	}
	for _, name := range variants {
		v := m.Variants[name]
		layers = append(layers, layer{
			label:   "variants." + name,
			files:   v.Files,
			dirs:    v.Dirs,
			compose: v.Compose,
		})
	}

	res := &Resolved{
		Manifest: m,
		Select: Select{
			// Variants is the normalized list; Variant stays empty so the
			// recorded selection can be resolved again without ambiguity.
			Harnesses:         append([]string(nil), sel.Harnesses...),
			Variants:          append([]string(nil), variants...),
			SkillSetsOverride: append([]string(nil), sel.SkillSetsOverride...),
		},
		Tools: map[string]string{},
	}

	links := map[string]Link{}
	compose := map[string]*Compose{}
	skillsDirs := map[string]bool{}
	sourcesUsed := map[string]bool{}
	res.skillsDirLayers = map[string][]string{}
	res.gates = map[string]string{}
	for _, name := range sel.Harnesses {
		if gate := strings.TrimSpace(m.Harnesses[name].OnlyIfExists); gate != "" {
			res.gates["harnesses."+name] = gate
		}
	}

	setLink := func(l Link) {
		origin := linkOrigin{Label: l.Label, Source: l.Source, Kind: l.Kind, SkillsDir: l.SkillsDir, SourceRoot: l.sourceRoot}
		if prev, ok := links[l.Dest]; ok {
			prev.origins = append(prev.origins, origin)
			prev.Label, prev.Source, prev.Kind, prev.SkillsDir, prev.sourceRoot = l.Label, l.Source, l.Kind, l.SkillsDir, l.sourceRoot
			links[l.Dest] = prev
			return
		}
		l.origins = []linkOrigin{origin}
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
			if _, err := resolveComposeFormat(spec.Format, spec.Dest); err != nil {
				return nil, fmt.Errorf("%s: compose[%q]: %w", lay.label, spec.Dest, err)
			}
			if err := m.mergeCompose(compose, lay.label, spec); err != nil {
				return nil, err
			}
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
		res.skillsDirLayers[skillsDir] = append(res.skillsDirLayers[skillsDir], lay.label)
		if len(sets) == 0 {
			continue
		}
		refs, err := m.expandSkillSets(sets, nil)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", lay.label, err)
		}
		for _, ref := range refs {
			abs, sourceRoot, err := m.skillSourcePath(ref)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", lay.label, err)
			}
			if ref.source != "" {
				sourcesUsed[ref.source] = true
			}
			dest := path.Join(skillsDir, ref.name)
			if prev, ok := links[dest]; ok && prev.Kind != KindSkill {
				return nil, fmt.Errorf("%s: skill %q wants destination %q already mapped by %s", lay.label, ref.name, dest, prev.Label)
			}
			setLink(Link{Dest: dest, Source: abs, Kind: KindSkill, SkillsDir: skillsDir, Label: lay.label, sourceRoot: sourceRoot})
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
	res.SkillSources = sortedKeys(sourcesUsed)

	tools := map[string]string{}
	for k, v := range m.Tools {
		tools[k] = v
	}
	for _, name := range sel.Harnesses {
		for k, v := range m.Harnesses[name].Tools {
			tools[k] = v
		}
	}
	for _, name := range variants {
		for k, v := range m.Variants[name].Tools {
			tools[k] = v
		}
	}
	if len(tools) > 0 {
		res.Tools = tools
	}

	return res, nil
}

// checkWorkstationConflicts rejects a [workstation] entry that claims a
// destination the main plan already owns, since both would land in the same
// home.
func checkWorkstationConflicts(res *Resolved, w *ResolvedWorkstation) error {
	if w == nil {
		return nil
	}
	owned := map[string]string{}
	for _, link := range res.Links {
		owned[link.Dest] = link.Label
	}
	for _, c := range res.Composed {
		owned[c.Dest] = "compose"
	}
	check := func(dest, what string) error {
		if prev, ok := owned[dest]; ok {
			return fmt.Errorf("workstation: destination %q (%s) is already mapped by %s", dest, what, prev)
		}
		owned[dest] = what
		return nil
	}
	for _, link := range w.Links {
		if err := check(link.Dest, "workstation "+link.Kind.String()); err != nil {
			return err
		}
	}
	for _, c := range w.Composed {
		if err := check(c.Dest, "workstation compose"); err != nil {
			return err
		}
	}
	dests := make([]string, 0, len(owned))
	for dest := range owned {
		dests = append(dests, dest)
	}
	sort.Strings(dests)
	for i, dest := range dests {
		for _, other := range dests[i+1:] {
			if strings.HasPrefix(other, dest+"/") {
				return fmt.Errorf("workstation: destination %q (%s) is nested under destination %q", other, owned[other], dest)
			}
		}
	}
	return nil
}

// mergeCompose folds one ComposeSpec into the per-destination accumulator as
// one recorded layer. A later layer's overlay replaces an earlier one.
func (m *Manifest) mergeCompose(compose map[string]*Compose, label string, spec ComposeSpec) error {
	absSources := make([]string, 0, len(spec.Sources))
	for _, src := range spec.Sources {
		abs, err := m.sourcePath(src)
		if err != nil {
			return fmt.Errorf("%s: compose[%q].sources: %w", label, spec.Dest, err)
		}
		if err := requireRegularFile(abs, "compose source"); err != nil {
			return fmt.Errorf("%s: compose[%q].sources: %w", label, spec.Dest, err)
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
			// A gitignored host overlay that is not present is a clean skip;
			// the rest of the compose target still builds.
		default:
			return fmt.Errorf("%s: compose[%q].local_overlay: %w", label, spec.Dest, err)
		}
	}
	c, ok := compose[spec.Dest]
	if !ok {
		c = &Compose{Dest: spec.Dest}
		compose[spec.Dest] = c
	}
	format := strings.ToLower(strings.TrimSpace(spec.Format))
	if format == "auto" {
		format = ""
	}
	err := c.mergeComposeLayer(composeLayer{
		label:            label,
		sources:          absSources,
		overlay:          overlay,
		preserveExisting: spec.PreserveExisting,
		expandHome:       spec.ExpandHome,
		union:            spec.Union,
		format:           format,
	})
	if err != nil {
		return err
	}
	return nil
}

// resolveWorkstation expands the optional [workstation] table into absolute
// paths. Apply calls it in link mode only, so a host-only source that is
// missing never affects a disposable copy.
func (m *Manifest) resolveWorkstation() (*ResolvedWorkstation, error) {
	w := m.Workstation
	if w == nil {
		return nil, nil
	}
	out := &ResolvedWorkstation{}
	links := map[string]Link{}
	for _, src := range sortedKeys(w.Files) {
		dest := w.Files[src]
		abs, err := m.sourcePath(src)
		if err != nil {
			return nil, fmt.Errorf("workstation: files[%q]: %w", src, err)
		}
		info, err := os.Stat(abs)
		if err != nil {
			return nil, fmt.Errorf("workstation: files[%q]: %w", src, err)
		}
		if info.IsDir() {
			return nil, fmt.Errorf("workstation: files[%q] is a directory; map it under dirs", src)
		}
		links[dest] = Link{Dest: dest, Source: abs, Kind: KindFile, Label: "workstation"}
	}
	for _, src := range sortedKeys(w.Dirs) {
		dest := w.Dirs[src]
		abs, err := m.sourcePath(src)
		if err != nil {
			return nil, fmt.Errorf("workstation: dirs[%q]: %w", src, err)
		}
		info, err := os.Stat(abs)
		if err != nil {
			return nil, fmt.Errorf("workstation: dirs[%q]: %w", src, err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("workstation: dirs[%q] is not a directory; map it under files", src)
		}
		links[dest] = Link{Dest: dest, Source: abs, Kind: KindDir, Label: "workstation"}
	}
	compose := map[string]*Compose{}
	for _, spec := range w.Compose {
		if _, err := resolveComposeFormat(spec.Format, spec.Dest); err != nil {
			return nil, fmt.Errorf("workstation: compose[%q]: %w", spec.Dest, err)
		}
		if _, ok := links[spec.Dest]; ok {
			return nil, fmt.Errorf("workstation: destination %q is both a mapping and a composed target", spec.Dest)
		}
		if err := m.mergeCompose(compose, "workstation", spec); err != nil {
			return nil, err
		}
	}
	for _, dest := range sortedKeys(links) {
		out.Links = append(out.Links, links[dest])
	}
	for _, dest := range sortedKeys(compose) {
		c := *compose[dest]
		c.Sources = dedupeStrings(c.Sources)
		out.Composed = append(out.Composed, c)
	}
	for i, rel := range w.PostInstall {
		abs, err := m.sourcePath(rel)
		if err != nil {
			return nil, fmt.Errorf("workstation: post_install[%d]: %w", i, err)
		}
		if err := requireRegularFile(abs, "post_install script"); err != nil {
			return nil, fmt.Errorf("workstation: post_install[%d]: %w", i, err)
		}
		out.PostInstall = append(out.PostInstall, abs)
	}
	return out, nil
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
func (m *Manifest) effectiveSkillSets(l Layer, variants []string, sel Select) []string {
	if len(sel.SkillSetsOverride) > 0 {
		return append([]string(nil), sel.SkillSetsOverride...)
	}
	sets := append([]string(nil), l.SkillSets...)
	if len(sets) > 0 {
		for _, name := range variants {
			sets = append(sets, m.Variants[name].SkillSetsAdd...)
		}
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

// errSkillMissing marks a skill directory that does not exist inside an
// otherwise valid skills root.
var errSkillMissing = errors.New("missing skill directory")

type skillMissingError struct {
	msg string
}

func (e *skillMissingError) Error() string        { return e.msg }
func (e *skillMissingError) Is(target error) bool { return target == errSkillMissing }

// skillRef identifies one skill directory and which root supplies it.
// An empty source means the local <root>/skills/ directory; a non-empty source
// names a [skill_sources.<name>] entry.
type skillRef struct {
	name   string
	source string
}

func skillSourceLabel(source string) string {
	if source == "" {
		return "local skills"
	}
	return "skill_sources." + source
}

// skillSourceRoot resolves the directory containing skill subdirectories and
// the symlink-containment root for one skill source (empty means local skills).
func (m *Manifest) skillSourceRoot(source string) (logicalDir, containmentRoot string, err error) {
	if source == "" {
		return filepath.Join(m.root, "skills"), m.root, nil
	}
	ss, ok := m.SkillSources[source]
	if !ok {
		return "", "", fmt.Errorf("unknown skill source %q", source)
	}
	repoPath := filepath.Join(m.root, SkillSourcesDir, source)
	displayPath := filepath.ToSlash(filepath.Join(m.dir, SkillSourcesDir, source))
	usedLocal := false
	if _, lerr := os.Lstat(repoPath); errors.Is(lerr, os.ErrNotExist) {
		localPath, ok, cerr := m.localSkillCheckout(source)
		if cerr != nil {
			return "", "", cerr
		}
		if ok {
			repoPath = localPath
			displayPath = filepath.ToSlash(localPath)
			usedLocal = true
		}
	} else if lerr != nil {
		return "", "", fmt.Errorf("skill source %q: %w", source, lerr)
	}
	realRepo, err := filepath.EvalSymlinks(repoPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !usedLocal {
			return "", "", fmt.Errorf("skill source %q is not fetched at %s (run 'botfiles fetch')", source, displayPath)
		}
		return "", "", fmt.Errorf("skill source %q: %w", source, err)
	}
	info, err := os.Stat(realRepo)
	if err != nil {
		return "", "", fmt.Errorf("skill source %q: %w", source, err)
	}
	if !info.IsDir() {
		return "", "", fmt.Errorf("skill source %q: %s is not a directory", source, repoPath)
	}
	subdir := ss.EffectiveSubdir()
	if subdir == "." {
		return repoPath, realRepo, nil
	}
	logicalDir = filepath.Join(repoPath, filepath.FromSlash(subdir))
	if _, err := skillSubdirRealPath(realRepo, subdir, displayPath); err != nil {
		return "", "", fmt.Errorf("skill source %q: %w", source, err)
	}
	return logicalDir, realRepo, nil
}

// skillSubdirRealPath resolves a declared subdir inside a repository root and
// proves it is a directory that stays inside that root. The error omits the
// source prefix so callers can label it their own way.
func skillSubdirRealPath(realRepo, subdir, displayBase string) (string, error) {
	realSkills, err := filepath.EvalSymlinks(filepath.Join(realRepo, filepath.FromSlash(subdir)))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("subdir %q does not exist in %s", subdir, displayBase)
		}
		return "", fmt.Errorf("subdir %q: %w", subdir, err)
	}
	inside, err := isInside(realRepo, realSkills)
	if err != nil {
		return "", err
	}
	if !inside {
		return "", fmt.Errorf("subdir %q resolves outside the repository (%s)", subdir, realSkills)
	}
	sinfo, err := os.Stat(realSkills)
	if err != nil {
		return "", fmt.Errorf("subdir %q: %w", subdir, err)
	}
	if !sinfo.IsDir() {
		return "", fmt.Errorf("subdir %q is not a directory", subdir)
	}
	return realSkills, nil
}

func (m *Manifest) skillSourcePath(ref skillRef) (linkSource, containmentRoot string, err error) {
	if err := validateSkillRef(ref.name); err != nil {
		return "", "", err
	}
	if ref.source == "" {
		abs, err := m.skillSource(ref.name)
		if err != nil {
			return "", "", err
		}
		return abs, m.root, nil
	}
	logicalDir, realRepo, err := m.skillSourceRoot(ref.source)
	if err != nil {
		return "", "", err
	}
	candidate := filepath.Join(logicalDir, ref.name)
	info, err := os.Stat(candidate)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", "", &skillMissingError{msg: fmt.Sprintf("skill %q has no directory in %s (%s)", ref.name, skillSourceLabel(ref.source), filepath.ToSlash(candidate))}
		}
		return "", "", fmt.Errorf("skill %q in %s: %w", ref.name, skillSourceLabel(ref.source), err)
	}
	if !info.IsDir() {
		return "", "", fmt.Errorf("skill %q in %s: %s is not a directory", ref.name, skillSourceLabel(ref.source), candidate)
	}
	realSkill, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", "", fmt.Errorf("skill %q in %s: %w", ref.name, skillSourceLabel(ref.source), err)
	}
	inside, err := isInside(realRepo, realSkill)
	if err != nil {
		return "", "", err
	}
	if !inside {
		return "", "", fmt.Errorf("skill %q in %s resolves outside its repository (%s)", ref.name, skillSourceLabel(ref.source), realSkill)
	}
	return candidate, realRepo, nil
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
			return "", &skillMissingError{msg: fmt.Sprintf("skill %q has no directory at %s", name, filepath.ToSlash(filepath.Join(m.dir, "skills", name)))}
		}
		return "", fmt.Errorf("skill %q: %w", name, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("skill %q: %s is not a directory", name, dir)
	}
	return m.sourcePath(rel)
}

// expandSkillSets resolves a list of set names into skill references,
// following @set references, detecting cycles, and rejecting skill-name
// collisions across different skill sources.
func (m *Manifest) expandSkillSets(sets []string, stack []string) ([]skillRef, error) {
	out := make([]skillRef, 0, len(sets))
	seen := map[string]string{}
	for _, name := range sets {
		refs, err := m.expandSkillSetRefs(name, stack)
		if err != nil {
			return nil, err
		}
		for _, ref := range refs {
			if prev, ok := seen[ref.name]; ok {
				if prev != ref.source {
					return nil, fmt.Errorf("skill %q conflicts between %s and %s", ref.name, skillSourceLabel(prev), skillSourceLabel(ref.source))
				}
				continue
			}
			seen[ref.name] = ref.source
			out = append(out, ref)
		}
	}
	return out, nil
}

// expandSkillSet resolves one skill set into deduplicated skill names.
func (m *Manifest) expandSkillSet(name string, stack []string) ([]string, error) {
	refs, err := m.expandSkillSetRefs(name, stack)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(refs))
	for i, ref := range refs {
		names[i] = ref.name
	}
	return names, nil
}

func (m *Manifest) expandSkillSetRefs(name string, stack []string) ([]skillRef, error) {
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

	var refs []skillRef
	switch {
	case len(ss.Names) > 0:
		for _, ref := range ss.Names {
			if strings.HasPrefix(ref, "@") {
				sub, err := m.expandSkillSetRefs(strings.TrimPrefix(ref, "@"), stack)
				if err != nil {
					return nil, err
				}
				refs = append(refs, sub...)
				continue
			}
			refs = append(refs, skillRef{name: ref, source: ss.Source})
		}
	case ss.File != "":
		entries, err := m.readSkillSetFile(ss.File)
		if err != nil {
			return nil, fmt.Errorf("skill set %q: %w", name, err)
		}
		for _, ref := range entries {
			if strings.HasPrefix(ref, "@") {
				sub, err := m.expandSkillSetRefs(strings.TrimPrefix(ref, "@"), stack)
				if err != nil {
					return nil, err
				}
				refs = append(refs, sub...)
				continue
			}
			refs = append(refs, skillRef{name: ref, source: ss.Source})
		}
	case len(ss.Include) > 0:
		expanded, err := m.expandGlobSet(name, ss, stack)
		if err != nil {
			return nil, err
		}
		refs = expanded
	default:
		return nil, fmt.Errorf("skill set %q declares no skills", name)
	}

	deduped := make([]skillRef, 0, len(refs))
	seen := map[string]string{}
	for _, ref := range refs {
		if ref.name == "" {
			continue
		}
		if prev, ok := seen[ref.name]; ok {
			if prev != ref.source {
				return nil, fmt.Errorf("skill set %q: skill %q conflicts between %s and %s", name, ref.name, skillSourceLabel(prev), skillSourceLabel(ref.source))
			}
			continue
		}
		seen[ref.name] = ref.source
		deduped = append(deduped, ref)
	}
	return deduped, nil
}

func (m *Manifest) expandGlobSet(name string, ss *SkillSet, stack []string) ([]skillRef, error) {
	// Exclusions may name other sets and/or glob patterns.
	excluded := map[string]bool{}
	excludePatterns := []string{}
	for _, ex := range ss.Exclude {
		if strings.HasPrefix(ex, "@") {
			sub, err := m.expandSkillSetRefs(strings.TrimPrefix(ex, "@"), stack)
			if err != nil {
				return nil, fmt.Errorf("skill set %q: exclude: %w", name, err)
			}
			for _, ref := range sub {
				excluded[ref.name] = true
			}
			continue
		}
		excludePatterns = append(excludePatterns, ex)
	}

	isExcluded := func(skillName string) (bool, error) {
		if excluded[skillName] {
			return true, nil
		}
		for _, pattern := range excludePatterns {
			ok, err := path.Match(pattern, skillName)
			if err != nil {
				return false, fmt.Errorf("skill set %q: bad exclude pattern %q: %w", name, pattern, err)
			}
			if ok {
				return true, nil
			}
		}
		return false, nil
	}

	candidates := []skillRef{}
	seen := map[string]string{}
	addCandidate := func(ref skillRef) error {
		if ref.name == "" {
			return nil
		}
		skip, err := isExcluded(ref.name)
		if err != nil {
			return err
		}
		if skip {
			return nil
		}
		if prev, ok := seen[ref.name]; ok {
			if prev != ref.source {
				return fmt.Errorf("skill set %q: skill %q conflicts between %s and %s", name, ref.name, skillSourceLabel(prev), skillSourceLabel(ref.source))
			}
			return nil
		}
		seen[ref.name] = ref.source
		candidates = append(candidates, ref)
		return nil
	}

	for _, pattern := range ss.Include {
		if strings.HasPrefix(pattern, "@") {
			sub, err := m.expandSkillSetRefs(strings.TrimPrefix(pattern, "@"), stack)
			if err != nil {
				return nil, fmt.Errorf("skill set %q: include: %w", name, err)
			}
			for _, ref := range sub {
				if err := addCandidate(ref); err != nil {
					return nil, err
				}
			}
			continue
		}
		skillsRoot, _, err := m.skillSourceRoot(ss.Source)
		if err != nil {
			return nil, fmt.Errorf("skill set %q: %w", name, err)
		}
		entries, err := os.ReadDir(skillsRoot)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				displayDir := filepath.ToSlash(skillsRoot)
				if ss.Source == "" {
					displayDir = filepath.ToSlash(filepath.Join(m.dir, "skills"))
				}
				return nil, fmt.Errorf("skill set %q: no skills directory at %s", name, displayDir)
			}
			return nil, fmt.Errorf("skill set %q: %w", name, err)
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			if strings.HasPrefix(entry.Name(), ".") && !strings.HasPrefix(pattern, ".") {
				continue
			}
			ok, err := path.Match(pattern, entry.Name())
			if err != nil {
				return nil, fmt.Errorf("skill set %q: bad pattern %q: %w", name, pattern, err)
			}
			if ok {
				if err := addCandidate(skillRef{name: entry.Name(), source: ss.Source}); err != nil {
					return nil, err
				}
			}
		}
	}

	sort.Slice(candidates, func(i, j int) bool { return candidates[i].name < candidates[j].name })
	return candidates, nil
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
