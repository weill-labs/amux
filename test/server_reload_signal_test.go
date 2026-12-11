package test

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/server"
	"github.com/weill-labs/amux/internal/testenv"
)

// A SIGTERM that reaches the exec'd server before it has restored its
// checkpoint must still stop it cleanly. Before the server caught signals
// first thing, such a signal killed it outright and left behind the socket
// it inherited from the old process.
func TestServerReloadStopsCleanlyOnSignalBeforeRestore(t *testing.T) {
	t.Parallel()

	gate := filepath.Join(testenv.ShortTempDir(t), "gate")
	if err := syscall.Mkfifo(gate, 0o600); err != nil {
		t.Fatalf("Mkfifo(%s): %v", gate, err)
	}
	h := newServerHarnessWithOptions(t, 80, 24, "", false, false, "AMUX_TEST_RELOAD_GATE="+gate)

	go func() { _, _ = h.runCmdWithTimeout(10*time.Second, false, "reload-server") }()

	// Opening the FIFO for writing blocks until the exec'd server opens it
	// to read, so once it returns the server is held before its restore.
	opened := make(chan *os.File, 1)
	go func() {
		f, err := os.OpenFile(gate, os.O_WRONLY, 0)
		if err != nil {
			t.Errorf("opening reload gate: %v", err)
			opened <- nil
			return
		}
		opened <- f
	}()
	var gateWriter *os.File
	select {
	case gateWriter = <-opened:
	case <-time.After(10 * time.Second):
		t.Fatal("exec'd server never reached the reload gate")
	}
	if gateWriter == nil {
		t.FailNow()
	}

	cmd := h.cmd // waitForSignaledServerExit clears h.cmd once the server is reaped
	if err := h.signalServer(syscall.SIGTERM); err != nil {
		t.Fatalf("SIGTERM server: %v", err)
	}
	gateWriter.Close()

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
