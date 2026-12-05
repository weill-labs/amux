//go:build !darwin && !linux

package mux

import "syscall"

const paneReadPauseSupported = false

func waitPTYReadable(syscall.RawConn, int) (bool, error) {
	return false, nil
}
