package client

import (
	"io"
	"os"

	"github.com/muesli/termenv"
	"github.com/weill-labs/amux/internal/proto"
	"github.com/weill-labs/amux/internal/termprofile"
)

type processEnviron struct{}

func (processEnviron) Environ() []string {
	return os.Environ()
}

func (processEnviron) Getenv(key string) string {
	return os.Getenv(key)
}

func detectTerminalColorProfile(output io.Writer, environ termenv.Environ, outputOpts ...termenv.OutputOption) termenv.Profile {
	if output == nil {
		output = os.Stdout
	}
	if environ == nil {
		environ = processEnviron{}
	}
	return termprofile.Detect(output, environ, outputOpts...)
}

func attachColorProfile(output io.Writer, environ termenv.Environ, outputOpts ...termenv.OutputOption) string {
	return termprofile.Format(detectTerminalColorProfile(output, environ, outputOpts...))
}

func newAttachClientRenderer(cols, rows int, scrollback proto.ScrollbackLimit, output io.Writer, environ termenv.Environ, outputOpts ...termenv.OutputOption) *ClientRenderer {
	cr := NewClientRendererWithScrollbackLimit(cols, rows, scrollback)
	cr.SetColorProfile(detectTerminalColorProfile(output, environ, outputOpts...))
	return cr
}

func (cr *ClientRenderer) SetColorProfile(profile termenv.Profile) {
	if cr == nil || cr.renderer == nil {
		return
	}
	cr.renderer.SetColorProfile(profile)
}

func (r *Renderer) SetColorProfile(profile termenv.Profile) {
	r.withActor(func(st *rendererActorState) {
		st.compositor.SetColorProfile(profile)
		next := *st.snapshot
		next.colorProfile = profile
		st.snapshot = &next
		r.publishSnapshot(&next)
	})
}
