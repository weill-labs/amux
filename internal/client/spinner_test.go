package client

import (
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/weill-labs/amux/internal/config"
	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
	"github.com/weill-labs/amux/internal/render"
	"github.com/weill-labs/amux/internal/vt"
)

const (
	spinnerTestWidth  = 80
	spinnerTestHeight = 13
	brailleFrames     = "⣾⣽⣻⢿⡿⣟⣯⣷"
)

// spinnerScreen drives a client with the spinner on and replays what it
// writes into an emulator standing in for the outer terminal. A twin client
// with the spinner off gets the same input; its full render is the expected
// screen, apart from the icons.
type spinnerScreen struct {
	t        *testing.T
	d        *renderLoopDriver
	twin     *ClientRenderer
	outer    *vt.Emulator
	replayed int

	powerline bool
}

func newSpinnerScreen(t *testing.T, cfg *config.Config, layout *proto.LayoutSnapshot) *spinnerScreen {
	t.Helper()
	newClient := func() *ClientRenderer {
		cr := NewClientRenderer(spinnerTestWidth, spinnerTestHeight)
		t.Cleanup(cr.renderer.Close)
		cr.SetStatusStyle(cfg.EffectiveStatusStyle())
		cr.ConfigureTheme(cfg)
		cr.renderer.withActor(func(st *rendererActorState) {
			st.compositor.TimeNow = func() time.Time { return time.Date(2026, time.December, 29, 12, 0, 0, 0, time.UTC) }
		})
		return cr
	}
	s := &spinnerScreen{t: t, d: newRenderLoopDriver(t, newClient()), twin: newClient(), outer: vt.NewEmulator(spinnerTestWidth, spinnerTestHeight)}
	s.twin.busySpinner = false
	s.powerline = cfg.EffectiveStatusStyle() == config.StatusStylePowerline
	t.Cleanup(func() { _ = s.outer.Close() })
	s.layout(layout)
	return s
}

func (s *spinnerScreen) layout(snap *proto.LayoutSnapshot) {
	s.twin.HandleLayout(snap)
	s.d.deliver(&RenderMsg{Typ: RenderMsgLayout, Layout: snap})
}

func (s *spinnerScreen) output(paneID uint32, data string) {
	s.twin.HandlePaneOutput(paneID, []byte(data))
	s.d.paneOutput(paneID, data)
}

func (s *spinnerScreen) replay() {
	s.t.Helper()
	for ; s.replayed < len(s.d.frames); s.replayed++ {
		if _, err := s.outer.WriteString(s.d.frames[s.replayed]); err != nil {
			s.t.Fatalf("replaying frame: %v", err)
		}
	}
}

// icon returns the character at the left end of the n-th pane's status line.
func (s *spinnerScreen) icon(n int) string {
	s.t.Helper()
	s.replay()
	return s.outer.CellAt(s.iconColumns()[n], 0).Content
}

// iconColumns lists the visible panes' left edges. Every test layout is a
// row of columns, so each icon is on the top row.
func (s *spinnerScreen) iconColumns() []int {
	var columns []int
	s.d.cr.VisibleLayout().Walk(func(cell *mux.LayoutCell) { columns = append(columns, cell.X) })
	return columns
}

// checkOnlyIconsDiffer compares the outer terminal with the static twin's
// full render: only a spinning icon and, in the Powerline style, the arrow
// after it may differ, not any other cell, nor the cursor.
func (s *spinnerScreen) checkOnlyIconsDiffer(step string) {
	s.t.Helper()
	s.replay()
	want := vt.NewEmulator(spinnerTestWidth, spinnerTestHeight)
	defer want.Close()
	if _, err := want.WriteString(s.twin.Render(true)); err != nil {
		s.t.Fatalf("writing twin frame: %v", err)
	}
	green, dark := ansi.HexColor("#"+config.GreenHex), ansi.HexColor("#"+config.Surface0Hex)
	arrow, _ := render.PowerlineSeparators()
	for _, x := range s.iconColumns() {
		glyph := s.outer.CellAt(x, 0).Content
		if !strings.Contains(brailleFrames, glyph) {
			continue
		}
		icon, after := *want.CellAt(x, 0), *want.CellAt(x+1, 0)
		icon.Content = glyph
		icon.Style.Attrs = uv.AttrBold
		if s.powerline {
			icon.Style.Fg, icon.Style.Bg = dark, green
			after.Content = arrow
			after.Style = uv.Style{Fg: green, Bg: after.Style.Bg}
		} else {
			icon.Style.Fg = green
		}
		want.SetCell(x, 0, &icon)
		want.SetCell(x+1, 0, &after)
	}
	if diff := screenDifference(s.outer, want, spinnerTestWidth, spinnerTestHeight); diff != "" {
		s.t.Fatalf("after %s: %s", step, diff)
	}
}

func (s *spinnerScreen) spinning() bool { return s.d.state.spinnerTimer != nil }

// spinnerLayout is a row of panes, busy or idle; pane 1 is active.
func spinnerLayout(busy ...bool) *proto.LayoutSnapshot {
	snap := benchLayoutSnapshot(len(busy), spinnerTestWidth, spinnerTestHeight-1)
	for i := range busy {
		snap.Panes[i].Idle = !busy[i]
		snap.Windows[0].Panes[i].Idle = !busy[i]
	}
	return snap
}

func TestSpinnerRunsOnlyWhilePaneIsBusy(t *testing.T) {
	t.Parallel()

	s := newSpinnerScreen(t, nil, spinnerLayout(false, false))
	if s.spinning() || s.icon(1) != "◇" {
		t.Fatalf("idle panes: spinning = %v, icon = %q; want a still ◇", s.spinning(), s.icon(1))
	}

	s.layout(spinnerLayout(false, true))
	var shown strings.Builder
	for range utf8.RuneCountInString(brailleFrames) {
		shown.WriteString(s.icon(1))
		s.d.advance(config.SpinnerInterval)
	}
	// The cycle starts wherever the clock says, so look for it in two laps.
	if !strings.Contains(brailleFrames+brailleFrames, shown.String()) {
		t.Errorf("icons shown = %q, want one lap of %q", shown.String(), brailleFrames)
	}
	if got := s.icon(0); got != "●" {
		t.Errorf("idle active pane shows %q, want ●", got)
	}

	s.layout(spinnerLayout(false, false))
	written := len(s.d.frames)
	s.d.advance(time.Second)
	if s.spinning() || s.icon(1) != "◇" || len(s.d.frames) != written {
		t.Errorf("idle again: spinning = %v, icon = %q, %d writes in 1s; want a still ◇ and none",
			s.spinning(), s.icon(1), len(s.d.frames)-written)
	}
}

func TestSpinnerTicksEightTimesASecondWithoutFrames(t *testing.T) {
	t.Parallel()

	s := newSpinnerScreen(t, nil, spinnerLayout(true, true, true))
	frames, writes, lastRender := len(s.d.lanes()), len(s.d.frames), s.d.state.lastRender
	for range 1000 {
		s.d.advance(time.Millisecond)
	}
	if got := len(s.d.frames) - writes; got != 8 {
		t.Errorf("writes in 1s = %d, want 8", got)
	}
	if got := len(s.d.lanes()); got != frames {
		t.Errorf("ticks drew %d frames, want none", got-frames)
	}
	if s.d.cr.IsDirty() || s.d.state.lastRender != lastRender {
		t.Error("ticks marked the client dirty or moved the frame limit")
	}
	for _, tick := range s.d.frames[writes:] {
		if moves := strings.Count(tick, "H"); moves != 4 {
			t.Errorf("tick moves the cursor %d times, want 4 (three icons and back): %q", moves, tick)
		}
	}
	if stats := s.d.cr.frameStats.format(); !strings.Contains(stats, "spinner ticks since attach (not counted as frames): 8, ") {
		t.Errorf("frame stats do not report the 8 ticks:\n%s", stats)
	}
}

func TestSpinnerIsGreenInEveryPaneRole(t *testing.T) {
	t.Parallel()

	for _, style := range []string{config.StatusStyleCompact, config.StatusStylePowerline} {
		for _, full := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/full=%v", style, full), func(t *testing.T) {
				t.Parallel()

				layout := spinnerLayout(true, true, true, false)
				layout.Panes[1].Lead = true
				layout.Windows[0].Panes[1].Lead = true
				cfg := &config.Config{Theme: config.ThemeConfig{StatusStyle: style}}
				s := newSpinnerScreen(t, cfg, layout)
				s.d.state.useFull = full
				s.output(1, "$ typed")
				s.d.advance(20 * time.Millisecond)
				for range 3 {
					s.checkOnlyIconsDiffer("a tick")
					for pane := range 3 {
						if got := s.icon(pane); !strings.Contains(brailleFrames, got) {
							t.Errorf("busy pane %d shows %q, want a spinner frame", pane+1, got)
						}
					}
					if got := s.icon(3); got != "◇" {
						t.Errorf("idle pane shows %q, want ◇", got)
					}
					s.d.advance(config.SpinnerInterval)
				}
			})
		}
	}
}

func TestSpinnerStopsWhenBusyPaneIsNotVisible(t *testing.T) {
	t.Parallel()

	zoomed := spinnerLayout(false, true)
	zoomed.ZoomedPaneID = 1
	zoomed.Windows[0].ZoomedPaneID = 1

	otherWindow := spinnerLayout(false)
	hidden := spinnerLayout(true).Windows[0]
	hidden.ID, hidden.Index = 2, 2
	hidden.Panes[0].ID, hidden.Root.PaneID, hidden.ActivePaneID = 9, 9, 9
	otherWindow.Windows = append(otherWindow.Windows, hidden)

	for name, layout := range map[string]*proto.LayoutSnapshot{"zoomed neighbour": zoomed, "other window": otherWindow} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := newSpinnerScreen(t, nil, spinnerLayout(false, true))
			if !s.spinning() {
				t.Fatal("visible busy pane does not spin")
			}
			s.layout(layout)
			if s.spinning() {
				t.Fatal("spinner timer runs with no busy pane visible")
			}
		})
	}
}

func TestSpinnerPausesUnderOverlay(t *testing.T) {
	t.Parallel()

	s := newSpinnerScreen(t, nil, spinnerLayout(true, true))
	redraw := func(change func(*ClientRenderer)) {
		s.d.deliver(&RenderMsg{Typ: RenderMsgLocalAction, Local: func(cr *ClientRenderer) localRenderResult {
			change(cr)
			return localRenderResult{effects: []clientEffect{{kind: clientEffectRenderNow}}}
		}})
	}
	redraw(func(cr *ClientRenderer) { cr.ShowDisplayPanes() })
	if s.spinning() || s.icon(0) != "●" || s.icon(1) != "○" {
		t.Fatalf("under pane labels: spinning = %v, icons %q %q; want still ● ○", s.spinning(), s.icon(0), s.icon(1))
	}
	redraw(func(cr *ClientRenderer) { cr.HideDisplayPanes() })
	if !s.spinning() || !strings.Contains(brailleFrames, s.icon(1)) {
		t.Fatalf("after the labels close: spinning = %v, icon %q; want a spinner", s.spinning(), s.icon(1))
	}
}

func TestSpinnerTickRidesAlongWithDueFrame(t *testing.T) {
	t.Parallel()

	s := newSpinnerScreen(t, nil, spinnerLayout(true, true))
	untilTick := untilNextSpinnerStep(s.d.clock.Now())
	s.d.advance(untilTick - 5*time.Millisecond)
	s.output(2, "a")
	s.d.advance(time.Millisecond)
	s.output(2, "b") // inside the frame limit: its frame is due after the tick
	if s.d.state.renderTimer == nil {
		t.Fatal("no frame is scheduled")
	}
	before, writes := s.icon(1), len(s.d.frames)

	s.d.advance(4 * time.Millisecond)
	if got := len(s.d.frames); got != writes {
		t.Fatalf("tick wrote %d times with a frame due, want none", got-writes)
	}
	s.d.advance(16 * time.Millisecond)
	if got := len(s.d.frames) - writes; got != 1 {
		t.Fatalf("writes = %d, want one frame for both", got)
	}
	if after := s.icon(1); after == before {
		t.Fatalf("frame after the tick still shows %q", after)
	}
	s.checkOnlyIconsDiffer("the shared frame")
}

func TestSpinnerTimerHandlesQueuedMessageFirst(t *testing.T) {
	t.Parallel()

	s := newSpinnerScreen(t, nil, spinnerLayout(true, true))
	s.d.clock.Advance(config.SpinnerInterval)
	msgCh := make(chan *RenderMsg, 1)
	msgCh <- &RenderMsg{Typ: RenderMsgPaneOutput, PaneID: 1, Data: []byte("x")}
	writes := len(s.d.frames)

	if next, exit := s.d.cr.handleSpinnerTimer(s.d.state, msgCh, s.d.write); next != nil || exit {
		t.Fatalf("handleSpinnerTimer = %v, %v; want to carry on", next, exit)
	}
	if got := len(s.d.frames) - writes; got != 1 || !strings.Contains(s.d.frames[writes], "x") {
		t.Fatalf("%d writes, want one frame with the output and the new step", got)
	}
	if !s.spinning() {
		t.Fatal("spinner stopped")
	}

	msgCh <- &RenderMsg{Typ: RenderMsgExit}
	if _, exit := s.d.cr.handleSpinnerTimer(s.d.state, msgCh, s.d.write); !exit {
		t.Fatal("exit message behind a tick did not stop the loop")
	}
	close(msgCh)
	if _, exit := s.d.cr.handleSpinnerTimer(s.d.state, msgCh, s.d.write); !exit {
		t.Fatal("closed channel behind a tick did not stop the loop")
	}
}

// TestSpinnerRunsInRenderCoalesced checks the loop's own select: the first
// frame is drawn before the loop starts, as at attach, and ticks follow it.
func TestSpinnerRunsInRenderCoalesced(t *testing.T) {
	t.Parallel()

	clock := newFakeRenderClock()
	cr := NewClientRenderer(spinnerTestWidth, spinnerTestHeight)
	t.Cleanup(cr.renderer.Close)
	cr.renderClock = clock
	cr.ConfigureTheme(nil)
	cr.HandleLayout(spinnerLayout(true))
	cr.RenderInitialFrame(false)

	// Fire the first timer the loop starts at once; stop at its tick.
	cr.renderClock = immediateFirstTimerClock{clock}
	msgCh := make(chan *RenderMsg)
	writes := 0
	cr.RenderCoalesced(msgCh, func(string) {
		writes++
		close(msgCh)
	})
	if writes != 1 {
		t.Fatalf("writes = %d, want one tick", writes)
	}
}

// immediateFirstTimerClock moves its clock past each timer's deadline as the
// timer is created.
type immediateFirstTimerClock struct{ *fakeRenderClock }

func (c immediateFirstTimerClock) NewTimer(d time.Duration) renderTimer {
	timer := c.fakeRenderClock.NewTimer(d)
	c.Advance(d)
	return timer
}

func TestSpinnerSettingAndIconSet(t *testing.T) {
	t.Parallel()

	ascii := config.ThemeIconsASCII
	tests := []struct {
		name  string
		theme config.ThemeConfig
		want  string // the icons a busy, inactive pane may show
	}{
		{name: "default", want: brailleFrames},
		{name: "ascii", theme: config.ThemeConfig{Icons: &ascii}, want: `|/-\`},
		{name: "static", theme: config.ThemeConfig{BusyIcon: config.BusyIconStatic}, want: "○"},
		{name: "static ascii", theme: config.ThemeConfig{BusyIcon: config.BusyIconStatic, Icons: &ascii}, want: "o"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			s := newSpinnerScreen(t, &config.Config{Theme: tt.theme}, spinnerLayout(false, true))
			var shown []string
			for range 10 {
				if icon := s.icon(1); !slices.Contains(shown, icon) {
					shown = append(shown, icon)
				}
				s.d.advance(config.SpinnerInterval)
			}
			slices.Sort(shown)
			want := strings.Split(tt.want, "")
			slices.Sort(want)
			if !slices.Equal(shown, want) {
				t.Errorf("icons shown = %q, want %q", shown, want)
			}
		})
	}
}

func TestCapturesShowStaticIconsWhileSpinning(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{
		{"--client"},
		{"--client", "--display"},
		{"--client", "--ansi"},
		{"--client", "--colors"},
		{"--client", "--format", "json"},
		{"--client", "pane-2"},
		{"--display"},
		{"--ansi"},
		{},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			t.Parallel()

			s := newSpinnerScreen(t, nil, spinnerLayout(true, true))
			s.output(2, "work")
			s.d.advance(3 * config.SpinnerInterval)
			s.twin.RenderDiff()
			if !strings.Contains(brailleFrames, s.icon(1)) {
				t.Fatalf("terminal shows %q, want a spinner frame", s.icon(1))
			}
			got := s.d.cr.HandleCaptureRequest(args, nil)
			want := s.twin.HandleCaptureRequest(args, nil)
			if got.CmdErr != want.CmdErr || got.CmdOutput != want.CmdOutput {
				t.Fatalf("capture while spinning:\n%s%s\nwant the static client's:\n%s%s", got.CmdOutput, got.CmdErr, want.CmdOutput, want.CmdErr)
			}
			if strings.ContainsAny(got.CmdOutput, brailleFrames) {
				t.Fatalf("capture shows a spinner frame:\n%s", got.CmdOutput)
			}
		})
	}
}

// TestSpinnerRandomSession interleaves output, typing, busy/idle changes and
// ticks, and checks the terminal against a static full render whenever the
// loop has nothing left to draw.
func TestSpinnerRandomSession(t *testing.T) {
	t.Parallel()

	for seed := range int64(20) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()

			rng := rand.New(rand.NewSource(seed))
			busy := []bool{true, false, true}
			s := newSpinnerScreen(t, nil, spinnerLayout(busy...))
			for step := range 150 {
				switch rng.Intn(5) {
				case 0:
					pane := rng.Intn(len(busy))
					busy[pane] = !busy[pane]
					s.layout(spinnerLayout(busy...))
				case 1:
					s.d.cr.MarkLocalInput()
					s.output(1, string(rune('a'+rng.Intn(26))))
				case 2:
					s.output(uint32(1+rng.Intn(len(busy))), streamLogLine(step))
				default:
					s.d.advance(time.Duration(rng.Intn(60)) * time.Millisecond)
				}
				if s.d.cr.IsDirty() {
					continue
				}
				s.checkOnlyIconsDiffer(fmt.Sprintf("step %d", step))
				for pane := range busy {
					if got := strings.Contains(brailleFrames, s.icon(pane)); got != busy[pane] {
						t.Fatalf("step %d: pane %d spinning = %v, want %v", step, pane+1, got, busy[pane])
					}
				}
			}
		})
	}
}

// BenchmarkSpinnerTick is the cost of one tick with six busy panes on a large
// terminal.
func BenchmarkSpinnerTick(b *testing.B) {
	cr := NewClientRenderer(326, 122)
	defer cr.renderer.Close()
	cr.busySpinner = true
	cr.HandleLayout(benchLayoutSnapshot(6, 326, 121))
	cr.RenderDiff()
	bytes := 0
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		bytes += len(cr.renderer.renderSpinnerStep(spinnerStep(time.Now()) + i))
	}
	b.ReportMetric(float64(bytes)/float64(b.N), "B/tick")
}
