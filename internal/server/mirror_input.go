package server

import (
	"fmt"

	mirrorpkg "github.com/weill-labs/amux/internal/server/mirror"
)

// mirrorSnapshotSource is the slice of mirror.Manager the command input paths
// need to tell whether a mirror pane can currently forward input.
type mirrorSnapshotSource interface {
	Snapshot(paneID uint32) (mirrorpkg.Snapshot, bool)
}

// mirrorInputError reports why input written to paneID would be silently
// dropped by the mirror manager, or nil when the pane is not a tracked mirror
// or its mirror is connected to a remote pane.
//
// mirror.Manager.Write deliberately drops input for a mirror that is not
// connected so live keystrokes from an attached client do not produce an error
// per key. Command paths (send-keys, broadcast) call this first instead, so a
// scripted send to a connecting/reconnecting/dead/detached mirror fails loudly
// rather than reporting bytes sent that never reach the remote.
func mirrorInputError(mirrors mirrorSnapshotSource, paneID uint32, paneName string) error {
	if mirrors == nil {
		return nil
	}
	snap, ok := mirrors.Snapshot(paneID)
	if !ok || (snap.State == mirrorpkg.StateConnected && snap.RemotePaneID != 0) {
		return nil
	}
	state := string(snap.State)
	if snap.State == mirrorpkg.StateConnected {
		// Connected without a resolved remote pane: Write still drops input.
		state = "pending"
	}
	if snap.LastError != "" {
		return fmt.Errorf("mirror %s is %s; input not forwarded (last error: %s)", paneName, state, snap.LastError)
	}
	return fmt.Errorf("mirror %s is %s; input not forwarded", paneName, state)
}
