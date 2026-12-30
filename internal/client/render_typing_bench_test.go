package client

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
)

// typingBesideStreamScenario is one virtual second of typing into the
// active pane (pane 1) while pane 2 streams `go test -v` style output.
type typingBesideStreamScenario struct {
	streamEvery     time.Duration // one stream chunk per tick
	linesPerChunk   int
	keyEvery        time.Duration // one keystroke per tick
	echoDelay       time.Duration // keystroke to the pane's echo arriving
	scenarioSeconds int
}

var defaultTypingBesideStream = typingBesideStreamScenario{
	streamEvery:     8 * time.Millisecond, // 4 lines per 8ms = 500 lines/s
	linesPerChunk:   4,
	keyEvery:        50 * time.Millisecond, // 20 keys/s
	echoDelay:       2 * time.Millisecond,
	scenarioSeconds: 1,
}

type typingEvent struct {
	at     time.Duration
	key    bool // a keystroke (MarkLocalInput) rather than pane output
	paneID uint32
	data   string
}

// events returns the scenario's keystrokes, echoes and stream chunks in time
// order. streamLine numbers keep successive runs distinct.
func (sc typingBesideStreamScenario) events(typingPaneID, streamPaneID uint32, streamLine *int, typed *int) []typingEvent {
	span := time.Duration(sc.scenarioSeconds) * time.Second
	var events []typingEvent
	for at := time.Duration(0); at < span; at += sc.streamEvery {
		var chunk strings.Builder
		for range sc.linesPerChunk {
			*streamLine++
			chunk.WriteString(streamLogLine(*streamLine))
		}
		events = append(events, typingEvent{at: at, paneID: streamPaneID, data: chunk.String()})
	}
	for at := sc.keyEvery / 2; at < span; at += sc.keyEvery {
		*typed++
		echo := string(rune('a' + *typed%26))
		if *typed%60 == 0 {
			echo = "\r\n$ "
		}
		events = append(events,
			typingEvent{at: at, key: true},
			typingEvent{at: at + sc.echoDelay, paneID: typingPaneID, data: echo},
		)
	}
	slices.SortStableFunc(events, func(a, b typingEvent) int {
		switch {
		case a.at < b.at:
			return -1
		case a.at > b.at:
			return 1
		default:
			return 0
		}
	})
	return events
}

// streamLogLine is one line of test-log style output. Lengths and words
// vary from line to line, as real logs do, so a scroll changes most cells
// of the pane rather than a few digits.
func streamLogLine(n int) string {
	words := []string{"ok", "github.com/weill-labs/amux/internal/render", "PASS", "TestCompositorDiff", "--- FAIL:", "scrollback", "emulator_test.go:812:", "want", "got", "0.042s", "(cached)", "layout"}
	var line strings.Builder
	fmt.Fprintf(&line, "%06d ", n)
	seed := uint32(n)*2654435761 + 1
	for count := 2 + int(seed%9); count > 0; count-- {
		seed = seed*1664525 + 1013904223
		line.WriteString(words[seed%uint32(len(words))])
		line.WriteByte(' ')
	}
	line.WriteString("\r\n")
	return line.String()
}

// run plays the events through the render loop in virtual time, firing
// the render timer whenever it comes due between events.
func (sc typingBesideStreamScenario) run(d *renderLoopDriver, events []typingEvent) {
	start := d.clock.Now()
	for _, ev := range events {
		at := start.Add(ev.at)
		for {
			deadline, ok := d.nextTimerDeadline()
			if !ok || deadline.After(at) {
				break
			}
			d.advanceTo(deadline)
		}
		d.advanceTo(at)
		if ev.key {
			d.cr.MarkLocalInput()
			continue
		}
		d.paneOutput(ev.paneID, ev.data)
	}
	end := start.Add(time.Duration(sc.scenarioSeconds) * time.Second)
	for {
		deadline, ok := d.nextTimerDeadline()
		if !ok || deadline.After(end) {
			break
		}
		d.advanceTo(deadline)
	}
	d.advanceTo(end)
}

// BenchmarkTypingBesideStream measures what typing into one pane costs while
// a neighbour streams output, per virtual second of activity: one op is one
// second. It reports echo-frame size and CPU time, background frames and
// bytes per second and per frame, and echo latency on the loop's (virtual)
// clock. Layouts with full-width panes run with scroll regions on (auto)
// and off. The "/spinner" runs animate every pane's status icon; compare them
// with the run of the same name without it. In "zoomed" the streaming pane is zoomed and typed into.
func BenchmarkTypingBesideStream(b *testing.B) {
	const (
		width        = 326
		layoutHeight = 121
	)
	layouts := []struct {
		name          string
		layout        func() *proto.LayoutSnapshot
		typingPane    uint32
		scrollRegions bool
		spinner       bool
	}{
		{name: "vsplit", layout: func() *proto.LayoutSnapshot { return benchLayoutSnapshot(2, width, layoutHeight) }, typingPane: 1, scrollRegions: true},
		{name: "vsplit/spinner", layout: func() *proto.LayoutSnapshot { return benchLayoutSnapshot(2, width, layoutHeight) }, typingPane: 1, scrollRegions: true, spinner: true},
		{name: "six-columns", layout: func() *proto.LayoutSnapshot { return benchLayoutSnapshot(6, width, layoutHeight) }, typingPane: 1, scrollRegions: true},
		{name: "six-columns/spinner", layout: func() *proto.LayoutSnapshot { return benchLayoutSnapshot(6, width, layoutHeight) }, typingPane: 1, scrollRegions: true, spinner: true},
		{name: "three-columns", layout: func() *proto.LayoutSnapshot { return benchLayoutSnapshot(3, width, layoutHeight) }, typingPane: 1, scrollRegions: true},
		{name: "stacked/scroll-regions-auto", layout: func() *proto.LayoutSnapshot { return stackedBenchLayout(width, layoutHeight) }, typingPane: 1, scrollRegions: true},
		{name: "stacked/scroll-regions-off", layout: func() *proto.LayoutSnapshot { return stackedBenchLayout(width, layoutHeight) }, typingPane: 1},
		{name: "zoomed/scroll-regions-auto", layout: func() *proto.LayoutSnapshot { return zoomedBenchLayout(width, layoutHeight) }, typingPane: 2, scrollRegions: true},
		{name: "zoomed/scroll-regions-off", layout: func() *proto.LayoutSnapshot { return zoomedBenchLayout(width, layoutHeight) }, typingPane: 2},
	}
	for _, layout := range layouts {
		b.Run(layout.name, func(b *testing.B) {
			sc := defaultTypingBesideStream
			cr := NewClientRenderer(width, layoutHeight+1)
			defer cr.renderer.Close()
			cr.SetScrollRegions(layout.scrollRegions)
			cr.busySpinner = layout.spinner
			cr.HandleLayout(layout.layout())
			d := newRenderLoopDriver(b, cr)
			d.deliver(&RenderMsg{Typ: RenderMsgLayout, Layout: layout.layout()})

			var (
				streamLine, typed int
				echoBytes         []int
				echoNanos         []int64
				echoLatencyNanos  []int64
				backgroundFrames  int
				backgroundBytes   int
				totalBytes        int
				totalFrames       int
			)
			// Warm the stream pane to a full screen so every scroll is a
			// full-pane repaint, as in a long-running stream.
			sc.run(d, sc.events(layout.typingPane, 2, &streamLine, &typed))

			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				b.StopTimer()
				events := sc.events(layout.typingPane, 2, &streamLine, &typed)
				cr.frameStats = clientFrameStats{}
				start := d.clock.Now()
				b.StartTimer()

				sc.run(d, events)

				b.StopTimer()
				samples := cr.frameStats.snapshot().samples
				totalFrames += len(samples)
				echoLatencyNanos = append(echoLatencyNanos, keystrokeEchoLatencies(start, events, sc.echoDelay, samples)...)
				for _, sample := range samples {
					totalBytes += sample.ansiBytes
					switch sample.lane {
					case frameLaneEcho:
						echoBytes = append(echoBytes, sample.ansiBytes)
						echoNanos = append(echoNanos, sample.frameDuration.Nanoseconds())
					case frameLaneBackground:
						backgroundFrames++
						backgroundBytes += sample.ansiBytes
					}
				}
				b.StartTimer()
			}
			b.StopTimer()

			seconds := float64(b.N * sc.scenarioSeconds)
			b.ReportMetric(float64(totalBytes)/seconds, "B/s")
			b.ReportMetric(float64(totalFrames)/seconds, "frames/s")
			b.ReportMetric(float64(backgroundBytes)/seconds, "bg-B/s")
			b.ReportMetric(float64(backgroundFrames)/seconds, "bg-frames/s")
			b.ReportMetric(float64(backgroundBytes)/float64(max(backgroundFrames, 1)), "bg-B/frame")
			b.ReportMetric(float64(len(echoBytes))/seconds, "echo-frames/s")
			b.ReportMetric(float64(percentileInt(echoBytes, 50)), "echo-B-p50")
			b.ReportMetric(float64(percentileInt(echoBytes, 99)), "echo-B-p99")
			b.ReportMetric(float64(percentileInt64(echoNanos, 50)), "echo-frame-ns-p50")
			b.ReportMetric(float64(percentileInt64(echoNanos, 99)), "echo-frame-ns-p99")
			b.ReportMetric(float64(percentileInt64(echoLatencyNanos, 50)), "echo-latency-ns-p50")
			b.ReportMetric(float64(percentileInt64(echoLatencyNanos, 99)), "echo-latency-ns-p99")
		})
	}
}

// keystrokeEchoLatencies returns, for each keystroke in events (run from
// start), the time from the keystroke to the first frame written once its
// echo had arrived, whatever lane drew it. Samples are in time order.
func keystrokeEchoLatencies(start time.Time, events []typingEvent, echoDelay time.Duration, samples []clientFrameSample) []int64 {
	var latencies []int64
	next := 0
	for _, ev := range events {
		if !ev.key {
			continue
		}
		keyAt := start.Add(ev.at)
		echoAt := keyAt.Add(echoDelay)
		for next < len(samples) && samples[next].at.Before(echoAt) {
			next++
		}
		if next < len(samples) {
			latencies = append(latencies, samples[next].at.Sub(keyAt).Nanoseconds())
		}
	}
	return latencies
}

// stackedBenchLayout is two full-width panes, pane 1 above pane 2.
func stackedBenchLayout(width, height int) *proto.LayoutSnapshot {
	snap := benchLayoutSnapshot(2, width, height)
	topH := (height - 1) / 2
	snap.Root = proto.CellSnapshot{
		X: 0, Y: 0, W: width, H: height,
		Dir: int(mux.SplitHorizontal),
		Children: []proto.CellSnapshot{
			{X: 0, Y: 0, W: width, H: topH, IsLeaf: true, Dir: -1, PaneID: 1},
			{X: 0, Y: topH + 1, W: width, H: height - topH - 1, IsLeaf: true, Dir: -1, PaneID: 2},
		},
	}
	snap.Windows[0].Root = snap.Root
	return snap
}

// zoomedBenchLayout is the two-pane split with pane 2 zoomed and focused.
func zoomedBenchLayout(width, height int) *proto.LayoutSnapshot {
	snap := benchLayoutSnapshot(2, width, height)
	snap.ActivePaneID = 2
	snap.ZoomedPaneID = 2
	snap.Windows[0].ActivePaneID = 2
	snap.Windows[0].ZoomedPaneID = 2
	return snap
}

func percentileInt64(values []int64, percentile int) int64 {
	if len(values) == 0 {
		return 0
	}
	sorted := slices.Clone(values)
	slices.Sort(sorted)
	return sorted[percentileIndex(len(sorted), percentile)]
}

// TestTypingBesideStreamScenarioRunsInVirtualTime checks the benchmark's
// driver: one virtual second yields one echo frame per keystroke, each
// drawn when its echo arrives, and background frames at the typing cap.
func TestTypingBesideStreamScenarioRunsInVirtualTime(t *testing.T) {
	t.Parallel()

	cr := NewClientRenderer(120, 41)
	t.Cleanup(cr.renderer.Close)
	cr.HandleLayout(benchLayoutSnapshot(2, 120, 40))
	d := newRenderLoopDriver(t, cr)
	cr.renderFrameInterval = 16 * time.Millisecond
	cr.renderPriorityWindow = 40 * time.Millisecond
	d.state = cr.newRenderLoopState()
	d.deliver(&RenderMsg{Typ: RenderMsgLayout, Layout: benchLayoutSnapshot(2, 120, 40)})
	cr.frameStats = clientFrameStats{}

	sc := defaultTypingBesideStream
	var streamLine, typed int
	start := d.clock.Now()
	sc.run(d, sc.events(1, 2, &streamLine, &typed))

	if got, want := d.clock.Now().Sub(start), time.Second; got != want {
		t.Fatalf("virtual time advanced %v, want %v", got, want)
	}
	var echoFrames, backgroundFrames int
	for _, sample := range cr.frameStats.snapshot().samples {
		switch sample.lane {
		case frameLaneEcho:
			echoFrames++
			if sample.echoLatency != sc.echoDelay {
				t.Fatalf("echo latency = %v, want the %v echo delay", sample.echoLatency, sc.echoDelay)
			}
		case frameLaneBackground:
			backgroundFrames++
		}
	}
	if echoFrames != 20 {
		t.Fatalf("echo frames = %d, want 20 (one per keystroke)", echoFrames)
	}
	// 125 stream chunks in 1s; with a keystroke every 50ms the user is
	// typing throughout, so the streaming pane is capped at 20fps.
	if backgroundFrames < 18 || backgroundFrames > 22 {
		t.Fatalf("background frames = %d, want about 20 (20fps cap while typing)", backgroundFrames)
	}
}
