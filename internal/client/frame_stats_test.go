package client

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/proto"
)

func TestClientFrameStatsFormatIncludesPercentilesAndRecentFrames(t *testing.T) {
	t.Parallel()

	var stats clientFrameStats
	for i := 1; i <= 120; i++ {
		stats.record(clientFrameSample{
			frameDuration:   time.Duration(i) * time.Millisecond,
			cellsDiffed:     i,
			ansiBytes:       i * 10,
			panesComposited: (i % 3) + 1,
		})
	}

	got := stats.format()

	for _, want := range []string{
		"samples: 120",
		"frame duration",
		"p50 60ms",
		"p95 114ms",
		"p99 119ms",
		"cells diffed",
		"ansi bytes emitted",
		"panes composited",
		"actor queueing latency",
		"last 100 frame times (oldest -> newest): 21ms, 22ms",
		"119ms, 120ms",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("format missing %q:\n%s", want, got)
		}
	}
}

func TestClientFrameStatsFormatIncludesActorQueueingLatencyPercentiles(t *testing.T) {
	t.Parallel()

	var stats clientFrameStats
	stats.record(clientFrameSample{
		frameDuration:   time.Millisecond,
		cellsDiffed:     10,
		ansiBytes:       100,
		panesComposited: 1,
	})
	for i := 1; i <= 5; i++ {
		stats.recordActorQueueLatency(time.Duration(i) * time.Millisecond)
	}

	got := stats.format()
	if !strings.Contains(got, "actor queueing latency: p50 3ms  p95 5ms  p99 5ms") {
		t.Fatalf("format missing actor queueing latency percentiles:\n%s", got)
	}
}

func TestClientFrameStatsFormatIncludesQueueLatencyWithoutFrameSamples(t *testing.T) {
	t.Parallel()

	var stats clientFrameStats
	stats.recordActorQueueLatency(2 * time.Millisecond)

	got := stats.format()
	for _, want := range []string{
		"samples: 0",
		"frame duration: no samples",
		"actor queueing latency: p50 2ms  p95 2ms  p99 2ms",
		"last 100 frame times (oldest -> newest): no samples",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("format missing %q:\n%s", want, got)
		}
	}
}

func TestRenderNowRecordsFrameStats(t *testing.T) {
	t.Parallel()

	cr := buildTestRenderer(t)
	state := &clientRenderLoopState{renderFrameInterval: time.Millisecond}

	cr.renderNow(state, func(string) {})

	snap := cr.frameStats.snapshot()
	if snap.sampleCount != 1 {
		t.Fatalf("sampleCount = %d, want 1", snap.sampleCount)
	}
	if len(snap.samples) != 1 {
		t.Fatalf("len(samples) = %d, want 1", len(snap.samples))
	}

	sample := snap.samples[0]
	if sample.frameDuration < 0 {
		t.Fatalf("frameDuration = %v, want non-negative", sample.frameDuration)
	}
	if sample.cellsDiffed != 80*24 {
		t.Fatalf("cellsDiffed = %d, want %d", sample.cellsDiffed, 80*24)
	}
	if sample.ansiBytes <= 0 {
		t.Fatalf("ansiBytes = %d, want > 0", sample.ansiBytes)
	}
	if sample.panesComposited != 2 {
		t.Fatalf("panesComposited = %d, want 2", sample.panesComposited)
	}
}

func TestHandleCaptureRequestDebugFrames(t *testing.T) {
	t.Parallel()

	cr := buildTestRenderer(t)
	state := &clientRenderLoopState{renderFrameInterval: time.Millisecond}
	cr.renderNow(state, func(string) {})

	resp := cr.HandleCaptureRequest([]string{proto.ClientQueryDebugFramesArg}, nil)
	if resp.Type != proto.MsgTypeCaptureResponse {
		t.Fatalf("type = %d, want %d", resp.Type, proto.MsgTypeCaptureResponse)
	}
	if resp.CmdErr != "" {
		t.Fatalf("CmdErr = %q, want empty", resp.CmdErr)
	}
	for _, want := range []string{"frame duration", "last 100 frame times"} {
		if !strings.Contains(resp.CmdOutput, want) {
			t.Fatalf("debug frames output missing %q:\n%s", want, resp.CmdOutput)
		}
	}
}

func TestRenderCoalescedRecordsActorQueueLatency(t *testing.T) {
	t.Parallel()

	cr := buildTestRenderer(t)
	cr.renderFrameInterval = time.Millisecond
	msgCh := make(chan *RenderMsg, 2)
	rendered := make(chan struct{}, 1)
	done := make(chan struct{})

	go func() {
		cr.RenderCoalesced(msgCh, func(string) {
			rendered <- struct{}{}
		})
		close(done)
	}()

	if !sendRenderMsg(msgCh, nil, &RenderMsg{
		Typ:    RenderMsgPaneOutput,
		PaneID: 1,
		Data:   []byte("queued output"),
	}) {
		t.Fatal("sendRenderMsg returned false")
	}

	select {
	case <-rendered:
	case <-time.After(renderHangTimeout):
		t.Fatal("queued pane output did not render")
	}

	snap := cr.frameStats.snapshot()
	if snap.actorQueueSampleCount == 0 {
		t.Fatal("actorQueueSampleCount = 0, want queued message latency sample")
	}

	msgCh <- &RenderMsg{Typ: RenderMsgExit}
	close(msgCh)
	<-done
}

func TestRenderCoalescedPendingMsgQueueLatencyIncludesPriorityRenderTime(t *testing.T) {
	t.Parallel()

	cr := NewClientRenderer(80, 24)
	cr.HandleLayout(twoPane80x23())
	cr.RenderDiff()
	cr.renderFrameInterval = time.Hour
	cr.renderPriorityWindow = time.Hour
	cr.MarkLocalInput()

	msgCh := make(chan *RenderMsg, 4)
	sendRenderMsg(msgCh, nil, &RenderMsg{Typ: RenderMsgPaneOutput, PaneID: 2, Data: []byte("background")})
	sendRenderMsg(msgCh, nil, &RenderMsg{Typ: RenderMsgPaneOutput, PaneID: 1, Data: []byte("typed")})
	reply := make(chan any, 1)
	sendRenderMsg(msgCh, nil, &RenderMsg{
		Typ:   RenderMsgLocalAction,
		Local: func(*ClientRenderer) localRenderResult { return localRenderResult{} },
		Reply: reply,
	})

	done := make(chan struct{})
	firstWrite := true
	const slowRender = 80 * time.Millisecond
	go func() {
		cr.RenderCoalesced(msgCh, func(string) {
			if firstWrite {
				firstWrite = false
				time.Sleep(slowRender)
			}
		})
		close(done)
	}()

	select {
	case <-reply:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("pending local action did not run")
	}

	var maxLatency time.Duration
	for _, latency := range cr.frameStats.snapshot().actorQueueLatencies {
		if latency > maxLatency {
			maxLatency = latency
		}
	}
	if maxLatency < slowRender/2 {
		t.Fatalf("max actor queue latency = %v, want it to include slow priority render time %v", maxLatency, slowRender)
	}

	msgCh <- &RenderMsg{Typ: RenderMsgExit}
	close(msgCh)
	<-done
}

func TestClientFrameStatsFormatReportsLanesEchoLatencyAndRates(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, time.December, 11, 12, 0, 0, 0, time.UTC)
	var stats clientFrameStats
	// One second of frames: echo frames on even 100ms ticks, background
	// frames on odd ones, and one other frame at the end.
	for i := 0; i <= 9; i++ {
		sample := clientFrameSample{
			frameDuration:   time.Duration(i+1) * time.Millisecond,
			ansiBytes:       100,
			panesComposited: 1,
			lane:            frameLaneEcho,
			at:              base.Add(time.Duration(i) * 100 * time.Millisecond),
			echoLatency:     time.Duration(i+1) * time.Millisecond,
		}
		if i%2 == 1 {
			sample.lane = frameLaneBackground
			sample.ansiBytes = 1000
			sample.panesComposited = 2
			sample.echoLatency = 0
		}
		stats.record(sample)
	}
	stats.record(clientFrameSample{lane: frameLaneOther, ansiBytes: 500, at: base.Add(time.Second)})

	got := stats.format()
	for _, want := range []string{
		"frames by lane:  echo 5  background 5  other 1\n",
		"echo frames: duration p50 5ms  p95 9ms  p99 9ms; ansi bytes p50 100  p95 100  p99 100; panes composited p50 1  p95 1  p99 1\n",
		"background frames: duration p50 6ms  p95 10ms  p99 10ms; ansi bytes p50 1000  p95 1000  p99 1000; panes composited p50 2  p95 2  p99 2\n",
		"echo latency (input to frame written): p50 5ms  p95 9ms  p99 9ms\n",
		// The first frame opens the window: 10 frames and 4*100 + 5*1000 +
		// 500 bytes over 1s.
		"rates over 1s: 10.0 frames/s  5900 bytes/s;  echo 400 bytes/s  background 5000 bytes/s  other 500 bytes/s\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("format missing %q:\n%s", want, got)
		}
	}
}

func TestClientFrameStatsFormatLaneEdgeCases(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, time.December, 11, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name    string
		samples []clientFrameSample
		want    []string
	}{
		{
			name:    "one frame has no rate window",
			samples: []clientFrameSample{{lane: frameLaneOther, at: at}},
			want: []string{
				"frames by lane:  echo 0  background 0  other 1\n",
				"echo frames: no samples\n",
				"background frames: no samples\n",
				"echo latency (input to frame written): no samples\n",
				"rates: need 2 or more frames\n",
			},
		},
		{
			name:    "frames at one instant have no time span",
			samples: []clientFrameSample{{at: at}, {at: at}},
			want:    []string{"rates: frames have no time span\n"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var stats clientFrameStats
			for _, sample := range tt.samples {
				stats.record(sample)
			}
			got := stats.format()
			for _, want := range tt.want {
				if !strings.Contains(got, want) {
					t.Fatalf("format missing %q:\n%s", want, got)
				}
			}
		})
	}
}

func TestRenderLoopRecordsFrameLanesAndEchoLatency(t *testing.T) {
	t.Parallel()

	cr := buildTestRenderer(t)
	cr.renderFrameInterval = 16 * time.Millisecond
	cr.renderPriorityWindow = 40 * time.Millisecond
	d := newRenderLoopDriver(t, cr)
	d.deliver(&RenderMsg{Typ: RenderMsgLayout, Layout: twoPane80x23()})

	// Background output 1ms after the layout frame waits for the timer.
	d.advance(time.Millisecond)
	d.paneOutput(2, "background tick")
	d.advance(15 * time.Millisecond)

	// A keystroke echoed 3ms later is drawn at once as an echo frame.
	d.cr.MarkLocalInput()
	d.advance(3 * time.Millisecond)
	d.paneOutput(d.cr.ActivePaneID(), "x")

	want := []frameLane{frameLaneOther, frameLaneBackground, frameLaneEcho}
	if got := d.lanes(); !slices.Equal(got, want) {
		t.Fatalf("frame lanes = %v, want %v", got, want)
	}
	snap := cr.frameStats.snapshot()
	echo := snap.samples[2]
	if echo.echoLatency != 3*time.Millisecond {
		t.Fatalf("echo latency = %v, want 3ms (input to frame on the loop clock)", echo.echoLatency)
	}
	if got, want := echo.at.Sub(snap.samples[0].at), 19*time.Millisecond; got != want {
		t.Fatalf("echo frame written %v after the layout frame, want %v", got, want)
	}
}
