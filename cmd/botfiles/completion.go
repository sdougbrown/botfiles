package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/sdougbrown/botfiles"
)

type flagValueKind int

const (
	flagBool flagValueKind = iota
	flagString
	flagDir
	flagFile
	flagHarnesses
	flagVariants
	flagSkillSets
)

type completionFlag struct {
	name  string
	desc  string
	kind  flagValueKind
	comma bool
}

type completionCmd struct {
	name     string
	desc     string
	flags    []completionFlag
	argKind  string   // optional dynamic __complete kind for positional args
	argEnums []string // optional static enum choices for positional args
}

// cliCommands is the single source of truth for shell completion scripts.
var cliCommands = []completionCmd{
	{
		name: "install",
		desc: "Install the selected layers into a target home",
		flags: []completionFlag{
			{name: "source", desc: "Botfiles directory containing botfiles.toml", kind: flagDir},
			{name: "harnesses", desc: "Comma-separated harnesses, applied in order", kind: flagHarnesses, comma: true},
			{name: "skill-sets", desc: "Comma-separated skill sets overriding every layer", kind: flagSkillSets, comma: true},
			{name: "variant", desc: "Single variant to apply last", kind: flagVariants},
			{name: "variants", desc: "Comma-separated variants applied in order", kind: flagVariants, comma: true},
			{name: "link", desc: "Symlink into the target home (default)", kind: flagBool},
			{name: "copy", desc: "Copy into the target home (disposable, stateless)", kind: flagBool},
			{name: "target", desc: "Target home directory", kind: flagDir},
			{name: "state-file", desc: "Workstation state file", kind: flagFile},
			{name: "dry-run", desc: "Report actions without writing", kind: flagBool},
			{name: "quiet", desc: "Suppress per-action output", kind: flagBool},
			{name: "no-hooks", desc: "Skip [workstation] post_install scripts", kind: flagBool},
		},
	},
	{
		name:    "fetch",
		desc:    "Clone or update declared [skill_sources] repos",
		argKind: "skill-sources",
		flags: []completionFlag{
			{name: "source", desc: "Botfiles directory containing botfiles.toml", kind: flagDir},
			{name: "state-file", desc: "Workstation state file", kind: flagFile},
			{name: "dry-run", desc: "Report actions without cloning or updating", kind: flagBool},
			{name: "quiet", desc: "Suppress per-source output", kind: flagBool},
		},
	},
	{
		name: "status",
		desc: "Print the saved workstation selection",
		flags: []completionFlag{
			{name: "state-file", desc: "Workstation state file", kind: flagFile},
		},
	},
	{
		name: "check",
		desc: "Validate the manifest, skills, and installed links",
		flags: []completionFlag{
			{name: "source", desc: "Botfiles directory containing botfiles.toml", kind: flagDir},
			{name: "target", desc: "Target home to verify installed links in", kind: flagDir},
			{name: "state-file", desc: "Workstation state file to validate", kind: flagFile},
			{name: "variant", desc: "Single variant to check", kind: flagVariants},
			{name: "variants", desc: "Comma-separated variants to check, in order", kind: flagVariants, comma: true},
			{name: "harnesses", desc: "Comma-separated harnesses to check", kind: flagHarnesses, comma: true},
			{name: "skill-sets", desc: "Comma-separated skill sets overriding every layer", kind: flagSkillSets, comma: true},
		},
	},
	{
		name: "tools",
		desc: "Print the merged mise.toml for a selection",
		flags: []completionFlag{
			{name: "source", desc: "Botfiles directory containing botfiles.toml", kind: flagDir},
			{name: "variant", desc: "Single variant whose tools to merge", kind: flagVariants},
			{name: "variants", desc: "Comma-separated variants whose tools to merge", kind: flagVariants, comma: true},
			{name: "harnesses", desc: "Comma-separated harnesses whose tools to merge", kind: flagHarnesses, comma: true},
		},
	},
	{
		name: "self-update",
		desc: "Update the botfiles CLI binary",
		flags: []completionFlag{
			{name: "version", desc: "Target version (e.g. 0.3.0 or latest)", kind: flagString},
			{name: "check", desc: "Check whether a newer version is available", kind: flagBool},
			{name: "dry-run", desc: "Report the upgrade without modifying anything", kind: flagBool},
		},
	},
	{
		name:     "completion",
		desc:     "Generate shell completion script (zsh, bash, fish)",
		argEnums: []string{"zsh", "bash", "fish"},
	},
	{
		name: "version",
		desc: "Print the CLI version",
	},
}

func runCompletion(args []string, stdout, stderr io.Writer) error {
	fs := flagSet("completion", stderr)
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: botfiles completion <zsh|bash|fish>\n")
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return exitf(2, "completion: expected one shell name (zsh, bash, or fish)")
	}
	switch strings.ToLower(strings.TrimSpace(fs.Arg(0))) {
	case "zsh":
		_, err := io.WriteString(stdout, renderZshCompletion())
		return err
	case "bash":
		_, err := io.WriteString(stdout, renderBashCompletion())
		return err
	case "fish":
		_, err := io.WriteString(stdout, renderFishCompletion())
		return err
	default:
		return exitf(2, "completion: unsupported shell %q (want zsh, bash, or fish)", fs.Arg(0))
	}
}

// runCompleteHelper prints dynamic completion candidates for one manifest
// dimension. Errors exit cleanly with no output so shell completion never
// prints diagnostics into the user's prompt.
func runCompleteHelper(args []string, stdout io.Writer) error {
	var source, stateFile string
	fs := flagSet("__complete", io.Discard)
	fs.StringVar(&source, "source", "", "")
	fs.StringVar(&stateFile, "state-file", "", "")
	if err := fs.Parse(args); err != nil || fs.NArg() != 1 {
		return nil
	}
	if source == "" {
		if saved, err := botfiles.LoadState(stateFile); err == nil && saved != nil && saved.Source != "" {
			source = saved.Source
		}
	}
	if source == "" {
		var err error
		source, err = defaultSource()
		if err != nil {
			return nil
		}
	}
	m, err := botfiles.Load(source)
	if err != nil {
		return nil
	}
	var items []string
	switch fs.Arg(0) {
	case "harnesses":
		items = m.HarnessNames()
	case "variants":
		items = m.VariantNames()
	case "skill-sets":
		items = m.SkillSetNames()
	case "skill-sources":
		items = m.SkillSourceNames()
	default:
		return nil
	}
	for _, item := range items {
		fmt.Fprintln(stdout, item)
	}
	return nil
}

func renderZshCompletion() string {
	var b strings.Builder
	b.WriteString(`#compdef botfiles

# Generated by "botfiles completion zsh".
_botfiles_complete_dynamic() {
  local kind="$1"
  local comma="$2"
  local -a items
  local -a cmd
  cmd=(botfiles __complete)
  if [[ -n "${opt_args[--source]:-}" ]]; then
    cmd+=(--source "${opt_args[--source]}")
  fi
  items=("${(@f)$("${cmd[@]}" "$kind" 2>/dev/null)}")
  [[ ${#items[@]} -eq 0 ]] && return 0
  if [[ "$comma" == "1" ]]; then
    compset -P '*,'
  fi
  compadd -Q -- "${items[@]}"
}

_botfiles() {
  local context state state_descr line
  typeset -A opt_args

  local -a commands
  commands=(
`)
	for _, cmd := range cliCommands {
		fmt.Fprintf(&b, "    '%s:%s'\n", cmd.name, escapeZshSingle(cmd.desc))
	}
	b.WriteString(`  )

  _arguments -C \
    '(-h --help)'{-h,--help}'[Show help]' \
    '(-v --version)'{-v,--version}'[Print version]' \
    '1:command:->cmd' \
    '*::arg:->args'

  case "$state" in
    cmd)
      _describe -t commands 'botfiles command' commands
      ;;
    args)
      case "$words[1]" in
`)
	for _, cmd := range cliCommands {
		fmt.Fprintf(&b, "        %s)\n", cmd.name)
		if len(cmd.flags) == 0 && cmd.argKind == "" && len(cmd.argEnums) == 0 {
			b.WriteString("          return 0\n")
			b.WriteString("          ;;\n")
			continue
		}
		b.WriteString("          _arguments \\\n")
		for _, fl := range cmd.flags {
			b.WriteString("            " + zshFlagSpec(fl) + " \\\n")
		}
		switch {
		case cmd.argKind != "":
			fmt.Fprintf(&b, "            '*:source:_botfiles_complete_dynamic %s 0'\n", cmd.argKind)
		case len(cmd.argEnums) > 0:
			fmt.Fprintf(&b, "            '1:shell:(%s)'\n", strings.Join(cmd.argEnums, " "))
		default:
			b.WriteString("            '(-h --help)'{-h,--help}'[Show help]'\n")
		}
		b.WriteString("          ;;\n")
	}
	b.WriteString(`      esac
      ;;
  esac
}

if [[ "${funcstack[1]:-}" == "_botfiles" ]]; then
  _botfiles "$@"
else
  compdef _botfiles botfiles
fi
`)
	return b.String()
}

func zshFlagSpec(fl completionFlag) string {
	desc := escapeZshSingle(fl.desc)
	switch fl.kind {
	case flagBool:
		return fmt.Sprintf("'--%s[%s]'", fl.name, desc)
	case flagDir:
		return fmt.Sprintf("'--%s=[%s]:dir:_directories'", fl.name, desc)
	case flagFile:
		return fmt.Sprintf("'--%s=[%s]:file:_files'", fl.name, desc)
	case flagHarnesses:
		return fmt.Sprintf("'--%s=[%s]:harnesses:_botfiles_complete_dynamic harnesses %d'", fl.name, desc, boolToInt(fl.comma))
	case flagVariants:
		return fmt.Sprintf("'--%s=[%s]:variants:_botfiles_complete_dynamic variants %d'", fl.name, desc, boolToInt(fl.comma))
	case flagSkillSets:
		return fmt.Sprintf("'--%s=[%s]:skill-sets:_botfiles_complete_dynamic skill-sets %d'", fl.name, desc, boolToInt(fl.comma))
	default:
		return fmt.Sprintf("'--%s=[%s]:value:'", fl.name, desc)
	}
}

func renderBashCompletion() string {
	var b strings.Builder
	cmdNames := make([]string, 0, len(cliCommands))
	for _, cmd := range cliCommands {
		cmdNames = append(cmdNames, cmd.name)
	}
	b.WriteString(`# Generated by "botfiles completion bash".
_botfiles_complete_comma() {
  local kind="$1"
  local cur="$2"
  local src="$3"
  local prefix=""
  local token="$cur"
  if [[ "$cur" == *,* ]]; then
    prefix="${cur%,*},"
    token="${cur##*,}"
  fi
  local -a args=(__complete)
  if [[ -n "$src" ]]; then
    args+=(--source "$src")
  fi
  args+=("$kind")
  local item
  while IFS= read -r item; do
    [[ -z "$item" ]] && continue
    if [[ "$item" == "$token"* ]]; then
      COMPREPLY+=("${prefix}${item}")
    fi
  done < <(botfiles "${args[@]}" 2>/dev/null)
}

_botfiles_completions() {
  local cur prev cmd src=""
  cur="${COMP_WORDS[COMP_CWORD]}"
  prev="${COMP_WORDS[COMP_CWORD-1]}"

  local i
  for ((i = 1; i < COMP_CWORD; i++)); do
    if [[ "${COMP_WORDS[i]}" == "--source" && $((i + 1)) -lt COMP_CWORD ]]; then
      src="${COMP_WORDS[i+1]}"
    elif [[ "${COMP_WORDS[i]}" == --source=* ]]; then
      src="${COMP_WORDS[i]#--source=}"
    fi
  done

  if [[ $COMP_CWORD -eq 1 ]]; then
    COMPREPLY=($(compgen -W "` + strings.Join(cmdNames, " ") + `" -- "$cur"))
    return 0
  fi

  cmd="${COMP_WORDS[1]}"
  case "$prev" in
    --source|--target)
      COMPREPLY=($(compgen -d -- "$cur"))
      return 0
      ;;
    --state-file)
      COMPREPLY=($(compgen -f -- "$cur"))
      return 0
      ;;
    --harnesses)
      _botfiles_complete_comma harnesses "$cur" "$src"
      return 0
      ;;
    --variant|--variants)
      _botfiles_complete_comma variants "$cur" "$src"
      return 0
      ;;
    --skill-sets)
      _botfiles_complete_comma skill-sets "$cur" "$src"
      return 0
      ;;
  esac

  case "$cmd" in
`)
	for _, cmd := range cliCommands {
		fmt.Fprintf(&b, "    %s)\n", cmd.name)
		flagWords := make([]string, 0, len(cmd.flags))
		for _, fl := range cmd.flags {
			flagWords = append(flagWords, "--"+fl.name)
		}
		if cmd.argKind != "" {
			b.WriteString("      if [[ \"$cur\" == -* ]]; then\n")
			fmt.Fprintf(&b, "        COMPREPLY=($(compgen -W \"%s\" -- \"$cur\"))\n", strings.Join(flagWords, " "))
			b.WriteString("      else\n")
			fmt.Fprintf(&b, "        _botfiles_complete_comma %s \"$cur\" \"$src\"\n", cmd.argKind)
			b.WriteString("      fi\n")
		} else if len(cmd.argEnums) > 0 {
			fmt.Fprintf(&b, "      COMPREPLY=($(compgen -W \"%s\" -- \"$cur\"))\n", strings.Join(cmd.argEnums, " "))
		} else if len(flagWords) > 0 {
			fmt.Fprintf(&b, "      COMPREPLY=($(compgen -W \"%s\" -- \"$cur\"))\n", strings.Join(flagWords, " "))
		}
		b.WriteString("      ;;\n")
	}
	b.WriteString(`  esac
}

complete -F _botfiles_completions botfiles
`)
	return b.String()
}

func renderFishCompletion() string {
	var b strings.Builder
	b.WriteString("# Generated by \"botfiles completion fish\".\n")
	b.WriteString("complete -c botfiles -f\n\n")
	for _, cmd := range cliCommands {
		fmt.Fprintf(&b, "complete -c botfiles -n '__fish_use_subcommand' -a '%s' -d '%s'\n", cmd.name, escapeFishSingle(cmd.desc))
	}
	for _, cmd := range cliCommands {
		if len(cmd.flags) == 0 && cmd.argKind == "" && len(cmd.argEnums) == 0 {
			continue
		}
		b.WriteString("\n")
		cond := fmt.Sprintf("__fish_seen_subcommand_from %s", cmd.name)
		for _, fl := range cmd.flags {
			fmt.Fprintf(&b, "complete -c botfiles -n '%s' -l '%s'", cond, fl.name)
			switch fl.kind {
			case flagBool:
			case flagDir:
				b.WriteString(" -r -a '(__fish_complete_directories)'")
			case flagFile:
				b.WriteString(" -r -F")
			case flagHarnesses:
				b.WriteString(" -r -a '(botfiles __complete harnesses 2>/dev/null)'")
			case flagVariants:
				b.WriteString(" -r -a '(botfiles __complete variants 2>/dev/null)'")
			case flagSkillSets:
				b.WriteString(" -r -a '(botfiles __complete skill-sets 2>/dev/null)'")
			default:
				b.WriteString(" -r")
			}
			fmt.Fprintf(&b, " -d '%s'\n", escapeFishSingle(fl.desc))
		}
		if cmd.argKind != "" {
			fmt.Fprintf(&b, "complete -c botfiles -n '%s' -a '(botfiles __complete %s 2>/dev/null)'\n", cond, cmd.argKind)
		}
		if len(cmd.argEnums) > 0 {
			fmt.Fprintf(&b, "complete -c botfiles -n '%s' -a '%s'\n", cond, strings.Join(cmd.argEnums, " "))
		}
	}
	return b.String()
}

func escapeZshSingle(s string) string {
	s = strings.ReplaceAll(s, "'", `'\''`)
	s = strings.ReplaceAll(s, "[", `\[`)
	s = strings.ReplaceAll(s, "]", `\]`)
	s = strings.ReplaceAll(s, ":", `\:`)
	return s
}

func escapeFishSingle(s string) string {
	return strings.ReplaceAll(s, "'", `\'`)
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
