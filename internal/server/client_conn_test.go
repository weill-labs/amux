package server

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
	commandpkg "github.com/weill-labs/amux/internal/server/commands"
)

func TestClientConnQueuesBroadcastsDuringBootstrap(t *testing.T) {
	t.Parallel()

	serverConn, peerConn := net.Pipe()
	t.Cleanup(func() { serverConn.Close() })
	t.Cleanup(func() { peerConn.Close() })

	cc := newClientConn(serverConn)
	t.Cleanup(cc.Close)
	cc.startBootstrap()

	layout := &proto.Message{
		Type: proto.MsgTypeLayout,
		Layout: &proto.LayoutSnapshot{
			Width:  80,
			Height: 23,
		},
	}
	cc.sendBroadcast(layout)
	cc.sendPaneOutput(&proto.Message{Type: proto.MsgTypePaneOutput, PaneID: 7, PaneData: []byte("live-output")}, 7, 9)

	assertNoClientMessage(t, peerConn)

	done := make(chan struct{})
	go func() {
		defer close(done)
		cc.finishBootstrap(map[uint32]uint64{7: 5})
	}()

	msg := readMsgWithTimeout(t, peerConn)
	if msg.Type != proto.MsgTypeLayout {
		t.Fatalf("first message type = %v, want layout", msg.Type)
	}
	if msg.Layout == nil || msg.Layout.Width != 80 || msg.Layout.Height != 23 {
		t.Fatalf("layout = %+v, want 80x23", msg.Layout)
	}

	msg = readMsgWithTimeout(t, peerConn)
	if msg.Type != proto.MsgTypePaneOutput {
		t.Fatalf("second message type = %v, want pane output", msg.Type)
	}
	if msg.PaneID != 7 || string(msg.PaneData) != "live-output" {
		t.Fatalf("pane output = pane %d %q, want pane 7 live-output", msg.PaneID, string(msg.PaneData))
	}

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("finishBootstrap did not return")
	}
}

func TestClientConnDropsStaleQueuedPaneOutputAfterBootstrap(t *testing.T) {
	t.Parallel()

	serverConn, peerConn := net.Pipe()
	t.Cleanup(func() { serverConn.Close() })
	t.Cleanup(func() { peerConn.Close() })

	cc := newClientConn(serverConn)
	t.Cleanup(cc.Close)
	cc.startBootstrap()
	cc.sendPaneOutput(&proto.Message{Type: proto.MsgTypePaneOutput, PaneID: 3, PaneData: []byte("stale")}, 3, 5)

	done := make(chan struct{})
	go func() {
		defer close(done)
		cc.finishBootstrap(map[uint32]uint64{3: 5})
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("finishBootstrap did not return")
	}

	assertNoClientMessage(t, peerConn)

	sendDone := make(chan struct{})
	go func() {
		defer close(sendDone)
		cc.sendPaneOutput(&proto.Message{Type: proto.MsgTypePaneOutput, PaneID: 3, PaneData: []byte("fresh")}, 3, 6)
	}()
	select {
	case <-sendDone:
	case <-time.After(time.Second):
		t.Fatal("sendPaneOutput blocked before client read")
	}
	msg := readMsgWithTimeout(t, peerConn)
	if msg.Type != proto.MsgTypePaneOutput {
		t.Fatalf("message type = %v, want pane output", msg.Type)
	}
	if string(msg.PaneData) != "fresh" {
		t.Fatalf("pane output = %q, want fresh", string(msg.PaneData))
	}
}

func TestClientConnSendPaneOutputDoesNotBlockOnUnreadClient(t *testing.T) {
	t.Parallel()

	serverConn, peerConn := net.Pipe()
	t.Cleanup(func() { serverConn.Close() })
	t.Cleanup(func() { peerConn.Close() })

	cc := newClientConn(serverConn)
	t.Cleanup(cc.Close)

	done := make(chan struct{})
	go func() {
		defer close(done)
		cc.sendPaneOutput(&proto.Message{Type: proto.MsgTypePaneOutput, PaneID: 9, PaneData: []byte("hello")}, 9, 1)
	}()

	select {
	case <-done:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("sendPaneOutput blocked on unread client")
	}

	msg := readMsgWithTimeout(t, peerConn)
	if msg.Type != proto.MsgTypePaneOutput {
		t.Fatalf("message type = %v, want pane output", msg.Type)
	}
	if msg.PaneID != 9 || string(msg.PaneData) != "hello" {
		t.Fatalf("pane output = pane %d %q, want pane 9 hello", msg.PaneID, string(msg.PaneData))
	}
}

func TestClientConnSendBroadcastSyncDeliversMessage(t *testing.T) {
	t.Parallel()

	serverConn, peerConn := net.Pipe()
	t.Cleanup(func() { serverConn.Close() })
	t.Cleanup(func() { peerConn.Close() })

	cc := newClientConn(serverConn)
	t.Cleanup(cc.Close)

	done := make(chan struct{})
	go func() {
		defer close(done)
		cc.sendBroadcastSync(&proto.Message{Type: proto.MsgTypeServerReload}, time.Minute)
	}()

	msg := readMsgWithTimeout(t, peerConn)
	if msg.Type != proto.MsgTypeServerReload {
		t.Fatalf("message type = %v, want server reload", msg.Type)
	}

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("sendBroadcastSync did not return after delivery")
	}
}

func TestClientConnBootstrappingStateTracksLifecycle(t *testing.T) {
	t.Parallel()

	serverConn, peerConn := net.Pipe()
	t.Cleanup(func() { serverConn.Close() })
	t.Cleanup(func() { peerConn.Close() })

	cc := newClientConn(serverConn)
	t.Cleanup(cc.Close)

	if cc.isBootstrapping() {
		t.Fatal("new client should not report bootstrapping")
	}

	cc.startBootstrap()
	if !cc.isBootstrapping() {
		t.Fatal("startBootstrap should report bootstrapping")
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		cc.finishBootstrap(nil)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("finishBootstrap did not return")
	}

	if cc.isBootstrapping() {
		t.Fatal("finishBootstrap should clear bootstrapping state")
	}
}

func TestNilClientConnIsNotBootstrapping(t *testing.T) {
	t.Parallel()

	var cc *clientConn
	if cc.isBootstrapping() {
		t.Fatal("nil client should not report bootstrapping")
	}
}

func mustSetupSinglePaneSession(t *testing.T, sess *Session, writeOverride func([]byte) (int, error)) *mux.Pane {
	t.Helper()

	pane := newFakePane(1, mux.PaneMeta{
		Name:  "pane-1",
		Host:  mux.DefaultHost,
		Color: "f5e0dc",
	}, 80, 23, nil, nil, writeOverride)
	w := mux.NewWindow(pane, 80, 23)
	w.ID = 1
	w.Name = "window-1"

	res := sess.enqueueCommandMutation(func(sess *MutationContext) commandMutationResult {
		sess.Windows = []*mux.Window{w}
		sess.ActiveWindowID = w.ID
		sess.Panes = []*mux.Pane{pane}
		return commandMutationResult{}
	})
	if res.err != nil {
		t.Fatalf("setup session: %v", res.err)
	}

	return pane
}

func TestClientConnQueuesInputBehindBusySessionActor(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		input *proto.Message
	}{
		{
			name:  "active input",
			input: &proto.Message{Type: proto.MsgTypeInput, Input: []byte("hello")},
		},
		{
			name:  "targeted input",
			input: &proto.Message{Type: proto.MsgTypeInputPane, PaneID: 1, PaneData: []byte("hello")},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			sess := newSession("test-client-input-fast-path")
			stopCrashCheckpointLoop(t, sess)
			defer stopSessionBackgroundLoops(t, sess)

			writes := make(chan []byte, 1)
			mustSetupSinglePaneSession(t, sess, func(data []byte) (int, error) {
				writes <- append([]byte(nil), data...)
				return len(data), nil
			})

			release := make(chan struct{})
			released := false
			t.Cleanup(func() {
				if !released {
					close(release)
				}
			})
			blocker := blockingSessionEvent{entered: make(chan struct{}), release: release}
			if !sess.enqueueEvent(sess.context(), blocker) {
				t.Fatal("enqueue blocking event")
			}
			select {
			case <-blocker.entered:
			case <-time.After(time.Second):
				t.Fatal("blocking event did not start")
			}

			serverConn, peerConn := net.Pipe()
			t.Cleanup(func() { peerConn.Close() })
			t.Cleanup(func() { serverConn.Close() })

			cc := newClientConn(serverConn)
			t.Cleanup(cc.Close)

			done := make(chan struct{})
			go func() {
				defer close(done)
				cc.readLoop(&Server{}, sess)
			}()

			writeDone := make(chan error, 1)
			go func() {
				writeDone <- writeMsgOnConn(peerConn, tt.input)
			}()

			select {
			case err := <-writeDone:
				if err != nil {
					t.Fatalf("WriteMsg input = %v", err)
				}
			case <-time.After(200 * time.Millisecond):
				t.Fatal("input blocked on busy session actor")
			}

			select {
			case got := <-writes:
				t.Fatalf("input reached pane before actor released: %q", string(got))
			case <-time.After(50 * time.Millisecond):
			}

			released = true
			close(release)

			select {
			case got := <-writes:
				if string(got) != "hello" {
					t.Fatalf("input write = %q, want hello", string(got))
				}
			case <-time.After(time.Second):
				t.Fatal("queued input did not reach pane after actor release")
			}

			if err := writeMsgOnConn(peerConn, &proto.Message{Type: proto.MsgTypeDetach}); err != nil {
				t.Fatalf("WriteMsg detach: %v", err)
			}

			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("readLoop did not exit after detach")
			}
		})
	}
}

func TestClientConnLiveInputDoesNotBlockOnBlockedPaneWriter(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		firstInput *proto.Message
		nextInput  *proto.Message
	}{
		{
			name:       "active input",
			firstInput: &proto.Message{Type: proto.MsgTypeInput, Input: []byte("first")},
			nextInput:  &proto.Message{Type: proto.MsgTypeInput, Input: []byte("second")},
		},
		{
			name:       "targeted input",
			firstInput: &proto.Message{Type: proto.MsgTypeInputPane, PaneID: 1, PaneData: []byte("first")},
			nextInput:  &proto.Message{Type: proto.MsgTypeInputPane, PaneID: 1, PaneData: []byte("second")},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			sess := newSession("test-client-live-input-fast-path")
			stopCrashCheckpointLoop(t, sess)
			defer stopSessionBackgroundLoops(t, sess)

			release := make(chan struct{})
			started := make(chan struct{}, 1)
			writes := make(chan []byte, 2)

			mustSetupSinglePaneSession(t, sess, func(data []byte) (int, error) {
				copyData := append([]byte(nil), data...)
				if string(copyData) == "first" {
					started <- struct{}{}
					<-release
				}
				writes <- copyData
				return len(data), nil
			})

			serverConn, peerConn := net.Pipe()
			t.Cleanup(func() { peerConn.Close() })
			t.Cleanup(func() { serverConn.Close() })

			cc := newClientConn(serverConn)
			t.Cleanup(cc.Close)

			done := make(chan struct{})
			go func() {
				defer close(done)
				cc.readLoop(&Server{}, sess)
			}()

			if err := writeMsgOnConn(peerConn, tt.firstInput); err != nil {
				t.Fatalf("WriteMsg first input: %v", err)
			}

			select {
			case <-started:
			case <-time.After(time.Second):
				t.Fatal("first pane write did not start")
			}

			nextDone := make(chan error, 1)
			go func() {
				nextDone <- writeMsgOnConn(peerConn, tt.nextInput)
			}()

			select {
			case err := <-nextDone:
				if err != nil {
					t.Fatalf("WriteMsg next input = %v", err)
				}
			case <-time.After(200 * time.Millisecond):
				t.Fatal("second client write blocked on the first pane write")
			}

			close(release)

			if got := <-writes; string(got) != "first" {
				t.Fatalf("first pane write = %q, want %q", got, "first")
			}
			if got := <-writes; string(got) != "second" {
				t.Fatalf("second pane write = %q, want %q", got, "second")
			}

			if err := writeMsgOnConn(peerConn, &proto.Message{Type: proto.MsgTypeDetach}); err != nil {
				t.Fatalf("WriteMsg detach: %v", err)
			}

			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("readLoop did not exit after detach")
			}
		})
	}
}

// blockedReplyLivenessBound bounds how long the detach write may take while
// the command reply writer is blocked. readLoop hands commands to a queue
// goroutine, so the detach is read as soon as readLoop is scheduled; a
// regression that writes the reply on readLoop blocks it forever, because
// the peer never reads. The bound only has to separate "eventually" from
// "never", so it is generous enough not to fail on scheduling delay under load.
const blockedReplyLivenessBound = 10 * time.Second

func TestClientConnReadLoopCommandRepliesDoNotBlockOnBlockedWriter(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		command string
		server  *Server
	}{
		{
			name:    "unknown command",
			command: "nope",
			server:  &Server{},
		},
		{
			name:    "reply output",
			command: "reply",
			server: &Server{commands: map[string]CommandHandler{
				"reply": func(ctx *CommandContext) {
					ctx.reply("ok\n")
				},
			}},
		},
		{
			name:    "reply error",
			command: "reply-err",
			server: &Server{commands: map[string]CommandHandler{
				"reply-err": func(ctx *CommandContext) {
					ctx.replyErr("boom")
				},
			}},
		},
		{
			name:    "mutation bell and empty result",
			command: "bell",
			server: &Server{commands: map[string]CommandHandler{
				"bell": func(ctx *CommandContext) {
					ctx.replyCommandMutation(commandMutationResult{bell: true})
				},
			}},
		},
		{
			name:    "stream sender",
			command: "stream",
			server: &Server{commands: map[string]CommandHandler{
				"stream": func(ctx *CommandContext) {
					ctx.applyCommandResult(commandpkg.Result{
						Stream: func(sender commandpkg.StreamSender) error {
							return sender.Send(&proto.Message{
								Type:      proto.MsgTypeCmdResult,
								CmdOutput: "stream\n",
							})
						},
					})
				},
			}},
		},
		{
			name:    "panic recovery",
			command: "panic",
			server: &Server{commands: map[string]CommandHandler{
				"panic": func(*CommandContext) {
					panic("boom")
				},
			}},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			sess := newSession("test-client-command-read-loop-fast-path")
			stopCrashCheckpointLoop(t, sess)
			defer stopSessionBackgroundLoops(t, sess)

			serverConn, peerConn := net.Pipe()
			t.Cleanup(func() { _ = peerConn.Close() })
			t.Cleanup(func() { _ = serverConn.Close() })

			cc := newClientConn(serverConn)
			t.Cleanup(cc.Close)

			done := make(chan struct{})
			go func() {
				defer close(done)
				cc.readLoop(tt.server, sess)
			}()

			if err := writeMsgOnConn(peerConn, &proto.Message{Type: proto.MsgTypeCommand, CmdName: tt.command}); err != nil {
				t.Fatalf("WriteMsg command: %v", err)
			}

			detachDone := make(chan error, 1)
			go func() {
				detachDone <- writeMsgOnConn(peerConn, &proto.Message{Type: proto.MsgTypeDetach})
			}()

			select {
			case err := <-detachDone:
				if err != nil {
					t.Fatalf("WriteMsg detach = %v", err)
				}
			case <-time.After(blockedReplyLivenessBound):
				cc.Close()
				<-detachDone
				t.Fatal("detach blocked on a blocked command reply")
			}

			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("readLoop did not exit after detach")
			}
		})
	}
}

func TestClientConnHandleCommandIgnoresClosedWriterOnReplyPaths(t *testing.T) {
	t.Parallel()

	sess := newSession("test-client-command-closed-writer")
	stopCrashCheckpointLoop(t, sess)
	defer stopSessionBackgroundLoops(t, sess)

	t.Run("unknown command", func(t *testing.T) {
		cc := newClientConn(discardConn{})
		cc.Close()

		cc.handleCommand(&Server{}, sess, &proto.Message{Type: proto.MsgTypeCommand, CmdName: "nope"})
	})

	t.Run("panic response", func(t *testing.T) {
		cc := newClientConn(discardConn{})
		cc.Close()

		srv := &Server{commands: map[string]CommandHandler{
			"panic": func(*CommandContext) {
				panic("boom")
			},
		}}

		cc.handleCommand(srv, sess, &proto.Message{Type: proto.MsgTypeCommand, CmdName: "panic"})
	})
}

func TestClientConnTypeKeyQueueDoesNotBlockOnBlockedWriter(t *testing.T) {
	t.Parallel()

	serverConn, peerConn := net.Pipe()
	t.Cleanup(func() { _ = peerConn.Close() })
	t.Cleanup(func() { _ = serverConn.Close() })

	cc := newClientConn(serverConn)
	cc.ID = "client-1"
	cc.initTypeKeyQueue()
	t.Cleanup(cc.Close)

	done := make(chan error, 1)
	go func() {
		done <- cc.enqueueTypeKeysToPane(1, []encodedKeyChunk{{data: []byte("ab")}})
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("enqueueTypeKeysToPane() = %v", err)
		}
	case <-time.After(200 * time.Millisecond):
		cc.Close()
		<-done
		t.Fatal("enqueueTypeKeysToPane blocked on a stuck client writer")
	}
}

func TestClientConnActiveInputPaneForWriteSwitchesSessionSizeToLatestClient(t *testing.T) {
	t.Parallel()

	sess := newSession("test-client-input-latest-size")
	stopCrashCheckpointLoop(t, sess)
	defer stopSessionBackgroundLoops(t, sess)

	pane := newFakePane(1, mux.PaneMeta{
		Name:  "pane-1",
		Host:  mux.DefaultHost,
		Color: "f5e0dc",
	}, 80, 23, nil, nil, func(data []byte) (int, error) {
		return len(data), nil
	})
	w := mux.NewWindow(pane, 80, 23)
	w.ID = 1
	w.Name = "window-1"

	owner := newClientConn(discardConn{})
	t.Cleanup(owner.Close)
	owner.ID = "client-1"
	owner.cols = 80
	owner.rows = 24

	cc := newClientConn(discardConn{})
	t.Cleanup(cc.Close)
	cc.ID = "client-2"
	cc.cols = 60
	cc.rows = 20

	res := sess.enqueueCommandMutation(func(sess *MutationContext) commandMutationResult {
		sess.Windows = []*mux.Window{w}
		sess.ActiveWindowID = w.ID
		sess.Panes = []*mux.Pane{pane}
		sess.ensureClientManager().setClientsForTest(owner, cc)
		sess.ensureClientManager().setSizeOwnerForTest(owner)
		return commandMutationResult{}
	})
	if res.err != nil {
		t.Fatalf("setup session: %v", res.err)
	}

	if got := cc.activeInputPaneForWrite(sess); got != pane {
		t.Fatalf("activeInputPaneForWrite = %v, want pane-1", got)
	}

	state := mustSessionQuery(t, sess, func(sess *Session) struct {
		width  int
		height int
		owner  *clientConn
	} {
		w := sess.activeWindow()
		return struct {
			width  int
			height int
			owner  *clientConn
		}{
			width:  w.Width,
			height: w.Height,
			owner:  sess.currentSizeClient(),
		}
	})
	if state.width != 60 || state.height != 19 {
		t.Fatalf("active window size = %dx%d, want 60x19", state.width, state.height)
	}
	if state.owner != cc {
		t.Fatalf("size owner = %v, want client-2", state.owner)
	}
}

func TestClientConnInputTargetTracksFocusAndWindowChanges(t *testing.T) {
	t.Parallel()

	sess := newSession("test-client-input-target")
	stopCrashCheckpointLoop(t, sess)
	defer stopSessionBackgroundLoops(t, sess)

	pane1Writes := make(chan []byte, 1)
	pane2Writes := make(chan []byte, 1)
	pane3Writes := make(chan []byte, 1)
	pane1 := newFakePane(1, mux.PaneMeta{Name: "pane-1", Host: mux.DefaultHost, Color: "f5e0dc"}, 80, 23, nil, nil, func(data []byte) (int, error) {
		pane1Writes <- append([]byte(nil), data...)
		return len(data), nil
	})
	pane2 := newFakePane(2, mux.PaneMeta{Name: "pane-2", Host: mux.DefaultHost, Color: "f2cdcd"}, 80, 23, nil, nil, func(data []byte) (int, error) {
		pane2Writes <- append([]byte(nil), data...)
		return len(data), nil
	})
	pane3 := newFakePane(3, mux.PaneMeta{Name: "pane-3", Host: mux.DefaultHost, Color: "f5c2e7"}, 80, 23, nil, nil, func(data []byte) (int, error) {
		pane3Writes <- append([]byte(nil), data...)
		return len(data), nil
	})

	window1 := mux.NewWindow(pane1, 80, 23)
	window1.ID = 1
	window1.Name = "window-1"
	if _, err := window1.Split(mux.SplitHorizontal, pane2); err != nil {
		t.Fatalf("Split: %v", err)
	}
	window1.FocusPane(pane1)

	window2 := mux.NewWindow(pane3, 80, 23)
	window2.ID = 2
	window2.Name = "window-2"

	res := sess.enqueueCommandMutation(func(sess *MutationContext) commandMutationResult {
		sess.Windows = []*mux.Window{window1, window2}
		sess.ActiveWindowID = window1.ID
		sess.Panes = []*mux.Pane{pane1, pane2, pane3}
		return commandMutationResult{}
	})
	if res.err != nil {
		t.Fatalf("setup session: %v", res.err)
	}

	serverConn, peerConn := net.Pipe()
	t.Cleanup(func() { peerConn.Close() })
	t.Cleanup(func() { serverConn.Close() })

	cc := newClientConn(serverConn)
	t.Cleanup(cc.Close)

	done := make(chan struct{})
	go func() {
		defer close(done)
		cc.readLoop(&Server{}, sess)
	}()

	assertReadLoopInputWrite(t, peerConn, pane1Writes, "one")

	res = sess.enqueueCommandMutation(func(sess *MutationContext) commandMutationResult {
		window1.FocusPane(pane2)
		return commandMutationResult{}
	})
	if res.err != nil {
		t.Fatalf("focus pane-2: %v", res.err)
	}
	assertReadLoopInputWrite(t, peerConn, pane2Writes, "two")

	res = sess.enqueueCommandMutation(func(sess *MutationContext) commandMutationResult {
		sess.ActiveWindowID = window2.ID
		return commandMutationResult{}
	})
	if res.err != nil {
		t.Fatalf("switch window: %v", res.err)
	}
	assertReadLoopInputWrite(t, peerConn, pane3Writes, "three")

	if err := writeMsgOnConn(peerConn, &proto.Message{Type: proto.MsgTypeDetach}); err != nil {
		t.Fatalf("WriteMsg detach: %v", err)
	}

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("readLoop did not exit after detach")
	}
}

type blockingSessionEvent struct {
	entered chan struct{}
	release <-chan struct{}
}

func (e blockingSessionEvent) handle(_ context.Context, _ *Session) {
	close(e.entered)
	<-e.release
}

func assertReadLoopInputWrite(t *testing.T, conn net.Conn, writes <-chan []byte, input string) {
	t.Helper()

	if err := writeMsgOnConn(conn, &proto.Message{Type: proto.MsgTypeInput, Input: []byte(input)}); err != nil {
		t.Fatalf("WriteMsg input: %v", err)
	}

	select {
	case got := <-writes:
		if string(got) != input {
			t.Fatalf("input write = %q, want %q", string(got), input)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for input %q to reach pane", input)
	}
}

func assertNoClientMessage(t *testing.T, conn net.Conn) {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
		t.Fatalf("SetReadDeadline: %v", err)
	}
	msg, err := readMsgOnConn(conn)
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		if err := conn.SetReadDeadline(time.Time{}); err != nil {
			t.Fatalf("reset read deadline: %v", err)
		}
		return
	}
	if err := conn.SetReadDeadline(time.Time{}); err != nil {
		t.Fatalf("reset read deadline: %v", err)
	}
	if err != nil {
		t.Fatalf("ReadMsg unexpected error: %v", err)
	}
	t.Fatalf("unexpected message during bootstrap: %+v", msg)
}
