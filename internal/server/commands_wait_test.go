package server

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	commandpkg "github.com/weill-labs/amux/internal/server/commands"

	"github.com/weill-labs/amux/internal/proto"
)

func TestCmdCursorAndWaitUsageAndUnknownKind(t *testing.T) {
	t.Parallel()

	srv, sess, cleanup := newCommandTestSession(t)
	defer cleanup()

	cursorUsage := runTestCommand(t, srv, sess, "cursor")
	if got := cursorUsage.cmdErr; got != "usage: cursor <layout|clipboard|ui> [--client <id>]" {
		t.Fatalf("cursor usage error = %q", got)
	}

	cursorUnknown := runTestCommand(t, srv, sess, "cursor", "bogus")
	if got := cursorUnknown.cmdErr; got != "unknown cursor kind: bogus" {
		t.Fatalf("cursor unknown kind error = %q", got)
	}
	cursorHook := runTestCommand(t, srv, sess, "cursor", "hook")
	if got := cursorHook.cmdErr; got != "unknown cursor kind: hook" {
		t.Fatalf("cursor hook error = %q", got)
	}

	waitUsage := runTestCommand(t, srv, sess, "wait")
	if got := waitUsage.cmdErr; got != "usage: wait <idle|busy|exited|ready|content|layout|clipboard|checkpoint|ui> ..." {
		t.Fatalf("wait usage error = %q", got)
	}

	waitUnknown := runTestCommand(t, srv, sess, "wait", "bogus")
	if got := waitUnknown.cmdErr; got != "unknown wait kind: bogus" {
		t.Fatalf("wait unknown kind error = %q", got)
	}
	waitHook := runTestCommand(t, srv, sess, "wait", "hook")
	if got := waitHook.cmdErr; got != "unknown wait kind: hook" {
		t.Fatalf("wait hook error = %q", got)
	}
}

func TestCmdWaitExitedUsage(t *testing.T) {
	t.Parallel()

	srv, sess, cleanup := newCommandTestSession(t)
	defer cleanup()

	res := runTestCommand(t, srv, sess, "wait", "exited")
	if got := res.cmdErr; got != "usage: wait exited <pane> [--timeout <duration>]" {
		t.Fatalf("wait-exited usage error = %q", got)
	}
}

func TestCmdWaitSubcommandsUsageAndParseErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "content usage",
			args:    []string{"content"},
			wantErr: "usage: wait content <pane> <substring> [--timeout <duration>]",
		},
		{
			name:    "idle usage",
			args:    []string{"idle"},
			wantErr: "usage: wait idle <pane> [--settle <duration>] [--timeout <duration>]",
		},
		{
			name:    "busy usage",
			args:    []string{"busy"},
			wantErr: "usage: wait busy <pane> [--timeout <duration>]",
		},
		{
			name:    "ui parse error",
			args:    []string{"ui"},
			wantErr: "usage: wait ui <event> [--client <id>] [--after N] [--timeout <duration>]",
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			sess := newSession("test-" + strings.ReplaceAll(tt.name, " ", "-"))
			stopCrashCheckpointLoop(t, sess)
			defer stopSessionBackgroundLoops(t, sess)

			msg := runOneShotCommand(t, sess, tt.args, commandRegistry["wait"])
			if got := msg.CmdErr; got != tt.wantErr {
				t.Fatalf("command error = %q, want %q", got, tt.wantErr)
			}
		})
	}
}

func TestWaitForUIEventCurrentMatchWithoutAfterReturnsImmediately(t *testing.T) {
	t.Parallel()

	sess := newSession("test-wait-ui-current-no-after")
	stopCrashCheckpointLoop(t, sess)
	defer stopSessionBackgroundLoops(t, sess)

	cc := newClientConn(nil)
	cc.ID = "client-1"
	cc.copyModeShown = true
	cc.uiGeneration = 3
	defer cc.Close()

	mustSessionQuery(t, sess, func(sess *Session) struct{} {
		sess.ensureClientManager().setClientsForTest(cc)
		return struct{}{}
	})

	clientID, err := waitForUIEvent(sess.context(), sess, "", proto.UIEventCopyModeShown, 0, false, 50*time.Millisecond)
	if err != nil {
		t.Fatalf("waitForUIEvent current match: %v", err)
	}
	if clientID != "client-1" {
		t.Fatalf("client ID = %q, want %q", clientID, "client-1")
	}
}

func TestWaitForNextUIEventWaitsForFreshTransition(t *testing.T) {
	t.Parallel()

	sess := newSession("test-wait-ui-next-event")
	stopCrashCheckpointLoop(t, sess)
	defer stopSessionBackgroundLoops(t, sess)

	cc := newClientConn(nil)
	cc.ID = "client-1"
	cc.inputIdle = true
	cc.uiGeneration = 2
	defer cc.Close()

	mustSessionQuery(t, sess, func(sess *Session) struct{} {
		sess.ensureClientManager().setClientsForTest(cc)
		return struct{}{}
	})

	snapshot, err := sess.queryUIClientContext(sess.context(), "client-1", proto.UIEventInputIdle)
	if err != nil {
		t.Fatalf("queryUIClient: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		done <- waitForNextUIEventContext(sess.context(), sess, snapshot, proto.UIEventInputIdle, 250*time.Millisecond)
	}()

	select {
	case err := <-done:
		t.Fatalf("waitForNextUIEvent returned early: %v", err)
	case <-time.After(20 * time.Millisecond):
	}

	sess.enqueueUIEvent(cc, proto.UIEventInputBusy)
	sess.enqueueUIEvent(cc, proto.UIEventInputIdle)

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("waitForNextUIEvent error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("waitForNextUIEvent did not return after fresh idle event")
	}
}

func TestCmdWaitTransitionCommandsDefaultToNextChange(t *testing.T) {
	t.Parallel()

	t.Run("layout", func(t *testing.T) {
		t.Parallel()

		srv, sess, cleanup := newCommandTestSession(t)
		defer cleanup()
		sess.generation.Store(4)

		peerConn, _, done := startAsyncCommand(t, srv, sess, "wait", "layout", "--timeout", "5s")

		waitUntil(t, func() bool {
			return mustSessionQuery(t, sess, func(sess *Session) bool {
				return sess.waiters.layoutWaiterRegistered(4)
			})
		})

		select {
		case <-done:
			t.Fatal("wait layout returned before next generation")
		case <-time.After(20 * time.Millisecond):
		}

		sess.enqueueCommandMutation(func(s *MutationContext) commandpkg.Result {
			gen := s.generation.Add(1)
			s.notifyLayoutWaiters(gen)
			return commandpkg.Result{}
		})

		msg := readMsgWithTimeout(t, peerConn)
		if got := msg.CmdOutput; got != "5\n" {
			t.Fatalf("wait layout output = %q", got)
		}

		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("wait layout command did not return")
		}
	})

	t.Run("clipboard", func(t *testing.T) {
		t.Parallel()

		srv, sess, cleanup := newCommandTestSession(t)
		defer cleanup()
		sess.waiters.setClipboardStateForTest(2, "old")

		peerConn, _, done := startAsyncCommand(t, srv, sess, "wait", "clipboard", "--timeout", "5s")

		waitUntil(t, func() bool {
			return mustSessionQuery(t, sess, func(sess *Session) bool {
				return sess.waiters.clipboardWaiterRegistered(2)
			})
		})

		select {
		case <-done:
			t.Fatal("wait clipboard returned before next update")
		case <-time.After(20 * time.Millisecond):
		}

		sess.enqueueCommandMutation(func(s *MutationContext) commandpkg.Result {
			s.waiters.recordClipboard([]byte("new"))
			return commandpkg.Result{}
		})

		msg := readMsgWithTimeout(t, peerConn)
		if got := msg.CmdOutput; got != "new\n" {
			t.Fatalf("wait clipboard output = %q", got)
		}

		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("wait clipboard command did not return")
		}
	})

	t.Run("checkpoint", func(t *testing.T) {
		t.Parallel()

		srv, sess, cleanup := newCommandTestSession(t)
		defer cleanup()
		sess.waiters.setCrashCheckpointStateForTest(2, "/tmp/old-checkpoint.json")

		peerConn, _, done := startAsyncCommand(t, srv, sess, "wait", "checkpoint", "--timeout", "5s")

		waitUntil(t, func() bool {
			return mustSessionQuery(t, sess, func(sess *Session) bool {
				return sess.waiters.checkpointWaiterRegistered(2)
			})
		})

		select {
		case <-done:
			t.Fatal("wait checkpoint returned before next write")
		case <-time.After(20 * time.Millisecond):
		}

		if !sess.enqueueEvent(sess.context(), crashCheckpointWrittenEvent{path: "/tmp/new-checkpoint.json"}) {
			t.Fatal("enqueueEvent(crashCheckpointWrittenEvent) = false")
		}

		msg := readMsgWithTimeout(t, peerConn)
		if got := msg.CmdOutput; got != "3 /tmp/new-checkpoint.json\n" {
			t.Fatalf("wait checkpoint output = %q", got)
		}

		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("wait checkpoint command did not return")
		}
	})
}

func TestCmdWaitCheckpointTimeout(t *testing.T) {
	t.Parallel()

	srv, sess, cleanup := newCommandTestSession(t)
	defer cleanup()
	sess.waiters.setCrashCheckpointStateForTest(7, "/tmp/old-checkpoint.json")

	res := runTestCommand(t, srv, sess, "wait", "checkpoint", "--after", "99", "--timeout", "1ms")
	if got := res.cmdErr; got != "timeout waiting for checkpoint write after 99" {
		t.Fatalf("wait checkpoint timeout error = %q", got)
	}
}

func TestQueryPaneForegroundState(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		paneID   uint32
		cancel   bool
		wantIdle bool
		wantErr  string
	}{
		{name: "existing pane reports its state", paneID: 1, wantIdle: true},
		{name: "missing pane names the wait goal", paneID: 9, wantErr: `pane "pane-9" disappeared while waiting to become busy`},
		{name: "query error is returned", paneID: 1, cancel: true, wantErr: context.Canceled.Error()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, sess, cleanup := newCommandTestSession(t)
			defer cleanup()
			pane := newTestPane(sess, 1, "pane-1")
			if _, err := enqueueSessionQueryOnState(sess.context(), sess, func(sess *Session) (struct{}, error) {
				sess.Panes = append(sess.Panes, pane)
				return struct{}{}, nil
			}); err != nil {
				t.Fatalf("add pane: %v", err)
			}

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tt.cancel {
				cancel()
			}
			st, err := queryPaneForegroundState(ctx, sess, tt.paneID, fmt.Sprintf("pane-%d", tt.paneID), "busy")
			gotErr := ""
			if err != nil {
				gotErr = err.Error()
			}
			if gotErr != tt.wantErr || st.Idle != tt.wantIdle {
				t.Fatalf("queryPaneForegroundState() = idle %v, err %q; want idle %v, err %q", st.Idle, gotErr, tt.wantIdle, tt.wantErr)
			}
		})
	}
}
