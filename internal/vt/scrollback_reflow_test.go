package vt

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
)

// pushText pushes text as rows of width, soft-wrapped like autowrap does,
// the last row ending the line.
func pushText(sb *Scrollback, text string, width int) {
	runes := []rune(text)
	for len(runes) > width {
		sb.PushWrapped(testLine(string(runes[:width]), width), true)
		runes = runes[width:]
	}
	sb.PushWrapped(testLine(string(runes), width), false)
}

func TestScrollbackReflowRewrapsSoftWrappedLines(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		width     int
		wantRows  []string
		wantWraps []bool
	}{
		{name: "wider joins rows", width: 20, wantRows: []string{"abcdefghijklmnopqrst", "uvwxyz", "short"}, wantWraps: []bool{true, false, false}},
		{name: "narrower wraps rows", width: 4, wantRows: []string{"abcd", "efgh", "ijkl", "mnop", "qrst", "uvwx", "yz", "shor", "t"}, wantWraps: []bool{true, true, true, true, true, true, false, true, false}},
		{name: "same width keeps rows", width: 10, wantRows: []string{"abcdefghij", "klmnopqrst", "uvwxyz", "short"}, wantWraps: []bool{true, true, false, false}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			sb := NewScrollback(100)
			pushText(sb, "abcdefghijklmnopqrstuvwxyz", 10)
			pushText(sb, "short", 10)

			sb.Reflow(tt.width)

			if got := scrollbackText(sb); !slices.Equal(got, tt.wantRows) {
				t.Fatalf("rows = %q, want %q", got, tt.wantRows)
			}
			if got := bufferWraps(sb); !slices.Equal(got, tt.wantWraps) {
				t.Fatalf("wraps = %v, want %v", got, tt.wantWraps)
			}
		})
	}
}

func TestScrollbackReflowRoundTripsToTheOriginalRows(t *testing.T) {
	t.Parallel()

	seeds := uint64(10)
	if raceEnabled {
		// Single goroutine: the race detector finds nothing here, it only
		// makes each seed ~10x slower.
		seeds = 2
	}
	for seed := range seeds {
		r := rand.New(rand.NewPCG(seed, 7))
		const width = 37
		sb := NewScrollback(0)
		sb.SetLimits(0, 0)
		prevWrapped := false
		for range 3000 {
			row := randomScrollbackRow(r, width)
			if prevWrapped && row[0].Width == 1 && isTrailingScrollbackBlank(&row[0]) {
				// Text that wrapped continues on the next row: autowrap
				// only happens when a character is printed there.
				row[0] = uv.Cell{Content: "a", Width: 1}
			}
			prevWrapped = r.IntN(3) == 0
			sb.PushWrapped(row, prevWrapped)
		}
		want := sb.Lines()
		wantWraps := bufferWraps(sb)

		for _, w := range []int{80, 13, 1, 200, 36, 38} {
			sb.Reflow(w)
		}
		sb.Reflow(width)

		got := sb.Lines()
		if len(got) != len(want) {
			t.Fatalf("seed %d: %d rows after reflowing back, want %d", seed, len(got), len(want))
		}
		for i := range want {
			if !slices.EqualFunc(got[i], want[i], func(a, b uv.Cell) bool { return a.Equal(&b) }) {
				t.Fatalf("seed %d: row %d = %q, want %q", seed, i, lineText(got[i]), lineText(want[i]))
			}
		}
		if got := bufferWraps(sb); !slices.Equal(got, wantWraps) {
			t.Fatalf("seed %d: wraps changed after reflowing back", seed)
		}
	}
}

func TestScrollbackReflowMovesWideCellsThatDoNotFitToTheNextRow(t *testing.T) {
	t.Parallel()

	sb := NewScrollback(100)
	line := uv.NewLine(6)
	for x, c := range []string{"a", "b", "c", "界", "d"} {
		col := x
		if x == 4 {
			col = 5
		}
		w := 1
		if c == "界" {
			w = 2
		}
		line.Set(col, &uv.Cell{Content: c, Width: w})
	}
	sb.Push(line)

	sb.Reflow(4)

	if got := scrollbackText(sb); !slices.Equal(got, []string{"abc", "界d"}) {
		t.Fatalf("rows = %q, want the wide cell moved whole to the second row", got)
	}
}

func TestScrollbackReflowKeepsALongLineInOnePage(t *testing.T) {
	t.Parallel()

	const width = 100
	sb := NewScrollback(0)
	sb.SetLimits(0, 0)
	pushText(sb, "before", width)
	text := strings.Repeat("0123456789", 3000) // 30000 cells, several pages' worth
	pushText(sb, text, width)
	pushText(sb, "after", width)

	sb.Reflow(250)

	got := scrollbackText(sb)
	if len(got) != 1+120+1 {
		t.Fatalf("%d rows, want 122 (one, the long line in 120 rows of 250, one)", len(got))
	}
	if strings.Join(got[1:121], "") != text || got[0] != "before" || got[121] != "after" {
		t.Fatal("the long line did not come back whole")
	}
}

func TestScrollbackReflowKeepsTheOldestRowAndTheLineLimit(t *testing.T) {
	t.Parallel()

	sb := NewScrollback(6)
	for i := range 4 {
		pushText(sb, fmt.Sprintf("line%d-%s", i, strings.Repeat("x", 14)), 10)
	}
	// 8 rows were pushed and the limit kept 6: line0's two rows went.
	if got := scrollbackText(sb)[0]; got != "line1-xxxx" {
		t.Fatalf("oldest row = %q, want line1's first row", got)
	}

	sb.Reflow(20)
	if got := scrollbackText(sb); !slices.Equal(got, []string{"line1-xxxxxxxxxxxxxx", "line2-xxxxxxxxxxxxxx", "line3-xxxxxxxxxxxxxx"}) {
		t.Fatalf("rows after widening = %q, want lines 1-3, one row each", got)
	}

	sb.Reflow(5)
	if got := sb.Len(); got != 6 {
		t.Fatalf("Len() after narrowing = %d, want the line limit, 6", got)
	}
	if got := scrollbackText(sb)[5]; got != "xxxxx" {
		t.Fatalf("newest row = %q, want the end of line3", got)
	}
}

func TestScrollbackPushAtANewWidthReflowsFirst(t *testing.T) {
	t.Parallel()

	sb := NewScrollback(100)
	pushText(sb, "abcdefghij-klmno", 10)
	pushText(sb, "next", 20)

	if got := scrollbackText(sb); !slices.Equal(got, []string{"abcdefghij-klmno", "next"}) {
		t.Fatalf("rows = %q, want the old line rewrapped at 20 before the new row", got)
	}
	if got := sb.Width(); got != 20 {
		t.Fatalf("Width() = %d, want 20", got)
	}
}

func TestScrollbackNewestLineRows(t *testing.T) {
	t.Parallel()

	sb := NewScrollback(100)
	if got := sb.NewestLineRows(); got != 0 {
		t.Fatalf("NewestLineRows() of an empty buffer = %d, want 0", got)
	}
	pushText(sb, "one", 4)
	sb.PushWrapped(testLine("abcd", 4), true)
	sb.PushWrapped(testLine("efgh", 4), true)

	if got := sb.NewestLineRows(); got != 2 {
		t.Fatalf("NewestLineRows() = %d, want the 2 rows of the open line", got)
	}
}

func bufferWraps(sb *Scrollback) []bool {
	got := make([]bool, sb.Len())
	for y := range got {
		got[y] = sb.Wrapped(y)
	}
	return got
}
