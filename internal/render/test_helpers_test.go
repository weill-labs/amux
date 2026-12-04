package render

import (
	"strings"
	"time"

	"github.com/weill-labs/amux/internal/config"
	"github.com/weill-labs/amux/internal/mux"
)

func (c *Compositor) RenderFull(root *mux.LayoutCell, activePaneID uint32, lookup func(uint32) PaneData, clearScreen ...bool) string {
	return c.RenderFullWithOverlay(root, activePaneID, lookup, OverlayState{}, clearScreen...)
}

func (c *Compositor) RenderDiff(root *mux.LayoutCell, activePaneID uint32, lookup func(uint32) PaneData) string {
	return c.RenderDiffWithOverlayDirty(root, activePaneID, lookup, OverlayState{}, nil, true)
}

func (c *Compositor) RenderDiffWithOverlayDirty(
	root *mux.LayoutCell,
	activePaneID uint32,
	lookup func(uint32) PaneData,
	overlay OverlayState,
	dirtyPanes map[uint32]struct{},
	fullRedraw bool,
) string {
	out, _ := c.RenderDiffWithOverlayDirtyStats(root, activePaneID, lookup, overlay, dirtyPanes, fullRedraw)
	return out
}

func (c *Compositor) renderCursorDiff(buf *strings.Builder, root *mux.LayoutCell, activePaneID uint32, lookup func(uint32) PaneData) {
	c.renderCursorTransition(buf, c.cursorRenderStateForLayoutHeight(root, activePaneID, lookup, c.LayoutHeight()), false)
}

func (c *Compositor) renderPaneContent(buf *strings.Builder, cell *mux.LayoutCell, active bool, pd PaneData) {
	c.renderPaneContentWithLayoutHeight(buf, cell, active, pd, c.LayoutHeight())
}

// EmitDiff produces minimal ANSI output for the given cell changes using the
// default color profile.
func EmitDiff(changes []CellChange) string {
	return emitDiffWithProfile(changes, defaultColorProfile)
}

func renderPaneStatus(buf *strings.Builder, cell *mux.LayoutCell, isActive bool, pd PaneData) {
	renderPaneStatusPressedWithProfileAndIconsAndStyle(buf, cell, isActive, false, pd, defaultColorProfile, DefaultIconSet(), config.StatusStyleCompact)
}

func buildStatusCells(g *ScreenGrid, cell *mux.LayoutCell, isActive bool, pd PaneData) {
	buildStatusCellsPressedWithIconsAndStyle(g, cell, isActive, false, pd, DefaultIconSet(), config.StatusStyleCompact)
}

func renderGlobalBar(buf *strings.Builder, sessionName string, paneCount int, width, yPos int, windows []WindowInfo, message string, now time.Time) {
	renderGlobalBarWithProfileAndStyle(buf, sessionName, paneCount, width, yPos, windows, message, now, defaultColorProfile, config.StatusStyleCompact)
}

func buildGlobalBarCells(g *ScreenGrid, sessionName string, paneCount int, width, yPos int, windows []WindowInfo, message string, now time.Time) {
	buildGlobalBarCellsWithStyle(g, sessionName, paneCount, width, yPos, windows, message, now, config.StatusStyleCompact)
}

func renderPaneOverlay(buf *strings.Builder, root *mux.LayoutCell, lookup func(uint32) PaneData, labels []PaneOverlayLabel) {
	renderPaneOverlayWithProfile(buf, root, lookup, labels, defaultColorProfile)
}

func renderChooserOverlay(buf *strings.Builder, width, height int, overlay *ChooserOverlay) {
	renderChooserOverlayWithProfile(buf, width, height, overlay, defaultColorProfile)
}

func renderTextInputOverlay(buf *strings.Builder, width, height int, overlay *TextInputOverlay) {
	renderTextInputOverlayWithProfile(buf, width, height, overlay, defaultColorProfile)
}

func (c *Compositor) LastGrid() *ScreenGrid {
	return c.prevGrid
}

func (g *ScreenGrid) OOBWrites() []OOBWrite {
	return g.oobWrites
}
