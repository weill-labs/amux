package server

import (
	"bytes"
	"context"
	"net"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
)

const respawnWaitTimeout = 10 * time.Second

func TestRespawnCommandRestartsLocalPaneInPlace(t *testing.T) {
	t.Parallel()

	srv, sess, cleanup := newCommandTestSession(t)
	defer cleanup()
	sess.DisablePaneMetaAutoRefresh = true

	startDir := t.TempDir()
	nextDir := t.TempDir()
	startDirResolved := canonicalPathForTest(t, startDir)
	nextDirResolved := canonicalPathForTest(t, nextDir)

	meta := mux.PaneMeta{
		Name:  "pane-1",
		Host:  mux.DefaultHost,
		Color: "f5e0dc",
		Task:  "build",
		KV:    map[string]string{"owner": "lab-593"},
		Dir:   startDir,
	}

	pane := mustCreatePaneWithMeta(t, sess, srv, meta, 80, 23)
	pane.Start()

	window := newTestWindowWithPanes(t, sess, 1, "main", pane)

	serverConn, peerConn := net.Pipe()
	cc := newClientConn(serverConn)
	cc.ID = "client-1"
	defer cc.Close()
	defer peerConn.Close()

	mustSessionMutation(t, sess, func(sess *Session) {
		sess.Windows = []*mux.Window{window}
		sess.ActiveWindowID = window.ID
		sess.Panes = []*mux.Pane{pane}
		sess.ensureClientManager().setClientsForTest(cc)
	})

	mustSeedHistory(t, pane, []string{"base-1", "base-2"})
	pane.FeedOutput([]byte("stale-screen"))
	mustSessionMutation(t, sess, func(sess *Session) {
		sess.findPaneByID(pane.ID).ApplyCwdBranch(nextDir, "feat/respawn")
	})

	oldPID := pane.ProcessPid()
	if oldPID == 0 {
		t.Fatal("old process pid = 0, want live shell")
	}
	waitForProcessCwd(t, oldPID, startDirResolved)

	res := runTestCommand(t, srv, sess, "respawn", "pane-1")
	if res.cmdErr != "" {
		t.Fatalf("respawn cmdErr = %q", res.cmdErr)
	}
	if !strings.Contains(res.output, "Respawned pane-1") {
		t.Fatalf("respawn output = %q, want confirmation", res.output)
	}

	msg := readUntil(t, peerConn, func(msg *proto.Message) bool {
		return msg.Type == proto.MsgTypePaneHistory && msg.PaneID == pane.ID
	})
	if msg.Type != proto.MsgTypePaneHistory {
		t.Fatalf("first broadcast type = %v, want pane history", msg.Type)
	}
	if msg.PaneID != pane.ID {
		t.Fatalf("history pane id = %d, want %d", msg.PaneID, pane.ID)
	}
	if len(msg.History) != 0 {
		t.Fatalf("history after respawn = %#v, want empty", msg.History)
	}

	msg = readUntil(t, peerConn, func(msg *proto.Message) bool {
		return msg.Type == proto.MsgTypePaneOutput && msg.PaneID == pane.ID && bytes.HasPrefix(msg.PaneData, []byte("\x1bc"))
	})
	if msg.Type != proto.MsgTypePaneOutput {
		t.Fatalf("second broadcast type = %v, want pane output", msg.Type)
	}
	if msg.PaneID != pane.ID {
		t.Fatalf("pane output id = %d, want %d", msg.PaneID, pane.ID)
	}

	emu := mux.NewVTEmulatorWithDrainAndScrollback(80, 22, mux.DefaultScrollbackLines)
	if _, err := emu.Write(msg.PaneData); err != nil {
		t.Fatalf("emulator write: %v", err)
	}
	if got := mux.EmulatorContentLines(emu); len(got) != 22 || got[0] != "" {
		t.Fatalf("broadcast respawn screen = %#v, want blank rows", got)
	}
	state := mustSessionQuery(t, sess, func(sess *Session) struct {
		pane        *mux.Pane
		windowPane  *mux.Pane
		history     []string
		content     []string
		activeID    uint32
		zoomedID    uint32
		leadID      uint32
		liveCwd     string
		task        string
		color       string
		kvOwner     string
		processPID  int
		emulatorCol int
		emulatorRow int
	} {
		w := sess.activeWindow()
		cell := w.Root.FindPane(pane.ID)
		p := sess.findPaneByID(pane.ID)
		cols, rows := p.EmulatorSize()
		return struct {
			pane        *mux.Pane
			windowPane  *mux.Pane
			history     []string
			content     []string
			activeID    uint32
			zoomedID    uint32
			leadID      uint32
			liveCwd     string
			task        string
			color       string
			kvOwner     string
			processPID  int
			emulatorCol int
			emulatorRow int
		}{
			pane:        p,
			windowPane:  cell.Pane,
			history:     p.ScrollbackLines(),
			content:     p.ContentLines(),
			activeID:    w.ActivePane.ID,
			zoomedID:    w.ZoomedPaneID,
			leadID:      w.LeadPaneID,
			liveCwd:     p.LiveCwd(),
			task:        p.Meta.Task,
			color:       p.Meta.Color,
			kvOwner:     p.Meta.KV["owner"],
			processPID:  p.ProcessPid(),
			emulatorCol: cols,
			emulatorRow: rows,
		}
	})

	if state.pane == nil {
		t.Fatal("respawned pane missing from session")
	}
	if state.pane == pane {
		t.Fatal("session should replace the old pane pointer")
	}
	if state.windowPane != state.pane {
		t.Fatal("window layout should point at the respawned pane")
	}
	if state.processPID == 0 || state.processPID == oldPID {
		t.Fatalf("respawned process pid = %d, want non-zero new pid (old %d)", state.processPID, oldPID)
	}
	if state.activeID != pane.ID {
		t.Fatalf("active pane id = %d, want %d", state.activeID, pane.ID)
	}
	if state.zoomedID != 0 {
		t.Fatalf("zoomed pane id = %d, want 0", state.zoomedID)
	}
	if state.leadID != 0 {
		t.Fatalf("lead pane id = %d, want 0", state.leadID)
	}
	if state.task != meta.Task || state.color != meta.Color || state.kvOwner != "lab-593" {
		t.Fatalf("respawned metadata = task %q color %q kv owner %q", state.task, state.color, state.kvOwner)
	}
	if state.liveCwd != nextDir {
		t.Fatalf("live cwd after respawn = %q, want %q", state.liveCwd, nextDir)
	}
	if len(state.history) != 0 {
		t.Fatalf("respawned scrollback = %#v, want empty", state.history)
	}
	// The respawned shell can draw its prompt before this query runs, so the
	// screen need not be blank; it must not carry the old pane's output.
	if strings.Contains(strings.Join(state.content, "\n"), "stale-screen") {
		t.Fatalf("respawned content = %#v, want old screen cleared", state.content)
	}
	if state.emulatorCol != 80 || state.emulatorRow != 22 {
		t.Fatalf("respawned emulator size = %dx%d, want 80x22", state.emulatorCol, state.emulatorRow)
	}

	waitForProcessCwd(t, state.processPID, nextDirResolved)
	waitForPaneClosed(t, pane)
	waitForProcessExit(t, oldPID)
}

func TestQueryRespawnTargetCapturesColorProfile(t *testing.T) {
	t.Parallel()

	sess := newSession("test-respawn-target-color-profile")
	stopCrashCheckpointLoop(t, sess)
	t.Cleanup(func() {
		stopSessionBackgroundLoops(t, sess)
	})

	pane := newTestPane(sess, 1, "pane-1")
	window := newTestWindowWithPanes(t, sess, 1, "main", pane)
	client := &clientConn{ID: "client-1", colorProfile: "ANSI256"}

	mustSessionMutation(t, sess, func(sess *Session) {
		sess.launchColorProfile = "TrueColor"
		sess.Windows = []*mux.Window{window}
		sess.ActiveWindowID = window.ID
		sess.Panes = []*mux.Pane{pane}
		sess.ensureClientManager().setClientsForTest(client)
	})

	target, err := queryRespawnTarget(sess, 0, []string{"pane-1"})
	if err != nil {
		t.Fatalf("queryRespawnTarget: %v", err)
	}
	if target.pane != pane {
		t.Fatal("respawn target pane = nil or wrong pane")
	}
	if target.colorProfile != "ANSI256" {
		t.Fatalf("respawn target color profile = %q, want %q", target.colorProfile, "ANSI256")
	}
}

func TestQueryRespawnTargetCapturesStartDir(t *testing.T) {
	t.Parallel()

	sess := newSession("test-respawn-target-start-dir")
	stopCrashCheckpointLoop(t, sess)
	t.Cleanup(func() {
		stopSessionBackgroundLoops(t, sess)
	})

	liveDir := t.TempDir()
	pane := newTestPane(sess, 1, "pane-1")
	window := newTestWindowWithPanes(t, sess, 1, "main", pane)
	mustSessionMutation(t, sess, func(sess *Session) {
		sess.Windows = []*mux.Window{window}
		sess.ActiveWindowID = window.ID
		sess.Panes = []*mux.Pane{pane}
		pane.ApplyCwdBranch(liveDir, "feat/respawn")
	})

	target, err := queryRespawnTarget(sess, 0, []string{"pane-1"})
	if err != nil {
		t.Fatalf("queryRespawnTarget: %v", err)
	}
	if target.startDir != liveDir {
		t.Fatalf("respawn target start dir = %q, want %q", target.startDir, liveDir)
	}
}

func TestQueryRespawnTargetCapturesMetaDir(t *testing.T) {
	t.Parallel()

	metaDir := t.TempDir()
	sess := newSession("test-respawn-target-meta-dir")
	stopCrashCheckpointLoop(t, sess)
	t.Cleanup(func() {
		stopSessionBackgroundLoops(t, sess)
	})

	pane := newTestPane(sess, 1, "pane-1")
	pane.Meta.Dir = metaDir
	window := newTestWindowWithPanes(t, sess, 1, "main", pane)
	mustSessionMutation(t, sess, func(sess *Session) {
		sess.Windows = []*mux.Window{window}
		sess.ActiveWindowID = window.ID
		sess.Panes = []*mux.Pane{pane}
	})

	target, err := queryRespawnTarget(sess, 0, []string{"pane-1"})
	if err != nil {
		t.Fatalf("queryRespawnTarget: %v", err)
	}
	if target.startDir != "" {
		t.Fatalf("respawn target start dir = %q, want empty live cwd", target.startDir)
	}
	if target.metaDir != metaDir {
		t.Fatalf("respawn target meta dir = %q, want %q", target.metaDir, metaDir)
	}
}

func mustCreatePaneWithMeta(t *testing.T, sess *Session, srv *Server, meta mux.PaneMeta, cols, rows int) *mux.Pane {
	t.Helper()

	pane, err := enqueueSessionQueryOnState(sess.context(), sess, func(sess *Session) (*mux.Pane, error) {
		return sess.createPaneWithMeta(srv, meta, cols, rows)
	})
	if err != nil {
		t.Fatalf("enqueueSessionQuery(createPaneWithMeta): %v", err)
	}
	return pane
}

func waitForProcessCwd(t *testing.T, pid int, want string) {
	t.Helper()

	waitUntilRespawn(t, respawnWaitTimeout, func() bool {
		return mux.PaneCwd(pid) == want
	}, func() string {
		return strconv.Quote(mux.PaneCwd(pid))
	})
}

func waitForProcessExit(t *testing.T, pid int) {
	t.Helper()

	waitUntilRespawn(t, respawnWaitTimeout, func() bool {
		return syscall.Kill(pid, 0) != nil
	})
}

func waitForPaneClosed(t *testing.T, pane *mux.Pane) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), respawnWaitTimeout)
	defer cancel()

	if err := pane.WaitClosed(ctx); err != nil {
		t.Fatalf("timed out waiting for pane close: %v", err)
	}
}

func waitUntilRespawn(t *testing.T, timeout time.Duration, cond func() bool, detailFns ...func() string) {
	t.Helper()

	if cond() {
		return
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-timer.C:
			if len(detailFns) == 0 || detailFns[0] == nil {
				t.Fatal("timed out waiting for condition")
			}
			t.Fatalf("timed out waiting for condition; latest=%s", detailFns[0]())
		case <-ticker.C:
			if cond() {
				return
			}
		}
	}
}

func canonicalPathForTest(t *testing.T, path string) string {
	t.Helper()

	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return filepath.Clean(path)
	}
	return filepath.Clean(resolved)
}

// Respawn builds the replacement pane off the event loop, and launching
// it writes reserved keys into the metadata's KV map. The target must
// carry its own copy of the pane's metadata: sharing the live pane's KV
// map raced the event loop's layout snapshots (a concurrent map write).
func TestQueryRespawnTargetSnapshotsPaneMetaWithoutSharingIt(t *testing.T) {
	t.Parallel()

	_, sess, cleanup := newCommandTestSession(t)
	defer cleanup()

	pane := newTestPane(sess, 1, "pane-1")
	mustSessionMutation(t, sess, func(sess *Session) {
		pane.Meta.Task = "build"
		pane.Meta.KV = map[string]string{"owner": "lab-593"}
		pane.SetMetaManualBranch(true)
	})
	w := newTestWindowWithPanes(t, sess, 1, "main", pane)
	setSessionLayoutForTest(t, sess, w.ID, []*mux.Window{w}, pane)

	target, err := queryRespawnTarget(sess, 0, []string{"pane-1"})
	if err != nil {
		t.Fatalf("queryRespawnTarget: %v", err)
	}
	if got, want := target.meta.KV, map[string]string{"owner": "lab-593"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("target.meta.KV = %v, want %v", got, want)
	}
	if !target.manualBranch {
		t.Fatal("target.manualBranch = false, want the pane's manual-branch flag")
	}

	target.meta.KV["task"] = "build"
	got := mustSessionQuery(t, sess, func(sess *Session) map[string]string {
		return mux.CloneMetaKV(sess.findPaneByID(pane.ID).Meta.KV)
	})
	if want := map[string]string{"owner": "lab-593"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("pane Meta.KV after writing the target's copy = %v, want %v unchanged", got, want)
	}
}
