package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/weill-labs/amux/internal/mux"
)

// describeWindows renders everything a failed move must leave alone: the
// window list and which one is active, every cell of every layout with focus,
// zoom and lead, and the terminal size of every pane.
func describeWindows(t *testing.T, sess *Session) string {
	t.Helper()
	return mustSessionQuery(t, sess, func(sess *Session) string {
		var b strings.Builder
		fmt.Fprintf(&b, "active=%d previous=%d\n", sess.ActiveWindowID, sess.PreviousWindowID)
		for i, w := range sess.Windows {
			snap, err := json.Marshal(w.SnapshotWindow(i + 1))
			if err != nil {
				t.Fatalf("marshal window %d: %v", w.ID, err)
			}
			fmt.Fprintf(&b, "%dx%d %s\n", w.Width, w.Height, snap)
		}
		for _, p := range sess.Panes {
			cols, rows := p.EmulatorSize()
			fmt.Fprintf(&b, "%s %dx%d\n", p.Meta.Name, cols, rows)
		}
		return b.String()
	})
}

// newFullWindow returns a window too narrow for another column and too short
// for another row.
func newFullWindow(id uint32, name string, pane *mux.Pane) *mux.Window {
	size := 2 * mux.PaneMinSize
	w := mux.NewWindow(pane, size, size)
	w.ID = id
	w.Name = name
	_ = pane.Resize(size, mux.PaneContentHeight(size))
	return w
}

func TestFailedCrossWindowMoveChangesNothing(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		sourcePanes int
		lead        bool
		command     []string
	}{
		{name: "move one of two panes", sourcePanes: 2, command: []string{"move-pane-to-window", "pane-1", "full"}},
		{name: "move the last pane", sourcePanes: 1, command: []string{"move-pane-to-window", "pane-1", "full"}},
		{name: "drop one of two panes on the root edge", sourcePanes: 2, command: []string{"drop-pane", "pane-1", "root", "left"}},
		{name: "drop one of two panes beside a pane", sourcePanes: 2, command: []string{"drop-pane", "pane-1", "pane-9", "top"}},
		{name: "drop the last pane beside a pane", sourcePanes: 1, command: []string{"drop-pane", "pane-1", "pane-9", "top"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv, sess, cleanup := newCommandTestSession(t)
			defer cleanup()

			var panes []*mux.Pane
			for id := uint32(1); id <= uint32(tt.sourcePanes); id++ {
				panes = append(panes, newTestPane(sess, id, fmt.Sprintf("pane-%d", id)))
			}
			full := newTestPane(sess, 9, "pane-9")
			source := newTestWindowWithPanes(t, sess, 1, "editor", panes...)
			target := newFullWindow(2, "full", full)
			setSessionLayoutForTest(t, sess, source.ID, []*mux.Window{source, target}, append(panes, full)...)

			before := describeWindows(t, sess)
			// The actor is in the full window, which is what drop-pane's root means.
			res := runTestCommandWithActor(t, srv, sess, full.ID, tt.command[0], tt.command[1:]...)
			if !strings.Contains(res.cmdErr, "not enough space") {
				t.Errorf("error = %q, want not enough space", res.cmdErr)
			}
			if after := describeWindows(t, sess); after != before {
				t.Errorf("failed move changed the session\nbefore:\n%s\nafter:\n%s", before, after)
			}
			if n := mustSessionQuery(t, sess, (*Session).assertPaneLayoutConsistency); n != 0 {
				t.Errorf("%d panes are running but in no window", n)
			}
		})
	}
}

// A drop that names a lead pane is refused, and must be refused before the
// pane has left its own window.
func TestRefusedDropOnLeadPaneChangesNothing(t *testing.T) {
	t.Parallel()

	srv, sess, cleanup := newCommandTestSession(t)
	defer cleanup()

	p1, p2 := newTestPane(sess, 1, "pane-1"), newTestPane(sess, 2, "pane-2")
	p3, p4 := newTestPane(sess, 3, "pane-3"), newTestPane(sess, 4, "pane-4")
	source := newTestWindowWithPanes(t, sess, 1, "editor", p1, p2)
	target := newTestWindowWithPanes(t, sess, 2, "logs", p3, p4)
	if err := target.SetLead(p3.ID); err != nil {
		t.Fatalf("SetLead: %v", err)
	}
	setSessionLayoutForTest(t, sess, target.ID, []*mux.Window{source, target}, p1, p2, p3, p4)

	before := describeWindows(t, sess)
	res := runTestCommand(t, srv, sess, "drop-pane", "pane-1", "pane-3", "bottom")
	if res.cmdErr != "cannot operate on lead pane" {
		t.Errorf("error = %q, want cannot operate on lead pane", res.cmdErr)
	}
	if after := describeWindows(t, sess); after != before {
		t.Errorf("refused drop changed the session\nbefore:\n%s\nafter:\n%s", before, after)
	}
}
