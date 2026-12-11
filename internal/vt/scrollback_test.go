package vt

import (
	"fmt"
	"image/color"
	"slices"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
)

func TestScrollback(t *testing.T) {
	t.Parallel()

	t.Run("basic push and len", func(t *testing.T) {
		sb := NewScrollback(100)
		if sb.Len() != 0 {
			t.Errorf("expected len 0, got %d", sb.Len())
		}
		if sb.MaxLines() != 100 {
			t.Errorf("expected max 100, got %d", sb.MaxLines())
		}
	})

	t.Run("scrollback in emulator", func(t *testing.T) {
		// Create a small terminal
		e := NewEmulator(10, 5)

		// Fill the screen with numbered lines and force scrolling
		for i := 0; i < 10; i++ {
			_, _ = e.WriteString("\r\n") // Scroll up
		}

		// Check scrollback has captured some lines
		sbLen := e.ScrollbackLen()
		t.Logf("scrollback length after 10 newlines: %d", sbLen)

		if sbLen == 0 {
			t.Error("expected scrollback to have captured lines, got 0")
		}
	})

	t.Run("scrollback with content", func(t *testing.T) {
		e := NewEmulator(20, 5)

		// Write content that will scroll
		for i := 0; i < 10; i++ {
			_, _ = e.WriteString("line\r\n")
		}

		// Verify scrollback captured the scrolled content
		sb := e.Scrollback()
		if sb == nil {
			t.Fatal("scrollback is nil")
		}

		// Should have captured lines (at least 5, since screen is 5 tall and we wrote 10 lines)
		if sb.Len() < 5 {
			t.Errorf("expected at least 5 lines in scrollback, got %d", sb.Len())
		}
	})

	t.Run("scrollback max lines", func(t *testing.T) {
		sb := NewScrollback(5)

		// Push more lines than max
		for i := 0; i < 10; i++ {
			sb.Push(nil)
		}

		if sb.Len() != 5 {
			t.Errorf("expected len 5 after overflow, got %d", sb.Len())
		}
	})

	t.Run("trims trailing styled blanks", func(t *testing.T) {
		sb := NewScrollback(1)
		line := make(uv.Line, 12)
		for i := range line {
			line[i] = uv.Cell{
				Content: " ",
				Style:   uv.Style{Bg: color.RGBA{R: 24, G: 28, B: 36, A: 255}},
				Width:   1,
			}
		}
		for i, r := range "prompt" {
			line[i] = uv.Cell{Content: string(r), Width: 1}
		}

		sb.Push(line)

		if got := len(sb.Line(0)); got != len("prompt") {
			t.Fatalf("stored line length = %d, want %d", got, len("prompt"))
		}
		if got := sb.Line(0).String(); got != "prompt" {
			t.Fatalf("stored line text = %q, want %q", got, "prompt")
		}
	})

	t.Run("clear scrollback", func(t *testing.T) {
		e := NewEmulator(20, 5)

		// Write content that will scroll
		for i := 0; i < 10; i++ {
			_, _ = e.WriteString("line\r\n")
		}

		// Verify we have scrollback
		if e.ScrollbackLen() == 0 {
			t.Error("expected scrollback before clear")
		}

		// Clear it
		e.ClearScrollback()

		if e.ScrollbackLen() != 0 {
			t.Errorf("expected empty scrollback after clear, got %d", e.ScrollbackLen())
		}
	})

	t.Run("alt screen does not have scrollback", func(t *testing.T) {
		e := NewEmulator(20, 5)

		// Write some content to main screen
		for i := 0; i < 10; i++ {
			_, _ = e.WriteString("line\r\n")
		}

		mainScrollbackLen := e.ScrollbackLen()
		if mainScrollbackLen == 0 {
			t.Error("expected scrollback on main screen")
		}

		// Enter alt screen
		_, _ = e.WriteString("\x1b[?1049h") // DECSET alt screen

		// Scrollback should still be from main screen
		if e.ScrollbackLen() != mainScrollbackLen {
			t.Errorf("expected scrollback len %d in alt screen, got %d",
				mainScrollbackLen, e.ScrollbackLen())
		}

		// Write to alt screen - should not affect main scrollback
		for i := 0; i < 10; i++ {
			_, _ = e.WriteString("alt\r\n")
		}

		// Main screen scrollback should be unchanged
		if e.ScrollbackLen() != mainScrollbackLen {
			t.Errorf("expected scrollback len %d after alt screen writes, got %d",
				mainScrollbackLen, e.ScrollbackLen())
		}
	})

	t.Run("ED 2 saves to scrollback", func(t *testing.T) {
		e := NewEmulator(20, 5)

		// Write some content (not enough to scroll)
		_, _ = e.WriteString("line 1\r\n")
		_, _ = e.WriteString("line 2\r\n")
		_, _ = e.WriteString("line 3\r\n")

		// Should have no scrollback yet (didn't scroll)
		initialLen := e.ScrollbackLen()

		// Clear screen with ED 2 (ESC[2J)
		_, _ = e.WriteString("\x1b[2J")

		// Should have saved lines to scrollback
		newLen := e.ScrollbackLen()
		if newLen <= initialLen {
			t.Errorf("expected scrollback to grow after ED 2, was %d now %d", initialLen, newLen)
		}
		t.Logf("scrollback after ED 2: %d lines", newLen)
	})

	t.Run("ED 3 clears scrollback", func(t *testing.T) {
		e := NewEmulator(20, 5)

		// Write content that will scroll
		for i := 0; i < 10; i++ {
			_, _ = e.WriteString("line\r\n")
		}

		// Verify we have scrollback
		if e.ScrollbackLen() == 0 {
			t.Error("expected scrollback before ED 3")
		}

		// ED 3 (ESC[3J) should clear scrollback
		_, _ = e.WriteString("\x1b[3J")

		if e.ScrollbackLen() != 0 {
			t.Errorf("expected empty scrollback after ED 3, got %d", e.ScrollbackLen())
		}
	})
}

func TestEraseDisplay3KeepsScreenAndFiresScrollbackClear(t *testing.T) {
	t.Parallel()

	e := NewEmulator(10, 2)
	clears := 0
	e.SetCallbacks(Callbacks{ScrollbackClear: func() { clears++ }})
	_, _ = e.WriteString("old-1\r\nold-2\r\nkeep-1\r\nkeep-2")
	if e.ScrollbackLen() == 0 {
		t.Fatal("expected scrollback before ED 3")
	}

	_, _ = e.WriteString("\x1b[3J")

	if got := e.ScrollbackLen(); got != 0 {
		t.Fatalf("ScrollbackLen() after ED 3 = %d, want 0", got)
	}
	if got := clears; got != 1 {
		t.Fatalf("ScrollbackClear callbacks = %d, want 1", got)
	}
	for y, want := range []string{"keep-1", "keep-2"} {
		if got := visibleRowText(e, y, 10); got != want {
			t.Fatalf("row %d after ED 3 = %q, want %q (ED 3 must not erase the screen)", y, got, want)
		}
	}
}

func TestAltScreenKeepsNoScrollback(t *testing.T) {
	t.Parallel()

	e := NewEmulator(10, 3)
	pushes := 0
	e.SetCallbacks(Callbacks{ScrollbackPush: func(n, _ int) { pushes += n }})
	_, _ = e.WriteString("\x1b[?1049h")
	for i := range 20 {
		_, _ = e.WriteString(fmt.Sprintf("alt-%02d\r\n", i))
	}

	if sb := e.scrs[1].Scrollback(); sb != nil {
		t.Fatalf("alternate screen scrollback = %d lines, want none", sb.Len())
	}
	if pushes != 0 {
		t.Fatalf("ScrollbackPush callbacks on the alternate screen = %d lines, want 0", pushes)
	}
	_, _ = e.WriteString("\x1b[?1049l")
	if got := e.ScrollbackLen(); got != 0 {
		t.Fatalf("main ScrollbackLen() after leaving the alternate screen = %d, want 0", got)
	}
}

func TestAltScreenResizeDoesNotReflow(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		width         int
		wantRow0      string
		wantRow1      string
		wantRow1Wraps bool
	}{
		{name: "narrower truncates", width: 5, wantRow0: "01234", wantRow1: "abcde", wantRow1Wraps: true},
		{name: "wider keeps rows apart", width: 20, wantRow0: "0123456789", wantRow1: "abcdefghij", wantRow1Wraps: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			e := NewEmulator(10, 3)
			_, _ = e.WriteString("\x1b[?1049h0123456789abcdefghij")
			e.Resize(tt.width, 3)

			if got := visibleRowText(e, 0, tt.width); got != tt.wantRow0 {
				t.Fatalf("row 0 = %q, want %q", got, tt.wantRow0)
			}
			if got := visibleRowText(e, 1, tt.width); got != tt.wantRow1 {
				t.Fatalf("row 1 = %q, want %q", got, tt.wantRow1)
			}
			if got := e.LineWrapped(1); got != tt.wantRow1Wraps {
				t.Fatalf("LineWrapped(1) = %v, want %v", got, tt.wantRow1Wraps)
			}
		})
	}
}

func TestScrollRegionsDecideWhatEntersScrollback(t *testing.T) {
	t.Parallel()

	const screen = "r0\r\nr1\r\nr2\r\nr3\r\nr4"
	tests := []struct {
		name        string
		seq         string
		wantHistory []string
	}{
		{name: "line feed at the bottom", seq: "\n", wantHistory: []string{"r0"}},
		{name: "line feed at a bottom margin", seq: "\x1b[1;4r\x1b[4;1H\n", wantHistory: []string{"r0"}},
		{name: "line feed under a top margin", seq: "\x1b[2;4r\x1b[4;1H\n", wantHistory: nil},
		{name: "scroll up", seq: "\x1b[S", wantHistory: []string{"r0"}},
		{name: "scroll up under a top margin", seq: "\x1b[2;5r\x1b[S", wantHistory: nil},
		{name: "delete line at the top", seq: "\x1b[1;1H\x1b[M", wantHistory: nil},
		{name: "delete line at the top of a region", seq: "\x1b[2;4r\x1b[2;1H\x1b[M", wantHistory: nil},
		{name: "line feed inside left and right margins", seq: "\x1b[?69h\x1b[1;5s\x1b[5;1H\n", wantHistory: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			e := NewEmulator(10, 5)
			_, _ = e.WriteString(screen + tt.seq)

			var got []string
			for y := range e.ScrollbackLen() {
				var b strings.Builder
				for _, c := range e.Scrollback().Line(y) {
					b.WriteString(c.Content)
				}
				got = append(got, b.String())
			}
			if !slices.Equal(got, tt.wantHistory) {
				t.Fatalf("scrollback = %q, want %q", got, tt.wantHistory)
			}
		})
	}
}

func scrollbackTexts(e *Emulator) []string {
	var got []string
	for y := range e.ScrollbackLen() {
		var b strings.Builder
		for _, c := range e.Scrollback().Line(y) {
			b.WriteString(c.Content)
		}
		got = append(got, strings.TrimRight(b.String(), " "))
	}
	return got
}

func screenTexts(e *Emulator) []string {
	got := make([]string, e.Height())
	for y := range got {
		got[y] = visibleRowText(e, y, e.Width())
	}
	return got
}

func TestResizeHeightMovesRowsBetweenScreenAndScrollback(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		height      int
		setup       string
		resizes     []int
		wantScreen  []string
		wantHistory []string
		wantCursorY int
	}{
		{
			name:        "shrink pushes top rows into scrollback",
			height:      4,
			setup:       "a1\r\na2\r\na3\r\na4",
			resizes:     []int{2},
			wantScreen:  []string{"a3", "a4"},
			wantHistory: []string{"a1", "a2"},
			wantCursorY: 1,
		},
		{
			name:        "shrink drops blank rows below the cursor first",
			height:      4,
			setup:       "a1\r\na2",
			resizes:     []int{2},
			wantScreen:  []string{"a1", "a2"},
			wantCursorY: 1,
		},
		{
			name:        "shrink keeps text below the cursor",
			height:      4,
			setup:       "a1\r\na2\r\na3\r\na4\x1b[2;1H",
			resizes:     []int{2},
			wantScreen:  []string{"a3", "a4"},
			wantHistory: []string{"a1", "a2"},
			wantCursorY: 0,
		},
		{
			name:        "grow with the cursor at the bottom pulls rows back",
			height:      4,
			setup:       "a1\r\na2\r\na3\r\na4",
			resizes:     []int{2, 4},
			wantScreen:  []string{"a1", "a2", "a3", "a4"},
			wantCursorY: 3,
		},
		{
			name:        "grow pulls back only what scrollback holds",
			height:      2,
			setup:       "a1\r\na2\r\na3",
			resizes:     []int{4},
			wantScreen:  []string{"a1", "a2", "a3", ""},
			wantCursorY: 2,
		},
		{
			name:        "grow with the cursor above the bottom adds blank rows",
			height:      2,
			setup:       "h1\r\nh2\r\na1\r\na2\x1b[H",
			resizes:     []int{4},
			wantScreen:  []string{"a1", "a2", "", ""},
			wantHistory: []string{"h1", "h2"},
			wantCursorY: 0,
		},
		{
			name:        "alternate screen drops top rows on shrink",
			height:      4,
			setup:       "\x1b[?1049ha1\r\na2\r\na3\r\na4",
			resizes:     []int{2},
			wantScreen:  []string{"a3", "a4"},
			wantCursorY: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			e := NewEmulator(10, tt.height)
			_, _ = e.WriteString(tt.setup)
			for _, h := range tt.resizes {
				e.Resize(10, h)
			}

			if got := screenTexts(e); !slices.Equal(got, tt.wantScreen) {
				t.Fatalf("screen = %q, want %q", got, tt.wantScreen)
			}
			if got := scrollbackTexts(e); !slices.Equal(got, tt.wantHistory) {
				t.Fatalf("scrollback = %q, want %q", got, tt.wantHistory)
			}
			if got := e.CursorPosition().Y; got != tt.wantCursorY {
				t.Fatalf("cursor row = %d, want %d", got, tt.wantCursorY)
			}
		})
	}
}

func TestResizeHeightReportsRowsPulledBackFromScrollback(t *testing.T) {
	t.Parallel()

	e := NewEmulator(10, 2)
	popped := 0
	e.SetCallbacks(Callbacks{ScrollbackPop: func(n int) { popped += n }})
	_, _ = e.WriteString("a1\r\na2\r\na3\r\na4")

	e.Resize(10, 5)

	if popped != 2 {
		t.Fatalf("ScrollbackPop rows = %d, want 2", popped)
	}
}

func TestScrollbackPopNewestReturnsNewestLinesOldestFirst(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		maxLines  int
		push      []string
		pop       int
		wantPop   []string
		wantAfter []string
	}{
		{name: "partly filled", maxLines: 5, push: []string{"1", "2", "3"}, pop: 2, wantPop: []string{"2", "3"}, wantAfter: []string{"1"}},
		{name: "wrapped ring", maxLines: 3, push: []string{"1", "2", "3", "4", "5"}, pop: 2, wantPop: []string{"4", "5"}, wantAfter: []string{"3"}},
		{name: "more than held", maxLines: 3, push: []string{"1"}, pop: 4, wantPop: []string{"1"}, wantAfter: nil},
		{name: "nothing", maxLines: 3, pop: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			sb := NewScrollback(tt.maxLines)
			for _, text := range tt.push {
				sb.Push(uv.Line{{Content: text, Width: 1}})
			}
			var gotPop []string
			popped, _ := sb.PopNewest(tt.pop)
			for _, line := range popped {
				gotPop = append(gotPop, line[0].Content)
			}
			var gotAfter []string
			for _, line := range sb.Lines() {
				gotAfter = append(gotAfter, line[0].Content)
			}
			if !slices.Equal(gotPop, tt.wantPop) || !slices.Equal(gotAfter, tt.wantAfter) {
				t.Fatalf("PopNewest(%d) = %q leaving %q, want %q leaving %q", tt.pop, gotPop, gotAfter, tt.wantPop, tt.wantAfter)
			}
			sb.Push(uv.Line{{Content: "next", Width: 1}})
			if got := sb.Line(sb.Len() - 1)[0].Content; got != "next" {
				t.Fatalf("newest line after a push = %q, want %q", got, "next")
			}
		})
	}
}

func scrollbackWraps(e *Emulator) []bool {
	got := make([]bool, e.ScrollbackLen())
	for y := range got {
		got[y] = e.Scrollback().Wrapped(y)
	}
	return got
}

func TestScrollbackKeepsSoftWrapFlags(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		width       int
		height      int
		setup       string
		resizes     [][2]int
		wantHistory []string
		wantWraps   []bool
	}{
		{
			name:  "scrolled rows",
			width: 5, height: 2,
			setup:       "abcdefg\r\nxy\r\nz",
			wantHistory: []string{"abcde", "fg"},
			wantWraps:   []bool{true, false},
		},
		{
			name:  "row wrapped on a one-row screen",
			width: 5, height: 1,
			setup:       "abcdefg",
			wantHistory: []string{"abcde"},
			wantWraps:   []bool{true},
		},
		{
			name:  "full-width row ending in a newline",
			width: 5, height: 1,
			setup:       "abcde\r\nfg",
			wantHistory: []string{"abcde"},
			wantWraps:   []bool{false},
		},
		{
			name:  "rows pushed by a height shrink",
			width: 5, height: 3,
			setup:       "abcdefg",
			resizes:     [][2]int{{5, 1}},
			wantHistory: []string{"abcde"},
			wantWraps:   []bool{true},
		},
		{
			name:  "rows pushed by a narrowing reflow",
			width: 10, height: 1,
			setup:       "abcdefg",
			resizes:     [][2]int{{4, 1}},
			wantHistory: []string{"abcd"},
			wantWraps:   []bool{true},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			e := NewEmulator(tt.width, tt.height)
			_, _ = e.WriteString(tt.setup)
			for _, size := range tt.resizes {
				e.Resize(size[0], size[1])
			}

			if got := scrollbackTexts(e); !slices.Equal(got, tt.wantHistory) {
				t.Fatalf("scrollback = %q, want %q", got, tt.wantHistory)
			}
			if got := scrollbackWraps(e); !slices.Equal(got, tt.wantWraps) {
				t.Fatalf("scrollback wraps = %v, want %v", got, tt.wantWraps)
			}
		})
	}
}

func TestResizeHeightPullsSoftWrapBackOntoScreen(t *testing.T) {
	t.Parallel()

	e := NewEmulator(5, 3)
	_, _ = e.WriteString("abcdefg")
	e.Resize(5, 1)
	e.Resize(5, 3)

	if got, want := screenTexts(e), []string{"abcde", "fg", ""}; !slices.Equal(got, want) {
		t.Fatalf("screen = %q, want %q", got, want)
	}
	if !e.LineWrapped(1) {
		t.Fatal("LineWrapped(1) = false, want the pulled-back row to keep its soft wrap")
	}
}

func TestEraseDisplay2MovesScreenIntoScrollback(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		setup       string
		wantHistory []string
	}{
		{name: "blank rows between text are kept", setup: "p1\r\n\r\np2", wantHistory: []string{"p1", "", "p2"}},
		{name: "blank rows after the last text are dropped", setup: "p1\r\np2\x1b[H", wantHistory: []string{"p1", "p2"}},
		{name: "blank screen pushes nothing", setup: "", wantHistory: nil},
		{name: "alternate screen pushes nothing", setup: "\x1b[?1049hp1\r\np2", wantHistory: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			e := NewEmulator(10, 4)
			_, _ = e.WriteString(tt.setup + "\x1b[2J")

			if got := scrollbackTexts(e); !slices.Equal(got, tt.wantHistory) {
				t.Fatalf("scrollback = %q, want %q", got, tt.wantHistory)
			}
			if got, want := screenTexts(e), []string{"", "", "", ""}; !slices.Equal(got, want) {
				t.Fatalf("screen = %q, want %q", got, want)
			}
		})
	}
}

func TestFullResetDiscardsScrollbackAndLeavesAlternateScreen(t *testing.T) {
	t.Parallel()

	e := NewEmulator(10, 2)
	clears := 0
	altOff := false
	e.SetCallbacks(Callbacks{
		ScrollbackClear: func() { clears++ },
		AltScreen:       func(on bool) { altOff = !on },
	})
	_, _ = e.WriteString("h1\r\nh2\r\nh3\x1b[?1049h")

	_, _ = e.WriteString("\x1bc")

	if got := e.ScrollbackLen(); got != 0 {
		t.Fatalf("ScrollbackLen() after RIS = %d, want 0", got)
	}
	if clears != 1 {
		t.Fatalf("ScrollbackClear callbacks = %d, want 1", clears)
	}
	if e.IsAltScreen() || !altOff {
		t.Fatalf("IsAltScreen() after RIS = %v (callback saw off: %v), want the main screen", e.IsAltScreen(), altOff)
	}
}
