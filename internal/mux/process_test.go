package mux

import (
	"errors"
	"os/exec"
	"testing"
	"time"
)

func TestProcessCommandOutputReturnsStdout(t *testing.T) {
	t.Parallel()

	// The limits are generous: this checks the output, and a loaded machine
	// can take longer than the production 500ms just to start sh.
	out, err := processCommandOutputWithin(30*time.Second, 30*time.Second, "sh", "-c", "printf ok")
	if err != nil {
		t.Fatalf("processCommandOutputWithin() error = %v, want nil", err)
	}
	if got := string(out); got != "ok" {
		t.Fatalf("processCommandOutputWithin() = %q, want %q", got, "ok")
	}
}

func TestProcessCommandOutputTimesOutWhenDescendantKeepsPipeOpen(t *testing.T) {
	t.Parallel()

	// sh exits at once but the backgrounded sleep keeps stdout open. The
	// timeout never fires, so only the short WaitDelay can end the wait well
	// before the sleep does; sh is not killed and gets as long as it needs.
	const timeout = 30 * time.Second
	start := time.Now()
	_, err := processCommandOutputWithin(timeout, 100*time.Millisecond, "sh", "-c", "sleep 30 & printf ok")
	if !errors.Is(err, exec.ErrWaitDelay) {
		t.Fatalf("processCommandOutputWithin() error = %v, want %v", err, exec.ErrWaitDelay)
	}
	if elapsed := time.Since(start); elapsed >= timeout/2 {
		t.Fatalf("processCommandOutputWithin() took %v, want WaitDelay to end it well before %v", elapsed, timeout/2)
	}
}

func TestShellOnlyForegroundChain(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		shellPID  int
		shellName string
		leaderPID int
		names     map[int]string
		parents   map[int]int
		want      bool
	}{
		{
			name:      "empty shell name returns false",
			shellPID:  1,
			shellName: "",
			leaderPID: 2,
			names:     map[int]string{2: "bash"},
			parents:   map[int]int{2: 1},
			want:      false,
		},
		{
			name:      "matching shell-only chain returns true",
			shellPID:  1,
			shellName: "bash",
			leaderPID: 3,
			names:     map[int]string{1: "bash", 2: "bash", 3: "bash"},
			parents:   map[int]int{3: 2, 2: 1},
			want:      true,
		},
		{
			name:      "name mismatch returns false",
			shellPID:  1,
			shellName: "bash",
			leaderPID: 3,
			names:     map[int]string{1: "bash", 2: "bash", 3: "sleep"},
			parents:   map[int]int{3: 2, 2: 1},
			want:      false,
		},
		{
			name:      "missing parent chain returns false",
			shellPID:  1,
			shellName: "bash",
			leaderPID: 3,
			names:     map[int]string{3: "bash"},
			parents:   map[int]int{},
			want:      false,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := shellOnlyForegroundChainWithLookups(
				tt.shellPID,
				tt.shellName,
				tt.leaderPID,
				func(pid int) string { return tt.names[pid] },
				func(pid int) int { return tt.parents[pid] },
			)
			if got != tt.want {
				t.Fatalf("shellOnlyForegroundChainWithLookups(%d, %q, %d) = %v, want %v", tt.shellPID, tt.shellName, tt.leaderPID, got, tt.want)
			}
		})
	}
}

func TestAllNamed(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		names []string
		want  bool
	}{
		{name: "empty group", names: nil, want: true},
		{name: "only shells", names: []string{"bash", "bash"}, want: true},
		{name: "shell running a program", names: []string{"bash", "python3"}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := allNamed(tt.names, "bash"); got != tt.want {
				t.Fatalf("allNamed(%q, bash) = %v, want %v", tt.names, got, tt.want)
			}
		})
	}
}
