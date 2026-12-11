package client

import (
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/weill-labs/amux/internal/testutil"
)

func TestPaneBufferSnapshotCellAccess(t *testing.T) {
	t.Parallel()

	emu := newTestVTEmulator(20, 1)
	if _, err := emu.Write([]byte("\033[31mred\033[0m\r\n\033[32mnext\033[0m")); err != nil {
		t.Fatalf("Write: %v", err)
	}

	if err := emu.SeedScrollback(nil, []string{"base"}); err != nil {
		t.Fatalf("SeedScrollback: %v", err)
	}

	snap := capturePaneBufferSnapshotStyled(emu)

	screen := snap.ScreenCellAt(0, 0)
	if screen.Char != "n" {
		t.Fatalf("ScreenCellAt(0, 0).Char = %q, want %q", screen.Char, "n")
	}
	if screen.Style.Fg == nil {
		t.Fatal("ScreenCellAt(0, 0).Style.Fg = nil, want green")
	}
	testutil.AssertSameColor(t, screen.Style.Fg, ansi.BasicColor(2))

	base := snap.ScrollbackCellAt(0, 0)
	if base.Char != "b" {
		t.Fatalf("ScrollbackCellAt(0, 0).Char = %q, want %q", base.Char, "b")
	}
	if base.Style.Fg != nil {
		t.Fatalf("ScrollbackCellAt(0, 0).Style.Fg = %v, want nil", base.Style.Fg)
	}

	live := snap.ScrollbackCellAt(0, 1)
	if live.Char != "r" {
		t.Fatalf("ScrollbackCellAt(0, 1).Char = %q, want %q", live.Char, "r")
	}
	if live.Style.Fg == nil {
		t.Fatal("ScrollbackCellAt(0, 1).Style.Fg = nil, want red")
	}
	testutil.AssertSameColor(t, live.Style.Fg, ansi.BasicColor(1))
}

func TestPaneBufferSnapshotScrollbackCellAtOutOfRange(t *testing.T) {
	t.Parallel()

	emu := newTestVTEmulator(20, 1)
	if err := emu.SeedScrollback(nil, []string{"base"}); err != nil {
		t.Fatalf("SeedScrollback: %v", err)
	}

	snap := capturePaneBufferSnapshotStyled(emu)

	if got := snap.ScrollbackCellAt(0, -1); got.Char != " " || got.Width != 1 {
		t.Fatalf("ScrollbackCellAt(0, -1) = %+v, want space width 1", got)
	}
	if got := snap.ScrollbackCellAt(99, 0); got.Char != " " || got.Width != 1 {
		t.Fatalf("ScrollbackCellAt(99, 0) = %+v, want space width 1", got)
	}
}
