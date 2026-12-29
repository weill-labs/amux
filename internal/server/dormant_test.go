package server

import (
	"net"
	"strings"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
)

// TestAssertPaneLayoutConsistency verifies that the invariant check skips
// dormant panes (intentionally outside the layout tree) and flags non-dormant
// orphans.
func TestAssertPaneLayoutConsistency(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		dormant        bool
		wantViolations int
	}{
		{"dormant pane allowed", true, 0},
		{"orphan detected", false, 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			sess := newSession("test-consistency")
			stopCrashCheckpointLoop(t, sess)

			pane1 := newFakePane(1, mux.PaneMeta{
				Name: "pane-1", Host: mux.DefaultHost, Color: "f5e0dc",
			}, 80, 23, nil, nil, func(data []byte) (int, error) { return len(data), nil })
			w := mux.NewWindow(pane1, 80, 24)
			w.ID = 1
			sess.Windows = append(sess.Windows, w)
			sess.Panes = append(sess.Panes, pane1)

			extra := newFakePane(2, mux.PaneMeta{
				Name: "extra-pane", Host: mux.DefaultHost, Color: "f2cdcd", Dormant: tt.dormant,
			}, 80, 23, nil, nil, func(data []byte) (int, error) { return len(data), nil })
			sess.Panes = append(sess.Panes, extra)

			if n := sess.assertPaneLayoutConsistency(); n != tt.wantViolations {
				t.Errorf("got %d violations, want %d", n, tt.wantViolations)
			}
		})
	}
}

// TestCmdListShowsDormant verifies that the list command shows "(dormant)"
// in the WINDOW column for dormant panes.
func TestCmdListShowsDormant(t *testing.T) {
	t.Parallel()

	srv, err := NewServer("test-list-dormant")
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Shutdown()

	sess := srv.sessions["test-list-dormant"]

	// Create pane-1 in a window.
	pane1 := mustCreatePane(t, sess, srv, 80, 23)
	w := mux.NewWindow(pane1, 80, 24)
	mustSessionMutation(t, sess, func(sess *Session) {
		w.ID = sess.windowCounter.Add(1)
		w.Name = "window-1"
		sess.Windows = append(sess.Windows, w)
		sess.ActiveWindowID = w.ID
	})

	// Add a dormant pane.
	dormantID := mustSessionQuery(t, sess, func(sess *Session) uint32 {
		return sess.counter.Add(1)
	})
	dormantPane := newFakePane(dormantID, mux.PaneMeta{
		Name: "ssh-conn", Dormant: true, Color: "f5e0dc",
	}, 80, 23,
		sess.paneOutputCallback(),
		sess.paneExitCallback(),
		func(data []byte) (int, error) { return len(data), nil },
	)
	mustSessionMutation(t, sess, func(sess *Session) {
		sess.Panes = append(sess.Panes, dormantPane)
	})

	// Run the list command via net.Pipe.
	serverConn, peerConn := net.Pipe()
	defer serverConn.Close()
	defer peerConn.Close()
	cc := newClientConn(serverConn)
	defer cc.Close()

	type cmdResult struct {
		output, cmdErr string
	}
	results := make(chan cmdResult, 1)
	go func() {
		for {
			msg, err := readMsgOnConn(peerConn)
			if err != nil {
				return
			}
			if msg.Type == proto.MsgTypeCmdResult {
				results <- cmdResult{output: msg.CmdOutput, cmdErr: msg.CmdErr}
				return
			}
		}
	}()

	go cc.handleCommand(srv, sess, &proto.Message{
		Type:    proto.MsgTypeCommand,
		CmdName: "list",
	})

	select {
	case r := <-results:
		if r.cmdErr != "" {
			t.Fatalf("list failed: %s", r.cmdErr)
		}
		if !strings.Contains(r.output, "(dormant)") {
			t.Errorf("list should show (dormant) for dormant pane, got:\n%s", r.output)
		}
		if !strings.Contains(r.output, "window-1") {
			t.Errorf("list should show window-1 for non-dormant pane, got:\n%s", r.output)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for list response")
	}
}
