package render

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
	"github.com/weill-labs/amux/internal/vt"
)

// scrollPaneData is an emulator-backed pane that reports its scrollback
// pushes, as the client's panes do.
type scrollPaneData struct {
	cursorPaneData
}

func (p *scrollPaneData) ScrollbackPushed() uint64 { return p.emu.ScrollbackPushed() }

// scrollScene is a compositor over emulator-backed panes, rendering only the
// panes written since the last frame, like the client's diff frames.
type scrollScene struct {
	tb     testing.TB
	comp   *Compositor
	root   *mux.LayoutCell
	panes  map[uint32]*scrollPaneData
	dirty  map[uint32]struct{}
	width  int
	height int
}

func newScrollScene(tb testing.TB, root *mux.LayoutCell, width, height int) *scrollScene {
	tb.Helper()
	s := &scrollScene{
		tb:     tb,
		comp:   newTestCompositor(width, height+GlobalBarHeight, "test"),
		root:   root,
		panes:  map[uint32]*scrollPaneData{},
		dirty:  map[uint32]struct{}{},
		width:  width,
		height: height + GlobalBarHeight,
	}
	root.Walk(func(cell *mux.LayoutCell) {
		id := cell.CellPaneID()
		emu := mux.NewVTEmulatorWithScrollback(cell.W, mux.PaneContentHeight(cell.H), mux.DefaultScrollbackLines)
		tb.Cleanup(func() { _ = emu.Close() })
		s.panes[id] = &scrollPaneData{cursorPaneData{
			PaneMeta: PaneMeta{Info: proto.PaneSnapshot{ID: id, Name: fmt.Sprintf("pane-%d", id), Host: "local", Color: "f5e0dc", Idle: true}},
			emu:      emu,
		}}
	})
	return s
}

func (s *scrollScene) lookup(id uint32) PaneData {
	if p, ok := s.panes[id]; ok {
		return p
	}
	return nil
}

func (s *scrollScene) write(id uint32, data string) {
	s.tb.Helper()
	if _, err := s.panes[id].emu.Write([]byte(data)); err != nil {
		s.tb.Fatalf("pane %d write: %v", id, err)
	}
	s.dirty[id] = struct{}{}
}

// frame renders a diff frame of the panes written since the last one.
func (s *scrollScene) frame(overlay OverlayState) string {
	out, _ := s.comp.RenderDiffWithOverlayDirtyStats(s.root, 1, s.lookup, overlay, s.dirty, false)
	s.dirty = map[uint32]struct{}{}
	return out
}

// scrollTestLines returns count lines of width-2 varied characters numbered
// from first, each ending in a newline.
func scrollTestLines(first, count, width int) string {
	var b strings.Builder
	for i := first; i < first+count; i++ {
		for x := 0; x < width-2; x++ {
			b.WriteByte(byte('a' + (i*7+x)%26))
		}
		b.WriteString("\r\n")
	}
	return b.String()
}

func scrollOpSequence(top, bottom, n int) string {
	return fmt.Sprintf("\x1b7\x1b[%d;%dr\x1b[%dS\x1b[r\x1b8", top, bottom, n)
}

func TestRenderDiffScrollsAFullWidthPaneInTheOuterTerminal(t *testing.T) {
	t.Parallel()

	const width, height = 80, 12
	s := newScrollScene(t, mkLeaf(1, 0, 0, width, height), width, height)
	s.write(1, scrollTestLines(0, 30, width))
	s.frame(OverlayState{})

	s.write(1, scrollTestLines(30, 2, width))
	out := s.frame(OverlayState{})

	// Content rows are screen rows 2-12 (1-based) under the status line; the
	// cursor sits on the last one, so the band is rows 2-11 and the new
	// rows are 10 and 11.
	want := HideCursor + Reset + scrollOpSequence(2, 11, 2) + "\x1b[10;1H"
	if !strings.HasPrefix(out, want) {
		t.Fatalf("frame = %q, want it to start %q", out, want)
	}
	if rows := strings.Count(out, "H"); rows != 3 {
		t.Fatalf("frame = %q: %d cursor moves, want 3 (two new rows and the cursor)", out, rows)
	}
}

func TestRenderDiffScrollOpsSkipped(t *testing.T) {
	t.Parallel()

	const width, height = 80, 12
	tests := []struct {
		name    string
		setup   func(*scrollScene)
		overlay OverlayState
	}{
		{name: "scroll regions off", setup: func(s *scrollScene) { s.comp.SetScrollRegions(false) }},
		{name: "chooser over the panes", overlay: OverlayState{Chooser: &ChooserOverlay{Title: "x"}}},
		{name: "text input over the panes", overlay: OverlayState{TextInput: &TextInputOverlay{}}},
		{name: "pane labels shown", overlay: OverlayState{PaneLabels: []PaneOverlayLabel{{PaneID: 1, Label: "a"}}}},
		{name: "drop indicator shown", overlay: OverlayState{DropIndicator: &DropIndicatorOverlay{}}},
		{name: "after a full repaint", setup: func(s *scrollScene) { s.comp.ClearPrevGrid() }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			s := newScrollScene(t, mkLeaf(1, 0, 0, width, height), width, height)
			s.write(1, scrollTestLines(0, 30, width))
			s.frame(OverlayState{})
			if tt.setup != nil {
				tt.setup(s)
			}
			s.write(1, scrollTestLines(30, 2, width))
			if out := s.frame(tt.overlay); strings.Contains(out, "S\x1b[r") {
				t.Fatalf("frame = %q, want no scroll op", out)
			}
		})
	}
}

func TestRenderDiffScrollsPaneOnlyWhenItWasComposed(t *testing.T) {
	t.Parallel()

	// Pane 2's pushes while it was not redrawn count toward its next frame.
	const width, height = 80, 25
	s := newScrollScene(t, buildTwoPaneVertical(width, height), width, height)
	s.write(1, scrollTestLines(0, 30, width))
	s.write(2, scrollTestLines(0, 30, width))
	s.frame(OverlayState{})

	s.write(2, scrollTestLines(30, 1, width))
	delete(s.dirty, 2)
	s.write(1, "x")
	if out := s.frame(OverlayState{}); strings.Contains(out, "S\x1b[r") {
		t.Fatalf("frame without pane 2 = %q, want no scroll op", out)
	}

	s.write(2, scrollTestLines(31, 1, width))
	out := s.frame(OverlayState{})
	// Pane 2's status line is screen row 14 (1-based) and its content rows
	// are 15-25, the last holding the cursor: the band is rows 15-24.
	if want := scrollOpSequence(15, 24, 2); !strings.Contains(out, want) {
		t.Fatalf("frame = %q, want the 2 rows pushed over both writes scrolled: %q", out, want)
	}
}

func TestRenderDiffEmitsScrollOpWithNothingElseToDraw(t *testing.T) {
	t.Parallel()

	// Blank lines scroll text up and leave blank rows, which the op itself
	// produces, so the frame is the op alone.
	const width, height = 80, 12
	s := newScrollScene(t, mkLeaf(1, 0, 0, width, height), width, height)
	s.write(1, scrollTestLines(0, 30, width)+"\x1b[?25l")
	s.frame(OverlayState{})

	s.write(1, "\r\n\r\n")
	out := s.frame(OverlayState{})
	if want := HideCursor + Reset + scrollOpSequence(2, 12, 2); out != want {
		t.Fatalf("frame = %q, want %q", out, want)
	}
}

// screenMismatch compares a replayed outer terminal with the compositor's
// model of it. Blank cells compare by background only: the foreground of a
// space is invisible.
func screenMismatch(display *vt.SafeEmulator, model *ScreenGrid) string {
	for y := 0; y < model.Height; y++ {
		for x := 0; x < model.Width; x++ {
			want := model.Get(x, y)
			got := display.CellAt(x, y)
			wantChar := want.Char
			if wantChar == "" {
				wantChar = " "
			}
			if gotChar := cellContent(got); gotChar != wantChar {
				return fmt.Sprintf("cell (%d,%d) = %q, want %q", x, y, gotChar, wantChar)
			}
			gotStyle := cellStyle(got)
			wantStyle := want.Style
			if wantChar == " " && wantStyle.Attrs&uv.AttrReverse == 0 && wantStyle.Underline == 0 {
				gotStyle = uv.Style{Bg: gotStyle.Bg}
				wantStyle = uv.Style{Bg: wantStyle.Bg}
			}
			if !gotStyle.Equal(&wantStyle) {
				return fmt.Sprintf("cell (%d,%d) %q style = %+v, want %+v", x, y, wantChar, gotStyle, wantStyle)
			}
		}
	}
	return ""
}

// scrollOracleOutput writes one random burst of output to a pane: log
// lines with colors and backgrounds, wide characters at the right edge,
// hyperlinks, screen clears, and codex-style scrolling inside a top margin.
func scrollOracleOutput(rng *rand.Rand, width, height int, n *int) string {
	var b strings.Builder
	line := func() {
		*n++
		switch rng.Intn(5) {
		case 0:
			fmt.Fprintf(&b, "\x1b[3%dm%s\x1b[m", 1+rng.Intn(6), strings.Repeat(string(rune('a'+*n%26)), rng.Intn(width)))
		case 1:
			fmt.Fprintf(&b, "\x1b[4%dmbg %d\x1b[K", 1+rng.Intn(6), *n) // erase with a colored background
		case 2:
			fmt.Fprintf(&b, "%s界", strings.Repeat("w", width-2)) // wide char in the last columns
		case 3:
			fmt.Fprintf(&b, "\x1b]8;;https://example.com/%d\x1b\\link %d\x1b]8;;\x1b\\", *n, *n)
		default:
			fmt.Fprintf(&b, "line %d %s", *n, strings.Repeat("x", rng.Intn(width-12)))
		}
		b.WriteString("\x1b[m\r\n")
	}
	// A hidden cursor means no reset at the end of a frame, so the next one
	// starts with whatever style the outer terminal was left in.
	if rng.Intn(2) == 0 {
		b.WriteString("\x1b[?25l")
	} else {
		b.WriteString("\x1b[?25h")
	}
	switch rng.Intn(10) {
	case 0:
		b.WriteString("\x1b[2J\x1b[H") // clears the screen; pushes may still count
	case 1:
		// codex: history scrolls in a top margin above a fixed viewport.
		fmt.Fprintf(&b, "\x1b[1;%dr\x1b[%d;1H", height-3, height-3)
		for range 1 + rng.Intn(4) {
			line()
		}
		b.WriteString("\x1b[r")
		fmt.Fprintf(&b, "\x1b[%d;1H> prompt %d\x1b[K", height-1, *n)
	default:
		for range 1 + rng.Intn(height+2) {
			line()
		}
	}
	return b.String()
}

func TestRenderDiffScrollOpsReplayToTheModel(t *testing.T) {
	t.Parallel()

	const width, height = 60, 24
	layouts := []struct {
		name string
		root func() *mux.LayoutCell
	}{
		{name: "one pane", root: func() *mux.LayoutCell { return mkLeaf(1, 0, 0, width, height) }},
		{name: "stacked", root: func() *mux.LayoutCell { return buildTwoPaneVertical(width, height) }},
		{name: "full width above a split", root: func() *mux.LayoutCell { return buildThreePaneT(width, height) }},
	}
	for _, layout := range layouts {
		for seed := int64(1); seed <= 8; seed++ {
			t.Run(fmt.Sprintf("%s/seed %d", layout.name, seed), func(t *testing.T) {
				t.Parallel()

				rng := rand.New(rand.NewSource(seed))
				s := newScrollScene(t, layout.root(), width, height)
				display := vt.NewSafeEmulator(width, s.height)
				ids := make([]uint32, 0, len(s.panes))
				for id := range s.panes {
					ids = append(ids, id)
				}
				lines := 0
				ops := 0
				for step := 0; step < 120; step++ {
					id := ids[rng.Intn(len(ids))]
					cell := s.root.FindByPaneID(id)
					s.write(id, scrollOracleOutput(rng, cell.W, mux.PaneContentHeight(cell.H), &lines))
					out := s.frame(OverlayState{})
					ops += strings.Count(out, "S\x1b[r")
					mustWrite(t, display, []byte(out))
					if diff := screenMismatch(display, s.comp.prevGrid); diff != "" {
						t.Fatalf("step %d, after frame %q:\n%s", step, out, diff)
					}
				}
				if ops == 0 {
					t.Fatal("no frame used a scroll op")
				}
			})
		}
	}
}
