package mux

import (
	"unsafe"

	uv "github.com/charmbracelet/ultraviolet"
)

const screenBufferCount = 2 // vt keeps main and alternate screen buffers.

// PaneScrollbackStats is a cheap memory-oriented snapshot of server-retained
// pane history. Byte fields are estimates; they avoid cloning styled history.
type PaneScrollbackStats struct {
	PaneID         uint32
	PaneName       string
	Host           string
	Width          int
	Height         int
	LimitLines     int    // 0 means no line limit
	LimitBytes     uint64 // 0 means no byte limit
	LiveLines      int
	LiveBytes      uint64
	ScreenBytes    uint64
	EstimatedBytes uint64
}

// ScrollbackStats returns cheap line counts and retained-memory estimates for
// this pane's VT scrollback and terminal screen buffers.
func (p *Pane) ScrollbackStats() PaneScrollbackStats {
	if p == nil {
		return PaneScrollbackStats{}
	}
	return paneActorValue(p, func() PaneScrollbackStats {
		return p.scrollbackStatsLocked()
	})
}

func (p *Pane) scrollbackStatsLocked() PaneScrollbackStats {
	limit := effectivePaneScrollbackLimit(p)
	width, height := 0, 0
	if p.emulator != nil {
		width, height = p.emulator.Size()
	}

	liveLines, liveBytes := estimateEmulatorScrollbackBytes(p.emulator)
	screenBytes := estimateScreenBufferBytes(width, height)

	return PaneScrollbackStats{
		PaneID:         p.ID,
		PaneName:       p.Meta.Name,
		Host:           p.Meta.Host,
		Width:          width,
		Height:         height,
		LimitLines:     limit,
		LimitBytes:     p.scrollbackByteLimit(),
		LiveLines:      liveLines,
		LiveBytes:      liveBytes,
		ScreenBytes:    screenBytes,
		EstimatedBytes: liveBytes + screenBytes,
	}
}

// scrollbackByteLimit returns the pane's byte limit: 0 when there is none
// or the pane keeps no history.
func (p *Pane) scrollbackByteLimit() uint64 {
	if p.scrollback.Off {
		return 0
	}
	return p.scrollback.ByteLimit()
}

// effectivePaneScrollbackLimit returns the pane's line limit: 0 when only
// the byte limit applies.
func effectivePaneScrollbackLimit(p *Pane) int {
	if p == nil {
		return 0
	}
	return p.scrollback.LineLimit()
}

func estimateEmulatorScrollbackBytes(emu TerminalEmulator) (lines int, bytes uint64) {
	if emu == nil {
		return 0, 0
	}
	lines = emu.ScrollbackLen()
	if vte, ok := emu.(*vtEmulator); ok {
		return lines, vte.estimateScrollbackBytes()
	}
	width, _ := emu.Size()
	if width < 0 {
		width = 0
	}
	bytes = uint64(lines)*lineHeaderBytes() + uint64(lines)*uint64(width)*cellBytes()
	return lines, bytes
}

func (v *vtEmulator) estimateScrollbackBytes() uint64 {
	if v == nil || v.emu == nil {
		return 0
	}
	return v.emu.Scrollback().Bytes()
}

func estimateScreenBufferBytes(width, height int) uint64 {
	if width <= 0 || height <= 0 {
		return 0
	}
	perLine := uint64(width)*cellBytes() + lineHeaderBytes()
	perBuffer := uint64(height)*perLine + uint64(height)*pointerBytes()
	return screenBufferCount * perBuffer
}

func cellBytes() uint64 {
	return uint64(unsafe.Sizeof(uv.Cell{}))
}

func lineHeaderBytes() uint64 {
	return uint64(unsafe.Sizeof(uv.Line(nil)))
}

func pointerBytes() uint64 {
	return uint64(unsafe.Sizeof((*byte)(nil)))
}
