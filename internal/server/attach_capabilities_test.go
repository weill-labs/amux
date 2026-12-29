package server

import (
	"net"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
	"github.com/weill-labs/amux/internal/render"
)

func TestHandleAttachStoresNegotiatedCapabilities(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		caps *proto.ClientCapabilities
		want string
	}{
		{
			name: "legacy attach",
			caps: nil,
			want: "legacy",
		},
		{
			name: "partial modern attach",
			caps: &proto.ClientCapabilities{
				Hyperlinks:     true,
				PromptMarkers:  true,
				CursorMetadata: true,
			},
			want: "hyperlinks,cursor_metadata,prompt_markers",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			sess := newSession("test-attach-capabilities")
			stopCrashCheckpointLoop(t, sess)
			defer stopSessionBackgroundLoops(t, sess)

			pane := newFakePane(1, mux.PaneMeta{
				Name:  "pane-1",
				Host:  mux.DefaultHost,
				Color: "f5e0dc",
			}, 80, 23, nil, nil, func(data []byte) (int, error) { return len(data), nil })
			pane.FeedOutput([]byte("hello from pane"))

			w := mux.NewWindow(pane, 80, 24-render.GlobalBarHeight)
			w.ID = 1
			w.Name = "window-1"
			sess.Windows = []*mux.Window{w}
			sess.ActiveWindowID = w.ID
			sess.Panes = []*mux.Pane{pane}

			srv := &Server{sessions: map[string]*Session{sess.Name: sess}}
			serverConn, peerConn := net.Pipe()
			defer peerConn.Close()

			done := make(chan struct{})
			go func() {
				defer close(done)
				srv.handleAttach(newClientConn(serverConn), &proto.Message{
					Type:               proto.MsgTypeAttach,
					Session:            sess.Name,
					Cols:               80,
					Rows:               24,
					AttachCapabilities: tt.caps,
				})
			}()

			readMsgWithTimeout(t, peerConn)
			readMsgWithTimeout(t, peerConn)
			readUntil(t, peerConn, func(msg *proto.Message) bool {
				return msg.Type == proto.MsgTypeLayout
			})

			clients, err := sess.queryClientListContext(sess.context())
			if err != nil {
				t.Fatalf("queryClientList: %v", err)
			}
			if len(clients) != 1 {
				t.Fatalf("len(queryClientList) = %d, want 1", len(clients))
			}
			if got := clients[0].Capabilities; got != tt.want {
				t.Fatalf("capabilities = %q, want %q", got, tt.want)
			}

			if err := writeMsgOnConn(peerConn, &proto.Message{Type: proto.MsgTypeDetach}); err != nil {
				t.Fatalf("WriteMsg detach: %v", err)
			}

			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("handleAttach did not exit after detach")
			}
		})
	}
}

func TestHandleAttachStoresColorProfile(t *testing.T) {
	t.Parallel()

	sess := newSession("test-attach-color-profile")
	stopCrashCheckpointLoop(t, sess)
	defer stopSessionBackgroundLoops(t, sess)

	pane := newFakePane(1, mux.PaneMeta{
		Name:  "pane-1",
		Host:  mux.DefaultHost,
		Color: "f5e0dc",
	}, 80, 23, nil, nil, func(data []byte) (int, error) { return len(data), nil })
	pane.FeedOutput([]byte("hello from pane"))

	w := mux.NewWindow(pane, 80, 24-render.GlobalBarHeight)
	w.ID = 1
	w.Name = "window-1"
	sess.Windows = []*mux.Window{w}
	sess.ActiveWindowID = w.ID
	sess.Panes = []*mux.Pane{pane}

	srv := &Server{sessions: map[string]*Session{sess.Name: sess}}
	serverConn, peerConn := net.Pipe()
	defer peerConn.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.handleAttach(newClientConn(serverConn), &proto.Message{
			Type:               proto.MsgTypeAttach,
			Session:            sess.Name,
			Cols:               80,
			Rows:               24,
			AttachColorProfile: "ANSI256",
		})
	}()

	readMsgWithTimeout(t, peerConn)
	readMsgWithTimeout(t, peerConn)
	readUntil(t, peerConn, func(msg *proto.Message) bool {
		return msg.Type == proto.MsgTypeLayout
	})

	got := mustSessionQuery(t, sess, func(sess *Session) string {
		if cc := sess.currentSizeClient(); cc != nil {
			return cc.colorProfile
		}
		return ""
	})
	if got != "ANSI256" {
		t.Fatalf("current size client color profile = %q, want %q", got, "ANSI256")
	}

	if err := writeMsgOnConn(peerConn, &proto.Message{Type: proto.MsgTypeDetach}); err != nil {
		t.Fatalf("WriteMsg detach: %v", err)
	}

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("handleAttach did not exit after detach")
	}
}
