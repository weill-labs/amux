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

	for seed := range uint64(20) {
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
