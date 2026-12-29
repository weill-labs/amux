package server

import (
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	commandpkg "github.com/weill-labs/amux/internal/server/commands"

	"github.com/weill-labs/amux/internal/config"
	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
)

func TestHandleAttachFlushesQueuedPaneOutputAfterBootstrap(t *testing.T) {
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
	pane.FeedOutput([]byte("line-1\r\nline-2\r\nline-3"))

	peerConn, replay, paused, release, done := startPausedAttach(t, srv, sess, 80, 4)
	defer closeAttach(t, peerConn, release, done)

	readInitialAttachReplay(t, peerConn, replay)
	waitForPause(t, paused)

	outputCh, unsubscribe := subscribeAttachTestPaneOutput(sess, pane.ID)
	defer unsubscribe()

	pane.FeedOutput([]byte("\r\nline-4\r\nline-5"))
	waitForSignal(t, outputCh, "queued pane output")

	want := waitForPaneSnapshotContent(t, pane, "line-5")

	release()
	drainAttachMessages(t, peerConn, replay, 1)

	assertAttachReplayPaneMatchesSnapshot(t, replay, pane.ID, want)
}

func TestHandleAttachAppliesQueuedLayoutAfterConcurrentSplit(t *testing.T) {
	t.Parallel()

	srv, sess, cleanup := newCommandTestSession(t)
	defer cleanup()

	pane1 := newAttachTestPane(sess, 1, "pane-1", 80, 2)

	w := mux.NewWindow(pane1, 80, 3)
	w.ID = 1
	w.Name = "window-1"
	if err := setAttachTestLayout(sess, []*mux.Window{w}, w.ID, []*mux.Pane{pane1}); err != nil {
		t.Fatalf("setAttachTestLayout: %v", err)
	}
	pane1.FeedOutput([]byte("before-1\r\nbefore-2\r\nbefore-3"))

	peerConn, replay, paused, release, done := startPausedAttach(t, srv, sess, 80, 4)
	defer closeAttach(t, peerConn, release, done)

	readInitialAttachReplay(t, peerConn, replay)
	waitForPause(t, paused)

	pane2 := newAttachTestPane(sess, 2, "pane-2", 80, 2)
	if err := queueAttachTestSplit(sess, pane2, mux.SplitVertical, false); err != nil {
		t.Fatalf("queueAttachTestSplit: %v", err)
	}

	pane1Ch, unsubscribePane1 := subscribeAttachTestPaneOutput(sess, pane1.ID)
	defer unsubscribePane1()
	pane2Ch, unsubscribePane2 := subscribeAttachTestPaneOutput(sess, pane2.ID)
	defer unsubscribePane2()

	pane1.FeedOutput([]byte("\r\nsplit-pane-1"))
	pane2.FeedOutput([]byte("split-pane-2"))
	waitForSignal(t, pane1Ch, "pane-1 queued output")
	waitForSignal(t, pane2Ch, "pane-2 queued output")

	wantLayout, err := snapshotAttachTestLayout(sess)
	if err != nil {
		t.Fatalf("snapshotAttachTestLayout: %v", err)
	}
	wantPane1 := waitForPaneSnapshotContent(t, pane1, "split-pane-1")
	wantPane2 := waitForPaneSnapshotContent(t, pane2, "split-pane-2")

	release()
	drainAttachMessages(t, peerConn, replay, 2)

	assertAttachReplayLayoutMatchesSnapshot(t, replay, wantLayout)
	assertAttachReplayPaneMatchesSnapshot(t, replay, pane1.ID, wantPane1)
	assertAttachReplayPaneMatchesSnapshot(t, replay, pane2.ID, wantPane2)
}

func TestHandleAttachPreservesAltScreenAndHiddenCursorInBootstrap(t *testing.T) {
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
	pane.FeedOutput([]byte("\x1b[?25l\x1b[?1049hgh-dash"))

	want := pane.CaptureSnapshot()
	if !want.CursorHidden {
		t.Fatal("expected source snapshot cursor to be hidden")
	}
	if !want.Terminal.AltScreen {
		t.Fatal("expected source snapshot terminal to be in alt screen")
	}

	peerConn, replay, paused, release, done := startPausedAttach(t, srv, sess, 80, 4)
	defer closeAttach(t, peerConn, release, done)

	readInitialAttachReplay(t, peerConn, replay)
	waitForPause(t, paused)
	release()

	assertAttachReplayPaneMatchesSnapshot(t, replay, pane.ID, want)

	if got := replay.emulators[pane.ID].IsAltScreen(); got != want.Terminal.AltScreen {
		t.Fatalf("pane %d alt screen = %v, want %v", pane.ID, got, want.Terminal.AltScreen)
	}
}

func TestNonInteractiveAttachDoesNotCountForExitUnattached(t *testing.T) {
	t.Parallel()

	srv, sess, cleanup := newCommandTestSession(t)
	defer cleanup()

	srv.Env.ExitUnattached = true
	mustSessionQuery(t, sess, func(sess *Session) struct{} {
		sess.exitServer = srv
		return struct{}{}
	})

	pane := newAttachTestPane(sess, 1, "pane-1", 80, 2)
	w := mux.NewWindow(pane, 80, 3)
	w.ID = 1
	w.Name = "window-1"
	if err := setAttachTestLayout(sess, []*mux.Window{w}, w.ID, []*mux.Pane{pane}); err != nil {
		t.Fatalf("setAttachTestLayout: %v", err)
	}

	peerConn, replay, paused, release, done := startPausedAttachWithInteractivity(t, srv, sess, 80, 4, false)
	readInitialAttachReplay(t, peerConn, replay)
	waitForPause(t, paused)
	release()

	state := mustSessionQuery(t, sess, func(sess *Session) struct {
		hadClient   bool
		clientCount int
	} {
		return struct {
			hadClient   bool
			clientCount int
		}{
			hadClient:   sess.hadClient,
			clientCount: len(sess.ensureClientManager().clients),
		}
	})
	if state.hadClient {
		t.Fatal("non-interactive attach should not mark the session as having an interactive client")
	}
	if state.clientCount != 1 {
		t.Fatalf("client count after attach = %d, want 1", state.clientCount)
	}

	closeAttach(t, peerConn, release, done)

	stateAfterDetach := mustSessionQuery(t, sess, func(sess *Session) struct {
		hadClient    bool
		wantShutdown bool
		clientCount  int
	} {
		return struct {
			hadClient    bool
			wantShutdown bool
			clientCount  int
		}{
			hadClient:    sess.hadClient,
			wantShutdown: sess.wantShutdown,
			clientCount:  len(sess.ensureClientManager().clients),
		}
	})
	if stateAfterDetach.hadClient {
		t.Fatal("non-interactive detach should not leave the session marked as having an interactive client")
	}
	if stateAfterDetach.wantShutdown {
		t.Fatal("non-interactive detach should not trigger exit-unattached shutdown")
	}
	if stateAfterDetach.clientCount != 0 {
		t.Fatalf("client count after detach = %d, want 0", stateAfterDetach.clientCount)
	}
}

func startPausedAttach(t *testing.T, srv *Server, sess *Session, cols, rows int) (net.Conn, *attachReplayState, <-chan struct{}, func(), <-chan struct{}) {
	return startPausedAttachWithInteractivity(t, srv, sess, cols, rows, true)
}

func startPausedAttachWithInteractivity(t *testing.T, srv *Server, sess *Session, cols, rows int, interactive bool) (net.Conn, *attachReplayState, <-chan struct{}, func(), <-chan struct{}) {
	t.Helper()

	serverConn, peerConn := net.Pipe()
	paused := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	done := make(chan struct{})

	srv.attachBootstrapHook = func() {
		close(paused)
		<-release
	}

	go func() {
		defer close(done)
		mode := proto.AttachModeInteractive
		if !interactive {
			mode = proto.AttachModeNonInteractive
		}
		srv.handleAttach(newClientConn(serverConn), &proto.Message{
			Type:       proto.MsgTypeAttach,
			Session:    sess.Name,
			Cols:       cols,
			Rows:       rows,
			AttachMode: mode,
		})
	}()

	return peerConn, newAttachReplayState(), paused, func() {
		releaseOnce.Do(func() { close(release) })
	}, done
}

func closeAttach(t *testing.T, peerConn net.Conn, release func(), done <-chan struct{}) {
	t.Helper()

	release()
	if peerConn != nil {
		_ = writeMsgOnConn(peerConn, &proto.Message{Type: proto.MsgTypeDetach})
		_ = peerConn.Close()
	}

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("handleAttach did not exit")
	}
}

func readInitialAttachReplay(t *testing.T, conn net.Conn, replay *attachReplayState) *proto.LayoutSnapshot {
	t.Helper()

	var layout *proto.LayoutSnapshot
	for layout == nil {
		msg := readMsgWithTimeout(t, conn)
		if msg.Type != proto.MsgTypeLayout {
			continue
		}
		layout = msg.Layout
		replay.HandleLayout(layout)
	}

	replayed := 0
	for replayed < len(layout.Panes) {
		msg := readMsgWithTimeout(t, conn)
		switch msg.Type {
		case proto.MsgTypePaneHistory:
			replay.HandlePaneHistory(msg.PaneID, msg.History)
		case proto.MsgTypePaneOutput:
			replay.HandlePaneOutput(msg.PaneID, msg.PaneData)
			replayed++
		default:
			t.Fatalf("unexpected bootstrap message: %+v", msg)
		}
	}

	return layout
}

func drainAttachMessages(t *testing.T, conn net.Conn, replay *attachReplayState, wantLayouts int) {
	t.Helper()

	layouts := 0
	for layouts < wantLayouts {
		msg := readMsgWithTimeout(t, conn)
		switch msg.Type {
		case proto.MsgTypeLayout:
			replay.HandleLayout(msg.Layout)
			layouts++
		case proto.MsgTypePaneHistory:
			replay.HandlePaneHistory(msg.PaneID, msg.History)
		case proto.MsgTypePaneOutput:
			replay.HandlePaneOutput(msg.PaneID, msg.PaneData)
		default:
			t.Fatalf("unexpected post-bootstrap message: %+v", msg)
		}
	}
}

func assertAttachReplayLayoutMatchesSnapshot(t *testing.T, replay *attachReplayState, want *proto.LayoutSnapshot) {
	t.Helper()

	if replay.layout == nil {
		t.Fatal("missing replayed layout")
	}

	got := replay.layout
	if got, wantCount := len(got.Panes), len(want.Panes); got != wantCount {
		t.Fatalf("layout pane count = %d, want %d", got, wantCount)
	}

	for _, pane := range want.Panes {
		gotCell := proto.FindCellInSnapshot(got.Root, pane.ID)
		if gotCell == nil {
			t.Fatalf("pane %d missing from replayed layout", pane.ID)
		}
		wantCell := proto.FindCellInSnapshot(want.Root, pane.ID)
		if wantCell == nil {
			t.Fatalf("pane %d missing from expected layout", pane.ID)
		}
		if got, wantPos := gotCell.X, wantCell.X; got != wantPos {
			t.Fatalf("pane %d x = %d, want %d", pane.ID, got, wantPos)
		}
		if got, wantPos := gotCell.Y, wantCell.Y; got != wantPos {
			t.Fatalf("pane %d y = %d, want %d", pane.ID, got, wantPos)
		}
		if got, wantPos := gotCell.W, wantCell.W; got != wantPos {
			t.Fatalf("pane %d width = %d, want %d", pane.ID, got, wantPos)
		}
		if got, wantPos := gotCell.H, wantCell.H; got != wantPos {
			t.Fatalf("pane %d height = %d, want %d", pane.ID, got, wantPos)
		}
	}
}

func assertAttachReplayPaneMatchesSnapshot(t *testing.T, replay *attachReplayState, paneID uint32, want proto.CaptureSnapshot) {
	t.Helper()

	emu := replay.emulators[paneID]
	if emu == nil {
		t.Fatalf("missing replay emulator for pane %d", paneID)
	}

	content := mux.EmulatorContentLines(emu)
	if len(content) != len(want.Content) {
		t.Fatalf("pane %d content rows = %d, want %d", paneID, len(content), len(want.Content))
	}
	for i, wantLine := range want.Content {
		if got := content[i]; got != wantLine {
			t.Fatalf("pane %d content[%d] = %q, want %q", paneID, i, got, wantLine)
		}
	}

	col, row := emu.CursorPosition()
	hidden := emu.CursorHidden()
	if col != want.CursorCol || row != want.CursorRow || hidden != want.CursorHidden {
		t.Fatalf("pane %d cursor = col=%d row=%d hidden=%v, want col=%d row=%d hidden=%v", paneID, col, row, hidden, want.CursorCol, want.CursorRow, want.CursorHidden)
	}

	lines := replay.lines(paneID)
	wantLines := append([]string(nil), want.History...)
	wantLines = append(wantLines, want.Content...)
	if got, wantTotal := len(lines), len(wantLines); got != wantTotal {
		t.Fatalf("pane %d total lines = %d, want %d", paneID, got, wantTotal)
	}
	for i, wantLine := range wantLines {
		if got := lines[i]; got != wantLine {
			t.Fatalf("pane %d line %d = %q, want %q", paneID, i, got, wantLine)
		}
	}
}

func waitForPause(t *testing.T, paused <-chan struct{}) {
	t.Helper()
	waitForSignal(t, paused, "bootstrap pause")
}

func waitForSignal(t *testing.T, ch <-chan struct{}, label string) {
	t.Helper()
	if ch == nil {
		t.Fatalf("missing channel for %s", label)
	}
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatalf("timeout waiting for %s", label)
	}
}

func waitForPaneSnapshotContent(t *testing.T, pane *mux.Pane, substr string) proto.CaptureSnapshot {
	t.Helper()

	deadline := time.Now().Add(time.Second)
	var snap proto.CaptureSnapshot
	for time.Now().Before(deadline) {
		snap = pane.CaptureSnapshot()
		lines := append(append([]string(nil), snap.History...), snap.Content...)
		if strings.Contains(strings.Join(lines, "\n"), substr) {
			return snap
		}
		time.Sleep(time.Millisecond)
	}

	t.Fatalf("timeout waiting for pane %d snapshot to contain %q; content=%q history=%q", pane.ID, substr, snap.Content, snap.History)
	return proto.CaptureSnapshot{}
}

func newAttachTestPane(sess *Session, id uint32, name string, cols, rows int) *mux.Pane {
	return newFakePane(id, mux.PaneMeta{
		Name:  name,
		Host:  mux.DefaultHost,
		Color: config.AccentColor(id - 1),
	}, cols, rows, sess.paneOutputCallback(), sess.paneExitCallback(), func(data []byte) (int, error) {
		return len(data), nil
	})
}

func setAttachTestLayout(sess *Session, windows []*mux.Window, activeWindowID uint32, panes []*mux.Pane) error {
	_, err := enqueueSessionQueryOnState(sess.context(), sess, func(sess *Session) (struct{}, error) {
		sess.Windows = windows
		sess.ActiveWindowID = activeWindowID
		sess.Panes = panes
		return struct{}{}, nil
	})
	return err
}

func subscribeAttachTestPaneOutput(sess *Session, paneID uint32) (chan struct{}, func()) {
	ch := sess.enqueuePaneOutputSubscribe(sess.context(), paneID)
	cleanup := func() {}
	if ch != nil {
		cleanup = func() {
			sess.enqueuePaneOutputUnsubscribe(paneID, ch)
		}
	}
	return ch, cleanup
}

func queueAttachTestSplit(sess *Session, pane *mux.Pane, dir mux.SplitDir, rootLevel bool) error {
	res := sess.enqueueCommandMutation(func(sess *MutationContext) commandpkg.Result {
		if err := sess.insertPreparedPaneIntoActiveWindow(pane, dir, rootLevel, false); err != nil {
			return commandpkg.Result{Err: err}
		}
		return commandpkg.Result{BroadcastLayout: true}
	})
	if res.Err != nil {
		return res.Err
	}
	return nil
}

func snapshotAttachTestLayout(sess *Session) (*proto.LayoutSnapshot, error) {
	return enqueueSessionQueryOnState(sess.context(), sess, func(sess *Session) (*proto.LayoutSnapshot, error) {
		idleSnap := sess.snapshotIdleState()
		return sess.snapshotLayout(idleSnap), nil
	})
}

type attachReplayState struct {
	layout    *proto.LayoutSnapshot
	emulators map[uint32]mux.TerminalEmulator
	histories map[uint32][]string
}

func newAttachReplayState() *attachReplayState {
	return &attachReplayState{
		emulators: make(map[uint32]mux.TerminalEmulator),
		histories: make(map[uint32][]string),
	}
}

func (r *attachReplayState) HandleLayout(layout *proto.LayoutSnapshot) {
	r.layout = layout

	allPanes := layout.Panes
	activeRoot := layout.Root
	if len(layout.Windows) > 0 {
		allPanes = nil
		for _, ws := range layout.Windows {
			allPanes = append(allPanes, ws.Panes...)
			if ws.ID == layout.ActiveWindowID {
				activeRoot = ws.Root
			}
		}
	}

	paneIDs := make(map[uint32]struct{}, len(allPanes))
	for _, pane := range allPanes {
		paneIDs[pane.ID] = struct{}{}
		w, h := findPaneDimensions(layout, activeRoot, pane.ID)
		if emu, ok := r.emulators[pane.ID]; ok {
			emu.Resize(w, h)
			continue
		}
		r.emulators[pane.ID] = mux.NewVTEmulatorWithDrainAndScrollback(w, h, mux.DefaultScrollbackLines)
	}

	for paneID := range r.emulators {
		if _, ok := paneIDs[paneID]; ok {
			continue
		}
		delete(r.emulators, paneID)
		delete(r.histories, paneID)
	}
}

func (r *attachReplayState) HandlePaneHistory(paneID uint32, history []string) {
	r.histories[paneID] = append(r.histories[paneID], history...)
}

func (r *attachReplayState) HandlePaneOutput(paneID uint32, data []byte) {
	emu := r.emulators[paneID]
	if emu == nil {
		panic("pane output before layout for attach replay")
	}
	if _, err := emu.Write(data); err != nil {
		panic(err)
	}
}

func (r *attachReplayState) lines(paneID uint32) []string {
	lines := append([]string(nil), r.histories[paneID]...)
	lines = append(lines, mux.EmulatorScrollbackLines(r.emulators[paneID])...)
	lines = append(lines, mux.EmulatorContentLines(r.emulators[paneID])...)
	return lines
}

// findPaneDimensions returns the width and content height for a pane,
// searching activeRoot first, then all windows in the snapshot. Falls back to
// the full snapshot dimensions if the pane is not found.
func findPaneDimensions(snap *proto.LayoutSnapshot, activeRoot proto.CellSnapshot, paneID uint32) (int, int) {
	if cell := proto.FindCellInSnapshot(activeRoot, paneID); cell != nil {
		return cell.W, mux.PaneContentHeight(cell.H)
	}
	for _, ws := range snap.Windows {
		if cell := proto.FindCellInSnapshot(ws.Root, paneID); cell != nil {
			return cell.W, mux.PaneContentHeight(cell.H)
		}
	}
	return snap.Width, mux.PaneContentHeight(snap.Height)
}
