package client

import (
	"errors"
	"slices"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/weill-labs/amux/internal/proto"
)

func TestLocalLinkHosts(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		flavor   int
		hostname string
		err      error
		want     []string
	}{
		{name: "vscode", flavor: terminalVSCode, hostname: "My-Mac.local", want: []string{"localhost", "My-Mac.local"}},
		{name: "vscode without a hostname", flavor: terminalVSCode, err: errors.New("no hostname"), want: []string{"localhost"}},
		{name: "iterm2 keeps hosts", flavor: terminalITerm2, hostname: "My-Mac.local", want: nil},
		{name: "unknown terminal keeps hosts", flavor: terminalUnknown, hostname: "My-Mac.local", want: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := localLinkHosts(tt.flavor, func() (string, error) { return tt.hostname, tt.err })
			if !slices.Equal(got, tt.want) {
				t.Fatalf("localLinkHosts() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestDropLocalLinkHost(t *testing.T) {
	t.Parallel()

	withDotLocal := []string{"localhost", "My-Mac.local"}
	withoutDotLocal := []string{"localhost", "my-mac"}
	tests := []struct {
		name  string
		hosts []string
		url   string
		want  string
	}{
		{"same host", withDotLocal, "file://My-Mac.local/a/b.png", "file:///a/b.png"},
		{"other case", withDotLocal, "file://my-mac.LOCAL/a/b.png", "file:///a/b.png"},
		{"link lacks .local", withDotLocal, "file://my-mac/a/b.png", "file:///a/b.png"},
		{"hostname lacks .local", withoutDotLocal, "file://my-mac.local/a/b.png", "file:///a/b.png"},
		{"localhost", withDotLocal, "file://localhost/a/b.png", "file:///a/b.png"},
		{"scheme in capitals", withDotLocal, "FILE://my-mac/a/b.png", "file:///a/b.png"},
		{"escapes and line number stay", withDotLocal, "file://my-mac/a%20b.go#L12", "file:///a%20b.go#L12"},
		{"other host", withDotLocal, "file://server/a/b.png", "file://server/a/b.png"},
		{"host that only starts the same", withDotLocal, "file://my-mac-2.local/a", "file://my-mac-2.local/a"},
		{"same name in another domain", withDotLocal, "file://my-mac.example.com/a", "file://my-mac.example.com/a"},
		{"only .local", withDotLocal, "file://.local/a", "file://.local/a"},
		{"empty host", withDotLocal, "file:///a/b.png", "file:///a/b.png"},
		{"no path", withDotLocal, "file://my-mac", "file://my-mac"},
		{"https", withDotLocal, "https://my-mac.local/a", "https://my-mac.local/a"},
		{"no link", withDotLocal, "", ""},
		{"off", nil, "file://my-mac/a/b.png", "file://my-mac/a/b.png"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := dropLocalLinkHost(uv.Link{URL: tt.url, Params: "id=1"}, tt.hosts)
			if want := (uv.Link{URL: tt.want, Params: "id=1"}); got != want {
				t.Fatalf("dropLocalLinkHost(%q) = %+v, want %+v", tt.url, got, want)
			}
		})
	}
}

// The setting must outlive a layout update, which rebuilds the snapshot.
func TestRenderDiffDropsLocalLinkHost(t *testing.T) {
	t.Parallel()

	cr := NewClientRenderer(80, 24)
	t.Cleanup(cr.renderer.Close)
	cr.SetCapabilities(proto.ClientCapabilities{Hyperlinks: true})
	cr.SetLocalLinkHosts([]string{"localhost", "my-mac"})
	cr.HandleLayout(twoPane80x23())
	cr.HandlePaneOutput(1, []byte("\033]8;;file://my-mac.local/a.png\033\\plot\033]8;;\033\\"))

	if out, want := cr.RenderDiff(), "\033]8;;file:///a.png"; !strings.Contains(out, want) {
		t.Fatalf("RenderDiff() lacks %q: %q", want, out)
	}
}
