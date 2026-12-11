package vt

import (
	"image/color"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// seededCopy writes sb in the scrollback binary format and seeds an empty
// buffer of width with it.
func seededCopy(t *testing.T, sb *Scrollback, width int) *Scrollback {
	t.Helper()
	dst := NewScrollback(1 << 20)
	dst.Reflow(width)
	if err := dst.SeedBinary(sb.AppendBinary(nil)); err != nil {
		t.Fatalf("SeedBinary: %v", err)
	}
	return dst
}

func TestScrollbackBinaryRoundTripsCells(t *testing.T) {
	t.Parallel()

	r := rand.New(rand.NewPCG(7, 7))
	const width = 40
	src := NewScrollback(1 << 20)
	rows := 3000
	if raceEnabled {
		// Single goroutine: the race detector finds nothing here. 600 rows
		// of 40 cells still span three histPageCells pages.
		rows = 600
	}
	for i := range rows {
		row := randomScrollbackRow(r, width)
		src.PushWrapped(row, i%5 != 4 && len(trimmedForScrollback(row)) == width)
	}
	// Colors of every encoding.
	last := uv.NewLine(width)
	last.Set(0, &uv.Cell{Content: "x", Width: 1, Style: uv.Style{
		Fg:             color.RGBA64{R: 1, G: 2, B: 3, A: 4},
		Bg:             ansi.RGBColor{R: 5, G: 6, B: 7},
		UnderlineColor: ansi.IndexedColor(9),
		Underline:      uv.UnderlineDotted,
	}})
	src.Push(last)

	got := seededCopy(t, src, width)

	if got.Len() != src.Len() {
		t.Fatalf("Len() = %d, want %d", got.Len(), src.Len())
	}
	for y := range src.Len() {
		for x := range width {
			want, wok := src.Cell(x, y)
			have, hok := got.Cell(x, y)
			if wok != hok || !want.Equal(&have) {
				t.Fatalf("cell (%d,%d) = %#v (%v), want %#v (%v)", x, y, have, hok, want, wok)
			}
		}
		if got.Wrapped(y) != src.Wrapped(y) {
			t.Fatalf("Wrapped(%d) = %v, want %v", y, got.Wrapped(y), src.Wrapped(y))
		}
	}
}

func TestScrollbackSeedRewrapsAtTheBufferWidth(t *testing.T) {
	t.Parallel()

	src := NewScrollback(100)
	pushText(src, "0123456789abcdef", 10)
	pushText(src, "short", 10)

	got := seededCopy(t, src, 4)

	want := []string{"0123", "4567", "89ab", "cdef", "shor", "t"}
	if rows := scrollbackText(got); !slices.Equal(rows, want) {
		t.Fatalf("rows = %q, want %q", rows, want)
	}
}

func TestScrollbackSeedGoesBeforeTheBufferRowsAndKeepsTheLimit(t *testing.T) {
	t.Parallel()

	src := NewScrollback(100)
	for _, s := range []string{"saved-1", "saved-2", "saved-3"} {
		pushText(src, s, 10)
	}
	dst := NewScrollback(4)
	pushText(dst, "new-1", 10)
	pushText(dst, "new-2", 10)

	if err := dst.SeedBinary(src.AppendBinary(nil)); err != nil {
		t.Fatalf("SeedBinary: %v", err)
	}

	want := []string{"saved-2", "saved-3", "new-1", "new-2"}
	if rows := scrollbackText(dst); !slices.Equal(rows, want) {
		t.Fatalf("rows = %q, want %q", rows, want)
	}
}

func TestScrollbackSeedEndsTheSavedLineAtTheSeam(t *testing.T) {
	t.Parallel()

	// The newest saved row soft-wrapped onto the screen it was saved with.
	src := NewScrollback(100)
	src.PushWrapped(testLine("0123456789", 10), true)
	dst := NewScrollback(100)
	dst.Reflow(10)
	if err := dst.SeedBinary(src.AppendBinary(nil)); err != nil {
		t.Fatalf("SeedBinary: %v", err)
	}

	pushText(dst, "after", 10)

	want := []string{"0123456789", "after"}
	if rows := scrollbackText(dst); !slices.Equal(rows, want) {
		t.Fatalf("rows = %q, want %q", rows, want)
	}
	if dst.Wrapped(0) {
		t.Fatal("Wrapped(0) = true, want the saved line to end at the seam")
	}
}

func TestScrollbackBinaryKeepsOnlyTheRowsTheBufferKeeps(t *testing.T) {
	t.Parallel()

	src := NewScrollback(3)
	pushText(src, "0123456789abcdefghij", 5) // 4 rows; the line limit keeps 3
	pushText(src, "end", 5)

	got := seededCopy(t, src, 5)

	want := []string{"abcde", "fghij", "end"}
	if rows := scrollbackText(got); !slices.Equal(rows, want) {
		t.Fatalf("rows = %q, want %q", rows, want)
	}
}

func TestScrollbackSeedText(t *testing.T) {
	t.Parallel()

	dst := NewScrollback(100)
	dst.Reflow(4)
	pushText(dst, "live", 4)

	dst.SeedText([]string{"abcdef", "", "ab  ", "界界界"})

	want := []string{"abcd", "ef", "", "ab", "界界", "界", "live"}
	if rows := scrollbackText(dst); !slices.Equal(rows, want) {
		t.Fatalf("rows = %q, want %q", rows, want)
	}
}

func TestScrollbackSeedBinaryRejectsBadData(t *testing.T) {
	t.Parallel()

	src := NewScrollback(100)
	src.Push(uv.Line{{Content: "x", Width: 1, Style: uv.Style{Fg: ansi.BasicColor(1)}, Link: uv.Link{URL: "u"}}})
	src.Push(uv.Line{{Content: "y", Width: 1}})
	good := src.AppendBinary(nil)

	badColor := slices.Clone(good)
	// The style's first color encoding follows the magic, version, width
	// and an empty grapheme table: "AMXH" 1 width 0 styles=1 kind.
	badColor[len(scrollbackFormatMagic)+4] = 99

	tests := []struct {
		name string
		data []byte
	}{
		{name: "not scrollback data", data: []byte("nope!")},
		{name: "unknown version", data: append([]byte(scrollbackFormatMagic), 2)},
		{name: "truncated", data: good[:len(good)-1]},
		{name: "count larger than the data", data: append(append([]byte(scrollbackFormatMagic), scrollbackFormatVersion, 1), 0xff, 0x7f)},
		{name: "unknown color encoding", data: badColor},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dst := NewScrollback(100)
			pushText(dst, "kept", 10)
			if err := dst.SeedBinary(tt.data); err == nil {
				t.Fatal("SeedBinary() = nil, want an error")
			}
			if rows := scrollbackText(dst); !slices.Equal(rows, []string{"kept"}) {
				t.Fatalf("rows after a failed seed = %q, want %q", rows, []string{"kept"})
			}
		})
	}
}

func TestScrollbackBinaryOfNothing(t *testing.T) {
	t.Parallel()

	for _, sb := range []*Scrollback{nil, NewScrollback(10)} {
		dst := NewScrollback(10)
		if err := dst.SeedBinary(sb.AppendBinary(nil)); err != nil || dst.Len() != 0 {
			t.Fatalf("seeding with an empty buffer: err %v, Len %d; want nil, 0", err, dst.Len())
		}
	}
	var none *Scrollback
	none.SeedText([]string{"x"})
	if err := none.SeedBinary([]byte("x")); err != nil {
		t.Fatalf("nil SeedBinary() = %v, want nil", err)
	}
}

func TestEmulatorSeedScrollbackPutsSavedHistoryFirst(t *testing.T) {
	t.Parallel()

	saved := NewEmulator(10, 2)
	_, _ = saved.WriteString("\x1b[31msaved-styled\x1b[m\r\nsaved-2\r\nsaved-3\r\nscreen")
	packed := saved.Scrollback().AppendBinary(nil)

	e := NewEmulator(6, 2)
	if err := e.SeedScrollback(packed, []string{"archived"}); err != nil {
		t.Fatalf("SeedScrollback: %v", err)
	}

	want := []string{"saved-", "styled", "saved-", "2", "archiv", "ed"}
	if got := scrollbackTexts(e); !slices.Equal(got, want) {
		t.Fatalf("scrollback = %q, want %q", got, want)
	}
	if fg := e.Scrollback().CellAt(0, 0).Style.Fg; fg != ansi.BasicColor(1) {
		t.Fatalf("seeded cell Fg = %v, want red", fg)
	}

	if err := e.SeedScrollback([]byte("bad"), nil); err == nil {
		t.Fatal("SeedScrollback(bad data) = nil, want an error")
	}
	e.DisableScrollback()
	if err := e.SeedScrollback(packed, []string{"x"}); err != nil {
		t.Fatalf("SeedScrollback with no scrollback = %v, want nil", err)
	}
}

func BenchmarkScrollbackBinary(b *testing.B) {
	const width = 120
	src := NewScrollback(1 << 30)
	row := testLine(strings.Repeat("x", width), width)
	for range 50_000 {
		src.Push(row)
	}
	data := src.AppendBinary(nil)
	b.Run("append", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = src.AppendBinary(nil)
		}
	})
	b.Run("seed", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			dst := NewScrollback(1 << 30)
			dst.Reflow(width)
			if err := dst.SeedBinary(data); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func TestScrollbackAppendRowsGoAfterTheBufferRowsAndRewrap(t *testing.T) {
	t.Parallel()

	dst := NewScrollback(5)
	dst.Reflow(4)
	pushText(dst, "old", 4)

	// Rows of an 8-column pane: the first line soft-wraps once.
	dst.AppendRows([]uv.Line{
		testLine("abcdefgh", 8),
		testLine("ij", 2),
		testLine("end", 3),
	}, []bool{true, false, false})

	want := []string{"abcd", "efgh", "ij", "end"}
	if rows := scrollbackText(dst); !slices.Equal(rows, append([]string{"old"}, want...)) {
		t.Fatalf("rows = %q, want %q", rows, append([]string{"old"}, want...))
	}
	if got := bufferWraps(dst); !slices.Equal(got, []bool{false, true, true, false, false}) {
		t.Fatalf("wraps = %v, want the appended line to wrap across three rows", got)
	}

	// The limit keeps the newest rows.
	dst.AppendRows([]uv.Line{testLine("x", 1), testLine("y", 1)}, nil)
	if rows := scrollbackText(dst); !slices.Equal(rows, []string{"efgh", "ij", "end", "x", "y"}) {
		t.Fatalf("rows after a second append = %q", rows)
	}

	var none *Scrollback
	none.AppendRows([]uv.Line{testLine("x", 1)}, nil)
	dst.AppendRows(nil, nil)
}

func TestEmulatorAppendScrollback(t *testing.T) {
	t.Parallel()

	e := NewEmulator(5, 2)
	e.AppendScrollback([]uv.Line{testLine("0123456789", 10)}, []bool{false})
	if got, want := scrollbackTexts(e), []string{"01234", "56789"}; !slices.Equal(got, want) {
		t.Fatalf("scrollback = %q, want %q", got, want)
	}
	e.DisableScrollback()
	e.AppendScrollback([]uv.Line{testLine("x", 1)}, nil)
}
