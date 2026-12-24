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
// <root>/.skill-sources/<name>. Existing symlinks at that path are treated as
// local developer checkouts and left untouched; real repositories are fetched
// and checked out to the declared ref.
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
	if info, lerr := os.Lstat(baseDir); lerr == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("botfiles: %s is a symlink; requires a real directory", baseDir)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("botfiles: %s exists and is not a directory", baseDir)
		}
	} else if !errors.Is(lerr, os.ErrNotExist) {
		return nil, fmt.Errorf("botfiles: stat %s: %w", baseDir, lerr)
	}

	for _, name := range names {
		src := m.SkillSources[name]
		url := ResolveRepoURL(src.Repo)
		dest := filepath.Join(baseDir, name)

		info, err := os.Lstat(dest)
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
	sort.Strings(res.Skipped)
	return res, nil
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
