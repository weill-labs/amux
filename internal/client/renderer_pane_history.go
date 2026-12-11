package client

import (
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/weill-labs/amux/internal/proto"
)

// SeedPaneHistory puts history the server sent on attach into the pane's
// emulator, after its scrollback (or in place of it with replace), so that
// it rewraps, obeys the limits and is erased by ED 3 like any other
// history.
func (r *Renderer) SeedPaneHistory(paneID uint32, lines []proto.StyledLine, replace bool) {
	rows, wrapped := uvHistoryRows(lines)
	r.withActor(func(st *rendererActorState) {
		emu := st.ensurePaneEmulator(paneID)
		if emu == nil {
			return
		}
		st.warmPaneOutput(paneID, st.emulators)
		if replace {
			emu.ClearScrollback()
		}
		emu.AppendScrollback(rows, wrapped)
		r.publishPaneCapture(st, paneID)
	})
}

// SeedPaneHistoryPages takes a piece of a pane's whole history in the vt
// scrollback binary format; more reports that pieces follow. Once the last
// piece is in, the history replaces the pane emulator's scrollback.
func (r *Renderer) SeedPaneHistoryPages(paneID uint32, piece []byte, more bool) {
	r.withActor(func(st *rendererActorState) {
		if more {
			if st.pendingHistoryPages == nil {
				st.pendingHistoryPages = make(map[uint32][]byte)
			}
			st.pendingHistoryPages[paneID] = append(st.pendingHistoryPages[paneID], piece...)
			return
		}
		pages := piece
		if pending, ok := st.pendingHistoryPages[paneID]; ok {
			pages = append(pending, piece...)
			delete(st.pendingHistoryPages, paneID)
		}
		emu := st.ensurePaneEmulator(paneID)
		if emu == nil {
			return
		}
		st.warmPaneOutput(paneID, st.emulators)
		emu.ClearScrollback()
		// Pages that fail to decode leave the pane without restored
		// history; the server keeps its own copy.
		_ = emu.SeedScrollback(pages, nil)
		r.publishPaneCapture(st, paneID)
	})
}

// uvHistoryRows converts history lines to emulator rows. A line without
// cells (plain-text history) becomes a cell per grapheme of its text.
func uvHistoryRows(lines []proto.StyledLine) ([]uv.Line, []bool) {
	rows := make([]uv.Line, len(lines))
	wrapped := make([]bool, len(lines))
	for i, line := range lines {
		wrapped[i] = line.Wrapped
		if len(line.Cells) == 0 {
			rows[i] = textRow(line.Text)
			continue
		}
		row := make(uv.Line, len(line.Cells))
		for x, c := range line.Cells {
			row[x] = uv.Cell{Content: c.Char, Width: c.Width, Style: c.Style}
		}
		rows[i] = row
	}
	return rows, wrapped
}

func textRow(text string) uv.Line {
	var row uv.Line
	for len(text) > 0 {
		g, w := ansi.FirstGraphemeCluster(text, ansi.GraphemeWidth)
		text = text[len(g):]
		if w <= 0 {
			continue
		}
		row = append(row, uv.Cell{Content: g, Width: w})
		for range w - 1 {
			row = append(row, uv.Cell{})
		}
	}
	return row
}
