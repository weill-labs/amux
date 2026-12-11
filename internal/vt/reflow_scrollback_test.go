package vt

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
)

// historyAndScreen is every row, scrollback then screen, with trailing
// blank rows dropped.
func historyAndScreen(e *Emulator) []string {
	rows := append(scrollbackTexts(e), screenTexts(e)...)
	for len(rows) > 0 && strings.TrimSpace(rows[len(rows)-1]) == "" {
		rows = rows[:len(rows)-1]
	}
	for i := range rows {
		rows[i] = strings.TrimRight(rows[i], " ")
	}
	return rows
}

func TestResizeWidthRewrapsScrollbackWithTheScreen(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		width          int
		wantScrollback []string
		wantScreen     []string
		wantCursor     uv.Position
	}{
		{
			// The line that wrapped across the scrollback/screen boundary
			// joins up on the screen.
			name:           "wider",
			width:          20,
			wantScrollback: []string{"head"},
			wantScreen:     []string{"abcdefghijklmnopqrst", "uvwxyz", "$"},
			wantCursor:     uv.Pos(1, 2),
		},
		{
			// It takes fewer rows than the screen has, so the newest
			// history row comes back to fill the top.
			name:           "wider still",
			width:          30,
			wantScrollback: nil,
			wantScreen:     []string{"head", "abcdefghijklmnopqrstuvwxyz", "$"},
			wantCursor:     uv.Pos(1, 2),
		},
		{
			// It takes more rows than the screen has: the rows above the
			// cursor's screenful go into history.
			name:           "narrower",
			width:          5,
			wantScrollback: []string{"head", "abcde", "fghij", "klmno", "pqrst"},
			wantScreen:     []string{"uvwxy", "z", "$"},
			wantCursor:     uv.Pos(1, 2),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			e := NewEmulator(10, 3)
			// head, then a 26-character line taking 3 rows, and a prompt:
			// 5 rows on a 3-row screen.
			_, _ = e.WriteString("head\r\nabcdefghijklmnopqrstuvwxyz\r\n$")
			if got := scrollbackTexts(e); !slices.Equal(got, []string{"head", "abcdefghij"}) {
				t.Fatalf("scrollback before = %q", got)
			}

			e.Resize(tt.width, 3)

			if got := scrollbackTexts(e); !slices.Equal(got, tt.wantScrollback) {
				t.Fatalf("scrollback = %q, want %q", got, tt.wantScrollback)
			}
			if got := screenTexts(e); !slices.Equal(trimAll(got), tt.wantScreen) {
				t.Fatalf("screen = %q, want %q", got, tt.wantScreen)
			}
			if got := e.CursorPosition(); got != tt.wantCursor {
				t.Fatalf("cursor = %v, want %v", got, tt.wantCursor)
			}
		})
	}
}

func trimAll(rows []string) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = strings.TrimRight(r, " ")
	}
	return out
}

func TestResizeWidthRoundTripRestoresTheTranscript(t *testing.T) {
	t.Parallel()

	// A transcript like Claude Code's: paragraphs that wrap, short lines,
	// blank lines, colors, and a hyperlink.
	var transcript strings.Builder
	for i := range 60 {
		fmt.Fprintf(&transcript, "\x1b[1;3%dm●\x1b[0m turn %d: %s\r\n", i%8, i, strings.Repeat("words that wrap ", i%9))
		if i%5 == 0 {
			transcript.WriteString("\x1b]8;;https://example.com/" + fmt.Sprint(i) + "\x1b\\link text that is long enough to wrap\x1b]8;;\x1b\\\r\n\r\n")
		}
	}
	transcript.WriteString("> ")

	e := NewEmulator(80, 24)
	_, _ = e.WriteString(transcript.String())
	want := historyAndScreen(e)
	wantCursor := e.CursorPosition()

	for _, w := range []int{120, 60, 33, 120, 80} {
		e.Resize(w, 24)
	}

	if got := historyAndScreen(e); !slices.Equal(got, want) {
		t.Fatalf("after 80 -> 120 -> 60 -> 33 -> 120 -> 80 the transcript differs\ngot  %q\nwant %q", got, want)
	}
	if got := e.CursorPosition(); got != wantCursor {
		t.Fatalf("cursor = %v, want %v", got, wantCursor)
	}
}

func TestResizeWidthKeepsStylesAndLinksAcrossWraps(t *testing.T) {
	t.Parallel()

	e := NewEmulator(10, 2)
	_, _ = e.WriteString("\x1b[31m\x1b]8;;https://x.test\x1b\\redlinked-text-wraps\x1b]8;;\x1b\\\x1b[0m\r\nend")

	e.Resize(30, 2)

	cell := e.CellAt(15, 0)
	if cell == nil || cell.Content != "w" {
		t.Fatalf("cell 15 = %#v, want the w of wraps after rewrapping", cell)
	}
	if cell.Link.URL != "https://x.test" || cell.Style.Fg == nil {
		t.Fatalf("cell 15 lost its style or link: %#v", cell)
	}
}

func TestResizeWidthReflowsTheMainScreenUnderTheAlternateScreen(t *testing.T) {
	t.Parallel()

	e := NewEmulator(10, 3)
	_, _ = e.WriteString("abcdefghijklmno\r\n$ ")
	_, _ = e.WriteString("\x1b[?1049h")

	e.Resize(20, 3)
	_, _ = e.WriteString("\x1b[?1049l")

	if got := trimAll(screenTexts(e)); !slices.Equal(got, []string{"abcdefghijklmno", "$", ""}) {
		t.Fatalf("main screen after leaving the alternate screen = %q, want it rewrapped at 20", got)
	}
}

func TestResizeWidthReportsTheScrollbackReflow(t *testing.T) {
	t.Parallel()

	var reflows, pops int
	e := NewEmulator(10, 2)
	e.SetCallbacks(Callbacks{
		ScrollbackReflow: func() { reflows++ },
		ScrollbackPop:    func(n int) { pops += n },
	})
	_, _ = e.WriteString("one\r\ntwo\r\nthree\r\nfour")

	e.Resize(20, 2)
	if reflows != 1 {
		t.Fatalf("ScrollbackReflow fired %d times, want 1", reflows)
	}

	e.Resize(20, 2)
	if reflows != 1 {
		t.Fatalf("ScrollbackReflow fired on a resize that kept the width")
	}
	if pops != 0 {
		t.Fatalf("ScrollbackPop reported %d rows, want 0: the screen was full", pops)
	}
}
