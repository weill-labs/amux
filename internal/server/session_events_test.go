package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/auditlog"
	"github.com/weill-labs/amux/internal/checkpoint"
	"github.com/weill-labs/amux/internal/eventloop"
	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
	"github.com/weill-labs/amux/internal/render"
	metacmd "github.com/weill-labs/amux/internal/server/commands/meta"
)

func TestHandleAttachAndResizeThroughSessionQueue(t *testing.T) {
	t.Parallel()

	sess := newSession("test-attach-resize")
	stopCrashCheckpointLoop(t, sess)
	pane := newProxyPane(1, mux.PaneMeta{
		Name:  "pane-1",
		Host:  mux.DefaultHost,
		Color: "f5e0dc",
	}, 80, 23, nil, nil, func(data []byte) (int, error) { return len(data), nil })
	pane.FeedOutput([]byte("hello from pane"))

	w := mux.NewWindow(pane, 80, 24-render.GlobalBarHeight)
	w.ID = 1
	w.Name = "window-1"
	sess.Windows = []*mux.Window{w}
	sess.ActiveWindowID = w.ID
	sess.Panes = []*mux.Pane{pane}

	srv := &Server{sessions: map[string]*Session{sess.Name: sess}}
	serverConn, peerConn := net.Pipe()
	defer peerConn.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.handleAttach(newClientConn(serverConn), &Message{
			Type:    MsgTypeAttach,
			Session: sess.Name,
			Cols:    80,
			Rows:    24,
		})
	}()

	msg := readMsgWithTimeout(t, peerConn)
	if msg.Type != MsgTypeLayout {
		t.Fatalf("first message type = %v, want layout", msg.Type)
	}
	if msg.Layout == nil || msg.Layout.Width != 80 || msg.Layout.Height != 23 {
		t.Fatalf("initial layout size = %dx%d, want 80x23", msg.Layout.Width, msg.Layout.Height)
	}

	msg = readMsgWithTimeout(t, peerConn)
	if msg.Type != MsgTypePaneOutput {
		t.Fatalf("second message type = %v, want pane output", msg.Type)
	}
	if msg.PaneID != pane.ID {
		t.Fatalf("pane output id = %d, want %d", msg.PaneID, pane.ID)
	}
	if !bytes.Contains(msg.PaneData, []byte("hello from pane")) {
		t.Fatalf("pane output = %q, want rendered content", msg.PaneData)
	}

	// handleAttach broadcasts a post-attach layout after the initial snapshot.
	readUntil(t, peerConn, func(msg *Message) bool {
		return msg.Type == MsgTypeLayout && msg.Layout != nil &&
			msg.Layout.Width == 80 && msg.Layout.Height == 23
	})

	if err := writeMsgOnConn(peerConn, &Message{Type: MsgTypeResize, Cols: 100, Rows: 30}); err != nil {
		t.Fatalf("WriteMsg resize: %v", err)
	}

	resized := readUntil(t, peerConn, func(msg *Message) bool {
		return msg.Type == MsgTypeLayout && msg.Layout != nil &&
			msg.Layout.Width == 100 && msg.Layout.Height == 29
	})
	if resized.Layout.ActiveWindowID != w.ID {
		t.Fatalf("active window id = %d, want %d", resized.Layout.ActiveWindowID, w.ID)
	}

	if err := writeMsgOnConn(peerConn, &Message{Type: MsgTypeDetach}); err != nil {
		t.Fatalf("WriteMsg detach: %v", err)
	}

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("handleAttach did not exit after detach")
	}
}

func TestHandleAttachEventEmitsClientConnect(t *testing.T) {
	t.Parallel()

	sess := newSession("test-attach-connect-event")
	stopCrashCheckpointLoop(t, sess)
	defer stopSessionBackgroundLoops(t, sess)

	pane := newProxyPane(1, mux.PaneMeta{
		Name:  "pane-1",
		Host:  mux.DefaultHost,
		Color: "f5e0dc",
	}, 80, 23, nil, nil, func(data []byte) (int, error) { return len(data), nil })
	w := mux.NewWindow(pane, 80, 24-render.GlobalBarHeight)
	w.ID = 1
	w.Name = "window-1"
	sess.Windows = []*mux.Window{w}
	sess.ActiveWindowID = w.ID
	sess.Panes = []*mux.Pane{pane}

	res := sess.enqueueEventSubscribe(sess.context(), eventFilter{Types: []string{EventClientConnect}}, false)
	defer sess.enqueueEventUnsubscribe(res.sub)

	cc := &clientConn{ID: "client-1", inputIdle: true}
	attachRes := sess.enqueueAttachClient(&Server{}, cc, 80, 24)
	if attachRes.err != nil {
		t.Fatalf("enqueueAttachClient: %v", attachRes.err)
	}

	select {
	case data := <-res.sub.Ch:
		var ev Event
		if err := json.Unmarshal(data, &ev); err != nil {
			t.Fatalf("json.Unmarshal: %v", err)
		}
		if ev.Type != EventClientConnect || ev.ClientID != cc.ID {
			t.Fatalf("connect event = %+v, want client-connect for %s", ev, cc.ID)
		}
	case <-time.After(time.Second):
		t.Fatal("client-connect event was not emitted")
	}
}

func TestHandleAttachSendsPaneHistoryBeforePaneOutput(t *testing.T) {
	t.Parallel()

	sess := newSession("test-attach-history")
	stopCrashCheckpointLoop(t, sess)
	pane := newProxyPane(1, mux.PaneMeta{
		Name:  "pane-1",
		Host:  mux.DefaultHost,
		Color: "f5e0dc",
	}, 80, 2, nil, nil, func(data []byte) (int, error) { return len(data), nil })
	pane.FeedOutput([]byte("line-1\r\nline-2\r\nline-3\r\nline-4\r\n"))

	w := mux.NewWindow(pane, 80, 3)
	w.ID = 1
	w.Name = "window-1"
	sess.Windows = []*mux.Window{w}
	sess.ActiveWindowID = w.ID
	sess.Panes = []*mux.Pane{pane}

	srv := &Server{sessions: map[string]*Session{sess.Name: sess}}
	serverConn, peerConn := net.Pipe()
	defer peerConn.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.handleAttach(newClientConn(serverConn), &Message{
			Type:    MsgTypeAttach,
			Session: sess.Name,
			Cols:    80,
			Rows:    24,
		})
	}()

	if msg := readMsgWithTimeout(t, peerConn); msg.Type != MsgTypeLayout {
		t.Fatalf("first message type = %v, want layout", msg.Type)
	}

	msg := readMsgWithTimeout(t, peerConn)
	if msg.Type != MsgTypePaneHistory {
		t.Fatalf("second message type = %v, want pane history", msg.Type)
	}
	if msg.PaneID != pane.ID {
		t.Fatalf("history pane id = %d, want %d", msg.PaneID, pane.ID)
	}
	if len(msg.History) == 0 || msg.History[0] != "line-1" {
		t.Fatalf("history = %#v, want oldest line retained", msg.History)
	}

	msg = readMsgWithTimeout(t, peerConn)
	if msg.Type != MsgTypePaneOutput {
		t.Fatalf("third message type = %v, want pane output", msg.Type)
	}
	if !bytes.Contains(msg.PaneData, []byte("line-4")) {
		t.Fatalf("pane output = %q, want latest screen content", msg.PaneData)
	}

	readUntil(t, peerConn, func(msg *Message) bool {
		return msg.Type == MsgTypeLayout && msg.Layout != nil &&
			msg.Layout.Width == 80 && msg.Layout.Height == 23
	})

	if err := writeMsgOnConn(peerConn, &Message{Type: MsgTypeDetach}); err != nil {
		t.Fatalf("WriteMsg detach: %v", err)
	}

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("handleAttach did not exit after detach")
	}
}

func TestHandleAttachOnlySendsPaneHistoryForActiveWindowPanes(t *testing.T) {
	t.Parallel()

	srv, sess, cleanup := newCommandTestSession(t)
	defer cleanup()

	pane1 := newAttachTestPane(sess, 1, "pane-1", 80, 2)
	pane1.FeedOutput([]byte("pane-1-a\r\npane-1-b\r\npane-1-c\r\n"))

	pane2 := newAttachTestPane(sess, 2, "pane-2", 80, 2)
	pane2.FeedOutput([]byte("pane-2-a\r\npane-2-b\r\npane-2-c\r\n"))

	w1 := mux.NewWindow(pane1, 80, 3)
	w1.ID = 1
	w1.Name = "window-1"

	w2 := mux.NewWindow(pane2, 80, 3)
	w2.ID = 2
	w2.Name = "window-2"

	if err := setAttachTestLayout(sess, []*mux.Window{w1, w2}, w1.ID, []*mux.Pane{pane1, pane2}); err != nil {
		t.Fatalf("setAttachTestLayout: %v", err)
	}

	serverConn, peerConn := net.Pipe()
	defer peerConn.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.handleAttach(newClientConn(serverConn), &Message{
			Type:    MsgTypeAttach,
			Session: sess.Name,
			Cols:    80,
			Rows:    4,
		})
	}()

	if msg := readMsgWithTimeout(t, peerConn); msg.Type != MsgTypeLayout {
		t.Fatalf("first message type = %v, want layout", msg.Type)
	}

	msg := readMsgWithTimeout(t, peerConn)
	if msg.Type != MsgTypePaneHistory {
		t.Fatalf("second message type = %v, want pane history", msg.Type)
	}
	if msg.PaneID != pane1.ID {
		t.Fatalf("history pane id = %d, want %d", msg.PaneID, pane1.ID)
	}

	msg = readMsgWithTimeout(t, peerConn)
	if msg.Type != MsgTypePaneOutput {
		t.Fatalf("third message type = %v, want pane output", msg.Type)
	}
	if msg.PaneID != pane1.ID {
		t.Fatalf("first pane output id = %d, want %d", msg.PaneID, pane1.ID)
	}

	msg = readMsgWithTimeout(t, peerConn)
	if msg.Type != MsgTypePaneOutput {
		t.Fatalf("fourth message type = %v, want pane output for hidden window pane", msg.Type)
	}
	if msg.PaneID != pane2.ID {
		t.Fatalf("hidden pane output id = %d, want %d", msg.PaneID, pane2.ID)
	}
	if !bytes.Contains(msg.PaneData, []byte("pane-2-c")) {
		t.Fatalf("hidden pane output = %q, want latest hidden pane screen", msg.PaneData)
	}

	readUntil(t, peerConn, func(msg *Message) bool {
		return msg.Type == MsgTypeLayout && msg.Layout != nil && msg.Layout.ActiveWindowID == w1.ID
	})

	if err := writeMsgOnConn(peerConn, &Message{Type: MsgTypeDetach}); err != nil {
		t.Fatalf("WriteMsg detach: %v", err)
	}

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("handleAttach did not exit after detach")
	}
}

func TestEnqueueLiveInputPaneResolvesFreshSessionPane(t *testing.T) {
	t.Parallel()

	sess := newSession("test-live-input-pane-fresh-session")
	stopCrashCheckpointLoop(t, sess)
	defer stopSessionBackgroundLoops(t, sess)

	writes := make(chan []byte, 1)
	pane := newProxyPane(1, mux.PaneMeta{
		Name:  "pane-1",
		Host:  mux.DefaultHost,
		Color: "f5e0dc",
	}, 80, 23, nil, nil, func(data []byte) (int, error) {
		writes <- append([]byte(nil), data...)
		return len(data), nil
	})
	w := mux.NewWindow(pane, 80, 24-render.GlobalBarHeight)
	w.ID = 1
	w.Name = "window-1"

	sess.Windows = []*mux.Window{w}
	sess.ActiveWindowID = w.ID
	sess.Panes = []*mux.Pane{pane}
	sess.refreshInputTarget()

	if ok := sess.enqueueLiveInputPane(pane.ID, []byte("hello")); !ok {
		t.Fatal("enqueueLiveInputPane returned false")
	}

	select {
	case got := <-writes:
		if string(got) != "hello" {
			t.Fatalf("pane write = %q, want hello", string(got))
		}
	case <-time.After(time.Second):
		t.Fatal("targeted live input did not reach the fresh-session pane")
	}
}

func TestSessionEventCommandReportsActionType(t *testing.T) {
	t.Parallel()

	got := (sessionEventCommand{sessionAction: liveInputEvent{}}).EventLoopCommandType()
	if !strings.Contains(got, "liveInputEvent") {
		t.Fatalf("EventLoopCommandType() = %q, want liveInputEvent", got)
	}
}

func TestSessionWatchdogTimeoutConfigUsesSessionOverride(t *testing.T) {
	t.Parallel()

	sess := &Session{SessionEventWatchdogTimeout: 75 * time.Millisecond}
	if got := sess.EventLoopWatchdogTimeout(); got != 75*time.Millisecond {
		t.Fatalf("EventLoopWatchdogTimeout() = %v, want 75ms", got)
	}
}

func TestSessionWatchdogSnapshotCapturesSessionName(t *testing.T) {
	t.Parallel()

	sess := &Session{Name: "snapshot-before-handle"}
	got := sess.EventLoopWatchdogSnapshot()
	sess.Name = "snapshot-during-handle"

	if got.StateName != "snapshot-before-handle" {
		t.Fatalf("EventLoopWatchdogSnapshot().StateName = %q, want pre-handle session name", got.StateName)
	}
}

func TestSessionWatchdogTimeoutTriggersRecoveryAction(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("AMUX_WATCHDOG_RECOVERY_ATTEMPTS", "")
	t.Setenv("AMUX_WATCHDOG_RECOVERY_FIRST_UNIX", "")

	socketPath := filepath.Join(t.TempDir(), "watchdog-recovery.sock")
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer listener.Close()

	sess := newSession("watchdog-timeout-test")
	sess.logger = auditlog.Discard()
	stopCrashCheckpointLoop(t, sess)
	t.Cleanup(func() {
		stopSessionBackgroundLoops(t, sess)
	})

	mustSessionMutation(t, sess, func(sess *Session) {
		pane := newTestPane(sess, 1, "pane-1")
		window := newTestWindowWithPanes(t, sess, 1, "window-1", pane)
		seedSessionPanesForTest(sess, pane)
		sess.Windows = []*mux.Window{window}
		sess.ActiveWindowID = window.ID
		sess.windowCounter.Store(1)
		sess.refreshInputTarget()
	})

	execCalled := make(chan []string, 1)
	shutdownDone := make(chan struct{})
	srv := &Server{
		listener:              listener,
		sessions:              map[string]*Session{sess.Name: sess},
		sockPath:              socketPath,
		shutdownDone:          shutdownDone,
		ResolveReloadExecPath: func() (string, error) { return "/bin/amux-test", nil },
		watchdogRecoveryExec: func(_ string, _ []string, env []string) error {
			execCalled <- env
			return nil
		},
		watchdogRecoverySleep: func(time.Duration) {},
		watchdogGoroutineDump: func() error { return nil },
	}
	sess.exitServer = srv
	mustSessionQuery(t, sess, func(sess *Session) eventloop.WatchdogSnapshot {
		return sess.EventLoopWatchdogSnapshot()
	})

	sess.HandleEventLoopWatchdogTimeout(eventloop.WatchdogTimeoutInfo{
		CommandType: "server.liveInputEvent",
		Started:     time.Now(),
		Elapsed:     31 * time.Second,
		Timeout:     30 * time.Second,
		GoroutineID: 123,
		StateName:   "watchdog-timeout-test",
	})

	var env []string
	select {
	case env = <-execCalled:
	case <-time.After(time.Second):
		t.Fatal("watchdog timeout did not invoke recovery exec")
	}

	cpPath := getenvFrom(env, "AMUX_CHECKPOINT")
	if cpPath == "" {
		t.Fatalf("recovery env missing AMUX_CHECKPOINT: %v", env)
	}
	cp, err := checkpoint.Read(cpPath)
	if err != nil {
		t.Fatalf("reading recovery checkpoint: %v", err)
	}
	if cp.SessionName != sess.Name {
		t.Fatalf("checkpoint session = %q, want %q", cp.SessionName, sess.Name)
	}
	if len(cp.Panes) != 1 || cp.Panes[0].Meta.Name != "pane-1" {
		t.Fatalf("checkpoint panes = %+v, want pane-1", cp.Panes)
	}

	select {
	case <-shutdownDone:
		t.Fatal("watchdog recovery should not shut down the server before exec")
	default:
	}
}

func TestSessionWatchdogTimeoutStopsAfterMaxRecoveryAttempts(t *testing.T) {
	t.Setenv("AMUX_WATCHDOG_RECOVERY_ATTEMPTS", strconv.Itoa(maxWatchdogRecoveryAttempts))
	t.Setenv("AMUX_WATCHDOG_RECOVERY_FIRST_UNIX", strconv.FormatInt(time.Now().Unix(), 10))

	sess := &Session{
		Name:   "watchdog-timeout-test",
		logger: auditlog.Discard(),
	}
	execCalled := make(chan struct{}, 1)
	srv := &Server{
		sessions:              map[string]*Session{sess.Name: sess},
		shutdownDone:          make(chan struct{}),
		ResolveReloadExecPath: func() (string, error) { return "/bin/amux-test", nil },
		watchdogRecoveryExec: func(string, []string, []string) error {
			execCalled <- struct{}{}
			return nil
		},
		watchdogRecoverySleep: func(time.Duration) {},
		watchdogGoroutineDump: func() error { return nil },
	}
	sess.exitServer = srv

	sess.HandleEventLoopWatchdogTimeout(eventloop.WatchdogTimeoutInfo{
		CommandType: "server.liveInputEvent",
		Started:     time.Now(),
		Elapsed:     31 * time.Second,
		Timeout:     30 * time.Second,
		GoroutineID: 123,
		StateName:   sess.Name,
	})

	select {
	case <-execCalled:
		t.Fatal("watchdog recovery exec called after max attempts")
	default:
	}
}

func TestSessionWatchdogTimeoutFallsBackToCrashCheckpoint(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("AMUX_CHECKPOINT", "/tmp/stale-reload-checkpoint")
	t.Setenv("AMUX_WATCHDOG_RECOVERY_ATTEMPTS", "")
	t.Setenv("AMUX_WATCHDOG_RECOVERY_FIRST_UNIX", "")

	startedAt := time.Date(2026, time.May, 31, 12, 0, 0, 0, time.UTC)
	sess := &Session{
		Name:      "watchdog-crash-fallback",
		startedAt: startedAt,
		logger:    auditlog.Discard(),
	}
	if err := checkpoint.WriteCrash(&checkpoint.CrashCheckpoint{
		Version:     checkpoint.CrashVersion,
		SessionName: sess.Name,
		Timestamp:   startedAt,
	}, sess.Name, startedAt); err != nil {
		t.Fatalf("WriteCrash: %v", err)
	}

	execCalled := make(chan []string, 1)
	srv := &Server{
		sessions:              map[string]*Session{sess.Name: sess},
		shutdownDone:          make(chan struct{}),
		ResolveReloadExecPath: func() (string, error) { return "/bin/amux-test", nil },
		watchdogRecoveryExec: func(_ string, _ []string, env []string) error {
			execCalled <- env
			return nil
		},
		watchdogRecoverySleep: func(time.Duration) {},
		watchdogGoroutineDump: func() error { return nil },
	}
	sess.exitServer = srv

	sess.HandleEventLoopWatchdogTimeout(eventloop.WatchdogTimeoutInfo{
		CommandType: "server.crashSnapshot",
		Started:     time.Now(),
		Elapsed:     31 * time.Second,
		Timeout:     30 * time.Second,
		GoroutineID: 123,
		StateName:   sess.Name,
	})

	var env []string
	select {
	case env = <-execCalled:
	case <-time.After(time.Second):
		t.Fatal("watchdog timeout did not invoke crash fallback exec")
	}
	if got := getenvFrom(env, "AMUX_CHECKPOINT"); got != "" {
		t.Fatalf("fallback env AMUX_CHECKPOINT = %q, want empty", got)
	}
	if got := getenvFrom(env, "AMUX_WATCHDOG_RECOVERY_ATTEMPTS"); got != "1" {
		t.Fatalf("fallback attempts env = %q, want 1", got)
	}
}

func TestSessionWatchdogRecoveryBacksOffRepeatedAttempts(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("AMUX_WATCHDOG_RECOVERY_ATTEMPTS", "1")
	t.Setenv("AMUX_WATCHDOG_RECOVERY_FIRST_UNIX", strconv.FormatInt(time.Now().Unix(), 10))

	socketPath := filepath.Join(t.TempDir(), "watchdog-recovery-backoff.sock")
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer listener.Close()

	sess := newSession("watchdog-recovery-backoff")
	sess.logger = auditlog.Discard()
	stopCrashCheckpointLoop(t, sess)
	t.Cleanup(func() {
		stopSessionBackgroundLoops(t, sess)
	})

	mustSessionMutation(t, sess, func(sess *Session) {
		pane := newTestPane(sess, 1, "pane-1")
		window := newTestWindowWithPanes(t, sess, 1, "window-1", pane)
		seedSessionPanesForTest(sess, pane)
		sess.Windows = []*mux.Window{window}
		sess.ActiveWindowID = window.ID
		sess.windowCounter.Store(1)
		sess.refreshInputTarget()
	})

	execCalled := make(chan struct{}, 1)
	slept := make(chan time.Duration, 1)
	srv := &Server{
		listener:              listener,
		sessions:              map[string]*Session{sess.Name: sess},
		sockPath:              socketPath,
		shutdownDone:          make(chan struct{}),
		ResolveReloadExecPath: func() (string, error) { return "/bin/amux-test", nil },
		watchdogRecoveryExec: func(string, []string, []string) error {
			execCalled <- struct{}{}
			return nil
		},
		watchdogRecoverySleep: func(d time.Duration) {
			slept <- d
		},
		watchdogGoroutineDump: func() error { return nil },
	}
	sess.exitServer = srv
	mustSessionQuery(t, sess, func(sess *Session) eventloop.WatchdogSnapshot {
		return sess.EventLoopWatchdogSnapshot()
	})

	sess.HandleEventLoopWatchdogTimeout(eventloop.WatchdogTimeoutInfo{
		CommandType: "server.liveInputEvent",
		Started:     time.Now(),
		Elapsed:     31 * time.Second,
		Timeout:     30 * time.Second,
		GoroutineID: 123,
		StateName:   sess.Name,
	})

	select {
	case got := <-slept:
		if got != time.Second {
			t.Fatalf("watchdog recovery backoff = %v, want 1s", got)
		}
	case <-time.After(time.Second):
		t.Fatal("watchdog recovery did not sleep before repeated attempt")
	}
	select {
	case <-execCalled:
	case <-time.After(time.Second):
		t.Fatal("watchdog recovery did not exec after backoff")
	}
}

func getenvFrom(env []string, key string) string {
	prefix := key + "="
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			return strings.TrimPrefix(entry, prefix)
		}
	}
	return ""
}

func TestLiveInputEventDoesNotBlockWhenPacedInputQueueIsFull(t *testing.T) {
	t.Parallel()

	sess := newSession("test-live-input-queue-full")
	stopCrashCheckpointLoop(t, sess)
	t.Cleanup(func() {
		stopSessionBackgroundLoops(t, sess)
	})

	started := make(chan struct{}, 1)
	release := make(chan struct{})
	t.Cleanup(func() {
		close(release)
	})

	pane := mustSetupSinglePaneSession(t, sess, func(data []byte) (int, error) {
		if string(data) == "blocked" {
			started <- struct{}{}
			<-release
		}
		return len(data), nil
	})

	_, err := enqueueSessionQueryOnState(sess.context(), sess, func(sess *Session) (struct{}, error) {
		return struct{}{}, sess.enqueueLivePaneInput(pane, []byte("blocked"))
	})
	if err != nil {
		t.Fatalf("enqueueLivePaneInput(blocked) = %v", err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("blocked pane write did not start")
	}

	queue := mustSessionQuery(t, sess, func(sess *Session) *pacedInputQueue {
		return sess.ensureInputRouter().paneQueues[pane.ID].queue
	})
	for i := 0; i < pacedInputRequestBufferSize; i++ {
		if err := queue.enqueueAsync([]encodedKeyChunk{{data: []byte("queued")}}); err != nil {
			t.Fatalf("enqueueAsync(fill %d) = %v", i, err)
		}
	}

	if !sess.enqueueEvent(sess.context(), liveInputEvent{data: []byte("overflow")}) {
		t.Fatal("enqueueEvent(liveInputEvent) = false, want true")
	}

	actorReady := make(chan error, 1)
	go func() {
		_, err := enqueueSessionQueryOnState(sess.context(), sess, func(*Session) (struct{}, error) {
			return struct{}{}, nil
		})
		actorReady <- err
	}()

	select {
	case err := <-actorReady:
		if err != nil {
			t.Fatalf("session actor returned error after live input: %v", err)
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("liveInputEvent blocked the session actor on a full paced input queue")
	}
}

func TestLogLiveInputErrorDowngradesBackpressure(t *testing.T) {
	t.Parallel()

	logger, buf := newAuditTestLogger()
	sess := &Session{logger: logger}

	sess.logLiveInputError(7, "pane-7", errPacedInputBackpressure)

	records := parseAuditRecords(t, buf)
	if len(records) != 1 {
		t.Fatalf("log record count = %d, want 1", len(records))
	}
	if records[0]["msg"] != "live input backpressure" {
		t.Fatalf("log msg = %v, want live input backpressure", records[0]["msg"])
	}
	if records[0]["event"] != "live_input" {
		t.Fatalf("log event = %v, want live_input", records[0]["event"])
	}
}

func TestLogLiveInputErrorWarnsUnexpectedFailures(t *testing.T) {
	t.Parallel()

	logger, buf := newAuditTestLogger()
	sess := &Session{logger: logger}

	sess.logLiveInputError(7, "pane-7", errors.New("write failed"))

	records := parseAuditRecords(t, buf)
	if len(records) != 1 {
		t.Fatalf("log record count = %d, want 1", len(records))
	}
	if records[0]["msg"] != "live input failed" {
		t.Fatalf("log msg = %v, want live input failed", records[0]["msg"])
	}
	if records[0]["event"] != "live_input" {
		t.Fatalf("log event = %v, want live_input", records[0]["event"])
	}
}

func TestResetCommandBroadcastsClearedHistoryAndBlankScreen(t *testing.T) {
	t.Parallel()

	srv, sess, cleanup := newCommandTestSession(t)
	defer cleanup()

	pane := newTestPane(sess, 1, "pane-1")
	pane.SetRetainedHistory([]string{"base-1", "base-2"})
	pane.FeedOutput([]byte("line-1\r\nline-2\r\nline-3"))

	w := mux.NewWindow(pane, 80, 23)
	w.ID = 1
	w.Name = "window-1"

	serverConn, peerConn := net.Pipe()
	cc := newClientConn(serverConn)
	cc.ID = "client-1"
	defer cc.Close()
	defer peerConn.Close()
	mustSessionQuery(t, sess, func(sess *Session) struct{} {
		sess.Windows = []*mux.Window{w}
		sess.ActiveWindowID = w.ID
		sess.Panes = []*mux.Pane{pane}
		sess.ensureClientManager().setClientsForTest(cc)
		return struct{}{}
	})

	res := runTestCommand(t, srv, sess, "reset", "pane-1")
	if res.cmdErr != "" {
		t.Fatalf("reset cmdErr = %q", res.cmdErr)
	}
	if !strings.Contains(res.output, "Reset pane-1") {
		t.Fatalf("reset output = %q, want reset confirmation", res.output)
	}

	msg := readMsgWithTimeout(t, peerConn)
	if msg.Type != MsgTypePaneHistory {
		t.Fatalf("first broadcast type = %v, want pane history", msg.Type)
	}
	if msg.PaneID != pane.ID {
		t.Fatalf("history pane id = %d, want %d", msg.PaneID, pane.ID)
	}
	if len(msg.History) != 0 {
		t.Fatalf("history after reset = %#v, want empty", msg.History)
	}

	msg = readMsgWithTimeout(t, peerConn)
	if msg.Type != MsgTypePaneOutput {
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
		t.Fatalf("broadcast reset screen = %#v, want blank rows", got)
	}
}

func TestPaneOutputCallbackEnqueuesOutputNotifications(t *testing.T) {
	t.Parallel()

	sess := newSession("test-pane-output")
	stopCrashCheckpointLoop(t, sess)
	pane := newProxyPane(1, mux.PaneMeta{
		Name:  "pane-1",
		Host:  "local",
		Color: "f5e0dc",
	}, 80, 23, nil, nil, func(data []byte) (int, error) { return len(data), nil })
	sess.Panes = []*mux.Pane{pane}

	res := sess.enqueueEventSubscribe(sess.context(), eventFilter{Types: []string{EventOutput}}, false)
	defer sess.enqueueEventUnsubscribe(res.sub)

	waitCh := sess.enqueuePaneOutputSubscribe(sess.context(), pane.ID)
	defer sess.enqueuePaneOutputUnsubscribe(pane.ID, waitCh)

	sess.paneOutputCallback()(pane.ID, []byte("hello"), 1)

	select {
	case <-waitCh:
	case <-time.After(time.Second):
		t.Fatal("wait-for subscriber was not notified")
	}

	select {
	case data := <-res.sub.Ch:
		var ev Event
		if err := json.Unmarshal(data, &ev); err != nil {
			t.Fatalf("json.Unmarshal: %v", err)
		}
		if ev.Type != EventOutput || ev.PaneName != "pane-1" || ev.Host != "local" {
			t.Fatalf("unexpected event: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("output event was not emitted")
	}
}

func TestCommandMutationBroadcastsLayoutBeforeQueuedPaneOutput(t *testing.T) {
	t.Parallel()

	sess := newSession("test-command-layout-before-output")
	t.Cleanup(func() { stopSessionBackgroundLoops(t, sess) })

	pane := newProxyPane(1, mux.PaneMeta{
		Name:  "pane-1",
		Host:  mux.DefaultHost,
		Color: "f5e0dc",
	}, 80, 23, nil, nil, func(data []byte) (int, error) { return len(data), nil })

	w := mux.NewWindow(pane, 80, 24-render.GlobalBarHeight)
	w.ID = 1
	w.Name = "window-1"
	sess.Windows = []*mux.Window{w}
	sess.ActiveWindowID = w.ID
	sess.Panes = []*mux.Pane{pane}

	serverConn, peerConn := net.Pipe()
	t.Cleanup(func() { _ = peerConn.Close() })

	cc := newClientConn(serverConn)
	t.Cleanup(cc.Close)
	sess.ensureClientManager().setClientsForTest(cc)

	res := sess.enqueueCommandMutation(func(s *MutationContext) commandMutationResult {
		return commandMutationResult{
			broadcastLayout: true,
			paneRenders: []paneRender{{
				paneID: pane.ID,
				data:   []byte("queued-output"),
			}},
		}
	})
	if res.err != nil {
		t.Fatalf("enqueueCommandMutation error = %v", res.err)
	}

	first := readMsgWithTimeout(t, peerConn)
	if first.Type != MsgTypeLayout {
		t.Fatalf("first message type = %v, want layout before pane output", first.Type)
	}
	if first.Layout == nil || first.Layout.Width != 80 || first.Layout.Height != 23 {
		t.Fatalf("layout = %+v, want 80x23 snapshot", first.Layout)
	}

	second := readMsgWithTimeout(t, peerConn)
	if second.Type != MsgTypePaneOutput {
		t.Fatalf("second message type = %v, want pane output", second.Type)
	}
	if second.PaneID != pane.ID || string(second.PaneData) != "queued-output" {
		t.Fatalf("pane output = pane %d %q, want pane %d queued-output", second.PaneID, string(second.PaneData), pane.ID)
	}
}

func TestCommandMutationBroadcastsDeferredHistoryWhenActiveWindowChanges(t *testing.T) {
	t.Parallel()

	sess := newSession("test-command-deferred-history")
	t.Cleanup(func() { stopSessionBackgroundLoops(t, sess) })

	pane1 := newProxyPane(1, mux.PaneMeta{
		Name:  "pane-1",
		Host:  mux.DefaultHost,
		Color: "f5e0dc",
	}, 80, 2, nil, nil, func(data []byte) (int, error) { return len(data), nil })
	pane1.FeedOutput([]byte("pane-1-a\r\npane-1-b\r\npane-1-c\r\n"))

	pane2 := newProxyPane(2, mux.PaneMeta{
		Name:  "pane-2",
		Host:  mux.DefaultHost,
		Color: "f2cdcd",
	}, 80, 2, nil, nil, func(data []byte) (int, error) { return len(data), nil })
	pane2.FeedOutput([]byte("pane-2-a\r\npane-2-b\r\npane-2-c\r\n"))

	w1 := mux.NewWindow(pane1, 80, 3)
	w1.ID = 1
	w1.Name = "window-1"

	w2 := mux.NewWindow(pane2, 80, 3)
	w2.ID = 2
	w2.Name = "window-2"

	sess.Windows = []*mux.Window{w1, w2}
	sess.ActiveWindowID = w1.ID
	sess.Panes = []*mux.Pane{pane1, pane2}

	serverConn, peerConn := net.Pipe()
	t.Cleanup(func() { _ = peerConn.Close() })

	cc := newClientConn(serverConn)
	t.Cleanup(cc.Close)
	sess.ensureClientManager().setClientsForTest(cc)

	res := sess.enqueueCommandMutation(func(mctx *MutationContext) commandMutationResult {
		mctx.activateWindow(w2)
		return commandMutationResult{
			broadcastLayout: true,
			paneRenders:     activePaneRender(mctx.activeWindow()),
		}
	})
	if res.err != nil {
		t.Fatalf("enqueueCommandMutation error = %v", res.err)
	}

	first := readMsgWithTimeout(t, peerConn)
	if first.Type != MsgTypeLayout {
		t.Fatalf("first message type = %v, want layout", first.Type)
	}
	if first.Layout == nil || first.Layout.ActiveWindowID != w2.ID {
		t.Fatalf("layout active window = %+v, want window %d", first.Layout, w2.ID)
	}

	second := readMsgWithTimeout(t, peerConn)
	if second.Type != MsgTypePaneHistory {
		t.Fatalf("second message type = %v, want deferred pane history", second.Type)
	}
	if second.PaneID != pane2.ID {
		t.Fatalf("history pane id = %d, want %d", second.PaneID, pane2.ID)
	}

	third := readMsgWithTimeout(t, peerConn)
	if third.Type != MsgTypePaneOutput {
		t.Fatalf("third message type = %v, want pane output", third.Type)
	}
	if third.PaneID != pane2.ID {
		t.Fatalf("pane output id = %d, want %d", third.PaneID, pane2.ID)
	}
}

func TestHandleAttachBroadcastsResizeLayoutBeforeQueuedPaneOutput(t *testing.T) {
	t.Parallel()

	srv, sess, cleanup := newCommandTestSession(t)
	defer cleanup()

	pane := newAttachTestPane(sess, 1, "pane-1", 80, 23)
	w := mux.NewWindow(pane, 80, 24-render.GlobalBarHeight)
	w.ID = 1
	w.Name = "window-1"
	if err := setAttachTestLayout(sess, []*mux.Window{w}, w.ID, []*mux.Pane{pane}); err != nil {
		t.Fatalf("setAttachTestLayout: %v", err)
	}

	serverConn, peerConn := net.Pipe()
	t.Cleanup(func() {
		_ = peerConn.Close()
	})

	existing := newClientConn(serverConn)
	existing.ID = "client-1"
	existing.cols = 80
	existing.rows = 24
	t.Cleanup(existing.Close)

	mustSessionQuery(t, sess, func(sess *Session) struct{} {
		sess.ensureClientManager().setClientsForTest(existing)
		sess.hadClient = true
		sess.ensureClientManager().setSizeOwnerForTest(existing)
		return struct{}{}
	})

	attachConn, replay, paused, release, done := startPausedAttach(t, srv, sess, 120, 40)
	t.Cleanup(func() {
		release()
		_ = attachConn.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
			// Best-effort cleanup for the red path: the failure this test cares
			// about is message ordering on the already-attached peer.
		}
	})

	readInitialAttachReplay(t, attachConn, replay)
	waitForPause(t, paused)

	pane.FeedOutput([]byte("resize-redraw"))

	first := readMsgWithTimeout(t, peerConn)
	if first.Type != MsgTypeLayout {
		t.Fatalf("first message type = %v, want layout before queued pane output", first.Type)
	}
	if first.Layout == nil || first.Layout.Width != 120 || first.Layout.Height != 39 {
		t.Fatalf("layout = %+v, want 120x39 snapshot", first.Layout)
	}

	second := readMsgWithTimeout(t, peerConn)
	if second.Type != MsgTypePaneOutput {
		t.Fatalf("second message type = %v, want pane output", second.Type)
	}
	if second.PaneID != pane.ID || string(second.PaneData) != "resize-redraw" {
		t.Fatalf("pane output = pane %d %q, want pane %d resize-redraw", second.PaneID, string(second.PaneData), pane.ID)
	}
}

func TestHandleAttachLeavesSizeOwnerWithNonInteractiveClient(t *testing.T) {
	t.Parallel()

	srv, sess, cleanup := newCommandTestSession(t)
	defer cleanup()

	pane := newAttachTestPane(sess, 1, "pane-1", 80, 23)
	w := mux.NewWindow(pane, 80, 24-render.GlobalBarHeight)
	w.ID = 1
	w.Name = "window-1"
	if err := setAttachTestLayout(sess, []*mux.Window{w}, w.ID, []*mux.Pane{pane}); err != nil {
		t.Fatalf("setAttachTestLayout: %v", err)
	}

	existingConn, existingPeer := net.Pipe()
	t.Cleanup(func() { _ = existingPeer.Close() })

	existing := newClientConn(existingConn)
	existing.ID = "client-1"
	existing.cols = 80
	existing.rows = 24
	t.Cleanup(existing.Close)

	mustSessionQuery(t, sess, func(sess *Session) struct{} {
		sess.ensureClientManager().setClientsForTest(existing)
		sess.ensureClientManager().setSizeOwnerForTest(existing)
		sess.hadClient = true
		return struct{}{}
	})

	attachConn, replay, paused, release, done := startPausedAttachWithInteractivity(t, srv, sess, 120, 40, false)
	defer closeAttach(t, attachConn, release, done)

	layout := readInitialAttachReplay(t, attachConn, replay)
	if layout.Width != 80 || layout.Height != 23 {
		t.Fatalf("non-interactive attach layout = %dx%d, want 80x23", layout.Width, layout.Height)
	}

	waitForPause(t, paused)
	release()

	state := mustSessionQuery(t, sess, func(sess *Session) struct {
		width       int
		height      int
		owner       *clientConn
		clientCount int
		lastClient  *clientConn
	} {
		return struct {
			width       int
			height      int
			owner       *clientConn
			clientCount int
			lastClient  *clientConn
		}{
			width:       sess.activeWindow().Width,
			height:      sess.activeWindow().Height,
			owner:       sess.effectiveSizeClient(),
			clientCount: len(sess.ensureClientManager().clients),
			lastClient:  sess.ensureClientManager().clients[len(sess.ensureClientManager().clients)-1],
		}
	})
	if state.width != 80 || state.height != 23 {
		t.Fatalf("window size after non-interactive attach = %dx%d, want 80x23", state.width, state.height)
	}
	if state.owner != existing {
		t.Fatalf("size owner after non-interactive attach = %v, want %v", state.owner, existing)
	}
	if state.clientCount != 2 {
		t.Fatalf("client count = %d, want 2", state.clientCount)
	}
	if state.lastClient == existing {
		t.Fatal("expected non-interactive attach to be added after the existing client")
	}
}

func TestResizeFromNonInteractiveClientDoesNotResizeSession(t *testing.T) {
	t.Parallel()

	srv, sess, cleanup := newCommandTestSession(t)
	defer cleanup()

	pane := newAttachTestPane(sess, 1, "pane-1", 80, 23)
	w := mux.NewWindow(pane, 80, 24-render.GlobalBarHeight)
	w.ID = 1
	w.Name = "window-1"
	if err := setAttachTestLayout(sess, []*mux.Window{w}, w.ID, []*mux.Pane{pane}); err != nil {
		t.Fatalf("setAttachTestLayout: %v", err)
	}

	existing := &clientConn{
		ID:        "client-1",
		cols:      80,
		rows:      24,
		inputIdle: true,
	}
	mustSessionQuery(t, sess, func(sess *Session) struct{} {
		sess.ensureClientManager().setClientsForTest(existing)
		sess.ensureClientManager().setSizeOwnerForTest(existing)
		sess.hadClient = true
		return struct{}{}
	})

	attachConn, replay, paused, release, done := startPausedAttachWithInteractivity(t, srv, sess, 120, 40, false)
	defer closeAttach(t, attachConn, release, done)

	_ = readInitialAttachReplay(t, attachConn, replay)
	waitForPause(t, paused)
	release()

	if err := writeMsgOnConn(attachConn, &Message{Type: MsgTypeResize, Cols: 60, Rows: 20}); err != nil {
		t.Fatalf("WriteMsg resize: %v", err)
	}

	waitUntil(t, func() bool {
		state := mustSessionQuery(t, sess, func(sess *Session) struct {
			width          int
			height         int
			owner          *clientConn
			clientCount    int
			lastClientCols int
			lastClientRows int
		} {
			return struct {
				width          int
				height         int
				owner          *clientConn
				clientCount    int
				lastClientCols int
				lastClientRows int
			}{
				width:          sess.activeWindow().Width,
				height:         sess.activeWindow().Height,
				owner:          sess.effectiveSizeClient(),
				clientCount:    len(sess.ensureClientManager().clients),
				lastClientCols: sess.ensureClientManager().clients[len(sess.ensureClientManager().clients)-1].cols,
				lastClientRows: sess.ensureClientManager().clients[len(sess.ensureClientManager().clients)-1].rows,
			}
		})
		return state.width == 80 &&
			state.height == 23 &&
			state.owner == existing &&
			state.clientCount == 2 &&
			state.lastClientCols == 60 &&
			state.lastClientRows == 20
	})
}

func TestMetaCallbackEnqueuesMetaUpdate(t *testing.T) {
	t.Parallel()

	sess := newSession("test-meta-callback")
	stopCrashCheckpointLoop(t, sess)
	defer stopSessionBackgroundLoops(t, sess)

	pane := newProxyPane(1, mux.PaneMeta{
		Name:  "pane-1",
		Host:  mux.DefaultHost,
		Color: "f5e0dc",
	}, 80, 23, nil, nil, func(data []byte) (int, error) { return len(data), nil })
	w := mux.NewWindow(pane, 80, 23)
	w.ID = 1
	w.Name = "window-1"
	sess.Windows = []*mux.Window{w}
	sess.ActiveWindowID = w.ID
	sess.Panes = []*mux.Pane{pane}

	task := "deploy"
	sess.metaCallback()(pane.ID, mux.MetaUpdate{Task: &task})

	waitUntil(t, func() bool {
		return mustSessionQuery(t, sess, func(sess *Session) bool {
			return sess.Panes[0].Meta.Task == "deploy"
		})
	})
}

func TestMetaCallbackIgnoredDuringShutdown(t *testing.T) {
	t.Parallel()

	sess := newSession("test-meta-shutdown")
	stopCrashCheckpointLoop(t, sess)
	defer stopSessionBackgroundLoops(t, sess)

	pane := newProxyPane(1, mux.PaneMeta{
		Name:  "pane-1",
		Host:  mux.DefaultHost,
		Color: "f5e0dc",
	}, 80, 23, nil, nil, func(data []byte) (int, error) { return len(data), nil })
	sess.Panes = []*mux.Pane{pane}

	sess.shutdown.Store(true)

	task := "should-not-apply"
	sess.metaCallback()(pane.ID, mux.MetaUpdate{Task: &task})

	// The callback early-returns during shutdown, so the event is never enqueued.
	// Verify by doing a round-trip through the event loop — if the meta event
	// were queued, it would be processed before our query.
	got := mustSessionQuery(t, sess, func(sess *Session) string {
		return sess.Panes[0].Meta.Task
	})
	if got == "should-not-apply" {
		t.Fatal("metaCallback should be suppressed during shutdown")
	}
}

func TestPaneExitCallbackEnqueuesRemoval(t *testing.T) {
	t.Parallel()

	sess := newSession("test-pane-exit")
	stopCrashCheckpointLoop(t, sess)
	p1 := newProxyPane(1, mux.PaneMeta{Name: "pane-1", Host: "local", Color: "f5e0dc"}, 80, 23, nil, nil, func(data []byte) (int, error) {
		return len(data), nil
	})
	p2 := newProxyPane(2, mux.PaneMeta{Name: "pane-2", Host: "local", Color: "f2cdcd"}, 80, 23, nil, nil, func(data []byte) (int, error) {
		return len(data), nil
	})
	w := mux.NewWindow(p1, 80, 23)
	w.ID = 1
	w.Name = "window-1"
	if _, err := w.Split(mux.SplitVertical, p2); err != nil {
		t.Fatalf("Split: %v", err)
	}
	sess.Windows = []*mux.Window{w}
	sess.ActiveWindowID = w.ID
	sess.Panes = []*mux.Pane{p1, p2}

	sess.paneExitCallback()(p2.ID, "exit 0")

	waitUntil(t, func() bool {
		return mustSessionQuery(t, sess, func(sess *Session) bool {
			return !sess.hasPane(p2.ID) && w.PaneCount() == 1
		})
	})
}

func TestEnsureInitialWindowCreatesPaneWithoutClient(t *testing.T) {
	t.Parallel()

	sess := newSession("test-managed-startup")
	srv := &Server{sessions: map[string]*Session{sess.Name: sess}}
	defer stopSessionBackgroundLoops(t, sess)

	if err := srv.EnsureInitialWindow(80, 24); err != nil {
		t.Fatalf("EnsureInitialWindow: %v", err)
	}

	waitUntil(t, func() bool {
		return mustSessionQuery(t, sess, func(sess *Session) bool {
			return len(sess.Windows) == 1 && len(sess.Panes) == 1 && sess.activeWindow() != nil
		})
	})

	pane := mustSessionQuery(t, sess, func(sess *Session) *mux.Pane {
		if sess.ActiveWindowID == 0 {
			t.Fatal("active window id = 0, want non-zero")
		}
		if sess.Windows[0].LeadPaneID != sess.Panes[0].ID {
			t.Fatalf("LeadPaneID = %d, want %d", sess.Windows[0].LeadPaneID, sess.Panes[0].ID)
		}
		return sess.Panes[0]
	})
	if pane.Meta.Name != "pane-1" {
		t.Fatalf("pane name = %q, want pane-1", pane.Meta.Name)
	}

	sess.shutdown.Store(true)
	_ = pane.Close()
	_ = pane.WaitClosed()
}

func TestEnsureInitialWindowReturnsErrorWithoutSession(t *testing.T) {
	t.Parallel()

	srv := &Server{sessions: map[string]*Session{}}
	if err := srv.EnsureInitialWindow(80, 24); err == nil || err.Error() != "no session" {
		t.Fatalf("EnsureInitialWindow error = %v, want no session", err)
	}
}

func TestEnsureInitialWindowIsNoOpWhenSessionAlreadyInitialized(t *testing.T) {
	t.Parallel()

	sess := newSession("test-managed-startup-noop")
	srv := &Server{sessions: map[string]*Session{sess.Name: sess}}
	defer stopSessionBackgroundLoops(t, sess)

	if err := srv.EnsureInitialWindow(80, 24); err != nil {
		t.Fatalf("first EnsureInitialWindow: %v", err)
	}
	if err := srv.EnsureInitialWindow(120, 40); err != nil {
		t.Fatalf("second EnsureInitialWindow: %v", err)
	}

	pane := mustSessionQuery(t, sess, func(sess *Session) *mux.Pane {
		if len(sess.Windows) != 1 {
			t.Fatalf("window count = %d, want 1", len(sess.Windows))
		}
		if len(sess.Panes) != 1 {
			t.Fatalf("pane count = %d, want 1", len(sess.Panes))
		}
		return sess.Panes[0]
	})

	sess.shutdown.Store(true)
	_ = pane.Close()
	_ = pane.WaitClosed()
}

func TestEnsureInitialWindowReusesOrphanedPanes(t *testing.T) {
	t.Parallel()

	sess := newSession("test-managed-startup-orphans")
	srv := &Server{sessions: map[string]*Session{sess.Name: sess}}
	defer stopSessionBackgroundLoops(t, sess)

	orphans := []*mux.Pane{
		newProxyPane(1, mux.PaneMeta{Name: "pane-1", Host: mux.DefaultHost, Color: "f5e0dc"}, 80, 23, nil, nil, func(data []byte) (int, error) { return len(data), nil }),
		newProxyPane(2, mux.PaneMeta{Name: "pane-2", Host: mux.DefaultHost, Color: "f2cdcd"}, 80, 23, nil, nil, func(data []byte) (int, error) { return len(data), nil }),
	}
	dormant := newProxyPane(3, mux.PaneMeta{Name: "pane-3", Host: mux.DefaultHost, Color: "b4befe", Dormant: true}, 80, 23, nil, nil, func(data []byte) (int, error) { return len(data), nil })

	mustSessionQuery(t, sess, func(sess *Session) struct{} {
		sess.Panes = append(sess.Panes, orphans...)
		sess.Panes = append(sess.Panes, dormant)
		return struct{}{}
	})

	if err := srv.EnsureInitialWindow(80, 24); err != nil {
		t.Fatalf("EnsureInitialWindow: %v", err)
	}

	mustSessionQuery(t, sess, func(sess *Session) struct{} {
		if len(sess.Windows) != 1 {
			t.Fatalf("window count = %d, want 1", len(sess.Windows))
		}
		if len(sess.Panes) != len(orphans)+1 {
			t.Fatalf("pane count = %d, want %d", len(sess.Panes), len(orphans)+1)
		}
		if sess.Windows[0].LeadPaneID != orphans[0].ID {
			t.Fatalf("LeadPaneID = %d, want %d", sess.Windows[0].LeadPaneID, orphans[0].ID)
		}
		for _, pane := range orphans {
			if sess.findWindowByPaneID(pane.ID) == nil {
				t.Fatalf("pane %d should be rehabilitated into a window", pane.ID)
			}
		}
		if sess.findWindowByPaneID(dormant.ID) != nil {
			t.Fatalf("dormant pane %d should stay out of the recovery window", dormant.ID)
		}
		return struct{}{}
	})
	assertSessionLayoutConsistent(t, sess)
}

func TestRecoverInitialWindowFromOrphansLockedIsNoOpWhenWindowExists(t *testing.T) {
	t.Parallel()

	pane := newProxyPane(1, mux.PaneMeta{Name: "pane-1", Host: mux.DefaultHost, Color: "f5e0dc"}, 80, 23, nil, nil, func(data []byte) (int, error) { return len(data), nil })
	sess := newSession("test-managed-startup-orphans-noop")
	defer stopSessionBackgroundLoops(t, sess)
	window := mux.NewWindow(pane, 80, 24-render.GlobalBarHeight)
	window.ID = 1
	window.Name = "window-1"
	sess.Windows = []*mux.Window{window}
	sess.ActiveWindowID = window.ID
	sess.Panes = []*mux.Pane{pane}

	recovered, err := sess.recoverInitialWindowFromOrphansLocked(80, 24)
	if err != nil {
		t.Fatalf("recoverInitialWindowFromOrphansLocked: %v", err)
	}
	if recovered {
		t.Fatal("recoverInitialWindowFromOrphansLocked = true, want false")
	}
}

func TestEnsureInitialWindowReturnsOrphanRecoveryError(t *testing.T) {
	t.Parallel()

	sess := newSession("test-managed-startup-orphan-error")
	srv := &Server{sessions: map[string]*Session{sess.Name: sess}}
	defer stopSessionBackgroundLoops(t, sess)

	orphans := []*mux.Pane{
		newProxyPane(1, mux.PaneMeta{Name: "pane-1", Host: mux.DefaultHost, Color: "f5e0dc"}, 4, 23, nil, nil, func(data []byte) (int, error) { return len(data), nil }),
		newProxyPane(2, mux.PaneMeta{Name: "pane-2", Host: mux.DefaultHost, Color: "f2cdcd"}, 4, 23, nil, nil, func(data []byte) (int, error) { return len(data), nil }),
	}
	mustSessionQuery(t, sess, func(sess *Session) struct{} {
		sess.Panes = append(sess.Panes, orphans...)
		return struct{}{}
	})

	err := srv.EnsureInitialWindow(4, 24)
	if err == nil {
		t.Fatal("EnsureInitialWindow error = nil, want orphan recovery split error")
	}
	if !strings.Contains(err.Error(), "not enough space to split") {
		t.Fatalf("EnsureInitialWindow error = %q, want split error", err)
	}

	mustSessionQuery(t, sess, func(sess *Session) struct{} {
		if len(sess.Windows) != 0 {
			t.Fatalf("window count = %d, want 0", len(sess.Windows))
		}
		for _, pane := range orphans {
			if sess.findWindowByPaneID(pane.ID) != nil {
				t.Fatalf("pane %d should remain orphaned after recovery error", pane.ID)
			}
		}
		return struct{}{}
	})
}

func TestEnsureInitialWindowReturnsPaneCreationError(t *testing.T) {
	t.Parallel()

	sess := newSession("test-managed-startup-error")
	sess.localPaneBuilder = func(localPaneBuildRequest) (*mux.Pane, error) {
		return nil, errors.New("pane creation failed")
	}
	srv := &Server{sessions: map[string]*Session{sess.Name: sess}}
	defer stopSessionBackgroundLoops(t, sess)

	if err := srv.EnsureInitialWindow(80, 24); err == nil || err.Error() != "pane creation failed" {
		t.Fatalf("EnsureInitialWindow error = %v, want pane creation failed", err)
	}

	mustSessionQuery(t, sess, func(sess *Session) struct{} {
		if len(sess.Windows) != 0 {
			t.Fatalf("window count = %d, want 0", len(sess.Windows))
		}
		if len(sess.Panes) != 0 {
			t.Fatalf("pane count = %d, want 0", len(sess.Panes))
		}
		return struct{}{}
	})
}

func TestEnqueueAttachClientReturnsOnSessionShutdown(t *testing.T) {
	t.Parallel()

	sess := &Session{
		sessionEvents:    make(chan sessionEvent, 1),
		sessionEventStop: make(chan struct{}),
		sessionEventDone: make(chan struct{}),
	}

	resultCh := make(chan attachResult, 1)
	go func() {
		resultCh <- sess.enqueueAttachClient(&Server{}, newClientConn(nil), 80, 24)
	}()

	waitUntil(t, func() bool {
		return len(sess.sessionEvents) == 1
	})

	close(sess.sessionEventDone)

	select {
	case res := <-resultCh:
		if !errors.Is(res.err, errSessionShuttingDown) {
			t.Fatalf("attach error = %v, want %v", res.err, errSessionShuttingDown)
		}
	case <-time.After(time.Second):
		t.Fatal("enqueueAttachClient did not return after shutdown")
	}
}

func TestDetachClientEventEmitsDisconnectReason(t *testing.T) {
	t.Parallel()

	sess := newSession("test-detach-disconnect-event")
	stopCrashCheckpointLoop(t, sess)
	defer stopSessionBackgroundLoops(t, sess)

	cc := &clientConn{ID: "client-1", inputIdle: true}
	mustSessionQuery(t, sess, func(sess *Session) struct{} {
		sess.ensureClientManager().setClientsForTest(cc)
		return struct{}{}
	})

	res := sess.enqueueEventSubscribe(sess.context(), eventFilter{Types: []string{EventClientDisconnect}}, false)
	defer sess.enqueueEventUnsubscribe(res.sub)

	sess.enqueueDetachClient(cc, DisconnectReasonExplicitDetach)

	select {
	case data := <-res.sub.Ch:
		var ev Event
		if err := json.Unmarshal(data, &ev); err != nil {
			t.Fatalf("json.Unmarshal: %v", err)
		}
		if ev.Type != EventClientDisconnect || ev.ClientID != cc.ID || ev.Reason != DisconnectReasonExplicitDetach {
			t.Fatalf("disconnect event = %+v, want explicit detach for %s", ev, cc.ID)
		}
	case <-time.After(time.Second):
		t.Fatal("client-disconnect event was not emitted")
	}
}

func TestDisconnectClientsForReloadEmitsDisconnectWithoutLayoutMutation(t *testing.T) {
	t.Parallel()

	sess := newSession("test-reload-disconnect-events")
	stopCrashCheckpointLoop(t, sess)
	defer stopSessionBackgroundLoops(t, sess)

	pane := newProxyPane(1, mux.PaneMeta{
		Name:  "pane-1",
		Host:  mux.DefaultHost,
		Color: "f5e0dc",
	}, 100, 29, nil, nil, func(data []byte) (int, error) { return len(data), nil })
	w := mux.NewWindow(pane, 100, 29)
	w.ID = 1
	w.Name = "window-1"

	cc1 := &clientConn{ID: "client-1", cols: 100, rows: 30, inputIdle: true}
	cc2 := &clientConn{ID: "client-2", cols: 80, rows: 24, inputIdle: true}
	mustSessionQuery(t, sess, func(sess *Session) struct{} {
		sess.Windows = []*mux.Window{w}
		sess.ActiveWindowID = w.ID
		sess.Panes = []*mux.Pane{pane}
		sess.ensureClientManager().setClientsForTest(cc1, cc2)
		sess.ensureClientManager().setSizeOwnerForTest(cc1)
		return struct{}{}
	})

	res := sess.enqueueEventSubscribe(sess.context(), eventFilter{Types: []string{EventClientDisconnect}}, false)
	defer sess.enqueueEventUnsubscribe(res.sub)

	if _, err := enqueueSessionQueryOnState(sess.context(), sess, func(sess *Session) (struct{}, error) {
		sess.disconnectClientsForReload([]*clientConn{cc1, cc2})
		return struct{}{}, nil
	}); err != nil {
		t.Fatalf("disconnectClientsForReload: %v", err)
	}

	for _, wantID := range []string{cc1.ID, cc2.ID} {
		select {
		case data := <-res.sub.Ch:
			var ev Event
			if err := json.Unmarshal(data, &ev); err != nil {
				t.Fatalf("json.Unmarshal: %v", err)
			}
			if ev.Type != EventClientDisconnect || ev.ClientID != wantID || ev.Reason != DisconnectReasonServerReload {
				t.Fatalf("disconnect event = %+v, want server-reload for %s", ev, wantID)
			}
		case <-time.After(time.Second):
			t.Fatalf("timeout waiting for reload disconnect event for %s", wantID)
		}
	}

	state := mustSessionQuery(t, sess, func(sess *Session) struct {
		clientCount int
		sizeOwner   *clientConn
		width       int
		height      int
		generation  uint64
	} {
		return struct {
			clientCount int
			sizeOwner   *clientConn
			width       int
			height      int
			generation  uint64
		}{
			clientCount: sess.ensureClientManager().clientCount(),
			sizeOwner:   sess.currentSizeClient(),
			width:       sess.activeWindow().Width,
			height:      sess.activeWindow().Height,
			generation:  sess.generation.Load(),
		}
	})
	if state.clientCount != 0 {
		t.Fatalf("client count after reload disconnect = %d, want 0", state.clientCount)
	}
	if state.sizeOwner != nil {
		t.Fatalf("size owner after reload disconnect = %v, want nil", state.sizeOwner)
	}
	if state.width != 100 || state.height != 29 {
		t.Fatalf("window size after reload disconnect = %dx%d, want 100x29", state.width, state.height)
	}
	if state.generation != 0 {
		t.Fatalf("generation after reload disconnect = %d, want 0", state.generation)
	}
}

func TestEnqueueUIWaitSubscribeAvoidsStaleSnapshotGap(t *testing.T) {
	t.Parallel()

	sess := newSession("test-ui-wait-subscribe")
	stopCrashCheckpointLoop(t, sess)
	defer stopSessionBackgroundLoops(t, sess)

	cc := &clientConn{ID: "client-1", copyModeShown: true, inputIdle: true}
	mustSessionQuery(t, sess, func(sess *Session) struct{} {
		sess.ensureClientManager().setClientsForTest(cc)
		return struct{}{}
	})

	stale, err := sess.queryUIClient("", proto.UIEventCopyModeHidden)
	if err != nil {
		t.Fatalf("queryUIClient: %v", err)
	}
	if stale.currentMatch {
		t.Fatal("stale hidden snapshot matched while copy mode was still shown")
	}
	if stale.currentGen != 0 {
		t.Fatalf("stale currentGen = %d, want 0 before UI changes", stale.currentGen)
	}

	sess.enqueueUIEvent(cc, proto.UIEventCopyModeHidden)
	waitUntil(t, func() bool {
		return mustSessionQuery(t, sess, func(sess *Session) bool {
			clients := sess.ensureClientManager().snapshotClients()
			return len(clients) == 1 && !clients[0].copyModeShown
		})
	})

	naiveSub := sess.enqueueEventSubscribe(sess.context(), eventFilter{
		Types:    []string{proto.UIEventCopyModeHidden},
		ClientID: cc.ID,
	}, false)
	defer sess.enqueueEventUnsubscribe(naiveSub.sub)
	select {
	case <-naiveSub.sub.Ch:
		t.Fatal("naive subscribe unexpectedly observed an already-emitted hidden event")
	default:
	}

	atomicSub, err := sess.enqueueUIWaitSubscribe(sess.context(), "", proto.UIEventCopyModeHidden)
	if err != nil {
		t.Fatalf("enqueueUIWaitSubscribe: %v", err)
	}
	defer sess.enqueueEventUnsubscribe(atomicSub.sub)
	if atomicSub.clientID != cc.ID {
		t.Fatalf("client id = %q, want %q", atomicSub.clientID, cc.ID)
	}
	if !atomicSub.currentMatch {
		t.Fatal("atomic subscribe should see the already-hidden state")
	}
	if atomicSub.currentGen != 1 {
		t.Fatalf("atomic currentGen = %d, want 1 after hide", atomicSub.currentGen)
	}

	sess.enqueueUIEvent(cc, proto.UIEventCopyModeShown)
	waitUntil(t, func() bool {
		return mustSessionQuery(t, sess, func(sess *Session) bool {
			clients := sess.ensureClientManager().snapshotClients()
			return len(clients) == 1 && clients[0].copyModeShown
		})
	})

	futureSub, err := sess.enqueueUIWaitSubscribe(sess.context(), "", proto.UIEventCopyModeHidden)
	if err != nil {
		t.Fatalf("enqueueUIWaitSubscribe future: %v", err)
	}
	defer sess.enqueueEventUnsubscribe(futureSub.sub)
	if futureSub.currentMatch {
		t.Fatal("hidden state should not match while copy mode is shown")
	}
	if futureSub.currentGen != 2 {
		t.Fatalf("future currentGen = %d, want 2 after show", futureSub.currentGen)
	}

	sess.enqueueUIEvent(cc, proto.UIEventCopyModeHidden)
	select {
	case data := <-futureSub.sub.Ch:
		var ev Event
		if err := json.Unmarshal(data, &ev); err != nil {
			t.Fatalf("json.Unmarshal: %v", err)
		}
		if ev.Type != proto.UIEventCopyModeHidden || ev.ClientID != cc.ID {
			t.Fatalf("future event = %+v, want copy-mode-hidden on %s", ev, cc.ID)
		}
	case <-time.After(time.Second):
		t.Fatal("atomic subscribe did not receive future hidden event")
	}
}

func TestMetaUpdateEventSetsTaskAndPR(t *testing.T) {
	t.Parallel()

	sess := newSession("test-meta-update-task-pr")
	stopCrashCheckpointLoop(t, sess)
	defer stopSessionBackgroundLoops(t, sess)

	pane := newProxyPane(1, mux.PaneMeta{
		Name:  "pane-1",
		Host:  mux.DefaultHost,
		Color: "f5e0dc",
	}, 80, 23, nil, nil, func(data []byte) (int, error) { return len(data), nil })
	w := mux.NewWindow(pane, 80, 23)
	w.ID = 1
	w.Name = "window-1"
	sess.Windows = []*mux.Window{w}
	sess.ActiveWindowID = w.ID
	sess.Panes = []*mux.Pane{pane}

	task := "deploy"
	pr := "99"
	metaUpdateEvent{paneID: 1, update: mux.MetaUpdate{Task: &task, PR: &pr}}.handle(sess.context(), sess)

	if pane.Meta.Task != "deploy" {
		t.Fatalf("task = %q, want %q", pane.Meta.Task, "deploy")
	}
	if pane.Meta.PR != "99" {
		t.Fatalf("pr = %q, want %q", pane.Meta.PR, "99")
	}
}

func TestMetaUpdateEventSetsBranchManual(t *testing.T) {
	t.Parallel()

	sess := newSession("test-meta-update-branch")
	stopCrashCheckpointLoop(t, sess)
	defer stopSessionBackgroundLoops(t, sess)

	pane := newProxyPane(1, mux.PaneMeta{
		Name:  "pane-1",
		Host:  mux.DefaultHost,
		Color: "f5e0dc",
	}, 80, 23, nil, nil, func(data []byte) (int, error) { return len(data), nil })
	w := mux.NewWindow(pane, 80, 23)
	w.ID = 1
	w.Name = "window-1"
	sess.Windows = []*mux.Window{w}
	sess.ActiveWindowID = w.ID
	sess.Panes = []*mux.Pane{pane}

	branch := "feat/manual"
	metaUpdateEvent{paneID: 1, update: mux.MetaUpdate{Branch: &branch}}.handle(sess.context(), sess)

	if pane.Meta.GitBranch != "feat/manual" {
		t.Fatalf("git_branch = %q, want %q", pane.Meta.GitBranch, "feat/manual")
	}

	// Auto-detect should not override manual branch
	pane.ApplyCwdBranch("/tmp", "auto-branch")
	if pane.Meta.GitBranch != "feat/manual" {
		t.Fatalf("git_branch after auto-detect = %q, want manual to be preserved", pane.Meta.GitBranch)
	}
}

func TestMetaUpdateEventClearsBranch(t *testing.T) {
	t.Parallel()

	sess := newSession("test-meta-clear-branch")
	stopCrashCheckpointLoop(t, sess)
	defer stopSessionBackgroundLoops(t, sess)

	pane := newProxyPane(1, mux.PaneMeta{
		Name:      "pane-1",
		Host:      mux.DefaultHost,
		Color:     "f5e0dc",
		GitBranch: "old-branch",
	}, 80, 23, nil, nil, func(data []byte) (int, error) { return len(data), nil })
	pane.SetMetaManualBranch(true)
	w := mux.NewWindow(pane, 80, 23)
	w.ID = 1
	w.Name = "window-1"
	sess.Windows = []*mux.Window{w}
	sess.ActiveWindowID = w.ID
	sess.Panes = []*mux.Pane{pane}

	empty := ""
	metaUpdateEvent{paneID: 1, update: mux.MetaUpdate{Branch: &empty}}.handle(sess.context(), sess)

	if pane.Meta.GitBranch != "" {
		t.Fatalf("git_branch = %q, want empty after clear", pane.Meta.GitBranch)
	}

	if !pane.MetaManualBranch() {
		t.Fatal("MetaManualBranch() = false, want explicit clear to remain a manual override")
	}

	// Explicit branch clears must survive later auto-detect refreshes.
	pane.ApplyCwdBranch("/tmp", "auto-branch")
	if pane.Meta.GitBranch != "" {
		t.Fatalf("git_branch = %q, want empty explicit clear preserved", pane.Meta.GitBranch)
	}
}

func TestRemovePaneKVValueBranchResumesAutoDetect(t *testing.T) {
	t.Parallel()

	pane := newProxyPane(1, mux.PaneMeta{
		Name:  "pane-1",
		Host:  mux.DefaultHost,
		Color: "f5e0dc",
		KV: map[string]string{
			mux.PaneMetaKeyBranch: "",
		},
	}, 80, 23, nil, nil, func(data []byte) (int, error) { return len(data), nil })

	if !pane.MetaManualBranch() {
		t.Fatal("MetaManualBranch() = false, want explicit empty branch override")
	}
	if pane.Meta.GitBranch != "" {
		t.Fatalf("git_branch = %q, want empty explicit override before remove", pane.Meta.GitBranch)
	}

	if err := metacmd.RemovePaneKVValue(pane, mux.PaneMetaKeyBranch); err != nil {
		t.Fatalf("RemovePaneKVValue(branch): %v", err)
	}
	if pane.MetaManualBranch() {
		t.Fatal("MetaManualBranch() = true, want remove to resume auto-detect")
	}

	pane.ApplyCwdBranch("/tmp", "auto-branch")
	if pane.Meta.GitBranch != "auto-branch" {
		t.Fatalf("git_branch = %q, want auto-detect to resume after remove", pane.Meta.GitBranch)
	}
}

func TestMetaUpdateEventIgnoresMissingPane(t *testing.T) {
	t.Parallel()

	sess := newSession("test-meta-missing-pane")
	stopCrashCheckpointLoop(t, sess)
	defer stopSessionBackgroundLoops(t, sess)

	// No panes in session; should not panic
	task := "x"
	metaUpdateEvent{paneID: 999, update: mux.MetaUpdate{Task: &task}}.handle(sess.context(), sess)
}

func TestCwdBranchResultEventUpdatesPane(t *testing.T) {
	t.Parallel()

	sess := newSession("test-cwd-branch-result")
	stopCrashCheckpointLoop(t, sess)
	defer stopSessionBackgroundLoops(t, sess)

	pane := newProxyPane(1, mux.PaneMeta{
		Name:  "pane-1",
		Host:  mux.DefaultHost,
		Color: "f5e0dc",
	}, 80, 23, nil, nil, func(data []byte) (int, error) { return len(data), nil })
	w := mux.NewWindow(pane, 80, 23)
	w.ID = 1
	w.Name = "window-1"
	sess.Windows = []*mux.Window{w}
	sess.ActiveWindowID = w.ID
	sess.Panes = []*mux.Pane{pane}

	cwdBranchResultEvent{paneID: 1, cwd: "/home/user/repo", branch: "main"}.handle(sess.context(), sess)

	if pane.LiveCwd() != "/home/user/repo" {
		t.Fatalf("liveCwd = %q, want %q", pane.LiveCwd(), "/home/user/repo")
	}
	if pane.Meta.GitBranch != "main" {
		t.Fatalf("git_branch = %q, want %q", pane.Meta.GitBranch, "main")
	}
}

func TestCwdBranchResultEventIgnoresMissingPane(t *testing.T) {
	t.Parallel()

	sess := newSession("test-cwd-branch-missing")
	stopCrashCheckpointLoop(t, sess)
	defer stopSessionBackgroundLoops(t, sess)

	// No panes; should not panic
	cwdBranchResultEvent{paneID: 999, cwd: "/tmp", branch: "main"}.handle(sess.context(), sess)
}

func TestIdleTimeoutEventRefreshesPaneMetaWhenAutoRefreshEnabled(t *testing.T) {
	t.Parallel()

	sess := newSession("test-idle-timeout-pane-meta-refresh")
	stopCrashCheckpointLoop(t, sess)
	defer stopSessionBackgroundLoops(t, sess)

	pane := newProxyPane(1, mux.PaneMeta{
		Name:  "pane-1",
		Host:  mux.DefaultHost,
		Color: "f5e0dc",
	}, 80, 23, nil, nil, nil)
	w := mux.NewWindow(pane, 80, 23)
	w.ID = 1
	w.Name = "window-1"
	sess.Windows = []*mux.Window{w}
	sess.ActiveWindowID = w.ID
	sess.Panes = []*mux.Pane{pane}

	resolved := make(chan uint32, 1)
	sess.PaneMetaResolver = func(got *mux.Pane) (string, string) {
		select {
		case resolved <- got.ID:
		default:
		}
		return "/tmp/repo", "idle-branch"
	}

	sess.enqueueIdleTimeout(pane.ID)

	select {
	case got := <-resolved:
		if got != pane.ID {
			t.Fatalf("resolver pane = %d, want %d", got, pane.ID)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for idle pane-meta refresh")
	}

	waitUntil(t, func() bool {
		snap := mustSessionQuery(t, sess, func(sess *Session) struct {
			cwd    string
			branch string
		} {
			p := sess.findPaneByID(pane.ID)
			return struct {
				cwd    string
				branch string
			}{
				cwd:    p.LiveCwd(),
				branch: p.Meta.GitBranch,
			}
		})
		return snap.cwd == "/tmp/repo" && snap.branch == "idle-branch"
	})
}

func TestIdleTimeoutEventSkipsPaneMetaRefreshWhenDisabled(t *testing.T) {
	t.Parallel()

	sess := newSession("test-idle-timeout-pane-meta-disabled")
	stopCrashCheckpointLoop(t, sess)
	defer stopSessionBackgroundLoops(t, sess)

	pane := newProxyPane(1, mux.PaneMeta{
		Name:  "pane-1",
		Host:  mux.DefaultHost,
		Color: "f5e0dc",
	}, 80, 23, nil, nil, nil)
	w := mux.NewWindow(pane, 80, 23)
	w.ID = 1
	w.Name = "window-1"
	sess.Windows = []*mux.Window{w}
	sess.ActiveWindowID = w.ID
	sess.Panes = []*mux.Pane{pane}
	sess.DisablePaneMetaAutoRefresh = true

	resolved := make(chan struct{}, 1)
	sess.PaneMetaResolver = func(*mux.Pane) (string, string) {
		select {
		case resolved <- struct{}{}:
		default:
		}
		return "/tmp/repo", "idle-branch"
	}

	sess.enqueueIdleTimeout(pane.ID)

	waitUntil(t, func() bool {
		return sess.idle.IsIdle(pane.ID)
	})

	select {
	case <-resolved:
		t.Fatal("PaneMetaResolver should not run when auto refresh is disabled")
	default:
	}

	snap := mustSessionQuery(t, sess, func(sess *Session) struct {
		cwd    string
		branch string
	} {
		p := sess.findPaneByID(pane.ID)
		return struct {
			cwd    string
			branch string
		}{
			cwd:    p.LiveCwd(),
			branch: p.Meta.GitBranch,
		}
	})
	if snap.cwd != "" || snap.branch != "" {
		t.Fatalf("pane metadata after disabled auto refresh = (%q, %q), want empty", snap.cwd, snap.branch)
	}
}

func TestIdleTimeoutEventEmitsExitedWhenPaneHasNoChildren(t *testing.T) {
	t.Parallel()

	sess := newSession("test-idle-timeout-emits-exited")
	stopCrashCheckpointLoop(t, sess)
	defer stopSessionBackgroundLoops(t, sess)

	pane := newProxyPane(1, mux.PaneMeta{
		Name:  "pane-1",
		Host:  mux.DefaultHost,
		Color: "f5e0dc",
	}, 80, 23, nil, nil, nil)
	w := mux.NewWindow(pane, 80, 23)
	w.ID = 1
	w.Name = "window-1"
	sess.Windows = []*mux.Window{w}
	sess.ActiveWindowID = w.ID
	sess.Panes = []*mux.Pane{pane}

	res := sess.enqueueEventSubscribe(sess.context(), eventFilter{Types: []string{EventExited}}, false)
	if res.sub == nil {
		t.Fatal("exited subscribe returned nil subscription")
	}
	defer sess.enqueueEventUnsubscribe(res.sub)

	sess.enqueueIdleTimeout(pane.ID)

	select {
	case data := <-res.sub.Ch:
		var ev Event
		if err := json.Unmarshal(data, &ev); err != nil {
			t.Fatalf("json.Unmarshal: %v", err)
		}
		if ev.Type != EventExited || ev.PaneID != pane.ID || ev.PaneName != "pane-1" {
			t.Fatalf("unexpected exited event: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for exited event")
	}
}

func TestIdleTimeoutEventEmitsExitedAsyncWithoutBlockingLoop(t *testing.T) {
	t.Parallel()

	sess := newSession("test-idle-timeout-async")
	stopCrashCheckpointLoop(t, sess)
	defer stopSessionBackgroundLoops(t, sess)

	pane := newProxyPane(1, mux.PaneMeta{
		Name:  "pane-1",
		Host:  mux.DefaultHost,
		Color: "f5e0dc",
	}, 80, 23, nil, nil, nil)
	w := mux.NewWindow(pane, 80, 23)
	w.ID = 1
	w.Name = "window-1"
	sess.Windows = []*mux.Window{w}
	sess.ActiveWindowID = w.ID
	sess.Panes = []*mux.Pane{pane}

	// Subscribe to both idle and exited events to verify ordering.
	res := sess.enqueueEventSubscribe(sess.context(), eventFilter{Types: []string{EventIdle, EventExited}}, false)
	if res.sub == nil {
		t.Fatal("subscribe returned nil")
	}
	defer sess.enqueueEventUnsubscribe(res.sub)

	sess.enqueueIdleTimeout(pane.ID)

	// Collect both events — idle should arrive first, exited second.
	var events []Event
	for i := 0; i < 2; i++ {
		select {
		case data := <-res.sub.Ch:
			var ev Event
			if err := json.Unmarshal(data, &ev); err != nil {
				t.Fatalf("json.Unmarshal: %v", err)
			}
			events = append(events, ev)
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for event %d; got %d events so far", i+1, len(events))
		}
	}

	if events[0].Type != EventIdle {
		t.Fatalf("first event = %q, want %q", events[0].Type, EventIdle)
	}
	if events[1].Type != EventExited {
		t.Fatalf("second event = %q, want %q", events[1].Type, EventExited)
	}
	if events[1].PaneID != pane.ID || events[1].PaneName != "pane-1" {
		t.Fatalf("exited event pane mismatch: %+v", events[1])
	}
}

func TestIdleTimeoutEventSkipsExitedWhenPaneIsBusy(t *testing.T) {
	t.Parallel()

	sess := newSession("test-idle-timeout-busy")
	stopCrashCheckpointLoop(t, sess)
	defer stopSessionBackgroundLoops(t, sess)

	// Test the result-event path directly: enqueue a non-idle result
	// instead of going through AgentStatus (which needs a real process).
	pane := newProxyPane(1, mux.PaneMeta{
		Name:  "pane-1",
		Host:  mux.DefaultHost,
		Color: "f5e0dc",
	}, 80, 23, nil, nil, nil)
	w := mux.NewWindow(pane, 80, 23)
	w.ID = 1
	w.Name = "window-1"
	sess.Windows = []*mux.Window{w}
	sess.ActiveWindowID = w.ID
	sess.Panes = []*mux.Pane{pane}

	res := sess.enqueueEventSubscribe(sess.context(), eventFilter{Types: []string{EventExited}}, false)
	if res.sub == nil {
		t.Fatal("subscribe returned nil")
	}
	defer sess.enqueueEventUnsubscribe(res.sub)

	// Directly enqueue a non-idle result — this simulates AgentStatus
	// reporting the pane as busy.
	sess.enqueueEvent(sess.context(), agentIdleCheckResultEvent{
		paneID:   pane.ID,
		paneName: "pane-1",
		host:     mux.DefaultHost,
		idle:     false,
	})

	// Enqueue a no-op event after to ensure the result was processed.
	sess.enqueueEvent(sess.context(), crashCheckpointWrittenEvent{path: ""})

	// No EventExited should arrive.
	select {
	case data := <-res.sub.Ch:
		t.Fatalf("unexpected exited event: %s", data)
	case <-time.After(50 * time.Millisecond):
		// Expected: no exited event for a busy pane.
	}
}

func TestStopSessionBackgroundLoopsKeepsLateEnqueueClosed(t *testing.T) {
	t.Parallel()

	sess := newSession("stop-keeps-closed")
	stopCrashCheckpointLoop(t, sess)
	stopSessionBackgroundLoops(t, sess)

	if sess.sessionEventStop == nil {
		t.Fatal("sessionEventStop = nil, want closed channel retained")
	}
	if sess.enqueueEvent(sess.context(), crashCheckpointWrittenEvent{path: "/tmp/checkpoint.json"}) {
		t.Fatal("enqueueEvent() = true after stop, want false")
	}
}

func TestStopEventLoopIgnoresAlreadyClosedStopChannel(t *testing.T) {
	t.Parallel()

	sess := &Session{
		sessionEventStop: make(chan struct{}),
		sessionEventDone: make(chan struct{}),
	}
	close(sess.sessionEventStop)

	done := make(chan struct{})
	go func() {
		defer close(done)
		sess.stopEventLoop()
	}()

	select {
	case <-done:
		t.Fatal("stopEventLoop returned before sessionEventDone closed")
	case <-time.After(20 * time.Millisecond):
	}

	close(sess.sessionEventDone)

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("stopEventLoop did not return after sessionEventDone closed")
	}
}

func TestUIEventCmdIncrementsClientGenerationOnlyOnRealChanges(t *testing.T) {
	t.Parallel()

	sess := newSession("test-ui-event-generation")
	stopCrashCheckpointLoop(t, sess)
	defer stopSessionBackgroundLoops(t, sess)

	cc := &clientConn{ID: "client-1", inputIdle: true}

	uiEventCmd{cc: cc, uiEvent: proto.UIEventInputBusy}.handle(sess.context(), sess)
	if cc.uiGeneration != 1 {
		t.Fatalf("uiGeneration after first busy = %d, want 1", cc.uiGeneration)
	}

	uiEventCmd{cc: cc, uiEvent: proto.UIEventInputBusy}.handle(sess.context(), sess)
	if cc.uiGeneration != 1 {
		t.Fatalf("uiGeneration after duplicate busy = %d, want 1", cc.uiGeneration)
	}

	uiEventCmd{cc: cc, uiEvent: proto.UIEventInputIdle}.handle(sess.context(), sess)
	if cc.uiGeneration != 2 {
		t.Fatalf("uiGeneration after idle = %d, want 2", cc.uiGeneration)
	}
}

func TestUIEventCmdClientFocusAlwaysIncrementsGeneration(t *testing.T) {
	t.Parallel()

	sess := newSession("test-ui-event-client-focus")
	stopCrashCheckpointLoop(t, sess)
	defer stopSessionBackgroundLoops(t, sess)

	cc := &clientConn{ID: "client-1", inputIdle: true}

	uiEventCmd{cc: cc, uiEvent: proto.UIEventClientFocusGained}.handle(sess.context(), sess)
	if cc.uiGeneration != 1 {
		t.Fatalf("uiGeneration after first client focus = %d, want 1", cc.uiGeneration)
	}

	uiEventCmd{cc: cc, uiEvent: proto.UIEventClientFocusGained}.handle(sess.context(), sess)
	if cc.uiGeneration != 2 {
		t.Fatalf("uiGeneration after second client focus = %d, want 2", cc.uiGeneration)
	}
}

func readMsgWithTimeout(t *testing.T, conn net.Conn) *Message {
	t.Helper()

	return readMsgWithTimeoutDuration(t, conn, time.Second)
}

func readMsgWithTimeoutDuration(t *testing.T, conn net.Conn, timeout time.Duration) *Message {
	t.Helper()

	if err := conn.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		t.Fatalf("SetReadDeadline: %v", err)
	}
	defer mustSetReadDeadline(t, conn, time.Time{})

	msg, err := readMsgOnConn(conn)
	if err != nil {
		t.Fatalf("ReadMsg: %v", err)
	}

	return msg
}

func readUntil(t *testing.T, conn net.Conn, want func(*Message) bool) *Message {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		msg := readMsgWithTimeout(t, conn)
		if want(msg) {
			return msg
		}
	}
	t.Fatal("timeout waiting for matching message")
	return nil
}

func waitUntil(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition was not met")
}
