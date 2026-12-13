package agentsession

import (
	"os"
	"path/filepath"
	"strings"
)

// flagArity says how many values a Claude Code flag takes, the way its
// command-line parser reads them.
type flagArity int

const (
	arityNone     flagArity = iota // a switch
	arityOne                       // exactly one value: "--model opus"
	arityOptional                  // an optional value: "--debug [filter]"
	arityMany                      // one or more values: "--add-dir a b"
)

// claudeKeptFlags are the Claude Code flags (as of 2.1) that a resumed
// session keeps. Flags not listed here are dropped: a value-taking flag
// kept without its value would swallow the "--resume" after it.
var claudeKeptFlags = map[string]flagArity{
	"--add-dir":                            arityMany,
	"--agent":                              arityOne,
	"--agents":                             arityOne,
	"--allow-account-switch":               arityNone,
	"--allow-dangerously-skip-permissions": arityNone,
	"--allowedTools":                       arityMany,
	"--allowed-tools":                      arityMany,
	"--append-system-prompt":               arityOne,
	"--append-system-prompt-file":          arityOne,
	"--autocompact":                        arityOne,
	"--ax-screen-reader":                   arityNone,
	"--bare":                               arityNone,
	"--betas":                              arityMany,
	"--brief":                              arityNone,
	"--chrome":                             arityNone,
	"--dangerously-skip-permissions":       arityNone,
	"-d":                                   arityOptional,
	"--debug":                              arityOptional,
	"--debug-file":                         arityOne,
	"--disable-slash-commands":             arityNone,
	"--disallowedTools":                    arityMany,
	"--disallowed-tools":                   arityMany,
	"--effort":                             arityOne,
	"--exclude-dynamic-system-prompt-sections": arityNone,
	"--fallback-model":                         arityOne,
	"--ide":                                    arityNone,
	"--max-budget-usd":                         arityOne,
	"--mcp-config":                             arityMany,
	"--model":                                  arityOne,
	"-n":                                       arityOne,
	"--name":                                   arityOne,
	"--no-chrome":                              arityNone,
	"--permission-mode":                        arityOne,
	"--plugin-dir":                             arityOne,
	"--plugin-url":                             arityOne,
	"--remote-control":                         arityOptional,
	"--remote-control-session-name-prefix":     arityOne,
	"--restricted":                             arityNone,
	"--safe-mode":                              arityNone,
	"--setting-sources":                        arityOne,
	"--settings":                               arityOne,
	"--strict-mcp-config":                      arityNone,
	"--system-prompt":                          arityOne,
	"--system-prompt-file":                     arityOne,
	"--system-prompt-snapshot":                 arityOne,
	"--tools":                                  arityMany,
	"--verbose":                                arityNone,
}

// claudeDroppedFlags are flags a resumed session must not repeat: they
// pick or create a different session, start a worktree or a cloud or
// desktop session, or download files again. Their values are dropped too.
var claudeDroppedFlags = map[string]flagArity{
	"-c":             arityNone,
	"--continue":     arityNone,
	"-r":             arityOptional,
	"--resume":       arityOptional,
	"--session-id":   arityOne,
	"--fork-session": arityNone,
	"--from-pr":      arityOptional,
	"--teleport":     arityOptional,
	"--cloud":        arityOptional,
	"--environment":  arityOne,
	"--bg":           arityNone,
	"--background":   arityNone,
	"--desktop":      arityNone,
	"-w":             arityOptional,
	"--worktree":     arityOptional,
	"--tmux":         arityOptional,
	"--file":         arityMany,
}

// claudeNonInteractiveFlags mark a run that answers and exits, which has no
// interactive session to resume.
var claudeNonInteractiveFlags = map[string]bool{
	"-p": true, "--print": true,
	"-h": true, "--help": true,
	"-v": true, "--version": true,
}

// ClaudeLaunchFlags returns the flags of a Claude Code command line that a
// resumed session should keep, such as --model or
// --dangerously-skip-permissions. It drops the program itself, prompt
// arguments, flags that choose a session (--resume, --continue and the
// like), and flags it does not know, along with their values. ok is false
// for a non-interactive run (--print, --help, --version), which has no
// session to resume.
//
// argv may start with an interpreter, as in "node .../cli.js" or
// "bash .../claude": the flags are read after the first argument named
// claude or cli.js.
func ClaudeLaunchFlags(argv []string) (flags []string, ok bool) {
	start := -1
	for i, arg := range argv {
		if base := filepath.Base(arg); base == KindClaude || base == "cli.js" {
			start = i + 1
			break
		}
	}
	if start < 0 {
		return nil, true
	}
	args := argv[start:]
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break // the rest is the prompt
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			continue // a prompt argument
		}
		name, _, hasValue := strings.Cut(arg, "=")
		if claudeNonInteractiveFlags[name] {
			return nil, false
		}
		arity, kept := claudeKeptFlags[name]
		if !kept {
			arity = claudeDroppedFlags[name]
		}
		end := i + 1
		if !hasValue {
			end = flagValuesEnd(args, i+1, arity)
		}
		if kept {
			flags = append(flags, args[i:end]...)
		}
		i = end - 1
	}
	return flags, true
}

// flagValuesEnd returns the index just past the values that a flag of the
// given arity takes, starting at args[from].
func flagValuesEnd(args []string, from int, arity flagArity) int {
	isValue := func(i int) bool { return i < len(args) && !strings.HasPrefix(args[i], "-") }
	switch arity {
	case arityOne:
		if from < len(args) {
			return from + 1
		}
	case arityOptional:
		if isValue(from) {
			return from + 1
		}
	case arityMany:
		end := from
		for isValue(end) {
			end++
		}
		return end
	}
	return from
}

// ValidSessionID reports whether id looks like a Claude Code session ID: a
// UUID's hex digits and dashes, nothing that could reach the shell or a
// file path.
func ValidSessionID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, r := range id {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F' || r == '-') {
			return false
		}
	}
	return true
}

// ClaudeTranscriptExists reports whether Claude Code still has the
// transcript of session id, which it keeps as
// <config-dir>/projects/<project>/<id>.jsonl.
func (d Detector) ClaudeTranscriptExists(id string) bool {
	if d.ClaudeConfigDir == "" || !ValidSessionID(id) {
		return false
	}
	matches, err := filepath.Glob(filepath.Join(d.ClaudeConfigDir, "projects", "*", id+".jsonl"))
	if err != nil {
		return false
	}
	for _, m := range matches {
		if info, err := os.Stat(m); err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}
