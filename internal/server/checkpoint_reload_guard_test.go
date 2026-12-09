package server

import (
	"net"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/testenv"
)

// unwrittenCrashCheckpointCoordinator reports the "snapshot could not be
// built" outcome of WriteNow: no path and no error.
type unwrittenCrashCheckpointCoordinator struct{}

func (unwrittenCrashCheckpointCoordinator) Trigger()                  {}
func (unwrittenCrashCheckpointCoordinator) Stop()                     {}
func (unwrittenCrashCheckpointCoordinator) Write()                    {}
func (unwrittenCrashCheckpointCoordinator) WriteNow() (string, error) { return "", nil }

func TestServerReloadRefusesExecWhenCrashCheckpointNotWritten(t *testing.T) {
	t.Parallel()

	listener, err := net.Listen("unix", filepath.Join(testenv.ShortTempDir(t), "reload.sock"))
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer listener.Close()

	sess := newSession("reload-no-crash-checkpoint")
	stopCrashCheckpointLoop(t, sess)
	defer stopSessionBackgroundLoops(t, sess)

	mustSessionMutation(t, sess, func(sess *Session) {
		pane := newTestPane(sess, 1, "pane-1")
		window := newTestWindowWithPanes(t, sess, 1, "window-1", pane)
		seedSessionPanesForTest(sess, pane)
		sess.Windows = []*mux.Window{window}
		sess.ActiveWindowID = window.ID
		sess.windowCounter.Store(1)
		sess.refreshInputTarget()
		sess.checkpointCoordinator = unwrittenCrashCheckpointCoordinator{}
	})

	srv := &Server{
		listener:     listener,
		sessions:     map[string]*Session{sess.Name: sess},
		shutdownDone: make(chan struct{}),
	}
	sess.exitServer = srv

	err = srv.Reload(filepath.Join(t.TempDir(), "missing-amux"))
	if err == nil || !strings.Contains(err.Error(), "writing crash checkpoint") {
		t.Fatalf("Reload() error = %v, want crash checkpoint failure", err)
	}
	if sess.shutdown.Load() {
		t.Fatal("Reload() left the session marked shutting down after refusing to exec")
	}
}
