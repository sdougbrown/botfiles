// Package botfiles loads, resolves, and applies a botfiles.toml manifest: the
// single source of truth for an agent home (~/.agents, ~/.claude, ~/.config/...)
// shared by every harness (poo, claude, opencode, codex, pi, agy).
//
// A manifest is layered: [shared] first, then each selected harness in caller
// order, then each selected variant in caller order. Later layers may override
// a destination, merge tools, or append compose sources; duplicate destinations
// inside one layer fail closed. An optional [workstation] table applies in link
// mode only, so a disposable copy stays portable and hook-free.
package botfiles

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/pelletier/go-toml/v2"
)

// ManifestName is the file Load reads inside a botfiles directory.
const ManifestName = "botfiles.toml"

// ManifestVersion is the only botfiles.toml schema version this package reads.
const ManifestVersion = 1

// SkillSourcesDir is the directory inside a botfiles root where external skill
// repositories are materialized by Fetch (or symlinked to a local checkout).
const SkillSourcesDir = ".skill-sources"

// Manifest is a parsed botfiles.toml.
type Manifest struct {
	Version      int                     `toml:"version"`
	Tools        map[string]string       `toml:"tools"`
	Shared       Layer                   `toml:"shared"`
	SkillSources map[string]*SkillSource `toml:"skill_sources"`
	SkillSets    map[string]*SkillSet    `toml:"skill_sets"`
	Harnesses    map[string]*Harness     `toml:"harnesses"`
	Variants     map[string]*Variant     `toml:"variants"`
	Workstation  *Workstation            `toml:"workstation"`

	dir  string // directory handed to Load, absolute
	root string // directory with symlinks resolved; all sources live below it
}

// SkillSource is one [skill_sources.<name>] table: an external git repository
// supplying skills under Subdir (default "skills"). Local optionally names a
// local checkout to symlink into <root>/.skill-sources/<name> when it exists.
type SkillSource struct {
	Repo   string `toml:"repo"`
	Ref    string `toml:"ref"`
	Subdir string `toml:"subdir"`
	Local  string `toml:"local"`
}

// EffectiveSubdir returns the repository-relative skills directory, defaulting
// to "skills" when Subdir is empty.
func (s *SkillSource) EffectiveSubdir() string {
	if s == nil || s.Subdir == "" {
		return "skills"
	}
	return s.Subdir
}

// expandedLocal resolves Local into a clean absolute path, expanding a leading
// ~ or ~/ against the current user's home directory.
func (s *SkillSource) expandedLocal() (string, error) {
	if s == nil || s.Local == "" {
		return "", nil
	}
	p := s.Local
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("expand local path %q: %w", p, err)
		}
		if p == "~" {
			p = home
		} else {
			p = filepath.Join(home, filepath.FromSlash(strings.TrimPrefix(p, "~/")))
		}
	}
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("local path %q must be absolute or start with ~/", s.Local)
	}
	return filepath.Clean(p), nil
}

// Layer holds the fields shared by [shared] and [harnesses.<name>].
type Layer struct {
	SkillsDir string            `toml:"skills_dir"`
	SkillSets []string          `toml:"skill_sets"`
	Files     map[string]string `toml:"files"`
	Dirs      map[string]string `toml:"dirs"`
	Compose   []ComposeSpec     `toml:"compose"`
}

// Harness is one [harnesses.<name>] table: a layer plus mise tools.
type Harness struct {
	Layer
	Tools map[string]string `toml:"tools"`
	// OnlyIfExists, when set in link mode, makes the harness a no-op unless
	// the target home already holds this home-relative path. Copy mode ignores
	// it: a disposable home picks the harnesses it wants explicitly.
	OnlyIfExists string `toml:"only_if_exists"`
}

// Workstation is the optional [workstation] table: entries that belong on a
// real workstation only. It is applied in link mode and ignored completely in
// copy mode, so a disposable home never receives host-specific files, configs,
// or hook scripts.
type Workstation struct {
	Files       map[string]string `toml:"files"`
	Dirs        map[string]string `toml:"dirs"`
	Compose     []ComposeSpec     `toml:"compose"`
	PostInstall []string          `toml:"post_install"`
}

// Variant is one [variants.<name>] table. Variants override files, dirs, tools,
// and compose targets, and may add skill sets on top of the base selection.
type Variant struct {
	Tools        map[string]string `toml:"tools"`
	SkillSetsAdd []string          `toml:"skill_sets_add"`
	Files        map[string]string `toml:"files"`
	Dirs         map[string]string `toml:"dirs"`
	Compose      []ComposeSpec     `toml:"compose"`
}

// ComposeSpec describes one structured file assembled from ordered layers.
type ComposeSpec struct {
	Dest             string   `toml:"dest"`
	PreserveExisting bool     `toml:"preserve_existing"`
	Sources          []string `toml:"sources"`
	LocalOverlay     string   `toml:"local_overlay"`
	Union            []string `toml:"union"`
	// Format is "json", "toml", or ""/"auto" to infer from Dest's extension.
	Format string `toml:"format"`
	// ExpandHome replaces the literal {HOME} token in every string value with
	// the target home. Layers that set it are OR-ed together.
	ExpandHome bool `toml:"expand_home"`
}

// SkillSet is one [skill_sets] entry. Exactly one of the three shapes is set:
// an inline list of names, a File of one skill per line, or Include/Exclude
// globs (with @name references to other sets). Source optionally scopes a
// table-form skill set to one declared [skill_sources.<name>] instead of local
// skills/.
type SkillSet struct {
	Source  string
	Names   []string
	File    string
	Include []string
	Exclude []string
}

type skillSetBody struct {
	Source  string   `toml:"source"`
	File    string   `toml:"file"`
	Include []string `toml:"include"`
	Exclude []string `toml:"exclude"`
}

// UnmarshalTOML accepts all three TOML shapes for a named skill set:
//
//	review = ["review", "blast-radius"]
//	core   = { file = "skill-sets/core.txt" }
//	[skill_sets.work-all]
//	include = ["*"]
//	exclude = ["@personal"]
func (s *SkillSet) UnmarshalTOML(data []byte) error {
	raw := strings.TrimSpace(string(data))
	if raw == "" {
		return errors.New("skill set definition is empty")
	}
	switch raw[0] {
	case '[':
		var holder struct {
			Names []string `toml:"names"`
		}
		if err := toml.Unmarshal([]byte("names = "+raw), &holder); err != nil {
			return fmt.Errorf("inline skill list: %w", err)
		}
		if len(holder.Names) == 0 {
			return errors.New("inline skill list is empty")
		}
		s.Names = holder.Names
		return nil
	case '{':
		var holder struct {
			Body skillSetBody `toml:"body"`
		}
		dec := toml.NewDecoder(strings.NewReader("body = " + raw)).DisallowUnknownFields()
		if err := dec.Decode(&holder); err != nil {
			return fmt.Errorf("inline skill set table: %w", err)
		}
		return s.assign(holder.Body)
	default:
		var body skillSetBody
		dec := toml.NewDecoder(strings.NewReader(raw)).DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil {
			return fmt.Errorf("skill set table: %w", err)
		}
		return s.assign(body)
	}
}

func (s *SkillSet) assign(b skillSetBody) error {
	switch {
	case b.File != "":
		if len(b.Include) > 0 || len(b.Exclude) > 0 {
			return errors.New("skill set declares both file and include/exclude")
		}
		s.Source = b.Source
		s.File = b.File
		return nil
	case len(b.Include) > 0 || len(b.Exclude) > 0:
		if len(b.Include) == 0 {
			return errors.New("skill set with exclude needs a non-empty include list")
		}
		s.Source = b.Source
		s.Include = b.Include
		s.Exclude = b.Exclude
		return nil
	}
	return errors.New("skill set declares none of file, include, or a skill list")
}

// Load reads <dir>/botfiles.toml and validates it.
func Load(dir string) (*Manifest, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("botfiles: no manifest directory given")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("botfiles: resolve manifest directory %q: %w", dir, err)
	}
	manifestPath := filepath.Join(abs, ManifestName)
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, fmt.Errorf("botfiles: read manifest %s: %w", manifestPath, err)
	}
	m, err := Parse(data, abs)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", manifestPath, err)
	}
	return m, nil
}

// Parse decodes manifest data. dir is the directory the manifest refers to
// (sources resolve below it); an empty dir yields a manifest that can be
// inspected but not resolved against the filesystem.
func Parse(data []byte, dir string) (*Manifest, error) {
	m := &Manifest{}
	dec := toml.NewDecoder(bytes.NewReader(data)).
		DisallowUnknownFields().
		EnableUnmarshalerInterface()
	if err := dec.Decode(m); err != nil {
		return nil, fmt.Errorf("parse %s: %w", ManifestName, err)
	}
	if dir != "" {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return nil, fmt.Errorf("resolve manifest directory %q: %w", dir, err)
		}
		m.dir = abs
		if real, err := filepath.EvalSymlinks(abs); err == nil {
			m.root = real
		} else {
			m.root = abs
		}
	}
	if err := m.validate(); err != nil {
		return nil, err
	}
	return m, nil
}

// Dir is the absolute directory the manifest was loaded from.
func (m *Manifest) Dir() string { return m.dir }

// Root is the manifest directory with symlinks resolved.
func (m *Manifest) Root() string { return m.root }

// HarnessNames lists the declared harnesses in sorted order.
func (m *Manifest) HarnessNames() []string { return sortedKeys(m.Harnesses) }

// VariantNames lists the declared variants in sorted order.
func (m *Manifest) VariantNames() []string { return sortedKeys(m.Variants) }

// SkillSetNames lists the declared skill sets in sorted order.
func (m *Manifest) SkillSetNames() []string { return sortedKeys(m.SkillSets) }

// SkillSourceNames lists the declared skill sources in sorted order.
func (m *Manifest) SkillSourceNames() []string { return sortedKeys(m.SkillSources) }

func (m *Manifest) validate() error {
	if m.Version != ManifestVersion {
		if m.Version == 0 {
			return fmt.Errorf("%s: version = %d is required", ManifestName, ManifestVersion)
		}
		return fmt.Errorf("%s: unsupported version %d (want %d)", ManifestName, m.Version, ManifestVersion)
	}
	for _, tool := range sortedKeys(m.Tools) {
		if err := validateTool(tool, m.Tools[tool]); err != nil {
			return err
		}
	}
	if err := m.Shared.validate("shared"); err != nil {
		return err
	}
	for _, name := range m.HarnessNames() {
		h := m.Harnesses[name]
		if strings.TrimSpace(name) == "" {
			return errors.New("harness name is empty")
		}
		if h == nil {
			h = &Harness{}
			m.Harnesses[name] = h
		}
		if err := h.Layer.validate("harnesses." + name); err != nil {
			return err
		}
		if h.OnlyIfExists != "" {
			if err := validateDestPath(h.OnlyIfExists); err != nil {
				return fmt.Errorf("harnesses.%s: only_if_exists: %w", name, err)
			}
		}
		for _, tool := range sortedKeys(h.Tools) {
			if err := validateTool(tool, h.Tools[tool]); err != nil {
				return err
			}
		}
	}
	for _, name := range m.VariantNames() {
		v := m.Variants[name]
		if strings.TrimSpace(name) == "" {
			return errors.New("variant name is empty")
		}
		if v == nil {
			v = &Variant{}
			m.Variants[name] = v
		}
		if err := v.validate(name); err != nil {
			return err
		}
	}
	if m.Workstation != nil {
		if err := m.Workstation.validate(); err != nil {
			return err
		}
	}
	for _, name := range m.SkillSourceNames() {
		src := m.SkillSources[name]
		if err := validateSkillSourceName(name); err != nil {
			return err
		}
		if src == nil {
			return fmt.Errorf("skill_sources.%s is empty", name)
		}
		if err := src.validate(name); err != nil {
			return err
		}
	}
	for _, name := range m.SkillSetNames() {
		ss := m.SkillSets[name]
		if strings.TrimSpace(name) == "" {
			return errors.New("skill set name is empty")
		}
		if ss == nil {
			return fmt.Errorf("skill set %q is empty", name)
		}
		if err := ss.validate(name); err != nil {
			return err
		}
		if ss.Source != "" {
			if _, ok := m.SkillSources[ss.Source]; !ok {
				return fmt.Errorf("skill_sets.%s: unknown skill source %q (declared: %s)", name, ss.Source, strings.Join(m.SkillSourceNames(), ", "))
			}
		}
	}
	return nil
}

func (l *Layer) validate(label string) error {
	if l.SkillsDir != "" {
		if err := validateDestPath(l.SkillsDir); err != nil {
			return fmt.Errorf("%s: skills_dir: %w", label, err)
		}
	} else if len(l.SkillSets) > 0 {
		return fmt.Errorf("%s: skill_sets declared without skills_dir", label)
	}
	for _, name := range l.SkillSets {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("%s: skill_sets contains an empty name", label)
		}
	}
	return validateEntries(label, l.Files, l.Dirs, l.Compose)
}

func (v *Variant) validate(name string) error {
	label := "variants." + name
	for _, add := range v.SkillSetsAdd {
		if strings.TrimSpace(add) == "" {
			return fmt.Errorf("%s: skill_sets_add contains an empty name", label)
		}
	}
	for _, tool := range sortedKeys(v.Tools) {
		if err := validateTool(tool, v.Tools[tool]); err != nil {
			return err
		}
	}
	return validateEntries(label, v.Files, v.Dirs, v.Compose)
}

// validateEntries checks one layer's file, dir, and compose mappings and
// rejects a destination that two entries in the same layer claim.
func validateEntries(label string, files, dirs map[string]string, compose []ComposeSpec) error {
	dests := map[string]string{}
	addDest := func(dest, what string) error {
		if prev, ok := dests[dest]; ok {
			return fmt.Errorf("%s: duplicate destination %q (mapped by %s and %s)", label, dest, prev, what)
		}
		dests[dest] = what
		return nil
	}
	for _, src := range sortedKeys(files) {
		dest := files[src]
		what := fmt.Sprintf("files[%q]", src)
		if err := validateSourcePath(src); err != nil {
			return fmt.Errorf("%s: %s: %w", label, what, err)
		}
		if err := validateDestPath(dest); err != nil {
			return fmt.Errorf("%s: %s -> %q: %w", label, what, dest, err)
		}
		if err := addDest(dest, what); err != nil {
			return err
		}
	}
	for _, src := range sortedKeys(dirs) {
		dest := dirs[src]
		what := fmt.Sprintf("dirs[%q]", src)
		if err := validateSourcePath(src); err != nil {
			return fmt.Errorf("%s: %s: %w", label, what, err)
		}
		if err := validateDestPath(dest); err != nil {
			return fmt.Errorf("%s: %s -> %q: %w", label, what, dest, err)
		}
		if err := addDest(dest, what); err != nil {
			return err
		}
	}
	for i, spec := range compose {
		what := fmt.Sprintf("compose[%d]", i)
		if err := spec.validate(); err != nil {
			return fmt.Errorf("%s: %s: %w", label, what, err)
		}
		if err := addDest(spec.Dest, what); err != nil {
			return err
		}
	}
	return nil
}

// validate checks the optional [workstation] table: same path rules as a layer,
// plus post_install scripts that must be root-relative and stay inside the root.
func (w *Workstation) validate() error {
	if err := validateEntries("workstation", w.Files, w.Dirs, w.Compose); err != nil {
		return err
	}
	seen := map[string]bool{}
	for i, rel := range w.PostInstall {
		if err := validateSourcePath(rel); err != nil {
			return fmt.Errorf("workstation: post_install[%d]: %w", i, err)
		}
		if seen[rel] {
			return fmt.Errorf("workstation: post_install lists %q more than once", rel)
		}
		seen[rel] = true
	}
	return nil
}

func (s *SkillSet) validate(name string) error {
	label := "skill_sets." + name
	if err := validateName("skill set", name); err != nil {
		return err
	}
	shapes := 0
	if len(s.Names) > 0 {
		shapes++
		for _, n := range s.Names {
			if err := validateSkillRef(n); err != nil {
				return fmt.Errorf("%s: %w", label, err)
			}
		}
	}
	if s.File != "" {
		shapes++
		if err := validateSourcePath(s.File); err != nil {
			return fmt.Errorf("%s: file: %w", label, err)
		}
	}
	if len(s.Include) > 0 || len(s.Exclude) > 0 {
		shapes++
		if len(s.Include) == 0 {
			return fmt.Errorf("%s: exclude requires a non-empty include list", label)
		}
		for _, pattern := range append(append([]string{}, s.Include...), s.Exclude...) {
			if err := validateSkillRef(pattern); err != nil {
				return fmt.Errorf("%s: %w", label, err)
			}
		}
	}
	if shapes == 0 {
		return fmt.Errorf("%s: no skill list, file, or include/exclude declared", label)
	}
	if shapes > 1 {
		return fmt.Errorf("%s: declares more than one skill-set shape", label)
	}
	return nil
}

func (c ComposeSpec) validate() error {
	if err := validateDestPath(c.Dest); err != nil {
		return fmt.Errorf("dest: %w", err)
	}
	if len(c.Sources) == 0 {
		return fmt.Errorf("dest %q declares no sources", c.Dest)
	}
	for _, src := range c.Sources {
		if err := validateSourcePath(src); err != nil {
			return fmt.Errorf("sources: %w", err)
		}
	}
	if c.LocalOverlay != "" {
		if err := validateSourcePath(c.LocalOverlay); err != nil {
			return fmt.Errorf("local_overlay: %w", err)
		}
	}
	for _, u := range c.Union {
		if _, err := splitDottedPath(u); err != nil {
			return fmt.Errorf("union: %w", err)
		}
	}
	switch strings.ToLower(strings.TrimSpace(c.Format)) {
	case "", "auto", "json", "toml":
	default:
		return fmt.Errorf("format: unknown value %q (want auto, json, or toml)", c.Format)
	}
	return nil
}

func validateTool(tool, version string) error {
	if err := validateName("tool", tool); err != nil {
		return err
	}
	if strings.TrimSpace(version) == "" {
		return fmt.Errorf("tools[%q]: version is empty", tool)
	}
	if !utf8.ValidString(version) || !utf8.ValidString(tool) {
		return fmt.Errorf("tools[%q]: value is not valid UTF-8", tool)
	}
	for _, r := range tool + version {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("tools[%q]: contains a control character", tool)
		}
	}
	return nil
}

func (s *SkillSource) validate(name string) error {
	label := "skill_sources." + name
	if err := validateRepo(s.Repo); err != nil {
		return fmt.Errorf("%s: repo: %w", label, err)
	}
	if s.Ref != "" {
		if err := validateGitRef(s.Ref); err != nil {
			return fmt.Errorf("%s: ref: %w", label, err)
		}
	}
	if s.Subdir != "" && s.Subdir != "." {
		if err := validateSourcePath(s.Subdir); err != nil {
			return fmt.Errorf("%s: subdir: %w", label, err)
		}
	}
	if s.Local != "" {
		if err := validateLocalPath(s.Local); err != nil {
			return fmt.Errorf("%s: local: %w", label, err)
		}
	}
	return nil
}

func validateLocalPath(local string) error {
	if strings.TrimSpace(local) == "" {
		return errors.New("path is empty")
	}
	if !utf8.ValidString(local) {
		return fmt.Errorf("%q is not valid UTF-8", local)
	}
	for _, r := range local {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("%q contains a control character", local)
		}
	}
	if strings.HasPrefix(local, "-") {
		return fmt.Errorf("%q must not start with '-'", local)
	}
	if local != "~" && !strings.HasPrefix(local, "~/") && !filepath.IsAbs(local) {
		return fmt.Errorf("%q must be absolute or start with ~/", local)
	}
	return nil
}

func validateSkillSourceName(name string) error {
	if err := validateName("skill source", name); err != nil {
		return err
	}
	if err := validateSkillRef(name); err != nil {
		return fmt.Errorf("skill source %q: %w", name, err)
	}
	if strings.HasPrefix(name, "-") || strings.ContainsAny(name, " \t") {
		return fmt.Errorf("skill source name %q must not start with '-' or contain whitespace", name)
	}
	return nil
}

func validateRepo(repo string) error {
	if strings.TrimSpace(repo) == "" {
		return errors.New("repo is empty")
	}
	if !utf8.ValidString(repo) {
		return fmt.Errorf("%q is not valid UTF-8", repo)
	}
	for _, r := range repo {
		if r <= 0x20 || r == 0x7f {
			return fmt.Errorf("%q contains whitespace or a control character", repo)
		}
	}
	if strings.HasPrefix(repo, "-") {
		return fmt.Errorf("%q must not start with '-'", repo)
	}
	if strings.HasPrefix(repo, "github:") {
		slug := strings.TrimPrefix(repo, "github:")
		parts := strings.Split(slug, "/")
		if len(parts) != 2 || !isGitHubSlugPart(parts[0]) || !isGitHubSlugPart(parts[1]) {
			return fmt.Errorf("%q must be github:<owner>/<repo>", repo)
		}
	}
	return nil
}

func isGitHubSlugPart(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-', r == '.':
		default:
			return false
		}
	}
	return true
}

func validateGitRef(ref string) error {
	if !utf8.ValidString(ref) {
		return fmt.Errorf("%q is not valid UTF-8", ref)
	}
	for _, r := range ref {
		if r <= 0x20 || r == 0x7f {
			return fmt.Errorf("%q contains whitespace or a control character", ref)
		}
	}
	if strings.HasPrefix(ref, "-") {
		return fmt.Errorf("%q must not start with '-'", ref)
	}
	return nil
}

func validateName(kind, name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("%s name is empty", kind)
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("%s name %q contains a control character", kind, name)
		}
	}
	return nil
}

// validateSkillRef rejects references that cannot address one skill directory.
func validateSkillRef(ref string) error {
	if strings.TrimSpace(ref) == "" {
		return errors.New("empty skill name or pattern")
	}
	if ref == "." || ref == ".." || strings.ContainsAny(ref, "/\\") {
		return fmt.Errorf("skill name %q must be a single directory name", ref)
	}
	if strings.ContainsRune(ref, 0) {
		return fmt.Errorf("skill name %q contains a NUL byte", ref)
	}
	return nil
}

// validateSourcePath rejects manifest-relative source paths that could leave
// the botfiles root.
func validateSourcePath(p string) error {
	if p == "" {
		return errors.New("source path is empty")
	}
	if strings.ContainsRune(p, 0) || strings.ContainsRune(p, '\\') {
		return fmt.Errorf("source path %q contains an unsupported character", p)
	}
	if path.IsAbs(p) || filepath.IsAbs(p) {
		return fmt.Errorf("source path %q must be relative to the botfiles root", p)
	}
	if path.Clean(p) != p {
		return fmt.Errorf("source path %q is not clean (want %q)", p, path.Clean(p))
	}
	if p == "." || p == ".." || strings.HasPrefix(p, "../") {
		return fmt.Errorf("source path %q must stay inside the botfiles root", p)
	}
	return nil
}

// validateDestPath rejects destinations that are not clean, $HOME-relative
// paths.
func validateDestPath(p string) error {
	if p == "" {
		return errors.New("destination path is empty")
	}
	if strings.ContainsRune(p, 0) || strings.ContainsRune(p, '\\') {
		return fmt.Errorf("destination %q contains an unsupported character", p)
	}
	if path.IsAbs(p) || filepath.IsAbs(p) || strings.HasPrefix(p, "~") {
		return fmt.Errorf("destination %q must be relative to the target home", p)
	}
	if path.Clean(p) != p {
		return fmt.Errorf("destination %q is not clean (want %q)", p, path.Clean(p))
	}
	if p == "." || p == ".." || strings.HasPrefix(p, "../") {
		return fmt.Errorf("destination %q must stay inside the target home", p)
	}
	return nil
}

// sortedKeys returns a map's keys in sorted order for deterministic output.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
