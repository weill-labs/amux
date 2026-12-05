package server

import (
	"strings"
	"testing"

	"github.com/weill-labs/amux/internal/checkpoint"
	"github.com/weill-labs/amux/internal/config"
	"github.com/weill-labs/amux/internal/mux"
	mirrorpkg "github.com/weill-labs/amux/internal/server/mirror"
)

type fakeMirrorSnapshots map[uint32]mirrorpkg.Snapshot

func (f fakeMirrorSnapshots) Snapshot(paneID uint32) (mirrorpkg.Snapshot, bool) {
	snap, ok := f[paneID]
	return snap, ok
}

func TestMirrorInputError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		mirrors mirrorSnapshotSource
		want    string
	}{
		{name: "no mirror manager", mirrors: nil},
		{name: "untracked pane", mirrors: fakeMirrorSnapshots{}},
		{
			name:    "connected",
			mirrors: fakeMirrorSnapshots{7: {State: mirrorpkg.StateConnected, RemotePaneID: 3}},
		},
		{
			name:    "connected without remote pane",
			mirrors: fakeMirrorSnapshots{7: {State: mirrorpkg.StateConnected}},
			want:    "mirror pane-7 is pending; input not forwarded",
		},
		{
			name:    "connecting",
			mirrors: fakeMirrorSnapshots{7: {State: mirrorpkg.StateConnecting}},
			want:    "mirror pane-7 is connecting; input not forwarded",
		},
		{
			name:    "reconnecting with last error",
			mirrors: fakeMirrorSnapshots{7: {State: mirrorpkg.StateReconnecting, LastError: "dial: refused"}},
			want:    "mirror pane-7 is reconnecting; input not forwarded (last error: dial: refused)",
		},
		{
			name:    "dead",
			mirrors: fakeMirrorSnapshots{7: {State: mirrorpkg.StateDead}},
			want:    "mirror pane-7 is dead; input not forwarded",
		},
		{
			name:    "detached",
			mirrors: fakeMirrorSnapshots{7: {State: mirrorpkg.StateDetached}},
			want:    "mirror pane-7 is detached; input not forwarded",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := ""
			if err := mirrorInputError(tt.mirrors, 7, "pane-7"); err != nil {
				got = err.Error()
			}
			if got != tt.want {
				t.Fatalf("mirrorInputError() = %q, want %q", got, tt.want)
			}
		})
	}
}

// trackUnconfiguredMirror registers pane with the session's mirror manager
// against a host that is not configured, leaving the mirror stuck in the
// connecting state with nothing forwarded to a remote.
func trackUnconfiguredMirror(t *testing.T, sess *Session, pane *mux.Pane) {
	t.Helper()
	if err := sess.mirror.Track(pane, checkpoint.RemoteRef{Host: "unconfigured-host", PaneName: "pane-9"}); err != nil {
		t.Fatalf("Track: %v", err)
	}
}

func TestCmdSendKeysToDisconnectedMirrorFailsLoudly(t *testing.T) {
	t.Parallel()

	writes := make(chan string, 4)
	srv, sess, pane, cleanup := setupSendKeysWaitIdleTestPane(t, func(data []byte) (int, error) {
		writes <- string(data)
		return len(data), nil
	})
	defer cleanup()
	trackUnconfiguredMirror(t, sess, pane)

	res := runTestCommand(t, srv, sess, "send-keys", "pane-1", "make test", "Enter")

	want := `mirror pane-1 is connecting; input not forwarded (last error: remote host "unconfigured-host" is not configured)`
	if res.cmdErr != want {
		t.Fatalf("send-keys cmdErr = %q, want %q (output %q)", res.cmdErr, want, res.output)
	}
	if len(writes) != 0 {
		t.Fatalf("send-keys wrote %d chunks to a disconnected mirror, want none", len(writes))
	}
}

func TestCmdBroadcastSkipsDisconnectedMirrorAndFailsLoudly(t *testing.T) {
	t.Parallel()

	srv, sess, cleanup := newCommandTestSession(t)
	defer cleanup()

	localWrites := make(chan string, 4)
	mirrorWrites := make(chan string, 4)
	newPane := func(id uint32, name string, writes chan string) *mux.Pane {
		return sess.ownPane(newProxyPane(id, mux.PaneMeta{
			Name:  name,
			Host:  mux.DefaultHost,
			Color: config.AccentColor(id - 1),
		}, 80, 23, sess.paneOutputCallback(), sess.paneExitCallback(), func(data []byte) (int, error) {
			writes <- string(data)
			return len(data), nil
		}))
	}
	local := newPane(1, "pane-1", localWrites)
	mirrored := newPane(2, "pane-2", mirrorWrites)
	w := newTestWindowWithPanes(t, sess, 1, "main", local, mirrored)
	setSessionLayoutForTest(t, sess, w.ID, []*mux.Window{w}, local, mirrored)
	trackUnconfiguredMirror(t, sess, mirrored)

	res := runTestCommand(t, srv, sess, "broadcast", "--panes", "pane-1,pane-2", "hi")

	want := "broadcast: sent 2 bytes to pane-1; input not forwarded to 1/2 panes: " +
		`mirror pane-2 is connecting; input not forwarded (last error: remote host "unconfigured-host" is not configured)`
	if res.cmdErr != want {
		t.Fatalf("broadcast cmdErr = %q, want %q (output %q)", res.cmdErr, want, res.output)
	}
	if got := <-localWrites; got != "hi" {
		t.Fatalf("local pane write = %q, want %q", got, "hi")
	}
	if len(mirrorWrites) != 0 {
		t.Fatalf("broadcast wrote %d chunks to a disconnected mirror, want none", len(mirrorWrites))
	}
}

func TestCmdBroadcastAllDisconnectedMirrorsFailsLoudly(t *testing.T) {
	t.Parallel()

	srv, sess, pane, cleanup := setupSendKeysWaitIdleTestPane(t, nil)
	defer cleanup()
	trackUnconfiguredMirror(t, sess, pane)

	res := runTestCommand(t, srv, sess, "broadcast", "--panes", "pane-1", "hi")

	if !strings.HasPrefix(res.cmdErr, "broadcast: input not forwarded to 1/1 panes: mirror pane-1 is connecting") {
		t.Fatalf("broadcast cmdErr = %q, want all-skipped error (output %q)", res.cmdErr, res.output)
	}
}
