package client

import (
	"fmt"
	"strings"
	"testing"

	"github.com/weill-labs/amux/internal/proto"
)

// resizeBenchHistory is ~30,000 lines of colored transcript, more than the
// default byte limit keeps at 241 columns.
func resizeBenchHistory() []byte {
	var out strings.Builder
	for i := range 30000 {
		fmt.Fprintf(&out, "\x1b[3%dm*\x1b[m row %06d: %s\r\n", i%8, i, strings.Repeat("words that wrap ", 9)[:16*(1+i%9)])
	}
	return []byte(out.String())
}

// BenchmarkRendererResizeWithHistory times a client terminal resize on the
// renderer goroutine for two side-by-side panes with full histories: with
// width_change each step changes the panes' width, which rewraps their
// histories; with height_change the panes keep their width.
func BenchmarkRendererResizeWithHistory(b *testing.B) {
	const width, height = 241, 41
	history := resizeBenchHistory()
	for _, tc := range []struct {
		name  string
		sizes [2][2]int
	}{
		{name: "height_change", sizes: [2][2]int{{width, height}, {width, height - 1}}},
		{name: "width_change", sizes: [2][2]int{{width, height}, {width - 40, height}}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			r := NewWithScrollbackLimit(width, height, proto.ScrollbackLimit{})
			defer r.Close()
			r.HandleLayout(benchLayoutSnapshot(2, width, height-1))
			r.HandlePaneOutput(1, history)
			r.HandlePaneOutput(2, history)
			i := 0
			for b.Loop() {
				i++
				size := tc.sizes[i%2]
				r.Resize(size[0], size[1])
			}
		})
	}
}
