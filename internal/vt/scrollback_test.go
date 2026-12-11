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
