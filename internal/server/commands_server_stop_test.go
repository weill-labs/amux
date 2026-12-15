package server

import (
	"fmt"
	"net"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestParseStopServerArgs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		args      []string
		wantForce bool
		wantErr   string
	}{
		{name: "no args"},
		{name: "force", args: []string{"--force"}, wantForce: true},
		{name: "unknown", args: []string{"now"}, wantErr: `kill-server: unknown argument "now" (usage: kill-server [--force])`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			force, err := parseStopServerArgs(tt.args)
			gotErr := ""
			if err != nil {
				gotErr = err.Error()
			}
			if force != tt.wantForce || gotErr != tt.wantErr {
				t.Fatalf("parseStopServerArgs(%q) = %v, %q, want %v, %q", tt.args, force, gotErr, tt.wantForce, tt.wantErr)
			}
		})
	}
}

func TestStopServerSummary(t *testing.T) {
	t.Parallel()

	tests := []struct {
		panes, clients int
		want           string
	}{
		{panes: 1, want: `Stopped session "main": closed 1 pane` + "\n"},
		{panes: 3, want: `Stopped session "main": closed 3 panes` + "\n"},
		{panes: 2, clients: 1, want: `Stopped session "main": closed 2 panes, detached 1 client` + "\n"},
		{panes: 0, clients: 2, want: `Stopped session "main": closed 0 panes, detached 2 clients` + "\n"},
	}
	for _, tt := range tests {
		if got := stopServerSummary("main", tt.panes, tt.clients); got != tt.want {
			t.Errorf("stopServerSummary(%d, %d) = %q, want %q", tt.panes, tt.clients, got, tt.want)
		}
	}
}

func TestCmdStopServer(t *testing.T) {
	t.Parallel()

	t.Run("bad argument", func(t *testing.T) {
		t.Parallel()
		sess := newSession("test-stop-server-bad-arg")
		stopCrashCheckpointLoop(t, sess)
		defer stopSessionBackgroundLoops(t, sess)

		msg := runOneShotCommand(t, sess, []string{"now"}, cmdStopServer)
		if !strings.Contains(msg.CmdErr, `unknown argument "now"`) {
			t.Fatalf("CmdErr = %q, want unknown argument", msg.CmdErr)
		}
	})

	t.Run("refuses with a client attached", func(t *testing.T) {
		t.Parallel()
		sess := newSession("test-stop-server-attached")
		stopCrashCheckpointLoop(t, sess)
		defer stopSessionBackgroundLoops(t, sess)
		attachTestClient(t, sess)

		msg := runOneShotCommand(t, sess, nil, cmdStopServer)
		want := `1 client is attached to session "test-stop-server-attached"; detach it or use kill-server --force`
		if msg.CmdErr != want {
			t.Fatalf("CmdErr = %q, want %q", msg.CmdErr, want)
		}
	})

	t.Run("force stops with a client attached", func(t *testing.T) {
		t.Parallel()
		sess := newSession("test-stop-server-force")
		stopCrashCheckpointLoop(t, sess)
		defer stopSessionBackgroundLoops(t, sess)
		attachTestClient(t, sess)

		// With no *Server behind the command, Stop is a no-op.
		msg := runOneShotCommand(t, sess, []string{"--force"}, cmdStopServer)
		want := `Stopped session "test-stop-server-force": closed 0 panes, detached 1 client` + "\n"
		if msg.CmdErr != "" || msg.CmdOutput != want {
			t.Fatalf("reply = %q / %q, want %q", msg.CmdOutput, msg.CmdErr, want)
		}
	})
}

// attachTestClient registers a client on the session the way an attach
// does, for the session's queries to count.
func attachTestClient(t *testing.T, sess *Session) {
	t.Helper()
	serverConn, peerConn := net.Pipe()
	cc := newClientConn(serverConn)
	cc.ID = "client-1"
	t.Cleanup(func() {
		cc.Close()
		_ = peerConn.Close()
	})
	// Drain whatever the session sends the client (the exit notice).
	go func() {
		buf := make([]byte, 4096)
		for {
			if _, err := peerConn.Read(buf); err != nil {
				return
			}
		}
	}()
	if _, err := enqueueSessionQueryOnState(sess.context(), sess, func(sess *Session) (struct{}, error) {
		sess.ensureClientManager().setClientsForTest(cc)
		return struct{}{}, nil
	}); err != nil {
		t.Fatalf("attaching test client: %v", err)
	}
}

func TestServerStopNil(t *testing.T) {
	t.Parallel()
	var s *Server
	s.Stop()
}

func TestSessionLockFree(t *testing.T) {
	t.Parallel()

	missing := fmt.Sprintf("session-stop-missing-%d", time.Now().UnixNano())
	if !sessionLockFree(missing) {
		t.Fatal("sessionLockFree(no lock file) = false, want true")
	}

	held := fmt.Sprintf("session-stop-held-%d", time.Now().UnixNano())
	fd := holdSessionLockRaw(t, held, true)
	if sessionLockFree(held) {
		t.Fatal("sessionLockFree(held) = true, want false")
	}
	_ = syscall.Close(fd)
	if !sessionLockFree(held) {
		t.Fatal("sessionLockFree(released) = false, want true")
	}
	if _, err := os.Stat(sessionLockPath(held)); err != nil {
		t.Fatalf("lock file: %v", err)
	}
}

func TestSessionLockFreeUnreadableLock(t *testing.T) {
	t.Parallel()

	session := fmt.Sprintf("session-stop-unreadable-%d", time.Now().UnixNano())
	fd := holdSessionLockRaw(t, session, false)
	_ = syscall.Close(fd)
	if err := os.Chmod(sessionLockPath(session), 0); err != nil {
		t.Fatal(err)
	}
	if sessionLockFree(session) {
		t.Fatal("sessionLockFree(unreadable) = true, want false")
	}
}

func TestWaitSessionStopped(t *testing.T) {
	t.Parallel()

	stopped := fmt.Sprintf("session-stop-done-%d", time.Now().UnixNano())
	if err := WaitSessionStopped(stopped, time.Second); err != nil {
		t.Fatalf("WaitSessionStopped(no server) = %v, want nil", err)
	}

	running := fmt.Sprintf("session-stop-running-%d", time.Now().UnixNano())
	fd := holdSessionLockRaw(t, running, true)
	t.Cleanup(func() { _ = syscall.Close(fd) })
	err := WaitSessionStopped(running, 50*time.Millisecond)
	want := fmt.Sprintf("server for session %q still running after 50ms", running)
	if err == nil || err.Error() != want {
		t.Fatalf("WaitSessionStopped(held lock) = %v, want %q", err, want)
	}
}
