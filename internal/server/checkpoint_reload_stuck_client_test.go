package server

import (
	"errors"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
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

	if msg := readMsgWithTimeout(t, healthyPeer); msg.Type != proto.MsgTypeServerReload {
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

// A client reconnects as soon as it gets the reload notice, while the reload
// may still be waiting for a stuck one. The old server must leave it in the
// listener's backlog for the new one: a client it accepted would be cut off by
// the exec. If the exec fails, the old server must then accept it.
func TestReloadLeavesReturningClientsToTheNewServer(t *testing.T) {
	t.Parallel()

	sockPath := filepath.Join(testenv.ShortTempDir(t), "r.sock")
	listener, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}

	sess := newSession("reload-returning-clients")
	stopCrashCheckpointLoop(t, sess)
	defer stopSessionBackgroundLoops(t, sess)

	pane, _ := startPTYBackedTestPane(t, sess)
	mustSessionMutation(t, sess, func(sess *Session) {
		sess.ownPane(pane)
		window := newTestWindowWithPanes(t, sess, 1, "window-1", pane)
		seedSessionPanesForTest(sess, pane)
		sess.Windows = []*mux.Window{window}
		sess.ActiveWindowID = window.ID
		sess.windowCounter.Store(1)
		sess.refreshInputTarget()
		sess.checkpointCoordinator = writtenCrashCheckpointCoordinator{}
	})

	errInjected := errors.New("injected exec failure")
	var attachedAtExec int
	srv := &Server{
		listener:            listener,
		sessions:            map[string]*Session{sess.Name: sess},
		shutdownDone:        make(chan struct{}),
		reloadNoticeTimeout: 500 * time.Millisecond,
	}
	srv.reloadExec = func(string, []string, []string) error {
		attachedAtExec = mustSessionQuery(t, sess, func(sess *Session) int {
			return len(sess.ensureClientManager().snapshotClients())
		})
		return errInjected
	}
	sess.exitServer = srv
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = srv.Run()
	}()
	defer func() {
		_ = listener.Close()
		<-served
	}()

	attach := func() net.Conn {
		conn, err := net.Dial("unix", sockPath)
		if err != nil {
			t.Fatalf("net.Dial: %v", err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		if err := writeMsgOnConn(conn, &proto.Message{Type: proto.MsgTypeAttach, Session: sess.Name, Cols: 80, Rows: 24}); err != nil {
			t.Fatalf("attach: %v", err)
		}
		return conn
	}
	healthy := []net.Conn{attach(), attach()}
	for _, conn := range healthy {
		readUntilType(t, conn, proto.MsgTypeLayout)
	}
	stuckConn, stuckPeer := net.Pipe()
	defer stuckPeer.Close()
	stuck := newClientConn(stuckConn)
	stuck.ID = "stuck"
	defer stuck.Close()
	mustSessionMutation(t, sess, func(sess *Session) {
		sess.ensureClientManager().setClientsForTest(append(sess.ensureClientManager().snapshotClients(), stuck)...)
	})

	reloaded := make(chan error, 1)
	go func() { reloaded <- srv.Reload("/injected/amux") }()

	for i, conn := range healthy {
		readUntilType(t, conn, proto.MsgTypeServerReload)
		_ = conn.Close()
		healthy[i] = attach()
	}

	select {
	case err := <-reloaded:
		if !errors.Is(err, errInjected) {
			t.Fatalf("Reload() error = %v, want %v", err, errInjected)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Reload did not return")
	}
	if attachedAtExec != 0 {
		t.Errorf("old server had accepted %d returning clients at the exec, want 0", attachedAtExec)
	}
	for _, conn := range healthy {
		readUntilType(t, conn, proto.MsgTypeLayout)
	}
}

// readUntilType reads messages from conn until one has type want.
func readUntilType(t *testing.T, conn net.Conn, want proto.MsgType) {
	t.Helper()
	for readMsgWithTimeoutDuration(t, conn, 5*time.Second).Type != want {
	}
}

func TestSendBroadcastSyncClosesClientThatStoppedReading(t *testing.T) {
	t.Parallel()

	conn, peer := net.Pipe()
	defer peer.Close()
	w := newClientWriter(conn)

	if w.sendBroadcastSync(&proto.Message{Type: proto.MsgTypeServerReload}, 10*time.Millisecond) {
		t.Fatal("sendBroadcastSync() = true, want false for a client that never reads")
	}
	select {
	case <-w.done:
	case <-time.After(5 * time.Second):
		t.Fatal("writer is still blocked on the client's connection")
	}
}
