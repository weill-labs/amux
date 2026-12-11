package cli

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestWaitReloadStartGate(t *testing.T) {
	// Not parallel: the subtests set the gate env var with t.Setenv.
	t.Run("unset returns at once", func(t *testing.T) {
		t.Setenv(reloadStartGateEnv, "")
		waitReloadStartGate()
	})

	t.Run("missing gate returns at once", func(t *testing.T) {
		t.Setenv(reloadStartGateEnv, filepath.Join(t.TempDir(), "absent"))
		waitReloadStartGate()
		if _, ok := os.LookupEnv(reloadStartGateEnv); ok {
			t.Fatalf("%s still set after the gate", reloadStartGateEnv)
		}
	})

	t.Run("holds until the writer closes", func(t *testing.T) {
		gate := filepath.Join(t.TempDir(), "gate")
		if err := syscall.Mkfifo(gate, 0o600); err != nil {
			t.Fatalf("Mkfifo: %v", err)
		}
		t.Setenv(reloadStartGateEnv, gate)

		done := make(chan struct{})
		go func() {
			waitReloadStartGate()
			close(done)
		}()

		w, err := os.OpenFile(gate, os.O_WRONLY, 0)
		if err != nil {
			t.Fatalf("opening gate for writing: %v", err)
		}
		select {
		case <-done:
			t.Fatal("gate opened before the writer closed")
		default:
		}
		w.Close()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("gate still held after the writer closed")
		}
	})
}
