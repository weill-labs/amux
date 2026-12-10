package test

import (
	"crypto/rand"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/testutil"
)

func mustRandRead(tb testing.TB, data []byte) {
	tb.Helper()
	if _, err := rand.Read(data); err != nil {
		tb.Fatalf("rand.Read() error = %v", err)
	}
}

func mustRun(tb testing.TB, cmd *exec.Cmd) {
	tb.Helper()
	if err := cmd.Run(); err != nil {
		tb.Fatalf("Run() error = %v", err)
	}
}

func mustMkdirAll(tb testing.TB, path string, perm os.FileMode) {
	tb.Helper()
	if err := os.MkdirAll(path, perm); err != nil {
		tb.Fatalf("MkdirAll(%q) error = %v", path, err)
	}
}

func mustWrite(tb testing.TB, writer interface{ Write([]byte) (int, error) }, data []byte) {
	tb.Helper()
	if _, err := writer.Write(data); err != nil {
		tb.Fatalf("Write() error = %v", err)
	}
}

func ignoreProcessKill(proc *os.Process) {
	if proc == nil {
		return
	}
	err := proc.Kill()
	if err != nil && !errors.Is(err, os.ErrProcessDone) {
		_ = err //nolint:errcheck // teardown races are acceptable when the process is already gone
	}
}

func mustExitError(tb testing.TB, err error, out []byte) *exec.ExitError {
	tb.Helper()

	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		tb.Fatalf("expected *exec.ExitError, got %v\n%s", err, out)
	}
	return exitErr
}

func exitErrorCode(err error) (int, bool) {
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		return 0, false
	}
	return exitErr.ExitCode(), true
}

// mustSetReadDeadline stays as a name because server_harness_test.go calls it.
func mustSetReadDeadline(tb testing.TB, conn interface{ SetReadDeadline(time.Time) error }, deadline time.Time) {
	tb.Helper()
	testutil.MustSetReadDeadline(tb, conn, deadline)
}
