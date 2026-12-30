package cli

import (
	"fmt"
	"io"
	"os"

	"github.com/weill-labs/amux/internal/usage"
)

const (
	sendKeysUsage     = usage.CLI + usage.SendKeys
	captureUsage      = "usage: amux capture [--client] [pane] [--history <pane>] [--ansi] [--colors] [--format json [--no-styles] [--palette]]"
	logUsage          = "usage: amux log <clients|panes>"
	debugUsage        = "usage: amux debug <goroutines|profile|heap|info|socket|frames|scrollback|client-goroutines|client-profile|client-heap> [--summary] [--raw] [--output <path>] [--duration <duration-or-seconds>]"
	leadUsage         = "usage: amux lead [pane] | amux lead --clear"
	metaUsage         = usage.CLI + usage.Meta
	moveUsage         = "usage: amux move <pane> up|down | amux move <pane> (--before <target>|--after <target>|--to-column <target>) | amux move <pane> --to-window <name|index> [--auto]"
	spawnUsage        = "usage: amux spawn [--auto] [--at <pane>] [--window <name|index>] [--vertical|--horizontal] [--root] [--focus] [--name NAME] [--task TASK] [--color COLOR]"
	swapUsage         = "usage: amux swap <pane1> <pane2> [--tree] | amux swap forward | amux swap backward"
	cursorUsage       = usage.CLI + usage.Cursor
	focusUsage        = "usage: amux focus <pane>"
	listClientsUsage  = "usage: amux list-clients"
	listUsage         = usage.CLI + usage.List
	listWindowsUsage  = "usage: amux list-windows"
	renameUsage       = usage.CLI + usage.Rename
	renameWindowUsage = usage.CLI + usage.RenameWindow
	resetUsage        = usage.CLI + usage.Reset
	respawnUsage      = "usage: amux respawn <pane>"
	resizeWindowUsage = usage.CLI + usage.ResizeWindow
	rotateUsage       = "usage: amux rotate [--reverse]"
	selectWindowUsage = usage.CLI + usage.SelectWindow
	statusUsage       = "usage: amux status"
	undoUsage         = "usage: amux undo"
	waitUsage         = usage.CLI + usage.Wait
	newWindowUsage    = "usage: amux new-window [--name NAME]"
	closeWindowUsage  = "usage: amux close-window"
	nextWindowUsage   = "usage: amux next-window"
	prevWindowUsage   = "usage: amux prev-window"
	lastWindowUsage   = "usage: amux last-window"
	zoomUsage         = "usage: amux zoom [pane]"
	copyModeUsage     = usage.CLI + usage.CopyMode
	broadcastUsage    = usage.CLI + usage.Broadcast
	resizePaneUsage   = usage.CLI + usage.ResizePane
	equalizeUsage     = "usage: amux equalize [--vertical|--all]"
	metaSetUsage      = usage.CLI + usage.MetaSet
	metaGetUsage      = usage.CLI + usage.MetaGet
	metaRmUsage       = usage.CLI + usage.MetaRm
)

// commandUsageByName holds --help text for commands outside the
// sessionCommandSpecs table, which carries its own usage.
var commandUsageByName = map[string]string{
	"_layout-json":     "usage: amux _layout-json",
	"_server":          "usage: amux _server [session]",
	"capture":          captureUsage,
	"debug":            debugUsage,
	"doctor":           doctorUsage,
	"equalize":         equalizeUsage,
	"events":           "usage: amux events [--filter type1,type2] [--pane <ref>] [--client <id>] [--no-reconnect]",
	"install-terminfo": "usage: amux install-terminfo",
	"kill":             "usage: amux kill [--cleanup] [--timeout <duration>] [pane]",
	"kill-server":      stopServerUsage,
	"lead":             leadUsage,
	"log":              logUsage,
	"meta":             metaUsage,
	"move":             moveUsage,
	"new":              "usage: amux new [name]",
	"reload-server":    "usage: amux reload-server",
	"send-keys":        sendKeysUsage,
	"spawn":            spawnUsage,
	"swap":             swapUsage,
	"version":          "usage: amux version [--hash|--json]",
}

func hasHelpFlag(args []string) bool {
	for _, arg := range args {
		if isHelpFlag(arg) {
			return true
		}
	}
	return false
}

func isHelpFlag(arg string) bool {
	return arg == "--help" || arg == "-h"
}

// takesNoArgs reports whether a command has no arguments, so that a help flag
// after a stray one can only be a request for help.
func takesNoArgs(name string) bool {
	switch name {
	case "install-terminfo", "reload-server":
		return true
	}
	spec, ok := sessionCommandSpecs()[name]
	return ok && spec.forward == forwardNoArgs
}

// commandHelpRequested reports whether args, a command name and its
// arguments, ask for the command's help: a help flag as the first argument,
// or anywhere for a command that takes none. Other commands look for a later
// help flag themselves, because it may be data, as in the keys of send-keys.
func commandHelpRequested(args []string) bool {
	if len(args) < 2 {
		return false
	}
	return isHelpFlag(args[1]) || (takesNoArgs(args[0]) && hasHelpFlag(args[1:]))
}

func MaybePrintCommandHelp(stdout io.Writer, args []string) bool {
	if !commandHelpRequested(args) {
		return false
	}
	text, ok := commandUsage(args[0])
	if !ok {
		return false
	}
	fmt.Fprintln(stdout, text)
	return true
}

// sendKeysHelpRequested reports whether -h/--help appears among the send-keys
// target and options. Scanning stops at the first key token, mirroring the
// server parser, so a literal `-h` inside the key payload is sent to the pane
// instead of printing usage.
func sendKeysHelpRequested(args []string) bool {
	if len(args) == 0 {
		return false
	}
	if isHelpFlag(args[0]) {
		return true
	}
	i := 1
	if args[0] == "--window" {
		i = 2
	}
	for i < len(args) {
		switch args[i] {
		case "-h", "--help":
			return true
		case "--via", "--client", "--wait", "--timeout", "--delay-final":
			i += 2
		case "--submit", "--hex":
			i++
		default:
			return false
		}
	}
	return false
}

func MaybePrintKeyCommandUsage(stdout, stderr io.Writer, args []string, usage string, minArgs int) (handled bool, exitCode int) {
	if sendKeysHelpRequested(args) {
		fmt.Fprintln(stdout, usage)
		return true, 0
	}
	if len(args) < minArgs {
		fmt.Fprintln(stderr, usage)
		return true, 1
	}
	return false, 0
}

func MaybePrintSendKeysUsage(stdout, stderr io.Writer, args []string) (handled bool, exitCode int) {
	if handled, exitCode := MaybePrintKeyCommandUsage(stdout, stderr, args, sendKeysUsage, 2); handled {
		return handled, exitCode
	}
	if args[0] == "--window" && len(args) < 3 {
		fmt.Fprintln(stderr, sendKeysUsage)
		return true, 1
	}
	return false, 0
}

func PrintUsage() {
	WriteUsage(os.Stdout)
}

func WriteUsage(w io.Writer) {
	fmt.Fprint(w, `amux — Agent-Centric Terminal Multiplexer

Usage:
  amux [-s session]                    Start or attach to amux session
  amux [-s session] new [name]         Start or attach to a named session
  amux [-s session] list [--no-cwd] [--json]    List panes with metadata
  amux [-s session] status             Show pane/window summary
  amux [-s session] kill-server [--force]
                                       Stop the session's server and its panes for good (no crash recovery);
                                       refuses while clients are attached unless --force
  amux [-s session] list-clients       List attached clients + client-local UI state
  amux [-s session] log clients        Show recent client attach/detach history
  amux [-s session] log panes          Show pane create/exit history with exit cwd/branch context
  amux [-s session] debug goroutines   Print a live goroutine dump from the server pprof endpoint
  amux [-s session] debug goroutines --summary
                                       Print a goroutine state histogram from the server pprof endpoint
  amux [-s session] debug profile [--duration 30s]
                                       Stream a CPU profile from the server pprof endpoint
  amux [-s session] debug heap         Print a live heap profile summary from the server pprof endpoint
  amux [-s session] debug heap --raw [--output heap.pprof]
                                       Stream a raw heap profile from the server pprof endpoint
  amux [-s session] debug info         Print server runtime info and recent watchdog log lines
  amux [-s session] debug socket       Print the Unix socket path for the server pprof endpoint
  amux [-s session] debug frames       Dump client render frame stats from the attached client
  amux [-s session] debug scrollback   Show per-pane server scrollback memory estimates
  amux [-s session] debug client-goroutines
                                       Print a live goroutine dump from the latest attached client pprof endpoint
  amux [-s session] debug client-profile [--duration 30s]
                                       Stream a CPU profile from the latest attached client pprof endpoint
  amux [-s session] debug client-heap  Print a live heap profile summary from the latest attached client pprof endpoint
  amux doctor [check]                  Run health checks; amux doctor fonts prints font diagnostics
  amux [-s session] capture            Capture full composited screen
  amux [-s session] capture --client [pane]
                                       Capture the attached client's displayed screen
  amux [-s session] capture --client --format json [pane]
                                       Capture JSON from the attached client, including its UI state and copy mode
  amux [-s session] capture --history --format json
                                       Capture full-session JSON with each pane's scrollback in a separate history field
  amux [-s session] capture --format json --no-styles [pane]
                                       Capture JSON without the styled-text list (styles)
  amux [-s session] capture --format json --palette [pane]
                                       Capture JSON with each pane's 256-color terminal palette (terminal.palette)
  amux [-s session] capture <pane>     Capture a single pane's output
  amux [-s session] capture --history <pane>
                                       Capture a pane's retained history + visible screen
  amux [-s session] capture --ansi     Capture with ANSI escape codes
  amux [-s session] capture --colors   Capture border color map
  amux [-s session] send-keys (<pane>|--window <index|name>) [--via pty|client] [--client <id>] [--wait ready|ui=input-idle] [--timeout <duration>] [--delay-final <duration>] [--submit] [--hex] <keys>...
                                       Send keystrokes to a pane
  amux [-s session] broadcast (--panes <pane,pane,...> | --window <index|name> | --match <glob>) [--hex] <keys>...
                                       Send the same keystrokes to multiple panes
  amux [-s session] spawn [--auto] [--at <pane>] [--window <name|index>] [--vertical|--horizontal] [--root] [--focus] [--name NAME] [--task TASK] [--color COLOR]
                                       Create a new pane using default spawn, column-fill auto spawn, or targeted split placement
  amux [-s session] zoom [pane]        Toggle zoom (maximize) a pane
  amux [-s session] swap <p1> <p2> [--tree]
                                       Swap two panes, or their root-level groups with --tree
  amux [-s session] swap forward|backward
                                       Swap the active pane with its next or previous sibling
  amux [-s session] move <pane> up|down
                                       Move a pane one slot within its split group
  amux [-s session] move <pane> --before <target>
  amux [-s session] move <pane> --after <target>
  amux [-s session] move <pane> --to-column <target>
                                       Reorder a pane relative to another pane or move it into another column
  amux [-s session] rotate             Rotate pane positions forward
  amux [-s session] rotate --reverse   Rotate pane positions backward
  amux [-s session] reset <pane>       Clear pane history and reset terminal state
  amux [-s session] respawn <pane>     Restart a pane shell in place
  amux [-s session] resize-pane <pane> <dir> [n]
                                       Resize pane (dir: left/right/up/down)
  amux [-s session] equalize [--vertical|--all]
                                       Rebalance root columns, column rows, or both
  amux [-s session] kill <pane>        Kill a pane
  amux [-s session] undo              Undo last pane close
  amux [-s session] focus <pane>       Focus a pane by name or ID
  amux [-s session] rename <pane> <n>  Rename a pane
  amux [-s session] lead [pane]
  amux [-s session] lead --clear
                                       Set or clear the lead pane
  amux [-s session] copy-mode [pane] [--wait ui=copy-mode-shown] [--timeout <duration>]
                                       Enter copy/scroll mode for a pane
  amux [-s session] meta set <pane> key=value [key=value...]
  amux [-s session] meta get <pane> [key]
  amux [-s session] meta rm <pane> key [key...]
                                       Manage generic pane metadata
  amux [-s session] new-window         Create a new window
  amux [-s session] close-window       Close the active window
  amux [-s session] list-windows       List all windows
  amux [-s session] select-window <n>  Switch to window by index or name
  amux [-s session] next-window        Switch to next window
  amux [-s session] prev-window        Switch to previous window
  amux [-s session] last-window        Switch to the previously active window
  amux [-s session] rename-window <n>  Rename the active window
  amux [-s session] resize-window <c> <r>
                                       Resize window to cols x rows
  amux [-s session] events [--filter type1,type2] [--pane <ref>] [--client <id>] [--no-reconnect]
                                       Stream events as NDJSON (layout, output, idle, busy, exited, client-connect, client-disconnect, display-panes-*, choose-*, copy-mode-*, input-*)
  amux [-s session] cursor layout      Show current layout cursor
  amux [-s session] cursor clipboard   Show current clipboard cursor
  amux [-s session] cursor ui [--client <id>]
                                       Show current client UI cursor
  amux [-s session] wait layout [--after N] [--timeout 3s]
                                       Block until the next layout change after the cursor
  amux [-s session] wait clipboard [--after N] [--timeout 3s]
                                       Block until the next clipboard write after the cursor
  amux [-s session] wait content <pane> <substring> [--timeout 3s]
                                       Block until substring appears in pane
  amux [-s session] wait idle <pane> [--settle 2s] [--timeout 60s]
                                       Block until pane VT output quiesces
  amux [-s session] wait busy <pane> [--timeout 5s]
                                       Block until pane has a foreground process
  amux [-s session] wait ready <pane> [--timeout 10s]
                                       Block until pane VT output settles and no foreground process remains
  amux [-s session] wait exited <pane> [--timeout 5s]
                                       Block until pane has no foreground process
  amux [-s session] wait checkpoint [--after N] [--timeout 15s]
                                       Block until a crash checkpoint write completes
  amux [-s session] wait ui <event> [--client <id>] [--after N] [--timeout 5s]
                                       Block until a client-local UI state is reached
  amux install-terminfo                Install amux terminfo into ~/.terminfo
  amux version                         Show build version

Panes can be referenced by name (pane-1) or ID (1).

Inside an amux session:
  Ctrl-a \                           Root-level split left/right
  Ctrl-a -                           Split active pane top/bottom
  Ctrl-a |                           Split active pane left/right
  Ctrl-a _                           Root-level split top/bottom
  Ctrl-a a                           Spawn pane in column-fill order
  Ctrl-a x                           Kill active pane
  Ctrl-a X                           Close active window
  Ctrl-a z                           Toggle zoom on active pane
  Ctrl-a q                           Show pane labels and jump to a pane
  Ctrl-a }                           Swap active pane with next
  Ctrl-a {                           Swap active pane with previous
  Ctrl-a o                           Cycle focus to next pane
  Ctrl-a h/j/k/l                     Focus left/down/up/right
  Ctrl-a arrow keys                  Focus in arrow direction
  Alt+h/j/k/l                        Focus left/down/up/right (no prefix)
  Ctrl-a H/J/K/L                     Resize pane left/down/up/right
  Ctrl-a [                           Enter copy/scroll mode
  Ctrl-a c                           Create new window
  Ctrl-a n                           Next window
  Ctrl-a p                           Previous window
  Ctrl-a ;                           Last active window
  Ctrl-a s                           Open window/pane chooser
  Ctrl-a w                           Open window chooser
  Ctrl-a 1-9                         Select window by number
  Ctrl-a r                           Hot reload (re-exec binary)
  Ctrl-a d                           Detach from session
  Ctrl-a Ctrl-a                      Send literal Ctrl-a

See https://github.com/weill-labs/amux for config format.`)
}

// commandUsage returns the --help text for a CLI command.
func commandUsage(name string) (string, bool) {
	if spec, ok := sessionCommandSpecs()[name]; ok {
		return spec.usage, true
	}
	text, ok := commandUsageByName[name]
	return text, ok
}
