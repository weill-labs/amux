package server

import "github.com/weill-labs/amux/internal/proto"

// ScrollbackConfig holds the history limit for panes in a session.
type ScrollbackConfig struct {
	Limit proto.ScrollbackLimit
}

// NewScrollbackConfig returns the scrollback config for a history limit.
func NewScrollbackConfig(limit proto.ScrollbackLimit) ScrollbackConfig {
	return ScrollbackConfig{Limit: limit}
}
