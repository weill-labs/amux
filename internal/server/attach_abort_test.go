package server

import (
	"net"
	"testing"

	"github.com/weill-labs/amux/internal/mux"
)

// newDeadWriterClientConn returns a clientConn whose peer already hung up and
// whose writer has observed the failure, so every bootstrap Send errors.
func newDeadWriterClientConn(t *testing.T) *clientConn {
	t.Helper()

	serverConn, peerConn := net.Pipe()
	t.Cleanup(func() { _ = serverConn.Close() })
	if err := peerConn.Close(); err != nil {
		t.Fatalf("peerConn.Close: %v", err)
	}
	cc := newClientConn(serverConn)
	_ = cc.Send(&Message{Type: MsgTypeBell})
	_ = cc.Flush()
	if err := cc.Send(&Message{Type: MsgTypeBell}); err == nil {
		t.Fatal("Send on dead writer = nil, want error")
	}
	return cc
}

func TestAttachBootstrapSendFailureDetachesClient(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		attach func(*Server, *Session, *clientConn)
	}{
		{
			name: "session attach",
			attach: func(srv *Server, sess *Session, cc *clientConn) {
				srv.handleAttach(cc, &Message{Type: MsgTypeAttach, Session: sess.Name, Cols: 80, Rows: 4})
			},
		},
		{
			name: "pane attach",
			attach: func(srv *Server, sess *Session, cc *clientConn) {
				srv.handleAttachPane(cc, &Message{Type: MsgTypeAttachPane, Session: sess.Name, PaneID: 1})
			},
		},
		{
			name: "window attach",
			attach: func(srv *Server, sess *Session, cc *clientConn) {
				srv.handleAttachWindow(cc, &Message{Type: MsgTypeAttachWindow, Session: sess.Name, WindowName: "window-1"})
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv, sess, cleanup := newCommandTestSession(t)
			defer cleanup()

			pane := newAttachTestPane(sess, 1, "pane-1", 80, 2)
			w := mux.NewWindow(pane, 80, 3)
			w.ID = 1
			w.Name = "window-1"
			if err := setAttachTestLayout(sess, []*mux.Window{w}, w.ID, []*mux.Pane{pane}); err != nil {
				t.Fatalf("setAttachTestLayout: %v", err)
			}

			tt.attach(srv, sess, newDeadWriterClientConn(t))

			clients := mustSessionQuery(t, sess, func(sess *Session) int {
				return len(sess.ensureClientManager().clients)
			})
			if clients != 0 {
				t.Fatalf("registered clients after failed bootstrap = %d, want 0", clients)
			}
		})
	}
}
