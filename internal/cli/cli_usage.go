package cli

import (
	"fmt"
	"io"
	"os"
)

const (
	sendKeysUsage  = "usage: amux send-keys (<pane>|--window <index|name>) [--via pty|client] [--client <id>] [--wait ready|ui=input-idle] [--timeout <duration>] [--delay-final <duration>] [--submit] [--hex] <keys>..."
	mouseUsage     = "usage: amux mouse [--client <id>] [--timeout <duration>] (press <x> <y> | motion <x> <y> | release <x> <y> | click <x> <y> | click <pane> [--status-line] | drag <pane> --to <pane>)"
	captureUsage   = "usage: amux capture [--client] [pane] [--history <pane>] [--ansi] [--colors]"
	logUsage       = "usage: amux log <clients|panes>"
	debugUsage     = "usage: amux debug <dump|goroutines|profile|heap|info|socket|frames|scrollback|client-goroutines|client-profile|client-heap> [--summary] [--raw] [--output <path>] [--duration <duration-or-seconds>]"
	diagUsage      = "usage: amux _diag [dump|goroutines|heap|info] [--output <path>]"
	leadUsage      = "usage: amux lead [pane] | amux lead --clear"
	metaUsage      = "usage: amux meta <set|get|rm> ..."
	mcpServerUsage = "usage: amux mcp-server"
	msgUsage       = "usage: amux msg <send|reply|inbox|list|drain-status|read|ack|thread> ..."
	msgSendUsage   = "usage: amux msg send [--from <pane>] --to <pane[,pane...]> [--subject text] [--topic name] [--group name] [--metadata json] [--reply-to msg-id] (--body text|--body-file path|-|stdin) [--wait-read|--wait-ack] [--timeout duration] [--format json]"
	msgReplyUsage  = "usage: amux msg reply <msg-id> [--from <pane>] [--to <pane[,pane...]>] [--subject text] [--topic name] [--group name] [--metadata json] [--ack ok|error|seen] [--ack-note text] (--body text|--body-file path|stdin) [--format json]"
	msgInboxUsage  = `usage: amux msg inbox [pane] [--unread] [--format json]
       amux msg list [pane] [--unread] [--format json]

json output: array of summary objects. Optional fields are omitted when empty.
summary fields: id string; sender pane_address; recipient pane_address; subject string; topics array<string>; groups array<string>; thread_id string; in_reply_to string; created_at string; delivered_at string; read_at string; acked_at string; ack_status string; ack_note string; body_size integer; part_count integer.
pane_address fields: id integer; name string; host string.`
	msgDrainStatusUsage = `usage: amux msg drain-status [pane] [--format json]

json output: object with unread integer; unacked integer; pending integer; pending_fingerprint string; pending_ids array<string>; latest array<summary>.
summary has the same fields as msg inbox JSON; latest subjects may be truncated and bodies/metadata are omitted.`
	msgReadUsage = `usage: amux msg read <msg-id> [--for pane] [--peek] [--format json]

json output: object with id string; sender pane_address; recipients array<pane_address>; subject string; topics array<string>; groups array<string>; thread_id string; in_reply_to string; created_at string; read_at string; body string; body_size integer; part_count integer; delivery delivery_state; metadata object.
pane_address fields: id integer; name string; host string.
delivery_state fields: message_id string; recipient pane_address; delivered_at string; read_at string; acked_at string; ack_status string; ack_note string; last_event_seq integer.`
	msgAckUsage       = "usage: amux msg ack <msg-id> [--for pane] [--status ok|error|seen] [--note text] [--format json]"
	msgThreadUsage    = "usage: amux msg thread <topic|msg-id> [--format json]"
	moveUsage         = "usage: amux move <pane> up|down | amux move <pane> (--before <target>|--after <target>|--to-column <target>)"
	remoteUsage       = "usage: amux remote <add|discover|list|rm|panes|windows|status|attach|attach-window|detach|detach-window|resize> ..."
	spawnUsage        = "usage: amux spawn [--auto] [--at <pane>] [--window <name|index>] [--vertical|--horizontal] [--root] [--focus] [--attach amux://REMOTE/SESSION/pane/(name|id)/SELECTOR] [--name NAME] [--task TASK] [--color COLOR]"
	swapUsage         = "usage: amux swap <pane1> <pane2> [--tree] | amux swap forward | amux swap backward"
	cursorUsage       = "usage: amux cursor <layout|clipboard|ui> [--client <id>]"
	focusUsage        = "usage: amux focus <pane>"
	listClientsUsage  = "usage: amux list-clients"
	listUsage         = "usage: amux list [--no-cwd] [--json]"
	listWindowsUsage  = "usage: amux list-windows"
	renameUsage       = "usage: amux rename <pane> <new-name>"
	renameWindowUsage = "usage: amux rename-window <name>"
	resetUsage        = "usage: amux reset <pane>"
	respawnUsage      = "usage: amux respawn <pane>"
	resizeWindowUsage = "usage: amux resize-window <cols> <rows>"
	rotateUsage       = "usage: amux rotate [--reverse]"
	selectWindowUsage = "usage: amux select-window <index|name>"
	statusUsage       = "usage: amux status"
	undoUsage         = "usage: amux undo"
	waitUsage         = "usage: amux wait <idle|busy|exited|ready|content|layout|clipboard|checkpoint|ui|msg> ..."
	newWindowUsage    = "usage: amux new-window [--name NAME]"
	closeWindowUsage  = "usage: amux close-window"
	nextWindowUsage   = "usage: amux next-window"
	prevWindowUsage   = "usage: amux prev-window"
	lastWindowUsage   = "usage: amux last-window"
	zoomUsage         = "usage: amux zoom [pane]"
)

var commandUsageByName = map[string]string{
	"_diag":            diagUsage,
	"_layout-json":     "usage: amux _layout-json",
	"_server":          "usage: amux _server [session]",
	"broadcast":        "usage: amux broadcast (--panes <pane,pane,...> | --window <index|name> | --match <glob>) [--hex] <keys>...",
	"capture":          captureUsage,
	"copy-mode":        "usage: amux copy-mode [pane] [--wait ui=copy-mode-shown] [--timeout <duration>]",
	"cursor":           cursorUsage,
	"debug":            debugUsage,
	"doctor":           doctorUsage,
	"equalize":         "usage: amux equalize [--vertical|--all]",
	"events":           "usage: amux events [--filter type1,type2] [--pane <ref>] [--client <id>] [--no-reconnect]",
	"focus":            focusUsage,
	"install-terminfo": "usage: amux install-terminfo",
	"kill":             "usage: amux kill [--cleanup] [--remote] [--timeout <duration>] [pane]",
	"lead":             leadUsage,
	"list":             listUsage,
	"list-clients":     listClientsUsage,
	"list-windows":     listWindowsUsage,
	"log":              logUsage,
	"meta":             metaUsage,
	"mcp-server":       mcpServerUsage,
	"msg":              msgUsage,
	"mouse":            mouseUsage,
	"move":             moveUsage,
	"new":              "usage: amux new [name]",
	"new-window":       newWindowUsage,
	"close-window":     closeWindowUsage,
	"next-window":      nextWindowUsage,
	"prev-window":      prevWindowUsage,
	"last-window":      lastWindowUsage,
	"rename":           renameUsage,
	"rename-window":    renameWindowUsage,
	"remote":           remoteUsage,
	"reset":            resetUsage,
	"respawn":          respawnUsage,
	"resize-pane":      "usage: amux resize-pane <pane> <direction> [delta]",
	"resize-window":    resizeWindowUsage,
	"rotate":           rotateUsage,
	"select-window":    selectWindowUsage,
	"send-keys":        sendKeysUsage,
	"spawn":            spawnUsage,
	"status":           statusUsage,
	"undo":             undoUsage,
	"swap":             swapUsage,
	"version":          "usage: amux version [--hash|--json]",
	"wait":             waitUsage,
	"zoom":             zoomUsage,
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

func MaybePrintCommandHelp(stdout io.Writer, args []string) bool {
	if len(args) < 2 {
		return false
	}
	if !isHelpFlag(args[1]) {
		return false
	}
	usage, ok := commandUsageByName[args[0]]
	if !ok {
		return false
	}
	fmt.Fprintln(stdout, usage)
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
  amux [-s session] list-clients       List attached clients + client-local UI state
  amux [-s session] log clients        Show recent client attach/detach history
  amux [-s session] log panes          Show pane create/exit history with exit cwd/branch context
  amux [-s session] debug goroutines   Print a live goroutine dump from the server pprof endpoint
  amux [-s session] debug goroutines --summary
                                       Print a goroutine state histogram from the server pprof endpoint
  amux [-s session] debug dump         Print a live goroutine dump from the server pprof endpoint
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
  amux [-s session] capture --history --format json
                                       Capture full-session JSON with per-pane scrollback prepended to content
  amux [-s session] capture <pane>     Capture a single pane's output
  amux [-s session] capture --history <pane>
                                       Capture a pane's retained history + visible screen
  amux [-s session] capture --ansi     Capture with ANSI escape codes
  amux [-s session] capture --colors   Capture border color map
  amux [-s session] send-keys (<pane>|--window <index|name>) [--via pty|client] [--client <id>] [--wait ready|ui=input-idle] [--timeout <duration>] [--delay-final <duration>] [--submit] [--hex] <keys>...
                                       Send keystrokes to a pane
  amux [-s session] mouse [--client <id>] [--timeout <duration>] ...
                                       Simulate mouse input through an attached client
  amux [-s session] broadcast (--panes <pane,pane,...> | --window <index|name> | --match <glob>) [--hex] <keys>...
                                       Send the same keystrokes to multiple panes
  amux [-s session] spawn [--auto] [--at <pane>] [--window <name|index>] [--vertical|--horizontal] [--root] [--focus] [--attach amux://REMOTE/SESSION/pane/(name|id)/SELECTOR] [--name NAME] [--task TASK] [--color COLOR]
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
  amux [-s session] remote <add|list|rm|panes|windows|status|attach|attach-window|detach|detach-window|resize> ...
                                       Manage remote amux hosts; mirror remote panes and windows
  amux [-s session] remote windows <name>
                                       List a remote host's windows
  amux [-s session] remote attach-window amux://REMOTE/SESSION/window/(name|index)/SELECTOR
                                       Mirror a whole remote window into a new local window
  amux [-s session] remote detach-window <local-window>
                                       Tear down a mirrored remote window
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
  amux [-s session] mcp-server         Run the amux MCP server over stdio
  amux [-s session] msg send --from <pane> --to <pane[,pane...]> [--subject text] (--body text|--body-file path|stdin) [--format json]
  amux [-s session] msg reply <msg-id> [--from <pane>] [--to <pane[,pane...]>] (--body text|--body-file path|stdin) [--ack ok|error|seen] [--format json]
  amux [-s session] msg inbox|list [pane] [--unread] [--format json]
  amux [-s session] msg drain-status [pane] [--format json]
  amux [-s session] msg read <msg-id> [--for pane] [--peek] [--format json]
  amux [-s session] msg ack <msg-id> [--for pane] [--status ok|error|seen] [--note text] [--format json]
                                       Manage pane mailbox messages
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
  Ctrl-a q                           Show pane labels for quick jump
  Ctrl-a 1-9                         Select window by number
  Ctrl-a r                           Hot reload (re-exec binary)
  Ctrl-a d                           Detach from session
  Ctrl-a Ctrl-a                      Send literal Ctrl-a

See https://github.com/weill-labs/amux for config format.`)
}
