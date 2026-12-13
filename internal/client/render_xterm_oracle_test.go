//go:build xtermoracle

// The tests in this file replay client frames into xterm.js and need node
// and the packages in scripts/xterm-oracle: run them with make xterm-oracle.

package client

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/proto"
	"github.com/weill-labs/amux/internal/render"
)

func newTracedOracle(t *testing.T, name string, width, height int, layout *proto.LayoutSnapshot) *screenOracle {
	t.Helper()
	o := newScreenOracle(t, width, height, layout)
	// The first layout was drawn before the trace began: start the trace
	// from the frames written so far.
	o.trace = &xtermScenario{Name: name, Width: width, Height: height}
	for _, frame := range o.d.frames {
		o.trace.write(frame)
	}
	return o
}

// resize changes the outer terminal's size, then delivers the layout the
// server sends for it, as syncTerminalSize and the server do.
func (o *screenOracle) resize(width, height int, snap *proto.LayoutSnapshot) {
	o.t.Helper()
	o.check(fmt.Sprintf("before resize to %dx%d", width, height))
	o.width, o.height = width, height
	o.outer.Resize(width, height)
	if o.trace != nil {
		o.trace.Steps = append(o.trace.Steps, xtermStep{Op: "resize", Width: width, Height: height})
	}
	// Nothing is drawn between the resize and the server's new layout, so
	// the screen is checked only once the layout arrives.
	o.twin.Resize(width, height)
	o.d.deliver(&RenderMsg{Typ: RenderMsgLocalAction, Reply: make(chan any, 1), Local: func(cr *ClientRenderer) localRenderResult {
		cr.Resize(width, height)
		return localRenderResult{}
	}})
	o.layout(snap)
}

// local runs fn on the render loop as a local action, as attach.go does
// for keybindings, and runs it directly on the twin.
func (o *screenOracle) local(fn localRenderFunc) {
	o.t.Helper()
	_ = fn(o.twin)
	o.d.deliver(&RenderMsg{Typ: RenderMsgLocalAction, Local: fn, Reply: make(chan any, 1)})
	o.check("local action")
}

// exitMidFrame writes the start of a frame that scrolls with a scroll
// region, cut off after the region is set, then the client's exit sequence:
// a client killed mid-frame.
func (o *screenOracle) exitMidFrame() {
	o.t.Helper()
	for _, frame := range o.d.frames {
		end := strings.Index(frame, "S"+render.ResetScrollRegion)
		if end < 0 {
			continue
		}
		o.trace.write(frame[:end+1])
		o.trace.write(terminalExitSequence(proto.ClientCapabilities{}))
		o.trace.Steps = append(o.trace.Steps, xtermStep{Op: "exit", Label: "exit with a scroll region set"})
		return
	}
	o.t.Fatal("no frame scrolled with a scroll region")
}

// sizedLayout is twoPane80x23 at width by height-1 (the last row is the
// global bar), split side by side or stacked, optionally zoomed.
func sizedLayout(width, height int, stacked bool, zoomed, active uint32) *proto.LayoutSnapshot {
	snap := twoPane80x23()
	h := height - 1
	snap.Width, snap.Height = width, h
	snap.Root.W, snap.Root.H = width, h
	if stacked {
		top := (h - 1) / 2
		snap.Root.Dir = 0 // mux.SplitHorizontal
		snap.Root.Children[0] = proto.CellSnapshot{X: 0, Y: 0, W: width, H: top, IsLeaf: true, Dir: -1, PaneID: 1}
		snap.Root.Children[1] = proto.CellSnapshot{X: 0, Y: top + 1, W: width, H: h - top - 1, IsLeaf: true, Dir: -1, PaneID: 2}
	} else {
		left := (width - 1) / 2
		snap.Root.Children[0] = proto.CellSnapshot{X: 0, Y: 0, W: left, H: h, IsLeaf: true, Dir: -1, PaneID: 1}
		snap.Root.Children[1] = proto.CellSnapshot{X: left + 1, Y: 0, W: width - left - 1, H: h, IsLeaf: true, Dir: -1, PaneID: 2}
	}
	snap.Windows[0].Root = snap.Root
	snap = oracleFocusPane(snap, active)
	snap.ZoomedPaneID = zoomed
	snap.Windows[0].ZoomedPaneID = zoomed
	return snap
}

// tuiRedraw is output in the style of Claude Code: inside synchronized
// output, move up over the input box, erase it, print new transcript lines
// above it and redraw the box and its status line.
func tuiRedraw(rng *rand.Rand, width int) string {
	var b strings.Builder
	b.WriteString("\x1b[?2026h")
	fmt.Fprintf(&b, "\r\x1b[%dA\x1b[J", 4)
	for n := 1 + rng.Intn(4); n > 0; n-- {
		fmt.Fprintf(&b, "\x1b[1m●\x1b[0m %s\r\n", streamLogLine(rng.Intn(1<<20)))
	}
	border := strings.Repeat("─", width-2)
	fmt.Fprintf(&b, "\x1b[38;5;244m╭%s╮\x1b[0m\r\n", border)
	b.WriteString("\x1b[38;5;244m│\x1b[0m > \r\n")
	fmt.Fprintf(&b, "\x1b[38;5;244m╰%s╯\x1b[0m\r\n", border)
	b.WriteString("  \x1b[2m? for shortcuts\x1b[0m")
	b.WriteString("\x1b[?2026l")
	return b.String()
}

// paneWidth reports pane id's width in the layout, zoom included.
func paneWidth(snap *proto.LayoutSnapshot, id uint32) int {
	if snap.ZoomedPaneID == id {
		return snap.Width
	}
	for _, c := range snap.Root.Children {
		if c.PaneID == id {
			return c.W
		}
	}
	return snap.Width
}

// xtermOracleScenarios builds the traces replayed into xterm.js: streams
// into stacked and zoomed panes, Claude Code style redraws, zooming and
// unzooming a streaming pane, resizes mid-stream, an overlay opened and
// closed over a stream, and a client exiting with a region set.
func xtermOracleScenarios(t *testing.T) []*xtermScenario {
	t.Helper()
	var traces []*xtermScenario
	random := []struct {
		name   string
		layout func() *proto.LayoutSnapshot
		panes  []uint32
	}{
		{"random stacked", stackedPane80x23, []uint32{1, 2}},
		{"random zoomed", zoomedPane80x23, []uint32{2}},
		{"random side by side", twoPane80x23, []uint32{1, 2}},
	}
	for _, r := range random {
		for seed := int64(1); seed <= 4; seed++ {
			o := newTracedOracle(t, fmt.Sprintf("%s seed %d", r.name, seed), 80, 24, r.layout())
			runOracleSteps(o, rand.New(rand.NewSource(seed)), r.layout, r.panes)
			traces = append(traces, o.trace)
		}
	}

	// Zooming and unzooming a pane that streams and redraws like Claude
	// Code, while typing into it.
	for seed := int64(1); seed <= 4; seed++ {
		rng := rand.New(rand.NewSource(seed))
		const w, h = 120, 40
		snap := sizedLayout(w, h, false, 0, 1)
		o := newTracedOracle(t, fmt.Sprintf("zoom toggle seed %d", seed), w, h, snap)
		for step := range 120 {
			switch r := rng.Intn(10); {
			case r < 4:
				o.output(1, tuiRedraw(rng, paneWidth(snap, 1)))
			case r < 6:
				var burst strings.Builder
				for n := 1 + rng.Intn(6); n > 0; n-- {
					burst.WriteString(streamLogLine(rng.Intn(1 << 20)))
				}
				o.output(1+uint32(rng.Intn(2)), burst.String())
			case r < 8:
				o.typeKey(string(rune('a' + rng.Intn(26))))
			case r < 9:
				zoomed := uint32(0)
				if snap.ZoomedPaneID == 0 {
					zoomed = 1
				}
				snap = sizedLayout(w, h, step%2 == 0 && zoomed == 0, zoomed, 1)
				o.layout(snap)
			default:
				o.advance(time.Duration(rng.Intn(40)) * time.Millisecond)
			}
		}
		o.settle()
		traces = append(traces, o.trace)
	}

	// Resizing while a stacked and a zoomed pane stream.
	for _, zoomed := range []uint32{0, 2} {
		rng := rand.New(rand.NewSource(7))
		o := newTracedOracle(t, fmt.Sprintf("resize mid-stream zoomed=%d", zoomed), 80, 24, sizedLayout(80, 24, true, zoomed, 2))
		for _, size := range [][2]int{{80, 24}, {110, 34}, {60, 18}, {90, 30}} {
			if size[0] != o.width || size[1] != o.height {
				o.resize(size[0], size[1], sizedLayout(size[0], size[1], true, zoomed, 2))
			}
			for range 30 {
				o.output(2, streamLogLine(rng.Intn(1<<20))+streamLogLine(rng.Intn(1<<20)))
				o.typeKey("x")
				o.advance(time.Duration(rng.Intn(20)) * time.Millisecond)
			}
		}
		o.settle()
		traces = append(traces, o.trace)
	}

	// Another client of a different size takes the layout: the server sizes
	// the window to the latest active client, so this client draws a layout
	// smaller (or larger) than its terminal while a zoomed or full-width pane
	// streams and redraws.
	for _, tc := range []struct {
		name   string
		w, h   int // this client's terminal
		ow, oh int // the other client's terminal
		zoomed uint32
		split  bool // side by side, as pane-9 in a many-column window
	}{
		{"other client smaller, zoomed", 120, 40, 60, 20, 1, false},
		{"other client smaller, stacked", 120, 40, 60, 20, 0, false},
		{"other client smaller, side by side", 200, 60, 50, 30, 0, true},
		{"other client larger, zoomed", 60, 20, 120, 40, 1, false},
	} {
		for seed := int64(1); seed <= 2; seed++ {
			rng := rand.New(rand.NewSource(seed))
			stacked := tc.zoomed == 0 && !tc.split
			own := sizedLayout(tc.w, tc.h, stacked, tc.zoomed, 1)
			other := sizedLayout(tc.ow, tc.oh, stacked, tc.zoomed, 1)
			o := newTracedOracle(t, fmt.Sprintf("%s seed %d", tc.name, seed), tc.w, tc.h, own)
			snap := own
			for range 120 {
				switch r := rng.Intn(10); {
				case r < 3:
					o.output(1, tuiRedraw(rng, paneWidth(snap, 1)))
				case r < 6:
					var burst strings.Builder
					for n := 1 + rng.Intn(6); n > 0; n-- {
						burst.WriteString(streamLogLine(rng.Intn(1 << 20)))
					}
					o.output(1, burst.String())
				case r < 8:
					o.typeKey(string(rune('a' + rng.Intn(26))))
				case r < 9:
					if snap == own {
						snap = other
					} else {
						snap = own
					}
					o.layout(snap)
				default:
					o.advance(time.Duration(rng.Intn(40)) * time.Millisecond)
				}
			}
			o.settle()
			traces = append(traces, o.trace)
		}
	}

	// An overlay (the pane labels) opened and closed while a pane streams.
	for _, zoomed := range []uint32{0, 2} {
		rng := rand.New(rand.NewSource(11))
		o := newTracedOracle(t, fmt.Sprintf("overlay mid-stream zoomed=%d", zoomed), 80, 24, sizedLayout(80, 24, true, zoomed, 2))
		stream := func(n int) {
			for range n {
				o.output(2, streamLogLine(rng.Intn(1<<20))+streamLogLine(rng.Intn(1<<20)))
				o.advance(time.Duration(rng.Intn(20)) * time.Millisecond)
			}
		}
		stream(20)
		o.local(func(cr *ClientRenderer) localRenderResult {
			cr.ShowDisplayPanes()
			return overlayRenderNowResult()
		})
		stream(20)
		o.local(func(cr *ClientRenderer) localRenderResult {
			cr.HideDisplayPanes()
			return overlayRenderNowResult()
		})
		stream(20)
		o.settle()
		o.exitMidFrame()
		traces = append(traces, o.trace)
	}
	return traces
}

// runXtermReplay plays traces into xterm.js with scripts/xterm-oracle and
// returns its report.
func runXtermReplay(t *testing.T, traces []*xtermScenario) (string, error) {
	t.Helper()
	dir, err := filepath.Abs("../../scripts/xterm-oracle")
	if err != nil {
		t.Fatal(err)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatalf("the xterm.js oracle needs node: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "node_modules", "@xterm", "headless")); err != nil {
		t.Fatalf("xterm.js is not installed (make xterm-oracle runs npm ci in scripts/xterm-oracle): %v", err)
	}
	data, err := json.Marshal(traces)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "trace.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if keep := os.Getenv("AMUX_XTERM_TRACE"); keep != "" {
		_ = os.WriteFile(keep, data, 0o600)
	}
	out, err := exec.Command(node, filepath.Join(dir, "replay.mjs"), path).CombinedOutput()
	return string(out), err
}

// TestXtermOracle replays the frames of the oracle scenarios into xterm.js
// and checks every settled screen against the full render there.
func TestXtermOracle(t *testing.T) {
	t.Parallel()

	out, err := runXtermReplay(t, xtermOracleScenarios(t))
	t.Logf("xterm.js replay:\n%s", out)
	if err != nil {
		t.Fatalf("frames leave xterm.js showing the wrong screen: %v", err)
	}
}

// TestXtermOracleDetectsAWrongFrame guards the check itself: a frame that
// scrolls one row too far must be reported.
func TestXtermOracleDetectsAWrongFrame(t *testing.T) {
	t.Parallel()

	o := newTracedOracle(t, "one scroll too far", 80, 24, zoomedPane80x23())
	rng := rand.New(rand.NewSource(1))
	for range 20 {
		o.output(2, streamLogLine(rng.Intn(1<<20))+streamLogLine(rng.Intn(1<<20)))
		o.advance(16 * time.Millisecond)
	}
	o.settle()
	corrupted := false
	for i, step := range o.trace.Steps {
		if step.Op == "write" && strings.Contains(step.Data, "S"+render.ResetScrollRegion) {
			o.trace.Steps[i].Data = strings.Replace(step.Data, "S"+render.ResetScrollRegion, "S\x1b[S"+render.ResetScrollRegion, 1)
			corrupted = true
			break
		}
	}
	if !corrupted {
		t.Fatal("no frame scrolled with a scroll region")
	}
	out, err := runXtermReplay(t, []*xtermScenario{o.trace})
	if err == nil || !strings.Contains(out, "FAIL one scroll too far") {
		t.Fatalf("replay of a frame that scrolls one row too far passed:\n%s", out)
	}
}
