//go:build darwin || linux

package mux

import (
	"errors"
	"os"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/weill-labs/amux/internal/procsignal"
)

// foregroundProcessGroup returns the foreground process group of the pane's
// terminal via TIOCGPGRP on the PTY master. The master fd is required: macOS
// rejects TIOCGPGRP with ENOTTY on a freshly opened slave path (it is already
// the controlling terminal of the shell's session), so reading the master is
// the only portable approach across darwin and linux.
//
// Callers run on other goroutines (crash checkpoints, capture, wait idle)
// while Close detaches and closes the master, so the ioctl goes through
// withPTYFd: it never runs on a closed (and possibly reused) fd.
func (p *Pane) foregroundProcessGroup() (int, error) {
	var (
		pgrp     int
		ioctlErr error
	)
	err := p.withPTYFd(func(_ *os.File, fd uintptr) {
		pgrp, ioctlErr = unix.IoctlGetInt(int(fd), unix.TIOCGPGRP)
	})
	if errors.Is(err, errPaneNoPTY) {
		return 0, nil
	}
	if err == nil {
		err = ioctlErr
	}
	if err != nil {
		return 0, err
	}
	return pgrp, nil
}

// SignalForegroundProcessGroup sends sig to the pane's foreground job, falling
// back to the shell process when no foreground process group is available.
func (p *Pane) SignalForegroundProcessGroup(sig syscall.Signal) error {
	pgrp, err := p.foregroundProcessGroup()
	return signalForeground(pgrp, err, p.ProcessPid(), sig, syscall.Kill)
}

// SignalProcess sends sig directly to the pane's shell process.
func (p *Pane) SignalProcess(sig syscall.Signal) error {
	return signalShell(p.ProcessPid(), sig, syscall.Kill)
}

// signalForeground sends sig to foreground process group pgrp when the
// lookup found one, and otherwise to the shell process pid. A group of 1
// is refused rather than sent as kill(-1), which would signal every
// process the user owns.
func signalForeground(pgrp int, pgrpErr error, pid int, sig syscall.Signal, send procsignal.Func) error {
	if pgrpErr == nil && pgrp > 0 {
		return procsignal.Group(pgrp, sig, send)
	}
	return signalShell(pid, sig, send)
}

// signalShell sends sig to the shell process pid. A pane with no process
// has pid 0, which is not an error; pid 1 and negative pids are refused.
func signalShell(pid int, sig syscall.Signal, send procsignal.Func) error {
	if pid == 0 {
		return nil
	}
	return procsignal.Process(pid, sig, send)
}
