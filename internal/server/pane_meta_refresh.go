package server

import (
	"context"
	"time"
)

// SetPaneMetaAutoRefresh enables or disables background cwd/git refresh on
// idle transitions for all current sessions. Callers must use this during
// startup before the server begins mutating s.sessions concurrently.
func (s *Server) SetPaneMetaAutoRefresh(enabled bool) {
	if s == nil {
		return
	}
	for _, sess := range s.sessions {
		sess.DisablePaneMetaAutoRefresh = !enabled
	}
}

// SetIdleSettle overrides the vt-idle settle window for every session; zero
// keeps config.VTIdleSettle. The tracker is owned by each session's event
// loop, so the change runs there.
func (s *Server) SetIdleSettle(d time.Duration) {
	if s == nil || d <= 0 {
		return
	}
	for _, sess := range s.sessions {
		_, _ = enqueueSessionQueryOnState(context.Background(), sess, func(sess *Session) (struct{}, error) {
			sess.ensureIdleTracker().VTIdleSettle = d
			return struct{}{}, nil
		})
	}
}
