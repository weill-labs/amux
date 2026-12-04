package server

import (
	"net"
	"testing"

	caputil "github.com/weill-labs/amux/internal/capture"
)

func TestCaptureClientSnapshotSkipsScopedClients(t *testing.T) {
	t.Parallel()

	_, sess, cleanup := newCommandTestSession(t)
	defer cleanup()

	newConn := func(id string) *clientConn {
		serverConn, peerConn := net.Pipe()
		t.Cleanup(func() { serverConn.Close() })
		t.Cleanup(func() { peerConn.Close() })
		cc := newClientConn(serverConn)
		cc.ID = id
		t.Cleanup(cc.Close)
		return cc
	}
	windowScoped := newConn("client-1")
	windowScoped.restrictToWindow(1)
	paneScoped := newConn("client-2")
	paneScoped.restrictToPane(1)
	full := newConn("client-3")

	mustSessionMutation(t, sess, func(sess *Session) {
		sess.ensureClientManager().setClientsForTest(windowScoped, paneScoped, full)
	})

	snap, err := sess.captureClientSnapshotForActor(caputil.Request{}, 0, nil)
	if err != nil {
		t.Fatalf("captureClientSnapshotForActor: %v", err)
	}
	if snap.client != full {
		t.Fatalf("capture client = %q, want full client %q", snap.client.ID, full.ID)
	}
}
