package mux

import "github.com/weill-labs/amux/internal/proto"

// snapshotCore extracts the shared fields from a Window snapshot:
// layout tree, pane snapshots, active pane ID, and zoomed pane ID.
func (w *Window) snapshotCore() (root proto.CellSnapshot, panes []proto.PaneSnapshot, activePaneID, zoomedPaneID, leadPaneID uint32) {
	root = snapshotCell(w.Root)
	if w.ActivePane != nil {
		activePaneID = w.ActivePane.ID
	}
	zoomedPaneID = w.ZoomedPaneID
	leadPaneID = w.LeadPaneID
	for _, p := range w.Panes() {
		ps := p.ToSnapshot()
		if columnIndex, err := w.ColumnIndexForPaneID(p.ID); err == nil {
			ps.ColumnIndex = columnIndex
		}
		if leadPaneID != 0 && p.ID == leadPaneID {
			ps.Lead = true
		}
		panes = append(panes, ps)
	}
	return root, panes, activePaneID, zoomedPaneID, leadPaneID
}

// SnapshotLayout creates a serializable snapshot of the current layout state.
// Used for single-window backward compatibility and by SnapshotWindow.
func (w *Window) SnapshotLayout(sessionName string) *proto.LayoutSnapshot {
	root, panes, activePaneID, zoomedPaneID, leadPaneID := w.snapshotCore()
	return &proto.LayoutSnapshot{
		SessionName:  sessionName,
		Width:        w.Width,
		Height:       w.Height,
		ActivePaneID: activePaneID,
		ZoomedPaneID: zoomedPaneID,
		LeadPaneID:   leadPaneID,
		Root:         root,
		Panes:        panes,
	}
}

// SnapshotWindow creates a WindowSnapshot for the wire protocol.
func (w *Window) SnapshotWindow(index int) proto.WindowSnapshot {
	root, panes, activePaneID, zoomedPaneID, leadPaneID := w.snapshotCore()
	return proto.WindowSnapshot{
		ID:           w.ID,
		Name:         w.Name,
		Index:        index,
		ActivePaneID: activePaneID,
		Zoomed:       zoomedPaneID != 0,
		ZoomedPaneID: zoomedPaneID,
		LeadPaneID:   leadPaneID,
		Root:         root,
		Panes:        panes,
	}
}

func (p *Pane) ToSnapshot() proto.PaneSnapshot {
	return proto.PaneSnapshot{
		ID:            p.ID,
		Name:          p.Meta.Name,
		Host:          p.Meta.Host,
		Task:          p.Meta.Task,
		Color:         p.Meta.Color,
		KV:            CloneMetaKV(NormalizedMetaKV(p.Meta)),
		GitBranch:     p.Meta.GitBranch,
		PR:            p.Meta.PR,
		TrackedPRs:    proto.CloneTrackedPRs(p.Meta.TrackedPRs),
		TrackedIssues: proto.CloneTrackedIssues(p.Meta.TrackedIssues),
		AgentKind:     p.liveAgent.Kind,
	}
}

func snapshotCell(c *LayoutCell) proto.CellSnapshot {
	cs := proto.CellSnapshot{
		X: c.X, Y: c.Y, W: c.W, H: c.H,
		IsLeaf: c.IsLeaf(),
		Dir:    -1,
	}
	if !c.IsLeaf() {
		cs.Dir = int(c.Dir)
	}
	if c.IsLeaf() && c.Pane != nil {
		cs.PaneID = c.Pane.ID
	}
	for _, child := range c.Children {
		cs.Children = append(cs.Children, snapshotCell(child))
	}
	return cs
}

// RebuildLayout creates a LayoutCell tree from a CellSnapshot.
// Leaves store PaneID but have no Pane pointer — the client uses PaneID
// to look up its local emulator.
func RebuildLayout(cs proto.CellSnapshot) *LayoutCell {
	cell := &LayoutCell{
		X: cs.X, Y: cs.Y, W: cs.W, H: cs.H,
		isLeaf: cs.IsLeaf,
		Dir:    SplitDir(cs.Dir),
		PaneID: cs.PaneID,
	}
	for _, childSnap := range cs.Children {
		child := RebuildLayout(childSnap)
		child.Parent = cell
		cell.Children = append(cell.Children, child)
	}
	return cell
}

// RebuildFromSnapshot creates a server-side Window from a LayoutSnapshot,
// attaching actual Pane pointers to leaf cells. Used for server hot-reload
// when restoring from a legacy single-window checkpoint.
func RebuildFromSnapshot(snap proto.LayoutSnapshot, paneMap map[uint32]*Pane) *Window {
	root := rebuildCellWithPanes(snap.Root, paneMap)

	var activePane *Pane
	if p, ok := paneMap[snap.ActivePaneID]; ok {
		activePane = p
	} else {
		// Fallback: pick any pane
		for _, p := range paneMap {
			activePane = p
			break
		}
	}

	w := &Window{
		Root:         root,
		ActivePane:   activePane,
		Width:        snap.Width,
		Height:       snap.Height,
		ZoomedPaneID: snap.ZoomedPaneID,
		LeadPaneID:   snap.LeadPaneID,
	}
	return w
}

// CloneLayout deep-copies a layout tree, preserving pane pointers and pane IDs.
// The copy has the same geometry as the original but can be resized or mutated
// independently.
func CloneLayout(root *LayoutCell) *LayoutCell {
	if root == nil {
		return nil
	}
	clone := &LayoutCell{
		X:      root.X,
		Y:      root.Y,
		W:      root.W,
		H:      root.H,
		Dir:    root.Dir,
		Pane:   root.Pane,
		PaneID: root.PaneID,
		isLeaf: root.isLeaf,
	}
	for _, child := range root.Children {
		childClone := CloneLayout(child)
		childClone.Parent = clone
		clone.Children = append(clone.Children, childClone)
	}
	return clone
}

// RebuildWindowFromSnapshot creates a server-side Window from a WindowSnapshot.
//
// Leaves whose pane is missing from paneMap (it could not be restored) are
// pruned. It returns nil when none of the window's panes were restored.
func RebuildWindowFromSnapshot(ws proto.WindowSnapshot, width, height int, paneMap map[uint32]*Pane) *Window {
	full := rebuildCellWithPanes(ws.Root, paneMap)
	root := pruneMissingPanes(full)
	if root == nil {
		return nil
	}

	var activePane *Pane
	if p, ok := paneMap[ws.ActivePaneID]; ok {
		activePane = p
	} else {
		root.Walk(func(c *LayoutCell) {
			if activePane == nil && c.Pane != nil {
				activePane = c.Pane
			}
		})
	}

	// Derive the recorded size from the restored root cell so the window stays
	// consistent with its panes. The passed width/height is one global layout
	// size shared by every window; adopting it directly desyncs an inactive
	// window whose snapshotted cells were sized for a different terminal -- the
	// resize-on-activation guard (w.Width == cols && w.Height == layoutH) would
	// then see a size that already "matches" the client and skip, stranding the
	// pane at its stale grid. Fall back to the passed size only when the
	// snapshot lacks cell dimensions (legacy/degenerate roots).
	winW, winH := full.W, full.H
	if winW <= 0 || winH <= 0 {
		winW, winH = width, height
	}
	if root != full || countLeaves(root) != countSnapshotLeaves(ws.Root) {
		root.Parent = nil
		root.X, root.Y = full.X, full.Y
		root.ResizeSubtree(winW, winH)
		root.FixOffsets()
	}
	zoomed, lead := ws.ZoomedPaneID, ws.LeadPaneID
	if _, ok := paneMap[zoomed]; !ok {
		zoomed = 0
	}
	if _, ok := paneMap[lead]; !ok {
		lead = 0
	}

	w := &Window{
		ID:           ws.ID,
		Name:         ws.Name,
		Root:         root,
		ActivePane:   activePane,
		Width:        winW,
		Height:       winH,
		ZoomedPaneID: zoomed,
		LeadPaneID:   lead,
	}
	return w
}

func rebuildCellWithPanes(cs proto.CellSnapshot, paneMap map[uint32]*Pane) *LayoutCell {
	cell := &LayoutCell{
		X: cs.X, Y: cs.Y, W: cs.W, H: cs.H,
		isLeaf: cs.IsLeaf,
		Dir:    SplitDir(cs.Dir),
		PaneID: cs.PaneID,
	}
	if cs.IsLeaf {
		if p, ok := paneMap[cs.PaneID]; ok {
			cell.Pane = p
		}
	}
	for _, childSnap := range cs.Children {
		child := rebuildCellWithPanes(childSnap, paneMap)
		child.Parent = cell
		cell.Children = append(cell.Children, child)
	}
	return cell
}

func countLeaves(cell *LayoutCell) int {
	n := 0
	cell.Walk(func(*LayoutCell) { n++ })
	return n
}

func countSnapshotLeaves(cs proto.CellSnapshot) int {
	if cs.IsLeaf {
		return 1
	}
	n := 0
	for _, child := range cs.Children {
		n += countSnapshotLeaves(child)
	}
	return n
}

// pruneMissingPanes drops leaves whose pane was not restored and collapses
// splits left with a single child. It returns nil when no pane survives.
func pruneMissingPanes(cell *LayoutCell) *LayoutCell {
	if cell.isLeaf {
		if cell.Pane == nil {
			return nil
		}
		return cell
	}
	kept := cell.Children[:0]
	for _, child := range cell.Children {
		if pruned := pruneMissingPanes(child); pruned != nil {
			pruned.Parent = cell
			kept = append(kept, pruned)
		}
	}
	cell.Children = kept
	switch len(kept) {
	case 0:
		return nil
	case 1:
		only := kept[0]
		only.Parent = cell.Parent
		return only
	}
	return cell
}
