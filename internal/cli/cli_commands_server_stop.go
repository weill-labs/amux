package cli

import (
	"fmt"
	"time"

	"github.com/weill-labs/amux/internal/server"
)

const stopServerUsage = "usage: amux [-s session] kill-server [--force]"

// runStopServer handles `amux kill-server [--force]`: it fails loudly when
// no server runs for the session, asks the server to stop (the server
// refuses while clients are attached unless --force), and returns once the
// server has fully stopped.
func (inv invocation) runStopServer(args []string) int {
	if hasHelpFlag(args) {
		fmt.Fprintln(inv.runtime.Stdout, stopServerUsage)
		return 0
	}
	for _, arg := range args {
		if arg != server.StopServerForceFlag {
			fmt.Fprintln(inv.runtime.Stderr, stopServerUsage)
			return 1
		}
	}
	if !inv.runtime.ServerRunning(inv.sessionName) {
		fmt.Fprintf(inv.runtime.Stderr, "amux kill-server: no server running for session %q\n", inv.sessionName)
		return 1
	}
	inv.runtime.RunServerCommand(inv.sessionName, "kill-server", args)
	if err := inv.runtime.WaitServerStopped(inv.sessionName); err != nil {
		fmt.Fprintf(inv.runtime.Stderr, "amux kill-server: %v\n", err)
		return 1
	}
	return 0
}

// stopServerTimeout bounds how long the stop command waits for the
// server to finish shutting down; shutdown itself bounds its pane closes
// and final steps well within it.
const stopServerTimeout = 30 * time.Second
