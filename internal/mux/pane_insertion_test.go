package mux

import (
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"
)

// layoutPicture lists each pane's cell as "pane@x,y WxH" in layout order.
func layoutPicture(w *Window) string {
	var cells []string
	w.Root.Walk(func(c *LayoutCell) {
		cells = append(cells, fmt.Sprintf("%d@%d,%d %dx%d", c.Pane.ID, c.X, c.Y, c.W, c.H))
	})
	return strings.Join(cells, " | ")
}

func insertInNewColumn(pane *Pane) func(*Window) error {
	return func(w *Window) error {
		_, err := w.SplitRootWithOptions(SplitVertical, pane, SplitOptions{KeepFocus: true})
		return err
	}
}

func insertBeside(pane *Pane, target uint32, dir SplitDir, first bool) func(*Window) error {
	return func(w *Window) error { return w.InsertPaneBeside(pane, target, dir, first) }
}

func insertAtEdge(pane *Pane, dir SplitDir, first bool) func(*Window) error {
	return func(w *Window) error { return w.InsertPaneAtRootEdge(pane, dir, first) }
}

func TestPaneInsertionLayouts(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		lead          uint32
		zoom          uint32
		place         func(moved *Pane) func(*Window) error
		width, height int
		want          string
		wantZoom      uint32
	}{
		{
			name:  "new column",
			place: insertInNewColumn,
			width: 81, height: 24,
			want: "1@0,0 40x12 | 2@0,13 40x11 | 9@41,0 40x24",
		},
		{
			name:  "new column in a window that is also being resized",
			place: insertInNewColumn,
			width: 121, height: 30,
			want: "1@0,0 60x15 | 2@0,16 60x14 | 9@61,0 60x30",
		},
		{
			name:  "new column keeps the target zoomed",
			zoom:  1,
			place: insertInNewColumn,
			width: 81, height: 24,
			want:     "1@0,0 40x12 | 2@0,13 40x11 | 9@41,0 40x24",
			wantZoom: 1,
		},
		{
			name:  "new column goes right of an anchored lead",
			lead:  1,
			place: insertInNewColumn,
			width: 81, height: 24,
			want: "1@0,0 26x24 | 2@27,0 26x24 | 9@54,0 27x24",
		},
		{
			name:  "drop left of a pane",
			place: func(p *Pane) func(*Window) error { return insertBeside(p, 1, SplitVertical, true) },
			width: 81, height: 24,
			want: "9@0,0 40x12 | 1@41,0 40x12 | 2@0,13 81x11",
		},
		{
			name:  "drop unzooms the target",
			zoom:  2,
			place: func(p *Pane) func(*Window) error { return insertBeside(p, 2, SplitHorizontal, false) },
			width: 81, height: 24,
			want: "1@0,0 81x7 | 2@0,8 81x7 | 9@0,16 81x8",
		},
		{
			name:  "drop on the left root edge",
			zoom:  2,
			place: func(p *Pane) func(*Window) error { return insertAtEdge(p, SplitVertical, true) },
			width: 81, height: 24,
			want: "9@0,0 40x24 | 1@41,0 40x12 | 2@41,13 40x11",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			p1, r1 := newResizeRecordingPane(1, 81, 23)
			p2, r2 := newResizeRecordingPane(2, 81, 23)
			moved, movedResizes := newResizeRecordingPane(9, 33, 7)
			w := NewWindow(p1, 81, 24)
			if _, err := w.Split(SplitHorizontal, p2); err != nil {
				t.Fatalf("Split: %v", err)
			}
			if tt.lead != 0 {
				if err := w.SetLead(tt.lead); err != nil {
					t.Fatalf("SetLead: %v", err)
				}
			}
			if tt.zoom != 0 {
				if err := w.Zoom(tt.zoom); err != nil {
					t.Fatalf("Zoom: %v", err)
				}
			}
			active := w.ActivePane
			before := layoutPicture(w)
			r1.reset()
			r2.reset()

			insertion, err := w.PlanPaneInsertion(moved, tt.width, tt.height, tt.place(moved))
			if err != nil {
				t.Fatalf("PlanPaneInsertion: %v", err)
			}
			if got := layoutPicture(w); got != before || w.ZoomedPaneID != tt.zoom {
				t.Fatalf("planning changed the window to %s (zoom %d)", got, w.ZoomedPaneID)
			}
			if n := len(r1.calls) + len(r2.calls) + len(movedResizes.calls); n != 0 {
				t.Fatalf("planning resized panes %d times", n)
			}

			insertion.Apply()
			if got := layoutPicture(w); got != tt.want {
				t.Fatalf("layout = %s\nwant     %s", got, tt.want)
			}
			if w.ZoomedPaneID != tt.wantZoom || w.LeadPaneID != tt.lead || w.ActivePane != active {
				t.Fatalf("zoom, lead, active = %d, %d, %d; want %d, %d, %d",
					w.ZoomedPaneID, w.LeadPaneID, w.ActivePane.ID, tt.wantZoom, tt.lead, active.ID)
			}
			cell := w.Root.FindPane(moved.ID)
			want := []recordedResize{{cols: cell.W, rows: PaneContentHeight(cell.H)}}
			if !reflect.DeepEqual(movedResizes.changes, want) {
				t.Fatalf("moved pane was resized %v, want exactly %v", movedResizes.changes, want)
			}
			if len(r1.changes) > 1 || len(r2.changes) > 1 {
				t.Fatalf("other panes were resized %v and %v, want at most once each", r1.changes, r2.changes)
			}
		})
	}
}

func TestPaneInsertionIntoPendingLeadWindowKeepsLeadOnTheLeft(t *testing.T) {
	t.Parallel()

	lead, moved := fakePaneID(1), fakePaneID(9)
	w := NewWindow(lead, 81, 24)
	if err := w.SetLead(lead.ID); err != nil {
		t.Fatalf("SetLead: %v", err)
	}
	insertion, err := w.PlanPaneInsertion(moved, 81, 24, insertAtEdge(moved, SplitVertical, true))
	if err != nil {
		t.Fatalf("PlanPaneInsertion: %v", err)
	}
	insertion.Apply()
	if got, want := layoutPicture(w), "1@0,0 40x24 | 9@41,0 40x24"; got != want {
		t.Fatalf("layout = %s, want %s", got, want)
	}
}

func TestPaneInsertionErrorsLeaveWindowAlone(t *testing.T) {
	t.Parallel()

	moved := fakePaneID(9)
	tests := []struct {
		name          string
		width, height int
		lead          bool
		pane          *Pane
		place         func(*Window) error
		wantErr       string
	}{
		{name: "no room for a column", width: 4, height: 24, pane: moved, place: insertInNewColumn(moved), wantErr: "not enough space to split (4 < 5)"},
		{name: "no room beside the pane", width: 4, height: 24, pane: moved, place: insertBeside(moved, 1, SplitVertical, true), wantErr: "not enough space to split (4 < 5)"},
		{name: "no room at the edge", width: 4, height: 24, pane: moved, place: insertAtEdge(moved, SplitVertical, true), wantErr: "not enough space to split (4 < 5)"},
		{name: "siblings cannot shrink enough", width: 40, height: 7, pane: moved, place: insertBeside(moved, 2, SplitHorizontal, false), wantErr: "not enough space"},
		{name: "beside a lead pane", width: 40, height: 24, lead: true, pane: moved, place: insertBeside(moved, 1, SplitVertical, true), wantErr: "cannot operate on lead pane"},
		{name: "beside a missing pane", width: 40, height: 24, pane: moved, place: insertBeside(moved, 7, SplitVertical, true), wantErr: "pane 7 not found"},
		{name: "place that forgets the pane", width: 40, height: 24, pane: moved, place: func(*Window) error { return nil }, wantErr: "pane 9 not found"},
		{name: "pane already there", width: 40, height: 24, pane: fakePaneID(1), place: insertInNewColumn(moved), wantErr: "pane 1 is already in the window"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w := NewWindow(fakePaneID(1), tt.width, tt.height)
			for id := uint32(2); id <= 3 && tt.height >= 7; id++ {
				if _, err := w.Split(SplitHorizontal, fakePaneID(id)); err != nil {
					break // 7 rows hold only two panes
				}
			}
			if tt.lead {
				if err := w.SetLead(1); err != nil {
					t.Fatalf("SetLead: %v", err)
				}
			}
			before := layoutPicture(w)

			_, err := w.PlanPaneInsertion(tt.pane, tt.width, tt.height, tt.place)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want %q", err, tt.wantErr)
			}
			if after := layoutPicture(w); after != before {
				t.Fatalf("layout changed from %s to %s", before, after)
			}
		})
	}
}

// Moving a pane between two windows that have been split, resized, zoomed and
// closed at random either gives a valid layout or changes nothing.
func TestPaneInsertionInvariants(t *testing.T) {
	t.Parallel()

	for _, seed := range invariantSeeds {
		runInvariantSequence(t, seed, func(t *testing.T, w *Window, trace []string) {
			rng := rand.New(rand.NewSource(seed + int64(len(trace))))
			panes := w.Panes()
			target := panes[rng.Intn(len(panes))].ID
			moved := invariantPane(100_000)
			places := map[string]func(*Window) error{
				"column": insertInNewColumn(moved),
				"beside": insertBeside(moved, target, randomSplitDir(rng), rng.Intn(2) == 0),
				"edge":   insertAtEdge(moved, randomSplitDir(rng), rng.Intn(2) == 0),
			}
			before, zoom := layoutPicture(w), w.ZoomedPaneID
			for name, place := range places {
				insertion, err := w.PlanPaneInsertion(moved, w.Width, w.Height, place)
				if after := layoutPicture(w); after != before || w.ZoomedPaneID != zoom {
					invariantFatalf(t, trace, "planning %s changed the layout from %s to %s", name, before, after)
				}
				if err != nil {
					continue
				}
				// Check the planned copy, so the sequence goes on undisturbed.
				layout := insertion.layout
				layout.ActivePane = w.ActivePane
				assertGeometryInvariant(t, layout, append(trace, "insert "+name))
				assertActivePaneInvariant(t, layout, append(trace, "insert "+name))
			}
		})
	}
}
