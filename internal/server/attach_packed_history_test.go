package server

import (
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/config"
	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
	"github.com/weill-labs/amux/internal/vt"
)

func TestPackedPaneHistoryMessages(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		pages     string
		max       int
		wantParts []string
	}{
		{name: "no history sends nothing", pages: "", max: 4},
		{name: "fits in one message", pages: "abcd", max: 4, wantParts: []string{"abcd"}},
		{name: "split into pieces", pages: "abcdefghij", max: 4, wantParts: []string{"abcd", "efgh", "ij"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			msgs := packedPaneHistoryMessages(7, []byte(tt.pages), tt.max)

			var parts []string
			for i, msg := range msgs {
				if msg.Type != proto.MsgTypePaneHistory || msg.PaneID != 7 {
					t.Fatalf("message %d = type %v pane %d, want pane history for pane 7", i, msg.Type, msg.PaneID)
				}
				if want := i < len(msgs)-1; msg.HistoryPagesMore != want {
					t.Fatalf("message %d HistoryPagesMore = %v, want %v", i, msg.HistoryPagesMore, want)
				}
				parts = append(parts, string(msg.HistoryPages))
			}
			if !slices.Equal(parts, tt.wantParts) {
				t.Fatalf("pieces = %q, want %q", parts, tt.wantParts)
			}
		})
	}
}

// attachHistoryMessages attaches a client with caps to a session whose
// only pane holds rows lines of history, and returns the history messages
// of the attach bootstrap.
func attachHistoryMessages(t *testing.T, caps proto.ClientCapabilities, rows int) (*mux.Pane, []*proto.Message) {
	t.Helper()

	srv, sess, cleanup := newCommandTestSession(t)
	t.Cleanup(cleanup)

	const width = 40
	// No line cap: only the byte limit, as by default.
	pane := sess.ownPane(mux.NewPaneWithoutProcess(1, mux.PaneMeta{
		Name:  "pane-1",
		Host:  mux.DefaultHost,
		Color: config.AccentColor(0),
	}, width, 2, proto.ScrollbackLimit{}, sess.paneOutputCallback(), sess.paneExitCallback(), func(data []byte) (int, error) {
		return len(data), nil
	}))
	var out strings.Builder
	for i := range rows {
		fmt.Fprintf(&out, "row-%06d\r\n", i)
	}
	pane.FeedOutput([]byte(out.String()))
	w := mux.NewWindow(pane, width, 3)
	w.ID = 1
	w.Name = "window-1"
	if err := setAttachTestLayout(sess, []*mux.Window{w}, w.ID, []*mux.Pane{pane}); err != nil {
		t.Fatalf("setAttachTestLayout: %v", err)
	}

	serverConn, peerConn := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.handleAttach(newClientConn(serverConn), &proto.Message{
			Type:               proto.MsgTypeAttach,
			Session:            sess.Name,
			Cols:               width,
			Rows:               3,
			AttachCapabilities: &caps,
		})
	}()
	t.Cleanup(func() {
		_ = peerConn.Close()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("handleAttach did not exit after detach")
		}
	})

	if msg := readMsgWithTimeoutDuration(t, peerConn, 15*time.Second); msg.Type != proto.MsgTypeLayout {
		t.Fatalf("first message type = %v, want layout", msg.Type)
	}
	var history []*proto.Message
	for {
		msg := readMsgWithTimeoutDuration(t, peerConn, 15*time.Second)
		if msg.Type == proto.MsgTypePaneOutput {
			return pane, history
		}
		if msg.Type != proto.MsgTypePaneHistory {
			t.Fatalf("unexpected bootstrap message: %+v", msg)
		}
		history = append(history, msg)
	}
}

func TestAttachSendsTheWholeHistoryPackedToClientsThatTakeIt(t *testing.T) {
	t.Parallel()

	// More rows than the styled-line attach cap.
	pane, msgs := attachHistoryMessages(t, proto.ClientCapabilities{BinaryPaneHistory: true, PackedPaneHistory: true}, 6000)

	var pages []byte
	for i, msg := range msgs {
		if msg.HistoryPages == nil || len(msg.StyledHistory) != 0 {
			t.Fatalf("message %d carries styled lines, want packed history only", i)
		}
		pages = append(pages, msg.HistoryPages...)
	}
	emu := vt.NewEmulator(40, 2)
	if err := emu.SeedScrollback(pages, nil); err != nil {
		t.Fatalf("SeedScrollback: %v", err)
	}
	want := pane.ScrollbackLines()
	if got := emu.ScrollbackLen(); got != len(want) || got <= 5000 {
		t.Fatalf("packed history = %d rows, want all %d", got, len(want))
	}
}

func TestAttachSendsStyledHistoryToOlderClients(t *testing.T) {
	t.Parallel()

	_, msgs := attachHistoryMessages(t, proto.ClientCapabilities{BinaryPaneHistory: true}, 6000)

	rows := 0
	for i, msg := range msgs {
		if msg.HistoryPages != nil {
			t.Fatalf("message %d carries packed history to a client without the capability", i)
		}
		rows += len(msg.StyledHistory)
	}
	if rows != 5000 {
		t.Fatalf("styled history = %d rows, want the newest 5000", rows)
	}
}

func TestResetCommandBroadcastsClearedPackedHistory(t *testing.T) {
	t.Parallel()

	srv, sess, cleanup := newCommandTestSession(t)
	defer cleanup()

	pane := newTestPane(sess, 1, "pane-1")
	pane.FeedOutput([]byte("line-1\r\nline-2\r\nline-3"))
	w := mux.NewWindow(pane, 80, 23)
	w.ID = 1
	w.Name = "window-1"

	serverConn, peerConn := net.Pipe()
	cc := newClientConn(serverConn)
	cc.ID = "client-1"
	cc.setNegotiatedCapabilities(proto.ClientCapabilities{PackedPaneHistory: true})
	defer cc.Close()
	defer peerConn.Close()
	mustSessionQuery(t, sess, func(sess *Session) struct{} {
		sess.Windows = []*mux.Window{w}
		sess.ActiveWindowID = w.ID
		sess.Panes = []*mux.Pane{pane}
		sess.ensureClientManager().setClientsForTest(cc)
		return struct{}{}
	})

	if res := runTestCommand(t, srv, sess, "reset", "pane-1"); res.cmdErr != "" {
		t.Fatalf("reset cmdErr = %q", res.cmdErr)
	}

	msg := readMsgWithTimeout(t, peerConn)
	if msg.Type != proto.MsgTypePaneHistory || msg.HistoryPages == nil || msg.HistoryPagesMore {
		t.Fatalf("first broadcast = %+v, want one packed pane history message", msg)
	}
	emu := vt.NewEmulator(80, 22)
	if err := emu.SeedScrollback(msg.HistoryPages, nil); err != nil || emu.ScrollbackLen() != 0 {
		t.Fatalf("packed history after reset: err %v, %d rows; want an empty history", err, emu.ScrollbackLen())
	}
}
