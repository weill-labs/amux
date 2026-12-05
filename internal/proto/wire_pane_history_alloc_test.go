package proto

import (
	"bytes"
	"encoding/binary"
	"runtime"
	"strings"
	"testing"
)

// truncatedPaneHistoryFrame builds a binary pane-history frame that declares a
// maxMessageSize payload but carries only the given payload prefix.
func truncatedPaneHistoryFrame(payloadPrefix ...[]byte) []byte {
	frame := []byte{wireFormatPaneHistory}
	frame = binary.BigEndian.AppendUint32(frame, 1)
	frame = binary.BigEndian.AppendUint32(frame, maxMessageSize)
	for _, part := range payloadPrefix {
		frame = append(frame, part...)
	}
	return frame
}

func TestReadMsgPaneHistoryTruncatedFrameDoesNotAllocateDeclaredCounts(t *testing.T) {
	// Not parallel: the assertion reads process-wide runtime.MemStats, so it
	// must run in the serial phase before parallel tests start allocating.
	huge := binary.AppendUvarint(nil, maxMessageSize)
	zero := []byte{0}
	one := []byte{1}

	tests := []struct {
		name  string
		frame []byte
	}{
		{
			name:  "history count",
			frame: truncatedPaneHistoryFrame(zero, huge),
		},
		{
			name:  "history count derived from styled text",
			frame: truncatedPaneHistoryFrame([]byte{paneHistoryFlagHistoryFromStyledText}, huge, huge, zero),
		},
		{
			name:  "style count",
			frame: truncatedPaneHistoryFrame(zero, zero, huge, huge),
		},
		{
			name:  "styled line count",
			frame: truncatedPaneHistoryFrame(zero, zero, huge, zero),
		},
		{
			name:  "cell run count",
			frame: truncatedPaneHistoryFrame(zero, zero, one, zero, []byte{paneHistoryLineFlagHasCells}, zero, huge),
		},
	}

	const maxAllocBytes = 8 << 20
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Not parallel: see the note at the top of this test.
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			_, err := ReadMsg(bytes.NewReader(tt.frame))
			runtime.ReadMemStats(&after)

			if err == nil {
				t.Fatal("ReadMsg(truncated frame) error = nil, want decode error")
			}
			if got := after.TotalAlloc - before.TotalAlloc; got > maxAllocBytes {
				t.Fatalf("decoding a %d-byte frame allocated %d bytes, want <= %d", len(tt.frame), got, maxAllocBytes)
			}
		})
	}
}

// wideRunPaneHistoryFrame builds a valid binary pane-history frame of lines
// styled lines, each a single maxPaneHistoryLineCells-wide run of "x". Every
// line costs nine payload bytes but decodes to 65,536 cells.
func wideRunPaneHistoryFrame(lines int) []byte {
	payload := []byte{0}                                   // flags
	payload = binary.AppendUvarint(payload, 0)             // history count
	payload = binary.AppendUvarint(payload, uint64(lines)) // styled count
	payload = binary.AppendUvarint(payload, 1)             // style count
	payload = append(payload, paneHistoryColorNil, paneHistoryColorNil, paneHistoryColorNil, 0, 0)
	for range lines {
		payload = append(payload, paneHistoryLineFlagHasCells|paneHistoryLineFlagTextFromCells)
		payload = binary.AppendUvarint(payload, 1) // run count
		payload = binary.AppendUvarint(payload, maxPaneHistoryLineCells)
		payload = binary.AppendUvarint(payload, 1) // char length
		payload = append(payload, 'x')
		payload = binary.AppendUvarint(payload, 1) // width
		payload = binary.AppendUvarint(payload, 0) // style index
	}

	frame := []byte{wireFormatPaneHistory}
	frame = binary.BigEndian.AppendUint32(frame, 1)
	frame = binary.BigEndian.AppendUint32(frame, uint32(len(payload)))
	return append(frame, payload...)
}

func TestReadMsgPaneHistoryRejectsTotalCellAmplification(t *testing.T) {
	// Not parallel (no t.Parallel()): the assertion reads process-wide
	// runtime.MemStats, so it must run in the serial phase before parallel
	// tests start allocating.
	// ~9 KB of payload that would decode to 8x the cap (~5 GiB of Cells).
	lines := 8 * MaxPaneHistoryCells / maxPaneHistoryLineCells
	frame := wideRunPaneHistoryFrame(lines)

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := ReadMsg(bytes.NewReader(frame))
	runtime.ReadMemStats(&after)

	if err == nil || !strings.Contains(err.Error(), "pane history exceeds") {
		t.Fatalf("ReadMsg(%d-byte frame of %d wide lines) error = %v, want total cell cap error", len(frame), lines, err)
	}
	// The decoder may materialize cells up to the cap (80 bytes per Cell)
	// before rejecting the frame, but it must not expand past it. The 3x
	// headroom covers -race builds, which roughly double slice-growth
	// allocations.
	const maxAllocBytes = 3 * MaxPaneHistoryCells * 80
	if got := after.TotalAlloc - before.TotalAlloc; got > maxAllocBytes {
		t.Fatalf("decoding a %d-byte frame allocated %d bytes, want <= %d", len(frame), got, maxAllocBytes)
	}
}
