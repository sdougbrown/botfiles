package botfiles

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// FetchOptions tunes a Fetch call.
type FetchOptions struct {
	// Sources, when non-empty, limits fetching to these declared skill source
	// names. Empty fetches every source declared in [skill_sources].
	Sources []string
	// DryRun reports what would happen without cloning or updating repos.
	DryRun bool
	// Logf, when set, receives one line per source action.
	Logf func(format string, args ...any)
}

// FetchResult summarizes what Fetch did (or would do, for a dry run).
type FetchResult struct {
	// Cloned lists source names that were freshly cloned.
	Cloned []string
	// Updated lists source names that were fetched and checked out.
	Updated []string
	// Linked lists source names linked to their declared Local checkout (or
	// that would be linked, for a dry run).
	Linked []string
	// Skipped lists source names left alone (such as local symlink checkouts).
	Skipped []string
}

func (r *FetchResult) logf(opts FetchOptions, format string, args ...any) {
	if opts.Logf != nil {
		opts.Logf(format, args...)
	}
}

// ResolveRepoURL expands shorthand repository coordinates (currently
// github:<owner>/<repo>) into a git clone URL. Full URLs and local paths are
// returned unchanged.
func ResolveRepoURL(repo string) string {
	if strings.HasPrefix(repo, "github:") {
		slug := strings.TrimSuffix(strings.TrimPrefix(repo, "github:"), ".git")
		return "https://github.com/" + slug + ".git"
	}
	return repo
}

// Fetch materializes declared [skill_sources] repositories under
// <root>/.skill-sources/<name>. A live symlink at that path is treated as a
// local checkout and skipped. A dangling symlink to a missing declared Local
// path is replaced by a clone; real repositories are fetched and checked out
// to the declared ref.
func (m *Manifest) Fetch(opts FetchOptions) (*FetchResult, error) {
	if m == nil || m.dir == "" {
		return nil, errors.New("botfiles: manifest has no directory; load it with Load to fetch")
	}

	names, err := m.selectSkillSources(opts.Sources)
	if err != nil {
		return nil, err
	}
	res := &FetchResult{}
	if len(names) == 0 {
		return res, nil
	}

	baseDir := filepath.Join(m.root, SkillSourcesDir)
	if err := m.ensureSkillSourcesBaseDir(); err != nil {
		return nil, err
	}

	for _, name := range names {
		src := m.SkillSources[name]
		url := ResolveRepoURL(src.Repo)
		dest := filepath.Join(baseDir, name)

		info, err := os.Lstat(dest)
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			if _, serr := os.Stat(dest); serr != nil && src.Local != "" {
				if localPath, lerr := src.expandedLocal(); lerr == nil && localPath != "" {
					if target, rerr := os.Readlink(dest); rerr == nil && filepath.Clean(target) == localPath {
						if opts.DryRun {
							res.Cloned = append(res.Cloned, name)
							res.logf(opts, "would replace stale local link %s (%s)", name, formatSourceRef(url, src.Ref))
							continue
						}
						if rmErr := os.Remove(dest); rmErr != nil {
							return nil, fmt.Errorf("skill_sources.%s: remove stale local link %s: %w", name, dest, rmErr)
						}
						info, err = os.Lstat(dest)
					}
				}
			}
		}
		switch {
		case err == nil && info.Mode()&os.ModeSymlink != 0:
			target, rerr := os.Readlink(dest)
			if rerr != nil {
				return nil, fmt.Errorf("skill_sources.%s: read symlink %s: %w", name, dest, rerr)
			}
			if _, serr := os.Stat(dest); serr != nil {
				return nil, fmt.Errorf("skill_sources.%s: local symlink %s -> %s is broken: %w", name, dest, target, serr)
			}
			if _, _, serr := m.skillSourceRoot(name); serr != nil {
				return nil, serr
			}
			res.Skipped = append(res.Skipped, name)
			res.logf(opts, "skip %s (local symlink -> %s)", name, target)

		case errors.Is(err, os.ErrNotExist):
			linked, lerr := m.linkLocalSkillSource(name, opts.DryRun, opts.Logf)
			if lerr != nil {
				return nil, lerr
			}
			if linked {
				res.Linked = append(res.Linked, name)
				continue
			}
			if opts.DryRun {
				res.Cloned = append(res.Cloned, name)
				res.logf(opts, "would clone %s (%s)", name, formatSourceRef(url, src.Ref))
				continue
			}
			if err := os.MkdirAll(baseDir, 0o755); err != nil {
				return nil, fmt.Errorf("skill_sources.%s: create %s: %w", name, baseDir, err)
			}
			if err := runGit("", "clone", "--no-checkout", "--", url, dest); err != nil {
				return nil, fmt.Errorf("skill_sources.%s: git clone: %w", name, err)
			}
			if err := checkoutSourceRef(dest, src.Ref); err != nil {
				_ = os.RemoveAll(dest)
				return nil, fmt.Errorf("skill_sources.%s: checkout: %w", name, err)
			}
			if _, _, serr := m.skillSourceRoot(name); serr != nil {
				_ = os.RemoveAll(dest)
				return nil, serr
			}
			res.Cloned = append(res.Cloned, name)
			res.logf(opts, "clone %s (%s)", name, formatSourceRef(url, src.Ref))

		case err == nil && info.IsDir():
			if _, gerr := os.Stat(filepath.Join(dest, ".git")); gerr != nil {
				return nil, fmt.Errorf("skill_sources.%s: %s exists and is not a git repository or symlink", name, dest)
			}
			if err := requireCleanWorktree(dest); err != nil {
				return nil, fmt.Errorf("skill_sources.%s: %w", name, err)
			}
			curURL, err := readRemoteOrigin(dest)
			if err != nil {
				return nil, fmt.Errorf("skill_sources.%s: %w", name, err)
			}
			if opts.DryRun {
				res.Updated = append(res.Updated, name)
				res.logf(opts, "would update %s (%s)", name, formatSourceRef(url, src.Ref))
				continue
			}
			if curURL != url {
				if err := runGit(dest, "remote", "set-url", "origin", url); err != nil {
					return nil, fmt.Errorf("skill_sources.%s: update origin remote: %w", name, err)
				}
			}
			if err := runGit(dest, "fetch", "--tags", "--prune", "--prune-tags", "origin"); err != nil {
				return nil, fmt.Errorf("skill_sources.%s: git fetch: %w", name, err)
			}
			if err := checkoutSourceRef(dest, src.Ref); err != nil {
				return nil, fmt.Errorf("skill_sources.%s: checkout: %w", name, err)
			}
			if _, _, serr := m.skillSourceRoot(name); serr != nil {
				return nil, serr
			}
			res.Updated = append(res.Updated, name)
			res.logf(opts, "update %s (%s)", name, formatSourceRef(url, src.Ref))

		case err == nil:
			return nil, fmt.Errorf("skill_sources.%s: %s exists and is not a directory or symlink", name, dest)

		default:
			return nil, fmt.Errorf("skill_sources.%s: stat %s: %w", name, dest, err)
		}
	}

	sort.Strings(res.Cloned)
	sort.Strings(res.Updated)
	sort.Strings(res.Linked)
	sort.Strings(res.Skipped)
	return res, nil
}

// LinkLocalSkillSources creates <root>/.skill-sources/<name> symlinks for
// declared skill sources whose Local checkout exists. When sources are named,
// only those sources are considered; empty means every declared source.
// Existing entries and sources without an existing Local checkout are left
// alone. It never clones or updates repositories. It returns the source names
// that were linked.
func (m *Manifest) LinkLocalSkillSources(sources ...string) ([]string, error) {
	if m == nil || m.dir == "" {
		return nil, errors.New("botfiles: manifest has no directory; load it with Load to link local skill sources")
	}
	names, err := m.selectSkillSources(sources)
	if err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return []string{}, nil
	}
	linked := []string{}
	for _, name := range names {
		ok, err := m.linkLocalSkillSource(name, false, nil)
		if err != nil {
			_ = m.RemoveSkillSourceLinks(linked...)
			return nil, err
		}
		if ok {
			linked = append(linked, name)
		}
	}
	sort.Strings(linked)
	return linked, nil
}

// RemoveSkillSourceLinks removes <root>/.skill-sources/<name> symlinks that
// point at the source's declared Local checkout. Real entries and links to other
// paths are left alone.
func (m *Manifest) RemoveSkillSourceLinks(names ...string) error {
	if m == nil || m.dir == "" {
		return errors.New("botfiles: manifest has no directory; load it with Load to remove skill source links")
	}
	for _, name := range names {
		src, ok := m.SkillSources[name]
		if !ok {
			return fmt.Errorf("botfiles: unknown skill source %q (declared: %s)", name, strings.Join(m.SkillSourceNames(), ", "))
		}
		if src == nil || src.Local == "" {
			continue
		}
		localPath, err := src.expandedLocal()
		if err != nil {
			return fmt.Errorf("skill_sources.%s: %w", name, err)
		}
		dest := filepath.Join(m.root, SkillSourcesDir, name)
		info, err := os.Lstat(dest)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("skill_sources.%s: stat %s: %w", name, dest, err)
		}
		if info.Mode()&os.ModeSymlink == 0 {
			continue
		}
		target, err := os.Readlink(dest)
		if err != nil {
			return fmt.Errorf("skill_sources.%s: read symlink %s: %w", name, dest, err)
		}
		if filepath.Clean(target) != localPath {
			continue
		}
		if err := os.Remove(dest); err != nil {
			return fmt.Errorf("skill_sources.%s: remove %s: %w", name, dest, err)
		}
	}
	return nil
}

// ensureSkillSourcesBaseDir rejects a .skill-sources entry that cannot hold
// real source links. It does not create the directory.
func (m *Manifest) ensureSkillSourcesBaseDir() error {
	baseDir := filepath.Join(m.root, SkillSourcesDir)
	if info, err := os.Lstat(baseDir); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("botfiles: %s is a symlink; requires a real directory", baseDir)
		}
		if !info.IsDir() {
			return fmt.Errorf("botfiles: %s exists and is not a directory", baseDir)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("botfiles: stat %s: %w", baseDir, err)
	}
	return nil
}

// localSkillCheckout reports whether a declared Local checkout exists and is a
// git repository. A missing path reports ok=false so callers fall back to the
// fetched source; other problems fail closed.
func (m *Manifest) localSkillCheckout(name string) (path string, ok bool, err error) {
	ss, declared := m.SkillSources[name]
	if !declared || ss == nil || ss.Local == "" {
		return "", false, nil
	}
	path, err = ss.expandedLocal()
	if err != nil {
		return "", false, fmt.Errorf("skill_sources.%s: %w", name, err)
	}
	info, statErr := os.Stat(path)
	if errors.Is(statErr, os.ErrNotExist) {
		return path, false, nil
	}
	if statErr != nil {
		return "", false, fmt.Errorf("skill_sources.%s: local path %s: %w", name, path, statErr)
	}
	if !info.IsDir() {
		return "", false, fmt.Errorf("skill_sources.%s: local path %s is not a directory", name, path)
	}
	if _, gitErr := os.Stat(filepath.Join(path, ".git")); gitErr != nil {
		return "", false, fmt.Errorf("skill_sources.%s: local path %s is not a git repository", name, path)
	}
	if subdir := ss.EffectiveSubdir(); subdir != "." {
		realRepo, rerr := filepath.EvalSymlinks(path)
		if rerr != nil {
			return "", false, fmt.Errorf("skill_sources.%s: local path %s: %w", name, path, rerr)
		}
		if _, serr := skillSubdirRealPath(realRepo, subdir, filepath.ToSlash(path)); serr != nil {
			return "", false, fmt.Errorf("skill source %q: %w", name, serr)
		}
	}
	return path, true, nil
}

// linkLocalSkillSource links <root>/.skill-sources/<name> to the declared Local
// checkout when that checkout exists and the destination is absent. It reports
// whether it linked (or, with dryRun, would link) the source.
func (m *Manifest) linkLocalSkillSource(name string, dryRun bool, logf func(string, ...any)) (bool, error) {
	localPath, ok, err := m.localSkillCheckout(name)
	if err != nil {
		return false, err
	}
	if !ok {
		return false, nil
	}
	dest := filepath.Join(m.root, SkillSourcesDir, name)
	if _, err := os.Lstat(dest); err == nil {
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("skill_sources.%s: stat %s: %w", name, dest, err)
	}
	if dryRun {
		if logf != nil {
			logf("would link %s (local -> %s)", name, localPath)
		}
		return true, nil
	}
	if err := m.ensureSkillSourcesBaseDir(); err != nil {
		return false, err
	}
	baseDir := filepath.Join(m.root, SkillSourcesDir)
	if err := os.MkdirAll(baseDir, 0o755); err != nil {
		return false, fmt.Errorf("skill_sources.%s: create %s: %w", name, baseDir, err)
	}
	if err := os.Symlink(localPath, dest); err != nil {
		return false, fmt.Errorf("skill_sources.%s: link %s -> %s: %w", name, dest, localPath, err)
	}
	if _, _, err := m.skillSourceRoot(name); err != nil {
		_ = os.Remove(dest)
		return false, err
	}
	if logf != nil {
		logf("link %s (local -> %s)", name, localPath)
	}
	return true, nil
}

func (m *Manifest) selectSkillSources(requested []string) ([]string, error) {
	if len(requested) == 0 {
		return m.SkillSourceNames(), nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(requested))
	for _, name := range requested {
		if _, ok := m.SkillSources[name]; !ok {
			return nil, fmt.Errorf("botfiles: unknown skill source %q (declared: %s)", name, strings.Join(m.SkillSourceNames(), ", "))
		}
		if seen[name] {
			return nil, fmt.Errorf("botfiles: skill source %q selected more than once", name)
		}
		seen[name] = true
		out = append(out, name)
	}
	return out, nil
}

func formatSourceRef(url, ref string) string {
	if ref == "" {
		return url
	}
	return url + " @ " + ref
}

func requireCleanWorktree(dir string) error {
	status, err := gitOutput(dir, "status", "--porcelain")
	if err != nil {
		return fmt.Errorf("check worktree status: %w", err)
	}
	if strings.TrimSpace(status) != "" {
		return fmt.Errorf("%s has uncommitted or untracked changes; clean it or replace it with a symlink to your checkout", dir)
	}
	return nil
}

func readRemoteOrigin(dir string) (string, error) {
	cur, err := gitOutput(dir, "remote", "get-url", "origin")
	if err != nil {
		return "", fmt.Errorf("read origin remote: %w", err)
	}
	return strings.TrimSpace(cur), nil
}

// checkoutSourceRef resolves ref to a commit SHA and checks it out detached.
// It checks origin branches and tags before raw SHAs, so a stale local
// refs/heads/<branch> from git clone cannot mask a deleted remote branch.
func checkoutSourceRef(dir, ref string) error {
	if ref == "" {
		if err := runGit(dir, "remote", "set-head", "origin", "--auto"); err != nil {
			return fmt.Errorf("resolve origin/HEAD: %w", err)
		}
		sha, err := gitOutput(dir, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/HEAD^{commit}")
		if err != nil {
			return fmt.Errorf("resolve origin/HEAD commit: %w", err)
		}
		return runGit(dir, "checkout", "--detach", strings.TrimSpace(sha), "--")
	}

	for _, candidate := range []string{
		"refs/remotes/origin/" + ref + "^{commit}",
		"refs/tags/" + ref + "^{commit}",
	} {
		if sha, err := gitOutput(dir, "rev-parse", "--verify", "--quiet", candidate); err == nil {
			return runGit(dir, "checkout", "--detach", strings.TrimSpace(sha), "--")
		}
	}

	if isHexSHA(ref) || strings.HasPrefix(ref, "refs/") {
		if sha, err := gitOutput(dir, "rev-parse", "--verify", "--quiet", ref+"^{commit}"); err == nil {
			return runGit(dir, "checkout", "--detach", strings.TrimSpace(sha), "--")
		}
	}

	return fmt.Errorf("ref %q not found in origin", ref)
}

func isHexSHA(s string) bool {
	if len(s) < 4 || len(s) > 64 {
		return false
	}
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'f', r >= 'A' && r <= 'F':
		default:
			return false
		}
	}
	return true
}

func runGit(dir string, args ...string) error {
	_, err := gitOutput(dir, args...)
	return err
}

func gitOutput(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = cleanGitEnv(os.Environ())
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(out.String())
		if msg != "" {
			return "", fmt.Errorf("%w: %s", err, msg)
		}
		return "", err
	}
	return out.String(), nil
}

// cleanGitEnv strips caller repository overrides (such as GIT_DIR from git
// hooks) so git operates strictly on the target repository. It also disables
// interactive credential prompts so missing authentication fails fast.
func cleanGitEnv(environ []string) []string {
	out := make([]string, 0, len(environ)+1)
	for _, kv := range environ {
		key, _, _ := strings.Cut(kv, "=")
		switch key {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR",
			"GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES",
			"GIT_PREFIX", "GIT_TERMINAL_PROMPT":
			continue
		}
		out = append(out, kv)
	}
	return append(out, "GIT_TERMINAL_PROMPT=0")
}
