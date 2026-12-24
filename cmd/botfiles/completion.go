package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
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
	source = expandLeadingTilde(source)
	stateFile = expandLeadingTilde(stateFile)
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

func expandLeadingTilde(p string) string {
	if p == "" {
		return ""
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if p == "~" {
				return home
			}
			return filepath.Join(home, filepath.FromSlash(strings.TrimPrefix(p, "~/")))
		}
	}
	return p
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
    cmd+=(--source "${(Q)opt_args[--source]}")
  fi
  if [[ -n "${opt_args[--state-file]:-}" ]]; then
    cmd+=(--state-file "${(Q)opt_args[--state-file]}")
  fi
  items=(${(f)"$("${cmd[@]}" "$kind" 2>/dev/null)"})
  items=(${items:#})
  [[ ${#items[@]} -eq 0 ]] && return 1
  if [[ "$comma" == "1" ]]; then
    compset -P '*,'
  fi
  compadd -- "${items[@]}"
}

_botfiles() {
  local context state state_descr line
  typeset -A opt_args

  local -a commands
  commands=(
`)
	for _, cmd := range cliCommands {
		fmt.Fprintf(&b, "    '%s:%s'\n", cmd.name, escapeZshDescribe(cmd.desc))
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
		b.WriteString("            '(-h --help)'{-h,--help}'[Show help]'")
		switch {
		case cmd.argKind != "":
			fmt.Fprintf(&b, " \\\n            '*:source:_botfiles_complete_dynamic %s 0'\n", cmd.argKind)
		case len(cmd.argEnums) > 0:
			fmt.Fprintf(&b, " \\\n            '1:shell:(%s)'\n", strings.Join(cmd.argEnums, " "))
		default:
			b.WriteString("\n")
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
	desc := escapeZshArgDesc(fl.desc)
	repeat := ""
	if fl.comma {
		repeat = "*"
	}
	switch fl.kind {
	case flagBool:
		return fmt.Sprintf("'--%s[%s]'", fl.name, desc)
	case flagDir:
		return fmt.Sprintf("'--%s=[%s]:dir:_directories'", fl.name, desc)
	case flagFile:
		return fmt.Sprintf("'--%s=[%s]:file:_files'", fl.name, desc)
	case flagHarnesses:
		return fmt.Sprintf("'%s--%s=[%s]:harnesses:_botfiles_complete_dynamic harnesses %d'", repeat, fl.name, desc, boolToInt(fl.comma))
	case flagVariants:
		return fmt.Sprintf("'%s--%s=[%s]:variants:_botfiles_complete_dynamic variants %d'", repeat, fl.name, desc, boolToInt(fl.comma))
	case flagSkillSets:
		return fmt.Sprintf("'%s--%s=[%s]:skill-sets:_botfiles_complete_dynamic skill-sets %d'", repeat, fl.name, desc, boolToInt(fl.comma))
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
_botfiles_complete_words() {
  local kind="$1"
  local cur="$2"
  local src="$3"
  local stf="$4"
  local comma="$5"
  local out_prefix="$6"
  local prefix="$out_prefix"
  local token="$cur"
  if [[ "$comma" == "1" && "$cur" == *,* ]]; then
    prefix="${out_prefix}${cur%,*},"
    token="${cur##*,}"
  fi
  local -a args=(__complete)
  if [[ -n "$src" ]]; then
    args+=(--source "$src")
  fi
  if [[ -n "$stf" ]]; then
    args+=(--state-file "$stf")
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

_botfiles_complete_path() {
  local kind="$1"
  local cur="$2"
  local out_prefix="$3"
  local item
  while IFS= read -r item; do
    [[ -z "$item" ]] && continue
    COMPREPLY+=("${out_prefix}${item}")
  done < <(compgen "$kind" -- "$cur")
}

_botfiles_completions() {
  COMPREPLY=()
  local cur prev cmd src="" stf=""
  cur="${COMP_WORDS[COMP_CWORD]}"
  prev="${COMP_WORDS[COMP_CWORD-1]}"

  local i
  for ((i = 1; i < COMP_CWORD; i++)); do
    case "${COMP_WORDS[i]}" in
      --source)
        if [[ $((i + 1)) -lt COMP_CWORD && "${COMP_WORDS[i+1]}" == "=" ]]; then
          if [[ $((i + 2)) -lt COMP_CWORD ]]; then
            src="${COMP_WORDS[i+2]}"
          fi
        elif [[ $((i + 1)) -lt COMP_CWORD ]]; then
          src="${COMP_WORDS[i+1]}"
        fi
        ;;
      --source=*)
        src="${COMP_WORDS[i]#--source=}"
        ;;
      --state-file)
        if [[ $((i + 1)) -lt COMP_CWORD && "${COMP_WORDS[i+1]}" == "=" ]]; then
          if [[ $((i + 2)) -lt COMP_CWORD ]]; then
            stf="${COMP_WORDS[i+2]}"
          fi
        elif [[ $((i + 1)) -lt COMP_CWORD ]]; then
          stf="${COMP_WORDS[i+1]}"
        fi
        ;;
      --state-file=*)
        stf="${COMP_WORDS[i]#--state-file=}"
        ;;
    esac
  done

  if [[ $COMP_CWORD -eq 1 ]]; then
    local item
    for item in ` + strings.Join(cmdNames, " ") + `; do
      [[ "$item" == "$cur"* ]] && COMPREPLY+=("$item")
    done
    return 0
  fi

  cmd="${COMP_WORDS[1]}"

  # Normalize --flag=val whether bash split on '=' or kept one token.
  local flag="" val="$cur" out_prefix=""
  if [[ "$cur" == --*=* ]]; then
    flag="${cur%%=*}"
    val="${cur#*=}"
    out_prefix="${flag}="
  elif [[ "$cur" == "=" && $COMP_CWORD -ge 2 ]]; then
    flag="$prev"
    val=""
  elif [[ "$prev" == "=" && $COMP_CWORD -ge 3 ]]; then
    flag="${COMP_WORDS[COMP_CWORD-2]}"
    val="$cur"
  else
    flag="$prev"
  fi

  case "$flag" in
    --source|--target)
      _botfiles_complete_path -d "$val" "$out_prefix"
      return 0
      ;;
    --state-file)
      _botfiles_complete_path -f "$val" "$out_prefix"
      return 0
      ;;
    --harnesses)
      _botfiles_complete_words harnesses "$val" "$src" "$stf" 1 "$out_prefix"
      return 0
      ;;
    --variants)
      _botfiles_complete_words variants "$val" "$src" "$stf" 1 "$out_prefix"
      return 0
      ;;
    --variant)
      _botfiles_complete_words variants "$val" "$src" "$stf" 0 "$out_prefix"
      return 0
      ;;
    --skill-sets)
      _botfiles_complete_words skill-sets "$val" "$src" "$stf" 1 "$out_prefix"
      return 0
      ;;
    --version)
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
			fmt.Fprintf(&b, "        _botfiles_complete_words %s \"$cur\" \"$src\" \"$stf\" 0 \"\"\n", cmd.argKind)
			b.WriteString("      fi\n")
		} else if len(cmd.argEnums) > 0 {
			b.WriteString("      if [[ $COMP_CWORD -eq 2 ]]; then\n")
			fmt.Fprintf(&b, "        COMPREPLY=($(compgen -W \"%s\" -- \"$cur\"))\n", strings.Join(cmd.argEnums, " "))
			b.WriteString("      fi\n")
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
	b.WriteString(`# Generated by "botfiles completion fish".
function __botfiles_complete_dyn
  set -l kind $argv[1]
  set -l comma $argv[2]
  set -l tokens (commandline -opc)
  set -l args __complete
  set -l i 1
  while test $i -le (count $tokens)
    set -l t $tokens[$i]
    if test "$t" = "--source"; and test (math $i + 1) -le (count $tokens)
      set -a args --source $tokens[(math $i + 1)]
    else if string match -q -- '--source=*' "$t"
      set -a args --source (string replace -- '--source=' '' "$t")
    else if test "$t" = "--state-file"; and test (math $i + 1) -le (count $tokens)
      set -a args --state-file $tokens[(math $i + 1)]
    else if string match -q -- '--state-file=*' "$t"
      set -a args --state-file (string replace -- '--state-file=' '' "$t")
    end
    set i (math $i + 1)
  end
  set -a args $kind
  set -l cur (commandline -ct)
  set -l prefix ""
  if test "$comma" = "1"; and string match -q -- '*,*' "$cur"
    set prefix (string replace -r -- '[^,]*$' '' "$cur")
  end
  for item in (botfiles $args 2>/dev/null)
    echo "$prefix$item"
  end
end

complete -c botfiles -f

`)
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
				fmt.Fprintf(&b, " -r -a '(__botfiles_complete_dyn harnesses %d)'", boolToInt(fl.comma))
			case flagVariants:
				fmt.Fprintf(&b, " -r -a '(__botfiles_complete_dyn variants %d)'", boolToInt(fl.comma))
			case flagSkillSets:
				fmt.Fprintf(&b, " -r -a '(__botfiles_complete_dyn skill-sets %d)'", boolToInt(fl.comma))
			default:
				b.WriteString(" -r")
			}
			fmt.Fprintf(&b, " -d '%s'\n", escapeFishSingle(fl.desc))
		}
		if cmd.argKind != "" {
			fmt.Fprintf(&b, "complete -c botfiles -n '%s' -a '(__botfiles_complete_dyn %s 0)'\n", cond, cmd.argKind)
		}
		if len(cmd.argEnums) > 0 {
			enumCond := fmt.Sprintf("%s; and not __fish_seen_subcommand_from %s", cond, strings.Join(cmd.argEnums, " "))
			fmt.Fprintf(&b, "complete -c botfiles -n '%s' -a '%s'\n", enumCond, strings.Join(cmd.argEnums, " "))
		}
	}
	return b.String()
}

func escapeZshDescribe(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "'", `'\''`)
	s = strings.ReplaceAll(s, ":", `\:`)
	return s
}

func escapeZshArgDesc(s string) string {
	s = escapeZshDescribe(s)
	s = strings.ReplaceAll(s, "[", `\[`)
	s = strings.ReplaceAll(s, "]", `\]`)
	return s
}

func escapeFishSingle(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "'", `\'`)
	return s
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
