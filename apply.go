package botfiles

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// Mode selects how a resolved plan lands in a target home.
type Mode int

const (
	// ModeLink symlinks files, directories, and skills into the target home
	// and rebuilds composed JSON as real files. It is the workstation default.
	ModeLink Mode = iota
	// ModeCopy copies everything into the target home and never consults or
	// writes host state. It is how Paddock builds a disposable home.
	ModeCopy
)

// String names the mode as the CLI spells it.
func (m Mode) String() string {
	switch m {
	case ModeLink:
		return "link"
	case ModeCopy:
		return "copy"
	}
	return "unknown"
}

// ParseMode reads a mode name.
func ParseMode(s string) (Mode, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "link":
		return ModeLink, nil
	case "copy":
		return ModeCopy, nil
	}
	return 0, fmt.Errorf("unknown mode %q (want link or copy)", s)
}

// ApplyOptions tunes one Apply call.
type ApplyOptions struct {
	// DryRun reports what would happen without touching the target home. In
	// link mode a dry run logs post_install scripts but never runs them.
	DryRun bool
	// SkipHooks suppresses the link-mode post_install scripts, for tests and
	// for a CLI --no-hooks run.
	SkipHooks bool
	// Logf, when set, receives one line per action. It is for CLI narration;
	// the library returns the same facts in Result.
	Logf func(format string, args ...any)
	// HomeDir, when set, is the path substituted for {HOME} when a compose
	// entry enables expand_home. Empty defaults to the Apply target directory.
	// Callers staging a disposable home on a host for a container (such as
	// Paddock) set HomeDir to the guest's $HOME.
	HomeDir string
	// Stdout and Stderr receive a post_install script's output. Nil means
	// os.Stdout and os.Stderr.
	Stdout io.Writer
	Stderr io.Writer
}

// Result summarizes what Apply did (or would do, for a dry run).
type Result struct {
	Mode Mode
	// Links are the destinations written, in sorted order.
	Links []string
	// Composed are the destinations rendered, in sorted order.
	Composed []string
	// Pruned are the stale symlinks removed, in sorted order.
	Pruned []string
	// Skipped names actions that were already up to date.
	Skipped []string
	// Hooks are the post_install scripts that ran (or would run, for a dry
	// run), as botfiles-root-relative paths.
	Hooks []string
	// SkippedHarnesses are the harness layers a link-mode only_if_exists gate
	// dropped, in selection order.
	SkippedHarnesses []string
	// SkippedHooks are the post_install scripts a dry run or SkipHooks left
	// alone.
	SkippedHooks int
}

func (r *Result) logf(opts ApplyOptions, format string, args ...any) {
	if opts.Logf != nil {
		opts.Logf(format, args...)
	}
}

// Apply installs the resolved plan into targetHome. Link mode additionally
// applies [workstation] entries and runs post_install hooks; copy mode ignores
// both so a disposable home stays portable and hook-free.
func (r *Resolved) Apply(targetHome string, mode Mode, opts ApplyOptions) (*Result, error) {
	if r == nil || r.Manifest == nil {
		return nil, errors.New("botfiles: nil resolved plan")
	}
	if strings.TrimSpace(targetHome) == "" {
		return nil, errors.New("botfiles: no target home given")
	}
	home, err := filepath.Abs(targetHome)
	if err != nil {
		return nil, fmt.Errorf("botfiles: resolve target home %q: %w", targetHome, err)
	}
	if !opts.DryRun {
		if err := ensureDir(home, 0o700); err != nil {
			return nil, err
		}
	}

	if mode != ModeLink && mode != ModeCopy {
		return nil, fmt.Errorf("botfiles: unknown mode %v", mode)
	}

	res := &Result{Mode: mode}
	plan, err := r.plan(home, mode, opts, res)
	if err != nil {
		return nil, err
	}

	for _, link := range plan.Links {
		dest := filepath.Join(home, filepath.FromSlash(link.Dest))
		if err := r.applyLink(home, dest, link, mode, opts, res); err != nil {
			return nil, err
		}
	}

	for _, c := range plan.Composed {
		dest := filepath.Join(home, filepath.FromSlash(c.Dest))
		var existing []byte
		if mode == ModeLink && c.PreserveExisting {
			data, err := os.ReadFile(dest)
			switch {
			case err == nil:
				existing = data
			case errors.Is(err, os.ErrNotExist):
			default:
				return nil, fmt.Errorf("compose %s: read existing %s: %w", c.Dest, dest, err)
			}
		}
		homeForExpand := home
		if opts.HomeDir != "" {
			homeForExpand = opts.HomeDir
		}
		data, err := renderCompose(c, existing, mode, homeForExpand)
		if err != nil {
			return nil, err
		}
		perm, dirPerm := os.FileMode(0o600), os.FileMode(0o700)
		if mode == ModeLink {
			perm, dirPerm = 0o644, 0o755
		}
		if opts.DryRun {
			res.Composed = append(res.Composed, c.Dest)
			res.logf(opts, "would compose %s", c.Dest)
			continue
		}
		if changed, err := writeIfChanged(dest, data, perm, dirPerm); err != nil {
			return nil, fmt.Errorf("compose %s: %w", c.Dest, err)
		} else if !changed {
			res.Skipped = append(res.Skipped, c.Dest)
			res.logf(opts, "unchanged compose %s", c.Dest)
			continue
		}
		res.Composed = append(res.Composed, c.Dest)
		res.logf(opts, "compose %s", c.Dest)
	}

	if mode == ModeLink {
		for _, dir := range plan.SkillsDirs {
			pruned, err := r.pruneSkills(home, dir, plan, opts, res)
			if err != nil {
				return nil, err
			}
			res.Pruned = append(res.Pruned, pruned...)
		}
		if err := r.runPostInstall(plan, home, opts, res); err != nil {
			return nil, err
		}
	}

	sort.Strings(res.Links)
	sort.Strings(res.Composed)
	sort.Strings(res.Pruned)
	sort.Strings(res.Skipped)
	sort.Strings(res.Hooks)
	return res, nil
}

// Plan is a resolved plan as it applies to one target home in one mode. It is
// what Apply walks, and what Check verifies, so both see the same
// only_if_exists decisions.
type Plan struct {
	Mode     Mode
	Links    []Link
	Composed []Compose
	// SkillsDirs are the managed skills directories that survive gating.
	SkillsDirs []string
	// SkippedHarnesses are the link-mode only_if_exists gates that were closed,
	// in selection order.
	SkippedHarnesses []string
	// PostInstall are the [workstation] hooks a link-mode apply runs.
	PostInstall []string

	// keepSkills is the per-skills-dir skill-name set the pruner must preserve.
	keepSkills map[string]map[string]bool
}

// Plan returns the view of the resolved plan that applies to targetHome in
// mode. In link mode, a harness whose only_if_exists path is absent is dropped
// from every list, and [workstation] entries are added. Copy mode keeps every
// harness and adds nothing workstation-specific, so a disposable home stays
// portable and hook-free.
func (r *Resolved) Plan(targetHome string, mode Mode) (*Plan, error) {
	if r == nil || r.Manifest == nil {
		return nil, errors.New("botfiles: nil resolved plan")
	}
	if mode != ModeLink && mode != ModeCopy {
		return nil, fmt.Errorf("botfiles: unknown mode %v", mode)
	}
	home, err := filepath.Abs(targetHome)
	if err != nil {
		return nil, fmt.Errorf("botfiles: resolve target home %q: %w", targetHome, err)
	}
	p := &Plan{Mode: mode, keepSkills: map[string]map[string]bool{}}

	if mode == ModeCopy {
		p.Links = r.Links
		p.Composed = r.Composed
		p.SkillsDirs = r.SkillsDirs
		return p, nil
	}

	skipped := map[string]bool{}
	for _, name := range r.Select.Harnesses {
		label := "harnesses." + name
		gate := r.gates[label]
		if gate == "" {
			continue
		}
		if err := validateDestPath(gate); err != nil {
			skipped[label] = true
			p.SkippedHarnesses = append(p.SkippedHarnesses, name)
			continue
		}
		if _, lerr := os.Lstat(filepath.Join(home, filepath.FromSlash(gate))); lerr != nil {
			skipped[label] = true
			p.SkippedHarnesses = append(p.SkippedHarnesses, name)
		}
	}
	var skip func(string) bool
	if len(skipped) > 0 {
		skip = func(label string) bool { return skipped[label] }
	}

	for _, link := range r.Links {
		if kept, ok := link.without(skip); ok {
			p.Links = append(p.Links, kept)
		}
	}
	for _, c := range r.Composed {
		if kept, ok := c.without(skip); ok {
			p.Composed = append(p.Composed, kept)
		}
	}
	for _, dir := range r.SkillsDirs {
		alive := false
		for _, label := range r.skillsDirLayers[dir] {
			if !skipped[label] {
				alive = true
				break
			}
		}
		if alive {
			p.SkillsDirs = append(p.SkillsDirs, dir)
		}
	}
	for _, link := range p.Links {
		if link.Kind != KindSkill {
			continue
		}
		if p.keepSkills[link.SkillsDir] == nil {
			p.keepSkills[link.SkillsDir] = map[string]bool{}
		}
		p.keepSkills[link.SkillsDir][path.Base(link.Dest)] = true
	}

	w, err := r.Manifest.resolveWorkstation()
	if err != nil {
		return nil, err
	}
	if err := checkWorkstationConflicts(r, w); err != nil {
		return nil, err
	}
	if w != nil {
		p.Links = append(p.Links, w.Links...)
		p.Composed = append(p.Composed, w.Composed...)
		p.PostInstall = w.PostInstall
	}
	return p, nil
}

// plan converts a Plan view into the apply-time bookkeeping plus one log line
// per skipped harness.
func (r *Resolved) plan(home string, mode Mode, opts ApplyOptions, res *Result) (*Plan, error) {
	view, err := r.Plan(home, mode)
	if err != nil {
		return nil, err
	}
	for _, name := range view.SkippedHarnesses {
		res.SkippedHarnesses = append(res.SkippedHarnesses, name)
		gate := r.gates["harnesses."+name]
		res.logf(opts, "skip harnesses.%s: %s is absent in the target home", name, gate)
	}
	return view, nil
}

// runPostInstall executes the [workstation] post_install scripts in order. A
// dry run and SkipHooks log the scripts without running them.
func (r *Resolved) runPostInstall(p *Plan, home string, opts ApplyOptions, res *Result) error {
	if len(p.PostInstall) == 0 {
		return nil
	}
	root := r.Manifest.root
	for _, script := range p.PostInstall {
		rel := relSlash(root, script)
		if opts.DryRun {
			res.SkippedHooks++
			res.logf(opts, "would run %s", rel)
			continue
		}
		if opts.SkipHooks {
			res.SkippedHooks++
			res.logf(opts, "skip hook %s (--no-hooks)", rel)
			continue
		}
		if err := r.runHook(script, home, opts); err != nil {
			return err
		}
		res.Hooks = append(res.Hooks, rel)
		res.logf(opts, "run %s", rel)
	}
	return nil
}

// runHook invokes one post_install script with the botfiles environment.
func (r *Resolved) runHook(script, home string, opts ApplyOptions) error {
	info, err := os.Lstat(script)
	if err != nil {
		return fmt.Errorf("post_install %s: %w", filepath.Base(script), err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("post_install %s: not a regular file", filepath.Base(script))
	}
	executable := info.Mode().Perm()&0o100 != 0
	shSuffixed := strings.HasSuffix(strings.ToLower(script), ".sh")
	if !executable && !shSuffixed {
		return fmt.Errorf("post_install %s is not executable; chmod +x it or name it *.sh", filepath.Base(script))
	}

	var cmd *exec.Cmd
	if executable {
		cmd = exec.Command(script)
	} else {
		cmd = exec.Command("/bin/sh", script)
	}
	cmd.Dir = home
	cmd.Env = append(os.Environ(),
		"BOTFILES_DIR="+r.Manifest.root,
		"BOTFILES_TARGET="+home,
		"BOTFILES_HARNESSES="+strings.Join(r.Select.Harnesses, ","),
		"BOTFILES_VARIANTS="+strings.Join(r.Select.Variants, ","),
		"BOTFILES_MODE=link",
	)
	stdout, stderr := opts.Stdout, opts.Stderr
	if stdout == nil {
		stdout = os.Stdout
	}
	if stderr == nil {
		stderr = os.Stderr
	}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("post_install %s: %w", filepath.Base(script), err)
	}
	return nil
}

// relSlash names an absolute path relative to root, with slashes.
func relSlash(root, abs string) string {
	if rel, err := filepath.Rel(root, abs); err == nil {
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(abs)
}

func (r *Resolved) applyLink(home, dest string, link Link, mode Mode, opts ApplyOptions, res *Result) error {
	if opts.DryRun {
		res.Links = append(res.Links, link.Dest)
		if mode == ModeCopy {
			res.logf(opts, "would copy %s <- %s", link.Dest, link.Source)
		} else {
			res.logf(opts, "would link %s -> %s", link.Dest, link.Source)
		}
		return nil
	}
	if link.Kind == KindSkill {
		if err := rejectSymlinkAncestors(home, filepath.Join(home, filepath.FromSlash(link.SkillsDir))); err != nil {
			return fmt.Errorf("%s: %w", link.Dest, err)
		}
	}
	if err := ensureDestParent(home, dest, mode); err != nil {
		return fmt.Errorf("%s: %w", link.Dest, err)
	}
	if mode == ModeCopy {
		if err := replaceExisting(dest, link.Kind); err != nil {
			return fmt.Errorf("%s: %w", link.Dest, err)
		}
		if link.Kind == KindFile {
			if err := copyFile(link.Source, dest, 0o600); err != nil {
				return fmt.Errorf("%s: %w", link.Dest, err)
			}
		} else {
			copyRoot := link.sourceRoot
			if copyRoot == "" {
				copyRoot = r.Manifest.root
			}
			if err := copyTree(link.Source, dest, copyRoot); err != nil {
				return fmt.Errorf("%s: %w", link.Dest, err)
			}
		}
		res.Links = append(res.Links, link.Dest)
		res.logf(opts, "copy %s <- %s", link.Dest, link.Source)
		return nil
	}

	if info, err := os.Lstat(dest); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			current, err := os.Readlink(dest)
			if err != nil {
				return fmt.Errorf("%s: read existing link: %w", link.Dest, err)
			}
			if filepath.Clean(current) == filepath.Clean(link.Source) {
				res.Skipped = append(res.Skipped, link.Dest)
				res.logf(opts, "unchanged link %s", link.Dest)
				return nil
			}
			if err := os.Remove(dest); err != nil {
				return fmt.Errorf("%s: remove stale link: %w", link.Dest, err)
			}
		} else {
			return fmt.Errorf("%s exists and is not a symlink; move it aside so botfiles can manage it", link.Dest)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s: %w", link.Dest, err)
	}

	if err := os.Symlink(link.Source, dest); err != nil {
		return fmt.Errorf("%s: link to %s: %w", link.Dest, link.Source, err)
	}
	res.Links = append(res.Links, link.Dest)
	res.logf(opts, "link %s -> %s", link.Dest, link.Source)
	return nil
}

// pruneSkills removes orphan symlinks inside one managed skills directory.
// Symlinks targeting <root>/skills, <root>/.skill-sources, or a declared local
// checkout's skills directory are candidates; regular files, directories, and
// links elsewhere are never touched.
func (r *Resolved) pruneSkills(home, skillsDir string, p *Plan, opts ApplyOptions, res *Result) ([]string, error) {
	target := filepath.Join(home, filepath.FromSlash(skillsDir))
	if err := rejectSymlinkAncestors(home, target); err != nil {
		return nil, fmt.Errorf("prune %s: %w", skillsDir, err)
	}
	entries, err := os.ReadDir(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("prune %s: %w", skillsDir, err)
	}
	keep := p.keepSkills[skillsDir]
	managedRoots := r.Manifest.managedSkillRoots()
	pruned := []string{}
	for _, entry := range entries {
		if keep[entry.Name()] {
			continue
		}
		if entry.Type()&os.ModeSymlink == 0 {
			continue
		}
		full := filepath.Join(target, entry.Name())
		if !linkTargetsManagedSkills(managedRoots, target, entry.Name()) {
			continue
		}
		dest := path.Join(skillsDir, entry.Name())
		if opts.DryRun {
			pruned = append(pruned, dest)
			res.logf(opts, "would prune %s", dest)
			continue
		}
		if err := os.Remove(full); err != nil {
			return nil, fmt.Errorf("prune %s: %w", dest, err)
		}
		pruned = append(pruned, dest)
		res.logf(opts, "prune %s", dest)
	}
	return pruned, nil
}

func (m *Manifest) managedSkillRoots() []string {
	roots := []string{
		filepath.Join(m.root, "skills"),
		filepath.Join(m.root, SkillSourcesDir),
	}
	for _, name := range m.SkillSourceNames() {
		src := m.SkillSources[name]
		if src == nil || src.Local == "" {
			continue
		}
		p, ok, err := m.localSkillCheckout(name)
		if err != nil {
			continue
		}
		subdir := src.EffectiveSubdir()
		skillsRoot := filepath.Join(p, filepath.FromSlash(subdir))
		roots = append(roots, skillsRoot)
		if !ok {
			continue
		}
		realRepo, err := filepath.EvalSymlinks(p)
		if err != nil {
			continue
		}
		if subdir == "." {
			if realRepo != skillsRoot {
				roots = append(roots, realRepo)
			}
			continue
		}
		if real, err := skillSubdirRealPath(realRepo, subdir, filepath.ToSlash(p)); err == nil && real != skillsRoot {
			roots = append(roots, real)
		}
	}
	return roots
}

// linkTargetsManagedSkills reports whether one symlink's target lies inside a
// botfiles-managed skills tree (<root>/skills, <root>/.skill-sources, or a
// declared local checkout's skills directory). Both the literal target and the
// resolved target are checked so dangling links and links chained through a
// local skill-source symlink are still recognized.
func linkTargetsManagedSkills(roots []string, linkDir, name string) bool {
	full := filepath.Join(linkDir, name)
	info, err := os.Lstat(full)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return false
	}
	if raw, err := os.Readlink(full); err == nil {
		if !filepath.IsAbs(raw) {
			raw = filepath.Join(linkDir, raw)
		}
		raw = filepath.Clean(raw)
		for _, root := range roots {
			if inside, _ := isInside(root, raw); inside {
				return true
			}
		}
	}
	if real, err := filepath.EvalSymlinks(full); err == nil {
		for _, root := range roots {
			if inside, _ := isInside(root, real); inside {
				return true
			}
		}
	}
	return false
}

// ensureDestParent creates the destination's parent directories inside home.
// Copy mode additionally refuses a symlinked parent, because a disposable home
// must not write through a link into the host filesystem.
func ensureDestParent(home, dest string, mode Mode) error {
	parent := filepath.Dir(dest)
	inside, err := isInside(home, parent)
	if err != nil {
		return err
	}
	if !inside {
		return fmt.Errorf("destination escapes the target home")
	}
	perm := os.FileMode(0o755)
	if mode == ModeCopy {
		perm = 0o700
		if err := rejectSymlinkAncestors(home, parent); err != nil {
			return err
		}
	}
	return ensureDir(parent, perm)
}

// rejectSymlinkAncestors fails when any existing component between home and dir
// is a symlink.
func rejectSymlinkAncestors(home, dir string) error {
	rel, err := filepath.Rel(home, dir)
	if err != nil {
		return err
	}
	cur := home
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s is a symlink; requires a real directory", cur)
		}
	}
	return nil
}

func ensureDir(dir string, perm os.FileMode) error {
	info, err := os.Stat(dir)
	if err == nil {
		if !info.IsDir() {
			return fmt.Errorf("%s exists and is not a directory", dir)
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.MkdirAll(dir, perm)
}

// replaceExisting removes a symlink or file at dest so a real entry can take
// its place. A real directory is kept when a tree is being copied into it, and
// refused otherwise so a file never overwrites a directory.
func replaceExisting(dest string, kind Kind) error {
	info, err := os.Lstat(dest)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
		if kind != KindFile {
			return nil
		}
		return fmt.Errorf("%s exists and is a directory; botfiles manages a file there", dest)
	}
	if info.Mode()&os.ModeSymlink == 0 && !info.Mode().IsRegular() {
		return fmt.Errorf("%s is a special file; refusing to replace it", dest)
	}
	return os.Remove(dest)
}

func writeIfChanged(dest string, data []byte, perm, dirPerm os.FileMode) (bool, error) {
	if info, err := os.Lstat(dest); err == nil {
		if info.Mode()&os.ModeSymlink == 0 && !info.IsDir() {
			old, err := os.ReadFile(dest)
			if err == nil && string(old) == string(data) {
				return false, nil
			}
		} else if info.IsDir() {
			return false, fmt.Errorf("%s exists and is a directory", dest)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err := writeFileAtomic(dest, data, perm, dirPerm); err != nil {
		return false, err
	}
	return true, nil
}

// copyFile writes src to dest with the given base permissions, preserving the
// executable bit for the owner. The source must be a regular file.
func copyFile(src, dest string, perm os.FileMode) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", src)
	}
	if info.Mode()&0o100 != 0 {
		perm |= 0o100
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Chmod(perm); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// copyTree copies src to dest, creating directories private and files 0600 with
// the owner execute bit preserved. Symlinks that resolve strictly inside root
// are dereferenced into real files or directories; any symlink that escapes
// root, dangles, or forms a directory cycle fails closed.
func copyTree(src, dest, root string) error {
	realSrc, err := filepath.EvalSymlinks(src)
	if err != nil {
		return err
	}
	return copyTreeWalk(realSrc, dest, root, map[string]bool{realSrc: true})
}

func copyTreeWalk(src, dest, root string, active map[string]bool) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dest, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dest, 0o700); err != nil {
		return err
	}
	for _, entry := range entries {
		cur := filepath.Join(src, entry.Name())
		out := filepath.Join(dest, entry.Name())
		info, err := os.Lstat(cur)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			real, err := filepath.EvalSymlinks(cur)
			if err != nil {
				return fmt.Errorf("refusing to copy dangling symlink %s: %w", cur, err)
			}
			inside, err := isInside(root, real)
			if err != nil {
				return err
			}
			if !inside {
				return fmt.Errorf("refusing to copy symlink %s: target %s escapes source root", cur, real)
			}
			targetInfo, err := os.Stat(real)
			if err != nil {
				return err
			}
			switch {
			case targetInfo.IsDir():
				if active[real] {
					return fmt.Errorf("refusing to copy symlink %s: directory cycle at %s", cur, real)
				}
				active[real] = true
				err := copyTreeWalk(real, out, root, active)
				delete(active, real)
				if err != nil {
					return err
				}
			case targetInfo.Mode().IsRegular():
				if err := copyFile(real, out, 0o600); err != nil {
					return err
				}
			default:
				return fmt.Errorf("refusing to copy symlink %s to special file (%s)", cur, targetInfo.Mode())
			}
			continue
		}
		switch {
		case info.IsDir():
			active[cur] = true
			err := copyTreeWalk(cur, out, root, active)
			delete(active, cur)
			if err != nil {
				return err
			}
		case info.Mode().IsRegular():
			if err := copyFile(cur, out, 0o600); err != nil {
				return err
			}
		default:
			return fmt.Errorf("refusing to copy special file %s (%s)", cur, info.Mode())
		}
	}
	return nil
}
