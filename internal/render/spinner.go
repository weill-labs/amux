package render

import (
	"slices"
	"sort"
	"strings"

	"github.com/weill-labs/amux/internal/mux"
)

// SpinnerOverlay animates the status icon of every busy pane. The spinner is
// painted over the static icon as a frame is written and is never stored in
// the compositor's grid, so captures always show the static icons.
type SpinnerOverlay struct {
	Step int // the icon set's spinner frame to show, modulo their number
}

// spinnerState is what the spinner last painted on the terminal.
type spinnerState struct {
	glyph  string
	cells  []CellChange // the icon cells, showing glyph
	cursor cursorRenderState
}

// spinnerGlyph returns the icon set's spinner frame for step.
func spinnerGlyph(icons IconSet, step int) string {
	frames := []rune(normalizeIconSet(icons).PaneSpinner)
	if len(frames) == 0 {
		return ""
	}
	return string(frames[((step%len(frames))+len(frames))%len(frames)])
}

// planSpinner lists the visible busy panes' icon cells, with iconAt giving
// each static icon. There are none while an overlay is drawn over the panes,
// since it may hide the icons: they stay static until it closes.
func (c *Compositor) planSpinner(root *mux.LayoutCell, lookup func(uint32) PaneData, overlay OverlayState, layoutHeight int, iconAt func(*mux.LayoutCell, PaneData) ScreenCell) spinnerState {
	if overlay.Spinner == nil || overlayCoversPanes(overlay) {
		return spinnerState{}
	}
	state := spinnerState{glyph: spinnerGlyph(c.iconSet, overlay.Spinner.Step)}
	if state.glyph == "" {
		return spinnerState{}
	}
	root.Walk(func(cell *mux.LayoutCell) {
		pid := cell.CellPaneID()
		// A one-column status line shows "…" instead of the icon.
		if pid == 0 || cell.W < 2 || cell.X >= c.width || cell.Y >= layoutHeight {
			return
		}
		pd := lookup(pid)
		if pd == nil || pd.Idle() {
			return
		}
		icon := iconAt(cell, pd)
		icon.Char = state.glyph
		state.cells = append(state.cells, CellChange{X: cell.X, Y: cell.Y, Cell: icon})
	})
	return state
}

// applySpinner turns the changes between two static grids (in row-major
// order, as DiffGrid returns them) into the changes for a terminal that shows
// prev's spinner and is to show next's.
func applySpinner(changes []CellChange, prev, next spinnerState, grid *ScreenGrid) []CellChange {
	static := changes
	find := func(x, y int) (int, bool) {
		i := sort.Search(len(static), func(i int) bool {
			return static[i].Y > y || (static[i].Y == y && static[i].X >= x)
		})
		return i, i < len(static) && static[i].X == x && static[i].Y == y
	}
	for _, icon := range next.cells {
		if i, ok := find(icon.X, icon.Y); ok {
			changes[i] = icon
		} else if prev.glyph != next.glyph || !prev.covers(icon.X, icon.Y) {
			changes = append(changes, icon)
		}
	}
	for _, icon := range prev.cells {
		if _, ok := find(icon.X, icon.Y); !ok && !next.covers(icon.X, icon.Y) {
			changes = append(changes, CellChange{X: icon.X, Y: icon.Y, Cell: grid.Get(icon.X, icon.Y)})
		}
	}
	return changes
}

func (s spinnerState) covers(x, y int) bool {
	return slices.ContainsFunc(s.cells, func(icon CellChange) bool { return icon.X == x && icon.Y == y })
}

// statusIconCell returns a pane's static status icon, for the full renderer,
// which has no grid to read it from.
func (c *Compositor) statusIconCell(cell *mux.LayoutCell, isActive, pressed bool, pd PaneData) ScreenCell {
	row := NewScreenGrid(cell.W, 1)
	leaf := mux.NewLeafByID(cell.CellPaneID(), 0, 0, cell.W, cell.H)
	buildStatusCellsPressedWithIconsAndStyle(row, leaf, isActive, pressed, pd, c.IconSet(), c.StatusStyle())
	return row.Get(0, 0)
}

// SpinnerCells reports how many status icons the last frame animated.
func (c *Compositor) SpinnerCells() int {
	return len(c.spinner.cells)
}

// RenderSpinnerStep redraws only the icons the last frame animated, showing
// step's spinner frame, and puts the cursor back where that frame left it. It
// composes no panes, and returns nothing if the icons already show step.
func (c *Compositor) RenderSpinnerStep(step int) string {
	glyph := spinnerGlyph(c.iconSet, step)
	if len(c.spinner.cells) == 0 || glyph == c.spinner.glyph {
		return ""
	}
	c.spinner.glyph = glyph
	for i := range c.spinner.cells {
		c.spinner.cells[i].Cell.Char = glyph
	}

	var buf strings.Builder
	if c.spinner.cursor.visible {
		buf.WriteString(HideCursor)
	}
	buf.WriteString(Reset)
	buf.WriteString(emitDiffWithProfile(c.spinner.cells, c.colorProfile))
	c.renderCursorTransition(&buf, c.spinner.cursor, true)
	return buf.String()
}
