package mux

import (
	"fmt"
	"slices"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/weill-labs/amux/internal/proto"
)

func newSeedTestPane(t *testing.T, width, height int, limit proto.ScrollbackLimit) (*Pane, TerminalEmulator) {
	t.Helper()
	emu := NewVTEmulatorWithDrainAndScrollbackLimit(width, height, limit)
	t.Cleanup(func() { _ = emu.Close() })
	p := &Pane{ID: 1, emulator: emu, scrollback: limit}
	wireScrollbackCallbacks(p)
	return p, emu
}

func TestPaneCheckpointHistoryRestoresStylesAndSoftWraps(t *testing.T) {
	t.Parallel()

	saved, savedEmu := newSeedTestPane(t, 10, 1, proto.ScrollbackLimit{})
	mustWrite(t, savedEmu, []byte("\x1b[32mgreen\x1b[m and a long line\r\nshort\r\nscreen"))
	cp := saved.CheckpointSnapshot(true)

	p, emu := newSeedTestPane(t, 10, 1, proto.ScrollbackLimit{})
	seqBefore := p.paneHistorySeq.Load()
	epochBefore := emu.ScrollbackEpoch()
	if err := p.SeedHistory(cp.Packed, nil); err != nil {
		t.Fatalf("SeedHistory: %v", err)
	}

	if got, want := EmulatorScrollbackLines(emu), []string{"green and ", "a long lin", "e", "short"}; !slices.Equal(got, want) {
		t.Fatalf("restored history = %q, want %q", got, want)
	}
	if cell, _ := emu.ScrollbackCellAt(0, 0); cell.Style.Fg != ansi.BasicColor(2) {
		t.Fatalf("restored cell Fg = %v, want green", cell.Style.Fg)
	}
	if p.paneHistorySeq.Load() == seqBefore || emu.ScrollbackEpoch() == epochBefore {
		t.Fatal("seeding history left the history versions unchanged")
	}

	// The restored line still soft-wraps, so it rewraps with the pane.
	emu.Resize(20, 1)
	if got, want := EmulatorScrollbackLines(emu), []string{"green and a long lin", "e", "short"}; !slices.Equal(got, want) {
		t.Fatalf("restored history at 20 columns = %q, want %q", got, want)
	}

	// ED 3 erases restored history like any other.
	mustWrite(t, emu, []byte("\x1b[3J"))
	if got := EmulatorScrollbackLines(emu); len(got) != 0 {
		t.Fatalf("history after ED 3 = %q, want none", got)
	}
}

func TestPaneCheckpointSnapshotCapsTheTextHistory(t *testing.T) {
	t.Parallel()

	p, emu := newSeedTestPane(t, 40, 1, proto.ScrollbackLimit{})
	writeNumberedRows(t, emu, CheckpointHistoryLines+10, 40)

	cp := p.CheckpointSnapshot(true)

	if len(cp.History) != CheckpointHistoryLines {
		t.Fatalf("text history = %d rows, want %d", len(cp.History), CheckpointHistoryLines)
	}
	if first := cp.History[0]; first[:6] != "000010" {
		t.Fatalf("oldest text row = %q, want the newest %d rows", first, CheckpointHistoryLines)
	}

	restored, restoredEmu := newSeedTestPane(t, 40, 1, proto.ScrollbackLimit{})
	if err := restored.SeedHistory(cp.Packed, nil); err != nil {
		t.Fatalf("SeedHistory: %v", err)
	}
	if got, want := restoredEmu.ScrollbackLen(), emu.ScrollbackLen(); got != want {
		t.Fatalf("restored packed history = %d rows, want all %d", got, want)
	}
}

func TestPaneSeedHistoryReportsUnreadablePages(t *testing.T) {
	t.Parallel()

	p, emu := newSeedTestPane(t, 20, 1, proto.ScrollbackLimit{})

	if err := p.SeedHistory([]byte("not pages"), []string{"text"}); err == nil {
		t.Fatal("SeedHistory(bad pages) = nil, want an error")
	}
	if got := EmulatorScrollbackLines(emu); !slices.Equal(got, []string{"text"}) {
		t.Fatalf("history = %q, want the text rows still seeded", got)
	}
}

func TestPaneSeedHistoryKeepsTheLimits(t *testing.T) {
	t.Parallel()

	p, emu := newSeedTestPane(t, 20, 1, proto.ScrollbackLimit{Lines: 3})
	lines := make([]string, 10)
	for i := range lines {
		lines[i] = fmt.Sprintf("saved-%d", i)
	}

	if err := p.SeedHistory(nil, lines); err != nil {
		t.Fatalf("SeedHistory: %v", err)
	}

	if got, want := EmulatorScrollbackLines(emu), []string{"saved-7", "saved-8", "saved-9"}; !slices.Equal(got, want) {
		t.Fatalf("history = %q, want %q", got, want)
	}
}
