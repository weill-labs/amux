package server

import (
	"errors"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/testenv"
)

// A client that stopped reading, such as one whose terminal is gone, must not
// hold a reload: panes stay paused until the reload execs or gives up. Other
// clients must still get the reload notice.
func TestReloadProceedsPastClientThatStoppedReading(t *testing.T) {
	t.Parallel()

	listener, err := net.Listen("unix", filepath.Join(testenv.ShortTempDir(t), "r.sock"))
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer listener.Close()

	sess := newSession("reload-stuck-client")
	stopCrashCheckpointLoop(t, sess)
	defer stopSessionBackgroundLoops(t, sess)

	// net.Pipe has no buffer, so a write blocks until the peer reads.
	stuckConn, stuckPeer := net.Pipe()
	defer stuckPeer.Close()
	stuck := newClientConn(stuckConn)
	stuck.ID = "stuck"
	defer stuck.Close()

	healthyConn, healthyPeer := net.Pipe()
	defer healthyPeer.Close()
	healthy := newClientConn(healthyConn)
	healthy.ID = "healthy"
	defer healthy.Close()

	pane, writeOutput := startPTYBackedTestPane(t, sess)
	mustSessionMutation(t, sess, func(sess *Session) {
		sess.ownPane(pane)
		window := newTestWindowWithPanes(t, sess, 1, "window-1", pane)
		seedSessionPanesForTest(sess, pane)
		sess.Windows = []*mux.Window{window}
		sess.ActiveWindowID = window.ID
		sess.windowCounter.Store(1)
		sess.refreshInputTarget()
		sess.checkpointCoordinator = writtenCrashCheckpointCoordinator{}
		sess.ensureClientManager().setClientsForTest(stuck, healthy)
	})

	errInjected := errors.New("injected exec failure")
	srv := &Server{
		listener:            listener,
		sessions:            map[string]*Session{sess.Name: sess},
		shutdownDone:        make(chan struct{}),
		reloadNoticeTimeout: 500 * time.Millisecond,
		reloadExec:          func(string, []string, []string) error { return errInjected },
	}
	sess.exitServer = srv

	reloaded := make(chan error, 1)
	go func() { reloaded <- srv.Reload("/injected/amux") }()

	if msg := readMsgWithTimeout(t, healthyPeer); msg.Type != MsgTypeServerReload {
		t.Fatalf("healthy client got message type %v, want server reload", msg.Type)
	}
	select {
	case err := <-reloaded:
		if !errors.Is(err, errInjected) {
			t.Fatalf("Reload() error = %v, want %v", err, errInjected)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Reload is still waiting on a client that stopped reading")
	}

	writeOutput("after-reload")
	if !paneShows(pane, "after-reload", 5*time.Second) {
		t.Fatal("pane output did not resume")
	}
}

func TestSendBroadcastSyncClosesClientThatStoppedReading(t *testing.T) {
	t.Parallel()

	conn, peer := net.Pipe()
	defer peer.Close()
	w := newClientWriter(conn)

	if w.sendBroadcastSync(&Message{Type: MsgTypeServerReload}, 10*time.Millisecond) {
		t.Fatal("sendBroadcastSync() = true, want false for a client that never reads")
	}
	select {
	case <-w.done:
	case <-time.After(5 * time.Second):
		t.Fatal("writer is still blocked on the client's connection")
	}
}
