package proto

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"fmt"
	"image/color"
	"io"
	"slices"
	"strings"
	"sync"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

const wireFormatPaneHistory byte = 0x02

// maxPaneHistoryLineCells bounds the number of cells decoded for a single
// styled-history line. Run-length encoding lets a run count legitimately
// exceed the payload byte size (a full-width colored bar compresses to a few
// bytes), so run lengths cannot be validated against the payload length like
// other counts. This cap guards the decode-time allocation against corrupted
// frames while staying far above any real terminal width.
const maxPaneHistoryLineCells = 1 << 16

// MaxPaneHistoryCells bounds the total cells decoded from one pane-history
// message. Because a 65,536-cell run costs only a few wire bytes, the
// per-line cap alone lets a few KB of payload expand to gigabytes across many
// lines. 8Mi cells (~640 MiB of decoded Cells at 80 bytes each) is ~3x the
// default 5,000-line scrollback at a 500-column width; the server splits
// larger histories into multiple messages that each stay under this cap.
const MaxPaneHistoryCells = 1 << 23

// maxPaneHistoryPrealloc caps how many elements a decoded count may reserve up
// front. Counts are only validated against the declared payload length, which
// a short or corrupted frame can set to maxMessageSize without sending the
// bytes, so trusting them turns a few header bytes into gigabytes of zeroed
// slices. Beyond this cap the slices grow as elements are actually read.
const maxPaneHistoryPrealloc = 1 << 10

func paneHistoryPrealloc(count int) int {
	return min(count, maxPaneHistoryPrealloc)
}

const (
	paneHistoryFlagHistoryFromStyledText byte = 1 << iota
)

const (
	paneHistoryLineFlagTextFromCells byte = 1 << iota
	paneHistoryLineFlagHasCells
	// paneHistoryLineFlagWrapped marks a soft-wrapped line. Older readers
	// ignore it.
	paneHistoryLineFlagWrapped
)

const (
	paneHistoryColorNil byte = iota
	paneHistoryColorBasic
	paneHistoryColorIndexed
	paneHistoryColorRGB
	paneHistoryColorRGBA
	paneHistoryColorRGBA64
)

type paneHistoryColorKey struct {
	kind byte
	data [8]byte
}

type paneHistoryStyleKey struct {
	fg             paneHistoryColorKey
	bg             paneHistoryColorKey
	underlineColor paneHistoryColorKey
	underline      byte
	attrs          uint8
}

type paneHistoryReader struct {
	br *bufio.Reader
	lr *io.LimitedReader
}

type paneHistoryPayloadRange struct {
	start int
	end   int
}

// PaneHistoryPayloadChunk identifies one retained-history line range in a
// cached chunked pane-history payload plan.
type PaneHistoryPayloadChunk struct {
	Start int
	End   int
}

// PaneHistoryPayloadCache memoizes encoded pane-history payloads for a pane
// content version. It is safe for concurrent writers serving multiple attached
// clients.
type PaneHistoryPayloadCache struct {
	mu            sync.Mutex
	version       uint64
	payload       []byte
	valid         bool
	chunkPayloads map[paneHistoryPayloadRange][]byte
	chunkPlans    map[int][]PaneHistoryPayloadChunk
}

// SetPaneHistoryPayloadCache attaches server-local cache metadata for binary
// pane-history encoding. The metadata is not encoded on the wire.
func (m *Message) SetPaneHistoryPayloadCache(cache *PaneHistoryPayloadCache, version uint64) {
	if m == nil {
		return
	}
	m.paneHistoryPayloadCache = cache
	m.paneHistoryPayloadVersion = version
	m.paneHistoryPayloadRange = paneHistoryPayloadRange{}
	m.paneHistoryPayloadRangeOK = false
}

// SetPaneHistoryPayloadCacheRange attaches cache metadata for a chunked
// pane-history line range. The metadata is not encoded on the wire.
func (m *Message) SetPaneHistoryPayloadCacheRange(cache *PaneHistoryPayloadCache, version uint64, start, end int) {
	if m == nil {
		return
	}
	m.paneHistoryPayloadCache = cache
	m.paneHistoryPayloadVersion = version
	m.paneHistoryPayloadRange = paneHistoryPayloadRange{start: start, end: end}
	m.paneHistoryPayloadRangeOK = true
}

func (c *PaneHistoryPayloadCache) get(version uint64) ([]byte, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.valid || c.version != version {
		return nil, false
	}
	return c.payload, true
}

func (c *PaneHistoryPayloadCache) getChunkPayload(version uint64, r paneHistoryPayloadRange) ([]byte, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.version != version || len(c.chunkPayloads) == 0 {
		return nil, false
	}
	payload, ok := c.chunkPayloads[r]
	return payload, ok
}

// PayloadLen reports the cached payload length for version when present.
func (c *PaneHistoryPayloadCache) PayloadLen(version uint64) (int, bool) {
	payload, ok := c.get(version)
	if !ok {
		return 0, false
	}
	return len(payload), true
}

// ChunkPlan reports a cached chunking plan for version and maxChunkSize.
func (c *PaneHistoryPayloadCache) ChunkPlan(version uint64, maxChunkSize int) ([]PaneHistoryPayloadChunk, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.version != version || len(c.chunkPlans) == 0 {
		return nil, false
	}
	chunks, ok := c.chunkPlans[maxChunkSize]
	if !ok {
		return nil, false
	}
	return clonePaneHistoryPayloadChunks(chunks), true
}

// StoreChunkPlan remembers a chunking plan for version and maxChunkSize.
func (c *PaneHistoryPayloadCache) StoreChunkPlan(version uint64, maxChunkSize int, chunks []PaneHistoryPayloadChunk) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.resetForVersionLocked(version)
	if c.chunkPlans == nil {
		c.chunkPlans = make(map[int][]PaneHistoryPayloadChunk)
	}
	c.chunkPlans[maxChunkSize] = clonePaneHistoryPayloadChunks(chunks)
}

func (c *PaneHistoryPayloadCache) store(version uint64, payload []byte) []byte {
	if c == nil {
		return payload
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.resetForVersionLocked(version)
	c.payload = payload
	c.valid = true
	return c.payload
}

func (c *PaneHistoryPayloadCache) storeChunkPayload(version uint64, r paneHistoryPayloadRange, payload []byte) []byte {
	if c == nil {
		return payload
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.resetForVersionLocked(version)
	if c.chunkPayloads == nil {
		c.chunkPayloads = make(map[paneHistoryPayloadRange][]byte)
	}
	c.chunkPayloads[r] = payload
	return c.chunkPayloads[r]
}

func (c *PaneHistoryPayloadCache) resetForVersionLocked(version uint64) {
	if c.version == version {
		return
	}
	c.version = version
	c.payload = nil
	c.valid = false
	c.chunkPayloads = nil
	c.chunkPlans = nil
}

func clonePaneHistoryPayloadChunks(src []PaneHistoryPayloadChunk) []PaneHistoryPayloadChunk {
	return append([]PaneHistoryPayloadChunk(nil), src...)
}

func newPaneHistoryReader(r io.Reader, limit int64) *paneHistoryReader {
	lr := &io.LimitedReader{R: r, N: limit}
	return &paneHistoryReader{
		br: bufio.NewReader(lr),
		lr: lr,
	}
}

func (r *paneHistoryReader) Read(p []byte) (int, error) {
	return r.br.Read(p)
}

func (r *paneHistoryReader) ReadByte() (byte, error) {
	return r.br.ReadByte()
}

func (r *paneHistoryReader) remaining() int64 {
	return int64(r.br.Buffered()) + r.lr.N
}

// SetBinaryPaneHistory toggles compact binary encoding for MsgTypePaneHistory.
// Callers should configure this before they begin writing on the stream.
func (w *Writer) SetBinaryPaneHistory(enabled bool) {
	if w == nil {
		return
	}
	w.binaryPaneHistory = enabled
}

func writePaneHistoryBinary(w io.Writer, msg *Message) error {
	payload, err := encodePaneHistoryPayload(msg)
	if err != nil {
		return fmt.Errorf("encoding pane history payload: %w", err)
	}

	var hdr [9]byte
	hdr[0] = wireFormatPaneHistory
	binary.BigEndian.PutUint32(hdr[1:5], msg.PaneID)
	binary.BigEndian.PutUint32(hdr[5:9], uint32(len(payload)))
	if _, err := w.Write(hdr[:]); err != nil {
		return fmt.Errorf("writing pane history header: %w", err)
	}
	if len(payload) > 0 {
		if _, err := w.Write(payload); err != nil {
			return fmt.Errorf("writing pane history payload: %w", err)
		}
	}
	return nil
}

func readPaneHistoryBinary(r io.Reader) (*Message, error) {
	var hdr [8]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}

	paneID := binary.BigEndian.Uint32(hdr[0:4])
	payloadLen := binary.BigEndian.Uint32(hdr[4:8])
	if payloadLen > maxMessageSize {
		return nil, fmt.Errorf("message too large: %d bytes", payloadLen)
	}

	pr := newPaneHistoryReader(r, int64(payloadLen))
	msg, err := decodePaneHistoryPayload(paneID, pr, int(payloadLen))
	if err != nil {
		return nil, err
	}
	if pr.remaining() != 0 {
		remaining := pr.remaining()
		if _, err := io.Copy(io.Discard, pr); err != nil {
			return nil, fmt.Errorf("discarding pane history payload tail: %w", err)
		}
		return nil, fmt.Errorf("pane history payload has %d trailing bytes", remaining)
	}
	return msg, nil
}

func encodePaneHistoryPayload(msg *Message) ([]byte, error) {
	if msg == nil {
		return nil, fmt.Errorf("nil message")
	}
	if msg.paneHistoryPayloadRangeOK {
		if payload, ok := msg.paneHistoryPayloadCache.getChunkPayload(msg.paneHistoryPayloadVersion, msg.paneHistoryPayloadRange); ok {
			return payload, nil
		}
	} else if payload, ok := msg.paneHistoryPayloadCache.get(msg.paneHistoryPayloadVersion); ok {
		return payload, nil
	}

	payload, err := encodePaneHistoryPayloadFresh(msg)
	if err != nil {
		return nil, err
	}
	if msg.paneHistoryPayloadRangeOK {
		return msg.paneHistoryPayloadCache.storeChunkPayload(msg.paneHistoryPayloadVersion, msg.paneHistoryPayloadRange, payload), nil
	}
	return msg.paneHistoryPayloadCache.store(msg.paneHistoryPayloadVersion, payload), nil
}

func encodePaneHistoryPayloadFresh(msg *Message) ([]byte, error) {
	var payload bytes.Buffer
	flags := byte(0)
	if paneHistoryMatchesStyledText(msg.History, msg.StyledHistory) {
		flags |= paneHistoryFlagHistoryFromStyledText
	}
	payload.WriteByte(flags)
	writePaneHistoryUvarint(&payload, uint64(len(msg.History)))
	writePaneHistoryUvarint(&payload, uint64(len(msg.StyledHistory)))

	if flags&paneHistoryFlagHistoryFromStyledText == 0 {
		for _, line := range msg.History {
			writePaneHistoryString(&payload, line)
		}
	}

	styles, styleIndex := paneHistoryStyleTable(msg.StyledHistory)
	writePaneHistoryUvarint(&payload, uint64(len(styles)))
	for _, style := range styles {
		if err := writePaneHistoryStyle(&payload, style); err != nil {
			return nil, err
		}
	}

	for _, line := range msg.StyledHistory {
		lineFlags := byte(0)
		if len(line.Cells) > 0 {
			lineFlags |= paneHistoryLineFlagHasCells
			if paneHistoryCellsTextEqual(line.Text, line.Cells) {
				lineFlags |= paneHistoryLineFlagTextFromCells
			}
		}
		if line.Wrapped {
			lineFlags |= paneHistoryLineFlagWrapped
		}
		payload.WriteByte(lineFlags)

		if lineFlags&paneHistoryLineFlagTextFromCells == 0 {
			writePaneHistoryString(&payload, line.Text)
		}
		if lineFlags&paneHistoryLineFlagHasCells == 0 {
			continue
		}

		if err := writePaneHistoryCellRuns(&payload, line.Cells, styleIndex); err != nil {
			return nil, err
		}
	}

	return payload.Bytes(), nil
}

func decodePaneHistoryPayload(paneID uint32, r *paneHistoryReader, payloadLen int) (*Message, error) {
	return decodePaneHistoryPayloadLimited(paneID, r, payloadLen, MaxPaneHistoryCells)
}

// decodePaneHistoryPayloadLimited decodes a pane-history payload, failing once
// the decoded styled lines would hold more than maxCells cells in total.
func decodePaneHistoryPayloadLimited(paneID uint32, r *paneHistoryReader, payloadLen, maxCells int) (*Message, error) {
	flags, err := r.ReadByte()
	if err != nil {
		return nil, fmt.Errorf("reading pane history flags: %w", err)
	}

	historyCount, err := readPaneHistoryCount(r, payloadLen, "history count")
	if err != nil {
		return nil, err
	}
	styledCount, err := readPaneHistoryCount(r, payloadLen, "styled history count")
	if err != nil {
		return nil, err
	}

	var history []string
	if flags&paneHistoryFlagHistoryFromStyledText == 0 {
		history = make([]string, 0, paneHistoryPrealloc(historyCount))
		for i := 0; i < historyCount; i++ {
			line, err := readPaneHistoryString(r)
			if err != nil {
				return nil, fmt.Errorf("reading history line %d: %w", i, err)
			}
			history = append(history, line)
		}
	} else if historyCount != styledCount {
		return nil, fmt.Errorf("history/styled history count mismatch: %d != %d", historyCount, styledCount)
	}

	styleCount, err := readPaneHistoryCount(r, payloadLen, "style count")
	if err != nil {
		return nil, err
	}
	styles := make([]uv.Style, 0, paneHistoryPrealloc(styleCount))
	for i := 0; i < styleCount; i++ {
		style, err := readPaneHistoryStyle(r)
		if err != nil {
			return nil, fmt.Errorf("reading style %d: %w", i, err)
		}
		styles = append(styles, style)
	}

	styledHistory := make([]StyledLine, 0, paneHistoryPrealloc(styledCount))
	totalCellsRemaining := maxCells
	for i := 0; i < styledCount; i++ {
		lineFlags, err := r.ReadByte()
		if err != nil {
			return nil, fmt.Errorf("reading styled line %d flags: %w", i, err)
		}

		line := StyledLine{Wrapped: lineFlags&paneHistoryLineFlagWrapped != 0}
		if lineFlags&paneHistoryLineFlagTextFromCells == 0 {
			line.Text, err = readPaneHistoryString(r)
			if err != nil {
				return nil, fmt.Errorf("reading styled line %d text: %w", i, err)
			}
		}
		if lineFlags&paneHistoryLineFlagHasCells != 0 {
			runCount, err := readPaneHistoryCount(r, payloadLen, "cell run count")
			if err != nil {
				return nil, fmt.Errorf("reading styled line %d run count: %w", i, err)
			}
			line.Cells = make([]Cell, 0, paneHistoryPrealloc(runCount))
			cellsRemaining := maxPaneHistoryLineCells
			for runIndex := 0; runIndex < runCount; runIndex++ {
				runLen, err := readPaneHistoryRunLength(r, cellsRemaining)
				if err != nil {
					return nil, fmt.Errorf("reading styled line %d run %d length: %w", i, runIndex, err)
				}
				if runLen > totalCellsRemaining {
					return nil, fmt.Errorf("pane history exceeds %d cells at styled line %d", maxCells, i)
				}
				cellsRemaining -= runLen
				totalCellsRemaining -= runLen
				char, err := readPaneHistoryString(r)
				if err != nil {
					return nil, fmt.Errorf("reading styled line %d run %d char: %w", i, runIndex, err)
				}
				width, err := readPaneHistoryCount(r, payloadLen, "cell width")
				if err != nil {
					return nil, fmt.Errorf("reading styled line %d run %d width: %w", i, runIndex, err)
				}
				styleIndex, err := readPaneHistoryCount(r, payloadLen, "style index")
				if err != nil {
					return nil, fmt.Errorf("reading styled line %d run %d style index: %w", i, runIndex, err)
				}
				if styleIndex >= len(styles) {
					return nil, fmt.Errorf("style index %d out of range %d", styleIndex, len(styles))
				}
				cell := Cell{
					Char:  char,
					Width: width,
					Style: styles[styleIndex],
				}
				// Reserve the run up front: repeated append growth would
				// allocate several times the decoded size for wide runs.
				line.Cells = slices.Grow(line.Cells, runLen)
				for j := 0; j < runLen; j++ {
					line.Cells = append(line.Cells, cell)
				}
			}
			if lineFlags&paneHistoryLineFlagTextFromCells != 0 {
				line.Text = paneHistoryCellsText(line.Cells)
			}
		}
		styledHistory = append(styledHistory, line)
	}

	if flags&paneHistoryFlagHistoryFromStyledText != 0 {
		history = StyledLineText(styledHistory)
	}

	return &Message{
		Type:          MsgTypePaneHistory,
		PaneID:        paneID,
		History:       history,
		StyledHistory: styledHistory,
	}, nil
}

func paneHistoryMatchesStyledText(history []string, styled []StyledLine) bool {
	if len(history) == 0 || len(history) != len(styled) {
		return false
	}
	for i, line := range styled {
		if history[i] != line.Text {
			return false
		}
	}
	return true
}

func paneHistoryStyleTable(lines []StyledLine) ([]uv.Style, map[paneHistoryStyleKey]int) {
	styles := make([]uv.Style, 0)
	index := make(map[paneHistoryStyleKey]int)
	for _, line := range lines {
		for _, cell := range line.Cells {
			key := paneHistoryComparableStyle(cell.Style)
			if _, ok := index[key]; ok {
				continue
			}
			index[key] = len(styles)
			styles = append(styles, cell.Style)
		}
	}
	return styles, index
}

func paneHistoryComparableStyle(style uv.Style) paneHistoryStyleKey {
	return paneHistoryStyleKey{
		fg:             paneHistoryComparableColor(style.Fg),
		bg:             paneHistoryComparableColor(style.Bg),
		underlineColor: paneHistoryComparableColor(style.UnderlineColor),
		underline:      byte(style.Underline),
		attrs:          style.Attrs,
	}
}

func paneHistoryComparableColor(c color.Color) paneHistoryColorKey {
	switch v := c.(type) {
	case nil:
		return paneHistoryColorKey{kind: paneHistoryColorNil}
	case ansi.BasicColor:
		var key paneHistoryColorKey
		key.kind = paneHistoryColorBasic
		key.data[0] = byte(v)
		return key
	case ansi.IndexedColor:
		var key paneHistoryColorKey
		key.kind = paneHistoryColorIndexed
		key.data[0] = byte(v)
		return key
	case ansi.RGBColor:
		var key paneHistoryColorKey
		key.kind = paneHistoryColorRGB
		key.data[0] = v.R
		key.data[1] = v.G
		key.data[2] = v.B
		return key
	case color.RGBA:
		var key paneHistoryColorKey
		key.kind = paneHistoryColorRGBA
		key.data[0] = v.R
		key.data[1] = v.G
		key.data[2] = v.B
		key.data[3] = v.A
		return key
	case color.RGBA64:
		return paneHistoryComparableRGBA64(v.R, v.G, v.B, v.A)
	default:
		r, g, b, a := v.RGBA()
		return paneHistoryComparableRGBA64(uint16(r), uint16(g), uint16(b), uint16(a))
	}
}

func writePaneHistoryCellRuns(dst *bytes.Buffer, cells []Cell, styleIndex map[paneHistoryStyleKey]int) error {
	writePaneHistoryUvarint(dst, uint64(paneHistoryCellRunCount(cells)))
	if len(cells) == 0 {
		return nil
	}

	current := cells[0]
	currentStyleKey := paneHistoryComparableStyle(current.Style)
	count := 1
	for _, cell := range cells[1:] {
		cellStyleKey := paneHistoryComparableStyle(cell.Style)
		if cell.Char == current.Char && cell.Width == current.Width && cellStyleKey == currentStyleKey {
			count++
			continue
		}
		if err := writePaneHistoryCellRun(dst, count, current, currentStyleKey, styleIndex); err != nil {
			return err
		}
		current = cell
		currentStyleKey = cellStyleKey
		count = 1
	}
	return writePaneHistoryCellRun(dst, count, current, currentStyleKey, styleIndex)
}

func paneHistoryCellRunCount(cells []Cell) int {
	if len(cells) == 0 {
		return 0
	}

	runCount := 1
	current := cells[0]
	currentStyleKey := paneHistoryComparableStyle(current.Style)
	for _, cell := range cells[1:] {
		cellStyleKey := paneHistoryComparableStyle(cell.Style)
		if cell.Char == current.Char && cell.Width == current.Width && cellStyleKey == currentStyleKey {
			continue
		}
		runCount++
		current = cell
		currentStyleKey = cellStyleKey
	}
	return runCount
}

func writePaneHistoryCellRun(dst *bytes.Buffer, count int, cell Cell, styleKey paneHistoryStyleKey, styleIndex map[paneHistoryStyleKey]int) error {
	writePaneHistoryUvarint(dst, uint64(count))
	writePaneHistoryString(dst, cell.Char)
	if cell.Width < 0 {
		return fmt.Errorf("negative cell width: %d", cell.Width)
	}
	writePaneHistoryUvarint(dst, uint64(cell.Width))
	writePaneHistoryUvarint(dst, uint64(styleIndex[styleKey]))
	return nil
}

func paneHistoryCellsTextEqual(text string, cells []Cell) bool {
	offset := 0
	for _, cell := range cells {
		if offset > len(text) {
			return false
		}
		if !strings.HasPrefix(text[offset:], cell.Char) {
			return false
		}
		offset += len(cell.Char)
	}
	return offset == len(text)
}

func paneHistoryCellsText(cells []Cell) string {
	var b strings.Builder
	for _, cell := range cells {
		b.WriteString(cell.Char)
	}
	return b.String()
}

func writePaneHistoryStyle(dst *bytes.Buffer, style uv.Style) error {
	if err := writePaneHistoryColor(dst, style.Fg); err != nil {
		return err
	}
	if err := writePaneHistoryColor(dst, style.Bg); err != nil {
		return err
	}
	if err := writePaneHistoryColor(dst, style.UnderlineColor); err != nil {
		return err
	}
	dst.WriteByte(byte(style.Underline))
	dst.WriteByte(style.Attrs)
	return nil
}

func readPaneHistoryStyle(r *paneHistoryReader) (uv.Style, error) {
	fg, err := readPaneHistoryColor(r)
	if err != nil {
		return uv.Style{}, err
	}
	bg, err := readPaneHistoryColor(r)
	if err != nil {
		return uv.Style{}, err
	}
	underlineColor, err := readPaneHistoryColor(r)
	if err != nil {
		return uv.Style{}, err
	}
	underline, err := r.ReadByte()
	if err != nil {
		return uv.Style{}, err
	}
	attrs, err := r.ReadByte()
	if err != nil {
		return uv.Style{}, err
	}
	return uv.Style{
		Fg:             fg,
		Bg:             bg,
		UnderlineColor: underlineColor,
		Underline:      uv.Underline(underline),
		Attrs:          attrs,
	}, nil
}

func writePaneHistoryColor(dst *bytes.Buffer, c color.Color) error {
	switch v := c.(type) {
	case nil:
		dst.WriteByte(paneHistoryColorNil)
	case ansi.BasicColor:
		dst.WriteByte(paneHistoryColorBasic)
		dst.WriteByte(byte(v))
	case ansi.IndexedColor:
		dst.WriteByte(paneHistoryColorIndexed)
		dst.WriteByte(byte(v))
	case ansi.RGBColor:
		dst.WriteByte(paneHistoryColorRGB)
		dst.WriteByte(v.R)
		dst.WriteByte(v.G)
		dst.WriteByte(v.B)
	case color.RGBA:
		dst.WriteByte(paneHistoryColorRGBA)
		dst.WriteByte(v.R)
		dst.WriteByte(v.G)
		dst.WriteByte(v.B)
		dst.WriteByte(v.A)
	case color.RGBA64:
		dst.WriteByte(paneHistoryColorRGBA64)
		writePaneHistoryUint16(dst, v.R)
		writePaneHistoryUint16(dst, v.G)
		writePaneHistoryUint16(dst, v.B)
		writePaneHistoryUint16(dst, v.A)
	default:
		r, g, b, a := v.RGBA()
		dst.WriteByte(paneHistoryColorRGBA64)
		writePaneHistoryUint16(dst, uint16(r))
		writePaneHistoryUint16(dst, uint16(g))
		writePaneHistoryUint16(dst, uint16(b))
		writePaneHistoryUint16(dst, uint16(a))
	}
	return nil
}

func readPaneHistoryColor(r *paneHistoryReader) (color.Color, error) {
	kind, err := r.ReadByte()
	if err != nil {
		return nil, err
	}
	switch kind {
	case paneHistoryColorNil:
		return nil, nil
	case paneHistoryColorBasic:
		v, err := r.ReadByte()
		return ansi.BasicColor(v), err
	case paneHistoryColorIndexed:
		v, err := r.ReadByte()
		return ansi.IndexedColor(v), err
	case paneHistoryColorRGB:
		var buf [3]byte
		if _, err := io.ReadFull(r, buf[:]); err != nil {
			return nil, err
		}
		return ansi.RGBColor{R: buf[0], G: buf[1], B: buf[2]}, nil
	case paneHistoryColorRGBA:
		var buf [4]byte
		if _, err := io.ReadFull(r, buf[:]); err != nil {
			return nil, err
		}
		return color.RGBA{R: buf[0], G: buf[1], B: buf[2], A: buf[3]}, nil
	case paneHistoryColorRGBA64:
		var buf [8]byte
		if _, err := io.ReadFull(r, buf[:]); err != nil {
			return nil, err
		}
		return color.RGBA64{
			R: binary.BigEndian.Uint16(buf[0:2]),
			G: binary.BigEndian.Uint16(buf[2:4]),
			B: binary.BigEndian.Uint16(buf[4:6]),
			A: binary.BigEndian.Uint16(buf[6:8]),
		}, nil
	default:
		return nil, fmt.Errorf("unknown color encoding: %d", kind)
	}
}

func readPaneHistoryCount(r *paneHistoryReader, payloadLen int, name string) (int, error) {
	n, err := binary.ReadUvarint(r)
	if err != nil {
		return 0, fmt.Errorf("reading %s: %w", name, err)
	}
	if n > uint64(payloadLen) {
		return 0, fmt.Errorf("%s too large: %d", name, n)
	}
	return int(n), nil
}

// readPaneHistoryRunLength reads an RLE run length, bounding it by the cells
// still allowed for the current line. Because run lengths are compressed, they
// are validated against the per-line cell budget rather than the payload byte
// length used by readPaneHistoryCount.
func readPaneHistoryRunLength(r *paneHistoryReader, cellsRemaining int) (int, error) {
	n, err := binary.ReadUvarint(r)
	if err != nil {
		return 0, fmt.Errorf("reading cell run length: %w", err)
	}
	if n > uint64(cellsRemaining) {
		return 0, fmt.Errorf("cell run length too large: %d", n)
	}
	return int(n), nil
}

func readPaneHistoryString(r *paneHistoryReader) (string, error) {
	n, err := binary.ReadUvarint(r)
	if err != nil {
		return "", err
	}
	if n > uint64(r.remaining()) {
		return "", io.ErrUnexpectedEOF
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(r, data); err != nil {
		return "", err
	}
	return string(data), nil
}

func paneHistoryComparableRGBA64(r, g, b, a uint16) paneHistoryColorKey {
	var key paneHistoryColorKey
	key.kind = paneHistoryColorRGBA64
	binary.BigEndian.PutUint16(key.data[0:2], r)
	binary.BigEndian.PutUint16(key.data[2:4], g)
	binary.BigEndian.PutUint16(key.data[4:6], b)
	binary.BigEndian.PutUint16(key.data[6:8], a)
	return key
}

func writePaneHistoryUint16(dst *bytes.Buffer, v uint16) {
	var buf [2]byte
	binary.BigEndian.PutUint16(buf[:], v)
	dst.Write(buf[:])
}

func writePaneHistoryString(dst *bytes.Buffer, s string) {
	writePaneHistoryUvarint(dst, uint64(len(s)))
	dst.WriteString(s)
}

func writePaneHistoryUvarint(dst *bytes.Buffer, v uint64) {
	var buf [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(buf[:], v)
	dst.Write(buf[:n])
}
