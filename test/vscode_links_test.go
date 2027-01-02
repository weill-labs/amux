package test

import (
	"os"
	"testing"
	"time"
)

// A client in VS Code's terminal draws the links that programs print, and
// drops this machine's name from file:// links, which VS Code cannot open
// with it. The printf arguments keep the typed command itself from containing
// the link.
func TestPTYClientInVSCodeDrawsLinks(t *testing.T) {
	t.Parallel()

	hostname, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	h := newServerHarness(t)
	client := newPTYClientHarness(t, h, "TERM_PROGRAM=vscode")

	for _, tt := range []struct{ url, want string }{
		{"https://example.com/plot", "\x1b]8;;https://example.com/plot"},
		{"file://" + hostname + "/tmp/plot.png", "\x1b]8;;file:///tmp/plot.png"},
	} {
		h.sendKeys("pane-1", `printf '\033]8;;%s\033\\%s\033]8;;\033\\\n' `+tt.url+` live-plot`, "Enter")
		if !client.waitForOutput(tt.want, 10*time.Second) {
			t.Fatalf("client did not draw the link %q\nOutput:\n%q", tt.want, client.outputString())
		}
	}
}
