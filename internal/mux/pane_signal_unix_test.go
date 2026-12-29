//go:build darwin || linux

package mux

import (
	"fmt"
	"os"
	"reflect"
	"syscall"
	"testing"
)

func TestForegroundProcessGroupNilPTMX(t *testing.T) {
	t.Parallel()

	pgrp, err := (&Pane{}).foregroundProcessGroup()
	if err != nil || pgrp != 0 {
		t.Fatalf("foregroundProcessGroup() with nil ptmx = (%d, %v), want (0, nil)", pgrp, err)
	}
}

func TestForegroundProcessGroupNonTTYReturnsError(t *testing.T) {
	t.Parallel()

	// A regular file is not a terminal, so TIOCGPGRP fails with ENOTTY. This
	// exercises the error path without depending on a live PTY.
	f, err := os.CreateTemp(t.TempDir(), "not-a-tty")
	if err != nil {
		t.Fatalf("CreateTemp: %v", err)
	}
	t.Cleanup(func() { _ = f.Close() })

	pane := newPaneWithPTYForTest(f)
	if got := pane.ForegroundProcessGroup(); got != 0 {
		t.Fatalf("ForegroundProcessGroup() on non-tty = %d, want 0", got)
	}
	pgrp, err := pane.foregroundProcessGroup()
	if err == nil {
		t.Fatalf("foregroundProcessGroup() on non-tty = (%d, nil), want error", pgrp)
	}
	if pgrp != 0 {
		t.Fatalf("foregroundProcessGroup() on non-tty pgrp = %d, want 0", pgrp)
	}
}

// signalRecorder is a procsignal.Func that only records its calls. The
// signal tests below use it and never syscall.Kill.
type signalRecorder struct {
	calls []string
}

func (r *signalRecorder) send(pid int, sig syscall.Signal) error {
	r.calls = append(r.calls, fmt.Sprintf("pid=%d sig=%d", pid, sig))
	return nil
}

func TestSignalForeground(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		pgrp      int
		pgrpErr   error
		pid       int
		wantErr   bool
		wantCalls []string
	}{
		{name: "foreground group", pgrp: 4242, pid: 4000, wantCalls: []string{"pid=-4242 sig=2"}},
		{name: "group lookup failed: shell", pgrp: 0, pgrpErr: syscall.ENOTTY, pid: 4000, wantCalls: []string{"pid=4000 sig=2"}},
		{name: "no group: shell", pgrp: 0, pid: 4000, wantCalls: []string{"pid=4000 sig=2"}},
		{name: "no group and no process", pgrp: 0, pid: 0},
		{name: "group 1 is refused, never kill(-1)", pgrp: 1, pid: 4000, wantErr: true},
		{name: "shell pid 1 is refused", pgrp: 0, pid: 1, wantErr: true},
		{name: "negative shell pid is refused", pgrp: 0, pid: -1, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := &signalRecorder{}
			err := signalForeground(tt.pgrp, tt.pgrpErr, tt.pid, syscall.SIGINT, r.send)
			if (err != nil) != tt.wantErr {
				t.Fatalf("signalForeground error = %v, wantErr %v", err, tt.wantErr)
			}
			if !reflect.DeepEqual(r.calls, tt.wantCalls) {
				t.Fatalf("sent %q, want %q", r.calls, tt.wantCalls)
			}
		})
	}
}

func TestSignalShell(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		pid       int
		wantErr   bool
		wantCalls []string
	}{
		{name: "shell process", pid: 4000, wantCalls: []string{"pid=4000 sig=15"}},
		{name: "no process", pid: 0},
		{name: "init or launchd", pid: 1, wantErr: true},
		{name: "every process", pid: -1, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := &signalRecorder{}
			err := signalShell(tt.pid, syscall.SIGTERM, r.send)
			if (err != nil) != tt.wantErr {
				t.Fatalf("signalShell(%d) error = %v, wantErr %v", tt.pid, err, tt.wantErr)
			}
			if !reflect.DeepEqual(r.calls, tt.wantCalls) {
				t.Fatalf("sent %q, want %q", r.calls, tt.wantCalls)
			}
		})
	}
}

func newPaneWithPTYForTest(f *os.File) *Pane {
	p := &Pane{}
	p.ptmx.Store(f)
	return p
}
