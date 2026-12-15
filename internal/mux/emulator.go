package mux

import (
	"errors"
	"fmt"
	"image/color"
	"io"
	"strings"
	"sync/atomic"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/weill-labs/amux/internal/mouse"
	"github.com/weill-labs/amux/internal/proto"
	"github.com/weill-labs/amux/internal/vt"
)

// TerminalEmulator abstracts a virtual terminal emulator for pane rendering.
// Phase 1 uses Render() for reattach screen reconstruction.
// Phase 2+ will use cell-level access for multi-pane compositing.
type TerminalEmulator interface {
	// Write feeds PTY output data into the emulator.
	Write(data []byte) (int, error)

	// DrainScreenChanges reports whether screen cells changed since the last
	// drain and clears the emulator's internal touched state.
	DrainScreenChanges() bool

	// DrainScreenChangeRows returns changed screen rows since the last drain
	// and clears the emulator's internal touched state.
	DrainScreenChangeRows() []int

	// Read returns terminal responses (DA queries, cursor reports, etc.).
	// These must be drained and written back to the PTY so the shell
	// receives the expected replies. Go's io.Pipe is unbuffered — if
	// Read is not called, Write blocks on the first response.
	Read(p []byte) (int, error)

	// Close stops the emulator and releases any background readers.
	Close() error

	// Render returns the full screen as an ANSI-formatted string.
	Render() string

	// Resize changes the emulator's terminal dimensions.
	Resize(width, height int)

	// Size returns the current width and height.
	Size() (width, height int)

	// Reset clears retained emulator state and restores terminal defaults.
	Reset()

	// CursorPosition returns cursor column and row (0-indexed).
	CursorPosition() (col, row int)

	// CursorPhantom returns true when the cursor is pending autowrap after a
	// printable landed in the last column.
	CursorPhantom() bool

	// CursorHidden returns true if the cursor is hidden.
	CursorHidden() bool

	// TerminalState returns current terminal metadata such as cursor style,
	// colors, hyperlink state, and palette.
	TerminalState() TerminalState

	// ScrollbackLen returns the number of lines in the scrollback buffer.
	ScrollbackLen() int

	// ScrollbackPushed returns the cumulative number of lines pushed into
	// retained scrollback during this emulator's lifetime.
	ScrollbackPushed() uint64

	// ScrollbackClears returns the cumulative number of times retained
	// scrollback was erased (ED 3, RIS, or Reset) during this emulator's
	// lifetime. Callers compare it across writes to notice that history they
	// hold outside the emulator must be dropped too.
	ScrollbackClears() uint64

	// ScrollbackEpoch changes whenever retained scrollback changes other than
	// by appending rows at the end (erased, or rows taken back onto the
	// screen). Incremental readers that track ScrollbackPushed must rebuild
	// when it changes.
	ScrollbackEpoch() uint64

	// ScrollbackLineWrapped reports whether scrollback line y (0=oldest) was
	// soft-wrapped: its text continues on the next line, or on the screen's
	// top row for the newest line.
	ScrollbackLineWrapped(y int) bool

	// ScrollbackLineText returns the plain text of scrollback line y (0=oldest).
	ScrollbackLineText(y int) string

	// ScrollbackBinary returns retained scrollback, with styles,
	// hyperlinks and soft wraps, in the vt scrollback binary format.
	ScrollbackBinary() []byte

	// SeedScrollback puts saved history before retained scrollback: packed
	// rows in the vt scrollback binary format, then plain-text lines.
	// Packed data that fails to decode is left out, and the error says why.
	SeedScrollback(packed []byte, text []string) error

	// AppendScrollback puts rows after retained scrollback, rewrapped at
	// the emulator's width; wrapped[i] reports that row i soft-wraps.
	AppendScrollback(rows []uv.Line, wrapped []bool)

	// ClearScrollback erases retained scrollback, as ED 3 does.
	ClearScrollback()

	// ScrollbackCellAt returns the raw cell at (col, row) in retained
	// scrollback (0=oldest row). ok is false for out-of-bounds.
	ScrollbackCellAt(col, row int) (cell uv.Cell, ok bool)

	// RenderWithoutCursorBlock renders the screen with the cursor cell's
	// reverse-video attribute cleared. Used for inactive pane rendering so
	// app-drawn block cursors don't appear in unfocused panes.
	RenderWithoutCursorBlock() string

	// HasCursorBlock returns true if the screen contains an isolated
	// reverse-video space cell (an app-rendered block cursor).
	HasCursorBlock() bool

	// CursorBlockPosition returns the app-drawn block cursor cell position
	// when one is present. The boolean is false when no isolated block cursor
	// can be identified.
	CursorBlockPosition() (col, row int, ok bool)

	// ScreenLineText returns the plain text of screen line y (0=top row).
	// Continuation cells (Width==0) are skipped, trailing spaces trimmed.
	ScreenLineText(y int) string

	// LineWrapped reports whether screen line y is a soft-wrap continuation.
	LineWrapped(y int) bool

	// ScreenContains returns true if any screen line contains substr.
	ScreenContains(substr string) bool

	// CellAt returns the raw cell at (col, row). Returns nil for out-of-bounds.
	CellAt(col, row int) *uv.Cell

	// IsAltScreen reports whether the pane is currently in alternate-screen mode.
	IsAltScreen() bool

	// MouseProtocol reports the pane's current application mouse-tracking mode.
	MouseProtocol() MouseProtocol

	// EncodeMouse returns the pane-local mouse escape sequence for the event.
	// Returns nil when the pane is not accepting this mouse event.
	EncodeMouse(ev mouse.Event, x, y int) []byte
}

// vtEmulator wraps internal/vt.Emulator.
type vtEmulator struct {
	emu              *vt.Emulator
	w                atomic.Int32
	h                atomic.Int32
	cursorHidden     atomic.Bool
	altScreen        atomic.Bool
	mouseFlags       atomic.Uint32
	scrollbackPushed atomic.Uint64
	scrollbackClears atomic.Uint64
	scrollbackEpoch  atomic.Uint64
	// scrollbackPopFn and scrollbackReflowFn run when rows already in
	// scrollback change: some came back onto the screen, or all were
	// rewrapped.
	scrollbackPopFn    func()
	scrollbackReflowFn func()
	scrollbackClearFn  func()
}

type responsePipeWriteCloser interface {
	CloseWithError(error) error
}

// NewVTEmulatorWithScrollback creates a terminal emulator that keeps at most
// scrollbackLines rows of history (DefaultScrollbackLines when <= 0), under
// the default byte limit.
func NewVTEmulatorWithScrollback(width, height, scrollbackLines int) TerminalEmulator {
	return NewVTEmulatorWithScrollbackLimit(width, height, proto.ScrollbackLinesLimit(scrollbackLines))
}

// NewVTEmulatorWithScrollbackLimit creates a terminal emulator that keeps
// the history limit allows.
func NewVTEmulatorWithScrollbackLimit(width, height int, limit proto.ScrollbackLimit) TerminalEmulator {
	v := &vtEmulator{
		emu: vt.NewEmulator(width, height),
	}
	v.w.Store(int32(width))
	v.h.Store(int32(height))
	if limit.Off {
		v.emu.DisableScrollback()
	} else {
		v.emu.SetScrollbackLimits(limit.LineLimit(), limit.ByteLimit())
	}
	// Track cursor visibility changes so CursorHidden() reflects the
	// application's actual cursor state (e.g. \033[?25l / \033[?25h).
	v.emu.SetCallbacks(vt.Callbacks{
		AltScreen: func(on bool) {
			v.altScreen.Store(on)
		},
		CursorVisibility: func(visible bool) {
			v.cursorHidden.Store(!visible)
		},
		EnableMode: func(mode ansi.Mode) {
			v.setMouseMode(mode, true)
		},
		DisableMode: func(mode ansi.Mode) {
			v.setMouseMode(mode, false)
		},
		ScrollbackPush: func(count, width int) {
			if count > 0 {
				v.scrollbackPushed.Add(uint64(count))
			}
		},
		ScrollbackPop: func(count int) {
			v.scrollbackEpoch.Add(1)
			if v.scrollbackPopFn != nil {
				v.scrollbackPopFn()
			}
		},
		ScrollbackReflow: func() {
			v.scrollbackEpoch.Add(1)
			if v.scrollbackReflowFn != nil {
				v.scrollbackReflowFn()
			}
		},
		ScrollbackClear: func() {
			v.scrollbackClears.Add(1)
			v.scrollbackEpoch.Add(1)
			if v.scrollbackClearFn != nil {
				v.scrollbackClearFn()
			}
		},
	})
	return v
}

func (v *vtEmulator) Write(data []byte) (int, error) {
	return v.emu.Write(data)
}

func (v *vtEmulator) DrainScreenChanges() bool {
	return len(v.DrainScreenChangeRows()) != 0
}

func (v *vtEmulator) DrainScreenChangeRows() []int {
	w, h := v.Size()
	if w <= 0 || h <= 0 {
		return nil
	}
	probe := touchedScreenRowsProbe{
		bounds:  uv.Rect(0, 0, w, h),
		lastRow: -1,
	}
	v.emu.Draw(&probe, probe.bounds)
	return probe.rows
}

func (v *vtEmulator) Read(p []byte) (int, error) {
	return v.emu.Read(p)
}

type touchedScreenRowsProbe struct {
	bounds  uv.Rectangle
	lastRow int
	rows    []int
}

func (p *touchedScreenRowsProbe) Bounds() uv.Rectangle {
	return p.bounds
}

func (p *touchedScreenRowsProbe) CellAt(x, y int) *uv.Cell {
	if x < p.bounds.Min.X || x >= p.bounds.Max.X || y < p.bounds.Min.Y || y >= p.bounds.Max.Y {
		return nil
	}
	return &uv.EmptyCell
}

func (p *touchedScreenRowsProbe) SetCell(x, y int, c *uv.Cell) {
	if x < p.bounds.Min.X || x >= p.bounds.Max.X || y < p.bounds.Min.Y || y >= p.bounds.Max.Y {
		return
	}
	row := y - p.bounds.Min.Y
	if row < 0 || row >= p.bounds.Dy() || row == p.lastRow {
		return
	}
	for _, recorded := range p.rows {
		if recorded == row {
			p.lastRow = row
			return
		}
	}
	p.lastRow = row
	p.rows = append(p.rows, row)
}

func (p *touchedScreenRowsProbe) WidthMethod() uv.WidthMethod {
	return ansi.GraphemeWidth
}

func (v *vtEmulator) Close() error {
	err := v.emu.Close()
	if errors.Is(err, io.ErrClosedPipe) {
		return nil
	}
	return err
}

func (v *vtEmulator) closeResponsePipe(err error) error {
	if err == nil {
		err = io.ErrClosedPipe
	}
	if v == nil || v.emu == nil {
		return nil
	}
	pw, ok := v.emu.InputPipe().(responsePipeWriteCloser)
	if !ok {
		return nil
	}
	return pw.CloseWithError(err)
}

func (v *vtEmulator) Render() string {
	return v.emu.Render()
}

func (v *vtEmulator) Resize(width, height int) {
	v.w.Store(int32(width))
	v.h.Store(int32(height))
	v.emu.Resize(width, height)
}

func (v *vtEmulator) Size() (int, int) {
	return int(v.w.Load()), int(v.h.Load())
}

func (v *vtEmulator) Reset() {
	// RIS returns to the main screen and discards the scrollback.
	_, _ = v.emu.Write([]byte("\x1bc"))
	v.cursorHidden.Store(false)
	v.altScreen.Store(false)
	v.mouseFlags.Store(0)
}

func (v *vtEmulator) CursorPosition() (col, row int) {
	pos := v.emu.CursorPosition()
	return pos.X, pos.Y
}

func (v *vtEmulator) CursorPhantom() bool {
	return v.emu.CursorPhantom()
}

func (v *vtEmulator) CursorHidden() bool {
	return v.cursorHidden.Load()
}

func cursorStyleName(style vt.CursorStyle) string {
	switch style {
	case vt.CursorUnderline:
		return "underline"
	case vt.CursorBar:
		return "bar"
	default:
		return "block"
	}
}

func (v *vtEmulator) TerminalState() TerminalState {
	cursor := v.emu.Cursor()
	palette := make([]color.Color, 256)
	for i := range palette {
		palette[i] = v.emu.IndexedColor(i)
	}
	return TerminalState{
		AltScreen:       v.altScreen.Load(),
		Mouse:           v.MouseProtocol(),
		ForegroundColor: v.emu.ForegroundColor(),
		BackgroundColor: v.emu.BackgroundColor(),
		CursorColor:     v.emu.CursorColor(),
		CursorStyle:     cursorStyleName(cursor.Style),
		CursorBlinking:  !cursor.Steady,
		HyperlinkURL:    cursor.Link.URL,
		HyperlinkParams: cursor.Link.Params,
		Palette:         palette,
	}
}

func (v *vtEmulator) ScrollbackLen() int {
	return v.emu.ScrollbackLen()
}

func (v *vtEmulator) ScrollbackPushed() uint64 {
	return v.scrollbackPushed.Load()
}

func (v *vtEmulator) ScrollbackClears() uint64 {
	return v.scrollbackClears.Load()
}

func (v *vtEmulator) ScrollbackEpoch() uint64 {
	return v.scrollbackEpoch.Load()
}

func (v *vtEmulator) ScrollbackLineWrapped(y int) bool {
	return v.emu.Scrollback().Wrapped(y)
}

func (v *vtEmulator) ScrollbackLineText(y int) string {
	return v.emu.Scrollback().RowText(y)
}

func (v *vtEmulator) ScrollbackBinary() []byte {
	return v.emu.Scrollback().AppendBinary(nil)
}

func (v *vtEmulator) SeedScrollback(packed []byte, text []string) error {
	if len(packed) == 0 && len(text) == 0 {
		return nil
	}
	err := v.emu.SeedScrollback(packed, text)
	// Rows went in before the ones readers already have.
	v.scrollbackEpoch.Add(1)
	return err
}

func (v *vtEmulator) AppendScrollback(rows []uv.Line, wrapped []bool) {
	if len(rows) == 0 {
		return
	}
	v.emu.AppendScrollback(rows, wrapped)
	v.scrollbackPushed.Add(uint64(len(rows)))
	// The rows may have rewrapped, or pushed older rows out.
	v.scrollbackEpoch.Add(1)
}

func (v *vtEmulator) ClearScrollback() {
	v.emu.ClearScrollback()
}

func (v *vtEmulator) ScrollbackCellAt(col, row int) (uv.Cell, bool) {
	sb := v.emu.Scrollback()
	if sb == nil || row < 0 || row >= sb.Len() || col < 0 {
		return uv.Cell{}, false
	}
	return sb.Cell(col, row)
}

// screenLineTextInner extracts plain text from screen row y across w columns.
// Skips continuation cells (Width==0) and trims trailing spaces.
func (v *vtEmulator) screenLineTextInner(w, y int) string {
	var buf strings.Builder
	buf.Grow(w)
	for x := 0; x < w; x++ {
		cell := v.emu.CellAt(x, y)
		if cell == nil {
			buf.WriteByte(' ')
			continue
		}
		if cell.Width == 0 {
			continue
		}
		if cell.Content == "" {
			buf.WriteByte(' ')
		} else {
			buf.WriteString(cell.Content)
		}
	}
	return strings.TrimRight(buf.String(), " ")
}

func (v *vtEmulator) ScreenLineText(y int) string {
	w := int(v.w.Load())
	return v.screenLineTextInner(w, y)
}

func (v *vtEmulator) LineWrapped(y int) bool {
	return v.emu.LineWrapped(y)
}

func (v *vtEmulator) CellAt(col, row int) *uv.Cell {
	return v.emu.CellAt(col, row)
}

func (v *vtEmulator) IsAltScreen() bool {
	return v.altScreen.Load()
}

func (v *vtEmulator) ScreenContains(substr string) bool {
	w, h := int(v.w.Load()), int(v.h.Load())
	// Join all lines without separators — terminal output is a continuous
	// stream and column-boundary wraps are visual, not logical.
	var buf strings.Builder
	buf.Grow(w * h)
	for y := 0; y < h; y++ {
		buf.WriteString(v.screenLineTextInner(w, y))
	}
	return strings.Contains(buf.String(), substr)
}

// NewVTEmulatorWithDrain creates a terminal emulator that automatically
// drains its own response pipe. Suitable for client-side emulators that
// don't have a PTY to forward responses to.
func NewVTEmulatorWithDrain(width, height int) TerminalEmulator {
	return NewVTEmulatorWithDrainAndScrollback(width, height, DefaultScrollbackLines)
}

// NewVTEmulatorWithDrainAndScrollback creates a self-draining emulator with
// an explicit retained scrollback limit.
func NewVTEmulatorWithDrainAndScrollback(width, height, scrollbackLines int) TerminalEmulator {
	return NewVTEmulatorWithDrainAndScrollbackLimit(width, height, proto.ScrollbackLinesLimit(scrollbackLines))
}

// NewVTEmulatorWithDrainAndScrollbackLimit creates a self-draining emulator
// that keeps the history limit allows.
func NewVTEmulatorWithDrainAndScrollbackLimit(width, height int, limit proto.ScrollbackLimit) TerminalEmulator {
	emu := NewVTEmulatorWithScrollbackLimit(width, height, limit)
	go func() {
		buf := make([]byte, 1024)
		for {
			_, err := emu.Read(buf)
			if err != nil {
				return
			}
		}
	}()
	return emu
}

// EmulatorContentLines returns plain-text screen lines from an emulator
// by reading the cell grid directly (no ANSI round-trip).
func EmulatorContentLines(emu TerminalEmulator) []string {
	_, rows := emu.Size()
	result := make([]string, rows)
	for y := 0; y < rows; y++ {
		result[y] = emu.ScreenLineText(y)
	}
	return result
}

// EmulatorScrollbackLines returns retained plain-text scrollback lines from
// oldest to newest.
func EmulatorScrollbackLines(emu TerminalEmulator) []string {
	lines := make([]string, emu.ScrollbackLen())
	for y := range len(lines) {
		lines[y] = emu.ScrollbackLineText(y)
	}
	return lines
}

// EmulatorScrollbackHistoryLines returns retained scrollback rows with their
// tracked source widths. The widths slice is indexed by scrollback row; entries
// beyond its length report zero width (unknown).
func EmulatorScrollbackHistoryLines(emu TerminalEmulator) []CaptureHistoryLine {
	lines := make([]CaptureHistoryLine, emu.ScrollbackLen())
	for y := range len(lines) {
		lines[y] = CaptureHistoryLine{
			Text:    emu.ScrollbackLineText(y),
			Wrapped: emu.ScrollbackLineWrapped(y),
		}
	}
	return lines
}

// EmulatorScrollbackStyledLines returns retained scrollback rows with frozen
// per-cell styling suitable for copy-mode history bootstrap.
func EmulatorScrollbackStyledLines(emu TerminalEmulator) []proto.StyledLine {
	return emulatorScrollbackStyledLinesFrom(emu, 0)
}

// emulatorScrollbackStyledLinesFrom is EmulatorScrollbackStyledLines for the
// rows from start on.
func emulatorScrollbackStyledLinesFrom(emu TerminalEmulator, start int) []proto.StyledLine {
	width, _ := emu.Size()
	start = min(max(start, 0), emu.ScrollbackLen())
	lines := make([]proto.StyledLine, emu.ScrollbackLen()-start)
	for i := range len(lines) {
		y := start + i
		line := proto.StyledLine{
			Text:    emu.ScrollbackLineText(y),
			Cells:   make([]proto.Cell, width),
			Wrapped: emu.ScrollbackLineWrapped(y),
		}
		for x := 0; x < width; x++ {
			cell, ok := emu.ScrollbackCellAt(x, y)
			line.Cells[x] = protoCellFromUVValue(cell, ok)
		}
		lines[i] = line
	}
	return lines
}

// EmulatorContentHistoryLines returns visible screen rows with the width they
// were wrapped at and whether each soft-wraps onto the next row.
func EmulatorContentHistoryLines(emu TerminalEmulator) []CaptureHistoryLine {
	_, rows := emu.Size()
	lines := make([]CaptureHistoryLine, rows)
	for y := 0; y < rows; y++ {
		lines[y] = CaptureHistoryLine{
			Text:    emu.ScreenLineText(y),
			Wrapped: y+1 < rows && emu.LineWrapped(y+1),
		}
	}
	return lines
}

// EmulatorScreenStyledLines returns the visible screen rows with their cells.
func EmulatorScreenStyledLines(emu TerminalEmulator) []proto.StyledLine {
	width, rows := emu.Size()
	lines := make([]proto.StyledLine, rows)
	for y := range rows {
		line := proto.StyledLine{
			Text:  emu.ScreenLineText(y),
			Cells: make([]proto.Cell, width),
		}
		for x := range width {
			cell := emu.CellAt(x, y)
			if cell == nil {
				line.Cells[x] = protoCellFromUVValue(uv.Cell{}, false)
				continue
			}
			line.Cells[x] = protoCellFromUVValue(*cell, true)
		}
		lines[y] = line
	}
	return lines
}

func protoCellFromUVValue(cell uv.Cell, ok bool) proto.Cell {
	if !ok {
		return proto.Cell{Char: " ", Width: 1}
	}
	char := cell.Content
	if char == "" {
		char = " "
	}
	width := cell.Width
	if width < 0 {
		width = 1
	}
	return proto.Cell{
		Char:  char,
		Style: cell.Style,
		Width: width,
	}
}

// RenderWithCursor returns the emulator's screen using explicit cursor
// positioning per row, followed by a final cursor position escape.
// Using CUP sequences per row avoids width-dependent line wrapping that
// causes garbling when wide Unicode characters (block elements, etc.)
// have different widths across emulator instances.
func RenderWithCursor(emu TerminalEmulator) string {
	rendered := emu.Render()
	width, height := emu.Size()
	lines := replayRenderLines(rendered, height)
	col, row := emu.CursorPosition()
	cursorPhantom := emu.CursorPhantom()

	var buf strings.Builder
	if emu.IsAltScreen() {
		buf.WriteString("\x1b[?1049h")
	} else {
		buf.WriteString("\x1b[?1049l")
	}
	if emu.CursorHidden() {
		buf.WriteString("\x1b[?25l")
	} else {
		buf.WriteString("\x1b[?25h")
	}
	buf.WriteString(renderMouseProtocol(emu.MouseProtocol()))
	for i, line := range lines {
		// Position cursor at start of each non-continuation row (CUP is
		// 1-indexed). Continuation rows must replay through autowrap so the
		// emulator restores soft-wrap metadata for future resizes.
		if !emu.LineWrapped(i) {
			buf.WriteString(fmt.Sprintf("\033[%d;1H", i+1))
		}
		line = padReplayLineToWidth(line, replayLineTargetWidth(emu, i, width, height, col, row))
		buf.WriteString(line)
	}

	if cursorPhantom {
		writePhantomCursorReplay(&buf, emu, lines, width, height, col, row)
	} else {
		buf.WriteString(fmt.Sprintf("\033[%d;%dH", row+1, col+1))
	}
	return buf.String()
}

func replayRenderLines(rendered string, height int) []string {
	if height <= 0 {
		return nil
	}
	lines := strings.Split(rendered, "\n")
	if len(lines) > height {
		return lines[:height]
	}
	return lines
}

func writePhantomCursorReplay(
	buf *strings.Builder,
	emu TerminalEmulator,
	lines []string,
	width, height, cursorCol, cursorRow int,
) {
	if width <= 0 || cursorRow < 0 || cursorRow >= len(lines) {
		buf.WriteString(fmt.Sprintf("\033[%d;%dH", cursorRow+1, cursorCol+1))
		return
	}

	start := cursorRow
	for start > 0 && emu.LineWrapped(start) {
		start--
	}
	for line := start; line <= cursorRow; line++ {
		if line == start {
			buf.WriteString(fmt.Sprintf("\033[%d;1H", line+1))
		}
		targetWidth := replayLineTargetWidth(emu, line, width, height, cursorCol, cursorRow)
		if line == cursorRow {
			targetWidth = width
		}
		buf.WriteString(padReplayLineToWidth(lines[line], targetWidth))
	}
}

func replayLineTargetWidth(emu TerminalEmulator, line, width, height, cursorCol, cursorRow int) int {
	if width <= 0 {
		return 0
	}
	if line+1 < height && emu.LineWrapped(line+1) {
		return width
	}
	if emu.LineWrapped(line) {
		if line == cursorRow && cursorCol > 0 {
			return cursorCol
		}
		return 1
	}
	return 0
}

func padReplayLineToWidth(line string, width int) string {
	if width <= 0 {
		return line
	}
	cells := ansi.StringWidth(line)
	if cells >= width {
		return line
	}
	return line + strings.Repeat(" ", width-cells)
}
