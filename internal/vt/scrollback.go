package vt

import (
	"sort"
	"strings"
	"unsafe"

	uv "github.com/charmbracelet/ultraviolet"
)

// DefaultScrollbackSize is the default maximum number of lines in the scrollback buffer.
const DefaultScrollbackSize = 10000

// Scrollback stores the lines scrolled off the top of the screen.
//
// Like Ghostty's PageList, it keeps history compact: each cell is packed
// into a uint64 (its grapheme, width, and indexes into shared style and
// hyperlink tables), cells live in fixed-size pages, and nothing in a page
// holds a pointer, so the garbage collector never scans history.
//
// Rows are grouped into logical lines: a soft-wrapped row (one whose text
// continues on the next row) is stored together with the rows it continues
// onto, and a line never spans two pages. Lines are cut into rows at the
// buffer's width. Rows pushed at that width come back exactly as they were
// pushed. Changing the width (Reflow) rewraps every line, as Ghostty
// rewraps scrollback on resize, at the cost of counting each line's rows.
//
// Index 0 is the oldest row.
type Scrollback struct {
	pages []*histPage
	// pageAbs[i] is the absolute row number of pages[i]'s first row. Row
	// numbers only grow: evicting old rows advances firstRow, and endRow is
	// one past the newest row.
	pageAbs  []int
	firstRow int
	endRow   int
	maxLines int
	// width is the width lines are cut into rows at.
	width int
	// maxBytes caps Bytes(); 0 means no cap. Like Ghostty's
	// scrollback-limit, it is enforced by dropping whole pages, oldest
	// first, and always keeps the newest page.
	maxBytes uint64
	// bytes is the memory held by pages and their line records.
	bytes int
	// tablesCompacted is tables.bytes after the last compaction; the tables
	// are compacted again once they double.
	tablesCompacted int
	// spare is the last page dropped, kept to hold new rows instead of
	// allocating a page (Ghostty reuses the pruned page the same way).
	spare *histPage

	tables histTables
}

// histLine is one logical line (or, when a line crosses a page boundary,
// one piece of it) inside a page.
type histLine struct {
	start uint32 // index of the first cell in page.cells
	n     uint32 // number of cells
	cols  uint32 // display columns the cells take
	rows  uint32 // rows the line takes at the buffer's width
	wide  bool   // holds a cell more than one column wide
	open  bool   // the last row soft-wraps onto the next row
}

type histPage struct {
	cells []uint64
	lines []histLine
	// rowStart[i] is the number of rows before lines[i] in this page;
	// rowStart[len(lines)] is the page's row count.
	rowStart []int
}

// histPageCells is the cell capacity of a page: 64 KiB of packed cells.
const histPageCells = 8192

// Packed cell layout.
const (
	cellContentMask = 1<<21 - 1 // ASCII byte, or index into tables.strs
	cellTableFlag   = 1 << 21   // content is a tables.strs index
	cellWidthShift  = 22        // 3 bits of display width
	cellWidthMask   = 7
	cellStyleShift  = 25 // 20 bits of tables.styles index
	cellStyleMask   = 1<<20 - 1
	cellLinkShift   = 45 // 16 bits of tables.links index
	cellLinkMask    = 1<<16 - 1
	cellSpacerFlag  = 1 << 61 // blank padding left by a wide cell that wrapped
)

// histSpacerCell is a one-column blank that pads a soft-wrapped row.
const histSpacerCell = cellSpacerFlag | 1<<cellWidthShift

// histTables holds the styles, hyperlinks, and multi-byte graphemes that
// packed cells refer to by index. Index 0 is the zero value.
type histTables struct {
	strs     []string
	strIdx   map[string]uint32
	styles   []uv.Style
	styleIdx map[uv.Style]uint32
	links    []uv.Link
	linkIdx  map[uv.Link]uint32

	lastStyle   uv.Style
	lastStyleID uint32
	bytes       int
}

// NewScrollback creates a new scrollback buffer with the given maximum number of lines.
func NewScrollback(maxLines int) *Scrollback {
	if maxLines <= 0 {
		maxLines = DefaultScrollbackSize
	}
	return &Scrollback{maxLines: maxLines}
}

func (t *histTables) reset() {
	*t = histTables{}
}

func (t *histTables) strID(s string) uint32 {
	if id, ok := t.strIdx[s]; ok {
		return id
	}
	if t.strIdx == nil {
		t.strIdx = make(map[string]uint32)
		t.strs = append(t.strs, "")
	}
	id := uint32(len(t.strs))
	if id > cellContentMask {
		return 0
	}
	t.strs = append(t.strs, s)
	t.strIdx[s] = id
	t.bytes += len(s) + int(unsafe.Sizeof(""))*2
	return id
}

func (t *histTables) styleID(st *uv.Style) uint32 {
	if styleWordsEqual(st, &uv.Style{}) {
		return 0
	}
	if t.lastStyleID != 0 && (styleWordsEqual(st, &t.lastStyle) || *st == t.lastStyle) {
		return t.lastStyleID
	}
	id, ok := t.styleIdx[*st]
	if !ok {
		if t.styleIdx == nil {
			t.styleIdx = make(map[uv.Style]uint32)
			t.styles = append(t.styles, uv.Style{})
		}
		id = uint32(len(t.styles))
		if id > cellStyleMask {
			return 0
		}
		t.styles = append(t.styles, *st)
		t.styleIdx[*st] = id
		t.bytes += int(unsafe.Sizeof(uv.Style{})) * 2
	}
	t.lastStyle, t.lastStyleID = *st, id
	return id
}

// styleWordsEqual reports whether two styles are identical word for word.
// Cells printed with the same pen share the very same color interface
// values, so this settles most comparisons without calling the colors'
// equality functions; a false result only means "compare properly".
func styleWordsEqual(a, b *uv.Style) bool {
	x := (*[6]uintptr)(unsafe.Pointer(&a.Fg))
	y := (*[6]uintptr)(unsafe.Pointer(&b.Fg))
	return x[0] == y[0] && x[1] == y[1] && x[2] == y[2] && x[3] == y[3] && x[4] == y[4] && x[5] == y[5] &&
		a.Underline == b.Underline && a.Attrs == b.Attrs
}

func (t *histTables) linkID(l *uv.Link) uint32 {
	if l.URL == "" && l.Params == "" {
		return 0
	}
	if id, ok := t.linkIdx[*l]; ok {
		return id
	}
	if t.linkIdx == nil {
		t.linkIdx = make(map[uv.Link]uint32)
		t.links = append(t.links, uv.Link{})
	}
	id := uint32(len(t.links))
	if id > cellLinkMask {
		return 0
	}
	t.links = append(t.links, *l)
	t.linkIdx[*l] = id
	t.bytes += (len(l.URL)+len(l.Params))*2 + int(unsafe.Sizeof(uv.Link{}))*2
	return id
}

func (t *histTables) pack(c *uv.Cell) uint64 {
	var v uint64
	switch {
	case c.Content == "":
	case len(c.Content) == 1 && c.Content[0] < 0x80:
		v = uint64(c.Content[0])
	default:
		v = uint64(t.strID(c.Content)) | cellTableFlag
	}
	w := c.Width
	if w < 0 {
		w = 0
	}
	v |= uint64(min(w, cellWidthMask)) << cellWidthShift
	v |= uint64(t.styleID(&c.Style)) << cellStyleShift
	v |= uint64(t.linkID(&c.Link)) << cellLinkShift
	return v
}

func (t *histTables) unpack(v uint64) uv.Cell {
	if v&cellSpacerFlag != 0 {
		return uv.EmptyCell
	}
	var c uv.Cell
	content := v & cellContentMask
	if v&cellTableFlag != 0 {
		if content < uint64(len(t.strs)) {
			c.Content = t.strs[content]
		}
	} else if content != 0 {
		c.Content = asciiStrings[content]
	}
	c.Width = int(v >> cellWidthShift & cellWidthMask)
	if id := v >> cellStyleShift & cellStyleMask; id != 0 && id < uint64(len(t.styles)) {
		c.Style = t.styles[id]
	}
	if id := v >> cellLinkShift & cellLinkMask; id != 0 && id < uint64(len(t.links)) {
		c.Link = t.links[id]
	}
	return c
}

func cellCols(v uint64) int {
	return max(int(v>>cellWidthShift&cellWidthMask), 1)
}

// Push adds a line to the scrollback buffer.
// If the buffer is full, the oldest line is removed.
//
// The line is copied, so the caller may reuse it.
func (s *Scrollback) Push(line uv.Line) {
	s.pushRow(line, len(line), false)
}

// PushWrapped is Push for a line whose text continues on the next line
// (a soft wrap), so that it can be rewrapped later.
func (s *Scrollback) PushWrapped(line uv.Line, wrapped bool) {
	s.pushRow(line, len(line), wrapped)
}

// pushRow pushes a row of the screen. Cells from column used on are known
// to be blank, which saves looking at them. wrapped reports a soft wrap
// into the next row.
//
// Trailing blank cells, styled or not, are trimmed from a row that ends its
// line (LAB-1803), but not from a soft-wrapped row: its blanks are part of
// the text that continues on the next row.
func (s *Scrollback) pushRow(line uv.Line, used int, wrapped bool) {
	if s == nil {
		return
	}
	width := len(line)
	n := len(line)
	if !wrapped {
		n = min(used, n)
		for n > 0 && isTrailingScrollbackBlank(&line[n-1]) {
			n--
		}
	}
	s.appendRow(line[:n], width, wrapped)
	s.enforceLimits()
}

// enforceLimits drops the oldest rows until the buffer is within its line
// and byte limits.
func (s *Scrollback) enforceLimits() {
	if over := s.Len() - s.maxLines; s.maxLines > 0 && over > 0 {
		s.evictRows(over)
	}
	if s.maxBytes == 0 {
		return
	}
	for len(s.pages) > 1 && s.Bytes() > s.maxBytes {
		s.firstRow = s.pageAbs[1]
		s.dropFirstPage()
	}
	if s.tables.bytes > max(2*s.tablesCompacted, histTablesCompactMin) {
		s.compactTables()
	}
}

// histTablesCompactMin is the table size below which the tables are never
// compacted.
const histTablesCompactMin = 64 << 10

// compactTables rebuilds the style, hyperlink, and grapheme tables from the
// cells still held, dropping the entries only evicted rows used.
func (s *Scrollback) compactTables() {
	old := s.tables
	s.tables = histTables{}
	for _, pg := range s.pages {
		for i, v := range pg.cells {
			if v&cellSpacerFlag != 0 {
				continue
			}
			c := old.unpack(v)
			pg.cells[i] = s.tables.pack(&c)
		}
	}
	s.tablesCompacted = s.tables.bytes
}

// appendRow stores one row, extending the newest line when the row before
// it soft-wrapped onto this one at the same width.
func (s *Scrollback) appendRow(cells uv.Line, width int, wrapped bool) {
	if width != s.width {
		// Rows are pushed at the screen's width, which the emulator
		// reflows the buffer to when it changes.
		s.Reflow(width)
	}
	count := len(cells)
	if wrapped {
		count = max(count, width)
	}
	pg, ln := s.pageForRow(count)
	if ln == nil {
		pg.lines = append(pg.lines, histLine{start: uint32(len(pg.cells))})
		pg.rowStart = append(pg.rowStart, pg.rowStart[len(pg.rowStart)-1])
		s.bytes += histLineBytes
		ln = &pg.lines[len(pg.lines)-1]
	}
	rowCols := 0
	for i := range cells {
		c := &cells[i]
		if c.Width == 0 && c.Content == "" {
			continue // the placeholder after a wide cell
		}
		v := s.tables.pack(c)
		pg.cells = append(pg.cells, v)
		ln.n++
		w := cellCols(v)
		rowCols += w
		if w > 1 {
			ln.wide = true
		}
	}
	// A soft-wrapped row must fill the width, so that cutting the line at
	// the width gives back the same rows.
	for wrapped && rowCols < width {
		pg.cells = append(pg.cells, histSpacerCell)
		ln.n++
		rowCols++
	}
	ln.cols += uint32(rowCols)
	// A row that ends its line may be shorter than the width; the row count
	// grows by one whatever its length.
	ln.rows++
	ln.open = wrapped
	pg.rowStart[len(pg.rowStart)-1]++
	s.endRow++
}

// pageForRow returns the page a row of n cells goes in, and the open line
// it continues, if any. When the newest page cannot hold the row, a new
// page is started, and an open line moves to it with the row, so that a
// line never spans two pages.
func (s *Scrollback) pageForRow(n int) (*histPage, *histLine) {
	k := len(s.pages)
	if k == 0 {
		return s.newPage(n), nil
	}
	pg := s.pages[k-1]
	var open *histLine
	if j := len(pg.lines); j > 0 && pg.lines[j-1].open {
		open = &pg.lines[j-1]
	}
	if len(pg.cells)+n <= cap(pg.cells) {
		return pg, open
	}
	if open == nil {
		return s.newPage(n), nil
	}

	// Move the open line to a new page with room for it to keep growing.
	j := len(pg.lines) - 1
	moved := *open
	lineCells := pg.cells[moved.start : moved.start+moved.n]
	lineAbs := s.pageAbs[k-1] + pg.rowStart[j]
	next := s.newPageAt(int(moved.n)+n+int(moved.n)/4, lineAbs)
	next.cells = append(next.cells, lineCells...)
	moved.start = 0
	next.lines = append(next.lines, moved)
	next.rowStart = append(next.rowStart, int(moved.rows))
	pg.cells = pg.cells[:open.start]
	pg.lines = pg.lines[:j]
	pg.rowStart = pg.rowStart[:j+1]
	if j == 0 {
		// The line was all the page held.
		s.bytes -= pageBaseBytes(pg)
		s.pages = append(s.pages[:k-1], s.pages[k:]...)
		s.pageAbs = append(s.pageAbs[:k-1], s.pageAbs[k:]...)
	}
	return next, &next.lines[0]
}

// newPage starts a page for at least n cells after the newest row.
func (s *Scrollback) newPage(n int) *histPage {
	if len(s.pages) == 0 {
		s.firstRow = s.endRow
	}
	return s.newPageAt(n, s.endRow)
}

// newPageAt appends a page for at least n cells whose first row is abs.
func (s *Scrollback) newPageAt(n, abs int) *histPage {
	pg := s.spare
	if pg != nil && cap(pg.cells) >= n {
		s.spare = nil
	} else {
		pg = &histPage{
			cells:    make([]uint64, 0, max(histPageCells, n)),
			rowStart: []int{0},
		}
	}
	s.bytes += pageBaseBytes(pg)
	s.pages = append(s.pages, pg)
	s.pageAbs = append(s.pageAbs, abs)
	return pg
}

// evictRows drops the n oldest rows, and the pages left with no rows.
func (s *Scrollback) evictRows(n int) {
	s.firstRow = min(s.firstRow+n, s.endRow)
	for len(s.pages) > 0 {
		pg := s.pages[0]
		if s.pageAbs[0]+pg.rowStart[len(pg.lines)] > s.firstRow {
			break
		}
		s.dropFirstPage()
	}
}

func (s *Scrollback) dropFirstPage() {
	s.bytes -= pageBaseBytes(s.pages[0]) + len(s.pages[0].lines)*histLineBytes
	if pg := s.pages[0]; cap(pg.cells) == histPageCells {
		pg.cells = pg.cells[:0]
		pg.lines = pg.lines[:0]
		pg.rowStart = pg.rowStart[:1]
		s.spare = pg
	}
	s.pages[0] = nil
	s.pages = s.pages[1:]
	s.pageAbs = s.pageAbs[1:]
	if len(s.pages) == 0 {
		s.reset()
	}
}

func (s *Scrollback) reset() {
	s.spare = nil
	s.bytes = 0
	s.tablesCompacted = 0
	s.pages = nil
	s.pageAbs = nil
	s.firstRow, s.endRow = 0, 0
	s.tables.reset()
}

// locate finds the line holding row index (0 is the oldest), and the row
// within that line.
func (s *Scrollback) locate(index int) (*histPage, *histLine, int, bool) {
	pg, li, r, ok := s.locateIndex(index)
	if !ok {
		return nil, nil, 0, false
	}
	return pg, &pg.lines[li], r, true
}

// locateIndex is locate returning the line's index in its page.
func (s *Scrollback) locateIndex(index int) (*histPage, int, int, bool) {
	if s == nil || index < 0 || index >= s.Len() {
		return nil, 0, 0, false
	}
	abs := s.firstRow + index
	p := sort.Search(len(s.pageAbs), func(i int) bool { return s.pageAbs[i] > abs }) - 1
	if p < 0 {
		return nil, 0, 0, false
	}
	pg := s.pages[p]
	local := abs - s.pageAbs[p]
	li := sort.Search(len(pg.lines), func(i int) bool { return pg.rowStart[i+1] > local })
	if li >= len(pg.lines) {
		return nil, 0, 0, false
	}
	return pg, li, local - pg.rowStart[li], true
}

// rowCells returns the range of cells in page.cells that make up row r of
// the line cut at width. A wide cell that does not fit at the end of a row
// starts the next one.
func (ln *histLine) rowCells(pg *histPage, r, width int) (from, to int) {
	width = max(width, 1)
	start, end := int(ln.start), int(ln.start+ln.n)
	if !ln.wide {
		from = min(start+r*width, end)
		return from, min(from+width, end)
	}
	col, row := 0, 0
	from = start
	for i := start; i < end; i++ {
		w := cellCols(pg.cells[i])
		if col > 0 && col+w > width {
			if row == r {
				return from, i
			}
			row++
			col = 0
			from = i
		}
		col += w
	}
	if row == r {
		return from, end
	}
	return end, end
}

// lineRows returns the rows the line takes cut at width.
func (ln *histLine) lineRows(pg *histPage, width int) int {
	width = max(width, 1)
	if !ln.wide {
		return max((int(ln.cols)+width-1)/width, 1)
	}
	rows, col := 1, 0
	for _, v := range pg.cells[ln.start : ln.start+ln.n] {
		w := cellCols(v)
		if col > 0 && col+w > width {
			rows++
			col = 0
		}
		col += w
	}
	return rows
}

// rowOfCell returns the row of the line, cut at width, that holds the
// line's i-th cell.
func (ln *histLine) rowOfCell(pg *histPage, i, width int) int {
	width = max(width, 1)
	if !ln.wide {
		return i / width
	}
	row, col := 0, 0
	for _, v := range pg.cells[ln.start : ln.start+uint32(i)+1] {
		w := cellCols(v)
		if col > 0 && col+w > width {
			row++
			col = 0
		}
		col += w
	}
	return row
}

// Width returns the width lines are cut into rows at.
func (s *Scrollback) Width() int {
	if s == nil {
		return 0
	}
	return s.width
}

// Reflow rewraps the buffer to a new width: every logical line is cut into
// rows at width, so soft-wrapped text joins up or wraps again and Len
// changes. The oldest row kept starts at the same cell as before. It costs
// a count per line, and a walk of the cells of lines holding wide cells;
// no cells move.
func (s *Scrollback) Reflow(width int) {
	if s == nil || width <= 0 || width == s.width {
		return
	}
	if s.Len() == 0 {
		s.width = width
		return
	}
	// Remember the cell the oldest row starts at; rows before it in the
	// first page were evicted.
	pg0, li0, r0, _ := s.locateIndex(0)
	ln0 := &pg0.lines[li0]
	from, _ := ln0.rowCells(pg0, r0, s.width)
	anchor := from - int(ln0.start)

	s.width = width
	abs := s.pageAbs[0]
	for p, pg := range s.pages {
		s.pageAbs[p] = abs
		row := 0
		for i := range pg.lines {
			ln := &pg.lines[i]
			pg.rowStart[i] = row
			ln.rows = uint32(ln.lineRows(pg, width))
			row += int(ln.rows)
		}
		pg.rowStart[len(pg.lines)] = row
		abs += row
	}
	s.endRow = abs
	s.firstRow = s.pageAbs[0] + pg0.rowStart[li0] + min(ln0.rowOfCell(pg0, anchor, width), int(ln0.rows)-1)
	if anchor >= int(ln0.n) {
		s.firstRow = s.pageAbs[0] + pg0.rowStart[li0]
	}
	s.enforceLimits()
}

// NewestLineRows returns how many of the newest rows belong to the newest
// logical line.
func (s *Scrollback) NewestLineRows() int {
	if s == nil || s.Len() == 0 {
		return 0
	}
	pg := s.pages[len(s.pages)-1]
	return min(int(pg.lines[len(pg.lines)-1].rows), s.Len())
}

// RowText returns the text of the row at the given index: what joining
// the content of Line's cells gives, without building the cells.
func (s *Scrollback) RowText(index int) string {
	if s == nil {
		return ""
	}
	pg, ln, r, ok := s.locate(index)
	if !ok {
		return ""
	}
	from, to := ln.rowCells(pg, r, s.width)
	var b strings.Builder
	b.Grow(to - from)
	for _, v := range pg.cells[from:to] {
		content := v & cellContentMask
		switch {
		case v&cellSpacerFlag != 0:
			b.WriteString(uv.EmptyCell.Content)
		case v&cellTableFlag != 0:
			if content < uint64(len(s.tables.strs)) {
				b.WriteString(s.tables.strs[content])
			}
		case content != 0:
			b.WriteByte(byte(content))
		}
	}
	return b.String()
}

// Line returns the line at the given index.
// Index 0 is the oldest line, Len()-1 is the most recent.
// Returns nil if index is out of bounds.
//
// The returned line is a copy the caller owns.
func (s *Scrollback) Line(index int) uv.Line {
	pg, ln, r, ok := s.locate(index)
	if !ok {
		return nil
	}
	from, to := ln.rowCells(pg, r, s.width)
	cols := 0
	for _, v := range pg.cells[from:to] {
		cols += cellCols(v)
	}
	line := make(uv.Line, 0, cols)
	for _, v := range pg.cells[from:to] {
		c := s.tables.unpack(v)
		line = append(line, c)
		for range c.Width - 1 {
			line = append(line, uv.Cell{})
		}
	}
	return line
}

// Wrapped reports whether the line at index (0 is the oldest) was
// soft-wrapped: its text continues on the next line, or on the screen's top
// row for the newest line.
func (s *Scrollback) Wrapped(index int) bool {
	_, ln, r, ok := s.locate(index)
	if !ok {
		return false
	}
	return r+1 < int(ln.rows) || ln.open
}

// Lines returns all lines in the scrollback buffer.
// Index 0 is the oldest line.
func (s *Scrollback) Lines() []uv.Line {
	if s == nil || s.Len() == 0 {
		return nil
	}
	lines := make([]uv.Line, s.Len())
	for i := range lines {
		lines[i] = s.Line(i)
	}
	return lines
}

// PushN adds n lines from the buffer starting at line y to the scrollback.
func (s *Scrollback) PushN(buf *uv.RenderBuffer, y, n int) {
	if s == nil || buf == nil || n <= 0 {
		return
	}

	for i := range min(n, buf.Height()-y) {
		if line := buf.Line(y + i); line != nil {
			s.pushRow(line, len(line), false)
		}
	}
}

// PopNewest removes the newest n lines (fewer if the buffer holds fewer)
// and returns them oldest first with their soft-wrap flags. The caller owns
// the returned lines.
func (s *Scrollback) PopNewest(n int) ([]uv.Line, []bool) {
	if s == nil || n <= 0 || s.Len() == 0 {
		return nil, nil
	}
	n = min(n, s.Len())
	lines := make([]uv.Line, n)
	wraps := make([]bool, n)
	for i := n - 1; i >= 0; i-- {
		last := s.Len() - 1
		lines[i] = s.Line(last)
		wraps[i] = s.Wrapped(last)
		s.dropNewestRow()
	}
	return lines, wraps
}

// dropNewestRow removes the newest row. The line it ended now soft-wraps
// onto the row that was removed.
func (s *Scrollback) dropNewestRow() {
	pg := s.pages[len(s.pages)-1]
	k := len(pg.lines) - 1
	ln := &pg.lines[k]
	from, _ := ln.rowCells(pg, int(ln.rows)-1, s.width)
	cut := from - int(ln.start)
	cols := uint32(0)
	for _, v := range pg.cells[ln.start : int(ln.start)+cut] {
		cols += uint32(cellCols(v))
	}
	pg.cells = pg.cells[:from]
	ln.n = uint32(cut)
	ln.cols = cols
	ln.rows--
	ln.open = true
	pg.rowStart[k+1]--
	if ln.rows == 0 {
		pg.lines = pg.lines[:k]
		pg.rowStart = pg.rowStart[:k+1]
		s.bytes -= histLineBytes
	}
	s.endRow--
	if len(pg.lines) == 0 || s.endRow <= s.pageAbs[len(s.pages)-1] {
		s.bytes -= pageBaseBytes(pg) + len(pg.lines)*histLineBytes
		s.pages[len(s.pages)-1] = nil
		s.pages = s.pages[:len(s.pages)-1]
		s.pageAbs = s.pageAbs[:len(s.pageAbs)-1]
		if len(s.pages) == 0 {
			s.reset()
		}
	}
	if s.endRow < s.firstRow {
		s.firstRow = s.endRow
	}
}

// Len returns the number of lines in the scrollback buffer.
func (s *Scrollback) Len() int {
	if s == nil {
		return 0
	}
	return s.endRow - s.firstRow
}

// MaxLines returns the maximum number of lines the scrollback buffer can hold.
func (s *Scrollback) MaxLines() int {
	if s == nil {
		return 0
	}
	return s.maxLines
}

// SetMaxLines sets the maximum number of lines in the scrollback buffer.
// If the current number of lines exceeds the new maximum, oldest lines are removed.
func (s *Scrollback) SetMaxLines(maxLines int) {
	if s == nil || maxLines <= 0 {
		return
	}
	s.maxLines = maxLines
	s.enforceLimits()
}

// SetLimits sets both limits: at most maxLines rows (0 means no line
// limit) and at most maxBytes of memory (0 means no byte limit). The byte
// limit evicts whole pages, oldest first, and always keeps the newest page,
// so a limit smaller than a page keeps one page of history.
func (s *Scrollback) SetLimits(maxLines int, maxBytes uint64) {
	if s == nil {
		return
	}
	s.maxLines = max(maxLines, 0)
	s.maxBytes = maxBytes
	s.enforceLimits()
}

// MaxBytes returns the byte limit; 0 means none.
func (s *Scrollback) MaxBytes() uint64 {
	if s == nil {
		return 0
	}
	return s.maxBytes
}

// Clear removes all lines from the scrollback buffer.
func (s *Scrollback) Clear() {
	if s == nil {
		return
	}
	s.reset()
}

// CellAt returns the cell at the given position in the scrollback buffer.
// x is the column, y is the line index (0 = oldest).
// Returns nil if position is out of bounds.
func (s *Scrollback) CellAt(x, y int) *uv.Cell {
	c, ok := s.Cell(x, y)
	if !ok {
		return nil
	}
	return &c
}

// Cell returns the cell at column x of line y (0 = oldest) without copying
// the line. The column after a wide cell holds a zero placeholder cell, as
// on the screen. ok is false past the end of the line.
func (s *Scrollback) Cell(x, y int) (uv.Cell, bool) {
	pg, ln, r, ok := s.locate(y)
	if !ok || x < 0 {
		return uv.Cell{}, false
	}
	from, to := ln.rowCells(pg, r, s.width)
	if !ln.wide {
		if from+x >= to {
			return uv.Cell{}, false
		}
		return s.tables.unpack(pg.cells[from+x]), true
	}
	col := 0
	for _, v := range pg.cells[from:to] {
		w := cellCols(v)
		if x < col+w {
			if x == col {
				return s.tables.unpack(v), true
			}
			return uv.Cell{}, true
		}
		col += w
	}
	return uv.Cell{}, false
}

// Bytes returns the memory the scrollback buffer holds: its pages of packed
// cells and line records, and the shared style, hyperlink, and grapheme
// tables.
func (s *Scrollback) Bytes() uint64 {
	if s == nil {
		return 0
	}
	return uint64(s.bytes + s.tables.bytes + len(s.pages)*histPageRefBytes)
}

// Memory accounting sizes.
const (
	// histLineBytes is a line record and its rowStart entry.
	histLineBytes = int(unsafe.Sizeof(histLine{}) + unsafe.Sizeof(0))
	// histPageRefBytes is a page's entries in pages and pageAbs.
	histPageRefBytes = int(unsafe.Sizeof((*histPage)(nil)) + unsafe.Sizeof(0))
)

func pageBaseBytes(pg *histPage) int {
	return cap(pg.cells)*8 + int(unsafe.Sizeof(histPage{}))
}

// isBlank reports whether c is a zero cell or equal to [uv.EmptyCell]. It is
// the same as checking c.IsZero() || c.Equal(&uv.EmptyCell), without
// comparing colors.
func isBlank(c *uv.Cell) bool {
	switch c.Width {
	case 1:
		if len(c.Content) != 1 || c.Content[0] != ' ' {
			return false
		}
	case 0:
		if len(c.Content) != 0 {
			return false
		}
	default:
		return false
	}
	return c.Style.Fg == nil && c.Style.Bg == nil && c.Style.UnderlineColor == nil &&
		c.Style.Attrs == 0 && c.Style.Underline == uv.UnderlineNone &&
		len(c.Link.URL) == 0 && len(c.Link.Params) == 0
}

// isTrailingScrollbackBlank reports whether c can be trimmed from the end of
// a line pushed into scrollback: an empty cell or a space, whatever its style
// (LAB-1803). Zero-width placeholders of wide characters are kept.
func isTrailingScrollbackBlank(cell *uv.Cell) bool {
	if cell == nil {
		return true
	}
	if cell.Width == 0 {
		return cell.IsZero()
	}
	return cell.Content == "" || cell.Content == " "
}
