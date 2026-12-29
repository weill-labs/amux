package mux

import (
	"context"
	"os/exec"
	"time"
)

// processTimeout limits how long pgrep/ps subprocess calls can take.
const processTimeout = 500 * time.Millisecond

// processCommandOutput runs short-lived process inspection commands with both a
// context timeout and WaitDelay so inherited stdout pipes cannot wedge waits.
func processCommandOutput(name string, args ...string) ([]byte, error) {
	return processCommandOutputWithin(processTimeout, processTimeout, name, args...)
}

// processCommandOutputWithin runs the command, which is killed once timeout
// passes. waitDelay bounds how long to wait for stdout to close after the
// command exits, for when a descendant inherited the pipe and keeps it open.
func processCommandOutputWithin(timeout, waitDelay time.Duration, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = waitDelay
	return cmd.Output()
}

// ForegroundJobState holds the pane's foreground-job state. Busy/exited waits
// and exited events use this cheap PTY-driven view rather than shell child
// enumeration.
type ForegroundJobState struct {
	Idle                   bool
	IdleSince              time.Time
	ForegroundProcessGroup int
}

// AgentStatus holds the pane's process-level status for JSON capture.
type AgentStatus struct {
	Idle           bool
	IdleSince      time.Time
	CurrentCommand string
}

// shellOnlyForegroundJob reports whether the foreground job is only the shell
// itself: a chain of shell processes back to the pane shell (bash's own fork
// before it execs a command) with no other program in the group. A process
// named like the shell that runs a child program, such as a bash script on
// macOS or `bash -c 'cmd; cmd'`, is a busy job, not an idle shell.
func shellOnlyForegroundJob(shellPID int, shellName string, foregroundPgrp int) bool {
	if !shellOnlyForegroundChain(shellPID, shellName, foregroundPgrp) {
		return false
	}
	names, ok := processGroupMemberNames(foregroundPgrp)
	return !ok || allNamed(names, shellName)
}

func allNamed(names []string, want string) bool {
	for _, name := range names {
		if name != want {
			return false
		}
	}
	return true
}

func shellOnlyForegroundChain(shellPID int, shellName string, foregroundPID int) bool {
	return shellOnlyForegroundChainWithLookups(shellPID, shellName, foregroundPID, processName, processParentID)
}

func shellOnlyForegroundChainWithLookups(shellPID int, shellName string, foregroundPID int, nameForPID func(int) string, parentPIDForPID func(int) int) bool {
	if shellPID <= 0 || foregroundPID <= 0 || shellName == "" {
		return false
	}

	const maxShellChainDepth = 8
	pid := foregroundPID
	for depth := 0; depth < maxShellChainDepth; depth++ {
		if nameForPID(pid) != shellName {
			return false
		}
		if pid == shellPID {
			return true
		}
		parent := parentPIDForPID(pid)
		if parent <= 0 || parent == pid {
			return false
		}
		pid = parent
	}
	return false
}

// ForegroundProcessGroup returns the process group that owns the pane's
// terminal, or 0 when it cannot be read. It is a single ioctl, much cheaper
// than ForegroundJobState.
func (p *Pane) ForegroundProcessGroup() int {
	pgrp, err := p.foregroundProcessGroup()
	if err != nil {
		return 0
	}
	return pgrp
}

// ForegroundJobState reports whether the shell currently owns the terminal
// foreground process group. Safe to call without holding any session-level
// locks.
func (p *Pane) ForegroundJobState() ForegroundJobState {
	shellPid := p.ProcessPid()
	if shellPid == 0 {
		return ForegroundJobState{
			Idle:      true,
			IdleSince: p.createdAt,
		}
	}

	shellPgrp := processGroupID(shellPid)
	if shellPgrp == 0 {
		shellPgrp = shellPid
	}

	foregroundPgrp, err := p.foregroundProcessGroup()
	if err != nil || foregroundPgrp <= 0 {
		foregroundPgrp = shellPgrp
	}

	state := ForegroundJobState{
		ForegroundProcessGroup: foregroundPgrp,
	}
	markIdle := func() {
		state.Idle = true
		state.ForegroundProcessGroup = 0
	}
	if foregroundPgrp == shellPgrp || shellOnlyForegroundJob(shellPid, p.ShellName(), foregroundPgrp) {
		markIdle()
	}

	if state.Idle {
		lastBusySeen := loadUnixTime(&p.lastBusySeenUnix)
		idleSince := loadUnixTime(&p.idleSinceUnix)
		if lastBusySeen.IsZero() {
			state.IdleSince = p.createdAt
		} else if idleSince.IsZero() || idleSince.Before(lastBusySeen) {
			now := time.Now()
			storeUnixTime(&p.idleSinceUnix, now)
			state.IdleSince = now
		} else {
			state.IdleSince = idleSince
		}
	} else {
		storeUnixTime(&p.lastBusySeenUnix, time.Now())
		storeUnixTime(&p.idleSinceUnix, time.Time{})
	}

	return state
}

// AgentStatus reports process-level status for capture/debugging. When idle,
// CurrentCommand reports the shell name. When busy, it reports the foreground
// process-group leader name when available.
func (p *Pane) AgentStatus() AgentStatus {
	state := p.ForegroundJobState()
	status := AgentStatus{
		Idle:      state.Idle,
		IdleSince: state.IdleSince,
	}
	if state.Idle {
		status.CurrentCommand = p.ShellName()
		return status
	}

	status.CurrentCommand = processName(state.ForegroundProcessGroup)
	if status.CurrentCommand == "" {
		status.CurrentCommand = p.ShellName()
	}
	return status
}

func loadUnixTime(v interface{ Load() int64 }) time.Time {
	nano := v.Load()
	if nano == 0 {
		return time.Time{}
	}
	return time.Unix(0, nano)
}

func storeUnixTime(v interface{ Store(int64) }, ts time.Time) {
	if ts.IsZero() {
		v.Store(0)
		return
	}
	v.Store(ts.UnixNano())
}
