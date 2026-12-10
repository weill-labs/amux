package client

import (
	"github.com/muesli/termenv"
	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
)

// Helpers used only by tests; production code does not call them.

// RenamePromptTitle returns the title of the open rename prompt, or "" when
// none is open.
func (cr *ClientRenderer) RenamePromptTitle() string {
	if prompt := cr.loadState().ui.renamePrompt; prompt != nil {
		return prompt.title
	}
	return ""
}

func (cr *ClientRenderer) ColorProfile() termenv.Profile {
	if cr == nil || cr.renderer == nil {
		return termenv.TrueColor
	}
	return cr.renderer.ColorProfile()
}

func (r *Renderer) ColorProfile() termenv.Profile {
	return r.loadSnapshot().colorProfile
}

// Capabilities returns the negotiated attach capabilities for this client.
func (r *Renderer) Capabilities() proto.ClientCapabilities {
	return r.loadSnapshot().capabilities
}

// Layout returns the current layout tree. Thread-safe.
func (r *Renderer) Layout() *mux.LayoutCell {
	return r.loadSnapshot().layout
}

func (cr *ClientRenderer) Capabilities() proto.ClientCapabilities {
	return cr.renderer.Capabilities()
}

// Layout returns the current layout tree. Thread-safe.
func (cr *ClientRenderer) Layout() *mux.LayoutCell {
	return cr.renderer.Layout()
}
