package client

import (
	"fmt"
	"image/color"
	"math/rand"
	"strings"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
	"github.com/weill-labs/amux/internal/render"
	"github.com/weill-labs/amux/internal/vt"
)

// screenOracle checks that the frames the render loop writes leave the
// outer terminal showing the right screen. The loop's frames are replayed
// into a vt emulator standing in for the outer terminal. A twin renderer
// gets the same layouts and pane output and draws each expected screen with
// the full renderer (clear, then every cell), a path independent of the
// diff emitter, into a second emulator. Whenever the loop has nothing left
// to draw, the two screens must match cell for cell.
type screenOracle struct {
	t             *testing.T
	width, height int
	d             *renderLoopDriver
	twin          *ClientRenderer
	outer         *vt.Emulator
	replayed      int // frames of d.frames already written to outer
	checks        int
	// trace, if set, records the frames and settled screens for replay
	// into xterm.js (see render_xterm_oracle_test.go).
	trace *xtermScenario
}

func newScreenOracle(t *testing.T, width, height int, layout *proto.LayoutSnapshot) *screenOracle {
	t.Helper()
	cr := NewClientRenderer(width, height)
	twin := NewClientRenderer(width, height)
	t.Cleanup(cr.renderer.Close)
	t.Cleanup(twin.renderer.Close)
	// Freeze the global bar's clock in both renderers so a minute rollover
	// between a frame and its full render cannot differ.
	for _, r := range []*ClientRenderer{cr, twin} {
		withRendererActorValue(r.renderer, func(st *rendererActorState) struct{} {
			st.compositor.TimeNow = func() time.Time { return time.Date(2026, time.December, 11, 12, 0, 0, 0, time.UTC) }
			return struct{}{}
		})
	}
	cr.renderFrameInterval = 16 * time.Millisecond
	cr.renderPriorityWindow = 40 * time.Millisecond
	o := &screenOracle{
		t:      t,
		width:  width,
		height: height,
		d:      newRenderLoopDriver(t, cr),
		twin:   twin,
		outer:  vt.NewEmulator(width, height),
	}
	t.Cleanup(func() { _ = o.outer.Close() })
	o.layout(layout)
	return o
}

func (o *screenOracle) layout(snap *proto.LayoutSnapshot) {
	o.t.Helper()
	o.twin.HandleLayout(snap)
	o.d.deliver(&RenderMsg{Typ: RenderMsgLayout, Layout: snap})
	o.check("layout")
}

func (o *screenOracle) output(paneID uint32, data string) {
	o.t.Helper()
	o.twin.HandlePaneOutput(paneID, []byte(data))
	o.d.paneOutput(paneID, data)
	o.check(fmt.Sprintf("pane %d output %q", paneID, data))
}

// typeKey marks local input and delivers the active pane's echo, as a
// keystroke does.
func (o *screenOracle) typeKey(echo string) {
	o.t.Helper()
	o.d.cr.MarkLocalInput()
	o.output(o.d.cr.ActivePaneID(), echo)
}

func (o *screenOracle) advance(by time.Duration) {
	o.t.Helper()
	o.d.advance(by)
	o.check(fmt.Sprintf("advance %v", by))
}

// settle runs virtual time on until the loop has drawn everything pending.
func (o *screenOracle) settle() {
	o.t.Helper()
	for range 100 {
		if !o.d.cr.IsDirty() {
			break
		}
		o.d.advance(16 * time.Millisecond)
	}
	if o.d.cr.IsDirty() {
		o.t.Fatal("render loop still dirty after 1.6s of virtual time")
	}
	o.check("settle")
}

// check replays new frames into the outer emulator and, if nothing is left
// to draw, compares it with the twin's full render.
func (o *screenOracle) check(step string) {
	o.t.Helper()
	for ; o.replayed < len(o.d.frames); o.replayed++ {
		if _, err := o.outer.WriteString(o.d.frames[o.replayed]); err != nil {
			o.t.Fatalf("replaying frame: %v", err)
		}
		o.trace.write(o.d.frames[o.replayed])
	}
	if o.d.cr.IsDirty() {
		return
	}
	o.checks++
	want := vt.NewEmulator(o.width, o.height)
	defer want.Close()
	full := o.twin.Render(true)
	if _, err := want.WriteString(full); err != nil {
		o.t.Fatalf("writing twin frame: %v", err)
	}
	o.trace.check(step, full, emulatorText(o.outer, o.width, o.height))
	if diff := screenDifference(o.outer, want, o.width, o.height); diff != "" {
		o.t.Fatalf("after %s the outer screen differs from the full render:\n%s\nouter:\n%s\nwant:\n%s",
			step, diff, emulatorText(o.outer, o.width, o.height), emulatorText(want, o.width, o.height))
	}
}

// screenDifference describes the first few cells, and the cursor, where got
// and want differ; empty means they match.
func screenDifference(got, want *vt.Emulator, width, height int) string {
	var diffs []string
	for y := 0; y < height && len(diffs) < 5; y++ {
		for x := 0; x < width && len(diffs) < 5; x++ {
			g, w := got.CellAt(x, y), want.CellAt(x, y)
			if !sameOracleCell(g, w) {
				diffs = append(diffs, fmt.Sprintf("cell (%d,%d): got %s, want %s", x, y, describeOracleCell(g), describeOracleCell(w)))
			}
		}
	}
	if gp, wp := got.CursorPosition(), want.CursorPosition(); gp != wp {
		diffs = append(diffs, fmt.Sprintf("cursor: got %v, want %v", gp, wp))
	}
	if gh, wh := got.CursorHidden(), want.CursorHidden(); gh != wh {
		diffs = append(diffs, fmt.Sprintf("cursor hidden: got %v, want %v", gh, wh))
	}
	return strings.Join(diffs, "\n")
}

// sameOracleCell reports whether two cells look the same. A blank cell's
// foreground is invisible unless it is underlined or reversed, so it is
// compared on background alone.
func sameOracleCell(a, b *uv.Cell) bool {
	if a == nil || b == nil {
		return a == b
	}
	if oracleContent(a) != oracleContent(b) || a.Width != b.Width || !a.Link.Equal(&b.Link) {
		return false
	}
	if oracleBlank(a) && oracleBlank(b) {
		return colorsEqual(a.Style.Bg, b.Style.Bg)
	}
	return a.Style.Equal(&b.Style)
}

func oracleBlank(c *uv.Cell) bool {
	return oracleContent(c) == " " && c.Style.Underline == 0 && c.Style.Attrs&uv.AttrReverse == 0
}

func colorsEqual(a, b color.Color) bool {
	if a == nil || b == nil {
		return a == b
	}
	ar, ag, ab, aa := a.RGBA()
	br, bg, bb, ba := b.RGBA()
	return ar == br && ag == bg && ab == bb && aa == ba
}

func oracleContent(c *uv.Cell) string {
	if c.Content == "" && c.Width == 1 {
		return " "
	}
	return c.Content
}

func describeOracleCell(c *uv.Cell) string {
	if c == nil {
		return "<nil>"
	}
	return fmt.Sprintf("%q width %d style %+v link %q", c.Content, c.Width, c.Style, c.Link.URL)
}

func emulatorText(e *vt.Emulator, width, height int) string {
	var b strings.Builder
	for y := range height {
		for x := range width {
			c := e.CellAt(x, y)
			switch {
			case c == nil:
				b.WriteByte('?')
			case c.Width == 0:
			case c.Content == "":
				b.WriteByte(' ')
			default:
				b.WriteString(c.Content)
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// oraclePaneOutput returns one random chunk of pane output: plain and
// coloured lines, lines that wrap, wide characters, cursor moves that
// overwrite, clears, scroll regions, hyperlinks and the alternate screen.
func oraclePaneOutput(rng *rand.Rand) string {
	words := []string{"ok", "PASS", "render", "pane", "日本語", "🙂", "wrap-me-around-the-edge-of-a-narrow-pane", "x", "--- FAIL:"}
	line := func() string {
		var b strings.Builder
		for n := 1 + rng.Intn(8); n > 0; n-- {
			b.WriteString(words[rng.Intn(len(words))])
			b.WriteByte(' ')
		}
		return b.String()
	}
	switch rng.Intn(12) {
	case 0:
		return fmt.Sprintf("\x1b[3%dm%s\x1b[0m\r\n", 1+rng.Intn(6), line())
	case 1:
		return fmt.Sprintf("\x1b[1;4;48;5;%dm%s\x1b[0m\r\n", rng.Intn(256), line())
	case 2:
		return fmt.Sprintf("\x1b[%d;%dH%s", 1+rng.Intn(20), 1+rng.Intn(30), line())
	case 3:
		return "\x1b[2J\x1b[H" + line()
	case 4:
		return fmt.Sprintf("\x1b[%d;%dr\x1b[%d;1H%s\r\n%s\r\n\x1b[r", 2+rng.Intn(5), 10+rng.Intn(8), 12, line(), line())
	case 5:
		return "\x1b]8;;https://example.com/" + words[rng.Intn(len(words))] + "\x1b\\link\x1b]8;;\x1b\\ " + line() + "\r\n"
	case 6:
		return "\x1b[?1049h\x1b[H\x1b[2J" + line() + "\r\n" + line()
	case 7:
		return "\x1b[?1049l"
	case 8:
		return fmt.Sprintf("\x1b[%dK", rng.Intn(3))
	default:
		var b strings.Builder
		for n := 1 + rng.Intn(6); n > 0; n-- {
			b.WriteString(line())
			b.WriteString("\r\n")
		}
		return b.String()
	}
}

// stackedPane80x23 is twoPane80x23 split top and bottom, so both panes are
// full width and can scroll with scroll regions.
func stackedPane80x23() *proto.LayoutSnapshot {
	snap := twoPane80x23()
	snap.Root.Dir = int(mux.SplitHorizontal)
	snap.Root.Children[0] = proto.CellSnapshot{X: 0, Y: 0, W: 80, H: 11, IsLeaf: true, Dir: -1, PaneID: 1}
	snap.Root.Children[1] = proto.CellSnapshot{X: 0, Y: 12, W: 80, H: 11, IsLeaf: true, Dir: -1, PaneID: 2}
	snap.Windows[0].Root = snap.Root
	return snap
}

// zoomedPane80x23 is twoPane80x23 with pane 2 zoomed to the whole window.
func zoomedPane80x23() *proto.LayoutSnapshot {
	snap := oracleFocusPane(twoPane80x23(), 2)
	snap.ZoomedPaneID = 2
	snap.Windows[0].ZoomedPaneID = 2
	return snap
}

func oracleFocusPane(snap *proto.LayoutSnapshot, paneID uint32) *proto.LayoutSnapshot {
	snap.ActivePaneID = paneID
	for i := range snap.Windows {
		snap.Windows[i].ActivePaneID = paneID
	}
	return snap
}

// TestRenderOracleFramesMatchFullRender replays randomized streams of pane
// output, typed echoes, focus changes and time passing through the render
// loop, and checks each settled outer screen against the full renderer.
func TestRenderOracleFramesMatchFullRender(t *testing.T) {
	t.Parallel()

	layouts := []struct {
		name   string
		layout func() *proto.LayoutSnapshot
		panes  []uint32
		// scrolls: full-width panes, so some frames must use scroll ops.
		scrolls bool
	}{
		{name: "two panes", layout: twoPane80x23, panes: []uint32{1, 2}},
		{name: "three panes", layout: threePane80x23, panes: []uint32{1, 2, 3}},
		{name: "stacked panes", layout: stackedPane80x23, panes: []uint32{1, 2}, scrolls: true},
		{name: "zoomed pane", layout: zoomedPane80x23, panes: []uint32{2}, scrolls: true},
	}
	for _, layout := range layouts {
		t.Run(layout.name, func(t *testing.T) {
			t.Parallel()

			// Each seed writes only its own slot, and the "seeds" group
			// returns only after all of its parallel seeds finish.
			var scrollOps [8]int
			t.Run("seeds", func(t *testing.T) {
				for seed := int64(1); seed <= int64(len(scrollOps)); seed++ {
					t.Run(fmt.Sprintf("%d", seed), func(t *testing.T) {
						t.Parallel()

						o := runOracleScenario(t, rand.New(rand.NewSource(seed)), layout.layout, layout.panes)
						for _, frame := range o.d.frames {
							scrollOps[seed-1] += strings.Count(frame, "S"+render.ResetScrollRegion)
						}
					})
				}
			})
			total := 0
			for _, n := range scrollOps {
				total += n
			}
			if layout.scrolls && total == 0 {
				t.Fatal("no frame scrolled a full-width pane with a scroll region")
			}
			if !layout.scrolls && total > 0 {
				t.Fatalf("%d scroll ops with only split panes, want none", total)
			}
		})
	}
}

// runOracleScenario plays 150 random steps (pane output, bursts of log
// lines, keystrokes, focus changes, time passing), checking every settled
// screen, and returns the oracle with its frames.
func runOracleScenario(t *testing.T, rng *rand.Rand, layout func() *proto.LayoutSnapshot, panes []uint32) *screenOracle {
	t.Helper()
	o := newScreenOracle(t, 80, 24, layout())
	runOracleSteps(o, rng, layout, panes)
	return o
}

func runOracleSteps(o *screenOracle, rng *rand.Rand, layout func() *proto.LayoutSnapshot, panes []uint32) {
	t := o.t
	t.Helper()
	for range 150 {
		switch r := rng.Intn(22); {
		case r < 9:
			o.output(panes[rng.Intn(len(panes))], oraclePaneOutput(rng))
		case r < 11:
			// A burst of long log lines, as a stream scrolls.
			var burst strings.Builder
			for n := 1 + rng.Intn(8); n > 0; n-- {
				burst.WriteString(streamLogLine(rng.Intn(1 << 20)))
			}
			o.output(panes[rng.Intn(len(panes))], burst.String())
		case r < 17:
			o.typeKey(string(rune('a' + rng.Intn(26))))
		case r < 18:
			o.layout(oracleFocusPane(layout(), panes[rng.Intn(len(panes))]))
		default:
			o.advance(time.Duration(rng.Intn(40)) * time.Millisecond)
		}
	}
	o.settle()
	if o.checks < 10 {
		t.Fatalf("only %d settled screens checked, want at least 10", o.checks)
	}
}

// TestRenderOracleDetectsAWrongFrame guards the oracle itself: a frame
// that writes a stray cell must be reported.
func TestRenderOracleDetectsAWrongFrame(t *testing.T) {
	t.Parallel()

	cr := NewClientRenderer(80, 24)
	t.Cleanup(cr.renderer.Close)
	cr.HandleLayout(twoPane80x23())
	cr.HandlePaneOutput(1, []byte("hello"))
	full := vt.NewEmulator(80, 24)
	t.Cleanup(func() { _ = full.Close() })
	_, _ = full.WriteString(cr.Render(true))

	corrupted := vt.NewEmulator(80, 24)
	t.Cleanup(func() { _ = corrupted.Close() })
	_, _ = corrupted.WriteString(cr.Render(true) + "\x1b[5;5HZ")

	if diff := screenDifference(corrupted, full, 80, 24); !strings.Contains(diff, "cell (4,4)") {
		t.Fatalf("screenDifference missed the stray cell at (4,4): %q", diff)
	}
	if diff := screenDifference(full, full, 80, 24); diff != "" {
		t.Fatalf("screenDifference of a screen with itself = %q, want empty", diff)
	}
}
