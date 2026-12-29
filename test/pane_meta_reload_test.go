package test

import (
	"os"
	"path/filepath"
	"testing"
)

// A pane whose program never stops printing never goes idle. `amux list` must
// still show where it is, both before and after a hot reload.
func TestListShowsBusyPaneCwdAcrossHotReload(t *testing.T) {
	t.Parallel()

	gate := newReloadGate(t)
	h := newServerHarnessWithServerOptions(t, harnessServerOptions{metaRefresh: true, reloadGate: gate.Addr().String()})
	dir := filepath.Join(h.home, "busy-pane-dir")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	h.sendKeys("pane-1", "cd "+dir+" && sh -c 'while :; do echo tick; sleep 0.05; done'", "Enter")
	waitForListMetadata(t, h, "busy-pane-dir")

	reloadThroughGate(t, h, gate)
	waitForListMetadata(t, h, "busy-pane-dir")
}
