package client

import (
	"errors"
	"net"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
	"github.com/weill-labs/amux/internal/render"
)

func NewClientRenderer(width, height int) *ClientRenderer {
	return NewClientRendererWithScrollback(width, height, mux.DefaultScrollbackLines)
}

func (cr *ClientRenderer) Capture(stripANSI bool) string {
	return cr.renderer.Capture(stripANSI)
}

func (cr *ClientRenderer) CaptureDisplay() string {
	return cr.renderer.CaptureDisplay()
}

func (cr *ClientRenderer) CaptureColorMap() string {
	return cr.renderer.CaptureColorMap()
}

func (cr *ClientRenderer) CapturePaneText(paneID uint32, includeANSI bool) string {
	return cr.renderer.CapturePaneText(paneID, includeANSI)
}

func (cr *ClientRenderer) editWindowRenamePrompt(backspace int, ch byte) {
	switch {
	case backspace < 0:
		cr.applyWindowRenamePromptKey(tea.KeyMsg{Type: tea.KeyBackspace})
	case ch != 0:
		cr.applyWindowRenamePromptKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{rune(ch)}})
	default:
		return
	}
}

func (cr *ClientRenderer) windowRenamePromptOverlay() *render.TextInputOverlay {
	return cr.windowRenamePromptOverlayFromSnapshot(cr.loadState())
}

func (cr *ClientRenderer) paneRenamePromptOverlay() *render.TextInputOverlay {
	return cr.paneRenamePromptOverlayFromSnapshot(cr.loadState())
}

func (cr *ClientRenderer) overlayState() render.OverlayState {
	return cr.overlayStateFromSnapshot(cr.loadState())
}

func (cr *ClientRenderer) overlayLabels() []render.PaneOverlayLabel {
	return cr.overlayLabelsFromSnapshot(cr.loadState())
}

func (p *predictor) predict(paneID uint32, base panePredictionBase, data []byte, _ time.Time) (uint32, bool) {
	if !p.enabled() {
		return 0, false
	}
	if _, _, ok := singlePrintableInput(data); !ok {
		return 0, false
	}
	epoch := p.nextPredictionEpoch()
	return epoch, p.predictWithEpoch(paneID, base, data, epoch)
}

func (r *Renderer) PaneBufferSnapshot(paneID uint32, baseHistory []string) (paneBufferSnapshot, bool) {
	return r.PaneBufferSnapshotStyled(paneID, plainStyledHistory(baseHistory))
}

func capturePaneBufferSnapshot(emu mux.TerminalEmulator, baseHistory []string, scrollbackLines int) paneBufferSnapshot {
	return capturePaneBufferSnapshotStyled(emu, plainStyledHistory(baseHistory), scrollbackLines)
}

func detectAttachCapabilitiesFromEnv(lookup envLookup) proto.ClientCapabilities {
	caps := detectedAttachCapabilities(detectTerminalFlavor(lookup))
	if raw, ok := lookup("AMUX_CLIENT_CAPABILITIES"); ok {
		caps = applyCapabilityOverride(caps, raw)
	}
	return caps
}

func readAttachBootstrap(reader *proto.Reader, cr *ClientRenderer) error {
	return readAttachBootstrapFromSource(newAttachMessageSource(reader), cr)
}

func readAttachBootstrapPaneReplays(reader *proto.Reader, cr *ClientRenderer, remainingOutputs int, timeout time.Duration) (int, error) {
	return readAttachBootstrapPaneReplaysFromSource(newAttachMessageSource(reader), cr, remainingOutputs, timeout)
}

func isTimeoutNetError(err error) bool {
	if err == nil {
		return false
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

func (cr *ClientRenderer) copyBufferValue() string {
	return cr.loadState().copyBuffer
}
