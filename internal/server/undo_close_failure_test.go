package server

import (
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/mux"
)

type countingUndoTimer struct{ stopped bool }

func (t *countingUndoTimer) Stop() bool {
	t.stopped = true
	return true
}

func TestUndoClosePaneKeepsUndoEntryWhenReinsertFails(t *testing.T) {
	t.Parallel()

	_, sess, cleanup := newCommandTestSession(t)
	defer cleanup()

	pane1 := newTestPane(sess, 1, "pane-1")
	pane2 := newTestPane(sess, 2, "pane-2")
	window := newTestWindowWithPanes(t, sess, 1, "main", pane1, pane2)
	setSessionLayoutForTest(t, sess, window.ID, []*mux.Window{window}, pane1, pane2)

	type undoState struct {
		err          error
		visible      bool
		inLayout     bool
		closedPanes  int
		activeTimers int
	}
	snapshot := func(sess *Session, err error) undoState {
		state := undoState{
			err:         err,
			visible:     sess.hasPane(pane2.ID),
			inLayout:    window.Root.FindPane(pane2.ID) != nil,
			closedPanes: sess.ensureUndoManager().closedPaneCount(),
		}
		for _, timer := range sess.ensureUndoManager().closedPaneTimers {
			if !timer.(*countingUndoTimer).stopped {
				state.activeTimers++
			}
		}
		return state
	}

	failed := mustSessionQuery(t, sess, func(sess *Session) undoState {
		sess.undo = newUndoManager(undoManagerConfig{
			afterFunc: func(time.Duration, func()) undoTimer { return &countingUndoTimer{} },
		})
		sess.softClosePane(pane2.ID)
		// Too narrow for the vertical split undo uses to re-insert the pane.
		window.Resize(2*mux.PaneMinSize, 23)
		_, err := sess.undoClosePane()
		return snapshot(sess, err)
	})
	if failed.err == nil {
		t.Fatal("undoClosePane() error = nil, want split failure")
	}
	if failed.visible || failed.inLayout {
		t.Fatalf("after failed undo: visible=%v inLayout=%v, want pane left closed", failed.visible, failed.inLayout)
	}
	if failed.closedPanes != 1 || failed.activeTimers != 1 {
		t.Fatalf("after failed undo: closedPanes=%d activeTimers=%d, want undo entry restored with its expiry timer", failed.closedPanes, failed.activeTimers)
	}

	retried := mustSessionQuery(t, sess, func(sess *Session) undoState {
		window.Resize(80, 23)
		_, err := sess.undoClosePane()
		return snapshot(sess, err)
	})
	if retried.err != nil {
		t.Fatalf("undoClosePane() retry error = %v", retried.err)
	}
	if !retried.visible || !retried.inLayout {
		t.Fatalf("after retried undo: visible=%v inLayout=%v, want pane restored", retried.visible, retried.inLayout)
	}
	if retried.closedPanes != 0 || retried.activeTimers != 0 {
		t.Fatalf("after retried undo: closedPanes=%d activeTimers=%d, want none", retried.closedPanes, retried.activeTimers)
	}
}
