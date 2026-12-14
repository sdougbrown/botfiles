# botfiles

Build an agent home from one manifest. `botfiles.toml` declares the files,
directories, skill sets, harness configs, composed JSON, and `mise` tools that
belong in `$HOME`; this CLI and Go library turn that manifest into real links on
a workstation or a clean copy inside a disposable container.

Module: `github.com/sdougbrown/botfiles`. Dependencies: the Go standard library
plus `github.com/pelletier/go-toml/v2`.

## Quickstart

```sh
# A botfiles directory holds the manifest and every source it names.
mkdir -p ~/.botfiles/skills/review ~/.botfiles/rules
printf 'version = 1\n' > ~/.botfiles/botfiles.toml

# Install on this workstation: symlinks into $HOME, remembers the selection.
botfiles install --source ~/.botfiles --harnesses claude --variant work --link

# Rebuild the same selection later without repeating it.
botfiles install

# Inspect what was saved, and what is on disk.
botfiles status
botfiles check --target "$HOME"

# Hand the same selection to mise.
botfiles tools --harnesses claude --variant work > mise.toml
```

`botfiles install --copy --target /tmp/disposable` builds a self-contained home
for a container: real files, `0700`/`0600`, no symlinks, no host state.

## Commands

| Command | Purpose |
|---|---|
| `install` | Resolve the selection and apply it to a target home |
| `status` | Print the saved workstation selection |
| `check` | Validate the manifest, skills, sources, and installed links |
| `tools` | Print the merged `mise.toml` for a selection |
| `version` | Print the CLI version |

### `install` flags

| Flag | Meaning |
|---|---|
| `--source DIR` | botfiles directory (default: saved state, else `~/.botfiles`) |
| `--harnesses a,b` | Harnesses to layer, in this order |
| `--variant V` | Variant applied last |
| `--skill-sets a,b` | Replace every layer's skill-set list with this one |
| `--link` / `--copy` | Symlink into the target home (default) or copy into it |
| `--target DIR` | Target home (default: `$HOME`) |
| `--state-file FILE` | State file (default: `$XDG_STATE_HOME/botfiles/state.json`) |
| `--dry-run` | Report actions without writing |
| `--quiet` | Suppress per-action output |

In link mode a bare `botfiles install` reloads the saved selection; any flag you
pass replaces the saved value for that field. Copy mode never reads or writes the
state file.

## `botfiles.toml` v1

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

[skill_sets]
review = ["review", "blast-radius"]           # inline list
core   = { file = "skill-sets/core.txt" }     # one name per line, # comments
work-all = { include = ["*"], exclude = ["@personal", "wip-*"] }

[harnesses.claude]
tools = { "npm:@anthropic-ai/claude-code" = "latest" }
skills_dir = ".claude/skills"
skill_sets = ["core"]
files = { "rules/AGENTS.md" = ".claude/CLAUDE.md" }

[[harnesses.claude.compose]]
dest = ".claude/settings.json"
preserve_existing = true
sources = ["harnesses/claude/settings.json"]
local_overlay = "local/cc-settings.json"
union = ["permissions.additionalDirectories"]

[variants.work]
skill_sets_add = ["review"]
files = { "assignments/work/roster.json" = ".config/avenor/roster.json" }
```

| Table | Fields |
|---|---|
| `[tools]` | `name = "version"` |
| `[shared]` | `skills_dir`, `skill_sets`, `files`, `dirs`, `compose` |
| `[harnesses.<name>]` | `tools`, `skills_dir`, `skill_sets`, `files`, `dirs`, `compose` |
| `[variants.<name>]` | `tools`, `skill_sets_add`, `files`, `dirs`, `compose` |
| `ComposeSpec` | `dest`, `preserve_existing`, `sources`, `local_overlay`, `union` |

### Resolution rules

- Layers apply `shared` → each selected harness in caller order → `variant`.
- A duplicate destination inside one layer fails closed. A later layer overrides
  an earlier destination and appends compose sources to an existing target.
- `--skill-sets` replaces the skill-set list of every layer, including the
  variant's `skill_sets_add`. It is how a task-scoped run narrows a home.
- Sources must stay inside the botfiles root: relative, clean, and free of
  symlinks that resolve outside it.
- Destinations must be clean, `$HOME`-relative paths: no `..`, no leading `/`.
- Unknown harnesses, variants, and skill sets fail closed, as do missing
  `skills/<name>` directories and `@set` reference cycles.

### Link mode

Symlinks files, directories, and skill directories into the target home.
Composed JSON is always written as a real file, never a symlink: with
`preserve_existing`, the current target is the lowest layer; then each `sources`
entry in order; then `local_overlay` when present (a missing overlay is a clean
skip). Objects deep-merge and arrays replace, except at dotted paths listed in
`union`, where string arrays are unioned in order without duplicates.

Inside each managed `skills_dir`, link mode prunes symlinks that point back into
`<source>/skills/` and are no longer selected. It never removes regular files,
real directories, or symlinks pointing elsewhere.

### Copy mode

Ignores `preserve_existing`, `local_overlay`, and the workstation state file.
Copies files, directories, and skills as real entries with `0700`/`0600`
(keeping the owner execute bit), rejects symlinks inside copied trees, and
writes composed JSON atomically with `0600`.

## Library use

```go
m, err := botfiles.Load("/home/me/.botfiles")
res, err := m.Resolve(botfiles.Select{
	Harnesses:         []string{"claude", "poo"},
	Variant:           "work",
	SkillSetsOverride: []string{"review"},
})
result, err := res.Apply("/home/me", botfiles.ModeLink, botfiles.ApplyOptions{})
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
