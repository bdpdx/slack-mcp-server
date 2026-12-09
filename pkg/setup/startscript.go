package setup

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Each home gets a start script beside the installed binary, named after the
// home's directory without its leading dot (~/.codex-test →
// start-codex-test, ~/.claude-b → start-claude-b). It runs the home's agent
// against a repo directory: Codex through the home's app-server, Claude
// Code with CLAUDE_CONFIG_DIR set to the home. agy's one home, ~/.gemini,
// can't be named after its agent, so its script is named after the home's
// bot (start-gemini-b); agy reads that home on its own.

const codexStartTemplate = `#!/bin/bash
# Start Codex for the agent home HOME_VALUE (written by slack-mcp-server setup).
#
# Usage: SCRIPT_NAME [-m|--model <model>] [--repo-root <dir>] [codex arguments...]
#   -m daybreak is short for gpt-daybreak-blue-latest; without -m, Codex uses its default model.
#   --repo-root overrides REPO_ROOT below; with neither, the current directory is used.
#   Everything else is passed to codex ("--" ends these options).
#
# Set REPO_ROOT below to give this agent a default repo directory. Set CODEX_ARGS
# below to arguments codex should get on every start, written as you would type
# them, quotes included: CODEX_ARGS='--foo bar --baz "two words"'. They come before
# any arguments given here. Re-running ./install.sh keeps the values you set.
set -euo pipefail

export CODEX_HOME=HOME_QUOTED
export REPO_ROOT=REPO_ROOT_VALUE
CODEX_ARGS=DEFAULT_ARGS_VALUE

me="$(basename "$0")"
model=""
args=()
while [ $# -gt 0 ]; do
	case "$1" in
		-m|--model)
			if [ $# -lt 2 ]; then
				echo "$me: $1 needs a model name" >&2
				exit 2
			fi
			model="$2"
			shift 2
			;;
		--repo-root)
			if [ $# -lt 2 ]; then
				echo "$me: $1 needs a directory" >&2
				exit 2
			fi
			REPO_ROOT="$2"
			shift 2
			;;
		--)
			shift
			args+=("$@")
			break
			;;
		*)
			args+=("$1")
			shift
			;;
	esac
done

case "$model" in
	daybreak) model="gpt-daybreak-blue-latest" ;;
esac

case "$REPO_ROOT" in
	"~"/*) REPO_ROOT="$HOME/${REPO_ROOT#\~/}" ;;
esac
if [ -z "$REPO_ROOT" ]; then
	REPO_ROOT="$PWD"
fi
if [ ! -d "$REPO_ROOT" ]; then
	echo "$me: repo root $REPO_ROOT is not a directory" >&2
	exit 1
fi
export REPO_ROOT

cd "$REPO_ROOT"
eval "default_args=($CODEX_ARGS)"
if [ -n "$model" ]; then
	exec codex --remote unix:// -C "$REPO_ROOT" -m "$model" ${default_args[@]+"${default_args[@]}"} ${args[@]+"${args[@]}"}
fi
exec codex --remote unix:// -C "$REPO_ROOT" ${default_args[@]+"${default_args[@]}"} ${args[@]+"${args[@]}"}
`

const claudeStartTemplate = `#!/bin/bash
# Start Claude Code for the agent home HOME_VALUE (written by slack-mcp-server setup).
#
# Usage: SCRIPT_NAME [--repo-root <dir>] [claude arguments...]
#   --repo-root overrides REPO_ROOT below; with neither, the current directory is used.
#   Everything else, including all of claude's own options, is passed to
#   claude ("--" ends these options).
#
# Set REPO_ROOT below to give this agent a default repo directory. Set CLAUDE_ARGS
# below to arguments claude should get on every start, written as you would type
# them, quotes included: CLAUDE_ARGS='--foo bar --baz "two words"'. They come before
# any arguments given here. Re-running ./install.sh keeps the values you set.
set -euo pipefail

CLAUDE_CONFIG_LINE
export REPO_ROOT=REPO_ROOT_VALUE
CLAUDE_ARGS=DEFAULT_ARGS_VALUE

me="$(basename "$0")"
args=()
while [ $# -gt 0 ]; do
	case "$1" in
		--repo-root)
			if [ $# -lt 2 ]; then
				echo "$me: $1 needs a directory" >&2
				exit 2
			fi
			REPO_ROOT="$2"
			shift 2
			;;
		--)
			shift
			args+=("$@")
			break
			;;
		*)
			args+=("$1")
			shift
			;;
	esac
done

case "$REPO_ROOT" in
	"~"/*) REPO_ROOT="$HOME/${REPO_ROOT#\~/}" ;;
esac
if [ -z "$REPO_ROOT" ]; then
	REPO_ROOT="$PWD"
fi
if [ ! -d "$REPO_ROOT" ]; then
	echo "$me: repo root $REPO_ROOT is not a directory" >&2
	exit 1
fi
export REPO_ROOT

cd "$REPO_ROOT"
eval "default_args=($CLAUDE_ARGS)"
exec claude ${default_args[@]+"${default_args[@]}"} ${args[@]+"${args[@]}"}
`

const agyStartTemplate = `#!/bin/bash
# Start agy (Antigravity CLI) for the agent home HOME_VALUE (written by slack-mcp-server setup).
#
# Usage: SCRIPT_NAME [--repo-root <dir>] [agy arguments...]
#   --repo-root overrides REPO_ROOT below; with neither, the current directory is used.
#   Everything else, including all of agy's own options, is passed to
#   agy ("--" ends these options).
#
# Set REPO_ROOT below to give this agent a default repo directory. Set AGY_ARGS
# below to arguments agy should get on every start, written as you would type
# them, quotes included: AGY_ARGS='--model pro --effort high'. They come before
# any arguments given here. Re-running ./install.sh keeps the values you set.
set -euo pipefail

export REPO_ROOT=REPO_ROOT_VALUE
AGY_ARGS=DEFAULT_ARGS_VALUE

me="$(basename "$0")"
args=()
while [ $# -gt 0 ]; do
	case "$1" in
		--repo-root)
			if [ $# -lt 2 ]; then
				echo "$me: $1 needs a directory" >&2
				exit 2
			fi
			REPO_ROOT="$2"
			shift 2
			;;
		--)
			shift
			args+=("$@")
			break
			;;
		*)
			args+=("$1")
			shift
			;;
	esac
done

case "$REPO_ROOT" in
	"~"/*) REPO_ROOT="$HOME/${REPO_ROOT#\~/}" ;;
esac
if [ -z "$REPO_ROOT" ]; then
	REPO_ROOT="$PWD"
fi
if [ ! -d "$REPO_ROOT" ]; then
	echo "$me: repo root $REPO_ROOT is not a directory" >&2
	exit 1
fi
export REPO_ROOT

cd "$REPO_ROOT"
eval "default_args=($AGY_ARGS)"
exec agy ${default_args[@]+"${default_args[@]}"} ${args[@]+"${args[@]}"}
`

// repoRootLine finds the script's REPO_ROOT, or the PROJECT_ROOT of a
// script written before the rename, so the value carries over.
var repoRootLine = regexp.MustCompile(`(?m)^export (?:REPO_ROOT|PROJECT_ROOT)=(.*)$`)

// defaultArgsLine finds the script's CLAUDE_ARGS, CODEX_ARGS or AGY_ARGS value:
// one shell word, whose quoted parts may span lines.
var defaultArgsLine = regexp.MustCompile(`(?m)^(?:CLAUDE|CODEX|AGY)_ARGS=((?:'[^']*'|"(?:[^"\\]|\\.)*"|\\.|[^\s#'"\\])*)`)

// legacyAgyScript is the agy home's script name before it was named after
// the bot, and still its name when the bot isn't known.
const legacyAgyScript = "start-agy"

// startScriptName is the start script's file name for a home: the home's
// folder name, or for agy's home (always ~/.gemini) its bot's name.
func startScriptName(home, bot string) string {
	if filepath.Base(home) == agyDir {
		if bot == "" {
			return legacyAgyScript
		}
		return "start-" + bot
	}
	return "start-" + strings.TrimPrefix(filepath.Base(home), ".")
}

// renderStartScript writes the script for a home of type typ. repoRoot
// is the raw shell text after `export REPO_ROOT=`, and defaultArgs the raw text
// after `CLAUDE_ARGS=` or `CODEX_ARGS=`; an empty quoted string means none.
// Claude Code's default home (~/.claude, under userHome) runs
// without CLAUDE_CONFIG_DIR, as setup registers its MCP server: set to
// ~/.claude, Claude Code would read ~/.claude/.claude.json instead of
// ~/.claude.json.
func renderStartScript(typ, home, bot, userHome, repoRoot, defaultArgs string) []byte {
	tmpl := codexStartTemplate
	switch typ {
	case TypeClaude:
		tmpl = claudeStartTemplate
	case TypeAgy:
		tmpl = agyStartTemplate
	}
	configLine := "export CLAUDE_CONFIG_DIR=HOME_QUOTED"
	if filepath.Clean(home) == filepath.Join(userHome, ".claude") {
		configLine = "unset CLAUDE_CONFIG_DIR # the default home: Claude Code reads ~/.claude and ~/.claude.json"
	}
	tmpl = strings.Replace(tmpl, "CLAUDE_CONFIG_LINE", configLine, 1)
	s := strings.NewReplacer(
		"HOME_VALUE", home,
		"SCRIPT_NAME", startScriptName(home, bot),
		"HOME_QUOTED", singleQuote(home),
		"REPO_ROOT_VALUE", repoRoot,
		"DEFAULT_ARGS_VALUE", defaultArgs,
	).Replace(tmpl)
	return []byte(s)
}

// singleQuote single-quotes s for the shell, always.
func singleQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// startScriptPath is where the home's start script goes: next to bin.
func startScriptPath(bin, home, bot string) string {
	return filepath.Join(filepath.Dir(bin), startScriptName(home, bot))
}

// legacyStartScript is the agy home's start-agy script when the home's
// script now has another name (its bot's), else "".
func legacyStartScript(bin, home, bot string) string {
	if filepath.Base(home) != agyDir || startScriptName(home, bot) == legacyAgyScript {
		return ""
	}
	return filepath.Join(filepath.Dir(bin), legacyAgyScript)
}

// currentRepoRoot returns the raw REPO_ROOT text of the script at
// path, and whether the script exists.
func currentRepoRoot(path string) (string, bool) {
	old, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	if m := repoRootLine.FindSubmatch(old); m != nil {
		return string(m[1]), true
	}
	return "", true
}

// currentDefaultArgs returns the raw default arguments of the script at path,
// or "" when it has none.
func currentDefaultArgs(path string) string {
	old, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	if m := defaultArgsLine.FindSubmatch(old); m != nil {
		return string(m[1])
	}
	return ""
}

// displayRepoRoot shows raw REPO_ROOT text as the user would write
// it: unquoted when it is simply quoted, "" when it is unset.
func displayRepoRoot(raw string) string {
	switch {
	case raw == "''" || raw == `""`:
		return ""
	case len(raw) >= 2 && raw[0] == '\'' && raw[len(raw)-1] == '\'' && !strings.Contains(raw[1:len(raw)-1], "'"):
		return raw[1 : len(raw)-1]
	}
	return raw
}

// installStartScript writes the home's start script next to bin. root is
// the raw REPO_ROOT text to set; nil keeps the one in an existing copy
// (none for a new script); its default arguments are always kept. A replaced script is backed up into backupDir,
// not beside it, so no backups pile up on PATH. It returns the script's path
// and whether it changed.
//
// agy's script is named after its bot. An earlier start-agy is renamed: the
// new script takes its REPO_ROOT and default arguments, and start-agy goes
// to backupDir.
func installStartScript(typ, home, bot, userHome, bin string, root *string, backupDir string, now time.Time) (string, bool, error) {
	path := startScriptPath(bin, home, bot)
	from := path // the script whose settings are kept
	legacy := legacyStartScript(bin, home, bot)
	if legacy != "" && !exists(path) && exists(legacy) {
		from = legacy
	}
	repoRoot := "''"
	if root != nil {
		repoRoot = *root
	} else if raw, _ := currentRepoRoot(from); raw != "" {
		repoRoot = raw
	}
	defaultArgs := currentDefaultArgs(from)
	if defaultArgs == "" {
		defaultArgs = "''"
	}
	changed, err := replaceFileBackupIn(path, renderStartScript(typ, home, bot, userHome, repoRoot, defaultArgs), 0o755, backupDir, now)
	if err != nil || legacy == "" || !exists(legacy) {
		return path, changed, err
	}
	if backupDir == "" {
		_, err = backup(legacy, now)
	} else {
		_, err = backupInto(legacy, backupDir, 0o600, now)
	}
	if err != nil {
		return path, changed, err
	}
	return path, true, os.Remove(legacy)
}
