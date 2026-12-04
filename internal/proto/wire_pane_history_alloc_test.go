package proto

import (
	"bytes"
	"encoding/binary"
	"runtime"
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
