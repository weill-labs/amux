package agentsession

import (
	"testing"
	"time"
)

func TestParseProcStatStart(t *testing.T) {
	t.Parallel()

	const procStat = "cpu  1 2 3\nbtime 1765000000\nprocesses 42\n"
	// Fields after the command: state(3) ... starttime(22) = 12345 ticks.
	const stat = "4242 (co de) (x)) S 1 4242 4242 0 -1 4194560 100 0 0 0 1 2 0 0 20 0 1 0 12345 1000 100"
	tests := []struct {
		name     string
		stat     string
		procStat string
		want     time.Time
		wantOK   bool
	}{
		{
			name:     "start after boot",
			stat:     stat,
			procStat: procStat,
			want:     time.Unix(1765000000, 0).Add(123450 * time.Millisecond),
			wantOK:   true,
		},
		{name: "no command", stat: "4242 S 1", procStat: procStat},
		{name: "short stat", stat: "4242 (codex) S 1 2", procStat: procStat},
		{name: "bad ticks", stat: "4242 (codex) S 1 4242 4242 0 -1 4194560 100 0 0 0 1 2 0 0 20 0 1 0 x 1000", procStat: procStat},
		{name: "no btime", stat: stat, procStat: "cpu 1 2 3\n"},
		{name: "bad btime", stat: stat, procStat: "btime soon\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, ok := parseProcStatStart(tt.stat, tt.procStat)
			if ok != tt.wantOK || !got.Equal(tt.want) {
				t.Fatalf("parseProcStatStart() = %v, %v, want %v, %v", got, ok, tt.want, tt.wantOK)
			}
		})
	}
}
