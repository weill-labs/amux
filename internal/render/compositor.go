package render

import (
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/mattn/go-runewidth"
	"github.com/muesli/termenv"
	"github.com/weill-labs/amux/internal/config"
	"github.com/weill-labs/amux/internal/mux"
)

// WindowInfo holds metadata about a window for rendering in the global bar.
type WindowInfo struct {
	Index    int
	Name     string
	IsActive bool
	Panes    int
	Zoomed   bool
}

// RenderStats captures lightweight render counters alongside ANSI output.
type RenderStats struct {
	CellsDiffed     int
	PanesComposited int
	SpinnerCells    int // status icons this frame animates
}

// Compositor composes pane content into terminal output.
type Compositor struct {
	width       int
	height      int
	sessionName string
	windows     []WindowInfo
	debug       bool             // when true, BuildGrid creates grids with Debug=true
	TimeNow     func() time.Time // returns current time; nil defaults to time.Now

	// Cached border map — rebuilt only when layout root changes.
	cachedBorderMap  *borderMap
	cachedBorderRoot *mux.LayoutCell
	cachedBorderH    int

	// Previous frame's grid for diff rendering. Nil forces full paint. Once a
	// grid is assigned here it is immutable: dirty rendering must clone it
	// before composing the next frame, allowing prevGridSnap to publish the
	// same owned grid without a second full-cell copy.
	prevGrid          *ScreenGrid
	prevGridSnap      atomic.Pointer[ScreenGrid]
	prevGridLayoutKey string
	prevCursor        cursorRenderState
	// scrollRegions lets diff frames scroll full-width bands of the outer
	// terminal (DECSTBM + SU) instead of rewriting rows that only moved.
	scrollRegions bool
	// scrollPushed holds each pane's ScrollbackPushed count as of the frame
	// that last composed it, for the scroll hint of the next one.
	scrollPushed map[uint32]uint64
	colorProfile termenv.Profile
	iconSet      IconSet
	statusStyle  string
	spinner      spinnerState
}

type cursorRenderState struct {
	visible    bool
	positioned bool
	col        int
	row        int
}

func (s cursorRenderState) equal(other cursorRenderState) bool {
	return s.visible == other.visible &&
		s.positioned == other.positioned &&
		s.col == other.col &&
		s.row == other.row
}

// SetWindows sets the window list for the global bar.
func (c *Compositor) SetWindows(windows []WindowInfo) {
	c.windows = windows
}

// NewCompositor creates a compositor for the given terminal dimensions.
func NewCompositor(width, height int, sessionName string) *Compositor {
	return &Compositor{
		width:        width,
		height:       height,
		sessionName:  sessionName,
		colorProfile: defaultColorProfile,
		iconSet:      DefaultIconSet(),
		statusStyle:  config.StatusStyleCompact,
		// The config default ("auto"); clients apply the user's setting.
		scrollRegions: true,
	}
}

// now returns the current time using the compositor's clock or time.Now.
func (c *Compositor) now() time.Time {
	if c.TimeNow != nil {
		return c.TimeNow()
	}
	return time.Now()
}

// Resize updates the compositor's terminal dimensions.
func (c *Compositor) Resize(width, height int) {
	c.width = width
	c.height = height
	// Invalidate caches — dimensions changed.
	c.cachedBorderMap = nil
	c.cachedBorderRoot = nil
	c.cachedBorderH = 0
	c.clearPrevGrid()
}

// SetSessionName updates the session name shown in the global bar.
func (c *Compositor) SetSessionName(name string) {
	c.sessionName = name
}

// SetColorProfile updates the terminal color profile used for ANSI rendering.
func (c *Compositor) SetColorProfile(profile termenv.Profile) {
	if c.colorProfile == profile {
		return
	}
	c.colorProfile = profile
	c.clearPrevGrid()
}

// ColorProfile reports the compositor's current terminal color profile.
func (c *Compositor) ColorProfile() termenv.Profile {
	return c.colorProfile
}

// SetIconSet updates the human-facing status glyphs used by the compositor.
func (c *Compositor) SetIconSet(icons IconSet) {
	icons = normalizeIconSet(icons)
	if c.iconSet == icons {
		return
	}
	c.iconSet = icons
	c.clearPrevGrid()
}

// IconSet reports the compositor's current human-facing status glyphs.
func (c *Compositor) IconSet() IconSet {
	return normalizeIconSet(c.iconSet)
}

// SetStatusStyle updates the human-facing status bar preset used by the compositor.
func (c *Compositor) SetStatusStyle(style string) {
	style = normalizeStatusStyle(style)
	if c.statusStyle == style {
		return
	}
	c.statusStyle = style
	c.clearPrevGrid()
}

// StatusStyle reports the compositor's current human-facing status bar preset.
func (c *Compositor) StatusStyle() string {
	return normalizeStatusStyle(c.statusStyle)
}

// LayoutHeight returns the height available for the layout tree
// (terminal height minus the global status bar).
func (c *Compositor) LayoutHeight() int {
	return c.height - GlobalBarHeight
}

func (c *Compositor) layoutHeightForHelpBar(overlay *HelpBarOverlay) int {
	layoutHeight := c.LayoutHeight() - helpBarRowCount(overlay)
	if layoutHeight < 0 {
		return 0
	}
	return layoutHeight
}

// RenderFullWithOverlay composes all panes, status lines, and borders into ANSI
// output plus optional client-local overlays. lookup maps pane IDs to their
// rendering data. Client provides emulator-backed adapters; server could
// provide Pane wrappers.
//
// When clearScreen is true the entire terminal is erased before drawing. This
// is required after layout changes (panes move/resize) but should be skipped
// for incremental updates (pane output, copy mode navigation) to avoid flicker.
func (c *Compositor) RenderFullWithOverlay(root *mux.LayoutCell, activePaneID uint32, lookup func(uint32) PaneData, overlay OverlayState, clearScreen ...bool) string {
	out, _ := c.RenderFullWithOverlayStats(root, activePaneID, lookup, overlay, clearScreen...)
	return out
}

func (c *Compositor) RenderFullWithOverlayStats(root *mux.LayoutCell, activePaneID uint32, lookup func(uint32) PaneData, overlay OverlayState, clearScreen ...bool) (string, RenderStats) {
	var buf strings.Builder
	buf.Grow(c.width * c.height * 4) // pre-allocate for typical ANSI output

	// Hide cursor during render to prevent flicker
	buf.WriteString(HideCursor)
	if len(clearScreen) > 0 && clearScreen[0] {
		buf.WriteString(ClearAll)
	}

	// Count panes for global bar
	paneCount := 0
	layoutHeight := c.layoutHeightForHelpBar(overlay.HelpBar)

	// Determine active pane color for borders
	var activeColor string
	if pd := lookup(activePaneID); pd != nil && pd.Color() != "" {
		activeColor = hexToANSIWithProfile(pd.Color(), c.colorProfile)
	} else {
		activeColor = fgHexSequence(config.BlueHex, c.colorProfile)
	}

	// Render each pane's status line and content
	root.Walk(func(cell *mux.LayoutCell) {
		pid := cell.CellPaneID()
		if pid == 0 {
			return
		}
		pd := lookup(pid)
		if pd == nil {
			return
		}
		paneCount++

		isActive := pid == activePaneID
		pressed := overlay.IsPanePressed(pid)

		// Per-pane status line
		renderPaneStatusPressedWithProfileAndIconsAndStyle(&buf, cell, isActive, pressed, pd, c.colorProfile, c.IconSet(), c.StatusStyle())

		// Pane content (shifted down by status line)
		c.renderPaneContentWithLayoutHeight(&buf, cell, isActive, pd, layoutHeight)
	})

	// Draw borders with proper junction characters.
	// Cache the border map — it only changes when the layout root changes.
	// Pointer identity is sufficient: RebuildLayout always allocates a new root,
	// and Resize() explicitly invalidates the cache.
	if c.cachedBorderMap == nil || c.cachedBorderRoot != root || c.cachedBorderH != layoutHeight {
		c.cachedBorderMap = buildBorderMap(root, c.width, layoutHeight)
		c.cachedBorderRoot = root
		c.cachedBorderH = layoutHeight
	}
	renderBorders(&buf, c.cachedBorderMap, activePaneID, activeColor, c.colorProfile)

	if overlay.DropIndicator != nil {
		renderDropIndicator(&buf, overlay.DropIndicator)
	}
	if len(overlay.PaneLabels) > 0 {
		renderPaneOverlayWithProfile(&buf, root, lookup, overlay.PaneLabels, c.colorProfile)
	}

	// Global status bar at bottom
	renderGlobalBarWithProfileAndStyle(&buf, c.sessionName, paneCount, c.width, c.height-1, c.windows, overlay.Message, c.now(), c.colorProfile, c.StatusStyle())
	if overlay.WindowDropIndicator != nil {
		renderWindowDropIndicator(&buf, overlay.WindowDropIndicator, c.height-1, c.colorProfile)
	}
	if overlay.HelpBar != nil {
		renderHelpBarWithProfile(&buf, c.width, c.height, overlay.HelpBar, c.colorProfile)
	}
	if overlay.Chooser != nil {
		renderChooserOverlayWithProfile(&buf, c.width, c.height, overlay.Chooser, c.colorProfile)
	}
	if overlay.TextInput != nil {
		renderTextInputOverlayWithProfile(&buf, c.width, c.height, overlay.TextInput, c.colorProfile)
	}

	// Position cursor and respect the active pane's cursor visibility state.
	// If the application has hidden its cursor (e.g. during streaming output),
	// keep it hidden rather than showing it at a stale position.
	// If the application renders its own block cursor (reverse-video space),
	// hide the terminal cursor to avoid showing two cursors.
	c.spinner = c.planSpinner(root, lookup, overlay, layoutHeight, func(cell *mux.LayoutCell, pd PaneData) (icon, after ScreenCell) {
		pid := cell.CellPaneID()
		return c.statusIconCells(cell, pid == activePaneID, overlay.IsPanePressed(pid), pd)
	})
	if len(c.spinner.icons) > 0 {
		c.spinner.cursor = c.cursorRenderStateForLayoutHeight(root, activePaneID, lookup, layoutHeight)
		buf.WriteString(Reset)
		buf.WriteString(emitDiffWithProfile(c.spinner.painted(), c.colorProfile))
		buf.WriteString(Reset)
	}
	c.renderCursorWithLayoutHeight(&buf, root, activePaneID, lookup, layoutHeight)

	return buf.String(), RenderStats{
		CellsDiffed:     c.width * c.height,
		PanesComposited: paneCount,
		SpinnerCells:    len(c.spinner.icons),
	}
}

// RenderDiffWithOverlayDirtyStats composes all panes into a cell grid, reusing
// cached cells for clean panes when possible, diffs against the previous
// frame, and returns minimal ANSI output for the changed cells plus optional
// client-local overlays. On the first call (or after Resize), prevGrid is nil
// and every cell is emitted.
func (c *Compositor) RenderDiffWithOverlayDirtyStats(
	root *mux.LayoutCell,
	activePaneID uint32,
	lookup func(uint32) PaneData,
	overlay OverlayState,
	dirtyPanes map[uint32]struct{},
	fullRedraw bool,
) (string, RenderStats) {
	layoutHeight := c.layoutHeightForHelpBar(overlay.HelpBar)
	layoutKey := c.layoutReuseKey(root, activePaneID, layoutHeight)
	fullBuild := c.needsFullBuild(layoutKey, fullRedraw)
	newGrid, panesComposited := c.buildGridWithOverlayDirty(root, activePaneID, lookup, overlay, dirtyPanes, fullRedraw)
	var scrollOps []scrollOp
	if c.scrollRegions && !fullBuild && !overlayCoversPanes(overlay) {
		scrollOps = planScrollOps(c.prevGrid, newGrid, c.scrollCandidates(root, lookup, dirtyPanes, layoutHeight))
	}
	c.recordScrollPushes(root, lookup, dirtyPanes, fullBuild)
	changes := DiffGrid(applyScrollOps(c.prevGrid, scrollOps), newGrid)
	spinner := c.planSpinner(root, lookup, overlay, layoutHeight, func(cell *mux.LayoutCell, _ PaneData) (icon, after ScreenCell) {
		return newGrid.Get(cell.X, cell.Y), newGrid.Get(cell.X+1, cell.Y)
	})
	changes = applySpinner(changes, c.spinner, spinner, newGrid)
	c.prevGrid = newGrid
	c.publishPrevGridSnapshot(newGrid)
	c.prevGridLayoutKey = layoutKey
	nextCursor := c.cursorRenderStateForLayoutHeight(root, activePaneID, lookup, layoutHeight)
	cursorChanged := !c.prevCursor.equal(nextCursor)
	c.prevCursor = nextCursor
	spinner.cursor = nextCursor
	c.spinner = spinner

	drawing := len(changes) > 0 || len(scrollOps) > 0
	if !drawing && !cursorChanged {
		return "", RenderStats{
			CellsDiffed:     0,
			PanesComposited: panesComposited,
			SpinnerCells:    len(spinner.icons),
		}
	}

	var buf strings.Builder
	buf.Grow(c.width * c.height) // rough estimate

	if drawing || !nextCursor.visible {
		buf.WriteString(HideCursor)
	}
	// Reset all styles before emitting diffs. The terminal retains the
	// "current style" from the previous frame's last cell write (typically
	// the global bar with bg=surface0). Without a reset, EmitDiff's first
	// StyleDiff(nil → cell) only sets the needed attributes, leaving stale
	// bg/fg from the prior frame to bleed into content cells. Scroll ops
	// need it too: the rows they vacate are filled with the current
	// background. No hyperlink is open here: every frame closes its own.
	if drawing {
		buf.WriteString(Reset)
	}
	writeScrollOps(&buf, scrollOps)
	buf.WriteString(emitDiffWithProfile(changes, c.colorProfile))

	// Position cursor.
	c.renderCursorTransition(&buf, nextCursor, drawing)

	return buf.String(), RenderStats{
		CellsDiffed:     len(changes),
		PanesComposited: panesComposited,
		SpinnerCells:    len(spinner.icons),
	}
}

// SetScrollRegions turns scroll ops in diff frames on or off.
func (c *Compositor) SetScrollRegions(enabled bool) {
	c.scrollRegions = enabled
}

// ScrollRegions reports whether diff frames may use scroll ops.
func (c *Compositor) ScrollRegions() bool {
	return c.scrollRegions
}

// ClearPrevGrid forces a full repaint on the next RenderDiff call.
func (c *Compositor) ClearPrevGrid() {
	c.clearPrevGrid()
}

func (c *Compositor) clearPrevGrid() {
	c.prevGrid = nil
	c.scrollPushed = nil
	c.prevGridSnap.Store(nil)
	c.prevGridLayoutKey = ""
	c.prevCursor = cursorRenderState{}
	c.spinner = spinnerState{}
}

func (c *Compositor) publishPrevGridSnapshot(g *ScreenGrid) {
	c.prevGridSnap.Store(g)
}

func (c *Compositor) layoutReuseKey(root *mux.LayoutCell, activePaneID uint32, layoutHeight int) string {
	if root == nil {
		return ""
	}
	var b strings.Builder
	appendLayoutKeyInt(&b, c.width)
	appendLayoutKeyInt(&b, c.height)
	appendLayoutKeyInt(&b, layoutHeight)
	appendLayoutKeyInt(&b, int(activePaneID))
	root.Walk(func(cell *mux.LayoutCell) {
		if cell.IsLeaf() {
			appendLayoutKeyInt(&b, 1)
		} else {
			appendLayoutKeyInt(&b, 0)
		}
		appendLayoutKeyInt(&b, int(cell.Dir))
		appendLayoutKeyInt(&b, len(cell.Children))
		appendLayoutKeyInt(&b, int(cell.CellPaneID()))
		appendLayoutKeyInt(&b, cell.X)
		appendLayoutKeyInt(&b, cell.Y)
		appendLayoutKeyInt(&b, cell.W)
		appendLayoutKeyInt(&b, cell.H)
	})
	return b.String()
}

func appendLayoutKeyInt(b *strings.Builder, v int) {
	b.WriteString(strconv.Itoa(v))
	b.WriteByte(';')
}

// PrevGridText returns the previous frame's grid as plain text (no ANSI).
// Each row is newline-separated; trailing spaces are trimmed.
// Returns empty string if no previous grid exists (before first render).
func (c *Compositor) PrevGridText() string {
	snap := c.prevGridSnap.Load()
	if snap == nil {
		return ""
	}
	return gridToText(snap)
}

// PrevGridTextRect returns a plain-text crop of the previous frame's published
// grid. The rectangle is clipped to the grid bounds and returns empty if no
// snapshot has been published yet.
func (c *Compositor) PrevGridTextRect(x, y, width, height int) string {
	snap := c.prevGridSnap.Load()
	if snap == nil {
		return ""
	}
	return gridRectToText(snap, x, y, width, height)
}

// gridToText converts a ScreenGrid to plain text with trailing spaces trimmed.
func gridToText(g *ScreenGrid) string {
	var buf strings.Builder
	row := make([]byte, 0, g.Width)
	for y := 0; y < g.Height; y++ {
		if y > 0 {
			buf.WriteByte('\n')
		}
		row = row[:0]
		// Pane status headers are column-aligned UI. Preserve wide-cell
		// continuation slots so capture --display matches the painted grid.
		preserveContinuations := rowHasPaneStatusHeader(g, y)
		for x := 0; x < g.Width; x++ {
			cell := g.Get(x, y)
			if cell.Width == 0 {
				if preserveContinuations {
					row = append(row, ' ')
				}
				continue
			}
			ch := cell.Char
			if ch == "" {
				ch = " "
			}
			row = append(row, ch...)
		}
		buf.WriteString(strings.TrimRight(string(row), " "))
	}
	return buf.String()
}

func gridRectToText(g *ScreenGrid, x, y, width, height int) string {
	if g == nil || width <= 0 || height <= 0 {
		return ""
	}
	startX := max(0, x)
	startY := max(0, y)
	endX := min(g.Width, x+width)
	endY := min(g.Height, y+height)
	if startX >= endX || startY >= endY {
		return ""
	}

	var buf strings.Builder
	row := make([]byte, 0, endX-startX)
	for rowY := startY; rowY < endY; rowY++ {
		if rowY > startY {
			buf.WriteByte('\n')
		}
		row = row[:0]
		for colX := startX; colX < endX; colX++ {
			cell := g.Get(colX, rowY)
			if cell.Width == 0 {
				continue
			}
			ch := cell.Char
			if ch == "" {
				ch = " "
			}
			row = append(row, ch...)
		}
		buf.WriteString(strings.TrimRight(string(row), " "))
	}
	return buf.String()
}

func (c *Compositor) renderCursorWithLayoutHeight(buf *strings.Builder, root *mux.LayoutCell, activePaneID uint32, lookup func(uint32) PaneData, layoutHeight int) {
	state := c.cursorRenderStateForLayoutHeight(root, activePaneID, lookup, layoutHeight)
	if !state.visible {
		return // keep cursor hidden (HideCursor was written at start of render)
	}
	if !state.positioned {
		buf.WriteString(ShowCursor)
		return
	}
	writeCursorTo(buf, state.row, state.col)
	buf.WriteString(ShowCursor)
}

func (c *Compositor) cursorRenderStateForLayoutHeight(root *mux.LayoutCell, activePaneID uint32, lookup func(uint32) PaneData, layoutHeight int) cursorRenderState {
	if activePaneID == 0 {
		return cursorRenderState{visible: true}
	}
	cell := root.FindByPaneID(activePaneID)
	if cell == nil {
		return cursorRenderState{visible: true}
	}
	pd := lookup(activePaneID)
	if pd == nil {
		return cursorRenderState{visible: true}
	}
	if pd.CursorHidden() || pd.HasCursorBlock() {
		return cursorRenderState{}
	}
	col, row := pd.CursorPos()
	// A pane's emulator keeps its size on the server, which can be wider or
	// taller than its cell in a client of another size: a cursor beyond the
	// cell would land in a neighbouring pane.
	if row < 0 || row >= c.visibleContentHeightForLayoutHeight(cell, layoutHeight) || col < 0 || col >= cell.W {
		return cursorRenderState{}
	}
	return cursorRenderState{
		visible:    true,
		positioned: true,
		col:        cell.X + col + 1,
		row:        cell.Y + mux.StatusLineRows + row + 1,
	}
}

func (c *Compositor) renderCursorTransition(buf *strings.Builder, state cursorRenderState, hiddenCursorWritten bool) {
	if !state.visible {
		if !hiddenCursorWritten {
			buf.WriteString(HideCursor)
		}
		return
	}
	if !state.positioned {
		buf.WriteString(ShowCursor)
		return
	}
	buf.WriteString(Reset)
	writeCursorTo(buf, state.row, state.col)
	buf.WriteString(ShowCursor)
}

func (c *Compositor) renderPaneContentWithLayoutHeight(buf *strings.Builder, cell *mux.LayoutCell, active bool, pd PaneData, layoutHeight int) {
	copyOverlay := pd.CopyModeOverlay()
	if c.colorProfile == defaultColorProfile && copyOverlay == nil {
		rendered := pd.RenderScreen(active)
		if canFastBlitPaneContent(rendered, c.visibleContentHeightForLayoutHeight(cell, layoutHeight)) {
			c.blitPaneWithLayoutHeight(buf, cell, rendered, layoutHeight)
			return
		}
	}

	contentH := c.visibleContentHeightForLayoutHeight(cell, layoutHeight)
	for row := 0; row < contentH; row++ {
		rowCells := paneContentRowCells(cell.W, row, active, pd, copyOverlay)
		lastCol := lastPaneContentColumn(rowCells)
		if lastCol < 0 {
			continue
		}

		writeCursorTo(buf, cell.Y+mux.StatusLineRows+row+1, cell.X+1)

		var state emittedCellState
		for col := 0; col <= lastCol; {
			sc := rowCells[col]
			if sc.Width == 0 {
				col++
				continue
			}

			state.transition(buf, sc, c.colorProfile)

			char := sc.Char
			if char == "" {
				char = " "
			}
			buf.WriteString(char)

			w := sc.Width
			if w <= 0 {
				w = 1
			}
			col += w
		}

		state.closeHyperlink(buf)
		// Reset after each rendered row so styled cells cannot bleed when the
		// compositor jumps to a later row with an explicit CUP sequence.
		buf.WriteString(Reset)
	}
}

// Fast replay is safe only when the rendered pane content already matches the
// exact ANSI we want to emit: full-height rows, ASCII text, and plain SGR
// styling. Shortened repaints, OSC-8 hyperlinks, underline metadata, and
// non-ASCII grapheme assembly still need cell-by-cell recomposition.
func canFastBlitPaneContent(rendered string, visibleRows int) bool {
	if visibleRows <= 0 || strings.Count(rendered, "\n")+1 != visibleRows {
		return false
	}
	for i := 0; i < len(rendered); i++ {
		if rendered[i] != '\033' {
			if rendered[i] >= utf8.RuneSelf {
				return false
			}
			continue
		}
		if i+1 < len(rendered) && rendered[i+1] == ']' {
			return false
		}

		cmd, params, n := decodeANSISequence(rendered, i)
		if n <= 0 {
			return false
		}
		if cmd.Final() != 'm' || sgrNeedsPaneContentReserialize(params) {
			return false
		}
		i += n - 1
	}
	return true
}

func sgrNeedsPaneContentReserialize(params ansi.Params) bool {
	for _, param := range params {
		switch param.Param(-1) {
		case 4, 21, 24, 58, 59:
			return true
		}
	}
	return false
}

// blitPaneWithLayoutHeight writes pre-rendered pane rows below the status
// line. This is the fast path for default-profile panes without copy-mode
// overlays, where the pane already has the exact ANSI we want to replay.
func (c *Compositor) blitPaneWithLayoutHeight(buf *strings.Builder, cell *mux.LayoutCell, rendered string, layoutHeight int) {
	lines := strings.Split(rendered, "\n")
	contentH := c.visibleContentHeightForLayoutHeight(cell, layoutHeight)

	for i, line := range lines {
		if i >= contentH {
			break
		}
		if line == "" {
			continue
		}
		row := cell.Y + mux.StatusLineRows + i + 1
		writeCursorTo(buf, row, cell.X+1)
		buf.WriteString(clipLine(line, cell.W))
		buf.WriteString(Reset)
	}
}

func lastPaneContentColumn(row []ScreenCell) int {
	for col := len(row) - 1; col >= 0; col-- {
		cell := row[col]
		if cell.Width == 0 {
			continue
		}
		if cell.Char != " " || !cell.Style.IsZero() {
			return col
		}
	}
	return -1
}

func (c *Compositor) visibleContentHeightForLayoutHeight(cell *mux.LayoutCell, layoutHeight int) int {
	// Match the content rows the PTY was sized to in mux.Window. The status
	// line is rendered separately above the pane content.
	contentH := mux.PaneContentHeight(cell.H)
	maxVisible := layoutHeight - cell.Y - mux.StatusLineRows
	if maxVisible < 0 {
		return 0
	}
	if contentH > maxVisible {
		return maxVisible
	}
	return contentH
}

// clipLine truncates an ANSI-escaped line to at most maxWidth display
// columns, preserving escape sequences that precede the cutoff.
func clipLine(line string, maxWidth int) string {
	displayCols := 0
	i := 0
	for i < len(line) {
		b := line[i]

		// Skip escape sequences — zero visible width
		if b == '\033' {
			i = skipANSISequence(line, i)
			continue
		}

		// Skip control characters
		if b < 0x20 {
			i++
			continue
		}

		r, size := utf8.DecodeRuneInString(line[i:])
		width := runewidth.RuneWidth(r)
		if width < 0 {
			width = 0
		}
		if width > 0 && displayCols+width > maxWidth {
			return line[:i]
		}
		displayCols += width
		i += size
	}
	return line
}

// hexColorCache maps hex color strings (e.g. "f5e0dc") to precomputed
// ANSI truecolor escapes. Read-only after init — unknown colors are
// computed inline via computeANSI (cheap: three ParseUint + one Sprintf).
var hexColorCache = buildHexColorCache()

// lipGlossColorCache maps hex color strings to reusable Lip Gloss colors.
var lipGlossColorCache = buildLipGlossColorCache()

func buildHexColorCache() map[string]string {
	m := make(map[string]string, len(config.AccentColors())+2)
	for _, hex := range config.AccentColors() {
		m[hex] = computeANSI(hex)
	}
	m[config.DimColorHex] = computeANSI(config.DimColorHex)
	m[config.TextColorHex] = computeANSI(config.TextColorHex)
	return m
}

func buildLipGlossColorCache() map[string]lipgloss.Color {
	m := make(map[string]lipgloss.Color, len(config.AccentColors())+4)
	for _, hex := range config.AccentColors() {
		m[hex] = lipgloss.Color("#" + hex)
	}
	m[config.Surface0Hex] = lipgloss.Color("#" + config.Surface0Hex)
	m[config.Surface1Hex] = lipgloss.Color("#" + config.Surface1Hex)
	m[config.DimColorHex] = lipgloss.Color("#" + config.DimColorHex)
	m[config.TextColorHex] = lipgloss.Color("#" + config.TextColorHex)
	return m
}

// computeANSI converts a 6-digit hex color to an ANSI truecolor escape.
func computeANSI(hex string) string {
	return ansi.NewStyle().ForegroundColor(hexToColor(hex)).String()
}

// hexToANSI converts a 6-digit hex color to an ANSI truecolor escape.
// Palette colors are pre-cached at init; unknown colors are computed inline.
func hexToANSI(hex string) string {
	if len(hex) < 6 {
		return DimFg
	}
	if cached, ok := hexColorCache[hex]; ok {
		return cached
	}
	return computeANSI(hex)
}

func hexToANSIWithProfile(hex string, profile termenv.Profile) string {
	if profile == defaultColorProfile {
		return hexToANSI(hex)
	}
	if len(hex) < 6 {
		return fgHexSequence(config.DimColorHex, profile)
	}
	return fgHexSequence(hex, profile)
}

func hexToLipGlossColor(hex string) lipgloss.Color {
	if len(hex) < 6 {
		return lipGlossColorCache[config.DimColorHex]
	}
	if cached, ok := lipGlossColorCache[hex]; ok {
		return cached
	}
	return lipgloss.Color("#" + hex)
}
