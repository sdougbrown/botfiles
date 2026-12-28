# botfiles

Build an agent home from one manifest. `botfiles.toml` declares the files,
directories, skill sets, harness configs, composed JSON/TOML, and `mise` tools
that belong in `$HOME`; this CLI and Go library turn that manifest into real
links on a workstation or a clean copy inside a disposable container.

Module: `github.com/sdougbrown/botfiles`. Dependencies: the Go standard library
plus `github.com/pelletier/go-toml/v2`.

## Install

### Homebrew (macOS)

```sh
brew install sdougbrown/tap/botfiles
```

### mise (macOS and Linux)

```sh
mise use -g github:sdougbrown/botfiles
```

### Install script (macOS and Linux)

```sh
curl -fsSL https://raw.githubusercontent.com/sdougbrown/botfiles/main/install.sh | sh
```

The script downloads the release archive for your platform, verifies its SHA-256 checksum, and installs `botfiles` to `~/.local/bin` (override with `BINDIR=/usr/local/bin`).

### Linux packages (`.deb` / `.rpm`)

Download `.deb` or `.rpm` packages from [GitHub Releases](https://github.com/sdougbrown/botfiles/releases/latest).

### Go install

```sh
go install github.com/sdougbrown/botfiles/cmd/botfiles@latest
```

## Quickstart

```sh
# A botfiles directory holds the manifest and every source it names.
mkdir -p ~/.botfiles/skills/review ~/.botfiles/rules
printf 'version = 1\n' > ~/.botfiles/botfiles.toml

# Install on this workstation: symlinks into $HOME, remembers the selection.
botfiles install --source ~/.botfiles --harnesses claude --variant work --link

# Layer several variants, in order: later ones override earlier ones.
botfiles install --source ~/.botfiles --harnesses claude --variants work,team --link

# Rebuild the same selection later without repeating it.
botfiles install

# Inspect what was saved, and what is on disk.
botfiles status
botfiles check --target "$HOME"

# Hand the same selection to mise (ensure ~/.local/share/mise/shims or `mise activate` is on PATH).
mkdir -p ~/.config/mise/conf.d
botfiles tools --harnesses claude --variant work > ~/.config/mise/conf.d/botfiles.toml
mise install
```

`botfiles install --copy --target /tmp/disposable` builds a self-contained home
for a container: real files, `0700`/`0600`, no symlinks, no host state.

## Commands

| Command | Purpose |
|---|---|
| `install` | Resolve the selection and apply it to a target home |
| `fetch` | Clone or update declared `[skill_sources]` repositories |
| `status` | Print the saved workstation selection |
| `check` | Validate the manifest, skills, sources, and installed links |
| `tools` | Print the merged `mise.toml` for a selection |
| `self-update` | Update the `botfiles` CLI binary (mise, Homebrew, or GitHub Releases) |
| `completion` | Generate shell completion scripts (`zsh`, `bash`, `fish`) |
| `version` | Print the CLI version |

### `install` flags

| Flag | Meaning |
|---|---|
| `--source DIR` | botfiles directory (default: saved state, else `~/.botfiles`) |
| `--harnesses a,b` | Harnesses to layer, in this order |
| `--variant V` | Single variant applied last (the v1 form) |
| `--variants a,b` | Variants applied in this order, later ones winning |
| `--skill-sets a,b` | Replace every layer's skill-set list with this one |
| `--link` / `--copy` | Symlink into the target home (default) or copy into it |
| `--target DIR` | Target home (default: `$HOME`) |
| `--state-file FILE` | State file (default: `$XDG_STATE_HOME/botfiles/state.json`) |
| `--dry-run` | Report actions without writing |
| `--no-hooks` | Skip `[workstation]` `post_install` scripts |
| `--quiet` | Suppress per-action output |

In link mode a bare `botfiles install` reloads the saved selection; any flag you
pass replaces the saved value for that field. Copy mode never reads or writes the
state file.

### `fetch` flags

`botfiles fetch [flags] [source ...]` clones or updates every declared
`[skill_sources]` repository (or only the named sources).

| Flag | Meaning |
|---|---|
| `--source DIR` | botfiles directory (default: saved state, else `~/.botfiles`) |
| `--state-file FILE` | State file (default: `$XDG_STATE_HOME/botfiles/state.json`) |
| `--dry-run` | Report clone/update/link actions without modifying `.skill-sources/` |
| `--quiet` | Suppress per-source output |

### `self-update`

`botfiles self-update [--version <v>] [--check] [--dry-run]` detects how the
running binary was installed. Under `mise` it delegates to
`mise use --global github:sdougbrown/botfiles@<version>`. Under Homebrew it
delegates to `brew upgrade --cask botfiles` (or `brew upgrade botfiles` for a
formula install). For system packages (`/usr/bin`), it directs you to the
system package manager. For standalone binaries, it downloads the GitHub
release archive, verifies its SHA-256 against `checksums.txt`, and replaces the
binary atomically.

### Shell completion

`botfiles completion <zsh|bash|fish>` prints a completion script covering
subcommands, flags, and dynamic values from `botfiles.toml` (harnesses,
variants, skill sets, and skill sources). Comma-separated flags complete after
each comma, such as `botfiles install --variants hybrid,<Tab>`.

```sh
# Bash (auto-loaded by bash-completion, or source from .bashrc)
mkdir -p ~/.local/share/bash-completion/completions
botfiles completion bash > ~/.local/share/bash-completion/completions/botfiles

# Zsh (add fpath=(~/.local/share/zsh/site-functions $fpath) before compinit)
mkdir -p ~/.local/share/zsh/site-functions
botfiles completion zsh > ~/.local/share/zsh/site-functions/_botfiles

# Fish
mkdir -p ~/.config/fish/completions
botfiles completion fish > ~/.config/fish/completions/botfiles.fish
```

If `[tools]` also installs CLIs that expose a
[cli-contract](https://github.com/sdougbrown/cli-contract) v1 schema,
`cli-contract completion <shell> <cli>` generates standalone completion scripts
into the same directories. A `[workstation]` `post_install` hook can refresh
all of them on each `botfiles install`.

## `botfiles.toml`

Unknown keys are rejected. `version = 1` is required.

```toml
version = 1

# Tools installed by mise.
[tools]
rg = "14"
"github:sdougbrown/avenor" = "0.55.0"

[shared]
skills_dir = ".agents/skills"                 # $HOME-relative skill tree
skill_sets = ["core"]
files = { "rules/AGENTS.md" = ".agents/AGENTS.md" }
dirs  = { "rules" = ".agents/rules" }

[skill_sources.umpire]
repo = "github:umpire-tools/umpire-skills"    # or any git URL
ref = "main"                                  # branch, tag, or commit SHA
subdir = "skills"                             # default "skills" ("." for repo root)
local = "~/Code/umpire-skills"                # optional local checkout to link

[skill_sets]
review = ["review", "blast-radius"]           # inline list
core   = { file = "skill-sets/core.txt" }     # one name per line, # comments
work-all = { include = ["*"], exclude = ["@personal", "wip-*"] }
umpire   = { source = "umpire", include = ["*"] }

[harnesses.claude]
tools = { "npm:@anthropic-ai/claude-code" = "latest" }
skills_dir = ".claude/skills"
skill_sets = ["core"]
files = { "rules/AGENTS.md" = ".claude/CLAUDE.md" }

[harnesses.gemini]
only_if_exists = ".gemini"                    # link mode: skip when absent
files = { "rules/AGENTS.md" = ".gemini/GEMINI.md" }

[[harnesses.claude.compose]]
dest = ".claude/settings.json"
preserve_existing = true
sources = ["harnesses/claude/settings.json"]
local_overlay = "local/cc-settings.json"
union = ["permissions.additionalDirectories"]

[variants.work]
skill_sets_add = ["review"]
files = { "assignments/work/roster.json" = ".config/avenor/roster.json" }

# A TOML target renders just like a JSON one.
[[variants.work.compose]]
dest = ".config/pi/agent.toml"
expand_home = true
sources = ["harnesses/pi/agent.toml"]

# Workstation-only entries: link mode applies them, copy mode ignores them.
[workstation]
files = { "host/gitconfig" = ".gitconfig" }
dirs  = { "host/bin" = ".local/bin" }
post_install = ["hooks/register-mcp.sh"]
```

| Table | Fields |
|---|---|
| `[tools]` | `name = "version"` |
| `[skill_sources.<name>]` | `repo`, `ref`, `subdir` (default `"skills"`), `local` (optional absolute or `~/` checkout path) |
| `[shared]` | `skills_dir`, `skill_sets`, `files`, `dirs`, `compose` |
| `[harnesses.<name>]` | `tools`, `skills_dir`, `skill_sets`, `files`, `dirs`, `compose` |
| `[variants.<name>]` | `tools`, `skill_sets_add`, `files`, `dirs`, `compose` |
| `[workstation]` | `files`, `dirs`, `compose`, `post_install` (link mode only) |
| `[harnesses.<name>]` also | `only_if_exists` |
| `ComposeSpec` | `dest`, `preserve_existing`, `sources`, `local_overlay`, `union`, `format`, `expand_home` |

### Resolution rules

- Layers apply `shared` → each selected harness in caller order → each selected
  variant in caller order.
- A duplicate destination inside one layer fails closed. A later layer overrides
  an earlier destination, merges `tools` (later wins), and appends compose
  sources to an existing target.
- `variant` and `variants` are mutually exclusive. `--variant V` is the v1 form
  of `--variants V`; duplicate or unknown variant names fail closed.
- `--skill-sets` replaces the skill-set list of every layer, including the
  variant's `skill_sets_add`. It is how a task-scoped run narrows a home.
- Sources must stay inside the botfiles root: relative, clean, and free of
  symlinks that resolve outside it.
- Destinations must be clean, `$HOME`-relative paths: no `..`, no leading `/`.
- Unknown harnesses, variants, and skill sets fail closed, as do missing
  `skills/<name>` directories and `@set` reference cycles.
- A compose target infers JSON or TOML from its extension unless `format` is
  set; `format = "auto"` is the same as leaving it empty, and an unknown
  extension fails closed. Layers that set `format` differently for one `dest`
  fail closed.

### Link mode

Symlinks files, directories, and skill directories into the target home.
Composed files are always written as real files, never symlinks: with
`preserve_existing`, the current target is the lowest layer; then each `sources`
entry in order; then `local_overlay` when present (a missing overlay is a clean
skip). Tables deep-merge and arrays replace, except at dotted paths listed in
`union`, where arrays are unioned in order without duplicates. `expand_home =
true` replaces the literal `{HOME}` token in every string value with the target
home, in both modes, so one manifest renders `/home/user` on a workstation and
`/home/agent` in a container.

`[workstation]` entries and `post_install` scripts apply in link mode only: copy
mode ignores them completely, so a disposable home stays portable and
hook-free. A `post_install` script must live inside the botfiles root; it runs
directly when the owner execute bit is set, else through `/bin/sh` when named
`*.sh`. It runs after every link, skill, and composed file succeeds, with
`BOTFILES_DIR`, `BOTFILES_TARGET`, `BOTFILES_HARNESSES`, `BOTFILES_VARIANTS`,
and `BOTFILES_MODE=link` in its environment. A dry run and `--no-hooks` log the
scripts without running them.

`only_if_exists` gates a harness in link mode only: when the named `$HOME`-
relative path is absent, that harness's files, dirs, skills, and compose
contributions are skipped instead of creating a config directory for an app that
is not installed. Copy mode ignores the gate, so a disposable profile gets
exactly the harnesses it names.

Inside each managed `skills_dir`, link mode prunes symlinks that point back into
`<source>/skills/`, `<source>/.skill-sources/`, or a declared local checkout's
skills directory and are no longer selected. It never removes regular files,
real directories, or symlinks pointing elsewhere.

### External skill sources

`[skill_sources.<name>]` declares an external git repository that supplies skill
directories. `botfiles fetch` clones or updates each repository under
`<source>/.skill-sources/<name>` (which should be gitignored in your botfiles
repo), keeping `install`, `check`, and copy mode completely offline.

Set `local = "~/Code/<repo>"` on a source to use an existing checkout: when
that path exists, `botfiles fetch` and `botfiles install --link` create the
`<source>/.skill-sources/<name>` symlink instead of cloning, `install --link`
stays live against your edits, and `install --copy` copies the skills with
containment checked against that checkout's root. A missing `local` path falls
back to the fetched clone. An existing entry at `.skill-sources/<name>` wins,
except that a dangling symlink to a missing declared `local` path is replaced
by a clone; a manual symlink elsewhere still fails closed as broken. Resolution
also uses an existing `local` checkout directly when the symlink has not been
created yet, so `--dry-run` and `check` stay offline. While linked, skills
follow the checkout's working tree, so `ref` applies only to fetched clones. A
non-git `local` path or a missing `subdir` fails closed.

External sources are opt-in: a skill set without `source` reads local `skills/`
only. Scope a table-form skill set with `source = "<name>"` (for example
`umpire = { source = "umpire", include = ["*"] }`) and include it directly or
via `@umpire`. Name collisions across sources in the same layer fail closed.

### Copy mode

Ignores `preserve_existing`, `local_overlay`, and the workstation state file.
Copies files, directories, and skills as real entries with `0700`/`0600`
(keeping the owner execute bit), dereferences intra-root symlinks into real
entries while rejecting any symlink that escapes the botfiles root or cycles,
and writes composed files atomically with `0600`. It ignores `[workstation]`
and `only_if_exists` entirely.

## Library use

```go
m, err := botfiles.Load("/home/me/.botfiles")
res, err := m.Resolve(botfiles.Select{
	Harnesses:         []string{"claude", "poo"},
	Variants:          []string{"work", "team"},
	SkillSetsOverride: []string{"review"},
})
result, err := res.Apply("/home/me", botfiles.ModeLink, botfiles.ApplyOptions{})
plan, err := res.Plan("/home/me", botfiles.ModeLink) // gated: only_if_exists + workstation
mise := res.MiseTOML() // deterministic [tools] TOML, nil when no tools
```

`botfiles.Check(m, botfiles.CheckOptions{TargetHome: "/home/me"})` returns
findings sorted by level and location; an empty slice means the manifest and the
installed home agree.

## Development

```sh
make verify      # gofmt check, go vet, go test -race, go build
make crosscheck  # GOOS=darwin GOARCH=arm64 vet + build
```
