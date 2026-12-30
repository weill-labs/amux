package client

import (
	"time"

	"github.com/weill-labs/amux/internal/config"
	"github.com/weill-labs/amux/internal/render"
)

// spinnerStep numbers the spinner frame to show at now. It depends only on
// the clock, so any frame drawn after a step is due shows the new step, and
// the tick for it then has nothing left to draw.
func spinnerStep(now time.Time) int {
	return int(now.UnixNano() / int64(config.SpinnerInterval))
}

// untilNextSpinnerStep is how long after now the next step is due.
func untilNextSpinnerStep(now time.Time) time.Duration {
	return config.SpinnerInterval - time.Duration(now.UnixNano()%int64(config.SpinnerInterval))
}

func (cr *ClientRenderer) spinnerOverlay() *render.SpinnerOverlay {
	if !cr.busySpinner {
		return nil
	}
	return &render.SpinnerOverlay{Step: spinnerStep(cr.clock().Now())}
}

// updateSpinnerTimer keeps the spinner timer running while the terminal shows
// animated icons and stops it when there are none.
func (st *clientRenderLoopState) updateSpinnerTimer(animatedIcons int) {
	if animatedIcons == 0 {
		if st.spinnerTimer != nil {
			st.spinnerTimer.Stop()
		}
		st.spinnerTimer = nil
		st.spinnerC = nil
		return
	}
	if st.spinnerTimer != nil {
		return
	}
	st.spinnerTimer = st.loopClock().NewTimer(untilNextSpinnerStep(st.now()))
	st.spinnerC = st.spinnerTimer.C()
}

// handleSpinnerTimer runs when a spinner step comes due. A message that is
// already queued goes first; the frame it draws shows the new step.
func (cr *ClientRenderer) handleSpinnerTimer(state *clientRenderLoopState, msgCh <-chan *RenderMsg, write func(string)) (next *RenderMsg, exit bool) {
	state.spinnerTimer = nil
	state.spinnerC = nil
	select {
	case msg, ok := <-msgCh:
		if !ok {
			return nil, true
		}
		if next, exit = cr.processRenderMsg(state, msg, msgCh, write); exit {
			return nil, true
		}
	default:
	}
	cr.renderSpinnerTick(state, write)
	return next, false
}

// renderSpinnerTick redraws just the animated icons. If a frame for pane
// output is already scheduled it draws nothing: that frame shows the step.
// A tick is not a frame, so it never delays the next one.
func (cr *ClientRenderer) renderSpinnerTick(state *clientRenderLoopState, write func(string)) {
	if state.renderTimer == nil {
		if data := cr.renderer.renderSpinnerStep(spinnerStep(state.now())); data != "" {
			frame := wrapSynchronizedFrame(data)
			write(frame)
			cr.frameStats.recordSpinnerTick(len(frame))
		}
	}
	state.updateSpinnerTimer(cr.renderer.spinnerCells())
}

func (r *Renderer) renderSpinnerStep(step int) string {
	return withRendererActorValue(r, func(st *rendererActorState) string {
		return st.compositor.RenderSpinnerStep(step)
	})
}

func (r *Renderer) spinnerCells() int {
	return withRendererActorValue(r, func(st *rendererActorState) int {
		return st.compositor.SpinnerCells()
	})
}
