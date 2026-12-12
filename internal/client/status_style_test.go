package client

import (
	"strings"
	"testing"

	"github.com/weill-labs/amux/internal/config"
	"github.com/weill-labs/amux/internal/mux"
)

func TestClientRendererSetStatusStyleHandlesNilRenderer(t *testing.T) {
	t.Parallel()

	var nilClient *ClientRenderer
	nilClient.SetStatusStyle(config.StatusStylePowerline)

	emptyClient := &ClientRenderer{}
	emptyClient.SetStatusStyle(config.StatusStylePowerline)
}

func TestRendererSetStatusStyleUpdatesCompositor(t *testing.T) {
	t.Parallel()

	r := NewWithScrollback(20, 4, mux.DefaultScrollbackLines)
	t.Cleanup(r.Close)

	r.SetStatusStyle(config.StatusStylePowerline)

	got := withRendererActorValue(r, func(st *rendererActorState) string {
		return st.compositor.StatusStyle()
	})
	if got != config.StatusStylePowerline {
		t.Fatalf("StatusStyle() = %q, want %q", got, config.StatusStylePowerline)
	}
}

// Client-side capture renders from the published snapshot, so it must honour
// the configured status style, including after a later layout update.
func TestClientRendererCaptureUsesStatusStyle(t *testing.T) {
	t.Parallel()

	const powerlineSeparator = "\ue0b4"

	cr := NewClientRenderer(80, 24)
	t.Cleanup(cr.renderer.Close)
	cr.HandleLayout(twoPane80x23())

	if got := cr.Capture(false); strings.Contains(got, powerlineSeparator) {
		t.Fatalf("compact capture contains a powerline separator:\n%s", got)
	}

	cr.SetStatusStyle(config.StatusStylePowerline)
	if got := cr.Capture(false); !strings.Contains(got, powerlineSeparator) {
		t.Fatalf("capture after SetStatusStyle(powerline) lacks a powerline separator:\n%s", got)
	}
	if got := cr.CaptureColorMap(); got == "" {
		t.Fatal("color map capture is empty")
	}

	cr.HandleLayout(threePane80x23())
	if got := cr.Capture(false); !strings.Contains(got, powerlineSeparator) {
		t.Fatalf("capture after a layout update lost the powerline style:\n%s", got)
	}
}

func TestClientRendererSetStatusStyleUpdatesCompositor(t *testing.T) {
	t.Parallel()

	cr := NewClientRendererWithScrollback(20, 4, mux.DefaultScrollbackLines)
	t.Cleanup(cr.renderer.Close)

	cr.SetStatusStyle(config.StatusStylePowerline)

	got := withRendererActorValue(cr.renderer, func(st *rendererActorState) string {
		return st.compositor.StatusStyle()
	})
	if got != config.StatusStylePowerline {
		t.Fatalf("StatusStyle() = %q, want %q", got, config.StatusStylePowerline)
	}
}

func TestClientRendererSetScrollRegions(t *testing.T) {
	t.Parallel()

	var nilClient *ClientRenderer
	nilClient.SetScrollRegions(false)
	(&ClientRenderer{}).SetScrollRegions(false)

	cr := buildTestRenderer(t)
	enabled := func() bool {
		return withRendererActorValue(cr.renderer, func(st *rendererActorState) bool {
			return st.compositor.ScrollRegions()
		})
	}
	if !enabled() {
		t.Fatal("scroll regions off by default, want on (auto)")
	}
	cr.SetScrollRegions(false)
	if enabled() {
		t.Fatal("scroll regions still on after SetScrollRegions(false)")
	}
}
