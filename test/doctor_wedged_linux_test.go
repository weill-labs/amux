//go:build linux

// A blocked connect on a full accept queue is Linux behavior. On macOS a full
// Unix-socket queue makes connect fail at once with ECONNREFUSED (and a
// backlog of 0 still queues kern.ipc.somaxconn connections), so no dial ever
// times out and the wedged-socket fixture cannot be built there.

package test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/server"
	"github.com/weill-labs/amux/internal/testutil"
)

func TestDoctorFailsWhenServerSocketIsWedged(t *testing.T) {
	t.Parallel()

	session := fmt.Sprintf("doctor-wedged-%d", time.Now().UnixNano())
	sockPath := server.SocketPath(session)
	wedgedUnixSocket(t, sockPath)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := newHermeticAmuxCommandContext(t, ctx, "-s", session, "doctor")
	cmd.Env = applyTestSocketDirEnv(cmd.Env)
	cmd.Env = append(cmd.Env, "AMUX_DIAL_TIMEOUT=20ms")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("doctor against wedged socket exited 0, want failure\n%s", out)
	}
	exitErr := mustExitError(t, err, out)
	if exitErr.ExitCode() != 2 {
		t.Fatalf("exit code = %d, want 2\n%s", exitErr.ExitCode(), out)
	}

	output := string(out)
	for _, want := range []string{
		"overall: fail",
		"[fail] server-reachable",
		"Server unresponsive",
	} {
		if !strings.Contains(output, want) {
			t.Fatalf("doctor output missing %q:\n%s", want, output)
		}
	}
}

func wedgedUnixSocket(t *testing.T, sockPath string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(sockPath), 0o700); err != nil {
		t.Fatalf("MkdirAll(%q): %v", filepath.Dir(sockPath), err)
	}
	_ = os.Remove(sockPath)

	fd, err := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatalf("Socket(AF_UNIX): %v", err)
	}
	t.Cleanup(func() {
		_ = syscall.Close(fd)
		_ = os.Remove(sockPath)
	})

	if err := syscall.Bind(fd, &syscall.SockaddrUnix{Name: sockPath}); err != nil {
		t.Fatalf("Bind(%q): %v", sockPath, err)
	}
	if err := syscall.Listen(fd, 0); err != nil {
		t.Fatalf("Listen(%q): %v", sockPath, err)
	}

	var fillConns []net.Conn
	t.Cleanup(func() {
		for _, conn := range fillConns {
			_ = conn.Close()
		}
	})
	for attempts := 0; attempts < 64; attempts++ {
		conn, err := net.DialTimeout("unix", sockPath, 5*time.Millisecond)
		if err != nil {
			if !testutil.IsTimeoutNetError(err) && !errors.Is(err, syscall.EAGAIN) {
				t.Fatalf("filling wedged socket queue: %v", err)
			}
			return
		}
		fillConns = append(fillConns, conn)
	}
	t.Fatal("wedged socket accept queue did not fill")
}
