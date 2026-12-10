package cli

import (
	"fmt"

	"github.com/weill-labs/amux/internal/server"
)

// argForwarding says which CLI arguments a pass-through command sends to the
// server.
type argForwarding int

const (
	forwardAllArgs argForwarding = iota
	forwardNoArgs
	forwardFirstArg
)

// sessionCommandSpec describes a CLI command that only checks its argument
// count before sending a server command of the same name.
type sessionCommandSpec struct {
	// usage is printed for --help, and to stderr with exit 1 when the command
	// gets fewer than minArgs arguments.
	usage   string
	minArgs int
	forward argForwarding
}

func sessionCommandSpecs() map[string]sessionCommandSpec {
	return map[string]sessionCommandSpec{
		"list":          {usage: listUsage},
		"status":        {usage: statusUsage, forward: forwardNoArgs},
		"list-clients":  {usage: listClientsUsage, forward: forwardNoArgs},
		"copy-mode":     {usage: copyModeUsage},
		"cursor":        {usage: cursorUsage, minArgs: 1},
		"zoom":          {usage: zoomUsage},
		"undo":          {usage: undoUsage, forward: forwardNoArgs},
		"rotate":        {usage: rotateUsage},
		"resize-pane":   {usage: resizePaneUsage, minArgs: 2},
		"reset":         {usage: resetUsage, minArgs: 1, forward: forwardFirstArg},
		"respawn":       {usage: respawnUsage, minArgs: 1, forward: forwardFirstArg},
		"focus":         {usage: focusUsage, minArgs: 1, forward: forwardFirstArg},
		"rename":        {usage: renameUsage, minArgs: 2},
		"broadcast":     {usage: broadcastUsage, minArgs: 1},
		"wait":          {usage: waitUsage, minArgs: 1},
		"new-window":    {usage: newWindowUsage},
		"close-window":  {usage: closeWindowUsage, forward: forwardNoArgs},
		"list-windows":  {usage: listWindowsUsage, forward: forwardNoArgs},
		"select-window": {usage: selectWindowUsage, minArgs: 1, forward: forwardFirstArg},
		"next-window":   {usage: nextWindowUsage, forward: forwardNoArgs},
		"prev-window":   {usage: prevWindowUsage, forward: forwardNoArgs},
		"last-window":   {usage: lastWindowUsage, forward: forwardNoArgs},
		"rename-window": {usage: renameWindowUsage, minArgs: 1, forward: forwardFirstArg},
		"resize-window": {usage: resizeWindowUsage, minArgs: 2},
	}
}

func (spec sessionCommandSpec) handler(name string) commandHandler {
	return func(inv invocation, args []string) int {
		if len(args) < spec.minArgs {
			fmt.Fprintln(inv.runtime.Stderr, spec.usage)
			return 1
		}
		return inv.runSessionCommand(name, spec.forwardedArgs(args))
	}
}

func (spec sessionCommandSpec) forwardedArgs(args []string) []string {
	switch spec.forward {
	case forwardNoArgs:
		return nil
	case forwardFirstArg:
		return []string{args[0]}
	default:
		return args
	}
}

func specCLICommands() map[string]commandHandler {
	specs := sessionCommandSpecs()
	commands := make(map[string]commandHandler, len(specs))
	for name, spec := range specs {
		commands[name] = spec.handler(name)
	}
	return commands
}

// parsedCLICommands are the commands that rewrite or validate their arguments
// before sending a server command.
func parsedCLICommands() map[string]commandHandler {
	return map[string]commandHandler{
		"log": func(inv invocation, args []string) int {
			cmdName, cmdArgs, err := ParseLogArgs(args)
			if err != nil {
				fmt.Fprintln(inv.runtime.Stderr, logUsage)
				return 1
			}
			return inv.runSessionCommand(cmdName, cmdArgs)
		},
		"capture": func(inv invocation, args []string) int {
			if hasHelpFlag(args) {
				fmt.Fprintln(inv.runtime.Stdout, captureUsage)
				return 0
			}
			return inv.runSessionCommand("capture", args)
		},
		"swap": func(inv invocation, args []string) int {
			cmdName, cmdArgs, err := ParseSwapArgs(args)
			if err != nil {
				fmt.Fprintln(inv.runtime.Stderr, swapUsage)
				return 1
			}
			return inv.runSessionCommand(cmdName, cmdArgs)
		},
		"move": func(inv invocation, args []string) int {
			cmdName, cmdArgs, err := ParseMoveArgs(args)
			if err != nil {
				fmt.Fprintln(inv.runtime.Stderr, moveUsage)
				return 1
			}
			return inv.runSessionCommand(cmdName, cmdArgs)
		},
		"equalize": func(inv invocation, args []string) int {
			equalizeArgs, err := ParseEqualizeArgs(args)
			if err != nil {
				fmt.Fprintf(inv.runtime.Stderr, "amux equalize: %v\n", err)
				fmt.Fprintln(inv.runtime.Stderr, equalizeUsage)
				return 1
			}
			return inv.runSessionCommand("equalize", equalizeArgs)
		},
		"kill": func(inv invocation, args []string) int {
			if err := server.ValidateKillCommandArgs(args); err != nil {
				fmt.Fprintln(inv.runtime.Stderr, server.FormatKillCommandError(err, "amux"))
				return 1
			}
			return inv.runSessionCommand("kill", args)
		},
		"send-keys": func(inv invocation, args []string) int {
			if handled, exitCode := MaybePrintSendKeysUsage(inv.runtime.Stdout, inv.runtime.Stderr, args); handled {
				return exitCode
			}
			return inv.runSessionCommand("send-keys", args)
		},
		"spawn": func(inv invocation, args []string) int {
			cmdName, cmdArgs, err := ParseSpawnCommandArgs(args)
			if err != nil {
				fmt.Fprintln(inv.runtime.Stderr, spawnUsage)
				return 1
			}
			return inv.runSessionCommand(cmdName, cmdArgs)
		},
		"lead": func(inv invocation, args []string) int {
			cmdName, cmdArgs, err := ParseLeadArgs(args)
			if err != nil {
				fmt.Fprintln(inv.runtime.Stderr, leadUsage)
				return 1
			}
			return inv.runSessionCommand(cmdName, cmdArgs)
		},
		"meta": func(inv invocation, args []string) int {
			if err := ValidateMetaArgs(args); err != nil {
				fmt.Fprintln(inv.runtime.Stderr, err)
				return 1
			}
			return inv.runSessionCommand("meta", args)
		},
	}
}
