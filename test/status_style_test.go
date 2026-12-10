package test

import (
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/config"
	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
	"github.com/weill-labs/amux/internal/render"
)

type statusStylePaneData struct {
	render.PaneMeta
}

func (p *statusStylePaneData) RenderScreen(bool) string { return "" }
func (p *statusStylePaneData) CellAt(int, int, bool) render.ScreenCell {
	return render.ScreenCell{Char: " ", Width: 1}
}
func (p *statusStylePaneData) CopyModeOverlay() *proto.ViewportOverlay { return nil }
func (p *statusStylePaneData) CursorPos() (int, int)                   { return 0, 0 }
func (p *statusStylePaneData) CursorHidden() bool                      { return true }
func (p *statusStylePaneData) HasCursorBlock() bool                    { return false }
func (p *statusStylePaneData) InCopyMode() bool                        { return false }
func (p *statusStylePaneData) CopyModeSearch() string                  { return "" }

func TestStatusStyleGoldenOutputs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		style  string
		golden string
	}{
		{name: "compact", style: "compact", golden: "status_style_compact.golden"},
		{name: "powerline", style: "powerline", golden: "status_style_powerline.golden"},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			assertGolden(t, tt.golden, renderStatusStyleFrame(tt.style)+"\n")
		})
	}
}

func renderStatusStyleFrame(style string) string {
	const (
		width        = 48
		totalHeight  = 5
		layoutHeight = totalHeight - render.GlobalBarHeight
		sessionName  = "style"
	)

	root := mux.NewLeafByID(1, 0, 0, width, layoutHeight)
	pane := &statusStylePaneData{PaneMeta: render.PaneMeta{Info: proto.PaneSnapshot{
		ID:    1,
		Name:  "pane-1",
		Color: config.AccentColor(0),
		TrackedPRs: []proto.TrackedPR{
			{Number: 42},
		},
		TrackedIssues: []proto.TrackedIssue{
			{ID: "LAB-1651"},
		},
		Host: "gpu",
		Task: "build",
	}}}

	comp := render.NewCompositor(width, totalHeight, sessionName)
	comp.SetStatusStyle(style)
	comp.TimeNow = func() time.Time { return time.Date(2026, 5, 7, 12, 34, 0, 0, time.UTC) }
	raw := comp.RenderFullWithOverlay(root, 1, func(id uint32) render.PaneData {
		if id == 1 {
			return pane
		}
		return nil
	}, render.OverlayState{}, true)
	return extractFrame(render.MaterializeGrid(raw, width, totalHeight), sessionName)
}
