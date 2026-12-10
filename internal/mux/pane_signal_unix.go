//go:build darwin || linux

package mux

import (
	"syscall"

	"golang.org/x/sys/unix"
)

// foregroundProcessGroup returns the foreground process group of the pane's
// terminal via TIOCGPGRP on the PTY master. The master fd is required: macOS
// rejects TIOCGPGRP with ENOTTY on a freshly opened slave path (it is already
// the controlling terminal of the shell's session), so reading the master is
// the only portable approach across darwin and linux.
//
// The master is read on the pane actor, which owns it: callers run on other
// goroutines (crash checkpoints, capture, wait idle) while Close detaches the
// master on the actor and then closes it. On the actor the ioctl runs either
// before the detach or sees nil after it, never on a closed (and possibly
// reused) fd.
func (p *Pane) foregroundProcessGroup() (int, error) {
	type result struct {
		pgrp int
		err  error
	}
	r := paneActorValue(p, func() result {
		if p.ptmx == nil {
			return result{}
		}
		pgrp, err := unix.IoctlGetInt(int(p.ptmx.Fd()), unix.TIOCGPGRP)
		if err != nil {
			return result{err: err}
		}
		return result{pgrp: pgrp}
	})
	return r.pgrp, r.err
}

// SignalForegroundProcessGroup sends sig to the pane's foreground job, falling
// back to the shell process when no foreground process group is available.
func (p *Pane) SignalForegroundProcessGroup(sig syscall.Signal) error {
	pgrp, err := p.foregroundProcessGroup()
	if err == nil && pgrp > 0 {
		return syscall.Kill(-pgrp, sig)
	}
	return p.SignalProcess(sig)
}

// SignalProcess sends sig directly to the pane's shell process.
func (p *Pane) SignalProcess(sig syscall.Signal) error {
	pid := p.ProcessPid()
	if pid == 0 {
		return nil
	}
	return syscall.Kill(pid, sig)
}
