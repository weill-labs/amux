// Package client provides the shared client-side rendering logic.
// It maintains per-pane terminal emulators and produces capture output
// (plain text, color map, JSON). The live rendering path (copy mode,
// dirty tracking) stays in the main package.
package client

import (
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"

	uv "github.com/charmbracelet/ultraviolet"
	caputil "github.com/weill-labs/amux/internal/capture"
	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
	"github.com/weill-labs/amux/internal/render"
)

// Renderer manages client-side rendering state. It receives layout snapshots
// and raw pane output from the server, maintains local terminal emulators
// per pane, and uses the compositor to produce ANSI output.
type Renderer struct {
	state      atomic.Pointer[rendererSnapshot]
	commands   chan rendererCommand
	compositor *render.Compositor
	scrollback proto.ScrollbackLimit
	closeOnce  sync.Once
}

// NewWithScrollback creates a Renderer whose emulators keep at most
// scrollbackLines rows of history (DefaultScrollbackLines when <= 0) under
// the default byte limit.
func NewWithScrollback(width, height, scrollbackLines int) *Renderer {
	return NewWithScrollbackLimit(width, height, proto.ScrollbackLinesLimit(scrollbackLines))
}

// NewWithScrollbackLimit creates a Renderer whose emulators keep the history
// limit allows.
func NewWithScrollbackLimit(width, height int, limit proto.ScrollbackLimit) *Renderer {
	compositor := render.NewCompositor(width, height, "")
	r := &Renderer{
		commands:   make(chan rendererCommand),
		compositor: compositor,
		scrollback: limit,
	}
	initial := newRendererSnapshot(width, height, limit)
	r.state.Store(initial)
	go r.actorLoop(initial, compositor)
	return r
}

// Close shuts down the renderer actor loop and closes its pane emulators.
func (r *Renderer) Close() {
	r.closeOnce.Do(func() {
		r.withActor(func(st *rendererActorState) {
			for _, emu := range st.emulators {
				_ = emu.Close()
			}
		})
		close(r.commands)
	})
}

// HandleLayout processes a layout snapshot from the server. Creates/removes
// emulators as panes appear/disappear, rebuilds the local layout tree, and
// resizes emulators to match their cells. Returns true if the layout structure
// changed (panes moved/resized/added/removed), false for metadata-only updates
// like focus changes.
func (r *Renderer) HandleLayout(snap *proto.LayoutSnapshot) bool {
	return withRendererActorValue(r, func(st *rendererActorState) bool {
		prev := st.snapshot
		prevEmulators := st.emulators
		oldFP := prev.layoutFingerprint()

		next := &rendererSnapshot{
			paneInfo:       make(map[uint32]proto.PaneSnapshot),
			sessionName:    snap.SessionName,
			capabilities:   prev.capabilities,
			localLinkHosts: prev.localLinkHosts,
			activePaneID:   snap.ActivePaneID,
			zoomedPaneID:   snap.ZoomedPaneID,
			leadPaneID:     snap.LeadPaneID,
			width:          prev.width,
			height:         prev.height,
			activeWinID:    snap.ActiveWindowID,
			scrollback:     prev.scrollback,
			colorProfile:   prev.colorProfile,
			iconSet:        prev.iconSet,
			statusStyle:    prev.statusStyle,
			paneCaptures:   clonePaneRenderSnapshots(prev.paneCaptures),
			ptySizes:       ptyPaneSizes(snap),
		}

		allPanes := snap.Panes
		activeRoot := snap.Root
		if len(snap.Windows) > 0 {
			next.windows = append([]proto.WindowSnapshot(nil), snap.Windows...)
			allPanes = nil
			for _, ws := range snap.Windows {
				allPanes = append(allPanes, ws.Panes...)
				if ws.ID == snap.ActiveWindowID {
					activeRoot = ws.Root
					next.activePaneID = ws.ActivePaneID
				}
			}
		}
		next.paneOrder = make([]uint32, 0, len(allPanes))

		for _, ps := range allPanes {
			next.paneOrder = append(next.paneOrder, ps.ID)
			next.paneInfo[ps.ID] = ps
		}

		next.layout = mux.RebuildLayout(activeRoot)
		clientLayoutH := next.height - render.GlobalBarHeight
		if next.layout != nil && (snap.Width != next.width || snap.Height != clientLayoutH) {
			// Draw the layout rescaled to this client's window. Emulators
			// keep the panes' sizes on the server (ptySizes): content is
			// cropped or padded in its cell, never rewrapped.
			next.layout.ResizeAll(next.width, clientLayoutH)
		}
		next.visiblePaneIDs = next.visiblePaneSet(clientLayoutH)
		nextEmulators := make(map[uint32]mux.TerminalEmulator, len(prevEmulators)+len(next.visiblePaneIDs))
		for _, ps := range allPanes {
			if emu := prevEmulators[ps.ID]; emu != nil {
				nextEmulators[ps.ID] = emu
				continue
			}
			if !next.paneInActiveLayout(ps.ID) {
				continue
			}
			w, h, ok := st.paneEmulatorDimensions(next, ps.ID)
			if !ok {
				continue
			}
			nextEmulators[ps.ID] = mux.NewVTEmulatorWithDrainAndScrollbackLimit(w, h, next.scrollback)
		}

		// Close emulators for panes that no longer exist in the layout.
		// Each emulator has a drain goroutine that blocks on io.Pipe.Read;
		// without Close() the goroutine and pipe FDs leak.
		for id, emu := range prevEmulators {
			if _, exists := next.paneInfo[id]; exists {
				continue
			}
			delete(st.pendingPaneOutput, id)
			_ = emu.Close()
		}
		st.warmVisiblePanes(next, nextEmulators)
		r.resizeSnapshotEmulators(next, nextEmulators)
		st.refreshPaneCaptures(next, nextEmulators)

		st.compositor.SetSessionName(snap.SessionName)
		if len(snap.Windows) > 0 {
			st.compositor.SetWindows(windowInfoFromSnapshot(snap.Windows, snap.ActiveWindowID))
		} else {
			st.compositor.SetWindows(nil)
		}

		st.snapshot = next
		st.emulators = nextEmulators
		r.publishSnapshot(next)
		return next.layoutFingerprint() != oldFP
	})
}

// HandlePaneOutput feeds raw PTY data into a pane's local emulator when that
// pane is visible. Hidden panes buffer output and replay it lazily on demand.
func (r *Renderer) HandlePaneOutput(paneID uint32, data []byte) bool {
	return withRendererActorValue(r, func(st *rendererActorState) bool {
		if _, ok := st.snapshot.paneInfo[paneID]; !ok {
			return false
		}
		if !st.snapshot.paneVisible(paneID) {
			if emu := st.emulators[paneID]; emu != nil {
				st.warmPaneOutput(paneID, st.emulators)
				_, _ = emu.Write(data)
				r.publishPaneCapture(st, paneID)
				return false
			}
			st.bufferPaneOutput(paneID, data)
			return false
		}
		emu := st.ensurePaneEmulator(paneID)
		if emu == nil {
			return false
		}
		st.warmPaneOutput(paneID, st.emulators)
		_, _ = emu.Write(data)
		r.publishPaneCapture(st, paneID)
		return true
	})
}

type paneOutputRenderInfo struct {
	paneVisible   bool
	screenChanged bool
	cursorChanged bool
	scrollbackLen int
	hasScrollback bool
	// scrollbackCleared reports that the emulator erased its scrollback
	// (ED 3, RIS) while applying this output.
	scrollbackCleared bool
	// rowsPushed is how many rows this output scrolled off the top of a
	// visible pane: streaming output scrolls, a keystroke's echo seldom does.
	rowsPushed uint64
}

type paneOutputBatchItem struct {
	paneID      uint32
	data        []byte
	trackCursor bool
}

type terminalCursorState struct {
	col    int
	row    int
	hidden bool
}

func captureTerminalCursorState(emu mux.TerminalEmulator) terminalCursorState {
	col, row := emu.CursorPosition()
	return terminalCursorState{
		col:    col,
		row:    row,
		hidden: emu.CursorHidden(),
	}
}

func (r *Renderer) HandlePaneOutputInfo(paneID uint32, data []byte, trackCursor bool) paneOutputRenderInfo {
	infos := r.HandlePaneOutputBatchInfo([]paneOutputBatchItem{{
		paneID:      paneID,
		data:        data,
		trackCursor: trackCursor,
	}})
	return infos[paneID]
}

func (r *Renderer) HandlePaneOutputBatchInfo(items []paneOutputBatchItem) map[uint32]paneOutputRenderInfo {
	return withRendererActorValue(r, func(st *rendererActorState) map[uint32]paneOutputRenderInfo {
		return r.handlePaneOutputBatchInfo(st, items)
	})
}

func (r *Renderer) handlePaneOutputBatchInfo(st *rendererActorState, items []paneOutputBatchItem) map[uint32]paneOutputRenderInfo {
	infos := make(map[uint32]paneOutputRenderInfo)
	if len(items) == 0 {
		return infos
	}

	cursorBefore := make(map[uint32]terminalCursorState)
	trackedCursorPanes := make(map[uint32]struct{})
	dirtyCapturePanes := make(map[uint32]struct{})
	for _, item := range items {
		paneID := item.paneID
		if _, ok := st.snapshot.paneInfo[paneID]; !ok {
			continue
		}
		if !st.snapshot.paneVisible(paneID) {
			if emu := st.emulators[paneID]; emu != nil {
				st.warmPaneOutput(paneID, st.emulators)
				clearsBefore := emu.ScrollbackClears()
				_, _ = emu.Write(item.data)
				info := infos[paneID]
				info.scrollbackLen = emu.ScrollbackLen()
				info.hasScrollback = true
				info.scrollbackCleared = info.scrollbackCleared || emu.ScrollbackClears() != clearsBefore
				infos[paneID] = info
				dirtyCapturePanes[paneID] = struct{}{}
				continue
			}
			st.bufferPaneOutput(paneID, item.data)
			continue
		}

		emu := st.ensurePaneEmulator(paneID)
		if emu == nil {
			continue
		}
		st.warmPaneOutput(paneID, st.emulators)
		if item.trackCursor {
			if _, ok := cursorBefore[paneID]; !ok {
				cursorBefore[paneID] = captureTerminalCursorState(emu)
			}
			trackedCursorPanes[paneID] = struct{}{}
		}

		clearsBefore := emu.ScrollbackClears()
		pushedBefore := emu.ScrollbackPushed()
		_, _ = emu.Write(item.data)
		info := infos[paneID]
		info.paneVisible = true
		info.rowsPushed += emu.ScrollbackPushed() - pushedBefore
		info.scrollbackLen = emu.ScrollbackLen()
		info.hasScrollback = true
		info.scrollbackCleared = info.scrollbackCleared || emu.ScrollbackClears() != clearsBefore
		infos[paneID] = info
		dirtyCapturePanes[paneID] = struct{}{}
	}

	for paneID, changed := range r.publishPaneCaptures(st, dirtyCapturePanes) {
		info := infos[paneID]
		info.screenChanged = info.screenChanged || changed
		infos[paneID] = info
	}
	for paneID := range trackedCursorPanes {
		emu := st.emulators[paneID]
		if emu == nil {
			continue
		}
		info := infos[paneID]
		info.cursorChanged = cursorBefore[paneID] != captureTerminalCursorState(emu)
		infos[paneID] = info
	}
	return infos
}

// Resize updates the client's terminal dimensions.
func (r *Renderer) Resize(width, height int) {
	r.withActor(func(st *rendererActorState) {
		prev := st.snapshot
		next := *prev
		next.width = width
		next.height = height
		if prev.layout != nil {
			next.layout = mux.CloneLayout(prev.layout)
			layoutH := height - render.GlobalBarHeight
			next.layout.ResizeAll(width, layoutH)
			next.visiblePaneIDs = next.visiblePaneSet(layoutH)
		} else {
			next.visiblePaneIDs = nil
		}
		st.compositor.Resize(width, height)
		r.resizeSnapshotEmulators(&next, st.emulators)
		st.refreshPaneCaptures(&next, st.emulators)
		st.snapshot = &next
		r.publishSnapshot(&next)
	})
}

// SetLocalLinkHosts stores the host names to drop from drawn file:// links.
func (r *Renderer) SetLocalLinkHosts(hosts []string) {
	r.withActor(func(st *rendererActorState) {
		next := *st.snapshot
		next.localLinkHosts = hosts
		st.snapshot = &next
		r.publishSnapshot(&next)
	})
}

// SetCapabilities stores the negotiated attach capabilities for this client.
func (r *Renderer) SetCapabilities(caps proto.ClientCapabilities) {
	r.withActor(func(st *rendererActorState) {
		next := *st.snapshot
		next.capabilities = caps
		st.snapshot = &next
		r.publishSnapshot(&next)
	})
}

// ClearPrevGrid forces a full repaint on the next RenderDiff call.
func (r *Renderer) ClearPrevGrid() {
	r.withActor(func(st *rendererActorState) {
		st.compositor.ClearPrevGrid()
	})
}

func (r *Renderer) RenderFullWithOverlayStats(paneLookup func(*rendererActorState, uint32) render.PaneData, overlay render.OverlayState, clearScreen ...bool) (string, render.RenderStats) {
	type result struct {
		out   string
		stats render.RenderStats
	}
	res := withRendererActorValue(r, func(st *rendererActorState) result {
		snap := st.snapshot
		if snap.layout == nil {
			return result{}
		}
		root, activePaneID := snap.captureRoot(st.compositor.LayoutHeight())
		out, stats := st.compositor.RenderFullWithOverlayStats(root, activePaneID, func(paneID uint32) render.PaneData {
			return paneLookup(st, paneID)
		}, overlay, clearScreen...)
		r.drainVisiblePaneScreenChanges(st, root)
		return result{out: out, stats: stats}
	})
	return res.out, res.stats
}

func (r *Renderer) RenderDiffWithOverlayDirtyStats(
	paneLookup func(*rendererActorState, uint32) render.PaneData,
	overlay render.OverlayState,
	dirtyPanes map[uint32]struct{},
	fullRedraw bool,
) (string, render.RenderStats) {
	type result struct {
		out   string
		stats render.RenderStats
	}
	res := withRendererActorValue(r, func(st *rendererActorState) result {
		snap := st.snapshot
		if snap.layout == nil {
			return result{}
		}
		root, activePaneID := snap.captureRoot(st.compositor.LayoutHeight())
		out, stats := st.compositor.RenderDiffWithOverlayDirtyStats(root, activePaneID, func(paneID uint32) render.PaneData {
			return paneLookup(st, paneID)
		}, overlay, dirtyPanes, fullRedraw)
		r.drainVisiblePaneScreenChanges(st, root)
		return result{out: out, stats: stats}
	})
	return res.out, res.stats
}

func (r *Renderer) drainVisiblePaneScreenChanges(st *rendererActorState, root *mux.LayoutCell) {
	if root == nil {
		return
	}
	root.Walk(func(cell *mux.LayoutCell) {
		paneID := cell.CellPaneID()
		if paneID == 0 {
			return
		}
		if emu := st.emulators[paneID]; emu != nil {
			emu.DrainScreenChanges()
		}
	})
}

// Capture renders the full composited screen from client-side emulators.
// If stripANSI is true, returns a plain-text grid preserving visual layout.
func (r *Renderer) Capture(stripANSI bool) string {
	snap := r.loadSnapshot()
	if snap.layout == nil {
		return ""
	}
	comp := snap.captureCompositor()
	root, activePaneID := snap.captureRoot(comp.LayoutHeight())
	raw := comp.RenderFullWithOverlay(root, activePaneID, snap.paneLookupFromCaptureSnapshot, render.OverlayState{}, false)
	if stripANSI {
		return render.MaterializeGrid(raw, snap.width, snap.height)
	}
	return raw
}

// CaptureDisplay returns what the diff renderer thinks the terminal displays.
// This reads the compositor's prevGrid rather than re-rendering via RenderFull,
// so a diff between Capture() and CaptureDisplay() reveals exactly where the
// diff renderer diverges from ground truth.
func (r *Renderer) CaptureDisplay() string {
	if r.compositor == nil {
		return ""
	}
	return r.compositor.PrevGridText()
}

func (r *Renderer) CaptureDisplayPane(paneID uint32) string {
	if r.compositor == nil {
		return ""
	}
	snap := r.loadSnapshot()
	if snap.layout == nil {
		return ""
	}
	root, _ := snap.captureRoot(snap.height - render.GlobalBarHeight)
	cell := root.FindByPaneID(paneID)
	if cell == nil {
		return ""
	}
	contentH := mux.PaneContentHeight(cell.H)
	maxContentH := snap.height - render.GlobalBarHeight - cell.Y - mux.StatusLineRows
	if contentH > maxContentH {
		contentH = maxContentH
	}
	return r.compositor.PrevGridTextRect(cell.X, cell.Y+mux.StatusLineRows, cell.W, contentH)
}

// CaptureColorMap renders a color map from client-side emulators.
func (r *Renderer) CaptureColorMap() string {
	snap := r.loadSnapshot()
	if snap.layout == nil {
		return ""
	}
	comp := snap.captureCompositor()
	root, activePaneID := snap.captureRoot(comp.LayoutHeight())
	raw := comp.RenderFullWithOverlay(root, activePaneID, snap.paneLookupFromCaptureSnapshot, render.OverlayState{}, false)
	return render.ExtractColorMap(raw, snap.width, snap.height) + "\n"
}

func marshalIndented(v any) string {
	out, _ := json.MarshalIndent(v, "", "  ")
	return string(out)
}

// captureJSONValue builds the structured JSON capture payload.
// Returns false when no layout is available.
func (r *Renderer) captureJSONValue(agentStatus map[uint32]proto.PaneAgentStatus) (proto.CaptureJSON, bool) {
	return r.captureJSONValueWith(agentStatus, captureOptions{styles: true})
}

// captureOptions says what a JSON capture includes beyond the screen text.
type captureOptions struct {
	history bool // scrollback rows ahead of the screen rows in content
	styles  bool // styled stretches (--no-styles turns them off)
	palette bool // the 256-colour terminal palette (--palette)
}

func captureOptionsFor(req caputil.Request) captureOptions {
	return captureOptions{
		history: req.HistoryMode,
		styles:  caputil.IncludeStyles(req),
		palette: caputil.IncludePalette(req),
	}
}

func (r *Renderer) captureJSONValueWith(agentStatus map[uint32]proto.PaneAgentStatus, opts captureOptions) (proto.CaptureJSON, bool) {
	snap := r.loadSnapshot()
	if snap.layout == nil {
		return proto.CaptureJSON{}, false
	}

	root, _ := snap.captureRoot(snap.height - render.GlobalBarHeight)

	capture := proto.CaptureJSON{
		Session: snap.sessionName,
		Width:   snap.width,
		Height:  snap.height,
	}
	for _, ws := range snap.windows {
		if ws.ID == snap.activeWinID {
			capture.Window = proto.CaptureWindow{
				ID: ws.ID, Name: ws.Name, Index: ws.Index, Zoomed: ws.Zoomed || ws.ZoomedPaneID != 0,
			}
			break
		}
	}

	type capturePaneWork struct {
		paneID   uint32
		position proto.CapturePos
	}

	paneWork := make([]capturePaneWork, 0)
	root.Walk(func(c *mux.LayoutCell) {
		paneID := c.CellPaneID()
		if paneID == 0 {
			return
		}
		paneWork = append(paneWork, capturePaneWork{
			paneID:   paneID,
			position: proto.CapturePos{X: c.X, Y: c.Y, Width: c.W, Height: c.H},
		})
	})

	capture.Panes = make([]proto.CapturePane, 0, len(paneWork))
	for _, work := range paneWork {
		// Full-session captures are snapshot-only to keep capture off the actor.
		// If a pane has no warm emulator in this snapshot, paneCapture returns a
		// blank pane. Pane-specific captures still fall back to actor lazy replay.
		pane, ok := snap.paneCapture(work.paneID)
		if !ok {
			continue
		}
		cp, ok := r.buildCapturePaneFromPaneSnapshot(pane, snap, work.paneID, agentStatus, opts)
		if !ok {
			continue
		}
		cp.Position = &proto.CapturePos{
			X:      work.position.X,
			Y:      work.position.Y,
			Width:  work.position.Width,
			Height: work.position.Height,
		}
		capture.Panes = append(capture.Panes, cp)
	}

	return capture, true
}

// CaptureJSON renders a structured JSON capture from client-side emulators.
// Agent status (idle, current_command) comes from the server.
func (r *Renderer) CaptureJSON(agentStatus map[uint32]proto.PaneAgentStatus) string {
	return r.captureJSONWith(agentStatus, captureOptions{styles: true})
}

func (r *Renderer) CaptureJSONWithHistory(agentStatus map[uint32]proto.PaneAgentStatus) string {
	return r.captureJSONWith(agentStatus, captureOptions{history: true, styles: true})
}

func (r *Renderer) captureJSONWith(agentStatus map[uint32]proto.PaneAgentStatus, opts captureOptions) string {
	capture, ok := r.captureJSONValueWith(agentStatus, opts)
	if !ok {
		return caputil.JSONErrorOutput(false, "state_unavailable", "capture state is unavailable because no layout is ready")
	}
	return marshalIndented(capture)
}

// CapturePaneText returns a single pane's content from client-side emulators.
func (r *Renderer) CapturePaneText(paneID uint32, includeANSI bool) string {
	snap := r.loadSnapshot()
	pane, ok := snap.paneCaptures[paneID]
	if !ok {
		return r.capturePaneTextFromActor(paneID, includeANSI)
	}
	if includeANSI {
		return pane.ansiString(snap.capabilities)
	}
	return pane.textString()
}

func (r *Renderer) capturePaneTextFromActor(paneID uint32, includeANSI bool) string {
	return withRendererActorValue(r, func(st *rendererActorState) string {
		emu := st.ensurePaneEmulator(paneID)
		if emu == nil {
			return ""
		}
		st.warmPaneOutput(paneID, st.emulators)
		r.publishPaneCapture(st, paneID)
		if includeANSI {
			return filterRenderedANSI(emu.Render(), st.snapshot.capabilities)
		}
		return strings.Join(caputil.TrimOuterBlankRows(mux.EmulatorContentLines(emu)), "\n")
	})
}

// capturePaneValue builds the structured JSON payload for a single pane.
// Returns false when the pane is not found.
func (r *Renderer) capturePaneValue(paneID uint32, agentStatus map[uint32]proto.PaneAgentStatus, opts captureOptions) (proto.CapturePane, bool) {
	opts.history = false // the server owns single-pane history captures
	snap := r.loadSnapshot()
	pane, ok := snap.paneCaptures[paneID]
	if !ok {
		return r.capturePaneValueFromActor(paneID, agentStatus, opts)
	}
	return r.buildCapturePaneFromPaneSnapshot(pane, snap, paneID, agentStatus, opts)
}

func (r *Renderer) capturePaneValueFromActor(paneID uint32, agentStatus map[uint32]proto.PaneAgentStatus, opts captureOptions) (proto.CapturePane, bool) {
	pane := proto.CapturePane{}
	ok := false
	r.withActor(func(st *rendererActorState) {
		pane, ok = r.buildCapturePane(st, st.snapshot, paneID, agentStatus, opts)
		if ok {
			r.publishPaneCapture(st, paneID)
		}
	})
	return pane, ok
}

// CapturePaneJSON returns a single pane's JSON from client-side emulators.
func (r *Renderer) CapturePaneJSON(paneID uint32, agentStatus map[uint32]proto.PaneAgentStatus) string {
	return r.capturePaneJSON(paneID, agentStatus, captureOptions{styles: true})
}

func (r *Renderer) capturePaneJSON(paneID uint32, agentStatus map[uint32]proto.PaneAgentStatus, opts captureOptions) string {
	cp, ok := r.capturePaneValue(paneID, agentStatus, opts)
	if !ok {
		return caputil.JSONErrorOutput(true, "state_unavailable", "pane capture state is unavailable")
	}
	return marshalIndented(cp)
}

// ResolvePaneID resolves a pane reference to an ID from client-side state.
func (r *Renderer) ResolvePaneID(ref string) (uint32, error) {
	snap := r.loadSnapshot()

	candidates := make([]mux.PaneRefCandidate, 0, len(snap.paneOrder))
	for _, paneID := range snap.paneOrder {
		info, ok := snap.paneInfo[paneID]
		if !ok {
			continue
		}
		candidates = append(candidates, mux.PaneRefCandidate{ID: info.ID, Name: info.Name})
	}
	return mux.ResolvePaneRef(ref, candidates)
}

// ActivePaneID returns the active pane ID. Thread-safe.
func (r *Renderer) ActivePaneID() uint32 {
	return r.loadSnapshot().activePaneID
}

// ActivePaneName returns the active pane's name, or "" if unknown. Thread-safe.
func (r *Renderer) ActivePaneName() string {
	snap := r.loadSnapshot()
	if info, ok := snap.paneInfo[snap.activePaneID]; ok {
		return info.Name
	}
	return ""
}

// VisibleLayout returns the layout tree currently visible to the user.
// In zoom mode, this is a synthetic single-pane root for the zoomed pane.
func (r *Renderer) VisibleLayout() *mux.LayoutCell {
	snap := r.loadSnapshot()
	return snap.visibleLayout(snap.height - render.GlobalBarHeight)
}

// WindowSnapshots returns a copy of the current window snapshots and active
// window ID from the latest layout.
func (r *Renderer) WindowSnapshots() ([]proto.WindowSnapshot, uint32) {
	snap := r.loadSnapshot()
	return append([]proto.WindowSnapshot(nil), snap.windows...), snap.activeWinID
}

func (r *Renderer) buildCapturePane(st *rendererActorState, snap *rendererSnapshot, paneID uint32, agentStatus map[uint32]proto.PaneAgentStatus, opts captureOptions) (proto.CapturePane, bool) {
	emu := st.ensurePaneEmulator(paneID)
	if emu == nil {
		return proto.CapturePane{}, false
	}
	st.warmPaneOutput(paneID, st.emulators)
	return r.buildCapturePaneFromEmulator(emu, snap, paneID, agentStatus, opts)
}

func (r *Renderer) buildCapturePaneFromEmulator(emu mux.TerminalEmulator, snap *rendererSnapshot, paneID uint32, agentStatus map[uint32]proto.PaneAgentStatus, opts captureOptions) (proto.CapturePane, bool) {
	info, ok := snap.paneInfo[paneID]
	if !ok {
		return proto.CapturePane{}, false
	}
	state := emu.TerminalState()
	col, row := emu.CursorPosition()
	content := mux.EmulatorContentLines(emu)
	var buffer paneBufferSnapshot
	if opts.history || opts.styles {
		buffer = capturePaneBufferSnapshotStyled(emu)
	}
	if opts.history {
		content = paneBufferText(buffer.scrollback, buffer.screen)
	}
	cursor := caputil.CursorFromState(col, row, emu.CursorHidden(), state)
	cp := caputil.BuildPane(capturePaneInput(info, snap, cursor, state, content, opts), agentStatus)
	if opts.styles {
		cp.Styles = paneBufferStyles(buffer.scrollback, buffer.screen, opts.history)
	}
	return cp, true
}

func (r *Renderer) buildCapturePaneFromPaneSnapshot(pane paneRenderSnapshot, snap *rendererSnapshot, paneID uint32, agentStatus map[uint32]proto.PaneAgentStatus, opts captureOptions) (proto.CapturePane, bool) {
	info, ok := snap.paneInfo[paneID]
	if !ok {
		return proto.CapturePane{}, false
	}
	content := paneRenderSnapshotLines(pane.screen)
	if opts.history {
		content = paneBufferText(pane.scrollback, pane.screen)
	}
	cursor := caputil.CursorFromState(pane.cursorCol, pane.cursorRow, pane.cursorHidden, pane.terminal)
	cp := caputil.BuildPane(capturePaneInput(info, snap, cursor, pane.terminal, content, opts), agentStatus)
	if opts.styles {
		cp.Styles = paneBufferStyles(pane.scrollback, pane.screen, opts.history)
	}
	return cp, true
}

// paneBufferStyles lists the styled stretches of a client capture's content:
// the screen rows, after the scrollback rows when history is true. Rows
// without cells (the client keeps scrollback as text) list none.
func paneBufferStyles(scrollback, screen []paneBufferLine, history bool) []string {
	var styles []string
	row := 0
	appendLines := func(lines []paneBufferLine) {
		for _, line := range lines {
			styles = caputil.AppendRowStyles(styles, row, len(line.cells), func(col int) (string, int, uv.Style) {
				c := line.cells[col]
				return c.Char, c.Width, c.Style
			})
			row++
		}
	}
	if history {
		appendLines(scrollback)
	}
	appendLines(screen)
	return styles
}

// capturePaneInput builds the capture input for pane info in snap.
func capturePaneInput(info proto.PaneSnapshot, snap *rendererSnapshot, cursor proto.CaptureCursor, state proto.TerminalState, content []string, opts captureOptions) caputil.PaneInput {
	return caputil.PaneInput{
		ID:            info.ID,
		Name:          info.Name,
		Active:        info.ID == snap.activePaneID,
		Lead:          info.ID == snap.leadPaneID,
		Zoomed:        info.ID == snap.zoomedPaneID,
		Host:          info.Host,
		Task:          info.Task,
		Color:         info.Color,
		ColumnIndex:   info.ColumnIndex,
		GitBranch:     info.GitBranch,
		PR:            info.PR,
		KV:            info.KV,
		TrackedPRs:    info.TrackedPRs,
		TrackedIssues: info.TrackedIssues,
		Cursor:        cursor,
		Terminal:      caputil.TerminalFromState(state, opts.palette),
		Content:       content,
	}
}

// paneBufferText returns the text of the scrollback lines then the screen
// lines.
func paneBufferText(scrollback, screen []paneBufferLine) []string {
	content := make([]string, 0, len(scrollback)+len(screen))
	for _, line := range scrollback {
		content = append(content, line.text)
	}
	for _, line := range screen {
		content = append(content, line.text)
	}
	return content
}

func (r *Renderer) resizeSnapshotEmulators(next *rendererSnapshot, emulators map[uint32]mux.TerminalEmulator) {
	if next.layout != nil {
		next.layout.Walk(func(cell *mux.LayoutCell) {
			emu := emulators[cell.PaneID]
			if emu == nil {
				return
			}
			if size, ok := next.ptySizes[cell.PaneID]; ok {
				resizeEmulatorIfNeeded(emu, size.w, size.h)
				return
			}
			if cell.PaneID == next.zoomedPaneID {
				return
			}
			contentH := mux.PaneContentHeight(cell.H)
			emu.Resize(cell.W, contentH)
		})
	}
	if next.zoomedPaneID != 0 {
		if emu := emulators[next.zoomedPaneID]; emu != nil {
			if size, ok := next.ptySizes[next.zoomedPaneID]; ok {
				resizeEmulatorIfNeeded(emu, size.w, size.h)
				return
			}
			layoutH := next.height - render.GlobalBarHeight
			resizeEmulatorIfNeeded(emu, next.width, mux.PaneContentHeight(layoutH))
		}
	}
}

func resizeEmulatorIfNeeded(emu mux.TerminalEmulator, width, height int) bool {
	if emu == nil {
		return false
	}
	currentW, currentH := emu.Size()
	if currentW == width && currentH == height {
		return false
	}
	emu.Resize(width, height)
	return true
}

// HandleCaptureRequest processes capture args and returns a proto.Message
// with the rendered output. This is the shared implementation used by both
// the live client (main package) and the headless test client.
func (r *Renderer) HandleCaptureRequest(args []string, agentStatus map[uint32]proto.PaneAgentStatus) *proto.Message {
	if isDebugFramesClientQuery(args) {
		return clientFrameStatsResponse(&clientFrameStats{})
	}
	req := caputil.ParseArgs(args)
	if err := caputil.ValidateScreenRequest(req); err != nil {
		return &proto.Message{Type: proto.MsgTypeCaptureResponse,
			CmdErr: err.Error()}
	}

	if req.DisplayMode || (req.ClientMode && !req.FormatJSON) {
		out := ""
		if req.PaneRef != "" {
			paneID, err := r.ResolvePaneID(req.PaneRef)
			if err != nil {
				return &proto.Message{Type: proto.MsgTypeCaptureResponse,
					CmdErr: err.Error()}
			}
			out = r.CaptureDisplayPane(paneID)
		} else {
			out = r.CaptureDisplay()
		}
		if out == "" {
			out = "(no previous grid — diff renderer has not run yet)"
		}
		return &proto.Message{Type: proto.MsgTypeCaptureResponse, CmdOutput: out + "\n"}
	}

	if req.PaneRef != "" {
		if req.ColorMap {
			return &proto.Message{Type: proto.MsgTypeCaptureResponse,
				CmdErr: "--colors is only supported for full screen capture"}
		}
		paneID, err := r.ResolvePaneID(req.PaneRef)
		if err != nil {
			return &proto.Message{Type: proto.MsgTypeCaptureResponse,
				CmdErr: err.Error()}
		}
		var out string
		if req.FormatJSON {
			out = r.capturePaneJSON(paneID, agentStatus, captureOptionsFor(req))
		} else {
			out = r.CapturePaneText(paneID, req.IncludeANSI)
		}
		return &proto.Message{Type: proto.MsgTypeCaptureResponse, CmdOutput: out + "\n"}
	}

	var out string
	if req.FormatJSON {
		out = r.captureJSONWith(agentStatus, captureOptionsFor(req)) + "\n"
	} else if req.ColorMap {
		out = r.CaptureColorMap()
	} else {
		out = r.Capture(!req.IncludeANSI)
	}
	return &proto.Message{Type: proto.MsgTypeCaptureResponse, CmdOutput: out}
}
