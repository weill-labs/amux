package vt

import (
	"fmt"
	"image/color"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// randomScrollbackRow builds a screen row of the given width with a mix of
// ASCII, wide, and multi-rune graphemes, styles of every color kind, and
// hyperlinks.
func randomScrollbackRow(r *rand.Rand, width int) uv.Line {
	graphemes := []struct {
		content string
		width   int
	}{
		{"a", 1}, {"Z", 1}, {"~", 1}, {" ", 1}, {"é", 1}, {"界", 2}, {"👋🏿", 2}, {"é", 1},
	}
	styles := []uv.Style{
		{},
		{Fg: ansi.BasicColor(1)},
		{Bg: ansi.IndexedColor(200), Attrs: uv.AttrBold},
		{Fg: color.RGBA{R: 1, G: 2, B: 3, A: 255}, Underline: uv.UnderlineCurly, UnderlineColor: ansi.BasicColor(4)},
		{Attrs: uv.AttrItalic | uv.AttrReverse},
	}
	links := []uv.Link{{}, {}, {URL: "https://example.com/a", Params: "id=1"}}
	line := uv.NewLine(width)
	used := r.IntN(width + 1)
	for x := 0; x < used; {
		g := graphemes[r.IntN(len(graphemes))]
		if x+g.width > width {
			break
		}
		line.Set(x, &uv.Cell{Content: g.content, Width: g.width, Style: styles[r.IntN(len(styles))], Link: links[r.IntN(len(links))]})
		x += g.width
	}
	return line
}

// trimmedForScrollback is the row scrollback gives back for a row that ends
// its line: trailing blanks trimmed, a wide cell kept whole.
func trimmedForScrollback(line uv.Line) uv.Line {
	n := len(line)
	for n > 0 && isTrailingScrollbackBlank(&line[n-1]) {
		n--
	}
	if n > 0 && line[n-1].Width > 1 {
		n = min(n-1+line[n-1].Width, len(line))
	}
	return line[:n]
}

func TestScrollbackRoundTripsCells(t *testing.T) {
	t.Parallel()

	seeds := uint64(20)
	if raceEnabled {
		// Single goroutine: the race detector finds nothing here, it only
		// makes each seed ~10x slower.
		seeds = 4
	}
	for seed := range seeds {
		r := rand.New(rand.NewPCG(seed, seed^0x5eed))
		width := 1 + r.IntN(120)
		sb := NewScrollback(50 + r.IntN(400))
		var want []uv.Line
		var wantWraps []bool
		for range 600 {
			row := randomScrollbackRow(r, width)
			wrapped := r.IntN(3) == 0
			sb.PushWrapped(row, wrapped)
			if wrapped {
				want = append(want, slices.Clone(row))
			} else {
				want = append(want, slices.Clone(trimmedForScrollback(row)))
			}
			wantWraps = append(wantWraps, wrapped)
		}
		keep := min(len(want), sb.MaxLines())
		want = want[len(want)-keep:]
		wantWraps = wantWraps[len(wantWraps)-keep:]

		if got := sb.Len(); got != keep {
			t.Fatalf("seed %d: Len() = %d, want %d", seed, got, keep)
		}
		for i := range want {
			got := sb.Line(i)
			if len(got) != len(want[i]) {
				t.Fatalf("seed %d: line %d has %d cells, want %d", seed, i, len(got), len(want[i]))
			}
			for x := range got {
				if !got[x].Equal(&want[i][x]) || got[x].Link != want[i][x].Link {
					t.Fatalf("seed %d: line %d cell %d = %#v, want %#v", seed, i, x, got[x], want[i][x])
				}
				if c, ok := sb.Cell(x, i); !ok || !c.Equal(&want[i][x]) || c.Link != want[i][x].Link {
					t.Fatalf("seed %d: Cell(%d, %d) = %#v, %v, want %#v", seed, x, i, c, ok, want[i][x])
				}
			}
			if _, ok := sb.Cell(len(want[i]), i); ok {
				t.Fatalf("seed %d: Cell past the end of line %d reported ok", seed, i)
			}
			if got := sb.Wrapped(i); got != wantWraps[i] {
				t.Fatalf("seed %d: Wrapped(%d) = %v, want %v", seed, i, got, wantWraps[i])
			}
		}
	}
}

func TestScrollbackEvictsExactlyToTheLineLimitAcrossPages(t *testing.T) {
	t.Parallel()

	const width = 200 // 41 rows of 200 cells fill a page
	sb := NewScrollback(100)
	for i := range 1000 {
		sb.Push(testLine(fmt.Sprintf("%04d%s", i, strings.Repeat("x", width-4)), width))
	}

	if got := sb.Len(); got != 100 {
		t.Fatalf("Len() = %d, want 100", got)
	}
	if got := lineText(sb.Line(0))[:4]; got != "0900" {
		t.Fatalf("oldest line = %q..., want 0900", got)
	}
	if got := lineText(sb.Line(99))[:4]; got != "0999" {
		t.Fatalf("newest line = %q..., want 0999", got)
	}
	if pages := len(sb.pages); pages > 100*width/histPageCells+2 {
		t.Fatalf("pages held = %d, want only the pages the newest 100 lines need", pages)
	}
}

func TestScrollbackPopNewestSplitsSoftWrappedLines(t *testing.T) {
	t.Parallel()

	sb := NewScrollback(100)
	sb.PushWrapped(testLine("abcde", 5), true)
	sb.PushWrapped(testLine("fghij", 5), true)
	sb.PushWrapped(testLine("kl", 5), false)

	lines, wraps := sb.PopNewest(2)

	if got := []string{lineText(lines[0]), lineText(lines[1])}; !slices.Equal(got, []string{"fghij", "kl"}) {
		t.Fatalf("popped = %q, want [fghij kl]", got)
	}
	if !slices.Equal(wraps, []bool{true, false}) {
		t.Fatalf("popped wraps = %v, want [true false]", wraps)
	}
	if got := scrollbackText(sb); !slices.Equal(got, []string{"abcde"}) {
		t.Fatalf("left = %q, want [abcde]", got)
	}
	if !sb.Wrapped(0) {
		t.Fatal("Wrapped(0) = false, want the remaining row to still wrap onto the popped one")
	}
	sb.PushWrapped(testLine("zz", 5), false)
	if got := scrollbackText(sb); !slices.Equal(got, []string{"abcde", "zz"}) {
		t.Fatalf("after another push = %q, want [abcde zz]", got)
	}
}

func TestScrollbackBytesStayCompact(t *testing.T) {
	t.Parallel()

	const rows, width = 5000, 80
	sb := NewScrollback(rows)
	style := uv.Style{Fg: ansi.BasicColor(2)}
	for i := range rows {
		line := uv.NewLine(width)
		for x := range width {
			line[x] = uv.Cell{Content: string(rune('a' + (i+x)%26)), Width: 1, Style: style}
		}
		sb.Push(line)
	}

	// 8 bytes per cell plus page overhead; the uv.Line ring it replaced held
	// 112-byte cells.
	if got, limit := sb.Bytes(), uint64(rows*width*8*11/10); got > limit {
		t.Fatalf("Bytes() = %d, want at most %d for %d rows of %d cells", got, limit, rows, width)
	}
	if got := sb.Bytes(); got < uint64(rows*width*8) {
		t.Fatalf("Bytes() = %d, want at least the packed cells' %d bytes", got, rows*width*8)
	}
}

func BenchmarkScrollbackPush(b *testing.B) {
	line := uv.NewLine(120)
	style := uv.Style{Fg: ansi.BasicColor(3)}
	for x := range 100 {
		line[x] = uv.Cell{Content: string(rune('a' + x%26)), Width: 1, Style: style}
	}
	sb := NewScrollback(DefaultScrollbackSize)
	b.ReportAllocs()
	for b.Loop() {
		sb.Push(line)
	}
}

func BenchmarkScrollbackLine(b *testing.B) {
	line := uv.NewLine(120)
	for x := range 100 {
		line[x] = uv.Cell{Content: string(rune('a' + x%26)), Width: 1}
	}
	sb := NewScrollback(DefaultScrollbackSize)
	for range DefaultScrollbackSize {
		sb.Push(line)
	}
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		_ = sb.Line(i % DefaultScrollbackSize)
		i++
	}
}

func TestScrollbackByteLimitEvictsWholePagesOldestFirst(t *testing.T) {
	t.Parallel()

	const width = 100
	tests := []struct {
		name      string
		maxBytes  uint64
		wantPages int
	}{
		{name: "three pages", maxBytes: 3 * histPageCells * 8 * 105 / 100, wantPages: 3},
		{name: "smaller than a page keeps the newest page", maxBytes: 1024, wantPages: 1},
		{name: "no limit", maxBytes: 0, wantPages: 1000 * width / histPageCells},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			sb := NewScrollback(0)
			sb.SetLimits(0, tt.maxBytes)
			for i := range 1000 {
				sb.Push(testLine(fmt.Sprintf("%04d%s", i, strings.Repeat("x", width-4)), width))
			}

			if got := len(sb.pages); got < tt.wantPages || got > tt.wantPages+1 {
				t.Fatalf("pages = %d, want %d (or one more, partly filled)", got, tt.wantPages)
			}
			if tt.maxBytes > 0 && len(sb.pages) > 1 && sb.Bytes() > tt.maxBytes {
				t.Fatalf("Bytes() = %d, over the %d limit", sb.Bytes(), tt.maxBytes)
			}
			if got := lineText(sb.Line(sb.Len() - 1))[:4]; got != "0999" {
				t.Fatalf("newest line = %q..., want 0999", got)
			}
			// What is left starts where a page started: whole pages went.
			if got := sb.firstRow; got != sb.pageAbs[0] {
				t.Fatalf("first row %d is not the start of the oldest page (%d)", got, sb.pageAbs[0])
			}
		})
	}
}

func TestScrollbackLineLimitStillAppliesUnderAByteLimit(t *testing.T) {
	t.Parallel()

	sb := NewScrollback(0)
	sb.SetLimits(10, 1<<30)
	for i := range 100 {
		sb.Push(testLine(fmt.Sprint(i), 10))
	}

	if got := scrollbackText(sb); !slices.Equal(got, []string{"90", "91", "92", "93", "94", "95", "96", "97", "98", "99"}) {
		t.Fatalf("lines = %q, want the 10 newest", got)
	}
}

func TestScrollbackCompactsTablesOfEvictedStyles(t *testing.T) {
	t.Parallel()

	sb := NewScrollback(0)
	sb.SetLimits(0, 4*histPageCells*8)
	// Every row has its own truecolor style, as a gradient or a log with
	// colored timestamps would.
	for i := range 20000 {
		line := testLine("row", 80)
		for x := range 3 {
			line[x].Style = uv.Style{Fg: color.RGBA{R: uint8(i), G: uint8(i >> 8), B: uint8(i >> 16), A: 255}}
		}
		sb.Push(line)
	}

	if got, limit := len(sb.tables.styles), 2*sb.Len()+histTablesCompactMin; got > limit {
		t.Fatalf("style table holds %d entries for %d rows, want compaction to keep it under %d", got, sb.Len(), limit)
	}
	newest := sb.Line(sb.Len() - 1)
	i := 19999
	want := uv.Style{Fg: color.RGBA{R: uint8(i), G: uint8(i >> 8), B: uint8(i >> 16), A: 255}}
	if !newest[0].Style.Equal(&want) {
		t.Fatalf("newest row style = %#v after compaction, want %#v", newest[0].Style, want)
	}
}

func TestScrollbackBytesTracksPopsAndClears(t *testing.T) {
	t.Parallel()

	sb := NewScrollback(0)
	sb.SetLimits(0, 0)
	empty := sb.Bytes()
	for i := range 5000 {
		sb.Push(testLine(fmt.Sprint(i), 80))
	}
	full := sb.Bytes()
	sb.PopNewest(4000)
	popped := sb.Bytes()
	sb.Clear()

	if !(empty < popped && popped < full) {
		t.Fatalf("Bytes() empty=%d popped=%d full=%d, want empty < popped < full", empty, popped, full)
	}
	if got := sb.Bytes(); got != empty {
		t.Fatalf("Bytes() after Clear = %d, want %d", got, empty)
	}
}

func TestScrollbackRowTextIsTheTextOfLine(t *testing.T) {
	t.Parallel()

	r := rand.New(rand.NewPCG(3, 3))
	sb := NewScrollback(1000)
	for i := range 800 {
		row := randomScrollbackRow(r, 30)
		sb.PushWrapped(row, i%3 == 0)
	}
	sb.Reflow(17) // rows that start mid-line, and wide cells moved by the rewrap

	for y := range sb.Len() {
		if got, want := sb.RowText(y), lineText(sb.Line(y)); got != want {
			t.Fatalf("RowText(%d) = %q, want %q", y, got, want)
		}
	}
	if got := sb.RowText(sb.Len()); got != "" {
		t.Fatalf("RowText past the end = %q, want empty", got)
	}
	if got := (*Scrollback)(nil).RowText(0); got != "" {
		t.Fatalf("RowText of no scrollback = %q, want empty", got)
	}
}
