package client

import (
	"os"
	"strings"
	"sync/atomic"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	caputil "github.com/weill-labs/amux/internal/capture"
	"github.com/weill-labs/amux/internal/config"
	"github.com/weill-labs/amux/internal/copymode"
	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
	"github.com/weill-labs/amux/internal/render"
)

// ClientRenderer manages client-side rendering state. It embeds the shared
// Renderer (which handles emulators, layout, and capture) and adds copy mode,
// dirty tracking, and the coalesced render loop.
type ClientRenderer struct {
	renderer *Renderer

	state           atomic.Pointer[clientSnapshot]
	frameStats      clientFrameStats
	recentInputUnix atomic.Int64
	scrollback      proto.ScrollbackLimit
	OnUIEvent       func(string)
	CopyToClipboard func(string)    // called when copy mode copies text; nil uses default
	renderStop      <-chan struct{} // closed when attached-client teardown starts

	// Render timing — configurable for tests. Zero values use defaults.
	renderFrameInterval  time.Duration
	renderPriorityWindow time.Duration
	// renderBackgroundInterval caps frames for unfocused panes while the
	// user is typing (local input within renderTypingWindow).
	renderBackgroundInterval time.Duration
	renderTypingWindow       time.Duration
	// renderClock drives render scheduling; nil uses the real clock.
	renderClock renderClock
	// busySpinner animates busy panes' status icons (config [theme]
	// busy_icon). Set before the render loop starts.
	busySpinner bool
	// inputAnswers keeps panes that only answer the user's input from
	// spinning.
	inputAnswers inputAnswers
}

// NewClientRendererWithScrollback creates a client renderer whose local
// emulators and copy mode keep at most scrollbackLines rows of history
// (DefaultScrollbackLines when <= 0) under the default byte limit.
func NewClientRendererWithScrollback(width, height, scrollbackLines int) *ClientRenderer {
	return NewClientRendererWithScrollbackLimit(width, height, proto.ScrollbackLinesLimit(scrollbackLines))
}

// NewClientRendererWithScrollbackLimit creates a client renderer whose local
// emulators and copy mode keep the history limit allows.
func NewClientRendererWithScrollbackLimit(width, height int, limit proto.ScrollbackLimit) *ClientRenderer {
	cr := &ClientRenderer{
		renderer:   NewWithScrollbackLimit(width, height, limit),
		scrollback: limit,
	}
	cr.state.Store(newClientSnapshot())
	return cr
}

func (cr *ClientRenderer) SetCapabilities(caps proto.ClientCapabilities) {
	cr.renderer.SetCapabilities(caps)
}

// SetLocalLinkHosts sets the host names to drop from the file:// links it
// draws (see localLinkHosts).
func (cr *ClientRenderer) SetLocalLinkHosts(hosts []string) {
	cr.renderer.SetLocalLinkHosts(hosts)
}

// HandleLayout processes a layout snapshot from the server. Returns true if the
// layout structure changed (panes moved/resized/added/removed).
func (cr *ClientRenderer) HandleLayout(snap *proto.LayoutSnapshot) bool {
	structureChanged, result := cr.handleLayoutResult(snap)
	cr.emitUIEvents(result.uiEvents)
	return structureChanged
}
func (cr *ClientRenderer) handleLayoutResult(snap *proto.LayoutSnapshot) (bool, clientUIResult) {
	structureChanged := cr.renderer.HandleLayout(snap)
	cr.inputAnswers.layout(snap)
	cr.syncCopyModeSizes()
	validPanes := make(map[uint32]bool)
	for _, ps := range snap.Panes {
		validPanes[ps.ID] = true
	}
	for _, ws := range snap.Windows {
		for _, ps := range ws.Panes {
			validPanes[ps.ID] = true
		}
	}
	result := cr.updateState(func(next *clientSnapshot) clientUIResult {
		return next.ui.reduce(uiActionHandleLayout{structureChanged: structureChanged})
	})
	return structureChanged, result
}

// HandlePaneHistory stores retained server history for a pane during attach
// bootstrap. History is oldest-first and excludes the current visible screen.
func (cr *ClientRenderer) HandlePaneHistory(paneID uint32, lines []string) {
	cr.HandlePaneHistoryStyled(paneID, plainStyledHistory(lines))
}

// HandlePaneHistoryStyled replaces the pane emulator's scrollback with
// retained server history during attach bootstrap.
func (cr *ClientRenderer) HandlePaneHistoryStyled(paneID uint32, lines []proto.StyledLine) {
	cr.renderer.SeedPaneHistory(paneID, lines, true)
}

// AppendPaneHistoryStyled appends retained server history to the pane
// emulator's scrollback during attach bootstrap chunk replay.
func (cr *ClientRenderer) AppendPaneHistoryStyled(paneID uint32, lines []proto.StyledLine) {
	cr.renderer.SeedPaneHistory(paneID, lines, false)
}

// HandlePaneHistoryMsg applies a pane history message from the server: the
// first of a bootstrap (or a correction) replaces the pane's scrollback,
// later chunks append to it. Packed history always replaces it, once all
// of its pieces are in.
func (cr *ClientRenderer) HandlePaneHistoryMsg(msg *proto.Message, appendChunk bool) {
	switch {
	case msg.HistoryPages != nil:
		cr.renderer.SeedPaneHistoryPages(msg.PaneID, msg.HistoryPages, msg.HistoryPagesMore)
	case appendChunk:
		cr.AppendPaneHistoryMessage(msg.PaneID, msg.History, msg.StyledHistory)
	default:
		cr.HandlePaneHistoryMessage(msg.PaneID, msg.History, msg.StyledHistory)
	}
}

func (cr *ClientRenderer) HandlePaneHistoryMessage(paneID uint32, history []string, styledHistory []proto.StyledLine) {
	if len(styledHistory) > 0 {
		cr.HandlePaneHistoryStyled(paneID, styledHistory)
		return
	}
	cr.HandlePaneHistory(paneID, history)
}

func (cr *ClientRenderer) AppendPaneHistoryMessage(paneID uint32, history []string, styledHistory []proto.StyledLine) {
	if len(styledHistory) > 0 {
		cr.AppendPaneHistoryStyled(paneID, styledHistory)
		return
	}
	cr.AppendPaneHistoryStyled(paneID, plainStyledHistory(history))
}

func (cr *ClientRenderer) emitUIEvent(name string) {
	if cr.OnUIEvent != nil {
		cr.OnUIEvent(name)
	}
}

func (cr *ClientRenderer) emitUIEvents(names []string) {
	for _, name := range names {
		if name == "" {
			continue
		}
		cr.emitUIEvent(name)
	}
}

func (cr *ClientRenderer) reduceUI(action any) clientUIResult {
	return cr.updateState(func(next *clientSnapshot) clientUIResult {
		return next.ui.reduce(action)
	})
}

func (cr *ClientRenderer) captureUIState() *proto.CaptureUI {
	return cr.loadState().ui.captureUI()
}

func (cr *ClientRenderer) SetInputIdle(idle bool) {
	result := cr.reduceUI(uiActionSetInputIdle{idle: idle})
	cr.emitUIEvents(result.uiEvents)
}

// HandlePaneOutput applies pane output and reports whether it affects the
// currently visible frame.
func (cr *ClientRenderer) HandlePaneOutput(paneID uint32, data []byte) bool {
	info := cr.handlePaneOutputRenderInfo(paneID, data)
	return info.screenChanged || info.cursorChanged
}

func paneOutputCursorVisible(state *clientSnapshot, activePaneID, paneID uint32) bool {
	return paneID != 0 &&
		paneID == activePaneID &&
		state.ui.copyModes[paneID] == nil &&
		!paneDragHidesCursor(state, activePaneID, paneID)
}

// streamingPaneOutput reports whether output scrolled its pane by more than
// a row. Such output is a stream (a build log, an agent's reply), not the
// echo of a keystroke, so it is drawn at the frame limit even when it comes
// from the focused pane while the user types; a keystroke's echo (Enter's
// newline included) scrolls a row at most and still gets an echo frame.
func streamingPaneOutput(info paneOutputRenderInfo) bool {
	return info.rowsPushed > 1
}

func paneOutputNeedsRender(info paneOutputRenderInfo, copyModeVisible bool) bool {
	return info.cursorChanged || (info.paneVisible && !copyModeVisible && info.screenChanged)
}

func (cr *ClientRenderer) handlePaneOutputRenderInfo(paneID uint32, data []byte) paneOutputRenderInfo {
	state := cr.loadState()
	activePaneID := cr.renderer.ActivePaneID()
	copyModeVisible := state.ui.copyModes[paneID] != nil
	cursorVisible := paneOutputCursorVisible(state, activePaneID, paneID)

	info := cr.renderer.HandlePaneOutputInfo(paneID, data, cursorVisible)
	if !paneOutputNeedsRender(info, copyModeVisible) {
		return info
	}
	result := cr.reduceUI(uiActionPaneOutput{paneID: paneID})
	cr.emitUIEvents(result.uiEvents)
	return info
}

// Render produces ANSI output compositing all panes. Returns empty if no layout.
// When clearScreen is true, the terminal is fully erased before drawing (needed
// after layout changes). When false, content is overwritten in-place to avoid
// flicker during incremental updates like copy mode navigation.
func (cr *ClientRenderer) Render(clearScreen ...bool) string {
	data, _ := cr.renderFull(clearScreen...)
	return data
}

func (cr *ClientRenderer) renderFull(clearScreen ...bool) (string, render.RenderStats) {
	cr.updateState(func(next *clientSnapshot) clientUIResult {
		next.ui.markRendered()
		return clientUIResult{}
	})
	state := cr.loadState()
	return cr.renderer.RenderFullWithOverlayStats(cr.paneLookup(state), cr.overlayStateFromSnapshot(state), clearScreen...)
}

// RenderInitialFrame draws the first frame after attach onto a cleared
// screen. With full set (AMUX_RENDER=full) it uses the full renderer, as every
// later frame will. Otherwise it goes through the diff renderer from an empty
// previous grid, which emits every cell and records the grid that
// `capture --client` reads. The full renderer records no grid, so client
// display capture would report an empty display until some later event
// (such as the server's idle-settle layout broadcast, 2s on) caused a frame.
func (cr *ClientRenderer) RenderInitialFrame(full bool) string {
	if full {
		return cr.Render(true)
	}
	cr.renderer.ClearPrevGrid()
	data := cr.RenderDiff()
	if data == "" {
		return ""
	}
	return render.ClearAll + data
}

// RenderDiff produces minimal ANSI output by diffing against the previous frame.
// This is the primary render path — no screen clearing, no flicker.
func (cr *ClientRenderer) RenderDiff() string {
	data, _ := cr.renderDiff()
	return data
}

func (cr *ClientRenderer) renderDiff() (string, render.RenderStats) {
	return cr.renderDiffPanes(nil)
}

// renderDiffPanes draws a diff frame. With only nil it composes every dirty
// pane. Otherwise it composes just the dirty panes in only and leaves the
// other dirty panes dirty for a later frame, so an echo frame does not
// carry a streaming neighbour's repaint; a pending full redraw still
// composes everything.
func (cr *ClientRenderer) renderDiffPanes(only map[uint32]struct{}) (string, render.RenderStats) {
	type renderState struct {
		snapshot   *clientSnapshot
		dirtyPanes map[uint32]struct{}
		fullRedraw bool
	}
	state, _ := updateClientStateValue(cr, func(next *clientSnapshot) (renderState, clientUIResult) {
		if only != nil && !next.ui.fullRedraw {
			dirtyPanes := make(map[uint32]struct{}, len(only))
			for paneID := range only {
				if _, ok := next.ui.dirtyPanes[paneID]; ok {
					dirtyPanes[paneID] = struct{}{}
				}
			}
			next.ui.dirtyPanes = cloneDirtyPanes(next.ui.dirtyPanes)
			next.ui.markPanesRendered(dirtyPanes)
			return renderState{snapshot: next, dirtyPanes: dirtyPanes}, clientUIResult{}
		}
		dirtyPanes := cloneDirtyPanes(next.ui.dirtyPanes)
		result := renderState{
			snapshot:   next,
			dirtyPanes: dirtyPanes,
			fullRedraw: next.ui.fullRedraw || len(dirtyPanes) == 0,
		}
		next.ui.markRendered()
		return result, clientUIResult{}
	})
	return cr.renderer.RenderDiffWithOverlayDirtyStats(
		cr.paneLookup(state.snapshot),
		cr.overlayStateFromSnapshot(state.snapshot),
		state.dirtyPanes,
		state.fullRedraw,
	)
}

// paneLookup returns a lookup function for pane data including copy mode.
func (cr *ClientRenderer) paneLookup(state *clientSnapshot) func(*rendererActorState, uint32) render.PaneData {
	return func(st *rendererActorState, paneID uint32) render.PaneData {
		emu, ok := st.emulators[paneID]
		if !ok {
			return nil
		}
		info, ok := st.snapshot.paneInfo[paneID]
		if !ok {
			return nil
		}
		if cr.busySpinner && cr.inputAnswers.answering(paneID) {
			info.Idle = true
		}
		cm := state.ui.copyModes[paneID]
		pd := &clientPaneData{
			emu:        emu,
			PaneMeta:   render.PaneMeta{Info: info},
			cm:         cm,
			hideCursor: paneDragHidesCursor(state, st.snapshot.activePaneID, paneID),
			caps:       st.snapshot.capabilities,
			linkHosts:  st.snapshot.localLinkHosts,
		}
		if cellH, ok := st.snapshot.paneCellContentHeight(paneID); ok && cm == nil {
			_, emuH := emu.Size()
			_, cursorRow := emu.CursorPosition()
			pd.rowOffset = paneRowOffset(emuH, cursorRow, cellH)
		}
		return pd
	}
}

func (cr *ClientRenderer) overlayStateFromSnapshot(state *clientSnapshot) render.OverlayState {
	return render.OverlayState{
		PaneLabels:          cr.overlayLabelsFromSnapshot(state),
		DropIndicator:       cr.paneDragIndicatorFromSnapshot(state),
		WindowDropIndicator: cr.windowTabDragIndicatorFromSnapshot(state),
		Chooser:             cr.chooserOverlayFromSnapshot(state),
		HelpBar:             state.ui.helpBar.renderOverlay(cr.renderer.loadSnapshot().width, cr.renderer.loadSnapshot().height),
		TextInput:           cr.textInputOverlayFromSnapshot(state),
		Message:             state.ui.message,
		PressedPaneID:       paneDragSourcePaneID(state.ui.paneDrag),
		Spinner:             cr.spinnerOverlay(),
	}
}

func (cr *ClientRenderer) textInputOverlayFromSnapshot(state *clientSnapshot) *render.TextInputOverlay {
	return cr.renamePromptOverlayFromSnapshot(state)
}

func (cr *ClientRenderer) ShowPrefixMessage(msg string) {
	result := cr.reduceUI(uiActionSetMessage{message: msg})
	cr.emitUIEvents(result.uiEvents)
}

func (cr *ClientRenderer) ClearPrefixMessage() bool {
	changed, result := updateClientStateValue(cr, func(next *clientSnapshot) (bool, clientUIResult) {
		changed := next.ui.message != ""
		if !changed {
			return false, clientUIResult{}
		}
		return true, next.ui.reduce(uiActionClearMessage{})
	})
	if !changed {
		return false
	}
	cr.emitUIEvents(result.uiEvents)
	return true
}

func (cr *ClientRenderer) prefixMessage() string {
	return cr.loadState().ui.message
}

// IsDirty returns true if there is new data to render.
func (cr *ClientRenderer) IsDirty() bool {
	return cr.loadState().ui.dirty
}

// Resize updates the client's terminal dimensions.
func (cr *ClientRenderer) Resize(width, height int) {
	cr.renderer.Resize(width, height)
	cr.syncCopyModeSizes()
}

func (cr *ClientRenderer) RequestFullRedraw() {
	cr.updateState(func(next *clientSnapshot) clientUIResult {
		next.ui.dirty = true
		next.ui.fullRedraw = true
		return clientUIResult{}
	})
}

func (cr *ClientRenderer) renderOverflowThreshold() int {
	snap := cr.renderer.loadSnapshot()
	area := snap.width * snap.height
	if area < 1 {
		area = 1
	}
	return area * 4
}

// CaptureJSON renders a structured JSON capture from client-side emulators.
func (cr *ClientRenderer) CaptureJSON(agentStatus map[uint32]proto.PaneAgentStatus) string {
	return cr.captureJSONWith(agentStatus, captureOptions{styles: true})
}

func (cr *ClientRenderer) CaptureJSONWithHistory(agentStatus map[uint32]proto.PaneAgentStatus) string {
	return cr.captureJSONWith(agentStatus, captureOptions{history: true, styles: true})
}

func (cr *ClientRenderer) captureJSONWith(agentStatus map[uint32]proto.PaneAgentStatus, opts captureOptions) string {
	capture, ok := cr.renderer.captureJSONValueWith(agentStatus, opts)
	if !ok {
		return caputil.JSONErrorOutput(false, "state_unavailable", "capture state is unavailable because no layout is ready")
	}
	capture.UI = cr.captureUIState()
	return marshalIndented(capture)
}

// CapturePaneJSON returns a single pane's JSON from client-side emulators.
func (cr *ClientRenderer) CapturePaneJSON(paneID uint32, agentStatus map[uint32]proto.PaneAgentStatus) string {
	return cr.capturePaneJSON(paneID, agentStatus, captureOptions{styles: true})
}

func (cr *ClientRenderer) capturePaneJSON(paneID uint32, agentStatus map[uint32]proto.PaneAgentStatus, opts captureOptions) string {
	pane, ok := cr.renderer.capturePaneValue(paneID, agentStatus, opts)
	if !ok {
		return caputil.JSONErrorOutput(true, "state_unavailable", "pane capture state is unavailable")
	}
	pane.CopyMode = cr.InCopyMode(paneID)
	return marshalIndented(pane)
}

// ResolvePaneID resolves a pane reference to an ID from client-side state.
func (cr *ClientRenderer) ResolvePaneID(ref string) (uint32, error) {
	return cr.renderer.ResolvePaneID(ref)
}

// ActivePaneID returns the active pane ID. Thread-safe.
func (cr *ClientRenderer) ActivePaneID() uint32 {
	return cr.renderer.ActivePaneID()
}

// ActivePaneName returns the active pane's name, or "" if unknown. Thread-safe.
func (cr *ClientRenderer) ActivePaneName() string {
	return cr.renderer.ActivePaneName()
}

// RenderMsgType is the type tag for internal render messages.
type RenderMsgType int

const (
	RenderMsgLayout RenderMsgType = iota
	RenderMsgPaneOutput
	RenderMsgBell
	RenderMsgClipboard
	RenderMsgExit
	RenderMsgCopyMode
	RenderMsgCmdError
	RenderMsgLocalAction
)

// RenderMsg is an internal message type for the render coalescing loop.
type RenderMsg struct {
	Typ      RenderMsgType
	Layout   *proto.LayoutSnapshot
	PaneID   uint32
	Data     []byte
	Text     string
	Local    localRenderFunc
	Reply    chan any
	QueuedAt time.Time

	queueLatencyRecorded bool
}

type localRenderFunc func(*ClientRenderer) localRenderResult

type localRenderResult struct {
	effects []clientEffect
	value   any
}

type clientEffectKind int

const (
	clientEffectEmitUIEvents clientEffectKind = iota
	clientEffectClearPrevGrid
	clientEffectStopScheduledRender
	clientEffectScheduleRender
	clientEffectRenderNow
	// clientEffectRenderPriority draws an echo frame for prioritized
	// active-pane output.
	clientEffectRenderPriority
	clientEffectBell
	clientEffectWriteText
	clientEffectExit
)

type clientEffect struct {
	kind     clientEffectKind
	text     string
	uiEvents []string
}

type clientRenderLoopState struct {
	clock               renderClock
	renderTimer         renderTimer
	renderC             <-chan time.Time
	renderAt            time.Time // when the pending render timer fires
	useFull             bool
	lastRender          time.Time
	renderFrameInterval time.Duration
	// lastUnfocusedRender is when a frame last composed the unfocused panes;
	// while typing they get a frame at most every backgroundInterval.
	lastUnfocusedRender time.Time
	backgroundInterval  time.Duration
	typingWindow        time.Duration
	pendingOutputBytes  int
	forceFullRedraw     bool
	// spinnerTimer fires when the busy spinner's next frame is due. It is
	// set only while the terminal shows a spinner.
	spinnerTimer renderTimer
	spinnerC     <-chan time.Time
}

// loopClock returns the loop's clock, or the real clock for a state built
// without one.
func (st *clientRenderLoopState) loopClock() renderClock {
	if st.clock != nil {
		return st.clock
	}
	return realRenderClock{}
}

func (st *clientRenderLoopState) now() time.Time { return st.loopClock().Now() }

func (st *clientRenderLoopState) stopScheduledRender() {
	if st.renderTimer == nil {
		return
	}
	st.renderTimer.Stop()
	st.renderTimer = nil
	st.renderC = nil
}

func (st *clientRenderLoopState) recordPaneOutput(bytes, threshold int) bool {
	if bytes > 0 {
		st.pendingOutputBytes += bytes
	}
	if threshold > 0 && st.pendingOutputBytes > threshold {
		st.forceFullRedraw = true
	}
	return st.forceFullRedraw
}

// scheduleRenderAt arms the render timer for at (now if at has passed),
// unless a frame is already scheduled.
func (st *clientRenderLoopState) scheduleRenderAt(at time.Time) {
	if st.renderTimer != nil {
		return
	}
	delay := time.Duration(0)
	if !at.IsZero() {
		delay = at.Sub(st.now())
		if delay < 0 {
			delay = 0
		}
	}
	st.renderTimer = st.loopClock().NewTimer(delay)
	st.renderC = st.renderTimer.C()
	st.renderAt = st.now().Add(delay)
}

func appendUIEventEffect(effects []clientEffect, uiEvents []string) []clientEffect {
	if len(uiEvents) == 0 {
		return effects
	}
	return append(effects, clientEffect{
		kind:     clientEffectEmitUIEvents,
		uiEvents: uiEvents,
	})
}

func appendStopAndRenderNow(effects []clientEffect) []clientEffect {
	return append(effects,
		clientEffect{kind: clientEffectStopScheduledRender},
		clientEffect{kind: clientEffectRenderNow},
	)
}

// appendRenderPriority draws prioritized active-pane output as an echo
// frame right away. It leaves any scheduled background frame in place.
func appendRenderPriority(effects []clientEffect) []clientEffect {
	return append(effects, clientEffect{kind: clientEffectRenderPriority})
}

func paneOutputCanBatch(msg *RenderMsg) bool {
	return msg != nil && msg.Typ == RenderMsgPaneOutput
}

func collectPaneOutputBatch(first *RenderMsg, msgCh <-chan *RenderMsg) (batch []*RenderMsg, next *RenderMsg, closed bool) {
	batch = append(batch, first)
	if !paneOutputCanBatch(first) {
		return batch, nil, false
	}
	for {
		select {
		case msg, ok := <-msgCh:
			if !ok {
				return batch, nil, true
			}
			if !paneOutputCanBatch(msg) {
				return batch, msg, false
			}
			batch = append(batch, msg)
		default:
			return batch, nil, false
		}
	}
}

func stampRenderMsgQueuedAt(msg *RenderMsg, now time.Time) {
	if msg == nil || !msg.QueuedAt.IsZero() {
		return
	}
	msg.QueuedAt = now
}

func (cr *ClientRenderer) recordRenderMsgQueueLatency(msg *RenderMsg, now time.Time) {
	if msg == nil || msg.QueuedAt.IsZero() || msg.queueLatencyRecorded {
		return
	}
	msg.queueLatencyRecorded = true
	cr.frameStats.recordActorQueueLatency(now.Sub(msg.QueuedAt))
}

func (cr *ClientRenderer) handleRenderMsg(msg *RenderMsg) []clientEffect {
	switch msg.Typ {
	case RenderMsgLayout:
		structureChanged, result := cr.handleLayoutResult(msg.Layout)
		effects := appendUIEventEffect(nil, result.uiEvents)
		if structureChanged {
			effects = append(effects, clientEffect{kind: clientEffectClearPrevGrid})
		} else {
			// Focus and metadata-only layout updates still change border and
			// status styling outside pane-output dirty regions.
			cr.RequestFullRedraw()
		}
		return appendStopAndRenderNow(effects)
	case RenderMsgPaneOutput:
		info := cr.handlePaneOutputRenderInfo(msg.PaneID, msg.Data)
		if !info.screenChanged && !info.cursorChanged {
			return nil
		}
		if cr.shouldPrioritizePaneOutput(msg.PaneID) && !streamingPaneOutput(info) {
			return appendRenderPriority(nil)
		}
		return []clientEffect{{kind: clientEffectScheduleRender}}
	case RenderMsgCopyMode:
		result := cr.enterCopyModeResult(msg.PaneID)
		return appendStopAndRenderNow(appendUIEventEffect(nil, result.uiEvents))
	case RenderMsgBell:
		return []clientEffect{{kind: clientEffectBell}}
	case RenderMsgClipboard:
		return []clientEffect{{
			kind: clientEffectWriteText,
			text: string(msg.Data),
		}}
	case RenderMsgCmdError:
		if !cr.ShowCommandError(msg.Text) {
			return nil
		}
		return []clientEffect{
			{kind: clientEffectStopScheduledRender},
			{kind: clientEffectBell},
			{kind: clientEffectRenderNow},
		}
	case RenderMsgExit:
		var effects []clientEffect
		if cr.IsDirty() {
			effects = append(effects, clientEffect{kind: clientEffectRenderNow})
		}
		effects = append(effects, clientEffect{kind: clientEffectExit})
		return effects
	default:
		return nil
	}
}

func (cr *ClientRenderer) handlePaneOutputBatch(msgs []*RenderMsg) ([]clientEffect, int) {
	if len(msgs) == 0 {
		return nil, 0
	}
	if len(msgs) == 1 {
		effects := cr.handleRenderMsg(msgs[0])
		return effects, len(msgs[0].Data)
	}

	state := cr.loadState()
	activePaneID := cr.renderer.ActivePaneID()
	items := make([]paneOutputBatchItem, 0, len(msgs))
	paneOrder := make([]uint32, 0, len(msgs))
	seenPanes := make(map[uint32]struct{})
	copyModeVisible := make(map[uint32]bool)
	totalBytes := 0
	for _, msg := range msgs {
		totalBytes += len(msg.Data)
		paneID := msg.PaneID
		if _, ok := seenPanes[paneID]; !ok {
			seenPanes[paneID] = struct{}{}
			paneOrder = append(paneOrder, paneID)
			copyModeVisible[paneID] = state.ui.copyModes[paneID] != nil
		}
		items = append(items, paneOutputBatchItem{
			paneID:      paneID,
			data:        msg.Data,
			trackCursor: paneOutputCursorVisible(state, activePaneID, paneID),
		})
	}

	infos := cr.renderer.HandlePaneOutputBatchInfo(items)
	dirtyPaneIDs := make([]uint32, 0, len(paneOrder))
	for _, paneID := range paneOrder {
		info := infos[paneID]
		if paneOutputNeedsRender(info, copyModeVisible[paneID]) {
			dirtyPaneIDs = append(dirtyPaneIDs, paneID)
		}
	}
	if len(dirtyPaneIDs) == 0 {
		return nil, totalBytes
	}

	prioritize := false
	for _, paneID := range dirtyPaneIDs {
		if cr.shouldPrioritizePaneOutput(paneID) && !streamingPaneOutput(infos[paneID]) {
			prioritize = true
			break
		}
	}

	result := cr.updateState(func(next *clientSnapshot) clientUIResult {
		var merged clientUIResult
		for _, paneID := range dirtyPaneIDs {
			result := next.ui.reduce(uiActionPaneOutput{paneID: paneID})
			merged.uiEvents = append(merged.uiEvents, result.uiEvents...)
		}
		return merged
	})
	effects := appendUIEventEffect(nil, result.uiEvents)
	if prioritize {
		return appendRenderPriority(effects), totalBytes
	}
	effects = append(effects, clientEffect{kind: clientEffectScheduleRender})
	return effects, totalBytes
}

func (cr *ClientRenderer) splitPriorityPaneOutputBatch(msgs []*RenderMsg) (priority []*RenderMsg, background []*RenderMsg, ok bool) {
	if len(msgs) < 2 {
		return nil, nil, false
	}
	activePaneID := cr.renderer.ActivePaneID()
	if !cr.shouldPrioritizePaneOutput(activePaneID) {
		return nil, nil, false
	}
	for _, msg := range msgs {
		if msg.PaneID == activePaneID {
			priority = append(priority, msg)
		} else {
			background = append(background, msg)
		}
	}
	return priority, background, len(priority) != 0 && len(background) != 0
}

// executePaneOutputBatch applies a batch of pane output and draws or
// schedules its frame. Pane output never asks the loop to exit, so there is
// nothing to report back.
func (cr *ClientRenderer) executePaneOutputBatch(state *clientRenderLoopState, batch []*RenderMsg, write func(string)) {
	spinnerStarts := cr.notePaneOutputs(batch)
	effects, bytes := cr.handlePaneOutputBatch(batch)
	if spinnerStarts && len(effects) == 0 {
		effects = []clientEffect{{kind: clientEffectScheduleRender}}
	}
	if len(effects) != 0 && state.recordPaneOutput(bytes, cr.renderOverflowThreshold()) {
		cr.RequestFullRedraw()
	}
	cr.executeRenderEffects(state, effects, write)
}

func (cr *ClientRenderer) handleLocalRenderMsg(state *clientRenderLoopState, msg *RenderMsg, write func(string)) bool {
	if msg.Local == nil {
		if msg.Reply != nil {
			msg.Reply <- nil
		}
		return false
	}
	result := msg.Local(cr)
	if cr.executeRenderEffects(state, result.effects, write) {
		if msg.Reply != nil {
			msg.Reply <- result.value
		}
		return true
	}
	if msg.Reply != nil {
		msg.Reply <- result.value
	}
	return false
}

func (cr *ClientRenderer) executeRenderEffects(state *clientRenderLoopState, effects []clientEffect, write func(string)) bool {
	for _, effect := range effects {
		switch effect.kind {
		case clientEffectEmitUIEvents:
			cr.emitUIEvents(effect.uiEvents)
		case clientEffectClearPrevGrid:
			cr.renderer.ClearPrevGrid()
		case clientEffectStopScheduledRender:
			state.stopScheduledRender()
		case clientEffectScheduleRender:
			cr.scheduleFrame(state, write)
		case clientEffectRenderNow:
			cr.renderNow(state, write)
		case clientEffectRenderPriority:
			cr.renderEchoFrame(state, write)
		case clientEffectBell:
			write("\x07")
		case clientEffectWriteText:
			write(effect.text)
		case clientEffectExit:
			return true
		}
	}
	return false
}

func (cr *ClientRenderer) renderNow(state *clientRenderLoopState, write func(string)) {
	cr.renderFrame(state, write, frameLaneOther)
}

// renderEchoFrame draws an echo frame that composes only the active pane.
// Other panes that went dirty keep their own frame: the scheduled frame
// stays in place, or one is scheduled at the frame limit, instead of their
// repaint riding along in the echo frame. A pending full redraw (or
// AMUX_RENDER=full) makes this a full frame, as before.
func (cr *ClientRenderer) renderEchoFrame(state *clientRenderLoopState, write func(string)) {
	start := time.Now()
	full := state.useFull || cr.loadState().ui.fullRedraw
	var only map[uint32]struct{}
	if !full {
		only = map[uint32]struct{}{cr.ActivePaneID(): {}}
	}
	data, stats := cr.composeFrame(state, only)
	writtenAt := cr.emitFrame(state, write, frameLaneEcho, data, stats, time.Since(start))
	if full {
		state.stopScheduledRender()
		state.finishFullFrame(writtenAt)
		return
	}
	switch {
	case cr.IsDirty():
		cr.scheduleFrame(state, nil)
	case state.renderTimer != nil:
		// Nothing is left for the scheduled frame to draw.
		state.stopScheduledRender()
	}
}

// nextScheduledFrameAt reports when the next frame for pending pane output
// is due: at the frame limit, except that while the user is typing,
// unfocused panes get a frame at most every backgroundInterval. If only
// unfocused panes are waiting, the frame is due at their turn; a dirty
// focused pane keeps the frame limit. A pending full redraw is never held.
func (cr *ClientRenderer) nextScheduledFrameAt(state *clientRenderLoopState) time.Time {
	limit := time.Time{}
	if !state.lastRender.IsZero() {
		limit = state.lastRender.Add(state.renderFrameInterval)
	}
	if !cr.backgroundCapped(state) {
		return limit
	}
	if _, ok := cr.loadState().ui.dirtyPanes[cr.ActivePaneID()]; ok {
		return limit
	}
	if due := state.lastUnfocusedRender.Add(state.backgroundInterval); due.After(limit) {
		return due
	}
	return limit
}

// backgroundCapped reports whether dirty unfocused panes must wait for their
// turn: the user is typing and they were drawn less than backgroundInterval
// ago.
func (cr *ClientRenderer) backgroundCapped(state *clientRenderLoopState) bool {
	snap := cr.loadState()
	now := state.now()
	if state.useFull || snap.ui.fullRedraw || !cr.typing(now, state.typingWindow) {
		return false
	}
	if !now.Before(state.lastUnfocusedRender.Add(state.backgroundInterval)) {
		return false
	}
	return hasUnfocusedDirtyPane(snap.ui.dirtyPanes, cr.ActivePaneID())
}

// scheduleFrame draws pending pane output now if its frame is due, and
// otherwise arms the render timer for when it is, pulling a later pending
// timer earlier. A nil write only schedules.
func (cr *ClientRenderer) scheduleFrame(state *clientRenderLoopState, write func(string)) {
	at := cr.nextScheduledFrameAt(state)
	if state.renderTimer != nil {
		if !at.Before(state.renderAt) {
			return
		}
		state.stopScheduledRender()
	}
	if write != nil && !at.After(state.now()) {
		cr.renderScheduledFrame(state, write)
		return
	}
	state.scheduleRenderAt(at)
}

// renderScheduledFrame draws the frame for pending pane output. While the
// unfocused panes are capped (see backgroundCapped) it composes only the
// focused pane, if that is dirty, and schedules the unfocused panes' turn;
// otherwise it composes everything that is dirty.
func (cr *ClientRenderer) renderScheduledFrame(state *clientRenderLoopState, write func(string)) {
	// The timer, if any, has fired or is replaced below.
	state.stopScheduledRender()
	if !cr.backgroundCapped(state) {
		cr.renderFrame(state, write, frameLaneBackground)
		state.lastUnfocusedRender = state.lastRender
		return
	}
	activePaneID := cr.ActivePaneID()
	if _, ok := cr.loadState().ui.dirtyPanes[activePaneID]; ok {
		start := time.Now()
		data, stats := cr.composeFrame(state, map[uint32]struct{}{activePaneID: {}})
		state.lastRender = cr.emitFrame(state, write, frameLaneBackground, data, stats, time.Since(start))
	}
	if cr.IsDirty() {
		state.scheduleRenderAt(cr.nextScheduledFrameAt(state))
	}
}

// typing reports whether there was local input within window of now.
func (cr *ClientRenderer) typing(now time.Time, window time.Duration) bool {
	ts := cr.recentInputUnix.Load()
	return ts != 0 && now.Sub(time.Unix(0, ts)) <= window
}

func hasUnfocusedDirtyPane(dirtyPanes map[uint32]struct{}, activePaneID uint32) bool {
	for paneID := range dirtyPanes {
		if paneID != activePaneID {
			return true
		}
	}
	return false
}

// renderFrame draws a frame of everything that is dirty and records it in
// the frame stats under lane.
func (cr *ClientRenderer) renderFrame(state *clientRenderLoopState, write func(string), lane frameLane) {
	// Frame duration measures CPU work, so it uses the real clock; the
	// scheduling timestamps use the loop's clock.
	start := time.Now()
	data, stats := cr.composeFrame(state, nil)
	writtenAt := cr.emitFrame(state, write, lane, data, stats, time.Since(start))
	state.finishFullFrame(writtenAt)
}

// composeFrame renders the next frame: every dirty pane with only nil,
// otherwise just the dirty panes in only.
func (cr *ClientRenderer) composeFrame(state *clientRenderLoopState, only map[uint32]struct{}) (string, render.RenderStats) {
	if state.useFull {
		return cr.renderFull()
	}
	return cr.renderDiffPanes(only)
}

// emitFrame writes a rendered frame and records it in the frame stats. It
// returns when the frame was written, on the loop's clock.
func (cr *ClientRenderer) emitFrame(state *clientRenderLoopState, write func(string), lane frameLane, data string, stats render.RenderStats, duration time.Duration) time.Time {
	ansiBytes := 0
	if data != "" {
		frame := wrapSynchronizedFrame(data)
		ansiBytes = len(frame)
		write(frame)
	}
	state.updateSpinnerTimer(stats.SpinnerCells)
	writtenAt := state.now()
	sample := clientFrameSample{
		frameDuration:   duration,
		cellsDiffed:     stats.CellsDiffed,
		ansiBytes:       ansiBytes,
		panesComposited: stats.PanesComposited,
		lane:            lane,
		at:              writtenAt,
	}
	if lane == frameLaneEcho {
		if input := cr.recentInputUnix.Load(); input != 0 {
			sample.echoLatency = writtenAt.Sub(time.Unix(0, input))
		}
	}
	cr.frameStats.record(sample)
	return writtenAt
}

// finishFullFrame records a frame that drew everything pending: it starts
// the next frame interval and drops the (fired or stopped) render timer.
func (st *clientRenderLoopState) finishFullFrame(at time.Time) {
	st.lastRender = at
	st.renderTimer = nil
	st.renderC = nil
	st.pendingOutputBytes = 0
	st.forceFullRedraw = false
}

func (cr *ClientRenderer) MarkLocalInput() {
	cr.recentInputUnix.Store(cr.clock().Now().UnixNano())
}

func (cr *ClientRenderer) shouldPrioritizePaneOutput(paneID uint32) bool {
	if paneID == 0 || paneID != cr.ActivePaneID() {
		return false
	}
	ts := cr.recentInputUnix.Load()
	if ts == 0 {
		return false
	}
	return cr.clock().Now().Sub(time.Unix(0, ts)) <= cr.renderPriorityWindow
}

// RenderCoalesced runs a select loop that reads messages from msgCh,
// updates the client renderer, and coalesces renders at ~60fps.
// Uses the diff renderer for flicker-free incremental updates. Layout
// changes that move/resize panes clear the previous grid to force a
// full repaint through the diff engine.
func (cr *ClientRenderer) RenderCoalesced(msgCh <-chan *RenderMsg, write func(string)) {
	state := cr.newRenderLoopState()

	var pendingMsg *RenderMsg
	for {
		msg := pendingMsg
		if msg == nil {
			select {
			case next, ok := <-msgCh:
				if !ok {
					return
				}
				msg = next
			case <-cr.renderStop:
				return
			case <-state.renderC:
				cr.renderScheduledFrame(state, write)
				continue
			case <-state.spinnerC:
				next, exit := cr.handleSpinnerTimer(state, msgCh, write)
				if exit {
					return
				}
				pendingMsg = next
				continue
			}
		}
		next, exit := cr.processRenderMsg(state, msg, msgCh, write)
		if exit {
			return
		}
		pendingMsg = next
	}
}

// newRenderLoopState fills in the render loop's timing defaults.
func (cr *ClientRenderer) newRenderLoopState() *clientRenderLoopState {
	if cr.renderPriorityWindow == 0 {
		cr.renderPriorityWindow = config.RenderPriorityWindow
	}
	frameInterval := cr.renderFrameInterval
	if frameInterval == 0 {
		frameInterval = config.RenderFrameInterval
	}
	backgroundInterval := cr.renderBackgroundInterval
	if backgroundInterval == 0 {
		backgroundInterval = config.RenderBackgroundFrameInterval
	}
	typingWindow := cr.renderTypingWindow
	if typingWindow == 0 {
		typingWindow = config.RenderTypingWindow
	}
	state := &clientRenderLoopState{
		clock:               cr.clock(),
		useFull:             os.Getenv("AMUX_RENDER") == "full",
		renderFrameInterval: frameInterval,
		backgroundInterval:  backgroundInterval,
		typingWindow:        typingWindow,
	}
	// The first frame is drawn before the loop starts and may show a spinner.
	state.updateSpinnerTimer(cr.renderer.spinnerCells())
	return state
}

// processRenderMsg runs one render-loop step for msg. Pane output first
// collects the pane output already queued behind it into one batch; the
// message that ended the batch is returned for the next step. exit reports
// that the loop should stop.
func (cr *ClientRenderer) processRenderMsg(state *clientRenderLoopState, msg *RenderMsg, msgCh <-chan *RenderMsg, write func(string)) (next *RenderMsg, exit bool) {
	cr.recordRenderMsgQueueLatency(msg, time.Now())

	if msg.Typ == RenderMsgLocalAction {
		return nil, cr.handleLocalRenderMsg(state, msg, write)
	}
	if msg.Typ == RenderMsgPaneOutput {
		batch, next, closed := collectPaneOutputBatch(msg, msgCh)
		pickup := time.Now()
		for _, queued := range batch[1:] {
			cr.recordRenderMsgQueueLatency(queued, pickup)
		}
		if priority, background, ok := cr.splitPriorityPaneOutputBatch(batch); ok {
			cr.executePaneOutputBatch(state, priority, write)
			cr.executePaneOutputBatch(state, background, write)
		} else {
			cr.executePaneOutputBatch(state, batch, write)
		}
		return next, closed
	}
	return nil, cr.executeRenderEffects(state, cr.handleRenderMsg(msg), write)
}

func wrapSynchronizedFrame(data string) string {
	if data == "" {
		return ""
	}
	return render.SynchronizedUpdateBegin + data + render.SynchronizedUpdateEnd
}

func cloneDirtyPanes(src map[uint32]struct{}) map[uint32]struct{} {
	dst := make(map[uint32]struct{}, len(src))
	for paneID := range src {
		dst[paneID] = struct{}{}
	}
	return dst
}

func (cr *ClientRenderer) syncCopyModeSizes() {
	state := cr.loadState()
	for paneID, cm := range state.ui.copyModes {
		w, h, ok := cr.renderer.PaneSize(paneID)
		if !ok || cm == nil {
			continue
		}
		cm.Resize(w, h)
	}
}

func (cr *ClientRenderer) ShowCommandError(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	result := cr.reduceUI(uiActionSetMessage{message: text})
	cr.emitUIEvents(result.uiEvents)
	return true
}

func (cr *ClientRenderer) ClearCommandFeedback() bool {
	changed, result := updateClientStateValue(cr, func(next *clientSnapshot) (bool, clientUIResult) {
		changed := next.ui.message != ""
		if !changed {
			return false, clientUIResult{}
		}
		return true, next.ui.reduce(uiActionClearMessage{})
	})
	if !changed {
		return false
	}
	cr.emitUIEvents(result.uiEvents)
	return true
}

// EnterCopyMode enters copy mode for the given pane. Thread-safe.
func (cr *ClientRenderer) EnterCopyMode(paneID uint32) {
	result := cr.enterCopyModeResult(paneID)
	cr.emitUIEvents(result.uiEvents)
}

func (cr *ClientRenderer) enterCopyModeResult(paneID uint32) clientUIResult {
	state := cr.loadState()
	if state.ui.copyModes[paneID] != nil {
		return clientUIResult{} // already in copy mode
	}
	buffer, ok := cr.renderer.PaneBufferSnapshotStyled(paneID)
	if !ok {
		return clientUIResult{}
	}
	w, h := buffer.Size()
	cm := copymode.New(buffer, w, h, buffer.cursorRow)
	return cr.reduceUI(uiActionEnterCopyMode{paneID: paneID, mode: cm})
}

// CopyModeForPane returns the copy mode for the given pane, or nil. Thread-safe.
func (cr *ClientRenderer) CopyModeForPane(paneID uint32) *copymode.CopyMode {
	return cr.loadState().ui.copyModes[paneID]
}

// InCopyMode reports whether the pane is currently in copy mode. Thread-safe.
func (cr *ClientRenderer) InCopyMode(paneID uint32) bool {
	return cr.CopyModeForPane(paneID) != nil
}

// ExitCopyMode exits copy mode for the given pane. Thread-safe.
func (cr *ClientRenderer) ExitCopyMode(paneID uint32) {
	result := cr.reduceUI(uiActionExitCopyMode{paneID: paneID})
	cr.emitUIEvents(result.uiEvents)
}

// ActiveCopyMode returns the copy mode for the active pane, or nil. Thread-safe.
func (cr *ClientRenderer) ActiveCopyMode() *copymode.CopyMode {
	activePaneID := cr.renderer.ActivePaneID()
	return cr.loadState().ui.copyModes[activePaneID]
}

// VisibleLayout returns the layout tree currently visible to the user.
func (cr *ClientRenderer) VisibleLayout() *mux.LayoutCell {
	return cr.renderer.VisibleLayout()
}

// WheelScrollCopyMode scrolls a pane already in copy mode without moving its cursor.
func (cr *ClientRenderer) WheelScrollCopyMode(paneID uint32, lines int, up bool) copymode.Action {
	cm := cr.CopyModeForPane(paneID)
	if cm == nil {
		return copymode.ActionNone
	}

	var action copymode.Action
	if up {
		action = cm.WheelScrollUp(lines)
	} else {
		action = cm.WheelScrollDown(lines)
	}

	switch action {
	case copymode.ActionExit:
		cr.ExitCopyMode(paneID)
	case copymode.ActionRedraw:
		cr.markPaneDirty(paneID)
	}
	return action
}

// handleActiveCopyModeInput feeds keyboard input to the active pane's copy
// mode and marks that pane dirty so the result is painted even when the frame
// stays on the dirty-pane fast path.
func (cr *ClientRenderer) handleActiveCopyModeInput(input []byte) bool {
	cm := cr.ActiveCopyMode()
	if cm == nil {
		return false
	}
	paneID := cr.ActivePaneID()
	switch cm.HandleInput(input) {
	case copymode.ActionExit:
		cr.ExitCopyMode(paneID)
	case copymode.ActionYank:
		cr.CopyModeCopySelection(paneID)
	default:
		cr.markPaneDirty(paneID)
	}
	return true
}

// CopyModeSetCursor moves the copy-mode cursor to a viewport-relative position.
func (cr *ClientRenderer) CopyModeSetCursor(paneID uint32, col, row int) copymode.Action {
	cm := cr.CopyModeForPane(paneID)
	if cm == nil {
		return copymode.ActionNone
	}
	action := cm.SetCursor(col, row)
	if action == copymode.ActionRedraw {
		cr.markPaneDirty(paneID)
	}
	return action
}

// CopyModeStartSelection begins a character selection at the current cursor.
func (cr *ClientRenderer) CopyModeStartSelection(paneID uint32) copymode.Action {
	cm := cr.CopyModeForPane(paneID)
	if cm == nil {
		return copymode.ActionNone
	}
	action := cm.StartSelection()
	if action == copymode.ActionRedraw {
		cr.markPaneDirty(paneID)
	}
	return action
}

// CopyModeCopySelection copies the current selection and exits copy mode.
func (cr *ClientRenderer) CopyModeCopySelection(paneID uint32) {
	cm := cr.CopyModeForPane(paneID)
	if cm == nil {
		return
	}
	cr.copyModeCopy(cm)
	cr.ExitCopyMode(paneID)
}

func (cr *ClientRenderer) copyModeCopy(cm *copymode.CopyMode) {
	text, appendCopy := cm.ConsumeCopyText()
	if text == "" {
		text = cm.SelectedText()
	}
	if text == "" {
		return
	}

	text, _ = updateClientStateValue(cr, func(next *clientSnapshot) (string, clientUIResult) {
		if appendCopy {
			next.copyBuffer += text
			return next.copyBuffer, clientUIResult{}
		}
		next.copyBuffer = text
		return text, clientUIResult{}
	})

	if cr.CopyToClipboard != nil {
		cr.CopyToClipboard(text)
	} else {
		copyToClipboardLocal(defaultClipboardDeps(), text)
	}
}

// HandleCaptureRequest processes a capture request forwarded from the server.
// It renders from the client-side emulators and returns a response message.
func (cr *ClientRenderer) HandleCaptureRequest(args []string, agentStatus map[uint32]proto.PaneAgentStatus) *proto.Message {
	if isDebugFramesClientQuery(args) {
		return clientFrameStatsResponse(&cr.frameStats)
	}
	req := caputil.ParseArgs(args)
	if !req.FormatJSON || req.IncludeANSI || req.ColorMap || req.DisplayMode {
		return cr.renderer.HandleCaptureRequest(args, agentStatus)
	}
	if err := caputil.ValidateScreenRequest(req); err != nil {
		return &proto.Message{Type: proto.MsgTypeCaptureResponse, CmdErr: err.Error()}
	}
	if req.PaneRef != "" {
		paneID, err := cr.ResolvePaneID(req.PaneRef)
		if err != nil {
			return &proto.Message{Type: proto.MsgTypeCaptureResponse, CmdErr: err.Error()}
		}
		return &proto.Message{Type: proto.MsgTypeCaptureResponse, CmdOutput: cr.capturePaneJSON(paneID, agentStatus, captureOptionsFor(req)) + "\n"}
	}
	return &proto.Message{Type: proto.MsgTypeCaptureResponse, CmdOutput: cr.captureJSONWith(agentStatus, captureOptionsFor(req)) + "\n"}
}

// clientPaneData adapts an emulator + snapshot metadata for the render.PaneData
// interface, including optional copy mode overlay.
type clientPaneData struct {
	emu mux.TerminalEmulator
	render.PaneMeta
	cm         *copymode.CopyMode // nil when not in copy mode
	hideCursor bool
	caps       proto.ClientCapabilities
	linkHosts  []string // see localLinkHosts
	// rowOffset is the first emulator row shown in the pane's cell. The
	// emulator keeps the pane's size on the server, which can be taller than
	// its cell in a client smaller than the session.
	rowOffset int
}

// paneRowOffset picks which of a pane's emuH rows a cell cellH rows tall
// shows: from the top, scrolled down only as far as it takes to keep the
// cursor in view (a shell prompt at the bottom shows the bottom rows).
func paneRowOffset(emuH, cursorRow, cellH int) int {
	if cellH <= 0 || emuH <= cellH {
		return 0
	}
	return min(max(cursorRow-cellH+1, 0), emuH-cellH)
}

func (c *clientPaneData) suppressCursor(active bool) bool {
	return !active || c.hideCursor
}

func (c *clientPaneData) localCursorHidden() bool {
	return c.cm != nil || c.hideCursor
}

func (c *clientPaneData) RenderScreen(active bool) string {
	var rendered string
	if c.cm != nil {
		rendered = render.RenderPaneViewportANSI(c.cm.ViewportWidth(), c.cm.ViewportHeight(), active, c)
	} else if c.suppressCursor(active) {
		rendered = c.emu.RenderWithoutCursorBlock()
	} else {
		rendered = c.emu.Render()
	}
	if c.cm == nil && c.rowOffset > 0 {
		rendered = dropLeadingLines(rendered, c.rowOffset)
	}
	return filterRenderedANSI(rendered, c.caps)
}

func (c *clientPaneData) CellAt(col, row int, active bool) render.ScreenCell {
	char, link, style, width := c.CellFieldsAt(col, row, active)
	return render.ScreenCell{Char: char, Link: link, Style: style, Width: width}
}

// CellFieldsAt feeds the cell-grid render path. Like filterRenderedANSI on the
// ANSI path, it drops hyperlinks the attached client did not negotiate. It also
// drops this machine's name from file:// links where the terminal needs that.
func (c *clientPaneData) CellFieldsAt(col, row int, active bool) (string, uv.Link, uv.Style, int) {
	char, link, style, width := c.cellFieldsAt(col, row, active)
	return char, dropLocalLinkHost(linkForCapabilities(link, c.caps), c.linkHosts), style, width
}

func (c *clientPaneData) cellFieldsAt(col, row int, active bool) (string, uv.Link, uv.Style, int) {
	if c.cm != nil {
		return render.ScreenCellFieldsFromCopyMode(c.cm.ViewportCellAt(col, row))
	}
	emu := c.emu
	row += c.rowOffset
	cell := emu.CellAt(col, row)
	char, link, style, width := render.CellFieldsFromUV(cell)
	sc := render.ScreenCell{Char: char, Link: link, Style: style, Width: width}
	if c.suppressCursor(active) {
		stripCursorBlock(&sc, emu, col, row)
	}
	return sc.Char, sc.Link, sc.Style, sc.Width
}

// ScrollbackPushed is the pane's count of rows scrolled off the top of its
// screen. The compositor uses the change between frames as a hint for how
// far the pane scrolled, and verifies it against the grids.
func (c *clientPaneData) ScrollbackPushed() uint64 {
	return c.emu.ScrollbackPushed()
}

func (c *clientPaneData) CursorPos() (col, row int) {
	if c.cm != nil {
		return c.cm.CursorPos()
	}
	col, row = c.emu.CursorPosition()
	return col, row - c.rowOffset
}

// dropLeadingLines removes the first n newline-separated lines of s.
func dropLeadingLines(s string, n int) string {
	for ; n > 0; n-- {
		i := strings.IndexByte(s, '\n')
		if i < 0 {
			return ""
		}
		s = s[i+1:]
	}
	return s
}

func (c *clientPaneData) CopyModeOverlay() *proto.ViewportOverlay {
	if c.cm != nil {
		return c.cm.ViewportOverlay()
	}
	return nil
}

func (c *clientPaneData) CursorHidden() bool {
	if c.localCursorHidden() {
		return true // copy mode and pane drag manage cursor visibility locally
	}
	return c.emu.CursorHidden()
}

func (c *clientPaneData) HasCursorBlock() bool {
	if c.localCursorHidden() {
		return false // local cursor suppression strips any emulator cursor block
	}
	return c.emu.HasCursorBlock()
}

func (c *clientPaneData) InCopyMode() bool {
	return c.cm != nil
}
func (c *clientPaneData) CopyModeSearch() string {
	if c.cm != nil {
		return c.cm.SearchBarText()
	}
	return ""
}
