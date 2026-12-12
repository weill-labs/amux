package test

import (
	"strings"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/proto"
)

func TestKittyKeyboardPrefixSplit(t *testing.T) {
	t.Parallel()

	h := newAmuxHarness(t, "AMUX_CLIENT_CAPABILITIES=kitty_keyboard")

	h.sendKeysHex([]byte("\x1b[97;5u"))
	h.sendKeys("-")
	if !h.waitFor("[pane-2]", 3*time.Second) {
		t.Fatalf("expected pane-2 after kitty ctrl-a prefix split\nScreen:\n%s", h.captureOuter())
	}

	out := h.runCmd("status")
	if !strings.Contains(out, "2 total") {
		t.Fatalf("expected 2 panes after kitty ctrl-a prefix split, got: %s", out)
	}
}

func TestKittyKeyboardAltFocus(t *testing.T) {
	t.Parallel()

	h := newAmuxHarness(t, "AMUX_CLIENT_CAPABILITIES=kitty_keyboard")
	h.splitV()
	h.assertActive("pane-2")

	h.sendKeysHex([]byte("\x1b[104;3u"))
	if !h.waitForActive("pane-1", 3*time.Second) {
		t.Fatalf("expected kitty alt-h to focus pane-1\nScreen:\n%s", h.captureOuter())
	}

	h.sendKeysHex([]byte("\x1b[108;3u"))
	if !h.waitForActive("pane-2", 3*time.Second) {
		t.Fatalf("expected kitty alt-l to focus pane-2\nScreen:\n%s", h.captureOuter())
	}
}

func TestKittyKeyboardChooserEscape(t *testing.T) {
	t.Parallel()

	h := newServerHarnessPersistent(t)
	h.client.close()
	h.client = nil
	if clients, ok := pollFor(3*time.Second, 10*time.Millisecond, func() (string, bool) {
		clients := h.runCmd("list-clients")
		return clients, len(parseClientIDs(clients)) == 0
	}); !ok {
		t.Fatalf("expected persistent harness to detach the headless client before PTY attach, got:\n%s", clients)
	}
	client := newPTYClientHarness(t, h, "AMUX_CLIENT_CAPABILITIES=kitty_keyboard")

	client.write([]byte("\x1b[97;5u"))
	client.sendText("s")
	out := h.runCmd("wait", "ui", proto.UIEventChooseTreeShown, "--timeout", "3s")
	if !strings.Contains(out, proto.UIEventChooseTreeShown) {
		t.Fatalf("expected chooser shown event, got: %s\nOutput:\n%s", out, client.outputString())
	}

	client.write([]byte("\x1b[27u"))
	out = h.runCmd("wait", "ui", proto.UIEventChooseTreeHidden, "--timeout", "3s")
	if !strings.Contains(out, proto.UIEventChooseTreeHidden) {
		t.Fatalf("expected chooser hidden event after kitty escape, got: %s\nOutput:\n%s", out, client.outputString())
	}
	// The hidden event fires before the redraw reaches the PTY, so wait for
	// the replayed screen instead of reading it once.
	if !client.waitForScreen(func(screen string) bool { return !strings.Contains(screen, "choose-tree") }, 5*time.Second) {
		t.Fatalf("expected chooser hidden after kitty escape.\nScreen:\n%s", client.screen(80, 24))
	}
}
