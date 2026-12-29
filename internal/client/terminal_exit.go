package client

import (
	"time"

	"golang.org/x/sys/unix"
)

const (
	// terminalExitGrace is how long a signalled client lets its terminal
	// take the remaining output, including the sequences that restore it.
	terminalExitGrace = time.Second
	// terminalDiscardLimit bounds the wait for a blocked write to finish
	// once its output is being thrown away.
	terminalDiscardLimit = time.Second
	terminalExitPoll     = 5 * time.Millisecond
)

// terminalOutput is the kernel's queue of output the terminal has not read.
type terminalOutput interface {
	pending() (int, error)
	discard() error
}

// leaveTerminal runs restore, which writes to the terminal, and returns once
// the process can exit without waiting on that terminal.
//
// A terminal whose window has closed can stop reading while its tty stays
// open. Output already being written then blocks forever, and restore blocks
// behind it. Exiting anyway is not enough: macOS holds an exiting process
// until its queued tty output drains. So a terminal that has not caught up
// within grace has its output discarded, which also frees the blocked write.
func leaveTerminal(restore func(), out terminalOutput, grace, discardLimit time.Duration) {
	restored := make(chan struct{})
	go func() {
		defer close(restored)
		restore()
	}()

	poll := time.NewTicker(terminalExitPoll)
	defer poll.Stop()

	graceOver := time.After(grace)
	for waiting := true; waiting; {
		select {
		case <-graceOver:
			waiting = false
		case <-poll.C:
			if isClosed(restored) && outputGone(out) {
				return
			}
		}
	}

	giveUp := time.After(discardLimit)
	for {
		// Check before discarding: a write that finishes in between has its
		// output discarded too.
		done := isClosed(restored)
		if out.discard() != nil || done {
			return
		}
		select {
		case <-giveUp:
			return
		case <-restored:
		case <-poll.C:
		}
	}
}

// outputGone reports whether nothing is queued for the terminal. An error
// means the terminal itself is gone.
func outputGone(out terminalOutput) bool {
	n, err := out.pending()
	return err != nil || n == 0
}

func isClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// ttyOutput is the terminalOutput of a tty file descriptor.
type ttyOutput int

func (fd ttyOutput) pending() (int, error) {
	return unix.IoctlGetInt(int(fd), unix.TIOCOUTQ)
}

func (fd ttyOutput) discard() error {
	return discardTTYOutput(int(fd))
}
