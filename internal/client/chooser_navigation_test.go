package client

import (
	"testing"

	"github.com/charmbracelet/bubbles/list"
)

func groupedChooserItems() []chooserItem {
	pane := func(name string) chooserItem {
		return chooserItem{text: name, selectable: true, command: "focus", args: []string{name}}
	}
	return []chooserItem{
		{text: "1:first", header: true},
		pane("pane-1"),
		pane("pane-2"),
		{text: "2:second", header: true},
		pane("pane-3"),
	}
}

func newGroupedChooserRenderer(t *testing.T, width, height int) *ClientRenderer {
	t.Helper()
	cr := NewClientRenderer(width, height)
	cr.updateState(func(next *clientSnapshot) clientUIResult {
		next.ui.chooser = &chooserState{mode: chooserModeTree, items: groupedChooserItems()}
		return clientUIResult{}
	})
	return cr
}

func selectedChooserPane(t *testing.T, cr *ClientRenderer) string {
	t.Helper()
	screenW, screenH := cr.chooserScreenSize()
	model := cr.loadState().ui.chooser.model(screenW, screenH)
	row, ok := model.SelectedItem().(chooserListItem)
	if !ok {
		t.Fatal("chooser has no selected row")
	}
	return row.text
}

// Up/Down must skip header rows in the direction of travel so rows behind a
// second header stay reachable.
func TestMoveChooserSkipsHeaderRows(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		deltas []int
		want   string
	}{
		{name: "initial selection is first pane", want: "pane-1"},
		{name: "down stays inside first group", deltas: []int{1}, want: "pane-2"},
		{name: "down crosses the second header", deltas: []int{1, 1}, want: "pane-3"},
		{name: "down wraps past the first header", deltas: []int{1, 1, 1}, want: "pane-1"},
		{name: "up wraps to the last pane", deltas: []int{-1}, want: "pane-3"},
		{name: "up crosses the second header", deltas: []int{-1, -1}, want: "pane-2"},
		{name: "up then down returns", deltas: []int{-1, -1, 1}, want: "pane-3"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cr := newGroupedChooserRenderer(t, 40, 24)
			for _, delta := range tt.deltas {
				if cmd := cr.moveChooser(delta); cmd.bell {
					t.Fatalf("moveChooser(%d) rang the bell", delta)
				}
			}
			if got := selectedChooserPane(t, cr); got != tt.want {
				t.Fatalf("selected row = %q, want %q", got, tt.want)
			}
		})
	}
}

// With two rows per page the grouped list pages as [hdr1 pane-1] [pane-2 hdr2]
// [pane-3], so paging can land on a header and must resolve in the direction
// of travel instead of snapping back to the first row.
func TestPageChooserSkipsHeaderRows(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		pages []int
		want  string
	}{
		{name: "page down from pane-1 lands past the second header", pages: []int{1}, want: "pane-3"},
		{name: "page up from pane-3 lands on pane-2", pages: []int{1, -1}, want: "pane-2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cr := newGroupedChooserRenderer(t, 20, 12)
			cr.HandleLayout(singlePane20xN(11))
			cr.updateState(func(next *clientSnapshot) clientUIResult {
				next.ui.chooser = &chooserState{mode: chooserModeTree, items: groupedChooserItems()}
				return clientUIResult{}
			})
			if _, screenH := cr.chooserScreenSize(); chooserListHeight(screenH) != 2 {
				t.Fatalf("chooser page size = %d, want 2", chooserListHeight(screenH))
			}
			for _, delta := range tt.pages {
				if cmd := cr.pageChooser(delta); cmd.bell {
					t.Fatalf("pageChooser(%d) rang the bell", delta)
				}
			}
			if got := selectedChooserPane(t, cr); got != tt.want {
				t.Fatalf("selected row = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestChooserSelectableStepHelpers(t *testing.T) {
	t.Parallel()

	var items []list.Item
	for _, item := range groupedChooserItems() {
		items = append(items, chooserListItem{chooserItem: item})
	}
	headersOnly := []list.Item{chooserListItem{}, chooserListItem{}}

	t.Run("next without wrap stops at the edge", func(t *testing.T) {
		t.Parallel()
		if got, ok := chooserNextSelectable(items, 4, 1, false); ok || got != 4 {
			t.Fatalf("chooserNextSelectable past the end = (%d, %v), want (4, false)", got, ok)
		}
		if got, ok := chooserNextSelectable(items, 1, -1, false); ok || got != 1 {
			t.Fatalf("chooserNextSelectable before the start = (%d, %v), want (1, false)", got, ok)
		}
	})

	t.Run("next reports no other selectable row", func(t *testing.T) {
		t.Parallel()
		single := items[:2]
		if got, ok := chooserNextSelectable(single, 1, 1, true); ok || got != 1 {
			t.Fatalf("chooserNextSelectable with one selectable row = (%d, %v), want (1, false)", got, ok)
		}
		if got, ok := chooserNextSelectable(headersOnly, 0, 1, true); ok || got != 0 {
			t.Fatalf("chooserNextSelectable with headers only = (%d, %v), want (0, false)", got, ok)
		}
	})

	t.Run("nearest prefers the direction of travel", func(t *testing.T) {
		t.Parallel()
		if got := chooserNearestSelectable(items, 3, 1); got != 4 {
			t.Fatalf("nearest below header = %d, want 4", got)
		}
		if got := chooserNearestSelectable(items, 3, -1); got != 2 {
			t.Fatalf("nearest above header = %d, want 2", got)
		}
		if got := chooserNearestSelectable(items, 0, -1); got != 1 {
			t.Fatalf("nearest above first header falls back down = %d, want 1", got)
		}
		if got := chooserNearestSelectable(items, 2, 1); got != 2 {
			t.Fatalf("nearest on a selectable row = %d, want 2", got)
		}
		if got := chooserNearestSelectable(headersOnly, 0, 1); got != 0 {
			t.Fatalf("nearest with headers only = %d, want 0", got)
		}
	})
}
