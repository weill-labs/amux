package mux

import "fmt"

// PaneInsertion is a window layout that already includes a pane from another
// window, worked out in full but not yet applied. Planning one touches neither
// the window nor any pane, so a caller can learn that the pane does not fit
// before it takes the pane out of the window it is in.
type PaneInsertion struct {
	window *Window
	layout *Window
}

// PlanPaneInsertion works out the layout w would have at width x height once
// place has added pane. place runs on a detached copy of w, so it can take
// several layout steps, or fail partway, without a terminal being resized; it
// must keep focus (SplitOptions.KeepFocus). w itself is left unchanged.
func (w *Window) PlanPaneInsertion(pane *Pane, width, height int, place func(*Window) error) (*PaneInsertion, error) {
	w.assertOwner("PlanPaneInsertion")
	if w.Root.FindPane(pane.ID) != nil {
		return nil, fmt.Errorf("pane %d is already in the window", pane.ID)
	}

	layout, _ := w.layoutRehearsal()
	layout.ZoomedPaneID = w.ZoomedPaneID
	if width != layout.Width || height != layout.Height {
		layout.Resize(width, height)
	}
	if err := place(layout); err != nil {
		return nil, err
	}
	// Some sizing helpers leave the new cell without room instead of failing.
	cell, err := layout.mustFindPane(pane.ID)
	if err != nil {
		return nil, err
	}
	if cell.Parent == nil || !cell.Parent.subtreeFits() {
		return nil, fmt.Errorf("not enough space for pane %d", pane.ID)
	}
	return &PaneInsertion{window: w, layout: layout}, nil
}

// Apply makes the planned layout the window's own and resizes each pane once,
// straight to its final size. Focus stays where it was.
func (p *PaneInsertion) Apply() {
	w := p.window
	w.assertOwner("PaneInsertion.Apply")
	w.Root = p.layout.Root
	w.Width = p.layout.Width
	w.Height = p.layout.Height
	w.ZoomedPaneID = p.layout.ZoomedPaneID
	w.LeadPaneID = p.layout.LeadPaneID
	w.resizePTYsPreservingZoomedPaneSize()
}

// InsertPaneBeside adds pane, which is not in w, in a split of targetPaneID,
// before the target for left/top and after it for right/bottom. It unzooms w
// so the pane is visible where it was put, and keeps focus.
func (w *Window) InsertPaneBeside(pane *Pane, targetPaneID uint32, dir SplitDir, insertFirst bool) error {
	w.assertOwner("InsertPaneBeside")
	if w.IsLeadPane(targetPaneID) {
		return fmt.Errorf("cannot operate on lead pane")
	}
	targetCell, err := w.mustFindPane(targetPaneID)
	if err != nil {
		return err
	}
	if w.ZoomedPaneID != 0 {
		if err := w.Unzoom(); err != nil {
			return err
		}
	}
	if _, err := targetCell.splitWithOrder(dir, pane, insertFirst); err != nil {
		return err
	}
	w.finishTreeMutation()
	return nil
}

// InsertPaneAtRootEdge adds pane, which is not in w, along one edge of the
// logical root. It unzooms w so the pane is visible where it was put, and
// keeps focus.
func (w *Window) InsertPaneAtRootEdge(pane *Pane, dir SplitDir, insertFirst bool) error {
	w.assertOwner("InsertPaneAtRootEdge")
	if w.ZoomedPaneID != 0 {
		if err := w.Unzoom(); err != nil {
			return err
		}
	}
	opts := SplitOptions{KeepFocus: true}
	if w.hasPendingLead() {
		_, err := w.materializePendingLead(pane, opts)
		return err
	}
	_, err := w.splitSubtreeRootWithOptions(w.logicalRoot(), dir, pane, insertFirst, opts)
	return err
}
