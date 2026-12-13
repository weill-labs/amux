package client

import (
	"github.com/weill-labs/amux/internal/copymode"
	"github.com/weill-labs/amux/internal/render"
)

type clientSnapshot struct {
	ui         clientUIState
	copyBuffer string
}

func newClientSnapshot() *clientSnapshot {
	return &clientSnapshot{
		ui: newClientUIState(),
	}
}

func cloneClientSnapshot(prev *clientSnapshot) clientSnapshot {
	next := clientSnapshot{
		ui:         cloneClientUIState(prev.ui),
		copyBuffer: prev.copyBuffer,
	}
	return next
}

func cloneClientUIState(src clientUIState) clientUIState {
	dst := src
	dst.copyModes = make(map[uint32]*copymode.CopyMode, len(src.copyModes))
	for paneID, mode := range src.copyModes {
		dst.copyModes[paneID] = mode
	}
	dst.dirtyPanes = make(map[uint32]struct{}, len(src.dirtyPanes))
	for paneID := range src.dirtyPanes {
		dst.dirtyPanes[paneID] = struct{}{}
	}
	dst.displayPanes = cloneDisplayPanesState(src.displayPanes)
	dst.chooser = cloneChooserState(src.chooser)
	dst.paneDrag = clonePaneDragOverlayState(src.paneDrag)
	dst.renamePrompt = cloneRenamePromptState(src.renamePrompt)
	dst.helpBar = cloneHelpBarState(src.helpBar)
	return dst
}

func cloneChooserState(src *chooserState) *chooserState {
	if src == nil {
		return nil
	}
	dst := *src
	if src.items != nil {
		dst.items = append([]chooserItem(nil), src.items...)
	}
	return &dst
}

func cloneDisplayPanesState(src *displayPanesState) *displayPanesState {
	if src == nil {
		return nil
	}
	dst := &displayPanesState{
		labels:  append([]render.PaneOverlayLabel(nil), src.labels...),
		targets: make(map[byte]uint32, len(src.targets)),
	}
	for key, paneID := range src.targets {
		dst.targets[key] = paneID
	}
	return dst
}

func clonePaneDragOverlayState(src *paneDragOverlayState) *paneDragOverlayState {
	if src == nil {
		return nil
	}
	dst := *src
	if src.indicator != nil {
		indicator := *src.indicator
		dst.indicator = &indicator
	}
	return &dst
}

func cloneHelpBarState(src *helpBarState) *helpBarState {
	if src == nil {
		return nil
	}
	dst := *src
	if src.sections != nil {
		dst.sections = append(dst.sections[:0:0], src.sections...)
	}
	return &dst
}

func (cr *ClientRenderer) loadState() *clientSnapshot {
	return cr.state.Load()
}

func (cr *ClientRenderer) updateState(apply func(*clientSnapshot) clientUIResult) clientUIResult {
	for {
		prev := cr.loadState()
		next := cloneClientSnapshot(prev)
		result := apply(&next)
		if cr.state.CompareAndSwap(prev, &next) {
			return result
		}
	}
}

func updateClientStateValue[T any](cr *ClientRenderer, apply func(*clientSnapshot) (T, clientUIResult)) (T, clientUIResult) {
	for {
		prev := cr.loadState()
		next := cloneClientSnapshot(prev)
		value, result := apply(&next)
		if cr.state.CompareAndSwap(prev, &next) {
			return value, result
		}
	}
}

// markPaneDirty schedules a repaint of one pane for local state changes
// (copy-mode cursor, selection, scroll) that arrive without pane output.
func (cr *ClientRenderer) markPaneDirty(paneID uint32) {
	cr.updateState(func(next *clientSnapshot) clientUIResult {
		next.ui.markPaneDirty(paneID)
		return clientUIResult{}
	})
}
