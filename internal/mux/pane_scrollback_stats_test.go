package mux

import (
	"fmt"
	"testing"

	"github.com/weill-labs/amux/internal/proto"
)

func TestPaneScrollbackStatsCountsHistoryAndScreens(t *testing.T) {
	t.Parallel()

	emu := NewVTEmulatorWithDrainAndScrollback(20, 2, 6)
	pane := &Pane{
		ID:         1,
		Meta:       PaneMeta{Name: "pane-1", Host: DefaultHost},
		emulator:   emu,
		scrollback: proto.ScrollbackLimit{Lines: 6},
	}
	// Restored history counts like any other: it is in the emulator.
	if err := pane.SeedHistory(nil, []string{"restored-1", "restored-2", "restored-3", "restored-4"}); err != nil {
		t.Fatalf("SeedHistory: %v", err)
	}
	for line := 1; line <= 4; line++ {
		if _, err := emu.Write([]byte(fmt.Sprintf("live-%d\r\n", line))); err != nil {
			t.Fatalf("Write live line %d: %v", line, err)
		}
	}

	stats := pane.ScrollbackStats()

	if stats.PaneID != 1 || stats.PaneName != "pane-1" || stats.Host != DefaultHost {
		t.Fatalf("pane identity = id %d name %q host %q, want pane-1 on local", stats.PaneID, stats.PaneName, stats.Host)
	}
	if stats.Width != 20 || stats.Height != 2 || stats.LimitLines != 6 {
		t.Fatalf("terminal bounds/limit = %dx%d limit %d, want 20x2 limit 6", stats.Width, stats.Height, stats.LimitLines)
	}
	if stats.LiveLines != 6 {
		t.Fatalf("lines = %d, want the limit, 6", stats.LiveLines)
	}
	if stats.LiveBytes == 0 || stats.ScreenBytes == 0 {
		t.Fatalf("expected non-zero byte estimates, got history=%d screen=%d", stats.LiveBytes, stats.ScreenBytes)
	}
	if stats.EstimatedBytes != stats.LiveBytes+stats.ScreenBytes {
		t.Fatalf("estimated bytes = %d, want history+screen = %d", stats.EstimatedBytes, stats.LiveBytes+stats.ScreenBytes)
	}
}
