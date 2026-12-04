package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode"

	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/server"
)

const DefaultSessionName = server.DefaultSessionName

const reconnectEventType = "reconnect"

type sessionCommandArgMode int

const (
	sessionCommandForwardArgs sessionCommandArgMode = iota
	sessionCommandNoArgs
	sessionCommandFirstArg
)

type sessionCommandSpec struct {
	connectName string
	minArgs     int
	usage       string
	argMode     sessionCommandArgMode
}

var canonicalSessionCommands = map[string]sessionCommandSpec{
	"_layout-json":  {connectName: "_layout-json", argMode: sessionCommandNoArgs},
	"capture":       {connectName: "capture", usage: captureUsage, argMode: sessionCommandForwardArgs},
	"reload-server": {connectName: "reload-server", usage: "usage: amux reload-server", argMode: sessionCommandForwardArgs},
	"copy-mode":     {connectName: "copy-mode", argMode: sessionCommandForwardArgs},
	"cursor":        {connectName: "cursor", minArgs: 1, usage: cursorUsage, argMode: sessionCommandForwardArgs},
	"focus":         {connectName: "focus", minArgs: 1, usage: focusUsage, argMode: sessionCommandFirstArg},
	"list":          {connectName: "list", usage: listUsage, argMode: sessionCommandForwardArgs},
	"list-clients":  {connectName: "list-clients", usage: listClientsUsage, argMode: sessionCommandNoArgs},
	"list-windows":  {connectName: "list-windows", usage: listWindowsUsage, argMode: sessionCommandNoArgs},
	"new-window":    {connectName: "new-window", usage: newWindowUsage, argMode: sessionCommandForwardArgs},
	"close-window":  {connectName: "close-window", usage: closeWindowUsage, argMode: sessionCommandNoArgs},
	"next-window":   {connectName: "next-window", usage: nextWindowUsage, argMode: sessionCommandNoArgs},
	"prev-window":   {connectName: "prev-window", usage: prevWindowUsage, argMode: sessionCommandNoArgs},
	"last-window":   {connectName: "last-window", usage: lastWindowUsage, argMode: sessionCommandNoArgs},
	"rename":        {connectName: "rename", minArgs: 2, usage: renameUsage, argMode: sessionCommandForwardArgs},
	"rename-window": {connectName: "rename-window", minArgs: 1, usage: renameWindowUsage, argMode: sessionCommandFirstArg},
	"reset":         {connectName: "reset", minArgs: 1, usage: resetUsage, argMode: sessionCommandFirstArg},
	"respawn":       {connectName: "respawn", minArgs: 1, usage: respawnUsage, argMode: sessionCommandFirstArg},
	"resize-window": {connectName: "resize-window", minArgs: 2, usage: resizeWindowUsage, argMode: sessionCommandForwardArgs},
	"rotate":        {connectName: "rotate", usage: rotateUsage, argMode: sessionCommandForwardArgs},
	"select-window": {connectName: "select-window", minArgs: 1, usage: selectWindowUsage, argMode: sessionCommandFirstArg},
	"status":        {connectName: "status", usage: statusUsage, argMode: sessionCommandNoArgs},
	"undo":          {connectName: "undo", usage: undoUsage, argMode: sessionCommandNoArgs},
	"wait":          {connectName: "wait", minArgs: 1, usage: waitUsage, argMode: sessionCommandForwardArgs},
	"zoom":          {connectName: "zoom", usage: zoomUsage, argMode: sessionCommandForwardArgs},
}

func ResolveSessionName(explicit string, explicitSet bool) string {
	if explicitSet {
		return explicit
	}
	if envSession := os.Getenv("AMUX_SESSION"); envSession != "" {
		return envSession
	}
	return DefaultSessionName
}

// ValidateSessionName rejects names that would escape the per-user socket
// directory or be mistaken for a flag. The session name is joined into the
// socket, lock, and log paths, and the server removes the socket path on
// startup, so it must stay a single plain path component.
func ValidateSessionName(name string) error {
	switch {
	case name == "":
		return errors.New("invalid session name: must not be empty")
	case strings.HasPrefix(name, "."), strings.HasPrefix(name, "-"):
		return fmt.Errorf("invalid session name %q: must not start with %q", name, name[:1])
	case strings.Contains(name, ".."):
		return fmt.Errorf("invalid session name %q: must not contain %q", name, "..")
	}
	for _, r := range name {
		if r == '/' || r == '\\' || unicode.IsControl(r) {
			return fmt.Errorf("invalid session name %q: must not contain path separators or control characters", name)
		}
	}
	return nil
}

// isKeyPayloadCommand reports whether a subcommand takes free-form key tokens
// as trailing arguments. Global flags must not be recognized after such a
// subcommand: a literal `-s` or `-h` there is payload destined for a pane.
func isKeyPayloadCommand(name string) bool {
	return name == "send-keys" || name == "broadcast"
}

// ResolveInvocationSession extracts the global `-s <session>` flag. The flag
// is accepted before the subcommand and, for commands with structured
// arguments, anywhere after it (`amux list -s other`). It is never taken from
// the arguments of a key-payload command.
func ResolveInvocationSession(args []string) (string, []string) {
	if len(args) > 0 && isKeyPayloadCommand(args[0]) {
		return ResolveSessionName("", false), args
	}
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "-s" {
			rest := make([]string, 0, len(args)-2)
			rest = append(rest, args[:i]...)
			rest = append(rest, args[i+2:]...)
			return ResolveSessionName(args[i+1], true), rest
		}
	}
	return ResolveSessionName("", false), args
}

func ResolveCanonicalSessionCommand(args []string) (cmdName string, cmdArgs []string, handled bool, err error) {
	if len(args) == 0 {
		return "", nil, false, nil
	}

	spec, ok := canonicalSessionCommands[args[0]]
	if !ok {
		return "", nil, false, nil
	}
	if len(args)-1 < spec.minArgs {
		return "", nil, true, errors.New(spec.usage)
	}

	switch spec.argMode {
	case sessionCommandNoArgs:
		return spec.connectName, nil, true, nil
	case sessionCommandFirstArg:
		return spec.connectName, []string{args[1]}, true, nil
	default:
		return spec.connectName, args[1:], true, nil
	}
}

func ParseLogArgs(args []string) (string, []string, error) {
	if len(args) != 1 {
		return "", nil, errors.New(logUsage)
	}
	switch args[0] {
	case "clients":
		return "connection-log", nil, nil
	case "panes":
		return "pane-log", nil, nil
	default:
		return "", nil, errors.New(logUsage)
	}
}

func ParseLeadArgs(args []string) (string, []string, error) {
	switch {
	case len(args) == 0:
		return "set-lead", nil, nil
	case len(args) == 1 && args[0] == "--clear":
		return "unset-lead", nil, nil
	case len(args) == 1 && !strings.HasPrefix(args[0], "-"):
		return "set-lead", []string{args[0]}, nil
	default:
		return "", nil, errors.New(leadUsage)
	}
}

func ValidateMetaArgs(args []string) error {
	if len(args) == 0 {
		return errors.New(metaUsage)
	}
	switch args[0] {
	case "set":
		if len(args) < 3 {
			return fmt.Errorf("usage: amux meta set <pane> key=value [key=value...]")
		}
	case "get":
		if len(args) < 2 || len(args) > 3 {
			return fmt.Errorf("usage: amux meta get <pane> [key]")
		}
	case "rm":
		if len(args) < 3 {
			return fmt.Errorf("usage: amux meta rm <pane> key [key...]")
		}
	default:
		return errors.New(metaUsage)
	}
	return nil
}

func ParseSwapArgs(args []string) (string, []string, error) {
	if len(args) == 0 {
		return "", nil, errors.New(swapUsage)
	}
	filtered := make([]string, 0, len(args))
	tree := false
	for _, arg := range args {
		if arg == "--tree" {
			if tree {
				return "", nil, errors.New(swapUsage)
			}
			tree = true
			continue
		}
		filtered = append(filtered, arg)
	}
	if tree {
		if len(filtered) != 2 {
			return "", nil, errors.New(swapUsage)
		}
		return "swap-tree", filtered, nil
	}
	if len(filtered) == 1 && (filtered[0] == "forward" || filtered[0] == "backward") {
		return "swap", filtered, nil
	}
	if len(filtered) == 2 {
		return "swap", filtered, nil
	}
	return "", nil, errors.New(swapUsage)
}

func ParseMoveArgs(args []string) (string, []string, error) {
	if len(args) < 2 {
		return "", nil, errors.New(moveUsage)
	}
	paneRef := args[0]
	switch {
	case len(args) == 2 && args[1] == "up":
		return "move-up", []string{paneRef}, nil
	case len(args) == 2 && args[1] == "down":
		return "move-down", []string{paneRef}, nil
	case len(args) == 3 && (args[1] == "--before" || args[1] == "--after"):
		return "move", []string{paneRef, args[1], args[2]}, nil
	case len(args) == 3 && args[1] == "--to-column":
		return "move-to", []string{paneRef, args[2]}, nil
	default:
		return "", nil, errors.New(moveUsage)
	}
}

type spawnCLIOptions struct {
	at             string
	window         string
	dir            mux.SplitDir
	hasExplicitDir bool
	auto           bool
	root           bool
	focus          bool
	name           string
	task           string
	color          string
	attach         string
	attachSet      bool
}

func ParseSpawnCommandArgs(args []string) (string, []string, error) {
	opts := spawnCLIOptions{dir: mux.SplitHorizontal}

	setDir := func(next mux.SplitDir) error {
		if opts.hasExplicitDir && opts.dir != next {
			return errors.New(spawnUsage)
		}
		opts.dir = next
		opts.hasExplicitDir = true
		return nil
	}

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--at":
			if i+1 >= len(args) {
				return "", nil, errors.New(spawnUsage)
			}
			opts.at = args[i+1]
			i++
		case "--window":
			if i+1 >= len(args) {
				return "", nil, errors.New(spawnUsage)
			}
			opts.window = args[i+1]
			i++
		case "--vertical":
			if err := setDir(mux.SplitVertical); err != nil {
				return "", nil, err
			}
		case "--horizontal":
			if err := setDir(mux.SplitHorizontal); err != nil {
				return "", nil, err
			}
		case "--auto":
			opts.auto = true
		case "--root":
			opts.root = true
		case "--focus":
			opts.focus = true
		case "--attach":
			if i+1 >= len(args) {
				return "", nil, errors.New(spawnUsage)
			}
			opts.attach = args[i+1]
			opts.attachSet = true
			i++
		case "--name":
			if i+1 >= len(args) {
				return "", nil, errors.New(spawnUsage)
			}
			opts.name = args[i+1]
			i++
		case "--task":
			if i+1 >= len(args) {
				return "", nil, errors.New(spawnUsage)
			}
			opts.task = args[i+1]
			i++
		case "--color":
			if i+1 >= len(args) {
				return "", nil, errors.New(spawnUsage)
			}
			opts.color = args[i+1]
			i++
		default:
			return "", nil, errors.New(spawnUsage)
		}
	}

	if opts.window != "" && opts.at != "" {
		return "", nil, errors.New(spawnUsage)
	}
	if opts.auto && (opts.root || opts.hasExplicitDir) {
		return "", nil, errors.New(spawnUsage)
	}

	cmdArgs := make([]string, 0, 10)
	if opts.auto {
		if opts.at != "" {
			cmdArgs = append(cmdArgs, "--at", opts.at)
		}
		if opts.window != "" {
			cmdArgs = append(cmdArgs, "--window", opts.window)
		}
		if opts.focus {
			cmdArgs = append(cmdArgs, "--focus")
		}
		if opts.attachSet {
			cmdArgs = append(cmdArgs, "--attach", opts.attach)
		}
		cmdArgs = append(cmdArgs, "--auto")
		if opts.name != "" {
			cmdArgs = append(cmdArgs, "--name", opts.name)
		}
		if opts.task != "" {
			cmdArgs = append(cmdArgs, "--task", opts.task)
		}
		if opts.color != "" {
			cmdArgs = append(cmdArgs, "--color", opts.color)
		}
		return "spawn", cmdArgs, nil
	}

	if opts.at != "" {
		cmdArgs = append(cmdArgs, "--at", opts.at)
	}
	if opts.window != "" {
		cmdArgs = append(cmdArgs, "--window", opts.window)
	}
	if opts.root {
		cmdArgs = append(cmdArgs, "--root")
	}
	if opts.hasExplicitDir {
		if opts.dir == mux.SplitVertical {
			cmdArgs = append(cmdArgs, "--vertical")
		} else {
			cmdArgs = append(cmdArgs, "--horizontal")
		}
	}

	if opts.focus {
		cmdArgs = append(cmdArgs, "--focus")
	}
	if opts.attachSet {
		cmdArgs = append(cmdArgs, "--attach", opts.attach)
	}
	if opts.name != "" {
		cmdArgs = append(cmdArgs, "--name", opts.name)
	}
	if opts.task != "" {
		cmdArgs = append(cmdArgs, "--task", opts.task)
	}
	if opts.color != "" {
		cmdArgs = append(cmdArgs, "--color", opts.color)
	}
	return "spawn", cmdArgs, nil
}

func ParseEqualizeArgs(args []string) ([]string, error) {
	mode := ""
	for _, arg := range args {
		switch arg {
		case "--vertical", "--all":
			if mode != "" && mode != arg {
				return nil, fmt.Errorf("conflicting equalize modes")
			}
			mode = arg
		default:
			return nil, fmt.Errorf("unknown equalize arg %q", arg)
		}
	}
	if mode == "" {
		return nil, nil
	}
	return []string{mode}, nil
}
