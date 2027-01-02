package test

import (
	"testing"
	"time"
)

// A client in VS Code's terminal draws the links that programs print. The
// printf arguments keep the typed command itself from containing the link.
func TestPTYClientInVSCodeDrawsLinks(t *testing.T) {
	t.Parallel()

	h := newServerHarness(t)
	client := newPTYClientHarness(t, h, "TERM_PROGRAM=vscode")

	h.sendKeys("pane-1", `printf '\033]8;;%s\033\\%s\033]8;;\033\\\n' https://example.com/plot live-plot`, "Enter")

	if want := "\x1b]8;;https://example.com/plot"; !client.waitForOutput(want, 10*time.Second) {
		t.Fatalf("client did not draw the link %q\nOutput:\n%q", want, client.outputString())
	}
}
