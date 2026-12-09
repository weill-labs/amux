//go:build !darwin && !linux

package mux

func processGroupMemberNames(int) ([]string, bool) {
	return nil, false
}
