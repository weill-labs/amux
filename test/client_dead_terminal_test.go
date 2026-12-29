package test

import (
	"runtime"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// When a terminal app closes a window, the client can be blocked writing to a
// tty that nothing reads any more. The hangup must still end it: a client that
// lingers stays attached, and on macOS one that exits with output still queued
// hangs in the kernel, which in turn blocks the server's own hot reload.
func TestClientExitsWhenTerminalStopsReading(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		sig  syscall.Signal
	}{
		{name: "hangup", sig: syscall.SIGHUP},
		{name: "terminate", sig: syscall.SIGTERM},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			server := newServerHarnessPersistent(t)
			client := newPTYClientHarness(t, server)

			close(client.stopRead)
			server.sendKeys("pane-1", "while :; do echo $RANDOM $RANDOM $RANDOM; done", "Enter")
			<-client.readDone
			waitTerminalBacklogged(t, client)

			if err := client.cmd.Process.Signal(tt.sig); err != nil {
				t.Fatalf("signal client: %v", err)
			}
			if !client.waitExited(10 * time.Second) {
				// Closing the terminal lets a client stuck in exit finish.
				_ = client.ptmx.Close()
				t.Fatalf("client did not exit after %v with its terminal not reading", tt.sig)
			}
			want := 128 + int(tt.sig)
			if got := client.cmd.ProcessState.ExitCode(); got != want {
				t.Fatalf("exit code = %d, want %d", got, want)
			}
		})
	}
}

// waitTerminalBacklogged waits until the client's unread output stops growing:
// the tty queue is full and the client is blocked writing to it.
func waitTerminalBacklogged(t *testing.T, client *ptyClientHarness) {
	t.Helper()

	// Asked of the PTY's controlling side, macOS reports what the client wrote
	// as the tty's output queue; Linux reports it as input to read.
	unread := uint(unix.TIOCOUTQ)
	if runtime.GOOS == "linux" {
		unread = 0x541b // TIOCINQ, which x/sys/unix defines only on Linux
	}
	const settled = 10
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	timeout := time.After(10 * time.Second)
	last, same := 0, 0
	for same < settled {
		select {
		case <-ticker.C:
		case <-timeout:
			t.Fatalf("client output never backed up; %d bytes unread", last)
		}
		n, err := unix.IoctlGetInt(int(client.ptmx.Fd()), unread)
		if err != nil {
			t.Fatalf("reading PTY backlog: %v", err)
		}
		if n > 0 && n == last {
			same++
		} else {
			same = 0
		}
		last = n
	}
}
