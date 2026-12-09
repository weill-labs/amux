package mux

import (
	"bytes"
	"encoding/gob"
	"reflect"
	"testing"

	"github.com/weill-labs/amux/internal/proto"
)

func TestSnapshotRoundTrip(t *testing.T) {
	t.Parallel()

	p1 := &Pane{ID: 1, Meta: PaneMeta{Name: "pane-1", Host: "local", Color: "f38ba8"}}
	p2 := &Pane{ID: 2, Meta: PaneMeta{Name: "pane-2", Host: "remote", Task: "TASK-1", Color: "a6e3a1"}}
	w := NewWindow(p1, 80, 24)
	leaf2 := NewLeaf(p2, 41, 0, 38, 24)
	leaf2.Parent = w.Root
	w.Root.isLeaf = false
	w.Root.Pane = nil
	w.Root.Dir = SplitVertical
	child1 := NewLeaf(p1, 0, 0, 40, 24)
	child1.Parent = w.Root
	w.Root.Children = []*LayoutCell{child1, leaf2}

	snap := w.SnapshotLayout("test-session")
	if snap.SessionName != "test-session" {
		t.Errorf("SessionName = %q", snap.SessionName)
	}
	if len(snap.Panes) != 2 {
		t.Fatalf("Panes = %d, want 2", len(snap.Panes))
	}

	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(snap); err != nil {
		t.Fatalf("encode: %v", err)
	}
	var decoded proto.LayoutSnapshot
	if err := gob.NewDecoder(&buf).Decode(&decoded); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if decoded.SessionName != snap.SessionName {
		t.Errorf("decoded SessionName = %q", decoded.SessionName)
	}
	if len(decoded.Root.Children) != 2 {
		t.Fatalf("decoded children = %d", len(decoded.Root.Children))
	}
}

func TestRebuildLayout(t *testing.T) {
	t.Parallel()

	cs := proto.CellSnapshot{
		X: 0, Y: 0, W: 80, H: 24, Dir: 0,
		Children: []proto.CellSnapshot{
			{X: 0, Y: 0, W: 39, H: 24, IsLeaf: true, Dir: -1, PaneID: 1},
			{X: 40, Y: 0, W: 39, H: 24, IsLeaf: true, Dir: -1, PaneID: 2},
		},
	}

	root := RebuildLayout(cs)
	if root.IsLeaf() {
		t.Error("root should not be leaf")
	}
	if len(root.Children) != 2 {
		t.Fatalf("children = %d", len(root.Children))
	}
	if root.Children[0].PaneID != 1 {
		t.Errorf("child0 PaneID = %d", root.Children[0].PaneID)
	}
	if root.Children[0].Parent != root {
		t.Error("child0 parent not set")
	}
}

func TestRebuildFromSnapshot(t *testing.T) {
	t.Parallel()

	// Create panes (no real PTY — just enough for layout reconstruction)
	p1 := &Pane{ID: 1, Meta: PaneMeta{Name: "pane-1", Host: "local", Color: "f38ba8"}}
	p2 := &Pane{ID: 2, Meta: PaneMeta{Name: "pane-2", Host: "remote", Color: "a6e3a1"}}
	p3 := &Pane{ID: 3, Meta: PaneMeta{Name: "pane-3", Host: "local", Color: "cba6f7"}}

	// 2x2 layout: vertical split at root, horizontal split in left child
	snap := proto.LayoutSnapshot{
		SessionName:  "test",
		ActivePaneID: 2,
		Width:        80,
		Height:       24,
		Root: proto.CellSnapshot{
			X: 0, Y: 0, W: 80, H: 24, Dir: 0, // SplitVertical
			Children: []proto.CellSnapshot{
				{
					X: 0, Y: 0, W: 39, H: 24, Dir: 1, // SplitHorizontal
					Children: []proto.CellSnapshot{
						{X: 0, Y: 0, W: 39, H: 11, IsLeaf: true, Dir: -1, PaneID: 1},
						{X: 0, Y: 12, W: 39, H: 11, IsLeaf: true, Dir: -1, PaneID: 3},
					},
				},
				{X: 40, Y: 0, W: 39, H: 24, IsLeaf: true, Dir: -1, PaneID: 2},
			},
		},
	}

	paneMap := map[uint32]*Pane{1: p1, 2: p2, 3: p3}
	w := RebuildFromSnapshot(snap, paneMap)

	// Active pane
	if w.ActivePane != p2 {
		t.Errorf("ActivePane = pane %d, want pane 2", w.ActivePane.ID)
	}

	// Dimensions
	if w.Width != 80 || w.Height != 24 {
		t.Errorf("Size = %dx%d, want 80x24", w.Width, w.Height)
	}

	// Root structure
	if w.Root.IsLeaf() {
		t.Fatal("root should not be leaf")
	}
	if len(w.Root.Children) != 2 {
		t.Fatalf("root children = %d, want 2", len(w.Root.Children))
	}

	// Left child is internal (horizontal split)
	left := w.Root.Children[0]
	if left.IsLeaf() {
		t.Fatal("left child should not be leaf")
	}
	if len(left.Children) != 2 {
		t.Fatalf("left children = %d, want 2", len(left.Children))
	}
	if left.Children[0].Pane != p1 {
		t.Error("left.child0 should point to p1")
	}
	if left.Children[1].Pane != p3 {
		t.Error("left.child1 should point to p3")
	}
	if left.Parent != w.Root {
		t.Error("left.Parent should point to root")
	}

	// Right child is leaf with p2
	right := w.Root.Children[1]
	if !right.IsLeaf() {
		t.Fatal("right child should be leaf")
	}
	if right.Pane != p2 {
		t.Error("right should point to p2")
	}
	if right.Parent != w.Root {
		t.Error("right.Parent should point to root")
	}

	// Verify Panes() walks all leaves
	panes := w.Panes()
	if len(panes) != 3 {
		t.Errorf("Panes() = %d, want 3", len(panes))
	}

	// Verify FindPane works
	cell := w.Root.FindPane(3)
	if cell == nil {
		t.Fatal("FindPane(3) returned nil")
	}
}

func TestRebuildFromSnapshotFallbackActive(t *testing.T) {
	t.Parallel()

	p1 := &Pane{ID: 1, Meta: PaneMeta{Name: "pane-1"}}
	snap := proto.LayoutSnapshot{
		ActivePaneID: 99, // doesn't exist
		Width:        80,
		Height:       24,
		Root: proto.CellSnapshot{
			X: 0, Y: 0, W: 80, H: 24, IsLeaf: true, Dir: -1, PaneID: 1,
		},
	}

	w := RebuildFromSnapshot(snap, map[uint32]*Pane{1: p1})
	if w.ActivePane == nil {
		t.Fatal("ActivePane should fallback to any pane")
	}
	if w.ActivePane != p1 {
		t.Errorf("ActivePane = pane %d, want 1", w.ActivePane.ID)
	}
}

func TestPaneToSnapshotIncludesMetaCollections(t *testing.T) {
	t.Parallel()

	pane := &Pane{
		ID: 7,
		Meta: PaneMeta{
			Name:      "pane-7",
			Host:      "local",
			Task:      "build",
			Color:     "f38ba8",
			GitBranch: "feat/meta",
			PR:        "99",
		},
	}
	metaValue := reflect.ValueOf(&pane.Meta).Elem()
	prsField := metaValue.FieldByName("TrackedPRs")
	if !prsField.IsValid() {
		t.Fatal("PaneMeta.TrackedPRs field missing")
	}
	prsField.Set(reflect.ValueOf([]proto.TrackedPR{{Number: 42}, {Number: 73}}))
	issuesField := metaValue.FieldByName("TrackedIssues")
	if !issuesField.IsValid() {
		t.Fatal("PaneMeta.TrackedIssues field missing")
	}
	issuesField.Set(reflect.ValueOf([]proto.TrackedIssue{{ID: "LAB-338"}, {ID: "LAB-412"}}))

	snap := pane.ToSnapshot()
	snapValue := reflect.ValueOf(snap)
	gotPRs := snapValue.FieldByName("TrackedPRs")
	if !gotPRs.IsValid() {
		t.Fatal("PaneSnapshot.TrackedPRs field missing")
	}
	if gotPRs.Len() != 2 || gotPRs.Index(0).FieldByName("Number").Int() != 42 || gotPRs.Index(1).FieldByName("Number").Int() != 73 {
		t.Fatalf("snapshot PRs = %#v, want [42 73]", gotPRs.Interface())
	}
	gotIssues := snapValue.FieldByName("TrackedIssues")
	if !gotIssues.IsValid() {
		t.Fatal("PaneSnapshot.TrackedIssues field missing")
	}
	if gotIssues.Len() != 2 || gotIssues.Index(0).FieldByName("ID").String() != "LAB-338" || gotIssues.Index(1).FieldByName("ID").String() != "LAB-412" {
		t.Fatalf("snapshot Issues = %#v, want [LAB-338 LAB-412]", gotIssues.Interface())
	}
}

func TestSnapshotRoundTrip_LeadPaneID(t *testing.T) {
	t.Parallel()

	p1 := &Pane{ID: 1, Meta: PaneMeta{Name: "pane-1", Host: "local", Color: "f38ba8"}}
	p2 := &Pane{ID: 2, Meta: PaneMeta{Name: "pane-2", Host: "local", Color: "a6e3a1"}}

	w := NewWindow(p1, 80, 24)
	if _, err := w.SplitRoot(SplitVertical, p2); err != nil {
		t.Fatalf("SplitRoot: %v", err)
	}
	if err := w.SetLead(p1.ID); err != nil {
		t.Fatalf("SetLead: %v", err)
	}

	// Snapshot via LayoutSnapshot path
	snap := w.SnapshotLayout("test")
	if snap.LeadPaneID != p1.ID {
		t.Errorf("LayoutSnapshot.LeadPaneID = %d, want %d", snap.LeadPaneID, p1.ID)
	}

	// Check PaneSnapshot.Lead flag
	var foundLead bool
	for _, ps := range snap.Panes {
		if ps.ID == p1.ID && ps.Lead {
			foundLead = true
		}
		if ps.ID == p2.ID && ps.Lead {
			t.Error("p2 should not have Lead=true")
		}
	}
	if !foundLead {
		t.Error("p1 PaneSnapshot should have Lead=true")
	}

	// Rebuild and verify
	paneMap := map[uint32]*Pane{1: p1, 2: p2}
	rebuilt := RebuildFromSnapshot(*snap, paneMap)
	if rebuilt.LeadPaneID != p1.ID {
		t.Errorf("rebuilt LeadPaneID = %d, want %d", rebuilt.LeadPaneID, p1.ID)
	}

	// Also test WindowSnapshot path
	ws := w.SnapshotWindow(1)
	if ws.LeadPaneID != p1.ID {
		t.Errorf("WindowSnapshot.LeadPaneID = %d, want %d", ws.LeadPaneID, p1.ID)
	}
	rebuiltW := RebuildWindowFromSnapshot(ws, 80, 24, paneMap)
	if rebuiltW.LeadPaneID != p1.ID {
		t.Errorf("rebuilt from WindowSnapshot LeadPaneID = %d, want %d", rebuiltW.LeadPaneID, p1.ID)
	}
}

func TestSnapshotLayoutIncludesColumnIndex(t *testing.T) {
	t.Parallel()

	t.Run("top-level columns", func(t *testing.T) {
		t.Parallel()

		p1 := &Pane{ID: 1, Meta: PaneMeta{Name: "pane-1", Host: "local", Color: "f38ba8"}}
		p2 := &Pane{ID: 2, Meta: PaneMeta{Name: "pane-2", Host: "local", Color: "a6e3a1"}}
		p3 := &Pane{ID: 3, Meta: PaneMeta{Name: "pane-3", Host: "local", Color: "cba6f7"}}

		w := NewWindow(p1, 80, 24)
		if _, err := w.SplitRoot(SplitVertical, p2); err != nil {
			t.Fatalf("SplitRoot: %v", err)
		}
		if _, err := w.SplitPaneWithOptions(p1.ID, SplitHorizontal, p3, SplitOptions{}); err != nil {
			t.Fatalf("SplitPaneWithOptions: %v", err)
		}

		snap := w.SnapshotLayout("test")
		want := map[uint32]int{1: 0, 2: 1, 3: 0}
		for _, pane := range snap.Panes {
			if got, ok := want[pane.ID]; ok && pane.ColumnIndex != got {
				t.Fatalf("pane-%d column_index = %d, want %d", pane.ID, pane.ColumnIndex, got)
			}
		}
	})

	t.Run("lead layout offsets logical root columns", func(t *testing.T) {
		t.Parallel()

		p1 := &Pane{ID: 1, Meta: PaneMeta{Name: "pane-1", Host: "local", Color: "f38ba8"}}
		p2 := &Pane{ID: 2, Meta: PaneMeta{Name: "pane-2", Host: "local", Color: "a6e3a1"}}
		p3 := &Pane{ID: 3, Meta: PaneMeta{Name: "pane-3", Host: "local", Color: "cba6f7"}}

		w := NewWindow(p1, 80, 24)
		if _, err := w.SplitRoot(SplitVertical, p2); err != nil {
			t.Fatalf("SplitRoot: %v", err)
		}
		if err := w.SetLead(p1.ID); err != nil {
			t.Fatalf("SetLead: %v", err)
		}
		if _, err := w.SplitRoot(SplitVertical, p3); err != nil {
			t.Fatalf("SplitRoot after lead: %v", err)
		}

		snap := w.SnapshotLayout("test")
		want := map[uint32]int{1: 0, 2: 1, 3: 2}
		for _, pane := range snap.Panes {
			if got, ok := want[pane.ID]; ok && pane.ColumnIndex != got {
				t.Fatalf("pane-%d column_index = %d, want %d", pane.ID, pane.ColumnIndex, got)
			}
		}
	})
}

func TestRebuildWindowFromSnapshotPreservesWindowSize(t *testing.T) {
	t.Parallel()

	// A window last sized for a 176x87 terminal -- e.g. an inactive window at
	// checkpoint time. Its layout cells are sized 176x87.
	p := &Pane{ID: 1, Meta: PaneMeta{Name: "pane-1", Host: DefaultHost, Color: "f5e0dc"}, emulator: NewVTEmulatorWithScrollback(176, 87, DefaultScrollbackLines)}
	w := NewWindow(p, 176, 87)
	w.ID = 7

	ws := w.SnapshotWindow(0)

	// Restore passing a DIFFERENT global layout size (the active client at
	// checkpoint was 381x69). The rebuilt window must stay consistent with its
	// restored cells rather than silently adopt the passed size: a mismatch
	// makes the resize-on-activation guard (w.Width == cols && w.Height ==
	// layoutH) skip, stranding the pane at its stale 176x87 grid.
	rebuilt := RebuildWindowFromSnapshot(ws, 381, 69, map[uint32]*Pane{1: p})

	if rebuilt.Width != rebuilt.Root.W || rebuilt.Height != rebuilt.Root.H {
		t.Fatalf("rebuilt window size %dx%d desynced from restored root cell %dx%d",
			rebuilt.Width, rebuilt.Height, rebuilt.Root.W, rebuilt.Root.H)
	}
	if rebuilt.Width != 176 || rebuilt.Height != 87 {
		t.Fatalf("rebuilt window size = %dx%d, want 176x87 (its snapshotted size)", rebuilt.Width, rebuilt.Height)
	}
}

func TestRebuildWindowFromSnapshotFallsBackWhenRootSizeMissing(t *testing.T) {
	t.Parallel()

	// A degenerate snapshot whose root cell carries no dimensions (W=0, H=0)
	// must fall back to the passed layout size.
	ws := proto.WindowSnapshot{
		ID:           9,
		Name:         "legacy",
		ActivePaneID: 1,
		Root:         proto.CellSnapshot{IsLeaf: true, PaneID: 1, Dir: -1},
	}
	p := &Pane{ID: 1, Meta: PaneMeta{Name: "pane-1", Host: DefaultHost}}

	rebuilt := RebuildWindowFromSnapshot(ws, 120, 40, map[uint32]*Pane{1: p})

	if rebuilt.Width != 120 || rebuilt.Height != 40 {
		t.Fatalf("fallback window size = %dx%d, want passed 120x40", rebuilt.Width, rebuilt.Height)
	}
}

// Restore drops panes it cannot bring back (proxy panes, panes whose PTY
// could not be adopted). The rebuilt layout must not keep empty leaves for them.
func TestRebuildWindowFromSnapshotPrunesMissingPanes(t *testing.T) {
	t.Parallel()

	leaf := func(id uint32, x, w int) proto.CellSnapshot {
		return proto.CellSnapshot{X: x, Y: 0, W: w, H: 24, IsLeaf: true, Dir: -1, PaneID: id}
	}
	split := func(children ...proto.CellSnapshot) proto.CellSnapshot {
		return proto.CellSnapshot{X: 0, Y: 0, W: 80, H: 24, Dir: int(SplitVertical), Children: children}
	}
	threeWay := split(leaf(1, 0, 26), leaf(2, 27, 26), leaf(3, 54, 26))

	tests := []struct {
		name       string
		root       proto.CellSnapshot
		active     uint32
		zoomed     uint32
		lead       uint32
		restored   []uint32
		wantNil    bool
		wantLeaves []uint32
		wantActive uint32
	}{
		{
			name:       "missing sibling collapses split into a full-size leaf",
			root:       split(leaf(1, 0, 40), leaf(2, 41, 39)),
			active:     1,
			restored:   []uint32{1},
			wantLeaves: []uint32{1},
			wantActive: 1,
		},
		{
			name:       "missing active pane falls back to a restored pane",
			root:       split(leaf(1, 0, 40), leaf(2, 41, 39)),
			active:     2,
			restored:   []uint32{1},
			wantLeaves: []uint32{1},
			wantActive: 1,
		},
		{
			name:       "missing zoomed and lead panes clear zoom and lead",
			root:       threeWay,
			active:     1,
			zoomed:     3,
			lead:       3,
			restored:   []uint32{1, 2},
			wantLeaves: []uint32{1, 2},
			wantActive: 1,
		},
		{
			name:     "no restored panes yields no window",
			root:     split(leaf(1, 0, 40), leaf(2, 41, 39)),
			active:   1,
			restored: nil,
			wantNil:  true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			paneMap := make(map[uint32]*Pane)
			for _, id := range tt.restored {
				paneMap[id] = fakePaneID(id)
			}
			ws := proto.WindowSnapshot{ID: 4, Name: "w", ActivePaneID: tt.active, ZoomedPaneID: tt.zoomed, LeadPaneID: tt.lead, Root: tt.root}

			w := RebuildWindowFromSnapshot(ws, 80, 24, paneMap)

			if tt.wantNil {
				if w != nil {
					t.Fatalf("RebuildWindowFromSnapshot = %+v, want nil", w)
				}
				return
			}
			if w == nil {
				t.Fatal("RebuildWindowFromSnapshot = nil, want window")
			}
			var gotLeaves []uint32
			w.Root.Walk(func(c *LayoutCell) {
				if c.Pane == nil {
					t.Fatalf("leaf for pane %d has no pane", c.PaneID)
				}
				gotLeaves = append(gotLeaves, c.Pane.ID)
			})
			if !reflect.DeepEqual(gotLeaves, tt.wantLeaves) {
				t.Fatalf("leaves = %v, want %v", gotLeaves, tt.wantLeaves)
			}
			if w.Root.W != 80 || w.Root.H != 24 || w.Root.X != 0 || w.Root.Y != 0 {
				t.Fatalf("root = %d,%d %dx%d, want 0,0 80x24", w.Root.X, w.Root.Y, w.Root.W, w.Root.H)
			}
			if !w.Root.IsLeaf() {
				covered := 0
				for _, c := range w.Root.Children {
					covered += c.W
				}
				covered += len(w.Root.Children) - 1 // one border column between siblings
				if covered != w.Root.W {
					t.Fatalf("children cover %d columns, want %d (no gap left by pruned panes)", covered, w.Root.W)
				}
			}
			if w.ActivePane == nil || w.ActivePane.ID != tt.wantActive {
				t.Fatalf("active pane = %v, want %d", w.ActivePane, tt.wantActive)
			}
			if w.ZoomedPaneID != 0 && paneMap[w.ZoomedPaneID] == nil {
				t.Fatalf("ZoomedPaneID = %d, want cleared", w.ZoomedPaneID)
			}
			if w.LeadPaneID != 0 && paneMap[w.LeadPaneID] == nil {
				t.Fatalf("LeadPaneID = %d, want cleared", w.LeadPaneID)
			}
		})
	}
}
