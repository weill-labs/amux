package mux

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/weill-labs/amux/internal/mouse"
)

func TestVTEmulatorWriteRender(t *testing.T) {
	t.Parallel()
	emu := NewVTEmulator(80, 24)
	mustWrite(t, emu, []byte("Hello, world!"))

	rendered := emu.Render()
	if !strings.Contains(rendered, "Hello, world!") {
		t.Errorf("Render() = %q, want to contain %q", rendered, "Hello, world!")
	}
}

// Titles with characters in U+2700-U+27FF (UTF-8 E2 9C xx) carry the byte
// 0x9C, the 8-bit C1 String Terminator. It must not end the OSC early and
// leak the rest of the title onto the screen, as Claude Code's spinner titles
// ("✳ ...") did in its prompt box.
func TestVTEmulatorOSCTitleWithUTF8ContinuationByte0x9CDoesNotPrint(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		input string
	}{
		{name: "BEL terminated", input: "ab\r\n\x1b]0;✳ Render package overview\x07cd"},
		{name: "ESC ST terminated", input: "ab\r\n\x1b]2;✻ Working\x1b\\cd"},
		{name: "C1 ST terminated", input: "ab\r\n\x1b]0;✳ x\x9ccd"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			emu := NewVTEmulator(40, 4)
			mustWrite(t, emu, []byte(tt.input))

			got := EmulatorContentLines(emu)[:2]
			want := []string{"ab", "cd"}
			if !slices.Equal(got, want) {
				t.Errorf("screen = %q, want %q", got, want)
			}
		})
	}
}

func TestVTEmulatorSize(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name             string
		initW, initH     int
		resizeW, resizeH int // 0 means no resize
		wantW, wantH     int
	}{
		{"initial 80x24", 80, 24, 0, 0, 80, 24},
		{"initial 120x40", 120, 40, 0, 0, 120, 40},
		{"resize 80x24 to 120x40", 80, 24, 120, 40, 120, 40},
		{"resize 120x40 to 40x10", 120, 40, 40, 10, 40, 10},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			emu := NewVTEmulator(tt.initW, tt.initH)
			if tt.resizeW > 0 {
				emu.Resize(tt.resizeW, tt.resizeH)
			}
			w, h := emu.Size()
			if w != tt.wantW || h != tt.wantH {
				t.Errorf("Size() = (%d, %d), want (%d, %d)", w, h, tt.wantW, tt.wantH)
			}
		})
	}
}

func TestVTEmulatorCloseIgnoresClosedResponsePipe(t *testing.T) {
	t.Parallel()

	emu, ok := NewVTEmulatorWithScrollback(10, 4, DefaultScrollbackLines).(*vtEmulator)
	if !ok {
		t.Fatal("NewVTEmulatorWithScrollback() did not return *vtEmulator")
	}

	if err := emu.closeResponsePipe(nil); err != nil {
		t.Fatalf("closeResponsePipe(nil) = %v, want nil", err)
	}
	if err := emu.Close(); err != nil {
		t.Fatalf("Close() after response pipe close = %v, want nil", err)
	}
}

func TestVTEmulatorCloseResponsePipeNilReceiver(t *testing.T) {
	t.Parallel()

	var emu *vtEmulator
	if err := emu.closeResponsePipe(nil); err != nil {
		t.Fatalf("nil closeResponsePipe(nil) = %v, want nil", err)
	}
}

func TestVTEmulatorRespectsScrollbackLimitUnderFlood(t *testing.T) {
	t.Parallel()

	emu := NewVTEmulatorWithDrainAndScrollback(20, 2, 3)
	for i := 1; i <= 12; i++ {
		mustWrite(t, emu, []byte(fmt.Sprintf("flood-%02d\r\n", i)))
	}

	got := EmulatorScrollbackLines(emu)
	want := []string{"flood-09", "flood-10", "flood-11"}
	if len(got) != len(want) {
		t.Fatalf("scrollback len = %d, want %d: %#v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("scrollback[%d] = %q, want %q; full scrollback=%#v", i, got[i], want[i], got)
		}
	}
}

func TestVTEmulatorDrainScreenChangeRows(t *testing.T) {
	t.Parallel()

	emu := NewVTEmulatorWithDrainAndScrollback(8, 3, DefaultScrollbackLines)
	if got, want := emu.DrainScreenChangeRows(), []int{0, 1, 2}; !slices.Equal(got, want) {
		t.Fatalf("initial DrainScreenChangeRows() = %v, want %v", got, want)
	}

	mustWrite(t, emu, []byte("\x1b[2;3HX"))
	if got, want := emu.DrainScreenChangeRows(), []int{1}; !slices.Equal(got, want) {
		t.Fatalf("DrainScreenChangeRows() after row update = %v, want %v", got, want)
	}
	if got := emu.DrainScreenChangeRows(); len(got) != 0 {
		t.Fatalf("DrainScreenChangeRows() after drain = %v, want none", got)
	}
}

func TestTouchedScreenRowsProbeDeduplicatesNonconsecutiveRows(t *testing.T) {
	t.Parallel()

	probe := touchedScreenRowsProbe{
		bounds:  uv.Rect(0, 0, 8, 3),
		lastRow: -1,
	}
	probe.SetCell(0, 1, &uv.EmptyCell)
	probe.SetCell(0, 2, &uv.EmptyCell)
	probe.SetCell(1, 1, &uv.EmptyCell)

	if got, want := probe.rows, []int{1, 2}; !slices.Equal(got, want) {
		t.Fatalf("rows = %v, want %v", got, want)
	}
}

func TestVTEmulatorScrollbackPushedCountsOverflowRows(t *testing.T) {
	t.Parallel()

	emu := NewVTEmulatorWithDrainAndScrollback(20, 2, 3)
	if got := emu.ScrollbackPushed(); got != 0 {
		t.Fatalf("initial ScrollbackPushed() = %d, want 0", got)
	}

	for i := 1; i <= 4; i++ {
		mustWrite(t, emu, []byte(fmt.Sprintf("line-%02d\r\n", i)))
	}
	before := emu.ScrollbackPushed()
	if before != 3 {
		t.Fatalf("ScrollbackPushed() after 4 lines = %d, want 3", before)
	}
	if got := emu.ScrollbackLen(); got != 3 {
		t.Fatalf("ScrollbackLen() after 4 lines = %d, want capped 3", got)
	}

	for i := 5; i <= 6; i++ {
		mustWrite(t, emu, []byte(fmt.Sprintf("line-%02d\r\n", i)))
	}
	after := emu.ScrollbackPushed()
	if after < before {
		t.Fatalf("ScrollbackPushed() decreased from %d to %d", before, after)
	}
	if got := after - before; got != 2 {
		t.Fatalf("ScrollbackPushed() delta = %d, want 2", got)
	}
}

func TestVTEmulatorScrollbackPushedSurvivesScrollbackClear(t *testing.T) {
	t.Parallel()

	emu := NewVTEmulatorWithDrainAndScrollback(20, 2, 5)
	for i := 1; i <= 4; i++ {
		mustWrite(t, emu, []byte(fmt.Sprintf("line-%02d\r\n", i)))
	}
	before := emu.ScrollbackPushed()
	if before == 0 {
		t.Fatal("expected scrollback pushes before clear")
	}

	mustWrite(t, emu, []byte("\x1b[3J"))

	if got := emu.ScrollbackLen(); got != 0 {
		t.Fatalf("ScrollbackLen() after clear = %d, want 0", got)
	}
	if got := emu.ScrollbackPushed(); got != before {
		t.Fatalf("ScrollbackPushed() after clear = %d, want %d", got, before)
	}
}

func TestVTEmulatorResizeWiderReflowsVisibleRows(t *testing.T) {
	t.Parallel()

	emu := NewVTEmulatorWithDrain(10, 4)
	if _, err := emu.Write([]byte("\033[31m0123456789\033[32mabcdefghij")); err != nil {
		t.Fatalf("Write() error = %v", err)
	}

	before := EmulatorContentLines(emu)
	if got := before[0]; got != "0123456789" {
		t.Fatalf("before resize line 0 = %q, want %q", got, "0123456789")
	}
	if got := before[1]; got != "abcdefghij" {
		t.Fatalf("before resize line 1 = %q, want %q", got, "abcdefghij")
	}

	emu.Resize(20, 4)

	after := EmulatorContentLines(emu)
	if got := after[0]; got != "0123456789abcdefghij" {
		t.Fatalf("after widen line 0 = %q, want %q", got, "0123456789abcdefghij")
	}
	if got := after[1]; got != "" {
		t.Fatalf("after widen line 1 = %q, want blank continuation row", got)
	}

	if cell := emu.CellAt(0, 0); cell == nil || cell.Content != "0" || cell.Style.Fg == nil {
		t.Fatalf("cell (0,0) after widen = %+v, want styled leading cell", cell)
	}
	if cell := emu.CellAt(10, 0); cell == nil || cell.Content != "a" || cell.Style.Fg == nil {
		t.Fatalf("cell (10,0) after widen = %+v, want styled reflowed cell", cell)
	}
	col, row := emu.CursorPosition()
	if col != 0 || row != 1 {
		t.Fatalf("cursor after widen = (%d, %d), want (0, 1)", col, row)
	}
}

func TestVTEmulatorResizeWiderPreservesWideCharContinuations(t *testing.T) {
	t.Parallel()

	emu := NewVTEmulatorWithDrain(4, 4)
	if _, err := emu.Write([]byte("中文")); err != nil {
		t.Fatalf("Write() error = %v", err)
	}

	emu.Resize(8, 4)

	after := EmulatorContentLines(emu)
	if got := after[0]; got != "中文" {
		t.Fatalf("after widen line 0 = %q, want %q", got, "中文")
	}
	if got := after[1]; got != "" {
		t.Fatalf("after widen line 1 = %q, want blank continuation row", got)
	}

	tests := []struct {
		col         int
		wantContent string
		wantWidth   int
	}{
		{col: 0, wantContent: "中", wantWidth: 2},
		{col: 1, wantContent: "", wantWidth: 0},
		{col: 2, wantContent: "文", wantWidth: 2},
		{col: 3, wantContent: "", wantWidth: 0},
	}

	for _, tt := range tests {
		cell := emu.CellAt(tt.col, 0)
		if cell == nil {
			t.Fatalf("CellAt(%d, 0) = nil, want width %d cell", tt.col, tt.wantWidth)
		}
		if cell.Content != tt.wantContent || cell.Width != tt.wantWidth {
			t.Fatalf("CellAt(%d, 0) = {content:%q width:%d}, want {content:%q width:%d}",
				tt.col, cell.Content, cell.Width, tt.wantContent, tt.wantWidth)
		}
	}
}

func BenchmarkVTEmulatorResizePreservationStyledScrollback(b *testing.B) {
	payload := resizePreservationStyledScrollbackPayload(132, 260)

	b.ReportAllocs()
	b.SetBytes(int64(len(payload)))
	for i := 0; i < b.N; i++ {
		emu := NewVTEmulatorWithDrainAndScrollback(132, 24, 512)
		if _, err := emu.Write(payload); err != nil {
			b.Fatalf("Write(): %v", err)
		}
		emu.Resize(80, 24)
		emu.Resize(132, 24)
		if err := emu.Close(); err != nil && !errors.Is(err, io.ErrClosedPipe) {
			b.Fatalf("Close(): %v", err)
		}
	}
}

func resizePreservationStyledScrollbackPayload(width, lines int) []byte {
	const (
		sgrOpen  = "\x1b[48;2;24;28;36m"
		sgrReset = "\x1b[0m"
		prompt   = "PROMPT$ "
	)

	var buf strings.Builder
	// Each line: SGR open + visible cells + SGR reset + CRLF.
	rowBytes := len(sgrOpen) + max(width, len("row-000 ")) + len(sgrReset) + len("\r\n")
	buf.Grow(rowBytes*lines + len(prompt))
	for i := 0; i < lines; i++ {
		fmt.Fprintf(&buf, "%srow-%03d ", sgrOpen, i)
		buf.WriteString(strings.Repeat(" ", max(width-8, 0)))
		buf.WriteString(sgrReset)
		buf.WriteString("\r\n")
	}
	buf.WriteString(prompt)
	return []byte(buf.String())
}

func TestVTEmulatorCursorPosition(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		input   string
		wantCol int
		wantRow int
	}{
		{"after ABCD", "ABCD", 4, 0},
		{"empty", "", 0, 0},
		{"after newline", "hello\r\n", 0, 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			emu := NewVTEmulator(80, 24)
			if tt.input != "" {
				mustWrite(t, emu, []byte(tt.input))
			}
			col, row := emu.CursorPosition()
			if col != tt.wantCol || row != tt.wantRow {
				t.Errorf("CursorPosition() = (%d, %d), want (%d, %d)", col, row, tt.wantCol, tt.wantRow)
			}
		})
	}
}

func TestRenderWithCursor(t *testing.T) {
	t.Parallel()
	emu := NewVTEmulator(80, 24)
	mustWrite(t, emu, []byte("test"))

	result := RenderWithCursor(emu)
	if !strings.Contains(result, "\033[") {
		t.Error("RenderWithCursor should contain ANSI cursor positioning")
	}
}

type trailingNewlineRenderEmulator struct {
	TerminalEmulator
}

func (e trailingNewlineRenderEmulator) Render() string {
	return e.TerminalEmulator.Render() + "\n"
}

func (e trailingNewlineRenderEmulator) LineWrapped(y int) bool {
	_, height := e.Size()
	if y < 0 || y >= height {
		panic(fmt.Sprintf("LineWrapped(%d) out of bounds for height %d", y, height))
	}
	return e.TerminalEmulator.LineWrapped(y)
}

func TestRenderWithCursorIgnoresTrailingRenderNewline(t *testing.T) {
	t.Parallel()

	emu := NewVTEmulatorWithDrain(5, 3)
	mustWrite(t, emu, []byte("abcdeFG"))

	rendered := RenderWithCursor(trailingNewlineRenderEmulator{TerminalEmulator: emu})
	if strings.Contains(rendered, "\x1b[4;1H") {
		t.Fatalf("RenderWithCursor emitted CUP for row past terminal height: %q", rendered)
	}

	roundTrip := NewVTEmulatorWithDrain(5, 3)
	mustWrite(t, roundTrip, []byte(rendered))
	if got := EmulatorContentLines(roundTrip); got[0] != "abcde" || got[1] != "FG" {
		t.Fatalf("round-trip content = %#v, want first rows %q and %q", got, "abcde", "FG")
	}
}

func TestVTEmulatorClampsOversizedVerticalMargins(t *testing.T) {
	t.Parallel()

	emu := NewVTEmulatorWithDrain(10, 4)
	mustWrite(t, emu, []byte("\x1b[1;24r\x1b[H\x1bMok"))

	if !emu.ScreenContains("ok") {
		t.Fatalf("ScreenContains(%q) = false\nrender:\n%s", "ok", emu.Render())
	}
}

func TestVTEmulatorClampsOversizedHorizontalMargins(t *testing.T) {
	t.Parallel()

	emu := NewVTEmulatorWithDrain(5, 4)
	mustWrite(t, emu, []byte("\x1b[?69h\x1b[1;24s\x1b[H\x1b[@x"))

	if !emu.ScreenContains("x") {
		t.Fatalf("ScreenContains(%q) = false\nrender:\n%s", "x", emu.Render())
	}
}

func TestRenderWithCursorRoundTrip(t *testing.T) {
	t.Parallel()
	// Verify that RenderWithCursor output replays correctly into a fresh
	// emulator. Catches width-dependent wrapping with wide Unicode chars
	// (block elements, box drawing) that caused garbled reattach rendering.
	content := []string{
		"           Claude Code v2.1.76",
		" \u2590\u259b\u2588\u2588\u2588\u259c\u258c   Opus 4.6 (1M context)",
		"\u259d\u259c\u2588\u2588\u2588\u2588\u2588\u259b\u2598  Claude Max",
		"  \u2598\u2598 \u259d\u259d    /Users/test",
		"",
		"\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500",
		"\u276f ",
	}

	w, h := 44, 20
	emu1 := NewVTEmulatorWithDrain(w, h)
	for i, line := range content {
		mustWrite(t, emu1, []byte(fmt.Sprintf("\033[%d;1H%s", i+1, line)))
	}

	emu2 := NewVTEmulatorWithDrain(w, h)
	mustWrite(t, emu2, []byte(RenderWithCursor(emu1)))

	lines1 := strings.Split(emu1.Render(), "\n")
	lines2 := strings.Split(emu2.Render(), "\n")

	for i := 0; i < len(lines1) && i < len(lines2); i++ {
		s1 := StripANSI(lines1[i])
		s2 := StripANSI(lines2[i])
		if s1 != s2 {
			t.Errorf("line %d mismatch:\n  orig:   %q\n  replay: %q", i, s1, s2)
		}
	}
}

func TestRenderWithCursorRoundTripPreservesSoftWrapForResize(t *testing.T) {
	t.Parallel()

	const (
		width      = 12
		height     = 4
		wideWidth  = 24
		longOutput = "ABCDEFGHIJKLMNOPQRSTUV"
	)
	emu1 := NewVTEmulatorWithDrain(width, height)
	mustWrite(t, emu1, []byte("\x1b[2J\x1b[H"+longOutput))

	emu2 := NewVTEmulatorWithDrain(width, height)
	mustWrite(t, emu2, []byte(RenderWithCursor(emu1)))

	emu2.Resize(wideWidth, height)
	if got := EmulatorContentLines(emu2)[0]; got != longOutput {
		t.Fatalf("after replay and widen row 0 = %q, want %q", got, longOutput)
	}
}

func TestRenderWithCursorRoundTripPreservesWrappedTrailingSpaces(t *testing.T) {
	t.Parallel()

	const (
		width     = 5
		height    = 4
		wideWidth = 20
		output    = "abc  def"
	)
	emu1 := NewVTEmulatorWithDrain(width, height)
	mustWrite(t, emu1, []byte("\x1b[2J\x1b[H"+output))

	emu2 := NewVTEmulatorWithDrain(width, height)
	mustWrite(t, emu2, []byte(RenderWithCursor(emu1)))

	emu2.Resize(wideWidth, height)
	if got := EmulatorContentLines(emu2)[0]; got != output {
		t.Fatalf("after replay and widen row 0 = %q, want %q", got, output)
	}
}

func TestRenderWithCursorRoundTripPreservesBlankWrappedSpacesAtCursor(t *testing.T) {
	t.Parallel()

	const (
		width     = 5
		height    = 4
		wideWidth = 20
		output    = "abc     "
	)
	emu1 := NewVTEmulatorWithDrain(width, height)
	mustWrite(t, emu1, []byte("\x1b[2J\x1b[H"+output))

	emu2 := NewVTEmulatorWithDrain(width, height)
	mustWrite(t, emu2, []byte(RenderWithCursor(emu1)))
	if !emu2.LineWrapped(1) {
		t.Fatal("after replay LineWrapped(1) = false, want blank space continuation preserved")
	}

	emu2.Resize(wideWidth, height)
	col, row := emu2.CursorPosition()
	if col != len(output) || row != 0 {
		t.Fatalf("after replay and widen cursor = (%d, %d), want (%d, 0)", col, row, len(output))
	}

	mustWrite(t, emu2, []byte("Z"))
	if got := EmulatorContentLines(emu2)[0]; got != output+"Z" {
		t.Fatalf("after replay, widen, and write row 0 = %q, want %q", got, output+"Z")
	}
}

func TestRenderWithCursorRoundTripPreservesBlankWrappedRowsBeforeHardNewline(t *testing.T) {
	t.Parallel()

	const (
		width     = 5
		height    = 5
		wideWidth = 20
	)
	tests := []struct {
		name   string
		output string
	}{
		{name: "single blank continuation", output: "abcde     \r\nNEXT"},
		{name: "second blank continuation", output: "abcdeFGHIJ  \r\nNEXT"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			emu1 := NewVTEmulatorWithDrain(width, height)
			mustWrite(t, emu1, []byte("\x1b[2J\x1b[H"+tt.output))

			emu2 := NewVTEmulatorWithDrain(width, height)
			mustWrite(t, emu2, []byte(RenderWithCursor(emu1)))

			emu1.Resize(wideWidth, height)
			emu2.Resize(wideWidth, height)

			lines1 := EmulatorContentLines(emu1)
			lines2 := EmulatorContentLines(emu2)
			for i := range lines1 {
				if lines1[i] != lines2[i] {
					t.Fatalf("after replay and widen row %d = %q, want %q; all rows=%#v", i, lines2[i], lines1[i], lines2)
				}
			}
			col1, row1 := emu1.CursorPosition()
			col2, row2 := emu2.CursorPosition()
			if col1 != col2 || row1 != row2 {
				t.Fatalf("after replay and widen cursor = (%d, %d), want (%d, %d)", col2, row2, col1, row1)
			}
		})
	}
}

func TestRenderWithCursorRoundTripPreservesPhantomCursorForResize(t *testing.T) {
	t.Parallel()

	const (
		width     = 5
		height    = 4
		wideWidth = 20
	)
	tests := []struct {
		name   string
		output string
	}{
		{name: "full first row", output: "abcde"},
		{name: "full wrapped row", output: "abcdeFGHIJ"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			emu1 := NewVTEmulatorWithDrain(width, height)
			mustWrite(t, emu1, []byte("\x1b[2J\x1b[H"+tt.output))

			emu2 := NewVTEmulatorWithDrain(width, height)
			mustWrite(t, emu2, []byte(RenderWithCursor(emu1)))
			if !emu2.CursorPhantom() {
				t.Fatal("after replay CursorPhantom() = false, want pending autowrap preserved")
			}

			emu1.Resize(wideWidth, height)
			emu2.Resize(wideWidth, height)
			mustWrite(t, emu1, []byte("Z"))
			mustWrite(t, emu2, []byte("Z"))

			lines1 := EmulatorContentLines(emu1)
			lines2 := EmulatorContentLines(emu2)
			for i := range lines1 {
				if lines1[i] != lines2[i] {
					t.Fatalf("after replay, widen, and write row %d = %q, want %q; all rows=%#v", i, lines2[i], lines1[i], lines2)
				}
			}
		})
	}
}

func TestRenderWithCursorRoundTripPreservesHiddenCursor(t *testing.T) {
	t.Parallel()

	emu1 := NewVTEmulatorWithDrain(40, 10)
	mustWrite(t, emu1, []byte("\x1b[?25l"))
	mustWrite(t, emu1, []byte("\x1b[?1049h"))

	emu2 := NewVTEmulatorWithDrain(40, 10)
	mustWrite(t, emu2, []byte(RenderWithCursor(emu1)))

	if !emu1.IsAltScreen() {
		t.Fatal("source IsAltScreen() = false, want true")
	}
	if !emu1.CursorHidden() {
		t.Fatal("source CursorHidden() = false, want true")
	}
	if !emu2.IsAltScreen() {
		t.Fatal("round-trip IsAltScreen() = false, want true")
	}
	if !emu2.CursorHidden() {
		t.Fatal("round-trip CursorHidden() = false, want true")
	}
}

func TestRenderWithCursorRoundTripPreservesMouseProtocol(t *testing.T) {
	t.Parallel()

	emu1 := NewVTEmulatorWithDrain(40, 10)
	mustWrite(t, emu1, []byte("\x1b[?1002h\x1b[?1006h"))

	emu2 := NewVTEmulatorWithDrain(40, 10)
	mustWrite(t, emu2, []byte(RenderWithCursor(emu1)))

	if got := emu1.MouseProtocol(); got.Tracking != MouseTrackingButton || !got.SGR {
		t.Fatalf("source MouseProtocol() = %+v, want button+SGR", got)
	}
	if got := emu2.MouseProtocol(); got.Tracking != MouseTrackingButton || !got.SGR {
		t.Fatalf("round-trip MouseProtocol() = %+v, want button+SGR", got)
	}
}

func TestRenderWithoutCursorBlock(t *testing.T) {
	t.Parallel()

	t.Run("strips isolated reverse-video space", func(t *testing.T) {
		t.Parallel()
		emu := NewVTEmulator(40, 10)
		// Write prompt, then a reverse-video space (simulating a block cursor)
		mustWrite(t, emu, []byte("hello \033[7m \033[m\033[1D"))

		// Normal Render should contain reverse video
		normal := emu.Render()
		if !strings.Contains(normal, "\033[7m") {
			t.Fatal("Render() should contain reverse video sequence")
		}

		// RenderWithoutCursorBlock should strip the isolated reverse-video space
		stripped := emu.RenderWithoutCursorBlock()
		if strings.Contains(stripped, "\033[7m") {
			t.Error("RenderWithoutCursorBlock() should not contain reverse video for cursor block")
		}

		// Normal Render should still work (cells were restored)
		after := emu.Render()
		if !strings.Contains(after, "\033[7m") {
			t.Error("Render() after RenderWithoutCursorBlock should still contain reverse video")
		}
	})

	t.Run("preserves multi-character reverse video", func(t *testing.T) {
		t.Parallel()
		emu := NewVTEmulator(40, 10)
		// Write a selection-like highlight (multiple reverse-video characters)
		mustWrite(t, emu, []byte("\033[7mselected\033[m"))

		stripped := emu.RenderWithoutCursorBlock()
		if !strings.Contains(stripped, "\033[7m") {
			t.Error("RenderWithoutCursorBlock() should preserve multi-char reverse video")
		}
	})

	t.Run("no-op when cursor cell has no reverse video", func(t *testing.T) {
		t.Parallel()
		emu := NewVTEmulator(40, 10)
		mustWrite(t, emu, []byte("hello"))

		normal := emu.Render()
		stripped := emu.RenderWithoutCursorBlock()
		if normal != stripped {
			t.Error("RenderWithoutCursorBlock() should match Render() when no reverse video at cursor")
		}
	})

	t.Run("preserves isolated reverse-video space away from cursor", func(t *testing.T) {
		t.Parallel()
		emu := NewVTEmulator(40, 10)
		mustWrite(t, emu, []byte("hello \033[7m \033[m"))
		mustWrite(t, emu, []byte("\033[1;1H"))

		stripped := emu.RenderWithoutCursorBlock()
		if !strings.Contains(stripped, "\033[7m") {
			t.Fatal("RenderWithoutCursorBlock() should preserve off-cursor reverse video")
		}
	})
}

func TestVTEmulatorResetClearsScreenScrollbackAndModes(t *testing.T) {
	t.Parallel()

	emu := NewVTEmulatorWithDrainAndScrollback(10, 3, 4)
	mustWrite(t, emu, []byte("line-1\r\nline-2\r\nline-3\r\nline-4"))
	mustWrite(t, emu, []byte("\x1b[?1049h\x1b[?1002h\x1b[?1006h\x1b[?25l"))

	if !emu.IsAltScreen() {
		t.Fatal("alternate screen should be enabled before reset")
	}
	if got := emu.MouseProtocol(); got.Tracking != MouseTrackingButton || !got.SGR {
		t.Fatalf("MouseProtocol before reset = %+v, want button+SGR", got)
	}
	if !emu.CursorHidden() {
		t.Fatal("cursor should be hidden before reset")
	}
	if got := emu.ScrollbackLen(); got == 0 {
		t.Fatal("scrollback should contain history before reset")
	}

	emu.Reset()

	if emu.IsAltScreen() {
		t.Fatal("alternate screen should be disabled after reset")
	}
	if got := emu.MouseProtocol(); got.Enabled() || got.SGR {
		t.Fatalf("MouseProtocol after reset = %+v, want disabled", got)
	}
	if emu.CursorHidden() {
		t.Fatal("cursor should be visible after reset")
	}
	if got := emu.ScrollbackLen(); got != 0 {
		t.Fatalf("ScrollbackLen() after reset = %d, want 0", got)
	}
	if col, row := emu.CursorPosition(); col != 0 || row != 0 {
		t.Fatalf("CursorPosition() after reset = (%d, %d), want (0, 0)", col, row)
	}
	if lines := EmulatorContentLines(emu); len(lines) != 3 || lines[0] != "" || lines[1] != "" || lines[2] != "" {
		t.Fatalf("content after reset = %#v, want blank rows", lines)
	}
}

func TestHasCursorBlock(t *testing.T) {
	t.Parallel()

	t.Run("true for isolated reverse-video space", func(t *testing.T) {
		t.Parallel()
		emu := NewVTEmulator(40, 10)
		mustWrite(t, emu, []byte("hello \033[7m \033[m\033[1D"))
		if !emu.HasCursorBlock() {
			t.Error("HasCursorBlock() = false, want true")
		}
	})

	t.Run("false for adjacent reverse-video content", func(t *testing.T) {
		t.Parallel()
		emu := NewVTEmulator(40, 10)
		mustWrite(t, emu, []byte("\033[7mselected\033[m"))
		if emu.HasCursorBlock() {
			t.Error("HasCursorBlock() = true for multi-char reverse video, want false")
		}
	})

	t.Run("false when no reverse video", func(t *testing.T) {
		t.Parallel()
		emu := NewVTEmulator(40, 10)
		mustWrite(t, emu, []byte("hello"))
		if emu.HasCursorBlock() {
			t.Error("HasCursorBlock() = true with no reverse video, want false")
		}
	})

	t.Run("false for isolated reverse-video space away from cursor", func(t *testing.T) {
		t.Parallel()
		emu := NewVTEmulator(40, 10)
		mustWrite(t, emu, []byte("hello \033[7m \033[m"))
		mustWrite(t, emu, []byte("\033[1;1H"))
		if emu.HasCursorBlock() {
			t.Error("HasCursorBlock() = true for off-cursor reverse video, want false")
		}
	})

	t.Run("true for isolated reverse-video space above lower-left reported cursor", func(t *testing.T) {
		t.Parallel()
		emu := NewVTEmulator(40, 10)
		mustWrite(t, emu, []byte("hello \033[7m \033[m"))
		mustWrite(t, emu, []byte("\033[2;1H"))
		if !emu.HasCursorBlock() {
			t.Error("HasCursorBlock() = false with fallback cursor block, want true")
		}
	})
}

func TestRenderWithoutCursorBlockFallsBackFromLowerLeftCursor(t *testing.T) {
	t.Parallel()

	emu := NewVTEmulator(40, 10)
	mustWrite(t, emu, []byte("hello \033[7m \033[m"))
	mustWrite(t, emu, []byte("\033[2;1H"))

	stripped := emu.RenderWithoutCursorBlock()
	if strings.Contains(stripped, "\033[7m") {
		t.Fatal("RenderWithoutCursorBlock() should strip fallback cursor block")
	}

	if normal := emu.Render(); !strings.Contains(normal, "\033[7m") {
		t.Fatal("Render() should preserve reverse-video block after fallback stripping")
	}
}

func TestMouseProtocolTracking(t *testing.T) {
	t.Parallel()

	emu := NewVTEmulator(40, 10)

	if got := emu.MouseProtocol(); got.Enabled() {
		t.Fatalf("mouse protocol should start disabled, got %+v", got)
	}
	if emu.IsAltScreen() {
		t.Fatal("alternate screen should start disabled")
	}

	mustWrite(t, emu, []byte("\x1b[?1049h\x1b[?1000h\x1b[?1006h"))
	got := emu.MouseProtocol()
	if !emu.IsAltScreen() {
		t.Fatal("expected alternate screen to be enabled")
	}
	if got.Tracking != MouseTrackingStandard || !got.SGR {
		t.Fatalf("MouseProtocol = %+v, want standard+SGR", got)
	}

	mustWrite(t, emu, []byte("\x1b[?1000l\x1b[?1002h"))
	got = emu.MouseProtocol()
	if got.Tracking != MouseTrackingButton || !got.SGR {
		t.Fatalf("MouseProtocol after 1002h = %+v, want button+SGR", got)
	}

	mustWrite(t, emu, []byte("\x1b[?1003h"))
	got = emu.MouseProtocol()
	if got.Tracking != MouseTrackingAny {
		t.Fatalf("MouseProtocol after 1003h = %+v, want any", got)
	}

	mustWrite(t, emu, []byte("\x1b[?1003l\x1b[?1002l\x1b[?1006l\x1b[?1049l"))
	got = emu.MouseProtocol()
	if got.Enabled() || got.SGR {
		t.Fatalf("MouseProtocol after reset = %+v, want disabled", got)
	}
	if emu.IsAltScreen() {
		t.Fatal("expected alternate screen to be disabled")
	}
}

func TestEncodeMouse(t *testing.T) {
	t.Parallel()

	emu := NewVTEmulator(40, 10)
	ev := mouse.Event{Button: mouse.ScrollUp, Action: mouse.Press, X: 4, Y: 6}
	if got := emu.EncodeMouse(ev, 4, 6); got != nil {
		t.Fatalf("EncodeMouse without mode = %q, want nil", got)
	}

	mustWrite(t, emu, []byte("\x1b[?1002h\x1b[?1006h"))
	got := string(emu.EncodeMouse(ev, 4, 6))
	if got != "\x1b[<64;5;7M" {
		t.Fatalf("EncodeMouse SGR = %q, want %q", got, "\x1b[<64;5;7M")
	}

	mustWrite(t, emu, []byte("\x1b[?1006l"))
	got = string(emu.EncodeMouse(ev, 4, 6))
	if got != "\x1b[M`%'" {
		t.Fatalf("EncodeMouse X10 = %q, want %q", got, "\x1b[M`%'")
	}
}

func TestScreenLineText(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		input string
		row   int
		want  string
	}{
		{"plain text row 0", "Hello, world!", 0, "Hello, world!"},
		{"colored text", "\033[31mred\033[0m \033[32mgreen\033[0m", 0, "red green"},
		{"second row", "line1\r\nline2", 1, "line2"},
		{"empty row", "hello", 5, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			emu := NewVTEmulatorWithDrain(80, 24)
			mustWrite(t, emu, []byte(tt.input))
			got := emu.ScreenLineText(tt.row)
			if got != tt.want {
				t.Errorf("ScreenLineText(%d) = %q, want %q", tt.row, got, tt.want)
			}
		})
	}
}

func TestScreenLineTextWideChars(t *testing.T) {
	t.Parallel()
	emu := NewVTEmulatorWithDrain(80, 24)
	// CJK character "中" is width 2, occupies 2 cells
	mustWrite(t, emu, []byte("A中B"))
	got := emu.ScreenLineText(0)
	if got != "A中B" {
		t.Errorf("ScreenLineText(0) = %q, want %q", got, "A中B")
	}
}

func TestScreenLineTextGraphemeClusters(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		input         []byte
		wantLine      string
		wantCell0     string
		wantCell0Wide int
	}{
		{
			name:          "combining mark cluster",
			input:         []byte("Λ\u030A1"),
			wantLine:      "Λ\u030A1",
			wantCell0:     "Λ\u030A",
			wantCell0Wide: 1,
		},
		{
			name:          "emoji modifier cluster",
			input:         []byte("👍🏻2"),
			wantLine:      "👍🏻2",
			wantCell0:     "👍🏻",
			wantCell0Wide: 2,
		},
		{
			name:          "zwj emoji cluster",
			input:         []byte("🤷‍♂️3"),
			wantLine:      "🤷‍♂️3",
			wantCell0:     "🤷‍♂️",
			wantCell0Wide: 2,
		},
		{
			name:          "regional indicator flag cluster",
			input:         []byte("🇸🇪4"),
			wantLine:      "🇸🇪4",
			wantCell0:     "🇸🇪",
			wantCell0Wide: 2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			emu := NewVTEmulatorWithDrain(20, 5)
			mustWrite(t, emu, tt.input)

			if got := emu.ScreenLineText(0); got != tt.wantLine {
				t.Fatalf("ScreenLineText(0) = %q, want %q", got, tt.wantLine)
			}

			cell0 := emu.CellAt(0, 0)
			if cell0 == nil {
				t.Fatal("CellAt(0, 0) = nil, want grapheme cluster")
			}
			if cell0.Content != tt.wantCell0 || cell0.Width != tt.wantCell0Wide {
				t.Fatalf("CellAt(0, 0) = {content:%q width:%d}, want {content:%q width:%d}",
					cell0.Content, cell0.Width, tt.wantCell0, tt.wantCell0Wide)
			}

			if tt.wantCell0Wide == 2 {
				cont := emu.CellAt(1, 0)
				if cont == nil {
					t.Fatal("CellAt(1, 0) = nil, want continuation cell")
				}
				if cont.Width != 0 {
					t.Fatalf("CellAt(1, 0).Width = %d, want 0 continuation", cont.Width)
				}
			}
		})
	}
}

func TestScreenLineTextTrailingSpaces(t *testing.T) {
	t.Parallel()
	emu := NewVTEmulatorWithDrain(80, 24)
	mustWrite(t, emu, []byte("hello"))
	got := emu.ScreenLineText(0)
	// Should not have trailing spaces (the remaining 75 columns)
	if got != "hello" {
		t.Errorf("ScreenLineText(0) = %q, want %q", got, "hello")
	}
}

func TestScrollbackCellAt(t *testing.T) {
	t.Parallel()

	emu := NewVTEmulatorWithDrainAndScrollback(20, 1, 10)
	if _, err := emu.Write([]byte("\033[31mred\033[0m\r\nnext")); err != nil {
		t.Fatalf("Write: %v", err)
	}

	cell, ok := emu.ScrollbackCellAt(0, 0)
	if !ok {
		t.Fatal("ScrollbackCellAt(0, 0) ok = false, want styled cell")
	}
	if cell.Content != "r" {
		t.Fatalf("ScrollbackCellAt(0, 0).Content = %q, want %q", cell.Content, "r")
	}
	if cell.Style.Fg == nil {
		t.Fatal("ScrollbackCellAt(0, 0).Style.Fg = nil, want red")
	}
	gotR, gotG, gotB, gotA := cell.Style.Fg.RGBA()
	wantR, wantG, wantB, wantA := ansi.BasicColor(1).RGBA()
	if gotR != wantR || gotG != wantG || gotB != wantB || gotA != wantA {
		t.Fatalf("ScrollbackCellAt(0, 0).Style.Fg = (%d,%d,%d,%d), want (%d,%d,%d,%d)",
			gotR, gotG, gotB, gotA, wantR, wantG, wantB, wantA)
	}
	if got, ok := emu.ScrollbackCellAt(99, 0); ok {
		t.Fatalf("ScrollbackCellAt(99, 0) = %#v, true; want false", got)
	}
	if got, ok := emu.ScrollbackCellAt(-1, 0); ok {
		t.Fatalf("ScrollbackCellAt(-1, 0) = %#v, true; want false", got)
	}
}

func TestScreenContains(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		input  string
		substr string
		want   bool
	}{
		{"match", "hello world", "world", true},
		{"no match", "hello world", "missing", false},
		{"empty substr", "hello", "", true},
		{"colored match", "\033[31mhello\033[0m", "hello", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			emu := NewVTEmulatorWithDrain(80, 24)
			mustWrite(t, emu, []byte(tt.input))
			got := emu.ScreenContains(tt.substr)
			if got != tt.want {
				t.Errorf("ScreenContains(%q) = %v, want %v", tt.substr, got, tt.want)
			}
		})
	}
}

func TestScreenContainsMultiRow(t *testing.T) {
	t.Parallel()
	emu := NewVTEmulatorWithDrain(80, 24)
	mustWrite(t, emu, []byte("first line\r\nsecond line\r\nthird line"))

	if !emu.ScreenContains("second") {
		t.Error("ScreenContains(\"second\") = false, want true")
	}
	if !emu.ScreenContains("third") {
		t.Error("ScreenContains(\"third\") = false, want true")
	}
	if emu.ScreenContains("fourth") {
		t.Error("ScreenContains(\"fourth\") = true, want false")
	}
}

func TestScreenContainsSoftWrap(t *testing.T) {
	t.Parallel()
	// Write a string longer than the terminal width (20 cols). The emulator
	// soft-wraps at column 20, splitting the text across two screen rows.
	// ScreenContains should still find the full substring.
	emu := NewVTEmulatorWithDrain(20, 5)
	mustWrite(t, emu, []byte("cannot attach recursive nesting"))

	if !emu.ScreenContains("recursive nesting") {
		t.Error("ScreenContains should match across soft-wrapped lines")
	}
	// Verify per-line still works for non-wrapped content
	if !emu.ScreenContains("cannot") {
		t.Error("ScreenContains should still match within a single line")
	}
	// Negative case: substring not present at all
	if emu.ScreenContains("missing text") {
		t.Error("ScreenContains should not match absent text")
	}
}

func TestCursorHidden(t *testing.T) {
	t.Parallel()

	t.Run("visible by default", func(t *testing.T) {
		t.Parallel()
		emu := NewVTEmulator(80, 24)
		if emu.CursorHidden() {
			t.Error("CursorHidden() = true on fresh emulator, want false")
		}
	})

	t.Run("hidden after hide sequence", func(t *testing.T) {
		t.Parallel()
		emu := NewVTEmulator(80, 24)
		mustWrite(t, emu, []byte("\033[?25l")) // hide cursor
		if !emu.CursorHidden() {
			t.Error("CursorHidden() = false after \\033[?25l, want true")
		}
	})

	t.Run("visible after show sequence", func(t *testing.T) {
		t.Parallel()
		emu := NewVTEmulator(80, 24)
		mustWrite(t, emu, []byte("\033[?25l")) // hide
		mustWrite(t, emu, []byte("\033[?25h")) // show
		if emu.CursorHidden() {
			t.Error("CursorHidden() = true after \\033[?25h, want false")
		}
	})
}

func TestVTEmulatorED3ErasesHistoryButKeepsScreen(t *testing.T) {
	t.Parallel()

	emu := NewVTEmulatorWithDrainAndScrollback(20, 2, 10)
	mustWrite(t, emu, []byte("old-1\r\nold-2\r\nkeep-1\r\nkeep-2"))
	clearsBefore := emu.ScrollbackClears()

	mustWrite(t, emu, []byte("\x1b[3J"))

	if got := EmulatorScrollbackLines(emu); len(got) != 0 {
		t.Fatalf("scrollback after ED 3 = %q, want empty", got)
	}
	if got, want := EmulatorContentLines(emu), []string{"keep-1", "keep-2"}; !slices.Equal(got, want) {
		t.Fatalf("screen after ED 3 = %q, want %q", got, want)
	}
	if got := emu.ScrollbackClears() - clearsBefore; got != 1 {
		t.Fatalf("ScrollbackClears() delta = %d, want 1", got)
	}
}
