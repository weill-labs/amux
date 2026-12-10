package server

import (
	"testing"

	"github.com/weill-labs/amux/internal/mux"
)

func TestNewScrollbackConfig(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		lines int
		want  int
	}{
		{name: "configured limit", lines: 2000, want: 2000},
		{name: "zero uses default", lines: 0, want: mux.DefaultScrollbackLines},
		{name: "negative uses default", lines: -5, want: mux.DefaultScrollbackLines},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := NewScrollbackConfig(tt.lines).DefaultLines; got != tt.want {
				t.Fatalf("NewScrollbackConfig(%d).DefaultLines = %d, want %d", tt.lines, got, tt.want)
			}
		})
	}
}
