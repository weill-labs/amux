package vt

import (
	"encoding/binary"
	"errors"
	"fmt"
	"image/color"
	"slices"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// The scrollback binary format, written by AppendBinary and read by
// SeedBinary, carries the rows a buffer keeps with their styles,
// hyperlinks and soft wraps, so that history survives a hot reload and
// still rewraps afterwards:
//
//	"AMXH" version
//	uvarint width
//	uvarint n, then n graphemes      (table entries 1..n)
//	uvarint n, then n styles
//	uvarint n, then n hyperlinks
//	uvarint lines, then per line: flags byte, uvarint cells, cells
//
// Cells are packed as in memory, as uvarints; their table indexes refer to
// the tables above. A newer format gets a new version byte.
const (
	scrollbackFormatMagic   = "AMXH"
	scrollbackFormatVersion = 1

	seedLineOpen = 1 << 0
)

// AppendBinary appends the rows the buffer keeps, in the scrollback binary
// format, to dst.
func (s *Scrollback) AppendBinary(dst []byte) []byte {
	dst = append(dst, scrollbackFormatMagic...)
	dst = append(dst, scrollbackFormatVersion)
	if s == nil {
		return append(dst, 0, 0, 0, 0, 0)
	}
	dst = binary.AppendUvarint(dst, uint64(max(s.width, 0)))
	dst = appendTable(dst, s.tables.strs, func(dst []byte, v string) []byte { return appendSeedString(dst, v) })
	dst = appendTable(dst, s.tables.styles, appendSeedStyle)
	dst = appendTable(dst, s.tables.links, func(dst []byte, l uv.Link) []byte {
		return appendSeedString(appendSeedString(dst, l.URL), l.Params)
	})
	lines := s.keptLines()
	cells := 0
	for _, ln := range lines {
		cells += len(ln.cells)
	}
	// Most cells take 4 bytes: an ASCII byte and its width.
	dst = slices.Grow(dst, 4*cells+3*len(lines))
	dst = binary.AppendUvarint(dst, uint64(len(lines)))
	for _, ln := range lines {
		var flags byte
		if ln.open {
			flags |= seedLineOpen
		}
		dst = append(dst, flags)
		dst = binary.AppendUvarint(dst, uint64(len(ln.cells)))
		for _, v := range ln.cells {
			dst = binary.AppendUvarint(dst, v)
		}
	}
	return dst
}

// keptLine is a logical line's packed cells, from the first kept row on.
type keptLine struct {
	cells []uint64
	open  bool
}

// keptLines returns the logical lines holding the rows the buffer keeps.
// The oldest is cut at the cell its first kept row starts at.
func (s *Scrollback) keptLines() []keptLine {
	if s.Len() == 0 {
		return nil
	}
	pg0, li0, r0, _ := s.locateIndex(0)
	var lines []keptLine
	for p, pg := range s.pages {
		start := 0
		if p == 0 {
			start = li0
		}
		for i := start; i < len(pg.lines); i++ {
			ln := &pg.lines[i]
			from := int(ln.start)
			if pg == pg0 && i == li0 {
				from, _ = ln.rowCells(pg, r0, s.width)
			}
			lines = append(lines, keptLine{cells: pg.cells[from : ln.start+ln.n], open: ln.open})
		}
	}
	return lines
}

func appendTable[T any](dst []byte, table []T, appendEntry func([]byte, T) []byte) []byte {
	if len(table) <= 1 {
		return binary.AppendUvarint(dst, 0)
	}
	dst = binary.AppendUvarint(dst, uint64(len(table)-1))
	for _, v := range table[1:] {
		dst = appendEntry(dst, v)
	}
	return dst
}

func appendSeedString(dst []byte, s string) []byte {
	dst = binary.AppendUvarint(dst, uint64(len(s)))
	return append(dst, s...)
}

func appendSeedStyle(dst []byte, st uv.Style) []byte {
	dst = appendSeedColor(dst, st.Fg)
	dst = appendSeedColor(dst, st.Bg)
	dst = appendSeedColor(dst, st.UnderlineColor)
	return append(dst, byte(st.Underline), st.Attrs)
}

// Color encodings.
const (
	seedColorNil = iota
	seedColorBasic
	seedColorIndexed
	seedColorRGBA
	seedColorRGB
	seedColorRGBA64
)

func appendSeedColor(dst []byte, c color.Color) []byte {
	switch v := c.(type) {
	case nil:
		return append(dst, seedColorNil)
	case ansi.BasicColor:
		return append(dst, seedColorBasic, byte(v))
	case ansi.IndexedColor:
		return append(dst, seedColorIndexed, byte(v))
	case color.RGBA:
		return append(dst, seedColorRGBA, v.R, v.G, v.B, v.A)
	case ansi.RGBColor:
		return append(dst, seedColorRGB, v.R, v.G, v.B)
	default:
		r, g, b, a := v.RGBA()
		dst = append(dst, seedColorRGBA64)
		for _, x := range [4]uint32{r, g, b, a} {
			dst = binary.BigEndian.AppendUint16(dst, uint16(x))
		}
		return dst
	}
}

var errSeedTruncated = errors.New("scrollback data truncated")

// seedReader reads the scrollback binary format.
type seedReader struct {
	data []byte
	err  error
}

func (r *seedReader) uvarint() uint64 {
	if r.err != nil {
		return 0
	}
	v, n := binary.Uvarint(r.data)
	if n <= 0 {
		r.err = errSeedTruncated
		return 0
	}
	r.data = r.data[n:]
	return v
}

// count reads a count of items each at least min bytes long, refusing one
// the remaining data cannot hold.
func (r *seedReader) count(minBytes int) int {
	n := r.uvarint()
	if r.err == nil && n > uint64(len(r.data)/max(minBytes, 1)) {
		r.err = fmt.Errorf("scrollback data: count %d too large", n)
		return 0
	}
	return int(n)
}

func (r *seedReader) bytes(n int) []byte {
	if r.err != nil {
		return nil
	}
	if n > len(r.data) {
		r.err = errSeedTruncated
		return nil
	}
	b := r.data[:n]
	r.data = r.data[n:]
	return b
}

func (r *seedReader) byte() byte {
	b := r.bytes(1)
	if b == nil {
		return 0
	}
	return b[0]
}

func (r *seedReader) string() string {
	return string(r.bytes(r.count(1)))
}

func (r *seedReader) color() color.Color {
	switch kind := r.byte(); kind {
	case seedColorNil:
		return nil
	case seedColorBasic:
		return ansi.BasicColor(r.byte())
	case seedColorIndexed:
		return ansi.IndexedColor(r.byte())
	case seedColorRGBA:
		b := r.bytes(4)
		if b == nil {
			return nil
		}
		return color.RGBA{R: b[0], G: b[1], B: b[2], A: b[3]}
	case seedColorRGB:
		b := r.bytes(3)
		if b == nil {
			return nil
		}
		return ansi.RGBColor{R: b[0], G: b[1], B: b[2]}
	case seedColorRGBA64:
		b := r.bytes(8)
		if b == nil {
			return nil
		}
		return color.RGBA64{
			R: binary.BigEndian.Uint16(b[0:]), G: binary.BigEndian.Uint16(b[2:]),
			B: binary.BigEndian.Uint16(b[4:]), A: binary.BigEndian.Uint16(b[6:]),
		}
	default:
		if r.err == nil {
			r.err = fmt.Errorf("scrollback data: unknown color encoding %d", kind)
		}
		return nil
	}
}

// decodeScrollback reads the scrollback binary format into a buffer of its
// own, holding the tables the cells refer to.
func decodeScrollback(data []byte) (*Scrollback, error) {
	if len(data) < len(scrollbackFormatMagic)+1 || string(data[:len(scrollbackFormatMagic)]) != scrollbackFormatMagic {
		return nil, errors.New("not scrollback data")
	}
	if v := data[len(scrollbackFormatMagic)]; v != scrollbackFormatVersion {
		return nil, fmt.Errorf("scrollback data version %d, want %d", v, scrollbackFormatVersion)
	}
	r := &seedReader{data: data[len(scrollbackFormatMagic)+1:]}
	src := &Scrollback{}
	src.width = int(r.uvarint())
	src.tables.strs = append(src.tables.strs, "")
	for range r.count(1) {
		src.tables.strs = append(src.tables.strs, r.string())
	}
	src.tables.styles = append(src.tables.styles, uv.Style{})
	for range r.count(5) {
		st := uv.Style{Fg: r.color(), Bg: r.color(), UnderlineColor: r.color()}
		st.Underline = uv.Underline(r.byte())
		st.Attrs = r.byte()
		src.tables.styles = append(src.tables.styles, st)
	}
	src.tables.links = append(src.tables.links, uv.Link{})
	for range r.count(2) {
		src.tables.links = append(src.tables.links, uv.Link{URL: r.string(), Params: r.string()})
	}
	if src.width <= 0 {
		src.width = 1
	}
	var cells []uint64
	for range r.count(2) {
		flags := r.byte()
		cells = cells[:0]
		for range r.count(1) {
			cells = append(cells, r.uvarint())
		}
		if r.err != nil {
			return nil, r.err
		}
		src.appendPackedLine(cells, flags&seedLineOpen != 0, &src.tables)
	}
	if r.err != nil {
		return nil, r.err
	}
	return src, nil
}

// SeedBinary puts the rows of data, in the scrollback binary format, before
// the rows the buffer holds, rewrapped at its width. The limits then apply.
func (s *Scrollback) SeedBinary(data []byte) error {
	if s == nil {
		return nil
	}
	src, err := decodeScrollback(data)
	if err != nil {
		return err
	}
	s.insert(src, true)
	return nil
}

// SeedText puts plain-text lines, each ending with a hard line break,
// before the rows the buffer holds, as history saved by older builds is.
func (s *Scrollback) SeedText(lines []string) {
	if s == nil || len(lines) == 0 {
		return
	}
	src := &Scrollback{width: max(s.width, 1)}
	for _, text := range lines {
		var cells []uint64
		for len(text) > 0 {
			g, w := ansi.FirstGraphemeCluster(text, ansi.GraphemeWidth)
			text = text[len(g):]
			if w <= 0 {
				continue
			}
			cells = append(cells, src.tables.pack(&uv.Cell{Content: g, Width: w}))
		}
		// Trailing blanks are trimmed, as for any row ending its line.
		for len(cells) > 0 && cells[len(cells)-1] == uint64(' ')|1<<cellWidthShift {
			cells = cells[:len(cells)-1]
		}
		src.appendPackedLine(cells, false, &src.tables)
	}
	s.insert(src, true)
}

// AppendRows puts rows after the rows the buffer holds, rewrapped at its
// width; wrapped[i] reports that row i soft-wraps onto the next. The
// rows' width is the widest row's; the limits then apply.
func (s *Scrollback) AppendRows(rows []uv.Line, wrapped []bool) {
	if s == nil || len(rows) == 0 {
		return
	}
	src := &Scrollback{}
	for _, row := range rows {
		src.width = max(src.width, len(row))
	}
	src.width = max(src.width, 1)
	for i, row := range rows {
		src.appendRow(row, src.width, i < len(wrapped) && wrapped[i])
	}
	s.insert(src, false)
}

// insert puts src's rows before the buffer's own (front) or after them,
// repacking their cells into the buffer's tables. src's newest line ends
// there: what follows it was not printed after it.
func (s *Scrollback) insert(src *Scrollback, front bool) {
	if src.Len() == 0 {
		return
	}
	if s.width <= 0 {
		s.width = src.width
	}
	{
		last := src.pages[len(src.pages)-1]
		last.lines[len(last.lines)-1].open = false
	}
	if s.Len() == 0 {
		// Nothing to put the rows before: take src's pages as they are.
		s.adopt(src)
		return
	}
	seeded := src.keptLines()
	// The kept lines still point into the old pages, which reset drops.
	own, ownTables := s.keptLines(), s.tables
	maxLines, maxBytes, width := s.maxLines, s.maxBytes, s.width
	s.reset()
	s.maxLines, s.maxBytes, s.width = maxLines, maxBytes, width
	appendLines := func(lines []keptLine, tables *histTables) {
		for _, ln := range lines {
			s.appendPackedLine(ln.cells, ln.open, tables)
		}
	}
	if front {
		appendLines(seeded, &src.tables)
		appendLines(own, &ownTables)
	} else {
		if len(own) > 0 {
			own[len(own)-1].open = false
		}
		appendLines(own, &ownTables)
		appendLines(seeded, &src.tables)
	}
	s.enforceLimits()
}

// adopt makes src's rows and tables the buffer's own, rewrapped at the
// buffer's width and within its limits.
func (s *Scrollback) adopt(src *Scrollback) {
	width := s.width
	s.pages, s.pageAbs = src.pages, src.pageAbs
	s.firstRow, s.endRow = src.firstRow, src.endRow
	s.bytes, s.tables, s.tablesCompacted = src.bytes, src.tables, src.tablesCompacted
	s.width = src.width
	s.Reflow(width)
	s.enforceLimits()
}

// appendPackedLine appends a logical line of cells packed with from's
// tables, repacking them into the buffer's own when they differ.
func (s *Scrollback) appendPackedLine(cells []uint64, open bool, from *histTables) {
	pg := s.newPageIfFull(len(cells))
	ln := histLine{start: uint32(len(pg.cells)), open: open}
	for _, v := range cells {
		if from != &s.tables {
			c := from.unpack(v)
			if v&cellSpacerFlag != 0 {
				v = histSpacerCell
			} else {
				v = s.tables.pack(&c)
			}
		}
		pg.cells = append(pg.cells, v)
		ln.n++
		w := cellCols(v)
		ln.cols += uint32(w)
		if w > 1 {
			ln.wide = true
		}
	}
	ln.rows = uint32(ln.lineRows(pg, s.width))
	pg.lines = append(pg.lines, ln)
	pg.rowStart = append(pg.rowStart, pg.rowStart[len(pg.rowStart)-1]+int(ln.rows))
	s.bytes += histLineBytes
	s.endRow += int(ln.rows)
}

// newPageIfFull returns the newest page when it can hold n more cells, and
// a new page otherwise.
func (s *Scrollback) newPageIfFull(n int) *histPage {
	if k := len(s.pages); k > 0 && len(s.pages[k-1].cells)+n <= cap(s.pages[k-1].cells) {
		return s.pages[k-1]
	}
	return s.newPage(n)
}
