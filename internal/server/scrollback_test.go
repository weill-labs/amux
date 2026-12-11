package server

import (
	"testing"

	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
)

func TestFormatScrollbackLimit(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		limit proto.ScrollbackLimit
		want  string
	}{
		{name: "default", limit: proto.ScrollbackLimit{}, want: "19.1 MiB per pane"},
		{name: "bytes and lines", limit: proto.ScrollbackLimit{Bytes: 1 << 20, Lines: 2000}, want: "1.0 MiB per pane, 2000 lines"},
		{name: "unlimited", limit: proto.ScrollbackLimit{Bytes: proto.NoScrollbackByteLimit}, want: "no byte limit"},
		{name: "off", limit: proto.ScrollbackLimit{Off: true}, want: "no scrollback"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := formatScrollbackLimit(tt.limit); got != tt.want {
				t.Fatalf("formatScrollbackLimit(%+v) = %q, want %q", tt.limit, got, tt.want)
			}
		})
	}
}

func TestFormatPaneScrollbackLimit(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		stats mux.PaneScrollbackStats
		want  string
	}{
		{name: "bytes only", stats: mux.PaneScrollbackStats{LimitBytes: 2048}, want: "2.0 KiB"},
		{name: "bytes and lines", stats: mux.PaneScrollbackStats{LimitBytes: 2048, LimitLines: 10}, want: "2.0 KiB/10 lines"},
		{name: "no limit", stats: mux.PaneScrollbackStats{}, want: "-"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := formatPaneScrollbackLimit(tt.stats); got != tt.want {
				t.Fatalf("formatPaneScrollbackLimit() = %q, want %q", got, tt.want)
			}
		})
	}
}
