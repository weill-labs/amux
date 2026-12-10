package meta

import (
	"testing"

	"github.com/weill-labs/amux/internal/mux"
)

type stubMetaContext struct{}

func (stubMetaContext) ResolvePaneForMutation(string) (*mux.Pane, error) { return nil, nil }

func (stubMetaContext) QueryPaneKV(string, []string) (string, error) { return "", nil }

func TestMetaUsage(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		args []string
	}{
		{name: "missing subcommand"},
		{name: "unknown subcommand", args: []string{"wat"}},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := Meta(stubMetaContext{}, tt.args)
			if got.Err == nil || got.Err.Error() != MetaUsage {
				t.Fatalf("Meta(%v) error = %v, want %q", tt.args, got.Err, MetaUsage)
			}
		})
	}
}

func TestMetaSubcommandUsage(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "set without pairs", args: []string{"set", "pane-1"}, want: "usage: meta set <pane> key=value [key=value...]"},
		{name: "get without pane", args: []string{"get"}, want: "usage: meta get <pane> [key]"},
		{name: "rm without keys", args: []string{"rm", "pane-1"}, want: "usage: meta rm <pane> key [key...]"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := Meta(stubMetaContext{}, tt.args)
			if got.Err == nil || got.Err.Error() != tt.want {
				t.Fatalf("Meta(%v) error = %v, want %q", tt.args, got.Err, tt.want)
			}
		})
	}
}
