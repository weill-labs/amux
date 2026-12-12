package test

import (
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/server"
)

// A SIGTERM that reaches the exec'd server before it has restored its
// checkpoint must still stop it cleanly. Before the server caught signals
// first thing, such a signal killed it outright and left behind the socket
// it inherited from the old process.
func TestServerReloadStopsCleanlyOnSignalBeforeRestore(t *testing.T) {
	t.Parallel()

	gate := newReloadGate(t)
	h := newServerHarnessWithServerOptions(t, harnessServerOptions{reloadGate: gate.Addr().String()})

	go func() { _, _ = h.runCmdWithTimeout(10*time.Second, false, "reload-server") }()

	// Once the gate accepts, the exec'd server is held before its restore.
	gateConn := awaitReloadGate(t, gate)

	cmd := h.cmd // waitForSignaledServerExit clears h.cmd once the server is reaped
	if err := h.signalServer(syscall.SIGTERM); err != nil {
		t.Fatalf("SIGTERM server: %v", err)
	}
	gateConn.Close()

	if !h.waitForSignaledServerExit(10 * time.Second) {
		t.Fatal("server did not exit after SIGTERM during reload restore")
	}
	if state := cmd.ProcessState; state == nil || !state.Exited() {
		t.Errorf("server process state = %v, want a clean exit, not death by signal", state)
	}
	if _, err := os.Stat(server.SocketPath(h.session)); !os.IsNotExist(err) {
		t.Errorf("socket %s still present after server stopped (stat err %v)", server.SocketPath(h.session), err)
	}
}
