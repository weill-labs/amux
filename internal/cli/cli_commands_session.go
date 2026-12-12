package cli

import "fmt"

func sessionCLICommands() map[string]commandHandler {
	return map[string]commandHandler{
		"version": func(inv invocation, args []string) int {
			if err := inv.runtime.WriteVersionOutput(inv.runtime.Stdout, args); err != nil {
				fmt.Fprintln(inv.runtime.Stderr, err)
				return 1
			}
			return 0
		},
		"install-terminfo": func(inv invocation, args []string) int {
			if err := inv.runtime.InstallTerminfo(); err != nil {
				fmt.Fprintf(inv.runtime.Stderr, "amux install-terminfo: %v\n", err)
				return 1
			}
			return 0
		},
		"debug": func(inv invocation, args []string) int {
			inv.runtime.RunDebugCommand(inv.sessionName, args)
			return 0
		},
		"_server": func(inv invocation, args []string) int {
			name, opts, err := parseServerArgs(inv.sessionName, args)
			if err != nil {
				fmt.Fprintf(inv.runtime.Stderr, "amux _server: %v\n", err)
				return 1
			}
			if err := ValidateSessionName(name); err != nil {
				fmt.Fprintf(inv.runtime.Stderr, "amux: %v\n", err)
				return 1
			}
			inv.runtime.RunServer(name, opts)
			return 0
		},
		"new": func(inv invocation, args []string) int {
			name, ok := inv.sessionNameArg(args)
			if !ok {
				return 1
			}
			inv.runtime.CheckNesting(name)
			if err := inv.runtime.AttachSession(name); err != nil {
				fmt.Fprintf(inv.runtime.Stderr, "amux: %v\n", err)
				return 1
			}
			return 0
		},
		"events": func(inv invocation, args []string) int {
			inv.runtime.RunEventsCommand(inv.sessionName, args)
			return 0
		},
	}
}

// sessionNameArg returns the optional positional session name, falling back to
// the invocation's session. It reports false after printing an error when the
// positional name is invalid.
func (inv invocation) sessionNameArg(args []string) (string, bool) {
	if len(args) == 0 {
		return inv.sessionName, true
	}
	if err := ValidateSessionName(args[0]); err != nil {
		fmt.Fprintf(inv.runtime.Stderr, "amux: %v\n", err)
		return "", false
	}
	return args[0], true
}
