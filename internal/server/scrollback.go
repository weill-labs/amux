package server

import "github.com/weill-labs/amux/internal/mux"

// ScrollbackConfig holds the retained history limit for panes in a session.
type ScrollbackConfig struct {
	DefaultLines int
}

// NewScrollbackConfig returns a normalized scrollback config. A non-positive
// value falls back to the built-in default.
func NewScrollbackConfig(defaultLines int) ScrollbackConfig {
	return ScrollbackConfig{DefaultLines: defaultScrollbackLines(defaultLines)}
}

func defaultScrollbackLines(lines int) int {
	if lines <= 0 {
		return mux.DefaultScrollbackLines
	}
	return lines
}
