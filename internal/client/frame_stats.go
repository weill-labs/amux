package client

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/weill-labs/amux/internal/proto"
)

const (
	clientFrameStatsWindowSize = 2048
	clientFrameStatsRecentSize = 100
)

// frameLane says what made the render loop draw a frame.
type frameLane int

const (
	// frameLaneOther covers layout, copy-mode, command-error and exit frames.
	frameLaneOther frameLane = iota
	// frameLaneEcho is a priority frame: the active pane's output right after
	// local input, drawn at once so typed characters echo without waiting.
	frameLaneEcho
	// frameLaneBackground is a scheduled frame for pane output, drawn at the
	// frame-rate limit.
	frameLaneBackground
)

var frameLanes = []frameLane{frameLaneEcho, frameLaneBackground, frameLaneOther}

func (l frameLane) String() string {
	switch l {
	case frameLaneEcho:
		return "echo"
	case frameLaneBackground:
		return "background"
	default:
		return "other"
	}
}

type clientFrameSample struct {
	frameDuration   time.Duration
	cellsDiffed     int
	ansiBytes       int
	panesComposited int
	lane            frameLane
	// at is when the frame was written, on the render loop's clock.
	at time.Time
	// echoLatency is the time from the last local input to this frame being
	// written; set only on echo frames.
	echoLatency time.Duration
}

type clientFrameStats struct {
	mu                   sync.Mutex
	samples              [clientFrameStatsWindowSize]clientFrameSample
	next                 int
	count                int
	actorQueueLatencies  [clientFrameStatsWindowSize]time.Duration
	actorQueueNext       int
	actorQueueSampleSize int
	spinnerTicks         int
	spinnerBytes         int
}

type clientFrameStatsSnapshot struct {
	sampleCount           int
	samples               []clientFrameSample
	actorQueueSampleCount int
	actorQueueLatencies   []time.Duration
	spinnerTicks          int
	spinnerBytes          int
}

func (s *clientFrameStats) record(sample clientFrameSample) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.samples[s.next] = sample
	s.next = (s.next + 1) % len(s.samples)
	if s.count < len(s.samples) {
		s.count++
	}
}

// recordSpinnerTick counts a write that only redrew busy panes' icons. Ticks
// are kept out of the frame samples: at 8 a second they would crowd out the
// frames that drew pane output.
func (s *clientFrameStats) recordSpinnerTick(ansiBytes int) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.spinnerTicks++
	s.spinnerBytes += ansiBytes
}

func (s *clientFrameStats) recordActorQueueLatency(latency time.Duration) {
	if latency < 0 {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.actorQueueLatencies[s.actorQueueNext] = latency
	s.actorQueueNext = (s.actorQueueNext + 1) % len(s.actorQueueLatencies)
	if s.actorQueueSampleSize < len(s.actorQueueLatencies) {
		s.actorQueueSampleSize++
	}
}

func (s *clientFrameStats) snapshot() clientFrameStatsSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.count == 0 && s.actorQueueSampleSize == 0 {
		return clientFrameStatsSnapshot{}
	}

	frameStart := s.next - s.count
	if frameStart < 0 {
		frameStart += len(s.samples)
	}

	out := make([]clientFrameSample, 0, s.count)
	for i := 0; i < s.count; i++ {
		idx := (frameStart + i) % len(s.samples)
		out = append(out, s.samples[idx])
	}

	queueStart := s.actorQueueNext - s.actorQueueSampleSize
	if queueStart < 0 {
		queueStart += len(s.actorQueueLatencies)
	}

	queueLatencies := make([]time.Duration, 0, s.actorQueueSampleSize)
	for i := 0; i < s.actorQueueSampleSize; i++ {
		idx := (queueStart + i) % len(s.actorQueueLatencies)
		queueLatencies = append(queueLatencies, s.actorQueueLatencies[idx])
	}
	return clientFrameStatsSnapshot{
		sampleCount:           s.count,
		samples:               out,
		actorQueueSampleCount: s.actorQueueSampleSize,
		actorQueueLatencies:   queueLatencies,
		spinnerTicks:          s.spinnerTicks,
		spinnerBytes:          s.spinnerBytes,
	}
}

func (s *clientFrameStats) format() string {
	snap := s.snapshot()
	if snap.sampleCount == 0 && len(snap.actorQueueLatencies) == 0 {
		return "no frame samples recorded yet"
	}

	durations := make([]time.Duration, 0, len(snap.samples))
	cells := make([]int, 0, len(snap.samples))
	ansiBytes := make([]int, 0, len(snap.samples))
	panes := make([]int, 0, len(snap.samples))
	for _, sample := range snap.samples {
		durations = append(durations, sample.frameDuration)
		cells = append(cells, sample.cellsDiffed)
		ansiBytes = append(ansiBytes, sample.ansiBytes)
		panes = append(panes, sample.panesComposited)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "samples: %d\n", snap.sampleCount)
	if snap.sampleCount == 0 {
		b.WriteString("frame duration: no samples\n")
		b.WriteString("cells diffed: no samples\n")
		b.WriteString("ansi bytes emitted: no samples\n")
		b.WriteString("panes composited: no samples\n")
	} else {
		fmt.Fprintf(&b, "frame duration: p50 %s  p95 %s  p99 %s\n",
			percentileDuration(durations, 50),
			percentileDuration(durations, 95),
			percentileDuration(durations, 99),
		)
		fmt.Fprintf(&b, "cells diffed: p50 %d  p95 %d  p99 %d\n",
			percentileInt(cells, 50),
			percentileInt(cells, 95),
			percentileInt(cells, 99),
		)
		fmt.Fprintf(&b, "ansi bytes emitted: p50 %d  p95 %d  p99 %d\n",
			percentileInt(ansiBytes, 50),
			percentileInt(ansiBytes, 95),
			percentileInt(ansiBytes, 99),
		)
		fmt.Fprintf(&b, "panes composited: p50 %d  p95 %d  p99 %d\n",
			percentileInt(panes, 50),
			percentileInt(panes, 95),
			percentileInt(panes, 99),
		)
		writeFrameLaneStats(&b, snap.samples)
	}
	if len(snap.actorQueueLatencies) == 0 {
		b.WriteString("actor queueing latency: no samples\n")
	} else {
		fmt.Fprintf(&b, "actor queueing latency: p50 %s  p95 %s  p99 %s\n",
			percentileDuration(snap.actorQueueLatencies, 50),
			percentileDuration(snap.actorQueueLatencies, 95),
			percentileDuration(snap.actorQueueLatencies, 99),
		)
	}

	if snap.spinnerTicks > 0 {
		fmt.Fprintf(&b, "spinner ticks since attach (not counted as frames): %d, %d bytes\n", snap.spinnerTicks, snap.spinnerBytes)
	}

	recentStart := len(snap.samples) - clientFrameStatsRecentSize
	if recentStart < 0 {
		recentStart = 0
	}
	if snap.sampleCount == 0 {
		b.WriteString("last 100 frame times (oldest -> newest): no samples")
	} else {
		b.WriteString("last 100 frame times (oldest -> newest): ")
		for i, sample := range snap.samples[recentStart:] {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(sample.frameDuration.String())
		}
	}
	return b.String()
}

func percentileDuration(values []time.Duration, percentile int) time.Duration {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]time.Duration(nil), values...)
	slices.Sort(sorted)
	return sorted[percentileIndex(len(sorted), percentile)]
}

func percentileInt(values []int, percentile int) int {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]int(nil), values...)
	slices.Sort(sorted)
	return sorted[percentileIndex(len(sorted), percentile)]
}

func percentileIndex(n, percentile int) int {
	if n <= 0 {
		return 0
	}
	if percentile <= 0 {
		return 0
	}
	if percentile >= 100 {
		return n - 1
	}
	// Nearest-rank percentile with 1-based rank converted back to 0-based.
	rank := (n*percentile + 99) / 100
	idx := rank - 1
	if idx < 0 {
		return 0
	}
	if idx >= n {
		return n - 1
	}
	return idx
}

func isDebugFramesClientQuery(args []string) bool {
	return len(args) == 1 && args[0] == proto.ClientQueryDebugFramesArg
}

func clientFrameStatsResponse(stats *clientFrameStats) *proto.Message {
	return &proto.Message{
		Type:      proto.MsgTypeCaptureResponse,
		CmdOutput: stats.format() + "\n",
	}
}

// writeFrameLaneStats reports frame counts, sizes and durations per lane,
// echo latency, and frame and byte rates over the sample window.
func writeFrameLaneStats(b *strings.Builder, samples []clientFrameSample) {
	byLane := make(map[frameLane][]clientFrameSample, len(frameLanes))
	var echoLatencies []time.Duration
	for _, sample := range samples {
		byLane[sample.lane] = append(byLane[sample.lane], sample)
		if sample.lane == frameLaneEcho {
			echoLatencies = append(echoLatencies, sample.echoLatency)
		}
	}

	b.WriteString("frames by lane:")
	for _, lane := range frameLanes {
		fmt.Fprintf(b, "  %s %d", lane, len(byLane[lane]))
	}
	b.WriteString("\n")
	for _, lane := range []frameLane{frameLaneEcho, frameLaneBackground} {
		laneSamples := byLane[lane]
		if len(laneSamples) == 0 {
			fmt.Fprintf(b, "%s frames: no samples\n", lane)
			continue
		}
		durations := make([]time.Duration, 0, len(laneSamples))
		ansiBytes := make([]int, 0, len(laneSamples))
		panes := make([]int, 0, len(laneSamples))
		for _, sample := range laneSamples {
			durations = append(durations, sample.frameDuration)
			ansiBytes = append(ansiBytes, sample.ansiBytes)
			panes = append(panes, sample.panesComposited)
		}
		fmt.Fprintf(b, "%s frames: duration p50 %s  p95 %s  p99 %s; ansi bytes p50 %d  p95 %d  p99 %d; panes composited p50 %d  p95 %d  p99 %d\n",
			lane,
			percentileDuration(durations, 50), percentileDuration(durations, 95), percentileDuration(durations, 99),
			percentileInt(ansiBytes, 50), percentileInt(ansiBytes, 95), percentileInt(ansiBytes, 99),
			percentileInt(panes, 50), percentileInt(panes, 95), percentileInt(panes, 99),
		)
	}
	if len(echoLatencies) == 0 {
		b.WriteString("echo latency (input to frame written): no samples\n")
	} else {
		fmt.Fprintf(b, "echo latency (input to frame written): p50 %s  p95 %s  p99 %s\n",
			percentileDuration(echoLatencies, 50),
			percentileDuration(echoLatencies, 95),
			percentileDuration(echoLatencies, 99),
		)
	}
	writeFrameRates(b, samples)
}

// writeFrameRates reports frames/s and bytes/s between the first and last
// sample. The first frame opens the window, so its bytes are not counted.
func writeFrameRates(b *strings.Builder, samples []clientFrameSample) {
	if len(samples) < 2 {
		b.WriteString("rates: need 2 or more frames\n")
		return
	}
	span := samples[len(samples)-1].at.Sub(samples[0].at)
	if span <= 0 {
		b.WriteString("rates: frames have no time span\n")
		return
	}
	totalBytes := 0
	laneBytes := make(map[frameLane]int, len(frameLanes))
	for _, sample := range samples[1:] {
		totalBytes += sample.ansiBytes
		laneBytes[sample.lane] += sample.ansiBytes
	}
	seconds := span.Seconds()
	fmt.Fprintf(b, "rates over %s: %.1f frames/s  %.0f bytes/s;", span.Round(time.Millisecond), float64(len(samples)-1)/seconds, float64(totalBytes)/seconds)
	for _, lane := range frameLanes {
		fmt.Fprintf(b, "  %s %.0f bytes/s", lane, float64(laneBytes[lane])/seconds)
	}
	b.WriteString("\n")
}
