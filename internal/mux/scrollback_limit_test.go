package mux

import (
	"fmt"
	"strings"
	"testing"

	"github.com/weill-labs/amux/internal/proto"
)

// writeNumberedRows writes n full-width rows numbered from 0.
func writeNumberedRows(t *testing.T, emu TerminalEmulator, n, width int) {
	t.Helper()
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "%06d%s\r\n", i, strings.Repeat("x", width-6))
	}
	mustWrite(t, emu, []byte(b.String()))
}

func TestVTEmulatorKeepsTheHistoryItsLimitAllows(t *testing.T) {
	t.Parallel()

	const rows, width = 20000, 80
	tests := []struct {
		name    string
		limit   proto.ScrollbackLimit
		wantMin int
		wantMax int
	}{
		{name: "default keeps all of a small history", limit: proto.ScrollbackLimit{}, wantMin: rows - 1, wantMax: rows - 1},
		{name: "a line limit", limit: proto.ScrollbackLimit{Lines: 100}, wantMin: 100, wantMax: 100},
		// 1 MB of 8-byte cells is at most about 1560 rows of 80 columns;
		// whole 64 KiB pages (about 100 rows each) go at a time.
		{name: "a byte limit", limit: proto.ScrollbackLimit{Bytes: 1_000_000}, wantMin: 1300, wantMax: 1560},
		{name: "unlimited", limit: proto.ScrollbackLimit{Bytes: proto.NoScrollbackByteLimit}, wantMin: rows - 1, wantMax: rows - 1},
		{name: "off", limit: proto.ScrollbackLimit{Off: true}, wantMin: 0, wantMax: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			emu := NewVTEmulatorWithDrainAndScrollbackLimit(width, 2, tt.limit)
			t.Cleanup(func() { _ = emu.Close() })
			writeNumberedRows(t, emu, rows, width)

			got := emu.ScrollbackLen()
			if got < tt.wantMin || got > tt.wantMax {
				t.Fatalf("ScrollbackLen() = %d, want %d..%d", got, tt.wantMin, tt.wantMax)
			}
			if got > 0 {
				if newest := emu.ScrollbackLineText(got - 1); !strings.HasPrefix(newest, fmt.Sprintf("%06d", rows-2)) {
					t.Fatalf("newest scrollback row = %q, want row %d", newest, rows-2)
				}
			}
		})
	}
}

func TestPaneScrollbackWidthsFollowByteEviction(t *testing.T) {
	t.Parallel()

	limit := proto.ScrollbackLimit{Bytes: 200_000}
	emu := NewVTEmulatorWithDrainAndScrollbackLimit(80, 2, limit)
	t.Cleanup(func() { _ = emu.Close() })
	p := &Pane{ID: 1, emulator: emu, scrollback: limit}
	wireScrollbackCallbacks(p)

	writeNumberedRows(t, emu, 5000, 80)

	if got, want := len(p.loadScrollbackWidths()), emu.ScrollbackLen(); got != want || want >= 5000 {
		t.Fatalf("scrollback widths = %d entries for %d rows, want one per row after eviction", got, want)
	}
	if got := p.ScrollbackStats().LimitBytes; got != 200_000 {
		t.Fatalf("ScrollbackStats().LimitBytes = %d, want 200000", got)
	}
}

func TestPaneAttachHistoryIsTheNewestRowsUpToTheCap(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		restored int
		live     int
		limit    proto.ScrollbackLimit
		want     int
		wantLast string
	}{
		{name: "small history is sent whole", restored: 2, live: 10, limit: proto.ScrollbackLimit{}, want: 12, wantLast: "000009"},
		{name: "long history is capped", restored: 0, live: attachHistoryLines + 500, limit: proto.ScrollbackLimit{}, want: attachHistoryLines, wantLast: fmt.Sprintf("%06d", attachHistoryLines+499)},
		{name: "restored rows go first", restored: 100, live: attachHistoryLines, limit: proto.ScrollbackLimit{}, want: attachHistoryLines, wantLast: fmt.Sprintf("%06d", attachHistoryLines-1)},
		{name: "a smaller line limit wins", restored: 5, live: 20, limit: proto.ScrollbackLimit{Lines: 8}, want: 8, wantLast: "000019"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			emu := NewVTEmulatorWithDrainAndScrollbackLimit(40, 1, tt.limit)
			t.Cleanup(func() { _ = emu.Close() })
			p := &Pane{ID: 1, emulator: emu, scrollback: tt.limit}
			p.baseHistory.Store(&paneBaseHistory{})
			wireScrollbackCallbacks(p)
			restored := make([]string, tt.restored)
			for i := range restored {
				restored[i] = fmt.Sprintf("restored-%d", i)
			}
			p.SetRetainedHistory(restored)
			writeNumberedRows(t, emu, tt.live, 40)

			got := p.StyledHistorySnapshot()

			if len(got) != tt.want {
				t.Fatalf("attach history = %d rows, want %d", len(got), tt.want)
			}
			if last := got[len(got)-1].Text; !strings.HasPrefix(last, tt.wantLast) {
				t.Fatalf("newest attach row = %q, want it to start %q", last, tt.wantLast)
			}
		})
	}
}
