package client

import (
	"reflect"
	"strings"
	"testing"

	"github.com/weill-labs/amux/internal/proto"
)

func TestPtyPaneSizes(t *testing.T) {
	t.Parallel()

	hidden := proto.WindowSnapshot{
		ID: 2,
		Root: proto.CellSnapshot{X: 0, Y: 0, W: 80, H: 23, Dir: 0, Children: []proto.CellSnapshot{
			{X: 0, Y: 0, W: 80, H: 11, IsLeaf: true, Dir: -1, PaneID: 3},
			{X: 0, Y: 12, W: 80, H: 11, IsLeaf: true, Dir: -1, PaneID: 4},
		}},
	}
	zoomedHidden := hidden
	zoomedHidden.ZoomedPaneID = 4

	tests := []struct {
		name string
		snap func() *proto.LayoutSnapshot
		want map[uint32]paneSize
	}{
		{
			name: "single root, no windows",
			snap: func() *proto.LayoutSnapshot {
				snap := twoPane80x23()
				snap.Windows = nil
				return snap
			},
			want: map[uint32]paneSize{1: {39, 22}, 2: {39, 22}},
		},
		{
			name: "single root with a zoomed pane",
			snap: func() *proto.LayoutSnapshot {
				snap := twoPane80x23Zoomed(2)
				snap.Windows = nil
				return snap
			},
			want: map[uint32]paneSize{1: {39, 22}, 2: {80, 22}},
		},
		{
			name: "every window's panes",
			snap: func() *proto.LayoutSnapshot {
				snap := twoPane80x23()
				snap.Windows = append(snap.Windows, hidden)
				return snap
			},
			want: map[uint32]paneSize{1: {39, 22}, 2: {39, 22}, 3: {80, 10}, 4: {80, 10}},
		},
		{
			name: "a zoomed pane in a hidden window fills it",
			snap: func() *proto.LayoutSnapshot {
				snap := twoPane80x23()
				snap.Windows = append(snap.Windows, zoomedHidden)
				return snap
			},
			want: map[uint32]paneSize{1: {39, 22}, 2: {39, 22}, 3: {80, 10}, 4: {80, 22}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := ptyPaneSizes(tt.snap()); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("ptyPaneSizes() = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestPaneDimensionsPrefersServerSize: a new emulator takes the pane's size
// on the server, not its cell in this client's rescaled layout.
func TestPaneDimensionsPrefersServerSize(t *testing.T) {
	t.Parallel()

	cr := NewClientRenderer(40, 12)
	cr.HandleLayout(twoPane80x23())
	w, h, ok := cr.renderer.loadSnapshot().paneDimensions(2)
	if !ok || w != 39 || h != 22 {
		t.Fatalf("paneDimensions(2) = %dx%d (ok=%v), want the server's 39x22", w, h, ok)
	}
}

func TestPaneRowOffset(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                   string
		emuH, cursorRow, cellH int
		want                   int
	}{
		{name: "no cell", emuH: 10, cursorRow: 9, cellH: 0, want: 0},
		{name: "pane fits the cell", emuH: 10, cursorRow: 9, cellH: 10, want: 0},
		{name: "cursor on the last row shows the bottom rows", emuH: 10, cursorRow: 9, cellH: 6, want: 4},
		{name: "cursor in the top rows shows the top", emuH: 10, cursorRow: 1, cellH: 6, want: 0},
		{name: "scrolls just far enough to show the cursor", emuH: 10, cursorRow: 7, cellH: 6, want: 2},
		{name: "cursor below the screen clamps to the bottom", emuH: 10, cursorRow: 12, cellH: 6, want: 4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := paneRowOffset(tt.emuH, tt.cursorRow, tt.cellH); got != tt.want {
				t.Fatalf("paneRowOffset(%d, %d, %d) = %d, want %d", tt.emuH, tt.cursorRow, tt.cellH, got, tt.want)
			}
		})
	}
}

func TestDropLeadingLines(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in   string
		n    int
		want string
	}{
		{"a\nb\nc", 0, "a\nb\nc"},
		{"a\nb\nc", 2, "c"},
		{"a\nb\nc", 5, ""},
	}
	for _, tt := range tests {
		if got := dropLeadingLines(tt.in, tt.n); got != tt.want {
			t.Errorf("dropLeadingLines(%q, %d) = %q, want %q", tt.in, tt.n, got, tt.want)
		}
	}
}

func TestPaneCellContentHeight(t *testing.T) {
	t.Parallel()

	cr := NewClientRenderer(40, 12)
	if _, ok := cr.renderer.loadSnapshot().paneCellContentHeight(1); ok {
		t.Fatal("paneCellContentHeight before any layout: ok, want no cell")
	}
	cr.HandleLayout(twoPane80x23())
	snap := cr.renderer.loadSnapshot()
	if h, ok := snap.paneCellContentHeight(1); !ok || h != 10 {
		t.Fatalf("pane-1 cell content height = %d (ok=%v), want 10 in the 40x12 client", h, ok)
	}
	if _, ok := snap.paneCellContentHeight(9); ok {
		t.Fatal("paneCellContentHeight for a missing pane: ok, want no cell")
	}
	cr.HandleLayout(twoPane80x23Zoomed(2))
	if h, ok := cr.renderer.loadSnapshot().paneCellContentHeight(2); !ok || h != 10 {
		t.Fatalf("zoomed pane-2 cell content height = %d (ok=%v), want 10", h, ok)
	}
}

// TestSmallerClientShowsBottomOfTallerPane: a client shorter than the
// session draws a pane whose emulator (the server's size) is taller than its
// cell. With the cursor on the prompt in the last row, the cell shows the
// emulator's bottom rows.
func TestSmallerClientShowsBottomOfTallerPane(t *testing.T) {
	t.Parallel()

	cr := NewClientRenderer(20, 6) // a 20x5 layout: 4 content rows
	cr.HandleLayout(singlePane20xN(8))
	if w, h, ok := cr.renderer.PaneSize(1); !ok || w != 20 || h != 7 {
		t.Fatalf("pane-1 emulator = %dx%d (ok=%v), want the server's 20x7", w, h, ok)
	}
	cr.HandlePaneOutput(1, []byte("row1\r\nrow2\r\nrow3\r\nrow4\r\nrow5\r\nrow6\r\nPROMPT$ "))

	screen := strings.Split(cr.Capture(true), "\n")
	got := []string{strings.TrimSpace(screen[1]), strings.TrimSpace(screen[4])}
	want := []string{"row4", "PROMPT$"}
	if got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("first and last content rows = %q, want %q\nscreen:\n%s", got, want, strings.Join(screen, "\n"))
	}
	full := cr.Render(true)
	if !strings.Contains(full, "PROMPT$") || strings.Contains(full, "row3") {
		t.Fatalf("full render should show rows 4 to 7 only:\n%q", full)
	}
	frame := cr.RenderDiff()
	if want := "\x1b[5;9H"; !strings.Contains(full+frame, want) {
		t.Fatalf("cursor should be after the prompt on the last content row (%q)", want)
	}
}
