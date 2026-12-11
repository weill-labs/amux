package server

import (
	"errors"
	"net"
	"path/filepath"
	"testing"

	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/testenv"
)

// shutdownStartingCheckpointCoordinator reports a durable crash checkpoint and,
// the first time Reload asks for one, runs onWrite: the point between the
// reload snapshot and the exec.
type shutdownStartingCheckpointCoordinator struct {
	onWrite func()
}

func (c *shutdownStartingCheckpointCoordinator) Trigger() {}
func (c *shutdownStartingCheckpointCoordinator) Stop()    {}
func (c *shutdownStartingCheckpointCoordinator) Write()   {}
func (c *shutdownStartingCheckpointCoordinator) WriteNow() (string, error) {
	if c.onWrite != nil {
		c.onWrite()
		c.onWrite = nil
	}
	return "crash.json", nil
}

// A stop that begins while a reload is checkpointing must win: exec'ing the
// new binary then would start a server that never saw the stop and outlives
// it.
func TestReloadDoesNotExecOnceShutdownHasBegun(t *testing.T) {
	t.Parallel()

	listener, err := net.Listen("unix", filepath.Join(testenv.ShortTempDir(t), "r.sock"))
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer listener.Close()

	sess := newSession("reload-during-shutdown")
	stopCrashCheckpointLoop(t, sess)
	defer stopSessionBackgroundLoops(t, sess)

	pane, _ := startPTYBackedTestPane(t, sess)
	var srv *Server
	coordinator := &shutdownStartingCheckpointCoordinator{
		// Mark the stop as begun, as Shutdown does first, without running
		// its cleanup, which would tear down the session under the reload.
		onWrite: func() { srv.shutdownState.Store(1) },
	}
	mustSessionMutation(t, sess, func(sess *Session) {
		sess.ownPane(pane)
		window := newTestWindowWithPanes(t, sess, 1, "window-1", pane)
		seedSessionPanesForTest(sess, pane)
		sess.Windows = []*mux.Window{window}
		sess.ActiveWindowID = window.ID
		sess.windowCounter.Store(1)
		sess.refreshInputTarget()
		sess.checkpointCoordinator = coordinator
	})

	execCalled := false
	srv = &Server{
		listener:     listener,
		sessions:     map[string]*Session{sess.Name: sess},
		shutdownDone: make(chan struct{}),
		reloadExec: func(string, []string, []string) error {
			execCalled = true
			return errors.New("injected exec failure")
		},
	}
	sess.exitServer = srv

	err = srv.Reload("/injected/amux")
	if execCalled {
		t.Fatal("Reload exec'd the new binary after Shutdown had begun")
	}
	if !errors.Is(err, errReloadDuringShutdown) {
		t.Fatalf("Reload() error = %v, want %v", err, errReloadDuringShutdown)
	}
}

func TestReloadRefusesOnceShutdownHasBegun(t *testing.T) {
	t.Parallel()

	srv := &Server{shutdownDone: make(chan struct{})}
	srv.shutdownState.Store(1)
	if err := srv.Reload("/injected/amux"); !errors.Is(err, errReloadDuringShutdown) {
		t.Fatalf("Reload() error = %v, want %v", err, errReloadDuringShutdown)
	}
}
