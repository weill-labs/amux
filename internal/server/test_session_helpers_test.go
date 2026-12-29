package server

import (
	"fmt"
	"testing"

	commandpkg "github.com/weill-labs/amux/internal/server/commands"

	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
)

func newSession(name string) *Session {
	return newSessionWithScrollbackConfigLogger(name, NewScrollbackConfig(proto.ScrollbackLinesLimit(mux.DefaultScrollbackLines)), nil)
}

func NewServer(sessionName string) (*Server, error) {
	return NewServerWithScrollbackConfigLogger(sessionName, NewScrollbackConfig(proto.ScrollbackLinesLimit(mux.DefaultScrollbackLines)), nil)
}

// newFakePane returns a pane with no shell: input goes to the input function
// and tests supply output with FeedOutput.
func newFakePane(id uint32, meta mux.PaneMeta, cols, rows int,
	onOutput func(uint32, []byte, uint64), onExit func(uint32, string),
	input func([]byte) (int, error)) *mux.Pane {
	return mux.NewPaneWithoutProcess(id, meta, cols, rows, proto.ScrollbackLinesLimit(mux.DefaultScrollbackLines), onOutput, onExit, input)
}

func stopCrashCheckpointLoop(t *testing.T, sess *Session) {
	t.Helper()

	sess.stopCrashCheckpointLoop()
}

func stopSessionBackgroundLoops(t *testing.T, sess *Session) {
	t.Helper()

	sess.stopEventLoop()
	sess.waitPendingLocalPaneBuilds()
	stopCrashCheckpointLoop(t, sess)
}

func mustSessionQuery[T any](t *testing.T, sess *Session, fn func(*Session) T) T {
	t.Helper()

	value, err := enqueueSessionQueryOnState(sess.context(), sess, func(sess *Session) (T, error) {
		return fn(sess), nil
	})
	if err != nil {
		t.Fatalf("enqueueSessionQuery: %v", err)
	}
	return value
}

func mustSessionMutation(t *testing.T, sess *Session, fn func(*Session)) {
	t.Helper()

	if _, err := enqueueSessionQueryOnState(sess.context(), sess, func(sess *Session) (struct{}, error) {
		fn(sess)
		return struct{}{}, nil
	}); err != nil {
		t.Fatalf("enqueueSessionQuery: %v", err)
	}
}

func seedSessionPanesForTest(sess *Session, panes ...*mux.Pane) {
	if sess == nil {
		return
	}

	sess.Panes = append([]*mux.Pane(nil), panes...)

	nextCounter := sess.counter.Load()
	for _, pane := range panes {
		if pane != nil && pane.ID > nextCounter {
			nextCounter = pane.ID
		}
	}
	sess.counter.Store(nextCounter)
}

func setSessionLayoutForTest(t *testing.T, sess *Session, activeWindowID uint32, windows []*mux.Window, panes ...*mux.Pane) {
	t.Helper()

	mustSessionMutation(t, sess, func(sess *Session) {
		sess.Windows = append([]*mux.Window(nil), windows...)
		sess.ActiveWindowID = activeWindowID
		seedSessionPanesForTest(sess, panes...)
	})
}

func mustCreatePane(t *testing.T, sess *Session, srv *Server, cols, rows int) *mux.Pane {
	t.Helper()

	pane, err := enqueueSessionQueryOnState(sess.context(), sess, func(sess *Session) (*mux.Pane, error) {
		return sess.createPaneWithMeta(srv, mux.PaneMeta{}, cols, rows)
	})
	if err != nil {
		t.Fatalf("enqueueSessionQuery(createPane): %v", err)
	}
	return pane
}

func TestSetSessionLayoutForTestAdvancesCounterPastSeededPaneIDs(t *testing.T) {
	t.Parallel()

	sess := newSession("test-set-session-layout-advances-counter")
	stopCrashCheckpointLoop(t, sess)
	t.Cleanup(func() {
		stopSessionBackgroundLoops(t, sess)
	})

	p3 := newTestPane(sess, 3, "pane-3")
	p7 := newTestPane(sess, 7, "pane-7")
	window := newTestWindowWithPanes(t, sess, 1, "main", p3, p7)

	setSessionLayoutForTest(t, sess, window.ID, []*mux.Window{window}, p3, p7)

	if got := mustSessionQuery(t, sess, func(sess *Session) uint32 {
		return sess.counter.Load()
	}); got != p7.ID {
		t.Fatalf("counter after seeding = %d, want %d", got, p7.ID)
	}

	if got := mustSessionQuery(t, sess, func(sess *Session) uint32 {
		id, _ := sess.reserveLocalPaneMeta(mux.PaneMeta{})
		return id
	}); got != p7.ID+1 {
		t.Fatalf("next pane ID after seeding = %d, want %d", got, p7.ID+1)
	}
}

func (s *Session) waitPendingLocalPaneBuilds() {
	s.localPaneBuilds.Wait()
}

func (m *UndoManager) closedPaneCount() int {
	return len(m.closedPanes)
}

// createPaneWithMeta creates a new local pane with explicit metadata. Name,
// Host, and Color are auto-assigned if empty.
func (s *Session) createPaneWithMeta(srv *Server, meta mux.PaneMeta, cols, rows int) (*mux.Pane, error) {
	id, meta := s.reserveLocalPaneMeta(meta)
	pane, err := s.buildConfiguredLocalPane(srv, s.newLocalPaneBuildRequest(id, meta, cols, rows, s.paneLaunchColorProfile(nil)))
	if err != nil {
		return nil, err
	}

	s.Panes = append(s.Panes, pane)
	s.appendPaneLog(paneLogEventCreate, pane, "")
	s.logPaneCreate(pane, "local")
	return pane, nil
}

// findPaneByRef searches the flat Panes list for a pane matching the reference.
func (s *Session) findPaneByRef(ref string) (*mux.Pane, error) {
	candidates := make([]mux.PaneRefCandidate, 0, len(s.Panes))
	byID := make(map[uint32]*mux.Pane, len(s.Panes))
	for _, pane := range s.Panes {
		candidates = append(candidates, mux.PaneRefCandidate{ID: pane.ID, Name: pane.Meta.Name})
		byID[pane.ID] = pane
	}

	paneID, err := mux.ResolvePaneRef(ref, candidates)
	if err != nil {
		return nil, err
	}
	return byID[paneID], nil
}

// EnsureInitialWindow creates the first window and pane for the first session
// if the session is currently empty, without an attaching client. Tests use it
// to exercise the initial-window logic that attach runs in production.
func (s *Server) EnsureInitialWindow(cols, rows int) error {
	sess := s.firstSession()
	if sess == nil {
		return fmt.Errorf("no session")
	}

	buildDone := (chan error)(nil)
	res := sess.enqueueCommandMutation(func(ctx *MutationContext) commandpkg.Result {
		initRes, err := ctx.ensureInitialWindowLocked(s, cols, rows, nil)
		if err != nil {
			return commandpkg.Result{Err: err}
		}
		buildDone = initRes.buildDone
		if !initRes.layoutChanged {
			return commandpkg.Result{}
		}
		return commandpkg.Result{BroadcastLayout: true}
	})
	if res.Err != nil {
		return res.Err
	}
	if buildDone != nil {
		if err := <-buildDone; err != nil {
			return err
		}
	}
	return nil
}
