package render

// Scroll planning: when a pane's content moved up, the outer terminal can
// shift its rows itself (DECSTBM + SU) instead of amux rewriting every row.
// The planner only proposes ops; the caller applies them to its model of the
// outer screen (applyScrollOps) and then diffs that model against the new
// frame as usual. A wrong or partial guess therefore costs bytes, never
// correctness: the diff repairs whatever the op got wrong.

// scrollOp scrolls the full-width band of screen rows [Top, Bottom) up by N:
// row r then shows what row r+N showed, and the band's last N rows are blank.
type scrollOp struct {
	Top, Bottom, N int
}

// scrollCandidate is a pane's visible content rect in screen coordinates and
// the number of rows its content is thought to have scrolled up since the
// pane was last drawn (0 when unknown).
type scrollCandidate struct {
	X, Y, W, H int
	Shift      int
}

const (
	// scrollMinRun is the fewest rows a verified shift must cover.
	scrollMinRun = 3
	// scrollMinSavedCells is how many fewer cells the diff must emit for an
	// op to be worth its escape sequences (about 20 bytes) and the risk.
	scrollMinSavedCells = 256
)

// planScrollOps returns at most one op per candidate. A candidate gets an op
// only when it is full width, its hinted shift is confirmed by the grids for
// a run of at least max(scrollMinRun, H/4) rows (new row i equals old row
// i+Shift), and the op saves at least scrollMinSavedCells emitted cells.
func planScrollOps(prev, next *ScreenGrid, candidates []scrollCandidate) []scrollOp {
	if prev == nil || next == nil || prev.Width != next.Width || prev.Height != next.Height {
		return nil
	}
	var ops []scrollOp
	for _, cand := range candidates {
		if op, ok := planScrollOp(prev, next, cand); ok {
			ops = append(ops, op)
		}
	}
	return ops
}

func planScrollOp(prev, next *ScreenGrid, cand scrollCandidate) (scrollOp, bool) {
	n := cand.Shift
	if cand.X != 0 || cand.W != next.Width || cand.Y < 0 || cand.H <= 0 || cand.Y+cand.H > next.Height || n <= 0 || n >= cand.H {
		return scrollOp{}, false
	}

	// Longest run of pane rows i with new[i] == old[i+n].
	top, run := 0, 0
	for i := 0; i < cand.H-n; {
		if !sameRowCells(next.rowForRead(cand.Y+i), prev.rowForRead(cand.Y+i+n), next.Width) {
			i++
			continue
		}
		start := i
		for i < cand.H-n && sameRowCells(next.rowForRead(cand.Y+i), prev.rowForRead(cand.Y+i+n), next.Width) {
			i++
		}
		if i-start > run {
			top, run = start, i-start
		}
	}
	if run < max(scrollMinRun, cand.H/4) {
		return scrollOp{}, false
	}

	op := scrollOp{Top: cand.Y + top, Bottom: cand.Y + top + run + n, N: n}
	// Cells the plain diff would emit for the band, less what is left after
	// the op: nothing for the verified run, the new rows against blanks.
	blank := blankScreenRow(next.Width)
	saved := 0
	for y := op.Top; y < op.Bottom; y++ {
		saved += changedSpan(prev.rowForRead(y), next.rowForRead(y), next.Width)
		if y >= op.Bottom-n {
			saved -= changedSpan(blank, next.rowForRead(y), next.Width)
		}
	}
	if saved < scrollMinSavedCells {
		return scrollOp{}, false
	}
	return op, true
}

// applyScrollOps returns g as the outer terminal shows it after ops: each
// band's rows move up and its vacated rows are blank, with the default style.
// The result shares row storage with g and must only be read.
func applyScrollOps(g *ScreenGrid, ops []scrollOp) *ScreenGrid {
	if g == nil || len(ops) == 0 {
		return g
	}
	rows := make([][]ScreenCell, g.Height)
	for y := range rows {
		rows[y] = g.rowForRead(y)
	}
	blank := blankScreenRow(g.Width)
	for _, op := range ops {
		for y := op.Top; y < op.Bottom; y++ {
			if y+op.N < op.Bottom {
				rows[y] = rows[y+op.N]
			} else {
				rows[y] = blank
			}
		}
	}
	return &ScreenGrid{Width: g.Width, Height: g.Height, Debug: g.Debug, rows: rows}
}

func blankScreenRow(width int) []ScreenCell {
	row := make([]ScreenCell, width)
	for i := range row {
		blankScreenCell(&row[i])
	}
	return row
}

func sameRowCells(a, b []ScreenCell, width int) bool {
	return changedSpan(a, b, width) == 0
}

// changedSpan is how many cells DiffGrid emits for a row: from its first
// changed cell to its last.
func changedSpan(prev, next []ScreenCell, width int) int {
	if sameScreenCellRow(prev, next, width) {
		return 0
	}
	first, last := -1, -1
	for x := 0; x < width; x++ {
		if !screenCellFromRow(next, x).Equal(screenCellFromRow(prev, x)) {
			if first < 0 {
				first = x
			}
			last = x
		}
	}
	if first < 0 {
		return 0
	}
	return last - first + 1
}
