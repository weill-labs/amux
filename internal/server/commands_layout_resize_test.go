package server

import (
	"testing"

	"github.com/weill-labs/amux/internal/mux"
)

func TestCommandResizePaneReportsWhetherABorderMoved(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		panes      int
		zoom       bool
		args       []string
		wantOutput string
		wantErr    string
		wantZoomed bool
	}{
		{
			name:    "single pane has no border to move",
			panes:   1,
			args:    []string{"pane-1", "right"},
			wantErr: "resize-pane: pane-1 cannot be resized right (no adjustable border in that direction, or already at minimum size)",
		},
		{
			name:    "no split on the requested axis",
			panes:   2,
			args:    []string{"pane-1", "down", "2"},
			wantErr: "resize-pane: pane-1 cannot be resized down (no adjustable border in that direction, or already at minimum size)",
		},
		{
			name:       "border moves",
			panes:      2,
			args:       []string{"pane-1", "right", "2"},
			wantOutput: "Resized pane-1 right by 2\n",
		},
		{
			name:       "zoomed window is unzoomed even when no border moves",
			panes:      2,
			zoom:       true,
			args:       []string{"pane-1", "down", "2"},
			wantOutput: "Unzoomed window; pane-1 was not resized down (no adjustable border)\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv, sess, cleanup := newCommandTestSession(t)
			defer cleanup()

			p1 := newTestPane(sess, 1, "pane-1")
			panes := []*mux.Pane{p1}
			w := mux.NewWindow(p1, 80, 23)
			w.ID = 1
			w.Name = "main"
			if tt.panes == 2 {
				p2 := newTestPane(sess, 2, "pane-2")
				if _, err := w.SplitRoot(mux.SplitVertical, p2); err != nil {
					t.Fatalf("SplitRoot: %v", err)
				}
				panes = append(panes, p2)
			}
			if tt.zoom {
				if err := w.Zoom(p1.ID); err != nil {
					t.Fatalf("Zoom: %v", err)
				}
			}
			setSessionLayoutForTest(t, sess, w.ID, []*mux.Window{w}, panes...)

			res := runTestCommand(t, srv, sess, "resize-pane", tt.args...)
			if res.cmdErr != tt.wantErr {
				t.Fatalf("resize-pane error = %q, want %q", res.cmdErr, tt.wantErr)
			}
			if res.output != tt.wantOutput {
				t.Fatalf("resize-pane output = %q, want %q", res.output, tt.wantOutput)
			}
			zoomed := mustSessionQuery(t, sess, func(sess *Session) bool {
				return sess.Windows[0].ZoomedPaneID != 0
			})
			if zoomed != tt.wantZoomed {
				t.Fatalf("zoomed = %t, want %t", zoomed, tt.wantZoomed)
			}
		})
	}
}
