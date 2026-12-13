package client

import (
	"fmt"
	"strings"

	"github.com/muesli/termenv"
	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
	"github.com/weill-labs/amux/internal/render"
)

type rendererSnapshot struct {
	paneInfo       map[uint32]proto.PaneSnapshot
	paneOrder      []uint32
	layout         *mux.LayoutCell
	visiblePaneIDs map[uint32]struct{}
	activePaneID   uint32
	zoomedPaneID   uint32
	leadPaneID     uint32
	sessionName    string
	capabilities   proto.ClientCapabilities
	width          int
	height         int
	windows        []proto.WindowSnapshot
	activeWinID    uint32
	scrollback     proto.ScrollbackLimit
	colorProfile   termenv.Profile
	iconSet        render.IconSet
	statusStyle    string
	paneCaptures   map[uint32]paneRenderSnapshot
	// ptySizes is each pane's size on the server, from the last layout.
	ptySizes map[uint32]paneSize
}

// paneSize is a pane's content size: its PTY's columns and rows.
type paneSize struct{ w, h int }

// ptyPaneSizes records each pane's size on the server: the size of its PTY,
// which the program in it writes for. The server sizes the session to its
// latest active client, so another client may draw the layout rescaled to
// its own window, but its emulators must keep these sizes. Output replayed
// at any other size wraps and scrolls differently than it did on the
// server, and the client's copy of the pane drifts from the server's.
func ptyPaneSizes(snap *proto.LayoutSnapshot) map[uint32]paneSize {
	sizes := make(map[uint32]paneSize)
	add := func(root proto.CellSnapshot, zoomedPaneID uint32) {
		var walk func(cs proto.CellSnapshot)
		walk = func(cs proto.CellSnapshot) {
			if cs.IsLeaf {
				sizes[cs.PaneID] = paneSize{w: cs.W, h: mux.PaneContentHeight(cs.H)}
				return
			}
			for _, child := range cs.Children {
				walk(child)
			}
		}
		walk(root)
		// A zoomed pane fills its window.
		if zoomedPaneID != 0 {
			sizes[zoomedPaneID] = paneSize{w: root.W, h: mux.PaneContentHeight(root.H)}
		}
	}
	if len(snap.Windows) == 0 {
		add(snap.Root, snap.ZoomedPaneID)
		return sizes
	}
	for _, ws := range snap.Windows {
		add(ws.Root, ws.ZoomedPaneID)
	}
	return sizes
}

func newRendererSnapshot(width, height int, scrollback proto.ScrollbackLimit) *rendererSnapshot {
	return &rendererSnapshot{
		paneInfo:     make(map[uint32]proto.PaneSnapshot),
		width:        width,
		height:       height,
		scrollback:   scrollback,
		colorProfile: termenv.TrueColor,
		iconSet:      render.DefaultIconSet(),
		paneCaptures: make(map[uint32]paneRenderSnapshot),
	}
}

func (s *rendererSnapshot) layoutFingerprint() string {
	if s.layout == nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d,%d,%d;", s.width, s.height, s.zoomedPaneID)
	s.layout.Walk(func(cell *mux.LayoutCell) {
		fmt.Fprintf(&b, "%d:%d,%d,%d,%d;", cell.CellPaneID(), cell.X, cell.Y, cell.W, cell.H)
	})
	return b.String()
}

func (s *rendererSnapshot) captureRoot(layoutHeight int) (*mux.LayoutCell, uint32) {
	root := s.layout
	if s.zoomedPaneID != 0 {
		root = mux.NewLeafByID(s.zoomedPaneID, 0, 0, s.width, layoutHeight)
	}
	return root, s.activePaneID
}

func (s *rendererSnapshot) visibleLayout(layoutHeight int) *mux.LayoutCell {
	if s.layout == nil {
		return nil
	}
	if s.zoomedPaneID != 0 {
		return mux.NewLeafByID(s.zoomedPaneID, 0, 0, s.width, layoutHeight)
	}
	return s.layout
}

func (s *rendererSnapshot) paneVisible(paneID uint32) bool {
	if paneID == 0 {
		return false
	}
	_, ok := s.visiblePaneIDs[paneID]
	return ok
}

func (s *rendererSnapshot) paneInActiveLayout(paneID uint32) bool {
	return s.layout != nil && s.layout.FindByPaneID(paneID) != nil
}

func (s *rendererSnapshot) visiblePaneSet(layoutHeight int) map[uint32]struct{} {
	root := s.visibleLayout(layoutHeight)
	if root == nil {
		return nil
	}
	visible := make(map[uint32]struct{})
	root.Walk(func(cell *mux.LayoutCell) {
		if paneID := cell.CellPaneID(); paneID != 0 {
			visible[paneID] = struct{}{}
		}
	})
	return visible
}

// paneCellContentHeight is the number of content rows paneID's cell has in
// this client's layout, which can differ from its emulator's height.
func (s *rendererSnapshot) paneCellContentHeight(paneID uint32) (int, bool) {
	if paneID != 0 && paneID == s.zoomedPaneID {
		return mux.PaneContentHeight(s.height - render.GlobalBarHeight), true
	}
	if s.layout == nil {
		return 0, false
	}
	cell := s.layout.FindByPaneID(paneID)
	if cell == nil {
		return 0, false
	}
	return mux.PaneContentHeight(cell.H), true
}

func (s *rendererSnapshot) paneDimensions(paneID uint32) (int, int, bool) {
	if size, ok := s.ptySizes[paneID]; ok && size.w > 0 && size.h > 0 {
		return size.w, size.h, true
	}
	if s.layout != nil {
		if cell := s.layout.FindByPaneID(paneID); cell != nil {
			return cell.W, mux.PaneContentHeight(cell.H), true
		}
	}
	for _, ws := range s.windows {
		if cell := proto.FindCellInSnapshot(ws.Root, paneID); cell != nil {
			return cell.W, mux.PaneContentHeight(cell.H), true
		}
	}
	layoutHeight := s.height - render.GlobalBarHeight
	if s.width <= 0 || layoutHeight <= 0 {
		return 0, 0, false
	}
	return s.width, mux.PaneContentHeight(layoutHeight), true
}

func cloneWindowSnapshots(src []proto.WindowSnapshot) []proto.WindowSnapshot {
	return append([]proto.WindowSnapshot(nil), src...)
}

func clonePaneRenderSnapshots(src map[uint32]paneRenderSnapshot) map[uint32]paneRenderSnapshot {
	if len(src) == 0 {
		return make(map[uint32]paneRenderSnapshot)
	}
	dst := make(map[uint32]paneRenderSnapshot, len(src))
	// paneRenderSnapshot values are shallow-copied here. Their screen and
	// scrollback slices are immutable after capturePaneRenderSnapshot returns, so
	// sharing backing arrays across snapshot generations is intentional.
	for paneID, snap := range src {
		dst[paneID] = snap
	}
	return dst
}

func prunePaneRenderSnapshots(src map[uint32]paneRenderSnapshot, panes map[uint32]proto.PaneSnapshot) map[uint32]paneRenderSnapshot {
	dst := make(map[uint32]paneRenderSnapshot, len(src))
	for paneID, snap := range src {
		if _, ok := panes[paneID]; ok {
			dst[paneID] = snap
		}
	}
	return dst
}

func prunePaneRenderSnapshotStates(src map[uint32]paneRenderSnapshotState, panes map[uint32]proto.PaneSnapshot) map[uint32]paneRenderSnapshotState {
	dst := make(map[uint32]paneRenderSnapshotState, len(src))
	for paneID, snap := range src {
		if _, ok := panes[paneID]; ok {
			dst[paneID] = snap
		}
	}
	return dst
}

type rendererCommand struct {
	run  func(*rendererActorState)
	done chan struct{}
}

type rendererActorState struct {
	snapshot          *rendererSnapshot
	emulators         map[uint32]mux.TerminalEmulator
	paneCaptureStates map[uint32]paneRenderSnapshotState
	pendingPaneOutput map[uint32]*paneOutputBuffer
	// pendingHistoryPages joins the pieces of a pane's packed history
	// until the last one arrives.
	pendingHistoryPages map[uint32][]byte
	compositor          *render.Compositor
}

// paneOutputBuffer keeps raw PTY bytes for hidden panes until a visible or
// capture path needs emulator state. This intentionally trades CPU for memory;
// hidden-pane buffers are uncapped for now and can grow with hidden output.
// replayWidth/replayHeight capture the pane size the hidden shell was still
// using when buffering started so a cold emulator can replay at the source
// width before the normal visible-pane resize path catches up.
type paneOutputBuffer struct {
	chunks       [][]byte
	replayWidth  int
	replayHeight int
}

func (b *paneOutputBuffer) appendChunk(data []byte) {
	if len(data) == 0 {
		return
	}
	b.chunks = append(b.chunks, append([]byte(nil), data...))
}

func (b *paneOutputBuffer) empty() bool {
	return len(b.chunks) == 0
}

func (b *paneOutputBuffer) setReplayDimensions(width, height int) {
	if width <= 0 || height <= 0 || (b.replayWidth > 0 && b.replayHeight > 0) {
		return
	}
	b.replayWidth = width
	b.replayHeight = height
}

func (b *paneOutputBuffer) replayDimensions() (int, int, bool) {
	if b.replayWidth <= 0 || b.replayHeight <= 0 {
		return 0, 0, false
	}
	return b.replayWidth, b.replayHeight, true
}

func (b *paneOutputBuffer) flush(emu mux.TerminalEmulator) {
	for _, chunk := range b.chunks {
		_, _ = emu.Write(chunk)
	}
	b.chunks = nil
}

func (st *rendererActorState) bufferPaneOutput(paneID uint32, data []byte) {
	if paneID == 0 || len(data) == 0 {
		return
	}
	buf := st.pendingPaneOutput[paneID]
	if buf == nil {
		buf = &paneOutputBuffer{}
		st.pendingPaneOutput[paneID] = buf
	}
	if width, height, ok := st.snapshot.paneDimensions(paneID); ok {
		buf.setReplayDimensions(width, height)
	}
	buf.appendChunk(data)
}

// paneEmulatorDimensions returns the size a cold emulator should use before any
// buffered replay runs. Hidden panes prefer the buffered source dimensions so
// VT replay matches the shell's original cursor math; once visible, the normal
// resize path updates the emulator to the current layout dimensions.
func (st *rendererActorState) paneEmulatorDimensions(snap *rendererSnapshot, paneID uint32) (int, int, bool) {
	if buf := st.pendingPaneOutput[paneID]; buf != nil {
		if width, height, ok := buf.replayDimensions(); ok {
			return width, height, true
		}
	}
	return snap.paneDimensions(paneID)
}

func (st *rendererActorState) ensurePaneEmulator(paneID uint32) mux.TerminalEmulator {
	if paneID == 0 {
		return nil
	}
	if emu := st.emulators[paneID]; emu != nil {
		return emu
	}
	if _, ok := st.snapshot.paneInfo[paneID]; !ok {
		return nil
	}
	width, height, ok := st.paneEmulatorDimensions(st.snapshot, paneID)
	if !ok {
		return nil
	}
	emu := mux.NewVTEmulatorWithDrainAndScrollbackLimit(width, height, st.snapshot.scrollback)
	st.emulators[paneID] = emu
	return emu
}

func (st *rendererActorState) warmPaneOutput(paneID uint32, emulators map[uint32]mux.TerminalEmulator) {
	if paneID == 0 {
		return
	}
	buf := st.pendingPaneOutput[paneID]
	if buf == nil || buf.empty() {
		return
	}
	emu := emulators[paneID]
	if emu == nil {
		delete(st.pendingPaneOutput, paneID)
		return
	}
	buf.flush(emu)
	delete(st.pendingPaneOutput, paneID)
}

func (st *rendererActorState) warmVisiblePanes(snap *rendererSnapshot, emulators map[uint32]mux.TerminalEmulator) {
	for paneID := range snap.visiblePaneIDs {
		st.warmPaneOutput(paneID, emulators)
	}
}

func (st *rendererActorState) refreshPaneCaptures(snap *rendererSnapshot, emulators map[uint32]mux.TerminalEmulator) {
	captures := prunePaneRenderSnapshots(snap.paneCaptures, snap.paneInfo)
	captureStates := prunePaneRenderSnapshotStates(st.paneCaptureStates, snap.paneInfo)
	for paneID, emu := range emulators {
		if _, ok := snap.paneInfo[paneID]; !ok || emu == nil {
			continue
		}
		capture, state, _ := capturePaneRenderSnapshot(emu, captureStates[paneID])
		captures[paneID] = capture
		captureStates[paneID] = state
	}
	st.paneCaptureStates = captureStates
	snap.paneCaptures = captures
}

func (r *Renderer) publishPaneCapture(st *rendererActorState, paneID uint32) bool {
	changed := r.publishPaneCaptures(st, map[uint32]struct{}{paneID: {}})
	return changed[paneID]
}

func (r *Renderer) publishPaneCaptures(st *rendererActorState, paneIDs map[uint32]struct{}) map[uint32]bool {
	screenChanged := make(map[uint32]bool)
	if len(paneIDs) == 0 {
		return screenChanged
	}

	next := *st.snapshot
	next.paneCaptures = clonePaneRenderSnapshots(st.snapshot.paneCaptures)
	published := false
	for paneID := range paneIDs {
		emu := st.emulators[paneID]
		if emu == nil {
			continue
		}
		capture, state, changed := capturePaneRenderSnapshot(emu, st.paneCaptureStates[paneID])
		next.paneCaptures[paneID] = capture
		st.paneCaptureStates[paneID] = state
		screenChanged[paneID] = changed
		published = true
	}
	if !published {
		return screenChanged
	}
	st.snapshot = &next
	r.publishSnapshot(&next)
	return screenChanged
}

func (r *Renderer) loadSnapshot() *rendererSnapshot {
	return r.state.Load()
}

func (r *Renderer) publishSnapshot(snap *rendererSnapshot) {
	r.state.Store(snap)
}

func (r *Renderer) withActor(run func(*rendererActorState)) {
	done := make(chan struct{})
	r.commands <- rendererCommand{run: run, done: done}
	<-done
}

func (r *Renderer) actorLoop(initial *rendererSnapshot, compositor *render.Compositor) {
	state := &rendererActorState{
		snapshot:          initial,
		emulators:         make(map[uint32]mux.TerminalEmulator),
		paneCaptureStates: make(map[uint32]paneRenderSnapshotState),
		pendingPaneOutput: make(map[uint32]*paneOutputBuffer),
		compositor:        compositor,
	}
	for cmd := range r.commands {
		cmd.run(state)
		close(cmd.done)
	}
}

func withRendererActorValue[T any](r *Renderer, run func(*rendererActorState) T) T {
	done := make(chan struct{})
	value := *new(T)
	r.commands <- rendererCommand{
		run: func(st *rendererActorState) {
			value = run(st)
		},
		done: done,
	}
	<-done
	return value
}
