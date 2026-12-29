package cli

import (
	"fmt"
	"io"
	"os"

	"github.com/weill-labs/amux/internal/reload"
)

type Runtime struct {
	Stdout             io.Writer
	Stderr             io.Writer
	Stdin              io.Reader
	AttachSession      func(string) error
	WriteVersionOutput func(io.Writer, []string) error
	InstallTerminfo    func() error
	RunDebugCommand    func(string, []string)
	RunServer          func(string, ServerOptions)
	RunServerCommand   func(string, string, []string)
	// ServerRunning reports whether a server answers for the session.
	ServerRunning func(string) bool
	// WaitServerStopped returns once the session's server has fully stopped.
	WaitServerStopped func(string) error
	RunEventsCommand  func(string, []string)
	CheckNesting      func(string)
	PrintUsage        func()
}

type invocation struct {
	runtime     Runtime
	sessionName string
}

type commandHandler func(invocation, []string) int

var commands = buildCLICommands()

func RunWithRuntime(args []string, runtime Runtime) int {
	return runCLI(runtime, args)
}

func buildCLICommands() map[string]commandHandler {
	commands := make(map[string]commandHandler)
	addCLICommands(commands, sessionCLICommands())
	addCLICommands(commands, specCLICommands())
	addCLICommands(commands, parsedCLICommands())
	addCLICommands(commands, doctorCLICommands())
	commands["reload-server"] = func(inv invocation, args []string) int {
		return inv.runSessionCommand("reload-server", PrependReloadExecPathArg(reload.ResolveExecutable, args))
	}
	commands["kill-server"] = func(inv invocation, args []string) int {
		return inv.runStopServer(args)
	}
	commands["_layout-json"] = func(inv invocation, args []string) int {
		return inv.runSessionCommand("_layout-json", nil)
	}
	return commands
}

func addCLICommands(dst, src map[string]commandHandler) {
	for name, handler := range src {
		if _, exists := dst[name]; exists {
			panic("duplicate CLI command: " + name)
		}
		dst[name] = handler
	}
}

func runCLI(runtime Runtime, rawArgs []string) int {
	sessionName, args := ResolveInvocationSession(rawArgs)
	if err := ValidateSessionName(sessionName); err != nil {
		fmt.Fprintf(runtime.Stderr, "amux: %v\n", err)
		return 1
	}
	invocation := invocation{runtime: runtime, sessionName: sessionName}

	// A server exec'd by a hot reload or watchdog recovery has AMUX_CHECKPOINT
	// set. Its argv is normally "_server <name>", which must dispatch below
	// so the server runs as <name>: RunServer takes its log file from that
	// name, and this shortcut would hand it the default session instead.
	if os.Getenv("AMUX_CHECKPOINT") != "" && (len(args) == 0 || args[0] != "_server") {
		runtime.RunServer(sessionName, ServerOptions{})
		return 0
	}
	if len(args) == 0 {
		return invocation.runDefaultSession()
	}
	if MaybePrintCommandHelp(runtime.Stdout, args) {
		return 0
	}
	if isVersionFlag(args[0]) {
		return commands["version"](invocation, nil)
	}
	if args[0] == "help" || isHelpFlag(args[0]) {
		runtime.PrintUsage()
		return 0
	}

	handler, ok := commands[args[0]]
	if !ok {
		fmt.Fprintf(runtime.Stderr, "amux: unknown command %q\n", args[0])
		if hint, ok := tmuxCompatCommandHint(args[0]); ok {
			fmt.Fprintf(runtime.Stderr, "did you mean `%s`?\n", hint)
		}
		runtime.PrintUsage()
		return 1
	}
	return invocation.runHandler(handler, args)
}

// runHandler runs the handler of args[0], a registered command. A help
// request only gets here when the command has no usage text (see
// commandUsage); it fails, because asking for help must never run a command.
func (inv invocation) runHandler(handler commandHandler, args []string) int {
	if commandHelpRequested(args) {
		fmt.Fprintf(inv.runtime.Stderr, "amux %s: no help available\n", args[0])
		return 1
	}
	return handler(inv, args[1:])
}

func isVersionFlag(arg string) bool {
	return arg == "--version" || arg == "-V"
}

func tmuxCompatCommandHint(command string) (string, bool) {
	switch command {
	case "capture-pane", "pipe-pane", "pane":
		return "amux capture", true
	default:
		return "", false
	}
}

func (inv invocation) runDefaultSession() int {
	inv.runtime.CheckNesting(inv.sessionName)
	if err := inv.runtime.AttachSession(inv.sessionName); err != nil {
		fmt.Fprintf(inv.runtime.Stderr, "amux: %v\n", err)
		return 1
	}
	return 0
}

func (inv invocation) runSessionCommand(cmdName string, args []string) int {
	inv.runtime.RunServerCommand(inv.sessionName, cmdName, args)
	return 0
}
