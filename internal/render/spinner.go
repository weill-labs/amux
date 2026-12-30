package render

import (
	"slices"
	"sort"
	"strings"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/weill-labs/amux/internal/config"
	"github.com/weill-labs/amux/internal/mux"
)

// SpinnerOverlay animates the status icon of every busy pane, in green. The
// spinner is painted over the static icon as a frame is written and is never stored in
// the compositor's grid, so captures always show the static icons.
type SpinnerOverlay struct {
	Step int // the icon set's spinner frame to show, modulo their number
}

// spinnerState is what the spinner last painted on the terminal.
type spinnerState struct {
	glyph  string
	icons  []CellChange // the icon cells, showing glyph
	arrows []CellChange // Powerline arrows out of the icons' green blocks; a tick leaves them alone
	cursor cursorRenderState
}

// painted lists every cell the spinner covers.
func (s spinnerState) painted() []CellChange {
	return slices.Concat(s.icons, s.arrows)
}

// at returns the cell the spinner shows at x, y, if it covers it.
func (s spinnerState) at(x, y int) (ScreenCell, bool) {
	for _, cells := range [][]CellChange{s.icons, s.arrows} {
		for _, ch := range cells {
			if ch.X == x && ch.Y == y {
				return ch.Cell, true
			}
		}
	}
	return ScreenCell{}, false
}

// spinnerGlyph returns the icon set's spinner frame for step.
func spinnerGlyph(icons IconSet, step int) string {
	frames := []rune(normalizeIconSet(icons).PaneSpinner)
	if len(frames) == 0 {
		return ""
	}
	return string(frames[((step%len(frames))+len(frames))%len(frames)])
}

// planSpinner lists the visible busy panes' spinner cells, with staticAt
// giving a pane's static icon and the cell after it. There are none while an
// overlay is drawn over the panes, since it may hide the icons: they stay
// static until it closes.
func (c *Compositor) planSpinner(root *mux.LayoutCell, lookup func(uint32) PaneData, overlay OverlayState, layoutHeight int, staticAt func(*mux.LayoutCell, PaneData) (icon, after ScreenCell)) spinnerState {
	if overlay.Spinner == nil || overlayCoversPanes(overlay) {
		return spinnerState{}
	}
	state := spinnerState{glyph: spinnerGlyph(c.iconSet, overlay.Spinner.Step)}
	if state.glyph == "" {
		return spinnerState{}
	}
	powerline := c.StatusStyle() == config.StatusStylePowerline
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
		icon, after := staticAt(cell, pd)
		icon.Char = state.glyph
		icon.Style = spinnerIconStyle(icon.Style, powerline)
		state.icons = append(state.icons, CellChange{X: cell.X, Y: cell.Y, Cell: icon})
		if !powerline || cell.X+1 >= c.width {
			return
		}
		if arrow, ok := spinnerArrow(icon, after); ok {
			state.arrows = append(state.arrows, CellChange{X: cell.X + 1, Y: cell.Y, Cell: arrow})
		}
	})
	return state
}

// spinnerIconStyle is the spinner's look in place of an icon styled static:
// green on the bar, or dark on a green block in the Powerline style, where
// the block may have the pane's color and that can be green too.
func spinnerIconStyle(static uv.Style, powerline bool) uv.Style {
	green := hexToColor(config.GreenHex)
	if powerline {
		return uv.Style{Fg: hexToColor(config.Surface0Hex), Bg: green, Attrs: uv.AttrBold}
	}
	return uv.Style{Fg: green, Bg: static.Bg, Attrs: uv.AttrBold}
}

// spinnerArrow returns the Powerline arrow that leads from a spinner's green
// block into the block after it. An active pane has a space there, since its
// icon and name share one block. There is no arrow if the next block is just
// as green, or if a narrow pane shows "…" there.
func spinnerArrow(icon, after ScreenCell) (ScreenCell, bool) {
	if after.Char != powerlineRightSeparator && after.Char != " " {
		return ScreenCell{}, false
	}
	if after.Style.Bg == icon.Style.Bg {
		return ScreenCell{}, false
	}
	after.Char = powerlineRightSeparator
	after.Style = uv.Style{Fg: icon.Style.Bg, Bg: after.Style.Bg}
	return after, true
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
	for _, cell := range next.painted() {
		if i, ok := find(cell.X, cell.Y); ok {
			changes[i] = cell
		} else if shown, ok := prev.at(cell.X, cell.Y); !ok || !shown.Equal(cell.Cell) {
			changes = append(changes, cell)
		}
	}
	for _, cell := range prev.painted() {
		_, changed := find(cell.X, cell.Y)
		if _, covered := next.at(cell.X, cell.Y); !changed && !covered {
			changes = append(changes, CellChange{X: cell.X, Y: cell.Y, Cell: grid.Get(cell.X, cell.Y)})
		}
	}
	return changes
}

// statusIconCells returns a pane's static status icon and the cell after it,
// for the full renderer, which has no grid to read them from.
func (c *Compositor) statusIconCells(cell *mux.LayoutCell, isActive, pressed bool, pd PaneData) (icon, after ScreenCell) {
	row := NewScreenGrid(cell.W, 1)
	leaf := mux.NewLeafByID(cell.CellPaneID(), 0, 0, cell.W, cell.H)
	buildStatusCellsPressedWithIconsAndStyle(row, leaf, isActive, pressed, pd, c.IconSet(), c.StatusStyle())
	return row.Get(0, 0), row.Get(1, 0)
}

// SpinnerCells reports how many status icons the last frame animated.
func (c *Compositor) SpinnerCells() int {
	return len(c.spinner.icons)
}

// RenderSpinnerStep redraws only the icons the last frame animated, showing
// step's spinner frame, and puts the cursor back where that frame left it. It
// composes no panes, and returns nothing if the icons already show step.
func (c *Compositor) RenderSpinnerStep(step int) string {
	glyph := spinnerGlyph(c.iconSet, step)
	if len(c.spinner.icons) == 0 || glyph == c.spinner.glyph {
		return ""
	}
	c.spinner.glyph = glyph
	for i := range c.spinner.icons {
		c.spinner.icons[i].Cell.Char = glyph
	}

	var buf strings.Builder
	if c.spinner.cursor.visible {
		buf.WriteString(HideCursor)
	}
	buf.WriteString(Reset)
	buf.WriteString(emitDiffWithProfile(c.spinner.icons, c.colorProfile))
	c.renderCursorTransition(&buf, c.spinner.cursor, true)
	return buf.String()
}
