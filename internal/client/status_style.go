package client

func (cr *ClientRenderer) SetStatusStyle(style string) {
	if cr == nil || cr.renderer == nil {
		return
	}
	cr.renderer.SetStatusStyle(style)
}

// SetScrollRegions turns scroll-region frames (config [render]
// scroll_regions) on or off.
func (cr *ClientRenderer) SetScrollRegions(enabled bool) {
	if cr == nil || cr.renderer == nil {
		return
	}
	cr.renderer.withActor(func(st *rendererActorState) {
		st.compositor.SetScrollRegions(enabled)
	})
}

func (r *Renderer) SetStatusStyle(style string) {
	r.withActor(func(st *rendererActorState) {
		st.compositor.SetStatusStyle(style)
		// Capture renders from the published snapshot with its own
		// compositor, so the style has to travel with the snapshot too.
		next := *st.snapshot
		next.statusStyle = st.compositor.StatusStyle()
		st.snapshot = &next
		r.publishSnapshot(&next)
	})
}
