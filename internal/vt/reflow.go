package vt

import uv "github.com/charmbracelet/ultraviolet"

type reflowLine struct {
	cells []uv.Cell
}

type reflowPosition struct {
	logical int
	offset  int
}

// reflowWidth changes the main screen's width and rewraps it together with
// its scrollback, as Ghostty's PageList.resizeCols does:
//
//   - A history line that soft-wraps onto the top row is taken back out of
//     scrollback and rewrapped with the screen.
//   - Scrollback is rewrapped at the new width (Scrollback.Reflow).
//   - The screen's lines are rewrapped. When they take more rows than the
//     screen has, the rows above the cursor's window go into scrollback;
//     when they take fewer, rows come back out of scrollback to fill the
//     top, so the screen stays the newest rows of the whole history.
//
// Styles and hyperlinks move with their cells, and a wide cell that does
// not fit at the end of a row moves whole to the next row.
func (s *Screen) reflowWidth(width int, cursorPhantom bool) {
	oldWidth, height := s.buf.Width(), s.buf.Height()
	if width == oldWidth {
		return
	}
	if oldWidth <= 0 || height <= 0 || width <= 0 {
		s.resizePlain(width, height)
		return
	}
	s.ensureLineWraps(height)
	lines := s.buf.Lines[:height]
	continues := s.wrapped[:height]
	cur, saved := s.cur.Position, s.saved.Position
	sb := s.scrollback

	if sb != nil && sb.Len() > 0 && sb.Wrapped(sb.Len()-1) {
		k := sb.NewestLineRows()
		popped, _ := sb.PopNewest(k)
		joined := make([]uv.Line, 0, len(popped)+height)
		joinedContinues := make([]bool, 0, len(popped)+height)
		for i, row := range popped {
			joined = append(joined, padReflowLine(row, oldWidth))
			joinedContinues = append(joinedContinues, i > 0)
		}
		joined = append(joined, lines...)
		joinedContinues = append(joinedContinues, true)
		joinedContinues = append(joinedContinues, continues[1:]...)
		lines, continues = joined, joinedContinues
		cur.Y += len(popped)
		saved.Y += len(popped)
		s.scrollbackPopped(len(popped))
	}

	logical, cursorPos, savedPos := captureReflowRows(lines, continues, oldWidth, cur, saved, cursorPhantom)
	rows, lineWraps, cursor, savedCursor := wrapReflowState(logical, width, cursorPos, savedPos)
	if sb != nil {
		reflowed := sb.Len() > 0
		sb.Reflow(width)
		if reflowed && s.cb != nil && s.cb.ScrollbackReflow != nil {
			s.cb.ScrollbackReflow()
		}
	}

	start := 0
	var pulled []uv.Line
	var pulledWraps []bool
	switch {
	case len(rows) > height:
		start = reflowVisibleStart(len(rows), height, cursor.Y)
		s.pushReflowScrollback(rows[:start], lineWraps, width)
	case len(rows) < height && sb != nil:
		pulled, pulledWraps = sb.PopNewest(height - len(rows))
		s.scrollbackPopped(len(pulled))
	}

	// nextContinues[y] marks row y as the continuation of row y-1, while
	// scrollback flags a row that continues onto the next one.
	next := uv.NewRenderBuffer(width, height)
	nextContinues := make([]bool, height)
	y := 0
	for i, row := range pulled {
		copy(next.Lines[y], row)
		if i > 0 {
			nextContinues[y] = pulledWraps[i-1]
		}
		y++
	}
	for j := start; j < len(rows) && y < height; j++ {
		copy(next.Lines[y], rows[j])
		switch {
		case j > start:
			nextContinues[y] = lineWraps[j]
		case len(pulled) > 0:
			nextContinues[y] = pulledWraps[len(pulled)-1]
		}
		y++
	}
	nextContinues[0] = false

	s.buf = next
	s.wrapped = nextContinues
	s.resetUsed()
	s.scroll = s.buf.Bounds()
	shift := len(pulled) - start
	cursor.Y += shift
	savedCursor.Y += shift
	s.cur.X, s.cur.Y = clampReflowCursor(cursor, width, height)
	s.saved.X, s.saved.Y = clampReflowCursor(savedCursor, width, height)
	s.buf.Touched = nil
}

// scrollbackPopped reports rows taken back out of scrollback.
func (s *Screen) scrollbackPopped(n int) {
	if n > 0 && s.cb != nil && s.cb.ScrollbackPop != nil {
		s.cb.ScrollbackPop(n)
	}
}

// resizeRows changes the screen's height without rewrapping, as Ghostty
// does (PageList.resizeWithoutReflow):
//
//   - Shrinking first drops rows below the cursor that hold no text, then
//     moves rows off the top into scrollback, so the cursor line and the
//     output above it stay visible.
//   - Growing pulls rows back out of scrollback when the cursor is on the
//     bottom row, and otherwise adds blank rows at the bottom.
//
// A screen without scrollback (the alternate screen) drops the rows it
// would have moved into history and has none to pull back.
func (s *Screen) resizeRows(height int) {
	if s.buf == nil || height <= 0 {
		return
	}
	oldHeight := s.buf.Height()
	if height == oldHeight {
		return
	}
	width := s.buf.Width()
	s.ensureLineWraps(oldHeight)
	lines := s.buf.Lines
	wrapped := s.wrapped[:oldHeight]

	if height < oldHeight {
		excess := oldHeight - height
		bottom := oldHeight
		for excess > 0 && bottom-1 > s.cur.Y && bottom-1 > s.saved.Y && lineHasNoText(lines[bottom-1]) {
			bottom--
			excess--
		}
		if excess > 0 && s.scrollback != nil {
			for y := range excess {
				s.scrollback.PushWrapped(lines[y], wrapped[y+1])
			}
			if s.cb != nil && s.cb.ScrollbackPush != nil {
				s.cb.ScrollbackPush(excess, width)
			}
		}
		s.buf.Lines = append([]uv.Line(nil), lines[excess:bottom]...)
		s.wrapped = append([]bool(nil), wrapped[excess:bottom]...)
		s.cur.Y = max(s.cur.Y-excess, 0)
		s.saved.Y = max(s.saved.Y-excess, 0)
	} else {
		add := height - oldHeight
		var pulled []uv.Line
		var pulledWraps []bool
		if s.scrollback != nil && s.cur.Y >= oldHeight-1 {
			pulled, pulledWraps = s.scrollback.PopNewest(add)
		}
		next := make([]uv.Line, 0, height)
		for _, line := range pulled {
			next = append(next, padReflowLine(line, width))
		}
		next = append(next, lines...)
		for len(next) < height {
			next = append(next, blankReflowLine(width))
		}
		// wrapped[y] marks row y as the continuation of row y-1, while
		// scrollback flags a line that continues onto the next one.
		nextWrapped := make([]bool, len(pulled)+1, height+1)
		for i, w := range pulledWraps {
			nextWrapped[i+1] = w
		}
		if len(wrapped) > 1 {
			nextWrapped = append(nextWrapped, wrapped[1:]...)
		}
		nextWrapped = append(nextWrapped, make([]bool, height-len(nextWrapped))...)
		s.buf.Lines = next
		s.wrapped = nextWrapped
		s.cur.Y += len(pulled)
		s.saved.Y += len(pulled)
		if len(pulled) > 0 && s.cb != nil && s.cb.ScrollbackPop != nil {
			s.cb.ScrollbackPop(len(pulled))
		}
	}
	if len(s.wrapped) > 0 {
		s.wrapped[0] = false
	}
	s.clampCursors(width, height)
	s.buf.Touched = nil
	s.resetUsed()
	s.scroll = s.buf.Bounds()
}

// lineHasNoText reports whether a row holds no characters, whatever the
// style of its blank cells.
func lineHasNoText(line uv.Line) bool {
	for i := range line {
		if c := line[i].Content; c != "" && c != " " {
			return false
		}
	}
	return true
}

// padReflowLine returns a copy of line exactly width cells wide, filling
// with empty cells. Scrollback rows are stored without trailing blanks.
func padReflowLine(line uv.Line, width int) uv.Line {
	out := blankReflowLine(width)
	copy(out, line)
	return out
}

func blankReflowLine(width int) uv.Line {
	line := make(uv.Line, width)
	for i := range line {
		line[i] = uv.EmptyCell
	}
	return line
}

func (s *Screen) resizePlain(width, height int) {
	s.buf.Resize(width, height)
	s.resizeLineWraps(height)
	s.clampCursors(width, height)
	s.buf.Touched = nil
	s.resetUsed()
	s.scroll = s.buf.Bounds()
}

// captureReflowRows joins rows into logical lines. continues[y] marks row y
// as the continuation of row y-1. Blank cells at the end of a line are
// dropped, except up to the cursors and to the end of a soft-wrapped row.
func captureReflowRows(lines []uv.Line, continues []bool, width int, cur, saved uv.Position, cursorPhantom bool) ([]reflowLine, reflowPosition, reflowPosition) {
	height := len(lines)
	logical := make([]reflowLine, 0, height)
	rowLogical := make([]int, height)
	rowBase := make([]int, height)
	curRow := clampRow(cur.Y, height)
	savedRow := clampRow(saved.Y, height)
	continued := func(y int) bool { return y > 0 && y < len(continues) && continues[y] }

	for y := 0; y < height; y++ {
		preserveCols := make([]int, 0, 2)
		if y == curRow {
			col := cur.X
			if cursorPhantom {
				col = width
			}
			preserveCols = append(preserveCols, col)
		}
		if y == savedRow {
			preserveCols = append(preserveCols, saved.X)
		}
		if y+1 < height && continued(y+1) {
			preserveCols = append(preserveCols, width-1)
		}

		cells := captureReflowCells(lines[y], width, preserveCols...)
		if y == 0 || !continued(y) {
			logical = append(logical, reflowLine{cells: cells})
			rowLogical[y] = len(logical) - 1
			rowBase[y] = 0
			continue
		}

		rowLogical[y] = rowLogical[y-1]
		rowBase[y] = rowBase[y-1] + width
		logical[rowLogical[y]].cells = append(logical[rowLogical[y]].cells, cells...)
	}

	cursorCol := cur.X
	if cursorPhantom {
		cursorCol = width
	}
	return logical,
		reflowPosition{logical: rowLogical[curRow], offset: rowBase[curRow] + max(cursorCol, 0)},
		reflowPosition{logical: rowLogical[savedRow], offset: rowBase[savedRow] + max(saved.X, 0)}
}

func wrapReflowState(logical []reflowLine, width int, cursorPos, savedPos reflowPosition) ([]uv.Line, []bool, uv.Position, uv.Position) {
	if width <= 0 {
		width = 1
	}

	wrappedCounts := make([]int, len(logical))
	rows := make([]uv.Line, 0, len(logical))
	lineWraps := make([]bool, 0, len(logical))
	for i, line := range logical {
		wrappedLine := wrapReflowLine(line.cells, width)
		wrappedCounts[i] = len(wrappedLine)
		for j, row := range wrappedLine {
			rows = append(rows, row)
			lineWraps = append(lineWraps, j > 0)
		}
	}

	cursor := reflowWrappedPosition(wrappedCounts, cursorPos, width)
	saved := reflowWrappedPosition(wrappedCounts, savedPos, width)
	return rows, lineWraps, cursor, saved
}

func reflowVisibleStart(rowCount, height, cursorY int) int {
	if height <= 0 || rowCount <= height {
		return 0
	}
	start := cursorY - height + 1
	if start < 0 {
		return 0
	}
	return min(start, rowCount-height)
}

// pushReflowScrollback pushes rewrapped rows into scrollback. lineWraps
// marks rows that continue the previous row, as wrapReflowState returns it.
func (s *Screen) pushReflowScrollback(rows []uv.Line, lineWraps []bool, width int) {
	if len(rows) == 0 || s.scrollback == nil {
		return
	}
	for i, row := range rows {
		s.scrollback.PushWrapped(row, i+1 < len(lineWraps) && lineWraps[i+1])
	}
	if s.cb != nil && s.cb.ScrollbackPush != nil {
		s.cb.ScrollbackPush(len(rows), width)
	}
}

func reflowWrappedPosition(wrappedCounts []int, pos reflowPosition, width int) uv.Position {
	if len(wrappedCounts) == 0 {
		return uv.Pos(0, 0)
	}

	row := 0
	if pos.logical < 0 {
		pos.logical = 0
	}
	if pos.logical >= len(wrappedCounts) {
		pos.logical = len(wrappedCounts) - 1
	}
	for i := 0; i < pos.logical; i++ {
		row += wrappedCounts[i]
	}
	if pos.offset < 0 {
		pos.offset = 0
	}
	return uv.Pos(pos.offset%width, row+pos.offset/width)
}

func captureReflowCells(line uv.Line, width int, preserveCols ...int) []uv.Cell {
	if width <= 0 {
		return nil
	}

	limit := reflowLineEnd(line, width, preserveCols...)
	if limit == 0 {
		return nil
	}

	cells := make([]uv.Cell, 0, limit)
	col := 0
	for col < limit {
		cell := line.At(col)
		if cell == nil || cell.Width == 0 {
			col++
			continue
		}
		cells = append(cells, *cell)
		col += max(cell.Width, 1)
	}
	return cells
}

func reflowLineEnd(line uv.Line, width int, preserveCols ...int) int {
	end := 0
	col := 0
	for col < width {
		cell := line.At(col)
		if cell == nil {
			col++
			continue
		}
		if cell.Width == 0 {
			col++
			continue
		}
		cellWidth := max(cell.Width, 1)
		if reflowCellHasContent(cell) {
			end = max(end, col+cellWidth)
		}
		col += cellWidth
	}
	for _, preserve := range preserveCols {
		if preserve < 0 {
			continue
		}
		end = max(end, min(preserve+1, width))
	}
	return end
}

func reflowCellHasContent(cell *uv.Cell) bool {
	return cell != nil && !cell.IsZero() && !cell.Equal(&uv.EmptyCell)
}

func wrapReflowLine(cells []uv.Cell, width int) []uv.Line {
	row := uv.NewLine(width)
	rows := make([]uv.Line, 0, 1)
	col := 0

	appendRow := func() {
		rows = append(rows, row)
		row = uv.NewLine(width)
		col = 0
	}

	if len(cells) == 0 {
		appendRow()
		return rows
	}

	for _, cell := range cells {
		cellWidth := max(cell.Width, 1)
		if col > 0 && col+cellWidth > width {
			appendRow()
		}
		row.Set(col, &cell)
		col += cellWidth
		if col >= width {
			appendRow()
		}
	}
	if col > 0 {
		appendRow()
	}
	return rows
}

func clampReflowCursor(pos uv.Position, width, height int) (int, int) {
	if width <= 0 {
		width = 1
	}
	if height <= 0 {
		height = 1
	}
	x := pos.X
	y := pos.Y
	if x < 0 {
		x = 0
	}
	if x >= width {
		x = width - 1
	}
	if y < 0 {
		y = 0
	}
	if y >= height {
		y = height - 1
	}
	return x, y
}

func (s *Screen) clampCursors(width, height int) {
	s.cur.X, s.cur.Y = clampReflowCursor(s.cur.Position, width, height)
	s.saved.X, s.saved.Y = clampReflowCursor(s.saved.Position, width, height)
}

func clampRow(row, height int) int {
	if row < 0 {
		return 0
	}
	if row >= height {
		return height - 1
	}
	return row
}
