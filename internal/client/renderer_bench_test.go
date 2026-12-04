package client

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/config"
	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
)

func benchTerminalPayload(n int) []byte {
	fragments := []string{
		"\033[32m$ \033[0mls -la\r\n",
		"\033[1;34mdrwxr-xr-x\033[0m  5 user staff  160 Mar 15 10:00 \033[1;34m.\033[0m\r\n",
		"\033[1;34mdrwxr-xr-x\033[0m  3 user staff   96 Mar 14 09:00 \033[1;34m..\033[0m\r\n",
		"\033[0;32m-rw-r--r--\033[0m  1 user staff 1234 Mar 15 10:00 \033[0mmain.go\033[0m\r\n",
		"\033[0;32m-rw-r--r--\033[0m  1 user staff  567 Mar 14 09:30 \033[0;33mREADME.md\033[0m\r\n",
		"\033[0;32m-rwxr-xr-x\033[0m  1 user staff 8901 Mar 15 09:50 \033[0;31mamux\033[0m\r\n",
	}

	buf := make([]byte, 0, n)
	for len(buf) < n {
		for _, f := range fragments {
			buf = append(buf, f...)
			if len(buf) >= n {
				break
			}
		}
	}
	return buf[:n]
}

func benchLayoutSnapshot(n, width, height int) *proto.LayoutSnapshot {
	panes := make([]proto.PaneSnapshot, 0, n)
	for i := 1; i <= n; i++ {
		panes = append(panes, proto.PaneSnapshot{
			ID:    uint32(i),
			Name:  fmt.Sprintf("pane-%d", i),
			Host:  "local",
			Color: config.AccentColor(uint32(i - 1)),
		})
	}

	var root proto.CellSnapshot
	if n == 1 {
		root = proto.CellSnapshot{
			X: 0, Y: 0, W: width, H: height,
			IsLeaf: true, Dir: -1, PaneID: 1,
		}
	} else {
		root = proto.CellSnapshot{
			X: 0, Y: 0, W: width, H: height,
			Dir: int(mux.SplitVertical),
		}
		x := 0
		cellW := (width - (n - 1)) / n
		for i := 1; i <= n; i++ {
			w := cellW
			if i == n {
				w = width - x
			}
			root.Children = append(root.Children, proto.CellSnapshot{
				X: x, Y: 0, W: w, H: height,
				IsLeaf: true, Dir: -1, PaneID: uint32(i),
			})
			x += w + 1
		}
	}

	window := proto.WindowSnapshot{
		ID:           1,
		Name:         "window-1",
		Index:        1,
		ActivePaneID: 1,
		Root:         root,
		Panes:        panes,
	}

	return &proto.LayoutSnapshot{
		SessionName:    "bench",
		ActivePaneID:   1,
		Width:          width,
		Height:         height,
		Root:           root,
		Panes:          panes,
		Windows:        []proto.WindowSnapshot{window},
		ActiveWindowID: 1,
	}
}

func benchRendererWithContent(n int) (*Renderer, map[uint32]proto.PaneAgentStatus) {
	const width = 200
	const layoutHeight = 23

	r := NewWithScrollback(width, layoutHeight+1, mux.DefaultScrollbackLines)
	snap := benchLayoutSnapshot(n, width, layoutHeight)
	r.HandleLayout(snap)

	payload := benchTerminalPayload(80 * 24)
	status := make(map[uint32]proto.PaneAgentStatus, n)
	for _, pane := range snap.Panes {
		r.HandlePaneOutput(pane.ID, payload)
		status[pane.ID] = proto.PaneAgentStatus{
			Idle:           true,
			CurrentCommand: "bash",
		}
	}

	return r, status
}

func benchScrollbackPayload(paneID uint32, lines int) []byte {
	var b strings.Builder
	for line := 0; line < lines; line++ {
		fmt.Fprintf(&b, "\x1b[3%dm pane-%d live line %03d %s\x1b[0m\r\n", (int(paneID)+line)%8, paneID, line, "scrollback payload")
	}
	return []byte(b.String())
}

func benchWideScrollbackPayload(paneID uint32, width, lines int) []byte {
	var b strings.Builder
	lineWidth := max(1, width-1)
	for line := 0; line < lines; line++ {
		prefix := fmt.Sprintf("pane-%d scrollback row %04d ", paneID, line)
		if len(prefix) > lineWidth {
			prefix = prefix[:lineWidth]
		}
		fmt.Fprintf(&b, "\x1b[3%dm%s%s\x1b[0m\r\n", (int(paneID)+line)%8, prefix, strings.Repeat("x", lineWidth-len(prefix)))
	}
	return []byte(b.String())
}

func benchRenderSnapshotScreen(width, height int) []byte {
	var b strings.Builder
	lineWidth := max(1, width-1)
	for row := 0; row < height; row++ {
		prefix := fmt.Sprintf("render snapshot row %03d ", row)
		if len(prefix) > lineWidth {
			prefix = prefix[:lineWidth]
		}
		fmt.Fprintf(&b, "\x1b[%d;1H\x1b[3%dm%s%s\x1b[0m", row+1, row%8, prefix, strings.Repeat("x", lineWidth-len(prefix)))
	}
	return []byte(b.String())
}

func benchRenderSnapshotScreenChanges(width, height, count int) [][]byte {
	payloads := make([][]byte, count)
	row := height / 2
	lineWidth := max(1, width-1)
	for i := range payloads {
		prefix := fmt.Sprintf("busy output tick %04d ", i)
		if len(prefix) > lineWidth {
			prefix = prefix[:lineWidth]
		}
		payloads[i] = []byte(fmt.Sprintf("\x1b[%d;1H\x1b[3%dm%s%s\x1b[0m", row+1, i%8, prefix, strings.Repeat("y", lineWidth-len(prefix))))
	}
	return payloads
}

func benchStyledHistory(paneID uint32, lines int) []proto.StyledLine {
	history := make([]proto.StyledLine, lines)
	for line := 0; line < lines; line++ {
		history[line] = proto.StyledLine{
			Text: fmt.Sprintf("pane-%d history line %03d", paneID, line),
		}
	}
	return history
}

func benchRendererWithScrollback(n int) (*Renderer, map[uint32]proto.PaneAgentStatus, map[uint32][]proto.StyledLine) {
	const (
		width           = 240
		layoutHeight    = 31
		scrollbackLines = 256
	)

	r := NewWithScrollback(width, layoutHeight+1, scrollbackLines)
	snap := benchLayoutSnapshot(n, width, layoutHeight)
	r.HandleLayout(snap)

	status := make(map[uint32]proto.PaneAgentStatus, n)
	baseHistory := make(map[uint32][]proto.StyledLine, n)
	for _, pane := range snap.Panes {
		r.HandlePaneOutput(pane.ID, benchScrollbackPayload(pane.ID, 128))
		status[pane.ID] = proto.PaneAgentStatus{
			Idle:           true,
			CurrentCommand: "bash",
		}
		baseHistory[pane.ID] = benchStyledHistory(pane.ID, 96)
	}

	return r, status, baseHistory
}

func BenchmarkRendererHandlePaneOutput(b *testing.B) {
	for _, size := range []int{256, 4096, 32768} {
		b.Run(fmt.Sprintf("bytes_%d", size), func(b *testing.B) {
			r, _ := benchRendererWithContent(1)
			defer r.Close()
			payload := benchTerminalPayload(size)

			b.SetBytes(int64(size))
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				r.HandlePaneOutput(1, payload)
			}
		})
	}
}

func benchMultiWindowLayoutSnapshot(visiblePanes, hiddenPanes, width, height int) *proto.LayoutSnapshot {
	windowRoot := func(panes int) proto.CellSnapshot {
		root := proto.CellSnapshot{X: 0, Y: 0, W: width, H: height}
		if panes == 1 {
			root.IsLeaf = true
			root.Dir = -1
		} else {
			root.Dir = int(mux.SplitVertical)
		}
		return root
	}

	window1Root := windowRoot(visiblePanes)
	window2Root := windowRoot(hiddenPanes)

	buildWindow := func(root *proto.CellSnapshot, startID, panes int) []proto.PaneSnapshot {
		snaps := make([]proto.PaneSnapshot, 0, panes)
		if panes == 0 {
			return snaps
		}
		if panes == 1 {
			id := uint32(startID)
			root.PaneID = id
			return append(snaps, proto.PaneSnapshot{
				ID:    id,
				Name:  fmt.Sprintf("pane-%d", id),
				Host:  "local",
				Color: config.AccentColor(0),
			})
		}
		x := 0
		cellW := (width - (panes - 1)) / panes
		for i := 0; i < panes; i++ {
			id := uint32(startID + i)
			w := cellW
			if i == panes-1 {
				w = width - x
			}
			root.Children = append(root.Children, proto.CellSnapshot{
				X: x, Y: 0, W: w, H: height,
				IsLeaf: true, Dir: -1, PaneID: id,
			})
			snaps = append(snaps, proto.PaneSnapshot{
				ID:    id,
				Name:  fmt.Sprintf("pane-%d", id),
				Host:  "local",
				Color: config.AccentColor(uint32(i)),
			})
			x += w + 1
		}
		return snaps
	}

	window1Panes := buildWindow(&window1Root, 1, visiblePanes)
	window2Panes := buildWindow(&window2Root, visiblePanes+1, hiddenPanes)

	return &proto.LayoutSnapshot{
		SessionName:  "bench",
		ActivePaneID: 1,
		Width:        width,
		Height:       height,
		Root:         window1Root,
		Windows: []proto.WindowSnapshot{
			{ID: 1, Name: "window-1", Index: 1, ActivePaneID: 1, Root: window1Root, Panes: window1Panes},
			{ID: 2, Name: "window-2", Index: 2, ActivePaneID: uint32(visiblePanes + 1), Root: window2Root, Panes: window2Panes},
		},
		ActiveWindowID: 1,
	}
}

func BenchmarkRendererHandlePaneOutputVisibility(b *testing.B) {
	const (
		width        = 200
		layoutHeight = 23
		payloadSize  = 4096
	)

	payload := benchTerminalPayload(payloadSize)
	layout := benchMultiWindowLayoutSnapshot(10, 10, width, layoutHeight)

	b.Run("visible", func(b *testing.B) {
		r := NewWithScrollback(width, layoutHeight+1, mux.DefaultScrollbackLines)
		defer r.Close()
		r.HandleLayout(layout)

		b.SetBytes(int64(payloadSize))
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; b.Loop(); i++ {
			paneID := uint32((i % 10) + 1)
			r.HandlePaneOutput(paneID, payload)
		}
	})

	b.Run("hidden", func(b *testing.B) {
		r := NewWithScrollback(width, layoutHeight+1, mux.DefaultScrollbackLines)
		defer r.Close()
		r.HandleLayout(layout)

		b.SetBytes(int64(payloadSize))
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; b.Loop(); i++ {
			paneID := uint32((i % 10) + 11)
			r.HandlePaneOutput(paneID, payload)
		}
	})
}

func BenchmarkCapturePaneRenderSnapshotStyledScrollback1KB(b *testing.B) {
	const (
		width           = 80
		height          = 24
		scrollbackLines = mux.DefaultScrollbackLines
		payloadSize     = 1024
	)

	emu := mux.NewVTEmulatorWithScrollback(width, height, scrollbackLines)
	defer emu.Close()
	if _, err := emu.Write(benchScrollbackPayload(1, scrollbackLines+height)); err != nil {
		b.Fatalf("preload scrollback: %v", err)
	}
	payload := benchTerminalPayload(payloadSize)

	b.SetBytes(payloadSize)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := emu.Write(payload); err != nil {
			b.Fatalf("write payload: %v", err)
		}
		_, _, _ = capturePaneRenderSnapshot(emu, paneRenderSnapshotState{})
	}
}

func BenchmarkCapturePaneRenderSnapshotIncrementalScrollback(b *testing.B) {
	const (
		width           = 80
		height          = 24
		scrollbackLines = 5000
	)

	emu := mux.NewVTEmulatorWithScrollback(width, height, scrollbackLines)
	defer emu.Close()
	if _, err := emu.Write(benchScrollbackPayload(1, scrollbackLines+height)); err != nil {
		b.Fatalf("preload scrollback: %v", err)
	}

	_, state, _ := capturePaneRenderSnapshot(emu, paneRenderSnapshotState{})
	payload := []byte("incremental scrollback append\r\n")

	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := emu.Write(payload); err != nil {
			b.Fatalf("write payload: %v", err)
		}
		_, state, _ = capturePaneRenderSnapshot(emu, state)
	}
}

func BenchmarkPublishPaneCaptureFullScrollback(b *testing.B) {
	const (
		width           = 200
		layoutHeight    = 25
		scrollbackLines = mux.DefaultScrollbackLines
		paneID          = 1
	)

	r := NewWithScrollback(width, layoutHeight+1, scrollbackLines)
	defer r.Close()
	r.HandleLayout(benchLayoutSnapshot(1, width, layoutHeight))

	paneContentHeight := mux.PaneContentHeight(layoutHeight)
	r.HandlePaneOutputInfo(paneID, benchWideScrollbackPayload(paneID, width, scrollbackLines+paneContentHeight), true)
	if got := len(r.loadSnapshot().paneCaptures[paneID].scrollback); got != scrollbackLines {
		b.Fatalf("preloaded scrollback lines = %d, want %d", got, scrollbackLines)
	}

	payload := []byte("renderer actor append\r\n")
	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		r.HandlePaneOutputInfo(paneID, payload, true)
	}
}

func BenchmarkPaneOutputCaptureRefreshBurst(b *testing.B) {
	const (
		width           = 160
		layoutHeight    = 25
		scrollbackLines = mux.DefaultScrollbackLines
		paneID          = 1
		burstMessages   = 32
	)

	newRenderer := func(b *testing.B) (*Renderer, [][]byte, int) {
		b.Helper()
		r := NewWithScrollback(width, layoutHeight+1, scrollbackLines)
		b.Cleanup(r.Close)
		r.HandleLayout(benchLayoutSnapshot(1, width, layoutHeight))
		contentHeight := mux.PaneContentHeight(layoutHeight)
		r.HandlePaneOutputInfo(paneID, benchRenderSnapshotScreen(width, contentHeight), true)
		payloads := benchRenderSnapshotScreenChanges(width, contentHeight, burstMessages)
		totalBytes := 0
		for _, payload := range payloads {
			totalBytes += len(payload)
		}
		return r, payloads, totalBytes
	}

	b.Run("per-message", func(b *testing.B) {
		r, payloads, totalBytes := newRenderer(b)
		b.SetBytes(int64(totalBytes))
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			for _, payload := range payloads {
				r.HandlePaneOutputInfo(paneID, payload, true)
			}
		}
	})

	b.Run("batched", func(b *testing.B) {
		r, payloads, totalBytes := newRenderer(b)
		items := make([]paneOutputBatchItem, len(payloads))
		for i, payload := range payloads {
			items[i] = paneOutputBatchItem{
				paneID:      paneID,
				data:        payload,
				trackCursor: true,
			}
		}
		b.SetBytes(int64(totalBytes))
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			r.HandlePaneOutputBatchInfo(items)
		}
	})
}

func BenchmarkRenderCoalescedForegroundWithNoisyBackground(b *testing.B) {
	const (
		width              = 160
		layoutHeight       = 31
		backgroundMessages = 64
		payloadVariants    = 256
	)

	backgroundPayloads := make([][]byte, payloadVariants)
	foregroundPayloads := make([][]byte, payloadVariants)
	for i := range payloadVariants {
		backgroundPayloads[i] = []byte(fmt.Sprintf("\x1b[2;1Hbackground noisy tick %03d", i))
		foregroundPayloads[i] = []byte(fmt.Sprintf("\x1b[1;1Htyped foreground %03d", i))
	}

	cr := NewClientRenderer(width, layoutHeight+1)
	defer cr.renderer.Close()
	cr.HandleLayout(benchLayoutSnapshot(2, width, layoutHeight))
	cr.RenderDiff()
	cr.renderFrameInterval = time.Hour
	cr.renderPriorityWindow = time.Hour

	msgCh := make(chan *RenderMsg, backgroundMessages+4)
	rendered := make(chan time.Duration, 4)
	done := make(chan struct{})
	var frameStart time.Time
	go func() {
		cr.RenderCoalesced(msgCh, func(string) {
			rendered <- time.Since(frameStart)
		})
		close(done)
	}()

	var foregroundLatency time.Duration
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cr.MarkLocalInput()
		frameStart = time.Now()
		for j := 0; j < backgroundMessages; j++ {
			msgCh <- &RenderMsg{
				Typ:    RenderMsgPaneOutput,
				PaneID: 2,
				Data:   backgroundPayloads[(i+j)%payloadVariants],
			}
		}
		msgCh <- &RenderMsg{
			Typ:    RenderMsgPaneOutput,
			PaneID: 1,
			Data:   foregroundPayloads[i%payloadVariants],
		}
		foregroundLatency += <-rendered

		callLocalRenderAction[struct{}](cr, msgCh, func(*ClientRenderer) localRenderResult {
			return renderNowResult()
		})
		for {
			select {
			case <-rendered:
			default:
				goto drained
			}
		}
	drained:
	}
	b.StopTimer()
	msgCh <- &RenderMsg{Typ: RenderMsgExit}
	close(msgCh)
	<-done

	if b.N > 0 {
		b.ReportMetric(float64((foregroundLatency / time.Duration(b.N)).Nanoseconds()), "fg-ns/op")
	}
}

func BenchmarkCapturePaneRenderSnapshotRender(b *testing.B) {
	const (
		width           = 80
		height          = 24
		scrollbackLines = mux.DefaultScrollbackLines
	)

	emu := mux.NewVTEmulatorWithScrollback(width, height, scrollbackLines)
	defer emu.Close()
	if _, err := emu.Write(benchScrollbackPayload(1, height)); err != nil {
		b.Fatalf("preload screen: %v", err)
	}

	_, state, _ := capturePaneRenderSnapshot(emu, paneRenderSnapshotState{})
	payload := []byte("\x1b[1;1H\x1b[1;2H")

	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := emu.Write(payload); err != nil {
			b.Fatalf("write payload: %v", err)
		}
		_, state, _ = capturePaneRenderSnapshot(emu, state)
	}
}

func BenchmarkCapturePaneRenderSnapshotRenderChangedScreen(b *testing.B) {
	const (
		width           = 160
		height          = 48
		scrollbackLines = mux.DefaultScrollbackLines
	)

	emu := mux.NewVTEmulatorWithScrollback(width, height, scrollbackLines)
	defer emu.Close()
	if _, err := emu.Write(benchRenderSnapshotScreen(width, height)); err != nil {
		b.Fatalf("preload screen: %v", err)
	}

	_, state, _ := capturePaneRenderSnapshot(emu, paneRenderSnapshotState{})
	payloads := benchRenderSnapshotScreenChanges(width, height, 256)

	b.SetBytes(int64(len(payloads[0])))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; b.Loop(); i++ {
		if _, err := emu.Write(payloads[i%len(payloads)]); err != nil {
			b.Fatalf("write payload: %v", err)
		}
		_, state, _ = capturePaneRenderSnapshot(emu, state)
	}
}

func BenchmarkCapturePaneRenderSnapshotScreenCells(b *testing.B) {
	const (
		width  = 160
		height = 48
	)

	b.Run("full", func(b *testing.B) {
		emu := benchScreenCaptureEmulator(width, height)
		changedRows := benchScreenRows(height)
		b.SetBytes(int64(width * height))
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			emu.changedRows = changedRows
			_, _, _ = capturePaneRenderSnapshot(emu, paneRenderSnapshotState{})
		}
	})

	b.Run("incremental", func(b *testing.B) {
		emu := benchScreenCaptureEmulator(width, height)
		emu.changedRows = benchScreenRows(height)
		_, state, _ := capturePaneRenderSnapshot(emu, paneRenderSnapshotState{})
		changedRow := []int{height / 2}

		b.SetBytes(int64(width * height))
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			emu.screen[height/2] = "updated row"
			emu.changedRows = changedRow
			_, state, _ = capturePaneRenderSnapshot(emu, state)
		}
	})
}

func benchScreenCaptureEmulator(width, height int) *captureSnapshotFakeEmulator {
	emu := newCaptureSnapshotFakeEmulator(nil, 0)
	emu.width = width
	emu.height = height
	emu.screen = make([]string, height)
	for row := range emu.screen {
		emu.screen[row] = fmt.Sprintf("screen row %03d", row)
	}
	return emu
}

func benchScreenRows(height int) []int {
	rows := make([]int, height)
	for row := range rows {
		rows[row] = row
	}
	return rows
}

func BenchmarkCaptureJSON(b *testing.B) {
	for _, panes := range []int{2, 4, 8, 16} {
		b.Run(fmt.Sprintf("panes_%d", panes), func(b *testing.B) {
			r, status, baseHistory := benchRendererWithScrollback(panes)
			defer r.Close()

			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				if _, ok := r.captureJSONValueWithHistory(status, baseHistory, true); !ok {
					b.Fatal("captureJSONValueWithHistory returned no layout")
				}
			}
		})
	}
}

func BenchmarkRendererCaptureJSON(b *testing.B) {
	for _, panes := range []int{1, 20} {
		b.Run(fmt.Sprintf("panes_%d/build", panes), func(b *testing.B) {
			r, status := benchRendererWithContent(panes)
			defer r.Close()

			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				if _, ok := r.captureJSONValue(status); !ok {
					b.Fatal("captureJSONValue returned no layout")
				}
			}
		})

		b.Run(fmt.Sprintf("panes_%d/marshal", panes), func(b *testing.B) {
			r, status := benchRendererWithContent(panes)
			defer r.Close()
			capture, ok := r.captureJSONValue(status)
			if !ok {
				b.Fatal("captureJSONValue returned no layout")
			}

			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				marshalIndented(capture)
			}
		})
	}
}

func BenchmarkRendererHandleLayout(b *testing.B) {
	const width = 200
	const layoutHeight = 23

	base := benchLayoutSnapshot(1, width, layoutHeight)
	for _, panes := range []int{4, 10, 20} {
		target := benchLayoutSnapshot(panes, width, layoutHeight)
		b.Run(fmt.Sprintf("panes_%d", panes), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				b.StopTimer()
				r := NewWithScrollback(width, layoutHeight+1, mux.DefaultScrollbackLines)
				r.HandleLayout(base)
				b.StartTimer()
				r.HandleLayout(target)
				b.StopTimer()
				r.Close()
			}
		})
	}
}
