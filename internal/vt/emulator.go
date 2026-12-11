package vt

import (
	"image/color"
	"io"
	"sync/atomic"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/parser"
)

// Logger represents a logger interface.
type Logger interface {
	Printf(format string, v ...any)
}

// Emulator represents a virtual terminal emulator.
type Emulator struct {
	handlers

	// The terminal's indexed 256 colors.
	colors [256]color.Color

	// The Kitty keyboard enhancement stacks for the main and alternate screens.
	kittyKeyboard [2]kittyKeyboardMode

	// Both main and alt screens and a pointer to the currently active screen.
	scrs [2]Screen
	scr  *Screen

	// Character sets
	charsets [4]CharSet

	// log is the logger to use.
	logger Logger

	// terminal default colors.
	defaultFg, defaultBg, defaultCur color.Color
	fgColor, bgColor, curColor       color.Color

	// Terminal modes.
	modes ansi.Modes
	// Modes checked for every character or line, kept in step with modes by
	// setMode so that checking them doesn't cost a map lookup.
	autoWrap, lineFeedNewLine, originMode bool

	// The last written character.
	lastChar rune // either ansi.Rune or ansi.Grapheme
	// The bytes of a grapheme cluster still being composed. Bytes rather than
	// runes, so the segmenter can read the buffer without a conversion on
	// every character.
	grapheme []byte
	// clusters interns the non-ASCII grapheme clusters printed.
	clusters map[string]clusterInfo

	// The ANSI parser to use.
	parser *ansi.Parser
	cb     Callbacks

	// The terminal's icon name and title.
	iconName, title string
	// The current reported working directory. This is not validated.
	cwd string

	// tabstop is the list of tab stops.
	tabstops *uv.TabStops

	// I/O pipes.
	pr *io.PipeReader
	pw *io.PipeWriter

	// The GL and GR character set identifiers.
	gl, gr  int
	gsingle int // temporarily select GL or GR

	// Indicates if the terminal is closed. Atomic, since Read is not
	// serialized with Close by [SafeEmulator].
	closed atomic.Bool

	// atPhantom indicates if the cursor is out of bounds.
	// When true, and a character is written, the cursor is moved to the next line.
	atPhantom bool

	// reference makes the emulator take no fast paths, for tests to compare
	// them with the plain implementations.
	reference bool

	// Synchronized output temporarily buffers PTY output after DECSET ?2026.
	syncOutputActive   bool
	syncOutputBuffer   []byte
	syncOutputDeadline time.Time
	syncOutputTimeout  time.Duration
	now                func() time.Time
}

var _ Terminal = (*Emulator)(nil)

// defaultParserDataSize caps OSC, DCS, SOS, PM, and APC payload data retained
// by each emulator's ANSI parser.
const defaultParserDataSize = 128 * 1024

// NewEmulator creates a new virtual terminal emulator.
func NewEmulator(w, h int) *Emulator {
	t := new(Emulator)
	t.scrs[0] = *NewScreen(w, h)
	t.scrs[1] = *NewScreen(w, h)
	// The alternate screen keeps no history, as in xterm and Ghostty
	// (switchScreen creates it with max_scrollback_bytes = 0). Without this
	// it kept a hidden ring of its own and fired ScrollbackPush for lines
	// that never reached the main screen's scrollback.
	t.scrs[1].SetScrollback(nil)
	t.scr = &t.scrs[0]
	t.scrs[0].cb = &t.cb
	t.scrs[1].cb = &t.cb
	t.parser = ansi.NewParser()
	t.parser.SetParamsSize(parser.MaxParamsSize)
	t.parser.SetDataSize(defaultParserDataSize)
	t.parser.SetHandler(ansi.Handler{
		Print:     t.handlePrint,
		Execute:   t.handleControl,
		HandleCsi: t.handleCsi,
		HandleEsc: t.handleEsc,
		HandleDcs: t.handleDcs,
		HandleOsc: t.handleOsc,
		HandleApc: t.handleApc,
		HandlePm:  t.handlePm,
		HandleSos: t.handleSos,
	})
	t.pr, t.pw = io.Pipe()
	t.resetModes()
	t.tabstops = uv.DefaultTabStops(w)
	t.registerDefaultHandlers()
	t.syncOutputTimeout = defaultSynchronizedOutputTimeout
	t.now = time.Now

	// Default colors
	t.defaultFg = color.White
	t.defaultBg = color.Black
	t.defaultCur = color.White

	return t
}

// SetLogger sets the terminal's logger.
func (e *Emulator) SetLogger(l Logger) {
	e.logger = l
}

// SetCallbacks sets the terminal's callbacks.
func (e *Emulator) SetCallbacks(cb Callbacks) {
	e.cb = cb
	e.scrs[0].cb = &e.cb
	e.scrs[1].cb = &e.cb
}

// Touched returns the touched lines in the current screen buffer.
func (e *Emulator) Touched() []*uv.LineData {
	e.flushExpiredSynchronizedOutput()
	return e.scr.Touched()
}

// LineWrapped reports whether row y is a soft-wrap continuation of the
// previous row.
func (e *Emulator) LineWrapped(y int) bool {
	e.flushExpiredSynchronizedOutput()
	return e.scr.lineWrapped(y)
}

// CursorPhantom reports whether the cursor is in the pending autowrap state
// after printing in the last column.
func (e *Emulator) CursorPhantom() bool {
	e.flushExpiredSynchronizedOutput()
	return e.atPhantom
}

// TouchRow marks the given row as dirty so that the next Draw includes it.
// External compositors use this to force redraw of overlay rows (borders,
// status lines, global bar) that the emulator does not track internally.
func (e *Emulator) TouchRow(y int) {
	e.scr.touchLine(0, y, e.scr.Width())
}

// String returns a string representation of the underlying screen buffer.
func (e *Emulator) String() string {
	e.flushExpiredSynchronizedOutput()
	s := e.scr.buf.String()
	return uv.TrimSpace(s)
}

// Render renders a snapshot of the terminal screen as a string with styles and
// links encoded as ANSI escape codes.
func (e *Emulator) Render() string {
	e.flushExpiredSynchronizedOutput()
	return e.scr.buf.Render()
}

var _ uv.Screen = (*Emulator)(nil)

// Bounds returns the bounds of the terminal.
func (e *Emulator) Bounds() uv.Rectangle {
	e.flushExpiredSynchronizedOutput()
	return e.scr.Bounds()
}

// CellAt returns the current focused screen cell at the given x, y position.
// It returns nil if the cell is out of bounds.
func (e *Emulator) CellAt(x, y int) *uv.Cell {
	e.flushExpiredSynchronizedOutput()
	return e.scr.CellAt(x, y)
}

// SetCell sets the current focused screen cell at the given x, y position.
func (e *Emulator) SetCell(x, y int, c *uv.Cell) {
	e.scr.SetCell(x, y, c)
}

// WidthMethod returns the width method used by the terminal.
func (e *Emulator) WidthMethod() uv.WidthMethod {
	e.flushExpiredSynchronizedOutput()
	if e.isModeSet(ansi.ModeUnicodeCore) {
		return ansi.GraphemeWidth
	}
	return ansi.WcWidth
}

// Draw implements the [uv.Drawable] interface.
//
// It paints only the spans touched since the last draw and then clears them,
// so a host that keeps its own frame between draws repaints just what
// changed. Hosts that rebuild the frame from scratch on every render pass
// must invalidate the screen first, or content drawn earlier will be missing.
func (e *Emulator) Draw(scr uv.Screen, area uv.Rectangle) {
	e.flushExpiredSynchronizedOutput()

	active := e.scr
	width, height := active.Width(), active.Height()
	if width == 0 || height == 0 {
		return
	}

	bg := uv.EmptyCell
	bg.Style.Bg = e.defaultBg
	if e.bgColor != nil {
		bg.Style.Bg = e.bgColor
	}

	active.eachTouchedLine(func(y int, line *uv.LineData) {
		start, end := dirtySpan(line, width)
		if end <= start {
			return
		}

		start = e.expandDirtyStart(y, start)
		row := active.buf.Line(y)

		for x := start; x < end; {
			var cell *uv.Cell
			if row != nil && x >= 0 && x < len(row) {
				cell = &row[x]
			}
			if cell == nil || cell.IsZero() {
				scr.SetCell(x+area.Min.X, y+area.Min.Y, &bg)
				x++
				continue
			}

			w := max(cell.Width, 1)
			if cell.Equal(&uv.EmptyCell) {
				scr.SetCell(x+area.Min.X, y+area.Min.Y, &bg)
				x += w
				continue
			}

			drawCell := cell
			if (drawCell.Style.Bg == nil && e.bgColor != nil) ||
				(drawCell.Style.Fg == nil && e.fgColor != nil) {
				drawCell = cell.Clone()
				if drawCell.Style.Bg == nil && e.bgColor != nil {
					drawCell.Style.Bg = e.bgColor
				}
				if drawCell.Style.Fg == nil && e.fgColor != nil {
					drawCell.Style.Fg = e.fgColor
				}
			}
			scr.SetCell(x+area.Min.X, y+area.Min.Y, drawCell)
			x += w
		}
	})

	active.ClearTouched()
}

func dirtySpan(line *uv.LineData, width int) (start, end int) {
	start = max(line.FirstCell, 0)
	end = min(line.LastCell, width)
	if end <= start && start < width {
		end = start + 1
	}
	return start, end
}

func (e *Emulator) expandDirtyStart(y, start int) int {
	for start > 0 {
		cell := e.CellAt(start, y)
		// A zero cell is the trailing continuation slot of a wide character.
		// Back up until we reach the leading cell so the redraw does not clip it.
		if cell != nil && cell.IsZero() {
			start--
			continue
		}

		left := e.CellAt(start-1, y)
		if left != nil && left.Width > 1 && start-1+left.Width > start {
			start--
			continue
		}

		break
	}
	return start
}

// Height returns the height of the terminal.
func (e *Emulator) Height() int {
	e.flushExpiredSynchronizedOutput()
	return e.scr.Height()
}

// Width returns the width of the terminal.
func (e *Emulator) Width() int {
	e.flushExpiredSynchronizedOutput()
	return e.scr.Width()
}

// CursorPosition returns the terminal's cursor position.
func (e *Emulator) CursorPosition() uv.Position {
	e.flushExpiredSynchronizedOutput()
	x, y := e.scr.CursorPosition()
	return uv.Pos(x, y)
}

// CursorHidden reports whether the cursor is currently hidden. Full-screen
// TUIs hide the cursor constantly, and a host that renders the cursor on
// top of this emulator must respect that or it will show a phantom cursor.
func (e *Emulator) CursorHidden() bool {
	return e.scr.cur.Hidden
}

// CursorStyle returns the current cursor style and whether it is blinking.
func (e *Emulator) CursorStyle() (style CursorStyle, blink bool) {
	return e.scr.cur.Style, !e.scr.cur.Steady
}

// Cursor returns the terminal's current cursor metadata.
func (e *Emulator) Cursor() Cursor {
	return e.scr.Cursor()
}

// Resize resizes the terminal.
func (e *Emulator) Resize(width int, height int) {
	oldWidth := e.Width()
	// Only the main screen reflows. Full-screen programs on the alternate
	// screen redraw for the new size themselves, so it is resized without
	// rewrapping, as Ghostty does (Terminal.resize passes reflow = false).
	e.scrs[1].resizeRows(height)
	e.scrs[1].resizePlain(width, height)
	// The main screen rewraps at the new width with its scrollback, then
	// the height change moves rows between the screen and scrollback
	// (resizeRows), as Ghostty's PageList.resize does. It does so even
	// while the alternate screen is in use, so that it is ready when the
	// program leaves it.
	if width != oldWidth {
		// cursorPhantom only applies to the active screen tracked by e.scr.
		e.scrs[0].reflowWidth(width, e.scr == &e.scrs[0] && e.atPhantom)
		e.tabstops = uv.DefaultTabStops(width)
		e.atPhantom = false
	}
	e.scrs[0].resizeRows(height)

	if e.isModeSet(ansi.ModeInBandResize) {
		_, _ = io.WriteString(e.pw, ansi.InBandResize(e.Height(), e.Width(), 0, 0))
	}
}

// Read reads data from the terminal input buffer.
func (e *Emulator) Read(p []byte) (n int, err error) {
	if e.closed.Load() {
		return 0, io.EOF
	}

	return e.pr.Read(p) //nolint:wrapcheck
}

// Close closes the terminal.
func (e *Emulator) Close() error {
	if !e.closed.CompareAndSwap(false, true) {
		return nil
	}

	return e.pw.CloseWithError(io.EOF) //nolint:wrapcheck
}

// Write writes data to the terminal output buffer.
func (e *Emulator) Write(p []byte) (n int, err error) {
	if e.closed.Load() {
		return 0, io.ErrClosedPipe
	}

	e.flushExpiredSynchronizedOutput()
	if e.syncOutputActive {
		e.bufferSynchronizedOutput(p)
		return len(p), nil
	}
	e.parseBytes(p)
	return len(p), nil
}

// WriteString writes a string to the terminal output buffer.
func (e *Emulator) WriteString(s string) (n int, err error) {
	return e.Write([]byte(s))
}

// InputPipe returns the terminal's input pipe.
// This can be used to send input to the terminal.
func (e *Emulator) InputPipe() io.Writer {
	return e.pw
}

// Paste pastes text into the terminal.
// If bracketed paste mode is enabled, the text is bracketed with the
// appropriate escape sequences.
func (e *Emulator) Paste(text string) {
	e.sendInput(pasteSequence(text, e.isModeSet(ansi.ModeBracketedPaste)))
}

// pasteSequence returns the bytes pasting text sends to the program.
func pasteSequence(text string, bracketed bool) string {
	if bracketed {
		return ansi.BracketedPasteStart + text + ansi.BracketedPasteEnd
	}
	return text
}

// SendText sends arbitrary text to the terminal.
func (e *Emulator) SendText(text string) {
	e.sendInput(text)
}

// sendInput writes s to the input pipe. Empty writes are skipped, as they
// would block until the next read.
func (e *Emulator) sendInput(s string) {
	if s != "" {
		_, _ = io.WriteString(e.pw, s)
	}
}

// SendKeys sends multiple keys to the terminal.
func (e *Emulator) SendKeys(keys ...uv.KeyEvent) {
	for _, k := range keys {
		e.SendKey(k)
	}
}

// ForegroundColor returns the terminal's foreground color. This returns nil if
// the foreground color is not set which means the outer terminal color is
// used.
func (e *Emulator) ForegroundColor() color.Color {
	e.flushExpiredSynchronizedOutput()
	if e.fgColor == nil {
		return e.defaultFg
	}
	return e.fgColor
}

// SetForegroundColor sets the terminal's foreground color.
func (e *Emulator) SetForegroundColor(c color.Color) {
	if c == nil {
		c = e.defaultFg
	}
	e.fgColor = c
	if e.cb.ForegroundColor != nil {
		e.cb.ForegroundColor(c)
	}
}

// SetDefaultForegroundColor sets the terminal's default foreground color.
func (e *Emulator) SetDefaultForegroundColor(c color.Color) {
	if c == nil {
		c = color.White
	}
	e.defaultFg = c
}

// BackgroundColor returns the terminal's background color. This returns nil if
// the background color is not set which means the outer terminal color is
// used.
func (e *Emulator) BackgroundColor() color.Color {
	e.flushExpiredSynchronizedOutput()
	if e.bgColor == nil {
		return e.defaultBg
	}
	return e.bgColor
}

// SetBackgroundColor sets the terminal's background color.
func (e *Emulator) SetBackgroundColor(c color.Color) {
	if c == nil {
		c = e.defaultBg
	}
	e.bgColor = c
	if e.cb.BackgroundColor != nil {
		e.cb.BackgroundColor(c)
	}
}

// SetDefaultBackgroundColor sets the terminal's default background color.
func (e *Emulator) SetDefaultBackgroundColor(c color.Color) {
	if c == nil {
		c = color.Black
	}
	e.defaultBg = c
}

// CursorColor returns the terminal's cursor color. This returns nil if the
// cursor color is not set which means the outer terminal color is used.
func (e *Emulator) CursorColor() color.Color {
	e.flushExpiredSynchronizedOutput()
	if e.curColor == nil {
		return e.defaultCur
	}
	return e.curColor
}

// SetCursorColor sets the terminal's cursor color.
func (e *Emulator) SetCursorColor(c color.Color) {
	if c == nil {
		c = e.defaultCur
	}
	e.curColor = c
	if e.cb.CursorColor != nil {
		e.cb.CursorColor(c)
	}
}

// SetDefaultCursorColor sets the terminal's default cursor color.
func (e *Emulator) SetDefaultCursorColor(c color.Color) {
	if c == nil {
		c = color.White
	}
	e.defaultCur = c
}

// IndexedColor returns a terminal's indexed color. An indexed color is a color
// between 0 and 255.
func (e *Emulator) IndexedColor(i int) color.Color {
	e.flushExpiredSynchronizedOutput()
	if i < 0 || i > 255 {
		return nil
	}

	c := e.colors[i]
	if c == nil {
		// Return the default color.
		return ansi.IndexedColor(i)
	}

	return c
}

// SetIndexedColor sets a terminal's indexed color.
// The index must be between 0 and 255.
func (e *Emulator) SetIndexedColor(i int, c color.Color) {
	if i < 0 || i > 255 {
		return
	}

	e.colors[i] = c
}

// resetTabStops resets the terminal tab stops to the default set.
func (e *Emulator) resetTabStops() {
	e.tabstops = uv.DefaultTabStops(e.Width())
}

func (e *Emulator) logf(format string, v ...any) {
	if e.logger != nil {
		e.logger.Printf(format, v...)
	}
}

// Scrollback returns the scrollback buffer for the main screen.
// Returns nil if the terminal is in alternate screen mode, as the alternate
// screen typically doesn't use scrollback.
func (e *Emulator) Scrollback() *Scrollback {
	e.flushExpiredSynchronizedOutput()
	// Return main screen's scrollback only
	return e.scrs[0].Scrollback()
}

// ScrollbackLen returns the number of lines in the scrollback buffer.
func (e *Emulator) ScrollbackLen() int {
	sb := e.Scrollback()
	if sb == nil {
		return 0
	}
	return sb.Len()
}

// ScrollbackCellAt returns the cell at the given position in the scrollback buffer.
// x is the column, y is the line index (0 = oldest line in scrollback).
// Returns nil if position is out of bounds.
func (e *Emulator) ScrollbackCellAt(x, y int) *uv.Cell {
	sb := e.Scrollback()
	if sb == nil {
		return nil
	}
	return sb.CellAt(x, y)
}

// SetScrollbackSize sets the maximum number of lines in the scrollback buffer.
func (e *Emulator) SetScrollbackSize(maxLines int) {
	e.scrs[0].SetScrollbackSize(maxLines)
}

// SetScrollbackLimits caps the main screen's scrollback at maxLines rows
// (0 means no line limit) and maxBytes of memory (0 means no byte limit).
// Like Ghostty's scrollback-limit, the byte limit evicts whole pages.
func (e *Emulator) SetScrollbackLimits(maxLines int, maxBytes uint64) {
	if e.scrs[0].scrollback == nil {
		e.scrs[0].scrollback = NewScrollback(0)
	}
	e.scrs[0].scrollback.SetLimits(maxLines, maxBytes)
}

// DisableScrollback drops the main screen's scrollback and keeps none from
// now on: rows scrolled off the top are gone.
func (e *Emulator) DisableScrollback() {
	e.scrs[0].SetScrollback(nil)
}

// ClearScrollback clears the scrollback buffer.
func (e *Emulator) ClearScrollback() {
	sb := e.Scrollback()
	if sb != nil {
		sb.Clear()
		if e.cb.ScrollbackClear != nil {
			e.cb.ScrollbackClear()
		}
	}
}

// SeedScrollback puts saved history before the main screen's scrollback:
// first packed, rows in the scrollback binary format, then text, plain
// lines ending in hard line breaks. Both rewrap at the screen's width.
// Packed data that fails to decode is not seeded, and the error says why;
// text is seeded all the same.
func (e *Emulator) SeedScrollback(packed []byte, text []string) error {
	sb := e.scrs[0].Scrollback()
	if sb == nil {
		return nil
	}
	sb.Reflow(e.Width())
	sb.SeedText(text)
	if len(packed) == 0 {
		return nil
	}
	return sb.SeedBinary(packed)
}

// AppendScrollback puts rows after the main screen's scrollback, rewrapped
// at the screen's width; wrapped[i] reports that row i soft-wraps.
func (e *Emulator) AppendScrollback(rows []uv.Line, wrapped []bool) {
	sb := e.scrs[0].Scrollback()
	if sb == nil {
		return
	}
	sb.Reflow(e.Width())
	sb.AppendRows(rows, wrapped)
}

// IsAltScreen returns whether the terminal is in alternate screen mode.
func (e *Emulator) IsAltScreen() bool {
	e.flushExpiredSynchronizedOutput()
	return e.scr == &e.scrs[1]
}
