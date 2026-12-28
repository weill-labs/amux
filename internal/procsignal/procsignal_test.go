package procsignal

import (
	"fmt"
	"reflect"
	"syscall"
	"testing"
)

// recorder is a Func that only records its calls. Every test in this
// package uses it: none may pass syscall.Kill.
type recorder struct {
	err   error
	calls []string
}

func (r *recorder) send(pid int, sig syscall.Signal) error {
	r.calls = append(r.calls, fmt.Sprintf("pid=%d sig=%d", pid, sig))
	return r.err
}

func TestProcess(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		pid       int
		sendErr   error
		wantErr   bool
		wantCalls []string
	}{
		{name: "one process", pid: 4242, wantCalls: []string{"pid=4242 sig=15"}},
		{name: "send error is returned", pid: 4242, sendErr: syscall.ESRCH, wantErr: true, wantCalls: []string{"pid=4242 sig=15"}},
		{name: "every process the user owns", pid: -1, wantErr: true},
		{name: "a process group", pid: -4242, wantErr: true},
		{name: "own process group", pid: 0, wantErr: true},
		{name: "init or launchd", pid: 1, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := &recorder{err: tt.sendErr}
			err := Process(tt.pid, syscall.SIGTERM, r.send)
			if (err != nil) != tt.wantErr {
				t.Fatalf("Process(%d) error = %v, wantErr %v", tt.pid, err, tt.wantErr)
			}
			if !reflect.DeepEqual(r.calls, tt.wantCalls) {
				t.Fatalf("sent %q, want %q", r.calls, tt.wantCalls)
			}
		})
	}
}

func TestGroup(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		pgrp      int
		wantErr   bool
		wantCalls []string
	}{
		{name: "one process group", pgrp: 4242, wantCalls: []string{"pid=-4242 sig=2"}},
		{name: "group 1 would be pid -1", pgrp: 1, wantErr: true},
		{name: "group 0 would be own group", pgrp: 0, wantErr: true},
		{name: "negative group would be a pid", pgrp: -4242, wantErr: true},
		{name: "negated -1 would be init", pgrp: -1, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := &recorder{}
			err := Group(tt.pgrp, syscall.SIGINT, r.send)
			if (err != nil) != tt.wantErr {
				t.Fatalf("Group(%d) error = %v, wantErr %v", tt.pgrp, err, tt.wantErr)
			}
			if !reflect.DeepEqual(r.calls, tt.wantCalls) {
				t.Fatalf("sent %q, want %q", r.calls, tt.wantCalls)
			}
		})
	}
}

func TestCheckPID(t *testing.T) {
	t.Parallel()

	for _, pid := range []int{-4242, -1, 0, 1} {
		if err := CheckPID(pid); err == nil {
			t.Errorf("CheckPID(%d) = nil, want a refusal", pid)
		}
	}
	if err := CheckPID(2); err != nil {
		t.Errorf("CheckPID(2) = %v, want nil", err)
	}
}
