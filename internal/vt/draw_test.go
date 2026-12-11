package vt

import (
	"slices"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
)

// TestCursorHidden verifies the cursor visibility state tracks DECSCUSR /
// DECTCEM sequences so hosts can hide the cursor when the child does.
func TestCursorHidden(t *testing.T) {
	t.Parallel()

	e := newTestTerminal(t, 20, 5)

	if e.CursorHidden() {
		t.Fatal("cursor should be visible by default")
	}

	if _, err := e.WriteString("\x1b[?25l"); err != nil { // hide cursor
		t.Fatal(err)
	}
	if !e.CursorHidden() {
		t.Fatal("cursor should be hidden after DECTCEM reset")
	}

	if _, err := e.WriteString("\x1b[?25h"); err != nil { // show cursor
		t.Fatal(err)
	}
	if e.CursorHidden() {
		t.Fatal("cursor should be visible after DECTCEM set")
	}
}

// TestCursorStyle verifies the cursor style and blink state track DECSCUSR
// sequences.
func TestCursorStyle(t *testing.T) {
	t.Parallel()

	e := newTestTerminal(t, 20, 5)

	style, blink := e.CursorStyle()
	if style != CursorBlock || !blink {
		t.Fatalf("default cursor should be a blinking block, got style=%v blink=%v", style, blink)
	}

	// Set cursor style: steady bar.
	if _, err := e.WriteString("\x1b[6 q"); err != nil {
		t.Fatal(err)
	}
	style, blink = e.CursorStyle()
	if style != CursorBar || blink {
		t.Fatalf("expected steady bar, got style=%v blink=%v", style, blink)
	}
}

// readInputs reads n bytes the emulator produced on its input pipe.
func readInputs(t *testing.T, e *Emulator, n int) string {
	t.Helper()

	type result struct {
		data string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		buf := make([]byte, 64)
		var out []byte
		for len(out) < n {
			read, err := e.Read(buf)
			if err != nil {
				done <- result{string(out), err}
				return
			}
			out = append(out, buf[:read]...)
		}
		done <- result{string(out), nil}
	}()

	select {
	case r := <-done:
		if r.err != nil {
			t.Fatalf("read input: %v", r.err)
		}
		return r.data
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for terminal input")
		return ""
	}
}

// TestSendKeyPrintableText verifies printable keys send their resolved
// text rather than the unshifted key code.
func TestSendKeyPrintableText(t *testing.T) {
	t.Parallel()

	e := newTestTerminal(t, 20, 5)

	done := make(chan string, 1)
	go func() { done <- readInputs(t, e, 3) }()

	e.SendKey(uv.KeyPressEvent{Code: 'a', Text: "A"})
	e.SendKey(uv.KeyPressEvent{Code: '1', Text: "!"})
	e.SendKey(uv.KeyPressEvent{Code: 'z'})

	select {
	case got := <-done:
		if got != "A!z" {
			t.Fatalf("expected %q, got %q", "A!z", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out")
	}
}

// TestSendKeyApplicationCursorKeys verifies arrow keys are encoded for the
// cursor key mode the child enabled: a full-screen program that turns on
// application cursor keys expects SS3 sequences, and one that does not
// expects CSI ones.
func TestSendKeyApplicationCursorKeys(t *testing.T) {
	t.Parallel()

	e := newTestTerminal(t, 20, 5)
	if _, err := e.WriteString("\x1b[?1h"); err != nil { // application cursor keys
		t.Fatal(err)
	}

	done := make(chan string, 1)
	go func() { done <- readInputs(t, e, 3) }()

	e.SendKey(uv.KeyPressEvent{Code: KeyUp})

	select {
	case got := <-done:
		if got != "\x1bOA" {
			t.Fatalf("expected application cursor encoding %q, got %q", "\x1bOA", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out")
	}

	// Without the mode, the same key must use the CSI form.
	e2 := newTestTerminal(t, 20, 5)
	done2 := make(chan string, 1)
	go func() { done2 <- readInputs(t, e2, 3) }()
	e2.SendKey(uv.KeyPressEvent{Code: KeyUp})

	select {
	case got := <-done2:
		if got != "\x1b[A" {
			t.Fatalf("expected normal cursor encoding %q, got %q", "\x1b[A", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out")
	}
}

type countingScreen struct {
	uv.ScreenBuffer
	setCalls  int
	fillAreas []uv.Rectangle
}

func newCountingScreen(width, height int) *countingScreen {
	return &countingScreen{
		ScreenBuffer: uv.NewScreenBuffer(width, height),
	}
}

func (s *countingScreen) SetCell(x, y int, c *uv.Cell) {
	s.setCalls++
	s.ScreenBuffer.SetCell(x, y, c)
}

func (s *countingScreen) FillArea(cell *uv.Cell, area uv.Rectangle) {
	s.fillAreas = append(s.fillAreas, area)
	s.ScreenBuffer.FillArea(cell, area)
}

func TestEmulatorDrawUsesDirtySpans(t *testing.T) {
	t.Parallel()

	e := NewEmulator(10, 4)
	e.scr.ClearTouched()

	want := &uv.Cell{Content: "X", Width: 1}
	e.SetCell(5, 2, want)

	dst := newCountingScreen(10, 4)
	e.Draw(dst, uv.Rect(0, 0, 10, 4))

	if dst.setCalls != 1 {
		t.Fatalf("expected 1 SetCell call, got %d", dst.setCalls)
	}
	if len(dst.fillAreas) != 0 {
		t.Fatalf("expected no FillArea calls, got %d", len(dst.fillAreas))
	}

	got := dst.CellAt(5, 2)
	if got == nil || !got.Equal(want) {
		t.Fatalf("expected drawn cell %v at 5,2, got %#v", want, got)
	}

	for y, line := range e.Touched() {
		if line != nil {
			t.Fatalf("expected touched state to be cleared after draw, line %d = %#v", y, line)
		}
	}

	dst = newCountingScreen(10, 4)
	e.Draw(dst, uv.Rect(0, 0, 10, 4))
	if dst.setCalls != 0 {
		t.Fatalf("expected no SetCell calls on redraw without changes, got %d", dst.setCalls)
	}
	if len(dst.fillAreas) != 0 {
		t.Fatalf("expected no FillArea calls on redraw without changes, got %d", len(dst.fillAreas))
	}
}

func TestEmulatorDrawClearsDirtyBlankCellsWithoutFillArea(t *testing.T) {
	t.Parallel()

	e := NewEmulator(10, 4)
	e.SetCell(5, 2, &uv.Cell{Content: "X", Width: 1})
	e.scr.ClearTouched()
	e.SetCell(5, 2, nil)

	dst := newCountingScreen(10, 4)
	dst.SetCell(5, 2, &uv.Cell{Content: "Y", Width: 1})
	dst.setCalls = 0

	e.Draw(dst, uv.Rect(0, 0, 10, 4))

	if len(dst.fillAreas) != 0 {
		t.Fatalf("expected no FillArea calls, got %d", len(dst.fillAreas))
	}
	if dst.setCalls != 1 {
		t.Fatalf("expected 1 SetCell call for cleared cell, got %d", dst.setCalls)
	}
	want := uv.EmptyCell
	want.Style.Bg = e.defaultBg
	if got := dst.CellAt(5, 2); got == nil || !got.Equal(&want) {
		t.Fatalf("expected cleared destination cell %#v at 5,2, got %#v", want, got)
	}
}

func TestScreenEachTouchedLineVisitsDirtyRowsOnly(t *testing.T) {
	t.Parallel()

	s := NewScreen(8, 6)
	s.ClearTouched()
	s.SetCell(2, 1, &uv.Cell{Content: "A", Width: 1})
	s.SetCell(4, 4, &uv.Cell{Content: "B", Width: 1})

	var got []int
	s.eachTouchedLine(func(y int, line *uv.LineData) {
		if line == nil {
			t.Fatalf("eachTouchedLine(%d) received nil line", y)
		}
		got = append(got, y)
	})

	if want := []int{1, 4}; !slices.Equal(got, want) {
		t.Fatalf("eachTouchedLine rows = %v, want %v", got, want)
	}

	s.ClearTouched()
	got = got[:0]
	s.eachTouchedLine(func(y int, line *uv.LineData) {
		got = append(got, y)
	})
	if len(got) != 0 {
		t.Fatalf("eachTouchedLine after ClearTouched = %v, want none", got)
	}
}

func TestScreenCellShiftsTouchRestOfLine(t *testing.T) {
	t.Parallel()

	s := NewScreen(10, 1)
	s.ClearTouched()
	s.cur.X, s.cur.Y = 2, 0

	s.InsertCell(1)
	if got := s.Touched()[0]; got == nil || got.FirstCell != 2 || got.LastCell != 10 {
		t.Fatalf("expected insert-cell dirty range [2,10), got %#v", got)
	}

	s.ClearTouched()
	s.DeleteCell(1)
	if got := s.Touched()[0]; got == nil || got.FirstCell != 2 || got.LastCell != 10 {
		t.Fatalf("expected delete-cell dirty range [2,10), got %#v", got)
	}
}

func TestAltScreenReturnInvalidatesMainScreen(t *testing.T) {
	t.Parallel()

	e := NewEmulator(6, 2)
	e.scr.ClearTouched()

	want := &uv.Cell{Content: "M", Width: 1}
	e.SetCell(1, 0, want)

	// Consume the initial main-screen damage so the redraw below depends on the
	// alt-screen return path invalidating the main screen again.
	e.Draw(newCountingScreen(6, 2), uv.Rect(0, 0, 6, 2))

	if _, err := e.WriteString("\x1b[?1049h"); err != nil {
		t.Fatalf("enter alt screen: %v", err)
	}
	e.scr.ClearTouched()
	if _, err := e.WriteString("\x1b[?1049l"); err != nil {
		t.Fatalf("leave alt screen: %v", err)
	}

	dst := newCountingScreen(6, 2)
	e.Draw(dst, uv.Rect(0, 0, 6, 2))

	if len(dst.fillAreas) != 0 {
		t.Fatalf("expected no FillArea calls, got %d", len(dst.fillAreas))
	}
	if dst.setCalls != 12 {
		t.Fatalf("expected full redraw via 12 SetCell calls, got %d", dst.setCalls)
	}

	got := dst.CellAt(1, 0)
	if got == nil || !got.Equal(want) {
		t.Fatalf("expected main-screen cell %v at 1,0 after alt-screen return, got %#v", want, got)
	}
	blank := uv.EmptyCell
	blank.Style.Bg = e.defaultBg
	if got := dst.CellAt(0, 1); got == nil || !got.Equal(&blank) {
		t.Fatalf("expected cleared second line after alt-screen return, got %#v", got)
	}
}

func TestTouchRowForcesDrawOnCleanRow(t *testing.T) {
	t.Parallel()

	e := NewEmulator(6, 3)

	// Write content to row 1 and draw it once to establish baseline.
	e.SetCell(0, 1, &uv.Cell{Content: "A", Width: 1})
	dst := newCountingScreen(6, 3)
	e.Draw(dst, uv.Rect(0, 0, 6, 3))

	// dst now has "A" at (0,1). Overwrite it so we can detect a redraw.
	dst.SetCell(0, 1, &uv.Cell{Content: "Z", Width: 1})
	dst.setCalls = 0

	// After Draw, touched state is cleared. A second Draw should be a no-op.
	e.Draw(dst, uv.Rect(0, 0, 6, 3))
	if dst.setCalls != 0 {
		t.Fatalf("expected no SetCell calls on clean screen, got %d", dst.setCalls)
	}
	// dst still shows "Z" because Draw skipped the clean row.
	if got := dst.CellAt(0, 1); got == nil || got.Content != "Z" {
		t.Fatalf("expected dst to retain Z on clean row, got %#v", got)
	}

	// TouchRow marks row 1 dirty from outside the emulator. This is
	// the API compositors use to ensure overlay rows get redrawn.
	e.TouchRow(1)

	dst.setCalls = 0
	e.Draw(dst, uv.Rect(0, 0, 6, 3))

	// Draw should have written to row 1, restoring "A" from the emulator.
	if dst.setCalls == 0 {
		t.Fatalf("expected SetCell calls after TouchRow, got 0")
	}
	if got := dst.CellAt(0, 1); got == nil || got.Content != "A" {
		t.Fatalf("expected dst to show A after TouchRow + Draw, got %#v", got)
	}
}
