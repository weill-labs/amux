package render

import (
	"strconv"
	"strings"

	"github.com/weill-labs/amux/internal/mux"
)

// ResetScrollRegion sets the outer terminal's scroll region back to the whole
// screen (DECSTBM with no parameters).
const ResetScrollRegion = "\x1b[r"

// scrollCandidates lists the dirty panes this frame recomposed, with how far
// each one's terminal scrolled since the frame that last composed it.
func (c *Compositor) scrollCandidates(root *mux.LayoutCell, lookup func(uint32) PaneData, dirtyPanes map[uint32]struct{}, layoutHeight int) []scrollCandidate {
	var candidates []scrollCandidate
	root.Walk(func(cell *mux.LayoutCell) {
		pid := cell.CellPaneID()
		if _, dirty := dirtyPanes[pid]; !dirty {
			return
		}
		counter, ok := lookup(pid).(ScrollbackPushCounter)
		if !ok {
			return
		}
		last, seen := c.scrollPushed[pid]
		pushed := counter.ScrollbackPushed()
		if !seen || pushed <= last {
			return
		}
		// The planner ignores shifts as tall as the pane; capping keeps a huge
		// count from overflowing int.
		shift := cell.H
		if delta := pushed - last; delta < uint64(cell.H) {
			shift = int(delta)
		}
		candidates = append(candidates, scrollCandidate{
			X:     cell.X,
			Y:     cell.Y + mux.StatusLineRows,
			W:     cell.W,
			H:     c.visibleContentHeightForLayoutHeight(cell, layoutHeight),
			Shift: shift,
		})
	})
	return candidates
}

// recordScrollPushes notes the push count of every pane this frame composed:
// all of them on a full build, otherwise the dirty ones. Panes that were not
// composed keep the count their grid rows were drawn from.
func (c *Compositor) recordScrollPushes(root *mux.LayoutCell, lookup func(uint32) PaneData, dirtyPanes map[uint32]struct{}, fullBuild bool) {
	if fullBuild {
		c.scrollPushed = nil
	}
	root.Walk(func(cell *mux.LayoutCell) {
		pid := cell.CellPaneID()
		if _, dirty := dirtyPanes[pid]; !dirty && !fullBuild {
			return
		}
		counter, ok := lookup(pid).(ScrollbackPushCounter)
		if !ok {
			return
		}
		if c.scrollPushed == nil {
			c.scrollPushed = make(map[uint32]uint64)
		}
		c.scrollPushed[pid] = counter.ScrollbackPushed()
	})
}

// overlayCoversPanes reports whether a client overlay is drawn over pane
// content this frame. Scroll ops are skipped then: the overlay's rows do not
// move with the pane, so they would break the band anyway.
func overlayCoversPanes(overlay OverlayState) bool {
	return overlay.Chooser != nil || overlay.TextInput != nil || overlay.DropIndicator != nil || len(overlay.PaneLabels) > 0
}

// writeScrollOps scrolls each op's band of the outer terminal. The cursor is
// saved and restored around the ops because setting margins homes it, and
// the margins are reset to the whole screen before anything else is drawn.
func writeScrollOps(buf *strings.Builder, ops []scrollOp) {
	if len(ops) == 0 {
		return
	}
	buf.WriteString("\x1b7")
	for _, op := range ops {
		buf.WriteString("\x1b[")
		buf.WriteString(strconv.Itoa(op.Top + 1))
		buf.WriteByte(';')
		buf.WriteString(strconv.Itoa(op.Bottom))
		buf.WriteString("r\x1b[")
		buf.WriteString(strconv.Itoa(op.N))
		buf.WriteByte('S')
	}
	buf.WriteString(ResetScrollRegion)
	buf.WriteString("\x1b8")
}
