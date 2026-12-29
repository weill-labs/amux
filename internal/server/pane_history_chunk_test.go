package server

import (
	"bytes"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
)

func TestChunkPaneHistoryMessagesSplitsLargeHistoryUnderThreshold(t *testing.T) {
	t.Parallel()

	// History rewraps at the pane's width, so the pane is as wide as the
	// lines. Each line encodes to ~40 KiB, so 16 lines need two chunks at a
	// 512 KiB threshold; the production 4 MiB threshold would need 128 lines
	// and make the test ~8x slower without exercising anything new.
	const (
		lineCount      = 16
		lineWidth      = 1024
		chunkThreshold = 512 << 10
	)

	pane := newFakePane(1, mux.PaneMeta{
		Name:  "pane-1",
		Host:  mux.DefaultHost,
		Color: "f5e0dc",
	}, lineWidth, 2, nil, nil, func(data []byte) (int, error) { return len(data), nil })
	lines := heavyHistoryLines(lineCount, lineWidth)
	mustSeedHistory(t, pane, lines)

	styledHistory, _, _ := pane.StyledHistoryScreenSnapshot()
	chunks, err := chunkPaneHistoryMessages(pane.ID, styledHistory, chunkThreshold, true)
	if err != nil {
		t.Fatalf("chunkPaneHistoryMessages: %v", err)
	}
	if len(chunks) < 2 {
		t.Fatalf("chunk count = %d, want more than one chunk", len(chunks))
	}

	var flat []string
	for i, msg := range chunks {
		if msg.Type != proto.MsgTypePaneHistory {
			t.Fatalf("chunk %d type = %v, want pane history", i, msg.Type)
		}
		if msg.PaneID != pane.ID {
			t.Fatalf("chunk %d pane id = %d, want %d", i, msg.PaneID, pane.ID)
		}
		size, err := estimatePaneHistoryMessageSize(msg, true)
		if err != nil {
			t.Fatalf("estimate chunk %d size: %v", i, err)
		}
		if size > chunkThreshold {
			t.Fatalf("chunk %d size = %d, want <= %d", i, size, chunkThreshold)
		}
		flat = append(flat, msg.History...)
	}

	if got, want := len(flat), len(lines); got != want {
		t.Fatalf("history line count after chunking = %d, want %d", got, want)
	}
	for i, want := range lines {
		if got := flat[i]; got != want {
			t.Fatalf("history line %d = %q, want %q", i, got, want)
		}
	}
}

func TestFindPaneHistoryChunkEndRespectsCellBudget(t *testing.T) {
	t.Parallel()

	// Lines of 4 identical cells encode to a few bytes each, so the byte
	// threshold never splits them; only the cell budget does.
	cells := make([]proto.Cell, 4)
	for i := range cells {
		cells[i] = proto.Cell{Char: "x", Width: 1}
	}
	history := make([]proto.StyledLine, 5)
	for i := range history {
		history[i] = proto.StyledLine{Text: "xxxx", Cells: cells}
	}

	tests := []struct {
		name     string
		start    int
		maxCells int
		want     int
	}{
		{name: "budget fits whole history", start: 0, maxCells: 20, want: 5},
		{name: "budget splits on line boundary", start: 0, maxCells: 8, want: 2},
		{name: "budget mid-line rounds down", start: 1, maxCells: 11, want: 3},
		{name: "line wider than budget still advances", start: 2, maxCells: 3, want: 3},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := findPaneHistoryChunkEnd(1, history, tt.start, paneHistoryChunkThreshold, tt.maxCells, true)
			if err != nil {
				t.Fatalf("findPaneHistoryChunkEnd: %v", err)
			}
			if got != tt.want {
				t.Fatalf("findPaneHistoryChunkEnd(start=%d, maxCells=%d) = %d, want %d", tt.start, tt.maxCells, got, tt.want)
			}
		})
	}
}

func TestNewPaneHistoryMessageCopiesStyledLineHeaders(t *testing.T) {
	t.Parallel()

	history := []proto.StyledLine{
		{
			Text: "line-0",
			Cells: []proto.Cell{
				{Char: "a", Width: 1},
				{Char: "b", Width: 1},
			},
		},
	}

	msg := newPaneHistoryMessage(7, history)

	if got, want := len(msg.StyledHistory), len(history); got != want {
		t.Fatalf("styled history len = %d, want %d", got, want)
	}
	if got, want := msg.History, []string{"line-0"}; len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("history text = %v, want %v", got, want)
	}
	if &msg.StyledHistory[0] == &history[0] {
		t.Fatal("styled history reused caller slice header")
	}
	if len(msg.StyledHistory[0].Cells) != len(history[0].Cells) {
		t.Fatalf("styled history cell count = %d, want %d", len(msg.StyledHistory[0].Cells), len(history[0].Cells))
	}
	if &msg.StyledHistory[0].Cells[0] != &history[0].Cells[0] {
		t.Fatal("styled history cells were deep-cloned, want shared backing cells")
	}

	history[0].Text = "mutated"
	history[0].Cells = nil
	if got, want := msg.StyledHistory[0].Text, "line-0"; got != want {
		t.Fatalf("styled history text = %q, want %q", got, want)
	}
	if got, want := len(msg.StyledHistory[0].Cells), 2; got != want {
		t.Fatalf("styled history cells len after caller mutation = %d, want %d", got, want)
	}
}

func TestPaneHistoryBinaryEncodingDeterministicForIdlePane(t *testing.T) {
	t.Parallel()

	pane := newFakePane(9, mux.PaneMeta{
		Name:  "pane-9",
		Host:  mux.DefaultHost,
		Color: "f5e0dc",
	}, 80, 4, nil, nil, func(data []byte) (int, error) { return len(data), nil })
	t.Cleanup(func() {
		if err := pane.Close(); err != nil {
			t.Fatalf("Close pane: %v", err)
		}
		if err := pane.WaitClosed(); err != nil {
			t.Fatalf("WaitClosed pane: %v", err)
		}
	})

	pane.FeedOutput([]byte("\x1b[31mred\x1b[0m line\r\nplain line\r\n\x1b[1;34mbold blue\x1b[0m\r\nidle"))

	firstHistory := pane.StyledHistorySnapshot()
	secondHistory := pane.StyledHistorySnapshot()
	first := encodePaneHistoryBinaryForTest(t, newPaneHistoryMessage(pane.ID, firstHistory))
	second := encodePaneHistoryBinaryForTest(t, newPaneHistoryMessage(pane.ID, secondHistory))

	if !bytes.Equal(first, second) {
		t.Fatal("consecutive binary pane history encodes for an idle pane differed")
	}
}

func TestHandleAttachChunksLargePaneHistoryDuringBootstrap(t *testing.T) {
	t.Parallel()

	srv, sess, cleanup := newCommandTestSession(t)
	defer cleanup()

	// History rewraps at the pane's width, so the pane is as wide as the
	// lines. Each line encodes to ~40 KiB, so 16 lines need two chunks at a
	// 512 KiB chunk size (see TestChunkPaneHistoryMessagesSplitsLargeHistoryUnderThreshold).
	const (
		lineCount = 16
		lineWidth = 1024
	)
	srv.paneHistoryChunkSize = 512 << 10

	pane := newAttachTestPane(sess, 1, "pane-1", lineWidth, 2)
	lines := heavyHistoryLines(lineCount, lineWidth)
	mustSeedHistory(t, pane, lines)

	w := mux.NewWindow(pane, lineWidth, 3)
	w.ID = 1
	w.Name = "window-1"
	if err := setAttachTestLayout(sess, []*mux.Window{w}, w.ID, []*mux.Pane{pane}); err != nil {
		t.Fatalf("setAttachTestLayout: %v", err)
	}

	serverConn, peerConn := net.Pipe()

	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.handleAttach(newClientConn(serverConn), &proto.Message{
			Type:    proto.MsgTypeAttach,
			Session: sess.Name,
			Cols:    lineWidth,
			Rows:    3,
			AttachCapabilities: &proto.ClientCapabilities{
				BinaryPaneHistory: true,
			},
		})
	}()

	msg := readMsgWithTimeoutDuration(t, peerConn, 15*time.Second)
	if msg.Type != proto.MsgTypeLayout {
		t.Fatalf("first message type = %v, want layout", msg.Type)
	}
	if msg.Layout == nil || len(msg.Layout.Panes) != 1 {
		t.Fatalf("layout panes = %d, want 1", len(msg.Layout.Panes))
	}
	paneCount := len(msg.Layout.Panes)

	var (
		historyMsgs int
		gotHistory  []string
		outputs     int
	)
	for outputs < paneCount {
		msg = readMsgWithTimeoutDuration(t, peerConn, 15*time.Second)
		switch msg.Type {
		case proto.MsgTypePaneHistory:
			historyMsgs++
			gotHistory = append(gotHistory, msg.History...)
		case proto.MsgTypePaneOutput:
			outputs++
		default:
			t.Fatalf("unexpected bootstrap message: %+v", msg)
		}
	}

	if historyMsgs < 2 {
		t.Fatalf("history message count = %d, want at least 2 chunks", historyMsgs)
	}
	if got, want := len(gotHistory), len(lines); got != want {
		t.Fatalf("bootstrapped history line count = %d, want %d", got, want)
	}
	for i, want := range lines {
		if got := gotHistory[i]; got != want {
			t.Fatalf("bootstrapped history line %d = %q, want %q", i, got, want)
		}
	}

	if err := peerConn.Close(); err != nil {
		t.Fatalf("Close peer conn: %v", err)
	}

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("handleAttach did not exit after detach")
	}
}

func TestChunkedPaneHistoryCacheHitReusesPayloads(t *testing.T) {
	// Not parallel: testing.AllocsPerRun panics inside parallel tests.
	const (
		paneID       = 7
		lineCount    = 48
		lineWidth    = 160
		chunkSize    = 2048
		cacheVersion = 1
	)
	history := styledHistoryWithAlternatingCellRuns(lineCount, lineWidth)
	var cache proto.PaneHistoryPayloadCache

	firstMessages, err := chunkPaneHistoryMessagesWithCache(paneID, history, chunkSize, true, &cache, cacheVersion)
	if err != nil {
		t.Fatalf("first chunkPaneHistoryMessagesWithCache: %v", err)
	}
	if len(firstMessages) < 2 {
		t.Fatalf("first chunk count = %d, want multiple chunks", len(firstMessages))
	}
	first := encodePaneHistoryBinaryMessagesForTest(t, firstMessages)

	secondMessages, err := chunkPaneHistoryMessagesWithCache(paneID, history, chunkSize, true, &cache, cacheVersion)
	if err != nil {
		t.Fatalf("second chunkPaneHistoryMessagesWithCache: %v", err)
	}
	second := encodePaneHistoryBinaryMessagesForTest(t, secondMessages)
	if !bytes.Equal(first, second) {
		t.Fatal("chunked pane history bytes changed between stable cacheable sends")
	}

	var dst countingWriter
	writer := proto.NewWriter(&dst)
	writer.SetBinaryPaneHistory(true)
	allocs := testing.AllocsPerRun(100, func() {
		dst.Reset()
		for _, msg := range secondMessages {
			if err := writer.WriteMsg(msg); err != nil {
				t.Fatalf("cached chunk WriteMsg: %v", err)
			}
		}
	})
	if allocs >= float64(len(history)) {
		t.Fatalf("cached chunk write allocations = %.1f, want only per-chunk writer overhead and no paneHistoryCellRuns allocations", allocs)
	}
}

func TestChunkPaneHistoryMessagesWithCacheRejectsInvalidChunkSize(t *testing.T) {
	t.Parallel()

	_, err := chunkPaneHistoryMessagesWithCache(1, []proto.StyledLine{{Text: "line"}}, 0, true, nil, 1)
	if err == nil || !strings.Contains(err.Error(), "invalid pane history chunk size") {
		t.Fatalf("chunkPaneHistoryMessagesWithCache invalid size error = %v, want invalid chunk size", err)
	}
}

func TestChunkPaneHistoryMessagesWithCacheSurfacesEncodeErrors(t *testing.T) {
	t.Parallel()

	history := []proto.StyledLine{{
		Text:  "x",
		Cells: []proto.Cell{{Char: "x", Width: -1}},
	}}
	_, err := chunkPaneHistoryMessagesWithCache(1, history, 1024, true, nil, 1)
	if err == nil || !strings.Contains(err.Error(), "negative cell width") {
		t.Fatalf("chunkPaneHistoryMessagesWithCache encode error = %v, want negative cell width", err)
	}
}

func TestPaneHistoryMessagesFromCachedChunksRejectsInvalidRanges(t *testing.T) {
	t.Parallel()

	history := []proto.StyledLine{{Text: "line"}}
	tests := []struct {
		name  string
		chunk proto.PaneHistoryPayloadChunk
	}{
		{name: "negative start", chunk: proto.PaneHistoryPayloadChunk{Start: -1, End: 1}},
		{name: "empty range", chunk: proto.PaneHistoryPayloadChunk{Start: 0, End: 0}},
		{name: "past end", chunk: proto.PaneHistoryPayloadChunk{Start: 0, End: 2}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			messages, ok := paneHistoryMessagesFromCachedChunks(1, history, []proto.PaneHistoryPayloadChunk{tt.chunk}, nil, 1)
			if ok || messages != nil {
				t.Fatalf("paneHistoryMessagesFromCachedChunks = (%v, %v), want nil false", messages, ok)
			}
		})
	}
}

func encodePaneHistoryBinaryForTest(t *testing.T, msg *proto.Message) []byte {
	t.Helper()

	var buf bytes.Buffer
	writer := proto.NewWriter(&buf)
	writer.SetBinaryPaneHistory(true)
	if err := writer.WriteMsg(msg); err != nil {
		t.Fatalf("WriteMsg: %v", err)
	}
	return append([]byte(nil), buf.Bytes()...)
}

func encodePaneHistoryBinaryMessagesForTest(t *testing.T, messages []*proto.Message) []byte {
	t.Helper()

	var buf bytes.Buffer
	writer := proto.NewWriter(&buf)
	writer.SetBinaryPaneHistory(true)
	for _, msg := range messages {
		if err := writer.WriteMsg(msg); err != nil {
			t.Fatalf("WriteMsg: %v", err)
		}
	}
	return append([]byte(nil), buf.Bytes()...)
}

type countingWriter struct {
	n int
}

func (w *countingWriter) Write(p []byte) (int, error) {
	w.n += len(p)
	return len(p), nil
}

func (w *countingWriter) Reset() {
	w.n = 0
}

func BenchmarkNewPaneHistoryMessage(b *testing.B) {
	history := largeStyledHistoryLines(256, 256)

	b.ReportAllocs()
	b.ResetTimer()

	var msg *proto.Message
	for b.Loop() {
		msg = newPaneHistoryMessage(1, history)
	}
	if msg == nil {
		b.Fatal("newPaneHistoryMessage returned nil")
	}
}

func BenchmarkChunkPaneHistoryMessagesWithCache(b *testing.B) {
	const (
		paneID       = 7
		lineCount    = 160
		lineWidth    = 320
		chunkSize    = 16 * 1024
		cacheVersion = 1
	)
	history := styledHistoryWithAlternatingCellRuns(lineCount, lineWidth)
	var cache proto.PaneHistoryPayloadCache

	messages, err := chunkPaneHistoryMessagesWithCache(paneID, history, chunkSize, true, &cache, cacheVersion)
	if err != nil {
		b.Fatalf("warm chunkPaneHistoryMessagesWithCache: %v", err)
	}
	var dst countingWriter
	writer := proto.NewWriter(&dst)
	writer.SetBinaryPaneHistory(true)
	for _, msg := range messages {
		if err := writer.WriteMsg(msg); err != nil {
			b.Fatalf("warm WriteMsg: %v", err)
		}
	}

	b.ReportAllocs()
	for b.Loop() {
		messages, err := chunkPaneHistoryMessagesWithCache(paneID, history, chunkSize, true, &cache, cacheVersion)
		if err != nil {
			b.Fatalf("chunkPaneHistoryMessagesWithCache: %v", err)
		}
		dst.Reset()
		for _, msg := range messages {
			if err := writer.WriteMsg(msg); err != nil {
				b.Fatalf("WriteMsg: %v", err)
			}
		}
	}
}

func largeStyledHistoryLines(lineCount, lineWidth int) []proto.StyledLine {
	lines := make([]proto.StyledLine, lineCount)
	for i := range lines {
		text := largeHistoryLine(i, lineWidth)

		cells := make([]proto.Cell, 0, len(text))
		for _, r := range text {
			cells = append(cells, proto.Cell{
				Char:  string(r),
				Width: 1,
			})
		}
		lines[i] = proto.StyledLine{
			Text:  text,
			Cells: cells,
		}
	}
	return lines
}

func styledHistoryWithAlternatingCellRuns(lineCount, lineWidth int) []proto.StyledLine {
	lines := make([]proto.StyledLine, lineCount)
	for i := range lines {
		var text strings.Builder
		text.Grow(lineWidth)
		cells := make([]proto.Cell, lineWidth)
		for j := range cells {
			ch := string(byte('a' + ((i + j) % 2)))
			text.WriteString(ch)
			cells[j] = proto.Cell{
				Char:  ch,
				Width: 1,
			}
		}
		lines[i] = proto.StyledLine{
			Text:  text.String(),
			Cells: cells,
		}
	}
	return lines
}

// heavyHistoryLines returns lines of lineWidth cells that each hold a long
// grapheme cluster (a letter and many combining accents), so that a few
// rows make a large history, and no two neighbouring cells are the same,
// so that they do not encode as runs.
func heavyHistoryLines(lineCount, lineWidth int) []string {
	accents := strings.Repeat("\u0301", 20)
	lines := make([]string, lineCount)
	for i := range lines {
		var b strings.Builder
		for x := range lineWidth {
			b.WriteByte(byte('a' + (i+x)%26))
			b.WriteString(accents)
		}
		lines[i] = b.String()
	}
	return lines
}

func largeHistoryLine(i, lineWidth int) string {
	suffix := fmt.Sprintf("-%06d", i)
	return strings.Repeat(string(rune('a'+(i%26))), lineWidth-len(suffix)) + suffix
}
