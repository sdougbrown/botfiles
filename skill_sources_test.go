package botfiles

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// initGitSkillRepo creates a local git repository on branch "main" populated
// with files, commits them, and returns the repo path and initial commit SHA.
func initGitSkillRepo(t *testing.T, files map[string]string) (string, string) {
	t.Helper()
	repo := t.TempDir()
	mustGit(t, repo, "init", "-b", "main")
	mustGit(t, repo, "config", "user.email", "test@example.com")
	mustGit(t, repo, "config", "user.name", "Test")
	writeFiles(t, repo, files)
	mustGit(t, repo, "add", ".")
	mustGit(t, repo, "commit", "-m", "initial")
	sha := strings.TrimSpace(mustGit(t, repo, "rev-parse", "HEAD"))
	return repo, sha
}

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		full := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", name, err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
}

func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, string(out))
	}
	return string(out)
}

func TestSkillSourcesParseValidation(t *testing.T) {
	valid := `
version = 1

[skill_sources.umpire]
repo = "github:umpire-tools/umpire-skills"
ref = "main"
subdir = "skills"
local = "~/Code/umpire-skills"

[skill_sources.flat]
repo = "https://example.com/flat-skills.git"
subdir = "."

[skill_sets]
umpire = { source = "umpire", include = ["*"], exclude = ["umpire-blood"] }
flat = { source = "flat", file = "lists/flat.txt" }
`
	m, err := Parse([]byte(valid), "")
	if err != nil {
		t.Fatalf("Parse valid: %v", err)
	}
	if got := ResolveRepoURL(m.SkillSources["umpire"].Repo); got != "https://github.com/umpire-tools/umpire-skills.git" {
		t.Errorf("ResolveRepoURL = %q", got)
	}
	if got := ResolveRepoURL("github:umpire-tools/umpire-skills.git"); got != "https://github.com/umpire-tools/umpire-skills.git" {
		t.Errorf("ResolveRepoURL(.git) = %q", got)
	}
	if got := m.SkillSources["umpire"].EffectiveSubdir(); got != "skills" {
		t.Errorf("umpire EffectiveSubdir = %q", got)
	}
	if got := m.SkillSources["flat"].EffectiveSubdir(); got != "." {
		t.Errorf("flat EffectiveSubdir = %q", got)
	}
	if got := m.SkillSources["umpire"].Local; got != "~/Code/umpire-skills" {
		t.Errorf("umpire Local = %q", got)
	}

	invalid := map[string]string{
		"unknown field":    "version = 1\n[skill_sources.a]\nrepo = \"github:o/r\"\nbogus = 1\n",
		"dash name":        "version = 1\n[skill_sources.\"-a\"]\nrepo = \"github:o/r\"\n",
		"space name":       "version = 1\n[skill_sources.\"a b\"]\nrepo = \"github:o/r\"\n",
		"empty repo":       "version = 1\n[skill_sources.a]\nrepo = \"\"\n",
		"dash repo":        "version = 1\n[skill_sources.a]\nrepo = \"--upload-pack=evil\"\n",
		"bad github slug":  "version = 1\n[skill_sources.a]\nrepo = \"github:onlyone\"\n",
		"deep github slug": "version = 1\n[skill_sources.a]\nrepo = \"github:a/b/c\"\n",
		"github query":     "version = 1\n[skill_sources.a]\nrepo = \"github:o/r?x=1\"\n",
		"github userinfo":  "version = 1\n[skill_sources.a]\nrepo = \"github:o@evil/r\"\n",
		"dash ref":         "version = 1\n[skill_sources.a]\nrepo = \"github:o/r\"\nref = \"-bad\"\n",
		"space ref":        "version = 1\n[skill_sources.a]\nrepo = \"github:o/r\"\nref = \"main branch\"\n",
		"escape subdir":    "version = 1\n[skill_sources.a]\nrepo = \"github:o/r\"\nsubdir = \"../skills\"\n",
		"unclean subdir":   "version = 1\n[skill_sources.a]\nrepo = \"github:o/r\"\nsubdir = \"skills/\"\n",
		"abs subdir":       "version = 1\n[skill_sources.a]\nrepo = \"github:o/r\"\nsubdir = \"/etc\"\n",
		"relative local":   "version = 1\n[skill_sources.a]\nrepo = \"github:o/r\"\nlocal = \"Code/a\"\n",
		"dash local":       "version = 1\n[skill_sources.a]\nrepo = \"github:o/r\"\nlocal = \"-a\"\n",
		"control local":    "version = 1\n[skill_sources.a]\nrepo = \"github:o/r\"\nlocal = \"~/Code/\\tbad\"\n",
		"whitespace local": "version = 1\n[skill_sources.a]\nrepo = \"github:o/r\"\nlocal = \"   \"\n",
		"unknown source":   "version = 1\n[skill_sets]\nu = { source = \"missing\", include = [\"*\"] }\n",
		"source only":      "version = 1\n[skill_sources.a]\nrepo = \"github:o/r\"\n[skill_sets]\nu = { source = \"a\" }\n",
	}
	for name, body := range invalid {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(body), ""); err == nil {
				t.Fatalf("Parse accepted %s", name)
			}
		})
	}
}

func TestSkillSourcesOptInAndComposition(t *testing.T) {
	root := newTree(t, map[string]string{
		"skills/local-one/SKILL.md":                          "local\n",
		".skill-sources/umpire/skills/umpire/SKILL.md":       "umpire\n",
		".skill-sources/umpire/skills/umpire-ts/SKILL.md":    "umpire-ts\n",
		".skill-sources/umpire/skills/umpire-blood/SKILL.md": "umpire-blood\n",
		"config/shared.txt":                                  "local-one\n@umpire\n",
	})
	m := writeManifest(t, root, `
version = 1

[skill_sources.umpire]
repo = "github:umpire-tools/umpire-skills"
ref = "main"

[skill_sets]
local-all = { include = ["*"] }
umpire = { source = "umpire", include = ["*"], exclude = ["umpire-blood"] }
shared = { file = "config/shared.txt" }

[shared]
skills_dir = ".agents/skills"
skill_sets = ["shared"]

[harnesses.claude]
skills_dir = ".claude/skills"
skill_sets = ["local-all"]
`)

	res, err := m.Resolve(Select{Harnesses: []string{"claude"}})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}

	got := map[string]string{}
	for _, l := range res.Links {
		got[l.Dest] = l.Source
	}

	// Local glob must NOT pull in external skills unless opted in.
	if _, ok := got[".claude/skills/umpire"]; ok {
		t.Error("local include=['*'] unexpectedly pulled in external skill")
	}
	if _, ok := got[".claude/skills/local-one"]; !ok {
		t.Error("local include=['*'] missed local-one")
	}

	// Shared set includes local-one + @umpire (excluding umpire-blood).
	for _, want := range []string{".agents/skills/local-one", ".agents/skills/umpire", ".agents/skills/umpire-ts"} {
		if _, ok := got[want]; !ok {
			t.Errorf("missing expected skill link %q", want)
		}
	}
	if _, ok := got[".agents/skills/umpire-blood"]; ok {
		t.Error("excluded skill umpire-blood was included")
	}
}

func TestSkillSourcesNameCollisionFailsClosed(t *testing.T) {
	root := newTree(t, map[string]string{
		"skills/dup/SKILL.md":                    "local\n",
		".skill-sources/ext/skills/dup/SKILL.md": "external\n",
	})
	m := writeManifest(t, root, `
version = 1

[skill_sources.ext]
repo = "github:example/ext"

[skill_sets]
local = ["dup"]
ext = { source = "ext", include = ["*"] }

[shared]
skills_dir = ".agents/skills"
skill_sets = ["local", "ext"]
`)

	_, err := m.Resolve(Select{})
	if err == nil || !strings.Contains(err.Error(), "conflicts between") {
		t.Fatalf("Resolve error = %v, want collision error", err)
	}
}

func TestSkillSourcesMissingSourceErrorsWithFetchHint(t *testing.T) {
	root := newTree(t, map[string]string{
		"skills/core/SKILL.md": "core\n",
	})
	m := writeManifest(t, root, `
version = 1

[skill_sources.umpire]
repo = "github:umpire-tools/umpire-skills"

[skill_sets]
core = ["core"]
umpire = { source = "umpire", include = ["*"] }

[shared]
skills_dir = ".agents/skills"
skill_sets = ["core"]

[variants.umpire]
skill_sets_add = ["umpire"]
`)

	// Unselected external source does not block resolving unrelated sets.
	if _, err := m.Resolve(Select{}); err != nil {
		t.Fatalf("Resolve without umpire variant failed: %v", err)
	}

	// Selecting the unfetched source fails closed with a fetch hint.
	_, err := m.Resolve(Select{Variant: "umpire"})
	if err == nil || !strings.Contains(err.Error(), "botfiles fetch") {
		t.Fatalf("Resolve with missing source = %v, want 'botfiles fetch' hint", err)
	}

	// Check reports the unfetched source as an error.
	findings := Check(m, CheckOptions{})
	found := false
	for _, f := range findings {
		if f.Level == "error" && f.Where == "skill_sources.umpire" && strings.Contains(f.Message, "botfiles fetch") {
			found = true
		}
	}
	if !found {
		t.Fatalf("Check findings = %+v, want skill_sources.umpire error", findings)
	}
}

func TestSkillSourcesLocalSymlinkLinkCopyPruneAndCheck(t *testing.T) {
	// Simulate a developer's local checkout outside ~/.botfiles.
	devRepo := newTree(t, map[string]string{
		"skills/umpire/SKILL.md":    "live-umpire\n",
		"skills/umpire-ts/SKILL.md": "live-ts\n",
		"shared/ref.md":             "shared-ref\n",
	})
	// Intra-repo symlink inside a skill must dereference cleanly in copy mode.
	if err := os.Symlink(filepath.Join(devRepo, "shared", "ref.md"), filepath.Join(devRepo, "skills", "umpire", "ref.md")); err != nil {
		t.Fatal(err)
	}

	root := newTree(t, map[string]string{
		"skills/core/SKILL.md": "core\n",
	})
	if err := os.MkdirAll(filepath.Join(root, SkillSourcesDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(devRepo, filepath.Join(root, SkillSourcesDir, "umpire")); err != nil {
		t.Fatal(err)
	}

	manifestBody := `
version = 1

[skill_sources.umpire]
repo = "github:umpire-tools/umpire-skills"
ref = "main"

[skill_sets]
core = ["core"]
umpire = { source = "umpire", include = ["*"] }

[shared]
skills_dir = ".agents/skills"
skill_sets = ["core", "umpire"]
`
	m := writeManifest(t, root, manifestBody)

	// Fetch must skip the local symlink without touching devRepo.
	fres, err := m.Fetch(FetchOptions{})
	if err != nil {
		t.Fatalf("Fetch with local symlink: %v", err)
	}
	if len(fres.Skipped) != 1 || fres.Skipped[0] != "umpire" {
		t.Fatalf("Fetch skipped = %v, want [umpire]", fres.Skipped)
	}

	// Link mode links through .skill-sources/umpire/skills/... so edits stay live.
	linkHome := t.TempDir()
	resolved, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if _, err := resolved.Apply(linkHome, ModeLink, ApplyOptions{}); err != nil {
		t.Fatalf("Apply link: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(linkHome, ".agents", "skills", "umpire", "SKILL.md"))
	if err != nil || string(data) != "live-umpire\n" {
		t.Fatalf("linked skill content = %q, %v", string(data), err)
	}

	// Check against linkHome must be completely clean.
	if findings := Check(m, CheckOptions{TargetHome: linkHome}); len(findings) != 0 {
		t.Fatalf("Check after link install = %+v, want empty", findings)
	}

	// Copy mode copies real files and dereferences intra-repo symlinks.
	copyHome := t.TempDir()
	if _, err := resolved.Apply(copyHome, ModeCopy, ApplyOptions{}); err != nil {
		t.Fatalf("Apply copy: %v", err)
	}
	copiedRef := filepath.Join(copyHome, ".agents", "skills", "umpire", "ref.md")
	info, err := os.Lstat(copiedRef)
	if err != nil {
		t.Fatalf("copied ref missing: %v", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		t.Error("copy mode left symlink instead of dereferencing")
	}
	refData, err := os.ReadFile(copiedRef)
	if err != nil || string(refData) != "shared-ref\n" {
		t.Fatalf("copied ref = %q, %v", string(refData), err)
	}

	// Copy mode still rejects symlinks escaping the external repo root.
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(devRepo, "skills", "umpire-ts", "leak.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := resolved.Apply(t.TempDir(), ModeCopy, ApplyOptions{}); err == nil || !strings.Contains(err.Error(), "escapes") {
		t.Fatalf("copy mode allowed escape symlink: %v", err)
	}
	_ = os.Remove(filepath.Join(devRepo, "skills", "umpire-ts", "leak.txt"))

	// Manual symlink in ~/.agents/skills pointing elsewhere must NOT be pruned,
	// while deselected external skill links MUST be pruned (even when chained
	// through a local symlink checkout).
	manualTarget := t.TempDir()
	if err := os.Symlink(manualTarget, filepath.Join(linkHome, ".agents", "skills", "manual")); err != nil {
		t.Fatal(err)
	}
	narrow, err := m.Resolve(Select{SkillSetsOverride: []string{"core"}})
	if err != nil {
		t.Fatalf("Resolve narrow: %v", err)
	}
	// Check should report the now-stale external links before pruning.
	findings := Check(m, CheckOptions{TargetHome: linkHome, SkillSetsOverride: []string{"core"}})
	staleFound := false
	for _, f := range findings {
		if f.Level == "warning" && f.Where == ".agents/skills" && strings.Contains(f.Message, "umpire") {
			staleFound = true
		}
	}
	if !staleFound {
		t.Fatalf("Check did not flag stale external skill links: %+v", findings)
	}

	ares, err := narrow.Apply(linkHome, ModeLink, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply narrow: %v", err)
	}
	if len(ares.Pruned) != 2 {
		t.Fatalf("pruned = %v, want umpire and umpire-ts", ares.Pruned)
	}
	if _, err := os.Lstat(filepath.Join(linkHome, ".agents", "skills", "manual")); err != nil {
		t.Errorf("manual symlink was pruned: %v", err)
	}
}

func TestFetchCloneUpdateAndRefPinning(t *testing.T) {
	upstream, sha1 := initGitSkillRepo(t, map[string]string{
		"skills/alpha/SKILL.md": "v1\n",
	})
	mustGit(t, upstream, "tag", "v1.0.0")

	// Commit v2 on main.
	writeFiles(t, upstream, map[string]string{
		"skills/alpha/SKILL.md": "v2\n",
		"skills/beta/SKILL.md":  "beta\n",
	})
	mustGit(t, upstream, "add", ".")
	mustGit(t, upstream, "commit", "-m", "v2")

	root := newTree(t, map[string]string{
		"skills/core/SKILL.md": "core\n",
	})
	m := writeManifest(t, root, `
version = 1

[skill_sources.by-branch]
repo = "`+filepath.ToSlash(upstream)+`"
ref = "main"

[skill_sources.by-tag]
repo = "`+filepath.ToSlash(upstream)+`"
ref = "v1.0.0"

[skill_sources.by-sha]
repo = "`+filepath.ToSlash(upstream)+`"
ref = "`+sha1+`"

[skill_sets]
branch-skills = { source = "by-branch", include = ["*"] }
tag-skills = { source = "by-tag", include = ["*"] }
sha-skills = { source = "by-sha", include = ["*"] }

[shared]
skills_dir = ".agents/skills"
skill_sets = ["branch-skills"]
`)

	// Dry run must not create .skill-sources.
	dres, err := m.Fetch(FetchOptions{DryRun: true})
	if err != nil {
		t.Fatalf("Fetch dry run: %v", err)
	}
	if len(dres.Cloned) != 3 {
		t.Fatalf("dry run cloned = %v, want 3", dres.Cloned)
	}
	if _, err := os.Stat(filepath.Join(root, SkillSourcesDir)); !os.IsNotExist(err) {
		t.Fatalf("dry run created %s", SkillSourcesDir)
	}

	// Real fetch clones all three.
	fres, err := m.Fetch(FetchOptions{})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(fres.Cloned) != 3 {
		t.Fatalf("cloned = %v, want 3", fres.Cloned)
	}

	// Branch has v2 + beta; tag and sha have v1 only.
	if data, err := os.ReadFile(filepath.Join(root, SkillSourcesDir, "by-branch", "skills", "alpha", "SKILL.md")); err != nil || string(data) != "v2\n" {
		t.Fatalf("by-branch alpha = %q, %v", string(data), err)
	}
	if data, err := os.ReadFile(filepath.Join(root, SkillSourcesDir, "by-tag", "skills", "alpha", "SKILL.md")); err != nil || string(data) != "v1\n" {
		t.Fatalf("by-tag alpha = %q, %v", string(data), err)
	}
	if data, err := os.ReadFile(filepath.Join(root, SkillSourcesDir, "by-sha", "skills", "alpha", "SKILL.md")); err != nil || string(data) != "v1\n" {
		t.Fatalf("by-sha alpha = %q, %v", string(data), err)
	}

	// Push v3 to upstream main; re-fetching by-branch updates cleanly.
	writeFiles(t, upstream, map[string]string{
		"skills/alpha/SKILL.md": "v3\n",
	})
	mustGit(t, upstream, "add", ".")
	mustGit(t, upstream, "commit", "-m", "v3")

	ures, err := m.Fetch(FetchOptions{Sources: []string{"by-branch"}})
	if err != nil {
		t.Fatalf("Fetch update: %v", err)
	}
	if len(ures.Updated) != 1 || ures.Updated[0] != "by-branch" {
		t.Fatalf("updated = %v, want [by-branch]", ures.Updated)
	}
	if data, err := os.ReadFile(filepath.Join(root, SkillSourcesDir, "by-branch", "skills", "alpha", "SKILL.md")); err != nil || string(data) != "v3\n" {
		t.Fatalf("updated by-branch alpha = %q, %v", string(data), err)
	}
}

func TestSkillSourcesSubdirDot(t *testing.T) {
	upstream, _ := initGitSkillRepo(t, map[string]string{
		"solo/SKILL.md": "solo\n",
	})
	root := newTree(t, map[string]string{})
	m := writeManifest(t, root, `
version = 1

[skill_sources.flat]
repo = "`+filepath.ToSlash(upstream)+`"
subdir = "."

[skill_sets]
flat = { source = "flat", include = ["*"] }

[shared]
skills_dir = ".agents/skills"
skill_sets = ["flat"]
`)

	if _, err := m.Fetch(FetchOptions{}); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(res.Links) != 1 || res.Links[0].Dest != ".agents/skills/solo" {
		t.Fatalf("links = %+v, want [.agents/skills/solo]", res.Links)
	}
}

func TestFetchRejectsUnknownSourceAndNonGitDir(t *testing.T) {
	root := newTree(t, map[string]string{
		".skill-sources/occupied/README.md": "not a git repo\n",
	})
	m := writeManifest(t, root, `
version = 1

[skill_sources.occupied]
repo = "github:example/repo"
`)

	if _, err := m.Fetch(FetchOptions{Sources: []string{"ghost"}}); err == nil || !strings.Contains(err.Error(), "unknown skill source") {
		t.Fatalf("Fetch ghost = %v, want unknown skill source", err)
	}
	if _, err := m.Fetch(FetchOptions{}); err == nil || !strings.Contains(err.Error(), "not a git repository") {
		t.Fatalf("Fetch occupied = %v, want non-git error", err)
	}
	if _, err := m.Fetch(FetchOptions{Sources: []string{"occupied", "occupied"}}); err == nil || !strings.Contains(err.Error(), "selected more than once") {
		t.Fatalf("Fetch duplicate = %v, want duplicate error", err)
	}
}

func TestSkillSourcesExcludeResolvesCollisionAndFileSetChecks(t *testing.T) {
	root := newTree(t, map[string]string{
		"skills/dup/SKILL.md":                      "local-dup\n",
		"skills/local-only/SKILL.md":               "local\n",
		".skill-sources/ext/skills/dup/SKILL.md":   "ext-dup\n",
		".skill-sources/ext/skills/ext-a/SKILL.md": "ext-a\n",
		"lists/ext.txt":                            "ext-a\n",
	})
	m := writeManifest(t, root, `
version = 1

[skill_sources.ext]
repo = "github:example/ext"

[skill_sets]
ext = { source = "ext", include = ["*"] }
ext-list = { source = "ext", file = "lists/ext.txt" }
combined = { include = ["*", "@ext"], exclude = ["dup"] }

[shared]
skills_dir = ".agents/skills"
skill_sets = ["combined", "ext-list"]
`)

	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve with excluded collision: %v", err)
	}
	got := map[string]bool{}
	for _, l := range res.Links {
		got[l.Dest] = true
	}
	if got[".agents/skills/dup"] {
		t.Error("excluded colliding skill dup leaked into links")
	}
	if !got[".agents/skills/local-only"] || !got[".agents/skills/ext-a"] {
		t.Fatalf("links = %v, want local-only and ext-a", got)
	}
	if findings := Check(m, CheckOptions{}); len(findings) != 0 {
		t.Fatalf("Check = %+v, want empty", findings)
	}

	// Missing skills inside a fetched external source aggregate into one
	// "missing skill directories" finding via errSkillMissing.
	writeFiles(t, root, map[string]string{"lists/ext.txt": "ext-a\nghost-b\nghost-a\n"})
	missingFindings := Check(m, CheckOptions{})
	sawAggregated := false
	for _, f := range missingFindings {
		if f.Where == "skill_sets.ext-list" && f.Message == "missing skill directories: ghost-a, ghost-b" {
			sawAggregated = true
		}
	}
	if !sawAggregated {
		t.Fatalf("Check findings for missing external skills = %+v, want aggregated missing skill directories", missingFindings)
	}
	writeFiles(t, root, map[string]string{"lists/ext.txt": "ext-a\n"})

	// Removing .skill-sources/ext causes Check on ext-list to report the
	// unfetched-source error directly rather than "missing skill directories".
	if err := os.RemoveAll(filepath.Join(root, SkillSourcesDir, "ext")); err != nil {
		t.Fatal(err)
	}
	findings := Check(m, CheckOptions{})
	sawFetchHint := false
	for _, f := range findings {
		if f.Where == "skill_sets.ext-list" && strings.Contains(f.Message, "botfiles fetch") {
			sawFetchHint = true
		}
	}
	if !sawFetchHint {
		t.Fatalf("Check findings for unfetched file-based set = %+v, want botfiles fetch hint", findings)
	}
}

func TestSkillSourcesContainmentRejectsEscapingSkillAndSubdir(t *testing.T) {
	outside := newTree(t, map[string]string{
		"escaped/SKILL.md": "outside\n",
	})
	root := newTree(t, map[string]string{
		".skill-sources/ext/skills/ok/SKILL.md": "ok\n",
	})
	if err := os.Symlink(filepath.Join(outside, "escaped"), filepath.Join(root, SkillSourcesDir, "ext", "skills", "bad")); err != nil {
		t.Fatal(err)
	}
	m := writeManifest(t, root, `
version = 1

[skill_sources.ext]
repo = "github:example/ext"

[skill_sets]
bad = { source = "ext", file = "lists/bad.txt" }

[shared]
skills_dir = ".agents/skills"
skill_sets = ["bad"]
`)
	writeFiles(t, root, map[string]string{"lists/bad.txt": "bad\n"})
	if _, err := m.Resolve(Select{}); err == nil || !strings.Contains(err.Error(), "outside its repository") {
		t.Fatalf("Resolve escaping skill = %v, want outside its repository", err)
	}
}

func TestFetchSafetyDirtyWorktreeRemoteSwitchAndFailedCloneCleanup(t *testing.T) {
	// Upstream 1 on branch "main".
	repo1, _ := initGitSkillRepo(t, map[string]string{
		"skills/a/SKILL.md": "from-repo1\n",
	})
	// Upstream 2 on default branch "trunk".
	repo2 := t.TempDir()
	mustGit(t, repo2, "init", "-b", "trunk")
	mustGit(t, repo2, "config", "user.email", "test@example.com")
	mustGit(t, repo2, "config", "user.name", "Test")
	writeFiles(t, repo2, map[string]string{"skills/b/SKILL.md": "from-repo2\n"})
	mustGit(t, repo2, "add", ".")
	mustGit(t, repo2, "commit", "-m", "init trunk")

	root := newTree(t, map[string]string{})

	// Failed checkout on a fresh clone cleans up the partial directory.
	mBad := writeManifest(t, root, `
version = 1

[skill_sources.ext]
repo = "`+filepath.ToSlash(repo1)+`"
ref = "does-not-exist"
`)
	if _, err := mBad.Fetch(FetchOptions{}); err == nil {
		t.Fatal("Fetch accepted missing ref")
	}
	if _, err := os.Stat(filepath.Join(root, SkillSourcesDir, "ext")); !os.IsNotExist(err) {
		t.Fatalf("failed fresh clone left %s behind", filepath.Join(root, SkillSourcesDir, "ext"))
	}

	// Clone repo1 with empty ref (default branch).
	m1 := writeManifest(t, root, `
version = 1

[skill_sources.ext]
repo = "`+filepath.ToSlash(repo1)+`"
`)
	if _, err := m1.Fetch(FetchOptions{}); err != nil {
		t.Fatalf("Fetch repo1: %v", err)
	}

	// Dry run on existing clone reports Updated.
	dres, err := m1.Fetch(FetchOptions{DryRun: true})
	if err != nil || len(dres.Updated) != 1 || dres.Updated[0] != "ext" {
		t.Fatalf("Fetch dry-run update = %+v, %v", dres, err)
	}

	// Dirty worktree fails closed in both dry-run and real fetch.
	dirtyFile := filepath.Join(root, SkillSourcesDir, "ext", "untracked.txt")
	if err := os.WriteFile(dirtyFile, []byte("dirty\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m1.Fetch(FetchOptions{DryRun: true}); err == nil || !strings.Contains(err.Error(), "uncommitted or untracked") {
		t.Fatalf("Fetch dry-run on dirty worktree = %v, want dirty error", err)
	}
	if _, err := m1.Fetch(FetchOptions{}); err == nil || !strings.Contains(err.Error(), "uncommitted or untracked") {
		t.Fatalf("Fetch dirty worktree = %v, want dirty error", err)
	}
	_ = os.Remove(dirtyFile)

	// Switch repo URL to repo2 (whose default branch is "trunk", not "main").
	m2 := writeManifest(t, root, `
version = 1

[skill_sources.ext]
repo = "`+filepath.ToSlash(repo2)+`"
`)
	if _, err := m2.Fetch(FetchOptions{}); err != nil {
		t.Fatalf("Fetch after remote switch + default branch rename: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(root, SkillSourcesDir, "ext", "skills", "b", "SKILL.md")); err != nil || string(data) != "from-repo2\n" {
		t.Fatalf("repo2 skill b = %q, %v", string(data), err)
	}

	// Pointing ref at pruned branch "main" (which only existed on repo1's stale
	// local refs/heads/main) must fail closed.
	mStale := writeManifest(t, root, `
version = 1

[skill_sources.ext]
repo = "`+filepath.ToSlash(repo2)+`"
ref = "main"
`)
	if _, err := mStale.Fetch(FetchOptions{}); err == nil || !strings.Contains(err.Error(), "not found in origin") {
		t.Fatalf("Fetch stale local branch = %v, want not found in origin", err)
	}

	// Broken local symlink fails closed.
	_ = os.RemoveAll(filepath.Join(root, SkillSourcesDir, "ext"))
	if err := os.Symlink(filepath.Join(t.TempDir(), "gone"), filepath.Join(root, SkillSourcesDir, "ext")); err != nil {
		t.Fatal(err)
	}
	if _, err := m2.Fetch(FetchOptions{}); err == nil || !strings.Contains(err.Error(), "is broken") {
		t.Fatalf("Fetch broken symlink = %v, want broken symlink error", err)
	}

	// Symlinked .skill-sources parent directory fails closed.
	rootSym := newTree(t, map[string]string{})
	if err := os.Symlink(t.TempDir(), filepath.Join(rootSym, SkillSourcesDir)); err != nil {
		t.Fatal(err)
	}
	mSym := writeManifest(t, rootSym, `
version = 1

[skill_sources.ext]
repo = "`+filepath.ToSlash(repo1)+`"
`)
	if _, err := mSym.Fetch(FetchOptions{}); err == nil || !strings.Contains(err.Error(), "is a symlink") {
		t.Fatalf("Fetch symlinked .skill-sources = %v, want symlink error", err)
	}
}

func TestDanglingExternalSkillLinkDetectedAndPruned(t *testing.T) {
	root := newTree(t, map[string]string{
		"skills/core/SKILL.md": "core\n",
	})
	m := writeManifest(t, root, `
version = 1

[skill_sets]
core = ["core"]

[shared]
skills_dir = ".agents/skills"
skill_sets = ["core"]
`)
	home := t.TempDir()
	skillsDir := filepath.Join(home, ".agents", "skills")
	if err := os.MkdirAll(skillsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Simulate an orphaned dangling link from a previously removed skill source.
	danglingTarget := filepath.Join(m.Root(), SkillSourcesDir, "removed-source", "skills", "old-skill")
	if err := os.Symlink(danglingTarget, filepath.Join(skillsDir, "old-skill")); err != nil {
		t.Fatal(err)
	}

	findings := Check(m, CheckOptions{TargetHome: home})
	found := false
	for _, f := range findings {
		if f.Level == "warning" && f.Where == ".agents/skills" && strings.Contains(f.Message, "old-skill") {
			found = true
		}
	}
	if !found {
		t.Fatalf("Check missed dangling external skill link: %+v", findings)
	}

	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	ares, err := res.Apply(home, ModeLink, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if len(ares.Pruned) != 1 || ares.Pruned[0] != ".agents/skills/old-skill" {
		t.Fatalf("pruned = %v, want [.agents/skills/old-skill]", ares.Pruned)
	}
}

func TestSkillSourceLocalTildeExpansion(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	got, err := (&SkillSource{Local: "~/Code/avenor"}).expandedLocal()
	if err != nil {
		t.Fatalf("expandedLocal: %v", err)
	}
	want := filepath.Join(home, "Code", "avenor")
	if got != want {
		t.Fatalf("expandedLocal = %q, want %q", got, want)
	}
}

func TestSkillSourcesLocalFieldLinksFetchesAndFallsBack(t *testing.T) {
	devRepo, _ := initGitSkillRepo(t, map[string]string{
		"skills/umpire/SKILL.md":    "live-umpire\n",
		"skills/umpire-ts/SKILL.md": "live-ts\n",
	})

	root := newTree(t, map[string]string{
		"skills/core/SKILL.md": "core\n",
	})
	m := writeManifest(t, root, `
version = 1

[skill_sources.umpire]
repo = "github:umpire-tools/umpire-skills"
ref = "main"
local = "`+filepath.ToSlash(devRepo)+`"

[skill_sets]
core = ["core"]
umpire = { source = "umpire", include = ["*"] }

[shared]
skills_dir = ".agents/skills"
skill_sets = ["core", "umpire"]
`)

	// Resolution works before any fetch: the local checkout is used directly
	// when .skill-sources/umpire is absent.
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve with local checkout: %v", err)
	}
	gotSources := map[string]string{}
	for _, l := range res.Links {
		gotSources[l.Dest] = l.Source
	}
	wantSource := filepath.Join(devRepo, "skills", "umpire")
	if gotSources[".agents/skills/umpire"] != wantSource {
		t.Fatalf("fallback source = %q, want %q", gotSources[".agents/skills/umpire"], wantSource)
	}
	if got := strings.Join(res.SkillSources, ","); got != "umpire" {
		t.Fatalf("Resolved.SkillSources = %q, want umpire", got)
	}
	fallbackCopyHome := t.TempDir()
	if _, err := res.Apply(fallbackCopyHome, ModeCopy, ApplyOptions{}); err != nil {
		t.Fatalf("Apply copy from fallback: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(fallbackCopyHome, ".agents", "skills", "umpire", "SKILL.md")); err != nil || string(data) != "live-umpire\n" {
		t.Fatalf("fallback copied skill = %q, %v", string(data), err)
	}

	// Dry-run fetch reports the link without creating .skill-sources.
	dres, err := m.Fetch(FetchOptions{DryRun: true})
	if err != nil {
		t.Fatalf("Fetch dry run: %v", err)
	}
	if len(dres.Linked) != 1 || dres.Linked[0] != "umpire" {
		t.Fatalf("dry-run Linked = %v, want [umpire]", dres.Linked)
	}
	if _, err := os.Stat(filepath.Join(root, SkillSourcesDir)); !os.IsNotExist(err) {
		t.Fatalf("dry run created %s", SkillSourcesDir)
	}

	// Real fetch creates the .skill-sources/umpire symlink to the checkout.
	var logs []string
	fres, err := m.Fetch(FetchOptions{Logf: func(format string, args ...any) {
		logs = append(logs, fmt.Sprintf(format, args...))
	}})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(fres.Linked) != 1 || fres.Linked[0] != "umpire" || len(fres.Cloned) != 0 {
		t.Fatalf("Fetch result = %+v, want Linked [umpire]", fres)
	}
	linkPath := filepath.Join(root, SkillSourcesDir, "umpire")
	target, err := os.Readlink(linkPath)
	if err != nil {
		t.Fatalf("read link: %v", err)
	}
	if filepath.Clean(target) != filepath.Clean(devRepo) {
		t.Errorf("symlink target = %q, want %q", target, devRepo)
	}
	if len(logs) == 0 || !strings.Contains(strings.Join(logs, "\n"), "link umpire (local ->") {
		t.Errorf("Fetch logs = %v, want local link line", logs)
	}

	// A second fetch skips the now-existing symlink.
	fres2, err := m.Fetch(FetchOptions{})
	if err != nil {
		t.Fatalf("second Fetch: %v", err)
	}
	if len(fres2.Skipped) != 1 || fres2.Skipped[0] != "umpire" || len(fres2.Linked) != 0 {
		t.Fatalf("second Fetch = %+v, want Skipped [umpire]", fres2)
	}

	// Edits in the local checkout stay live through link mode, and copy mode
	// copies real files.
	writeFiles(t, devRepo, map[string]string{"skills/umpire/SKILL.md": "edited\n"})
	res, err = m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve after link: %v", err)
	}
	linkHome := t.TempDir()
	if _, err := res.Apply(linkHome, ModeLink, ApplyOptions{}); err != nil {
		t.Fatalf("Apply link: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(linkHome, ".agents", "skills", "umpire", "SKILL.md"))
	if err != nil || string(data) != "edited\n" {
		t.Fatalf("linked skill = %q, %v", string(data), err)
	}
	if findings := Check(m, CheckOptions{TargetHome: linkHome}); len(findings) != 0 {
		t.Fatalf("Check after local link install = %+v, want empty", findings)
	}
	copyHome := t.TempDir()
	if _, err := res.Apply(copyHome, ModeCopy, ApplyOptions{}); err != nil {
		t.Fatalf("Apply copy: %v", err)
	}
	data, err = os.ReadFile(filepath.Join(copyHome, ".agents", "skills", "umpire", "SKILL.md"))
	if err != nil || string(data) != "edited\n" {
		t.Fatalf("copied skill = %q, %v", string(data), err)
	}
}

func TestSkillSourcesLocalMissingFallsBackToClone(t *testing.T) {
	upstream, _ := initGitSkillRepo(t, map[string]string{
		"skills/ext/SKILL.md": "from-upstream\n",
	})
	root := newTree(t, map[string]string{})
	missing := filepath.Join(t.TempDir(), "not-there")
	m := writeManifest(t, root, `
version = 1

[skill_sources.ext]
repo = "`+filepath.ToSlash(upstream)+`"
local = "`+filepath.ToSlash(missing)+`"

[skill_sets]
ext = { source = "ext", include = ["*"] }

[shared]
skills_dir = ".agents/skills"
skill_sets = ["ext"]
`)
	fres, err := m.Fetch(FetchOptions{})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(fres.Cloned) != 1 || fres.Cloned[0] != "ext" || len(fres.Linked) != 0 {
		t.Fatalf("Fetch result = %+v, want Cloned [ext]", fres)
	}
	dest := filepath.Join(root, SkillSourcesDir, "ext")
	info, err := os.Lstat(dest)
	if err != nil {
		t.Fatalf("lstat %s: %v", dest, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("%s is a symlink, want cloned directory", dest)
	}
	if data, err := os.ReadFile(filepath.Join(dest, "skills", "ext", "SKILL.md")); err != nil || string(data) != "from-upstream\n" {
		t.Fatalf("cloned skill = %q, %v", string(data), err)
	}
}

func TestSkillSourcesLocalValidationAndExistingEntryWins(t *testing.T) {
	devRepo, _ := initGitSkillRepo(t, map[string]string{"skills/ext/SKILL.md": "dev\n"})

	// Local path exists but is not a git repository.
	root := newTree(t, map[string]string{})
	notRepo := t.TempDir()
	writeFiles(t, notRepo, map[string]string{"skills/ext/SKILL.md": "plain\n"})
	m := writeManifest(t, root, `
version = 1

[skill_sources.ext]
repo = "github:example/ext"
local = "`+filepath.ToSlash(notRepo)+`"
`)
	if _, err := m.Fetch(FetchOptions{}); err == nil || !strings.Contains(err.Error(), "not a git repository") {
		t.Fatalf("Fetch with non-git local = %v, want not a git repository", err)
	}

	// Filtering by selected source skips an invalid unselected source.
	rootFiltered := newTree(t, map[string]string{})
	mFiltered := writeManifest(t, rootFiltered, `
version = 1

[skill_sources.good]
repo = "github:example/good"
local = "`+filepath.ToSlash(devRepo)+`"

[skill_sources.bad]
repo = "github:example/bad"
local = "`+filepath.ToSlash(notRepo)+`"
`)
	linked, err := mFiltered.LinkLocalSkillSources("good")
	if err != nil {
		t.Fatalf("LinkLocalSkillSources selected good: %v", err)
	}
	if len(linked) != 1 || linked[0] != "good" {
		t.Fatalf("linked = %v, want [good]", linked)
	}
	if _, err := os.Lstat(filepath.Join(rootFiltered, SkillSourcesDir, "bad")); !os.IsNotExist(err) {
		t.Fatalf("unselected bad source was linked: %v", err)
	}

	// A later source failure rolls back earlier links from the same call.
	rootRollback := newTree(t, map[string]string{})
	mRollback := writeManifest(t, rootRollback, `
version = 1

[skill_sources.aaa]
repo = "github:example/aaa"
local = "`+filepath.ToSlash(devRepo)+`"

[skill_sources.zzz]
repo = "github:example/zzz"
local = "`+filepath.ToSlash(notRepo)+`"
`)
	if _, err := mRollback.LinkLocalSkillSources(); err == nil {
		t.Fatal("LinkLocalSkillSources accepted a non-git second source")
	}
	if _, err := os.Lstat(filepath.Join(rootRollback, SkillSourcesDir, "aaa")); !os.IsNotExist(err) {
		t.Fatalf("failed LinkLocalSkillSources left aaa behind: %v", err)
	}

	// Local repo missing declared subdir fails and leaves no symlink behind.
	rootMissing := newTree(t, map[string]string{})
	mMissing := writeManifest(t, rootMissing, `
version = 1

[skill_sources.ext]
repo = "github:example/ext"
subdir = "nope"
local = "`+filepath.ToSlash(devRepo)+`"
`)
	if _, err := mMissing.Fetch(FetchOptions{DryRun: true}); err == nil || !strings.Contains(err.Error(), "subdir") {
		t.Fatalf("Fetch dry-run with missing local subdir = %v, want subdir error", err)
	}
	if _, err := mMissing.Fetch(FetchOptions{}); err == nil || !strings.Contains(err.Error(), "subdir") {
		t.Fatalf("Fetch with missing local subdir = %v, want subdir error", err)
	}
	if _, err := os.Lstat(filepath.Join(rootMissing, SkillSourcesDir, "ext")); !os.IsNotExist(err) {
		t.Fatalf("failed local link left %s behind", filepath.Join(rootMissing, SkillSourcesDir, "ext"))
	}

	// An existing .skill-sources entry wins over a declared Local path.
	other := newTree(t, map[string]string{"skills/ext/SKILL.md": "existing\n"})
	rootExisting := newTree(t, map[string]string{})
	if err := os.MkdirAll(filepath.Join(rootExisting, SkillSourcesDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(rootExisting, SkillSourcesDir, "ext")); err != nil {
		t.Fatal(err)
	}
	mExisting := writeManifest(t, rootExisting, `
version = 1

[skill_sources.ext]
repo = "github:example/ext"
local = "`+filepath.ToSlash(devRepo)+`"
`)
	linked, err = mExisting.LinkLocalSkillSources()
	if err != nil {
		t.Fatalf("LinkLocalSkillSources: %v", err)
	}
	if len(linked) != 0 {
		t.Fatalf("linked = %v, want none (existing entry wins)", linked)
	}
	if target, err := os.Readlink(filepath.Join(rootExisting, SkillSourcesDir, "ext")); err != nil || filepath.Clean(target) != filepath.Clean(other) {
		t.Fatalf("existing symlink target = %q, %v (want %q)", target, err, other)
	}
	if fres, err := mExisting.Fetch(FetchOptions{}); err != nil || len(fres.Skipped) != 1 {
		t.Fatalf("Fetch existing link = %+v, %v; want Skipped [ext]", fres, err)
	}

	// Direct LinkLocalSkillSources links a fresh root and is idempotent.
	rootLink := newTree(t, map[string]string{})
	mLink := writeManifest(t, rootLink, `
version = 1

[skill_sources.ext]
repo = "github:example/ext"
local = "`+filepath.ToSlash(devRepo)+`"
`)
	linked, err = mLink.LinkLocalSkillSources()
	if err != nil {
		t.Fatalf("LinkLocalSkillSources fresh: %v", err)
	}
	if len(linked) != 1 || linked[0] != "ext" {
		t.Fatalf("linked = %v, want [ext]", linked)
	}
	if target, err := os.Readlink(filepath.Join(rootLink, SkillSourcesDir, "ext")); err != nil || filepath.Clean(target) != filepath.Clean(devRepo) {
		t.Fatalf("linked target = %q, %v", target, err)
	}
	linked, err = mLink.LinkLocalSkillSources()
	if err != nil || len(linked) != 0 {
		t.Fatalf("second LinkLocalSkillSources = %v, %v; want none", linked, err)
	}

	// RemoveSkillSourceLinks only removes links pointing at the declared local
	// checkout; real entries and links elsewhere stay.
	rootRemove := newTree(t, map[string]string{})
	mRemove := writeManifest(t, rootRemove, `
version = 1

[skill_sources.ext]
repo = "github:example/ext"
local = "`+filepath.ToSlash(devRepo)+`"
`)
	realDir := filepath.Join(rootRemove, SkillSourcesDir, "ext")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := mRemove.RemoveSkillSourceLinks("ext"); err != nil {
		t.Fatalf("RemoveSkillSourceLinks real dir: %v", err)
	}
	if info, err := os.Lstat(realDir); err != nil || !info.IsDir() {
		t.Fatalf("real dir removed: %v", err)
	}
	if err := os.Remove(realDir); err != nil {
		t.Fatal(err)
	}
	otherTarget := t.TempDir()
	if err := os.Symlink(otherTarget, realDir); err != nil {
		t.Fatal(err)
	}
	if err := mRemove.RemoveSkillSourceLinks("ext"); err != nil {
		t.Fatalf("RemoveSkillSourceLinks other link: %v", err)
	}
	if target, err := os.Readlink(realDir); err != nil || filepath.Clean(target) != filepath.Clean(otherTarget) {
		t.Fatalf("other symlink removed or changed: %q, %v", target, err)
	}
	if err := os.Remove(realDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(devRepo, realDir); err != nil {
		t.Fatal(err)
	}
	if err := mRemove.RemoveSkillSourceLinks("ext"); err != nil {
		t.Fatalf("RemoveSkillSourceLinks local link: %v", err)
	}
	if _, err := os.Lstat(realDir); !os.IsNotExist(err) {
		t.Fatalf("local symlink not removed: %v", err)
	}
}

func TestSkillSourcesLocalFallbackPruneAndManualLinkKept(t *testing.T) {
	devRepo, _ := initGitSkillRepo(t, map[string]string{
		"skills/umpire/SKILL.md": "local-umpire\n",
		"other/notes/SKILL.md":   "outside-subdir\n",
	})
	root := newTree(t, map[string]string{
		"skills/core/SKILL.md": "core\n",
	})
	m := writeManifest(t, root, `
version = 1

[skill_sources.umpire]
repo = "github:umpire-tools/umpire-skills"
local = "`+filepath.ToSlash(devRepo)+`"

[skill_sets]
core = ["core"]
umpire = { source = "umpire", include = ["*"] }

[shared]
skills_dir = ".agents/skills"
skill_sets = ["core", "umpire"]
`)

	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	home := t.TempDir()
	if _, err := res.Apply(home, ModeLink, ApplyOptions{}); err != nil {
		t.Fatalf("Apply link: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, SkillSourcesDir, "umpire")); !os.IsNotExist(err) {
		t.Fatalf("expected no materialized symlink, got %v", err)
	}
	if findings := Check(m, CheckOptions{TargetHome: home}); len(findings) != 0 {
		t.Fatalf("Check after fallback link install = %+v, want empty", findings)
	}

	// A manual symlink inside the managed skills dir but outside the source's
	// declared subdir is not botfiles-managed and must survive pruning.
	manualTarget := filepath.Join(devRepo, "other", "notes")
	if err := os.Symlink(manualTarget, filepath.Join(home, ".agents", "skills", "manual")); err != nil {
		t.Fatal(err)
	}
	narrow, err := m.Resolve(Select{SkillSetsOverride: []string{"core"}})
	if err != nil {
		t.Fatalf("Resolve narrow: %v", err)
	}
	findings := Check(m, CheckOptions{TargetHome: home, SkillSetsOverride: []string{"core"}})
	stale := false
	for _, f := range findings {
		if f.Level == "warning" && f.Where == ".agents/skills" && strings.Contains(f.Message, "umpire") {
			stale = true
		}
	}
	if !stale {
		t.Fatalf("Check missed stale fallback link: %+v", findings)
	}
	out, err := narrow.Apply(home, ModeLink, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply narrow: %v", err)
	}
	if len(out.Pruned) != 1 || out.Pruned[0] != ".agents/skills/umpire" {
		t.Fatalf("pruned = %v, want [.agents/skills/umpire]", out.Pruned)
	}
	if _, err := os.Lstat(filepath.Join(home, ".agents", "skills", "manual")); err != nil {
		t.Errorf("manual symlink outside source subdir was pruned: %v", err)
	}
}

func TestSkillSourcesSymlinkedBaseDirWithoutLocal(t *testing.T) {
	shared := newTree(t, map[string]string{
		".skill-sources/ext/skills/ext/SKILL.md": "ext\n",
	})
	root := newTree(t, map[string]string{
		"skills/core/SKILL.md": "core\n",
	})
	if err := os.Symlink(filepath.Join(shared, SkillSourcesDir), filepath.Join(root, SkillSourcesDir)); err != nil {
		t.Fatal(err)
	}
	m := writeManifest(t, root, `
version = 1

[skill_sources.ext]
repo = "github:example/ext"

[skill_sets]
ext = { source = "ext", include = ["*"] }

[shared]
skills_dir = ".agents/skills"
skill_sets = ["ext"]
`)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve with symlinked base: %v", err)
	}
	linked, err := m.LinkLocalSkillSources(res.SkillSources...)
	if err != nil || len(linked) != 0 {
		t.Fatalf("LinkLocalSkillSources = %v, %v; want none", linked, err)
	}
	home := t.TempDir()
	if _, err := res.Apply(home, ModeLink, ApplyOptions{}); err != nil {
		t.Fatalf("Apply link: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(home, ".agents", "skills", "ext", "SKILL.md")); err != nil || string(data) != "ext\n" {
		t.Fatalf("linked ext skill = %q, %v", string(data), err)
	}
}

func TestSkillSourcesEscapingLocalSubdirNotManagedRoot(t *testing.T) {
	shared := newTree(t, map[string]string{"shared/SKILL.md": "escaped\n"})
	devRepo := t.TempDir()
	mustGit(t, devRepo, "init", "-b", "main")
	mustGit(t, devRepo, "config", "user.email", "test@example.com")
	mustGit(t, devRepo, "config", "user.name", "Test")
	writeFiles(t, devRepo, map[string]string{"README.md": "repo\n"})
	mustGit(t, devRepo, "add", ".")
	mustGit(t, devRepo, "commit", "-m", "initial")
	if err := os.Symlink(shared, filepath.Join(devRepo, "skills")); err != nil {
		t.Fatal(err)
	}
	root := newTree(t, map[string]string{"skills/core/SKILL.md": "core\n"})
	m := writeManifest(t, root, `
version = 1

[skill_sources.ext]
repo = "github:example/ext"
local = "`+filepath.ToSlash(devRepo)+`"

[skill_sets]
core = ["core"]
ext = { source = "ext", include = ["*"] }

[shared]
skills_dir = ".agents/skills"
skill_sets = ["core", "ext"]
`)
	res, err := m.Resolve(Select{SkillSetsOverride: []string{"core"}})
	if err != nil {
		t.Fatalf("Resolve core: %v", err)
	}
	home := t.TempDir()
	skillsDir := filepath.Join(home, ".agents", "skills")
	if err := os.MkdirAll(skillsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(shared, "shared"), filepath.Join(skillsDir, "manual")); err != nil {
		t.Fatal(err)
	}
	out, err := res.Apply(home, ModeLink, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply link: %v", err)
	}
	if len(out.Pruned) != 0 {
		t.Fatalf("pruned = %v, want none", out.Pruned)
	}
	if _, err := os.Lstat(filepath.Join(skillsDir, "manual")); err != nil {
		t.Fatalf("manual symlink into escaped subdir target was removed: %v", err)
	}
}

func TestSkillSourcesStaleLocalLinkReplacedByClone(t *testing.T) {
	upstream, _ := initGitSkillRepo(t, map[string]string{
		"skills/ext/SKILL.md": "from-upstream\n",
	})
	devRepo, _ := initGitSkillRepo(t, map[string]string{
		"skills/ext/SKILL.md": "from-local\n",
	})
	root := newTree(t, map[string]string{})
	m := writeManifest(t, root, `
version = 1

[skill_sources.ext]
repo = "`+filepath.ToSlash(upstream)+`"
local = "`+filepath.ToSlash(devRepo)+`"

[skill_sets]
ext = { source = "ext", include = ["*"] }

[shared]
skills_dir = ".agents/skills"
skill_sets = ["ext"]
`)
	fres, err := m.Fetch(FetchOptions{})
	if err != nil {
		t.Fatalf("Fetch with local: %v", err)
	}
	if len(fres.Linked) != 1 || fres.Linked[0] != "ext" {
		t.Fatalf("Fetch result = %+v, want Linked [ext]", fres)
	}
	dest := filepath.Join(root, SkillSourcesDir, "ext")
	if data, err := os.ReadFile(filepath.Join(dest, "skills", "ext", "SKILL.md")); err != nil || string(data) != "from-local\n" {
		t.Fatalf("linked skill = %q, %v", string(data), err)
	}
	if err := os.RemoveAll(devRepo); err != nil {
		t.Fatal(err)
	}
	dres, err := m.Fetch(FetchOptions{DryRun: true})
	if err != nil {
		t.Fatalf("Fetch dry run after local removal: %v", err)
	}
	if len(dres.Cloned) != 1 || dres.Cloned[0] != "ext" {
		t.Fatalf("dry-run after removal = %+v, want Cloned [ext]", dres)
	}
	if info, err := os.Lstat(dest); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("dry run changed stale symlink: %v", err)
	}
	fres2, err := m.Fetch(FetchOptions{})
	if err != nil {
		t.Fatalf("Fetch after local removal: %v", err)
	}
	if len(fres2.Cloned) != 1 || fres2.Cloned[0] != "ext" {
		t.Fatalf("Fetch after removal = %+v, want Cloned [ext]", fres2)
	}
	if info, err := os.Lstat(dest); err != nil || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("dest is not a cloned directory: %v, %v", info, err)
	}
	if data, err := os.ReadFile(filepath.Join(dest, "skills", "ext", "SKILL.md")); err != nil || string(data) != "from-upstream\n" {
		t.Fatalf("cloned skill = %q, %v", string(data), err)
	}
}

func TestSkillSourcesDanglingManualSymlinkNotRemoved(t *testing.T) {
	devRepo, _ := initGitSkillRepo(t, map[string]string{"skills/ext/SKILL.md": "dev\n"})
	otherTarget := filepath.Join(t.TempDir(), "gone")
	root := newTree(t, map[string]string{})
	if err := os.MkdirAll(filepath.Join(root, SkillSourcesDir), 0o755); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(root, SkillSourcesDir, "ext")
	if err := os.Symlink(otherTarget, dest); err != nil {
		t.Fatal(err)
	}
	m := writeManifest(t, root, `
version = 1

[skill_sources.ext]
repo = "github:example/ext"
local = "`+filepath.ToSlash(devRepo)+`"
`)
	if _, err := m.Fetch(FetchOptions{}); err == nil || !strings.Contains(err.Error(), "is broken") {
		t.Fatalf("Fetch dangling manual symlink = %v, want broken symlink error", err)
	}
	if target, err := os.Readlink(dest); err != nil || filepath.Clean(target) != filepath.Clean(otherTarget) {
		t.Fatalf("Fetch changed manual dangling symlink: %q, %v", target, err)
	}
}

func TestSkillSourcesLinkRejectsSymlinkedBaseDirWithLocal(t *testing.T) {
	devRepo, _ := initGitSkillRepo(t, map[string]string{"skills/ext/SKILL.md": "dev\n"})
	shared := t.TempDir()
	root := newTree(t, map[string]string{})
	if err := os.Symlink(shared, filepath.Join(root, SkillSourcesDir)); err != nil {
		t.Fatal(err)
	}
	m := writeManifest(t, root, `
version = 1

[skill_sources.ext]
repo = "github:example/ext"
local = "`+filepath.ToSlash(devRepo)+`"
`)
	if _, err := m.LinkLocalSkillSources("ext"); err == nil || !strings.Contains(err.Error(), "requires a real directory") {
		t.Fatalf("LinkLocalSkillSources with symlinked base = %v, want symlink base error", err)
	}
	if _, err := os.Lstat(filepath.Join(shared, "ext")); !os.IsNotExist(err) {
		t.Fatalf("LinkLocalSkillSources wrote into symlinked base: %v", err)
	}
}

func TestSkillSourcesRemovedLocalCheckoutStaleLinkPruned(t *testing.T) {
	devRepo, _ := initGitSkillRepo(t, map[string]string{
		"skills/umpire/SKILL.md": "local-umpire\n",
	})
	root := newTree(t, map[string]string{
		"skills/core/SKILL.md": "core\n",
	})
	m := writeManifest(t, root, `
version = 1

[skill_sources.umpire]
repo = "github:umpire-tools/umpire-skills"
local = "`+filepath.ToSlash(devRepo)+`"

[skill_sets]
core = ["core"]
umpire = { source = "umpire", include = ["*"] }

[shared]
skills_dir = ".agents/skills"
skill_sets = ["core", "umpire"]
`)
	res, err := m.Resolve(Select{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	home := t.TempDir()
	if _, err := res.Apply(home, ModeLink, ApplyOptions{}); err != nil {
		t.Fatalf("Apply link: %v", err)
	}
	if err := os.RemoveAll(devRepo); err != nil {
		t.Fatal(err)
	}
	findings := Check(m, CheckOptions{TargetHome: home, SkillSetsOverride: []string{"core"}})
	stale := false
	for _, f := range findings {
		if f.Level == "warning" && f.Where == ".agents/skills" && strings.Contains(f.Message, "umpire") {
			stale = true
		}
	}
	if !stale {
		t.Fatalf("Check missed stale link into removed local checkout: %+v", findings)
	}
	narrow, err := m.Resolve(Select{SkillSetsOverride: []string{"core"}})
	if err != nil {
		t.Fatalf("Resolve narrow: %v", err)
	}
	out, err := narrow.Apply(home, ModeLink, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply narrow: %v", err)
	}
	if len(out.Pruned) != 1 || out.Pruned[0] != ".agents/skills/umpire" {
		t.Fatalf("pruned = %v, want [.agents/skills/umpire]", out.Pruned)
	}
	if _, err := os.Lstat(filepath.Join(home, ".agents", "skills", "umpire")); !os.IsNotExist(err) {
		t.Fatalf("dangling link into removed local checkout survived prune: %v", err)
	}
}
