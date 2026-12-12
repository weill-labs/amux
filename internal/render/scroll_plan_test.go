package render

import (
	"fmt"
	"strings"
	"testing"
)

const scrollTestWidth = 100

// scrollTestGrid builds a scrollTestWidth-wide grid whose row y holds
// rows[y] (padded with blanks).
func scrollTestGrid(rows ...string) *ScreenGrid {
	g := NewScreenGrid(scrollTestWidth, len(rows))
	for y, text := range rows {
		for x, r := range text {
			g.Set(x, y, ScreenCell{Char: string(r), Width: 1})
		}
	}
	return g
}

// logLines returns count full-width log lines numbered from first; lines
// with different numbers differ in nearly every cell.
func logLines(first, count int) []string {
	lines := make([]string, count)
	for i := range lines {
		var b strings.Builder
		for x := 0; x < scrollTestWidth; x++ {
			b.WriteByte(byte('a' + (first+i)*7%26 + x%3))
		}
		lines[i] = b.String()
	}
	return lines
}

func scrollTestRows(g *ScreenGrid) []string {
	rows := make([]string, g.Height)
	for y := range rows {
		var b strings.Builder
		for _, cell := range g.rowForRead(y) {
			b.WriteString(cell.Char)
		}
		rows[y] = strings.TrimRight(b.String(), " ")
	}
	return rows
}

func joinRows(parts ...[]string) []string {
	var rows []string
	for _, part := range parts {
		rows = append(rows, part...)
	}
	return rows
}

func TestPlanScrollOps(t *testing.T) {
	t.Parallel()

	viewport := []string{"> prompt", "  status line", "  footer"}
	tests := []struct {
		name       string
		prev, next []string
		candidate  scrollCandidate
		want       []scrollOp
	}{
		{
			name: "pane scrolled up by the hinted rows",
			prev: joinRows([]string{"status"}, logLines(0, 10), []string{"bar"}),
			next: joinRows([]string{"status"}, logLines(2, 10), []string{"bar"}),
			candidate: scrollCandidate{
				X: 0, Y: 1, W: scrollTestWidth, H: 10, Shift: 2,
			},
			want: []scrollOp{{Top: 1, Bottom: 11, N: 2}},
		},
		{
			name: "history band above a fixed viewport scrolls alone",
			prev: joinRows(logLines(0, 7), viewport),
			next: joinRows(logLines(1, 7), viewport),
			candidate: scrollCandidate{
				X: 0, Y: 0, W: scrollTestWidth, H: 10, Shift: 1,
			},
			want: []scrollOp{{Top: 0, Bottom: 7, N: 1}},
		},
		{
			name:      "content that did not shift",
			prev:      logLines(0, 10),
			next:      logLines(100, 10),
			candidate: scrollCandidate{X: 0, Y: 0, W: scrollTestWidth, H: 10, Shift: 2},
		},
		{
			name:      "screen cleared, though the hint counts pushed rows",
			prev:      logLines(0, 10),
			next:      make([]string, 10),
			candidate: scrollCandidate{X: 0, Y: 0, W: scrollTestWidth, H: 10, Shift: 10 - 1},
		},
		{
			name:      "pane narrower than the screen",
			prev:      logLines(0, 10),
			next:      logLines(2, 10),
			candidate: scrollCandidate{X: 0, Y: 0, W: scrollTestWidth - 1, H: 10, Shift: 2},
		},
		{
			name:      "no hint",
			prev:      logLines(0, 10),
			next:      logLines(2, 10),
			candidate: scrollCandidate{X: 0, Y: 0, W: scrollTestWidth, H: 10},
		},
		{
			name:      "hint as tall as the pane",
			prev:      logLines(0, 10),
			next:      logLines(10, 10),
			candidate: scrollCandidate{X: 0, Y: 0, W: scrollTestWidth, H: 10, Shift: 10},
		},
		{
			name:      "rect outside the grid",
			prev:      logLines(0, 10),
			next:      logLines(2, 10),
			candidate: scrollCandidate{X: 0, Y: 1, W: scrollTestWidth, H: 10, Shift: 2},
		},
		{
			name:      "verified run shorter than three rows",
			prev:      joinRows(logLines(0, 3), logLines(50, 7)),
			next:      joinRows(logLines(1, 2), logLines(60, 8)),
			candidate: scrollCandidate{X: 0, Y: 0, W: scrollTestWidth, H: 10, Shift: 1},
		},
		{
			name:      "short lines save too few cells",
			prev:      []string{"a", "b", "c", "d", "e", "f", "g", "h"},
			next:      []string{"c", "d", "e", "f", "g", "h", "i", "j"},
			candidate: scrollCandidate{X: 0, Y: 0, W: scrollTestWidth, H: 8, Shift: 2},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := planScrollOps(scrollTestGrid(tt.prev...), scrollTestGrid(tt.next...), []scrollCandidate{tt.candidate})
			if fmt.Sprint(got) != fmt.Sprint(tt.want) {
				t.Fatalf("planScrollOps = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestPlanScrollOpsNeedsComparableGrids(t *testing.T) {
	t.Parallel()

	cand := []scrollCandidate{{X: 0, Y: 0, W: scrollTestWidth, H: 10, Shift: 2}}
	grid := scrollTestGrid(logLines(0, 10)...)
	tests := []struct {
		name       string
		prev, next *ScreenGrid
	}{
		{name: "no previous frame", prev: nil, next: grid},
		{name: "no next frame", prev: grid, next: nil},
		{name: "resized", prev: scrollTestGrid(logLines(0, 11)...), next: grid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := planScrollOps(tt.prev, tt.next, cand); got != nil {
				t.Fatalf("planScrollOps = %v, want none", got)
			}
		})
	}
}

func TestPlanScrollOpsOnePerFullWidthPane(t *testing.T) {
	t.Parallel()

	// Two stacked full-width panes scroll by different amounts.
	prev := scrollTestGrid(joinRows(logLines(0, 8), logLines(500, 8))...)
	next := scrollTestGrid(joinRows(logLines(1, 8), logLines(503, 8))...)
	got := planScrollOps(prev, next, []scrollCandidate{
		{X: 0, Y: 0, W: scrollTestWidth, H: 8, Shift: 1},
		{X: 0, Y: 8, W: scrollTestWidth, H: 8, Shift: 3},
	})
	want := []scrollOp{{Top: 0, Bottom: 8, N: 1}, {Top: 8, Bottom: 16, N: 3}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("planScrollOps = %v, want %v", got, want)
	}
}

func TestApplyScrollOpsShiftsBandsAndBlanksVacatedRows(t *testing.T) {
	t.Parallel()

	prev := scrollTestGrid("r0", "r1", "r2", "r3", "r4", "r5", "r6", "r7")
	got := applyScrollOps(prev, []scrollOp{{Top: 1, Bottom: 5, N: 2}, {Top: 5, Bottom: 8, N: 1}})

	want := []string{"r0", "r3", "r4", "", "", "r6", "r7", ""}
	if fmt.Sprint(scrollTestRows(got)) != fmt.Sprint(want) {
		t.Fatalf("rows after ops = %q, want %q", scrollTestRows(got), want)
	}
	if blank := got.Get(0, 3); !blank.Equal(ScreenCell{Char: " ", Width: 1}) {
		t.Fatalf("vacated cell = %+v, want a default blank", blank)
	}
	wantPrev := []string{"r0", "r1", "r2", "r3", "r4", "r5", "r6", "r7"}
	if fmt.Sprint(scrollTestRows(prev)) != fmt.Sprint(wantPrev) {
		t.Fatalf("source grid changed to %q", scrollTestRows(prev))
	}
}

func TestApplyScrollOpsWithoutOpsReturnsTheGrid(t *testing.T) {
	t.Parallel()

	g := scrollTestGrid("r0")
	if got := applyScrollOps(g, nil); got != g {
		t.Fatal("applyScrollOps with no ops returned a different grid")
	}
	if got := applyScrollOps(nil, []scrollOp{{Top: 0, Bottom: 1, N: 1}}); got != nil {
		t.Fatal("applyScrollOps(nil) returned a grid")
	}
}

func TestPlannedScrollLeavesOnlyNewRowsToDiff(t *testing.T) {
	t.Parallel()

	prev := scrollTestGrid(joinRows([]string{"status"}, logLines(0, 20), []string{"bar"})...)
	next := scrollTestGrid(joinRows([]string{"status"}, logLines(3, 20), []string{"bar"})...)
	ops := planScrollOps(prev, next, []scrollCandidate{{X: 0, Y: 1, W: scrollTestWidth, H: 20, Shift: 3}})

	without := len(DiffGrid(prev, next))
	changed := map[int]bool{}
	for _, change := range DiffGrid(applyScrollOps(prev, ops), next) {
		changed[change.Y] = true
	}
	if fmt.Sprint(changed) != fmt.Sprint(map[int]bool{18: true, 19: true, 20: true}) {
		t.Fatalf("rows left to diff after %v = %v (without the op: %d cells), want only the 3 new rows", ops, changed, without)
	}
}
