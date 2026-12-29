package test

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/weill-labs/amux/internal/render"
	"github.com/weill-labs/amux/internal/vt"
)

// ptyClientHarness runs a real interactive amux client in a PTY so tests can
// observe terminal mode sequences and decide how a terminal would encode
// logical keypresses in response.
type ptyClientHarness struct {
	tb   testing.TB
	cmd  *exec.Cmd
	ptmx *os.File

	mu       sync.Mutex
	output   []byte
	waitErr  error
	updateCh chan struct{}
	exited   chan struct{}
	readDone chan struct{}
	stopRead chan struct{}
}

func newPTYClientHarness(tb testing.TB, server *ServerHarness, envVars ...string) *ptyClientHarness {
	tb.Helper()
	return newPTYClientHarnessWithReadyScreen(tb, server, "[pane-1]", envVars...)
}

func newPTYClientHarnessWithReadyScreen(tb testing.TB, server *ServerHarness, readyText string, envVars ...string) *ptyClientHarness {
	tb.Helper()
	return newPTYClientHarnessForSessionWithReadyScreen(tb, server.session, server.home, server.coverDir, readyText, envVars...)
}

func newPTYClientHarnessForSession(tb testing.TB, session, home, coverDir string, envVars ...string) *ptyClientHarness {
	tb.Helper()

	cmd := newHermeticAmuxCommand(tb, "-s", session)
	env := cmd.Env
	for _, key := range []string{
		"AMUX_COLOR_PROFILE",
		"AMUX_PANE",
		"AMUX_SESSION",
		"COLORTERM",
		"CLICOLOR",
		"CLICOLOR_FORCE",
		"NO_COLOR",
		"SSH_CONNECTION",
		"TERM",
		"TERM_PROGRAM",
		"TMUX",
	} {
		env = removeEnv(env, key)
	}
	env = upsertEnv(env, "HOME", home)
	env = applyTestSocketDirEnv(env)
	// PTY integration tests exercise attach/render/input behavior, not terminal
	// profile probing or outer-session inheritance. Use a scrubbed terminal
	// environment so the compiled client behaves like the direct RunSession
	// harness instead of probing the fake PTY.
	env = upsertEnv(env, "TERM", "dumb")
	env = upsertEnv(env, "AMUX_NO_WATCH", "1")
	if coverDir != "" {
		env = upsertEnv(env, "GOCOVERDIR", coverDir)
	}
	env = append(env, envVars...)
	cmd.Env = env

	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: 80, Rows: 24})
	if err != nil {
		tb.Fatalf("starting PTY client: %v", err)
	}

	h := &ptyClientHarness{
		tb:       tb,
		cmd:      cmd,
		ptmx:     ptmx,
		updateCh: make(chan struct{}, 1),
		exited:   make(chan struct{}),
		readDone: make(chan struct{}),
		stopRead: make(chan struct{}),
	}

	go h.readLoop()
	go func() {
		err := cmd.Wait()
		h.mu.Lock()
		h.waitErr = err
		h.mu.Unlock()
		close(h.exited)
	}()

	tb.Cleanup(h.cleanup)

	return h
}

func newPTYClientHarnessForSessionWithReadyScreen(tb testing.TB, session, home, coverDir, readyText string, envVars ...string) *ptyClientHarness {
	tb.Helper()

	h := newPTYClientHarnessForSession(tb, session, home, coverDir, envVars...)

	if !h.waitReady(readyText, 10*time.Second) {
		tb.Fatalf("PTY client did not render ready text %q\nScreen:\n%s\nOutput:\n%s", readyText, h.screen(80, 24), h.outputString())
	}

	return h
}

// waitReady reports whether readyText is visible on the replayed screen.
// Matching the raw bytes is not enough: the client wraps each frame in a
// synchronized update (?2026h ... ?2026l), and the emulator holds the whole
// frame back until the closing sequence arrives. A frame bigger than one PTY
// read can put "[pane-N]" in the raw output while screen() still replays the
// previous (often blank) frame.
func (h *ptyClientHarness) waitReady(readyText string, timeout time.Duration) bool {
	h.tb.Helper()
	return h.waitForScreenText(readyText, timeout)
}

func (h *ptyClientHarness) cleanup() {
	select {
	case <-h.exited:
	default:
		h.detach()
		if !h.waitExited(3*time.Second) && h.cmd.Process != nil {
			_ = h.cmd.Process.Kill()
			<-h.exited
		}
	}
	_ = h.ptmx.Close()
}

func (h *ptyClientHarness) readLoop() {
	defer close(h.readDone)
	buf := make([]byte, 4096)
	for {
		select {
		case <-h.stopRead:
			return
		default:
		}
		n, err := h.ptmx.Read(buf)
		if n > 0 {
			h.appendOutput(buf[:n])
		}
		if err != nil {
			return
		}
	}
}

func (h *ptyClientHarness) appendOutput(p []byte) {
	h.mu.Lock()
	h.output = append(h.output, p...)
	h.mu.Unlock()
	select {
	case h.updateCh <- struct{}{}:
	default:
	}
}

func (h *ptyClientHarness) outputBytes() []byte {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]byte(nil), h.output...)
}

func (h *ptyClientHarness) outputString() string {
	return string(h.outputBytes())
}

func (h *ptyClientHarness) screen(width, height int) string {
	h.tb.Helper()
	term := vt.NewSafeEmulator(width, height)
	if _, err := term.Write(h.outputBytes()); err != nil {
		h.tb.Fatalf("replay PTY output: %v", err)
	}
	return render.MaterializeGrid(term.Render(), width, height)
}

func (h *ptyClientHarness) waitError() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.waitErr
}

func (h *ptyClientHarness) waitForOutput(substr string, timeout time.Duration) bool {
	h.tb.Helper()

	deadline := time.Now().Add(timeout)
	for {
		if bytes.Contains(h.outputBytes(), []byte(substr)) {
			return true
		}
		wait := time.Until(deadline)
		if wait <= 0 {
			return false
		}
		if wait > 50*time.Millisecond {
			wait = 50 * time.Millisecond
		}
		select {
		case <-h.updateCh:
		case <-h.readDone:
			return bytes.Contains(h.outputBytes(), []byte(substr))
		case <-time.After(wait):
		}
	}
}

func (h *ptyClientHarness) waitForScreenText(substr string, timeout time.Duration) bool {
	h.tb.Helper()
	return h.waitForScreen(func(screen string) bool { return strings.Contains(screen, substr) }, timeout)
}

// waitForScreen waits until the 80x24 replayed screen satisfies ok.
func (h *ptyClientHarness) waitForScreen(ok func(screen string) bool, timeout time.Duration) bool {
	h.tb.Helper()

	deadline := time.Now().Add(timeout)
	for {
		if ok(h.screen(80, 24)) {
			return true
		}
		wait := time.Until(deadline)
		if wait <= 0 {
			return false
		}
		if wait > 50*time.Millisecond {
			wait = 50 * time.Millisecond
		}
		select {
		case <-h.updateCh:
		case <-h.readDone:
			return ok(h.screen(80, 24))
		case <-time.After(wait):
		}
	}
}

func (h *ptyClientHarness) kittyKeyboardEnabled() bool {
	out := h.outputBytes()
	enableAt := bytes.LastIndex(out, []byte(render.KittyKeyboardEnable))
	disableAt := bytes.LastIndex(out, []byte(render.KittyKeyboardDisable))
	return enableAt >= 0 && enableAt > disableAt
}

func (h *ptyClientHarness) write(data []byte) {
	h.tb.Helper()
	if _, err := h.ptmx.Write(data); err != nil {
		h.tb.Fatalf("writing to PTY client: %v", err)
	}
}

func (h *ptyClientHarness) sendText(text string) {
	h.write([]byte(text))
}

func (h *ptyClientHarness) sendCtrl(letter byte) {
	h.tb.Helper()
	if letter < 'a' || letter > 'z' {
		h.tb.Fatalf("sendCtrl only supports lowercase ASCII letters, got %q", letter)
	}
	if h.kittyKeyboardEnabled() {
		h.write([]byte(fmt.Sprintf("\x1b[%d;5u", letter)))
		return
	}
	h.write([]byte{letter - 'a' + 1})
}

func (h *ptyClientHarness) detach() {
	h.tb.Helper()
	h.sendCtrl('a')
	h.sendText("d")
}

func (h *ptyClientHarness) waitExited(timeout time.Duration) bool {
	h.tb.Helper()
	select {
	case <-h.exited:
		return true
	case <-time.After(timeout):
		return false
	}
}
