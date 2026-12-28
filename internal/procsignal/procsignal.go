// Package procsignal sends signals only to pids that name one ordinary
// process.
//
// kill(2) reads its pid argument as more than a process ID: 0 is the
// caller's own process group, -1 is every process the caller may signal (on
// a desktop, the user's whole session), and any other negative value is a
// process group. 1 is init or launchd. A pid or process group that comes
// from a stale, zero or wrongly negated value can therefore signal far more
// than intended: on 2026-12-15 a test that called kill(-1, SIGTERM) took
// down the user's session. Every signal amux sends goes through Process or
// Group, which refuse those values before calling the injected Func.
package procsignal

import (
	"fmt"
	"syscall"
)

// Func sends sig to pid with kill(2) semantics. Production passes
// syscall.Kill; tests pass a fake that only records its calls, and never
// syscall.Kill itself.
type Func func(pid int, sig syscall.Signal) error

// CheckPID returns an error unless pid names one ordinary process: it
// refuses 1 and every value kill(2) reads as more than one process.
func CheckPID(pid int) error {
	if pid <= 1 {
		return fmt.Errorf("refusing to signal pid %d: it does not name a single process", pid)
	}
	return nil
}

// Process sends sig to the single process pid through send.
func Process(pid int, sig syscall.Signal, send Func) error {
	if err := CheckPID(pid); err != nil {
		return err
	}
	return send(pid, sig)
}

// Group sends sig to process group pgrp through send, as kill(-pgrp, sig).
// It refuses pgrp <= 1, so it can never send to pid 0, -1 or a positive pid.
func Group(pgrp int, sig syscall.Signal, send Func) error {
	if pgrp <= 1 {
		return fmt.Errorf("refusing to signal process group %d: it does not name a single process group", pgrp)
	}
	return send(-pgrp, sig)
}
