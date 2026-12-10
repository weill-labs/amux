// Package usage holds the usage synopses for commands that both the CLI and
// the server validate, so the two report the same text.
//
// Each synopsis starts with the command name. The server reports
// Server + synopsis ("usage: reset <pane>") and the amux binary prints
// CLI + synopsis ("usage: amux reset <pane>"). Both are constant expressions.
package usage

const (
	// Server prefixes a synopsis as the server reports it in command errors.
	Server = "usage: "
	// CLI prefixes a synopsis as the amux binary prints it.
	CLI = "usage: amux "
)

const (
	Broadcast    = "broadcast (--panes <pane,pane,...> | --window <index|name> | --match <glob>) [--hex] <keys>..."
	CopyMode     = "copy-mode [pane] [--wait ui=copy-mode-shown] [--timeout <duration>]"
	Cursor       = "cursor <layout|clipboard|ui> [--client <id>]"
	List         = "list [--no-cwd] [--json]"
	Meta         = "meta <set|get|rm> ..."
	MetaGet      = "meta get <pane> [key]"
	MetaRm       = "meta rm <pane> key [key...]"
	MetaSet      = "meta set <pane> key=value [key=value...]"
	Rename       = "rename <pane> <new-name>"
	RenameWindow = "rename-window <name>"
	Reset        = "reset <pane>"
	ResizePane   = "resize-pane <pane> <direction> [delta]"
	ResizeWindow = "resize-window <cols> <rows>"
	SelectWindow = "select-window <index|name>"
	SendKeys     = "send-keys (<pane>|--window <index|name>) [--via pty|client] [--client <id>] [--wait ready|ui=input-idle] [--timeout <duration>] [--delay-final <duration>] [--submit] [--hex] <keys>..."
	Wait         = "wait <idle|busy|exited|ready|content|layout|clipboard|checkpoint|ui> ..."
)
