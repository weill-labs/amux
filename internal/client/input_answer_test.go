package client

import (
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/config"
	"github.com/weill-labs/amux/internal/proto"
)

func TestInputAnswers(t *testing.T) {
	t.Parallel()

	// Pane 1 starts idle. Each step happens at its time and is one of: the
	// user's input, output of the pane, or a layout with the pane busy or idle.
	type step struct {
		at    time.Duration
		event string
	}
	const ms = time.Millisecond
	tests := []struct {
		name          string
		steps         []step
		wantAnswering bool
		wantStarts    int // times output reported that the pane started working
	}{
		{name: "untouched pane", steps: []step{{0, "output"}, {0, "busy"}}},
		{name: "busy without output", steps: []step{{0, "input"}, {10 * ms, "busy"}}},
		{name: "answers a click", steps: []step{{0, "input"}, {10 * ms, "output"}, {11 * ms, "busy"}}, wantAnswering: true},
		{name: "answers steady typing for long", steps: []step{
			{0, "input"}, {10 * ms, "output"}, {11 * ms, "busy"},
			{900 * ms, "input"}, {910 * ms, "output"},
			{1800 * ms, "input"}, {1810 * ms, "output"},
			{2700 * ms, "input"}, {2710 * ms, "output"},
		}, wantAnswering: true},
		{name: "goes on just short of the window", steps: []step{
			{0, "input"}, {10 * ms, "output"}, {11 * ms, "busy"}, {999 * ms, "output"},
		}, wantAnswering: true},
		{name: "goes on past the window", steps: []step{
			{0, "input"}, {10 * ms, "output"}, {11 * ms, "busy"}, {1000 * ms, "output"}, {1100 * ms, "output"},
		}, wantStarts: 1},
		{name: "input does not stop a working pane", steps: []step{
			{0, "output"}, {1 * ms, "busy"}, {500 * ms, "input"}, {510 * ms, "output"},
		}},
		{name: "input does not stop a pane that went on to work", steps: []step{
			{0, "input"}, {10 * ms, "output"}, {11 * ms, "busy"}, {1000 * ms, "output"}, {1100 * ms, "input"}, {1110 * ms, "output"},
		}, wantStarts: 1},
		{name: "old input", steps: []step{{0, "input"}, {5000 * ms, "output"}, {5001 * ms, "busy"}}},
		{name: "touched after its work is over", steps: []step{
			{0, "output"}, {1 * ms, "busy"}, {2000 * ms, "idle"}, {3000 * ms, "input"}, {3010 * ms, "output"}, {3011 * ms, "busy"},
		}, wantAnswering: true},
		{name: "works after an answer and a rest", steps: []step{
			{0, "input"}, {10 * ms, "output"}, {11 * ms, "busy"}, {2010 * ms, "idle"}, {3000 * ms, "output"}, {3001 * ms, "busy"},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var a inputAnswers
			start := time.Unix(1000, 0)
			a.layout(spinnerLayout(false, false))
			starts := 0
			for _, s := range tt.steps {
				switch now := start.Add(s.at); s.event {
				case "input":
					a.input(1, now)
				case "output":
					if a.output(1, now) {
						starts++
					}
				default:
					a.layout(spinnerLayout(s.event == "busy", false))
				}
			}
			if got := a.answering(1); got != tt.wantAnswering {
				t.Errorf("answering = %v, want %v", got, tt.wantAnswering)
			}
			if starts != tt.wantStarts {
				t.Errorf("started working %d times, want %d", starts, tt.wantStarts)
			}
			if a.answering(2) {
				t.Error("the other pane is answering too")
			}
		})
	}
}

func TestInputAnswersForgetsClosedPanes(t *testing.T) {
	t.Parallel()

	var a inputAnswers
	a.input(2, time.Unix(1000, 0))
	a.output(2, time.Unix(1000, 0))
	a.layout(spinnerLayout(false))
	if len(a.load()) != 1 || a.answering(2) {
		t.Fatalf("panes = %v, want only pane 1", a.load())
	}
}

func TestSenderReportsPaneInput(t *testing.T) {
	t.Parallel()

	client, server := net.Pipe()
	defer server.Close()
	go func() {
		reader := proto.NewReader(server)
		for {
			if _, err := reader.ReadMsg(); err != nil {
				return
			}
		}
	}()
	sender := newMessageSender(client)
	defer sender.Close()
	cr := NewClientRenderer(spinnerTestWidth, spinnerTestHeight)
	defer cr.renderer.Close()
	cr.HandleLayout(spinnerLayout(false, false, false)) // pane 1 is active
	var targets []uint32
	sender.onPaneInput = func(paneID uint32) {
		targets = append(targets, paneID)
		cr.notePaneInput(paneID)
	}

	writePaneInput(sender, 2, []byte("\x1b[<0;1;1M"))
	sender.Command("focus", []string{"3"})
	_ = sender.Send(&proto.Message{Type: proto.MsgTypeInput, Input: []byte("x")})

	if want := []uint32{2, 0}; !slices.Equal(targets, want) {
		t.Errorf("input targets = %v, want %v", targets, want)
	}
	for pane, want := range map[uint32]bool{1: true, 2: true, 3: false} {
		if got := !cr.inputAnswers.load()[pane].lastInput.IsZero(); got != want {
			t.Errorf("pane %d has input = %v, want %v", pane, got, want)
		}
	}
}

// Input and output come from different goroutines; neither may lose the
// other's change. Run with -race.
func TestInputAnswersConcurrentInputAndOutput(t *testing.T) {
	t.Parallel()

	var a inputAnswers
	a.layout(spinnerLayout(false, false))
	now := time.Unix(1000, 0)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 1000 {
			a.input(1, now.Add(time.Duration(i)))
		}
	}()
	for i := range 1000 {
		a.output(2, now)
		a.layout(spinnerLayout(false, i%2 == 0))
	}
	<-done
	if got, want := a.load()[1].lastInput, now.Add(999); !got.Equal(want) {
		t.Errorf("last input = %v, want %v", got, want)
	}
	if a.load()[2].busy {
		t.Error("pane 2 is busy, want the last layout's idle")
	}
}

// touch sends the user's input to a pane, which redraws at once; the server
// then calls the pane busy.
func (s *spinnerScreen) touch(paneID uint32, redraw string, layout *proto.LayoutSnapshot) {
	s.t.Helper()
	s.d.cr.notePaneInput(paneID)
	s.output(paneID, redraw)
	s.d.advance(20 * time.Millisecond)
	s.layout(layout)
}

func TestAnsweringPaneIsDrawnIdleUntilItWorks(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name   string
		pane   int
		output string // what the pane prints once it works
	}{
		{name: "active pane", pane: 1, output: "working"},
		{name: "other pane", pane: 2, output: "working"},
		{name: "output that changes nothing on the screen", pane: 2, output: "\x1b[m"},
	} {
		for _, full := range []bool{false, true} {
			t.Run(tt.name+map[bool]string{true: "/full"}[full], func(t *testing.T) {
				t.Parallel()

				idle, busy := spinnerLayout(false, false), spinnerLayout(tt.pane == 1, tt.pane == 2)
				s := newSpinnerScreen(t, nil, idle)
				s.d.state.useFull = full
				s.touch(uint32(tt.pane), "redraw", busy)
				s.twin.HandleLayout(idle)
				s.checkOnlyIconsDiffer("the answer")
				writes := len(s.d.frames)
				s.d.advance(900 * time.Millisecond)
				if s.spinning() || len(s.d.frames) != writes {
					t.Fatalf("while it only answered: spinning = %v, %d writes; want none", s.spinning(), len(s.d.frames)-writes)
				}

				s.twin.HandleLayout(busy)
				s.d.advance(100 * time.Millisecond)
				s.output(uint32(tt.pane), tt.output)
				s.d.advance(20 * time.Millisecond)
				if got := s.icon(tt.pane - 1); !s.spinning() || !strings.Contains(brailleFrames, got) {
					t.Fatalf("working pane shows %q, want a spinner frame", got)
				}
				s.checkOnlyIconsDiffer("the work")
			})
		}
	}
}

func TestInputDoesNotStopRunningSpinner(t *testing.T) {
	t.Parallel()

	s := newSpinnerScreen(t, nil, spinnerLayout(false, true))
	for range 30 {
		s.d.cr.notePaneInput(2)
		s.output(2, "x")
		s.d.advance(50 * time.Millisecond)
		if got := s.icon(1); !s.spinning() || !strings.Contains(brailleFrames, got) {
			t.Fatalf("working pane shows %q while the user types in it, want a spinner frame", got)
		}
	}
}

// An answer costs the frame that shows it and nothing else.
func TestAnswersDrawNoExtraFrames(t *testing.T) {
	t.Parallel()

	s := newSpinnerScreen(t, nil, spinnerLayout(false, false))
	s.touch(1, "a", spinnerLayout(true, false))
	writes := len(s.d.frames)
	for range 20 {
		s.d.cr.MarkLocalInput()
		s.d.cr.notePaneInput(1)
		s.output(1, "x")
		s.d.advance(100 * time.Millisecond)
	}
	if got := len(s.d.frames) - writes; got != 20 {
		t.Errorf("20 echoed keys drew %d frames, want 20", got)
	}
}

func TestStaticBusyIconIgnoresInput(t *testing.T) {
	t.Parallel()

	cfg := &config.Config{Theme: config.ThemeConfig{BusyIcon: config.BusyIconStatic}}
	s := newSpinnerScreen(t, cfg, spinnerLayout(false, false))
	s.touch(2, "redraw", spinnerLayout(false, true))
	if got := s.icon(1); got != "○" {
		t.Errorf("busy pane shows %q, want the static busy icon ○", got)
	}
}
