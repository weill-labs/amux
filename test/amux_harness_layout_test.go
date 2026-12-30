package test

import (
	"testing"
	"time"
)

// The server broadcasts a layout when it detects a pane's git branch. In a
// checkout on a named branch that happens shortly after every split, so a wait
// for a key's effect must not mistake it for one.
func TestLayoutChangesIgnoreBranchUpdate(t *testing.T) {
	t.Parallel()
	h := newAmuxHarness(t)

	gen := h.generation()
	if h.layoutChangesWithin(500*time.Millisecond, func() {
		h.runCmd("meta", "set", "pane-1", "branch=detected-late")
	}) {
		t.Error("a new git branch should not count as a layout change")
	}
	if got := h.generation(); got <= gen {
		t.Errorf("layout generation = %d, want more than %d: the branch should have been broadcast", got, gen)
	}

	h.changeLayout(func() {
		h.runCmd("meta", "set", "pane-1", "branch=detected-later")
		h.sendKeys("C-a", "\\")
	})
	h.assertActive("pane-2")
}

func TestLastAttachTime(t *testing.T) {
	t.Parallel()

	const header = "TS EVENT CLIENT COLS ROWS REASON\n"
	tests := []struct {
		name string
		log  string
		want string
	}{
		{name: "newest attach wins", log: header + "t1 attach client-1 80 24 -\nt2 attach client-2 80 24 -\n", want: "t2"},
		{name: "detach is not an attach", log: header + "t1 attach client-1 80 24 -\nt2 detach client-1 80 24 -\n", want: "t1"},
		{name: "no clients yet", log: "No client connections recorded.\n", want: ""},
		{name: "server restarting", log: "amux log: connecting to server: connection refused\n", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := lastAttachTime(tt.log); got != tt.want {
				t.Errorf("lastAttachTime() = %q, want %q", got, tt.want)
			}
		})
	}
}
