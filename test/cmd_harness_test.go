package test

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/proto"
)

// cmdHarness holds the wait, capture and assert helpers that ServerHarness and
// AmuxHarness share. Both drive an amux server through its CLI, so the helpers
// only differ in how a command runs, how a JSON capture is parsed, and what
// diagnostics a failure prints. Each harness embeds a cmdHarness and fills in
// those hooks with its bind method.
type cmdHarness struct {
	tb testing.TB

	// label prefixes failure messages so a nested harness says which server
	// failed ("inner " for AmuxHarness, empty for ServerHarness).
	label string

	// run executes an amux command against the harness's session.
	run func(args ...string) string

	// captureJSONFn returns the parsed full-screen JSON capture.
	captureJSONFn func() proto.CaptureJSON

	// onFail returns diagnostics to append to a fatal failure message.
	onFail func(reason string) string

	// trackWait records a wait in progress for diagnostics and returns a
	// function that clears it. Nil when the harness does not track waits.
	trackWait func(state string) func()

	// split creates a new pane next to the active one.
	split func(root, vertical bool)
}

func (h *cmdHarness) track(state string) func() {
	if h.trackWait == nil {
		return func() {}
	}
	return h.trackWait(state)
}

// ---------------------------------------------------------------------------
// Capture
// ---------------------------------------------------------------------------

// capture returns the server-side composited screen (plain text 2D grid).
func (h *cmdHarness) capture() string {
	h.tb.Helper()
	return h.run("capture")
}

// captureLines returns the capture output split into rows.
func (h *cmdHarness) captureLines() []string {
	h.tb.Helper()
	return strings.Split(h.capture(), "\n")
}

// captureContentLines returns capture lines excluding the global bar.
func (h *cmdHarness) captureContentLines() []string {
	h.tb.Helper()
	var out []string
	for _, line := range h.captureLines() {
		if !isGlobalBar(line) {
			out = append(out, line)
		}
	}
	return out
}

// captureVerticalBorderCol finds a consistent vertical border column.
func (h *cmdHarness) captureVerticalBorderCol() int {
	h.tb.Helper()
	return findVerticalBorderCol(h.captureContentLines())
}

// captureHorizontalBorderRow finds a horizontal border row.
func (h *cmdHarness) captureHorizontalBorderRow() int {
	h.tb.Helper()
	return findHorizontalBorderRow(h.captureContentLines())
}

// globalBar returns the global bar line from the capture.
func (h *cmdHarness) globalBar() string {
	h.tb.Helper()
	return globalBarFromLines(h.captureLines())
}

// ---------------------------------------------------------------------------
// Assertions
// ---------------------------------------------------------------------------

// assertScreen fails the test if fn returns false for the current screen.
func (h *cmdHarness) assertScreen(msg string, fn func(string) bool) {
	h.tb.Helper()
	screen := h.capture()
	if !fn(screen) {
		h.tb.Errorf("%s\nScreen:\n%s", msg, screen)
	}
}

// jsonPane finds a pane by name in a CaptureJSON, or fails the test.
// Also fails if Position is nil (full-screen captures always set it).
func (h *cmdHarness) jsonPane(capture proto.CaptureJSON, name string) proto.CapturePane {
	h.tb.Helper()
	return jsonPaneFor(h.tb, capture, name)
}

// assertActive asserts that the named pane is the active pane.
func (h *cmdHarness) assertActive(name string) {
	h.tb.Helper()
	if !h.jsonPane(h.captureJSONFn(), name).Active {
		h.tb.Errorf("%s should be active, but is not", name)
	}
}

// assertInactive asserts that the named pane is not the active pane.
func (h *cmdHarness) assertInactive(name string) {
	h.tb.Helper()
	if h.jsonPane(h.captureJSONFn(), name).Active {
		h.tb.Errorf("%s should be inactive, but is active", name)
	}
}

// ---------------------------------------------------------------------------
// Synchronization
// ---------------------------------------------------------------------------

// generation returns the current layout generation counter.
func (h *cmdHarness) generation() uint64 {
	h.tb.Helper()
	return h.cursor("layout", "generation")
}

// cursor reads `amux cursor <kind>`, retrying while the server is not yet
// accepting connections. name labels the value in failure messages.
func (h *cmdHarness) cursor(kind, name string) uint64 {
	h.tb.Helper()
	deadline := time.Now().Add(5 * time.Second)
	retry := time.NewTicker(25 * time.Millisecond)
	defer retry.Stop()
	for {
		out := strings.TrimSpace(h.run("cursor", kind))
		n, err := strconv.ParseUint(out, 10, 64)
		if err == nil {
			return n
		}
		if !isCommandConnectError(out) || !time.Now().Before(deadline) {
			h.tb.Fatalf("parsing %s%s: %v (output: %q)\n%s", h.label, name, err, out, h.onFail(name+" parse failure"))
		}
		<-retry.C
	}
}

// waitLayout blocks until the layout generation exceeds afterGen.
func (h *cmdHarness) waitLayout(afterGen uint64) {
	h.tb.Helper()
	h.waitLayoutTimeout(afterGen, "5s")
}

// waitLayoutTimeout is like waitLayout but with a custom timeout.
func (h *cmdHarness) waitLayoutTimeout(afterGen uint64, timeout string) {
	h.tb.Helper()
	defer h.track(fmt.Sprintf("waiting for layout generation > %d (timeout %s)", afterGen, timeout))()
	out := h.run("wait", "layout", "--after", strconv.FormatUint(afterGen, 10), "--timeout", timeout)
	if strings.Contains(out, "timeout") {
		h.tb.Fatalf("%swait-layout timed out after generation %d\n%s", h.label, afterGen, h.onFail("wait-layout failure"))
	}
}

// waitLayoutOrTimeout is like waitLayoutTimeout but returns false on timeout
// instead of failing the test. Used in polling loops where timeout is a valid
// exit condition rather than a test failure.
func (h *cmdHarness) waitLayoutOrTimeout(afterGen uint64, timeout string) bool {
	h.tb.Helper()
	out := h.run("wait", "layout", "--after", strconv.FormatUint(afterGen, 10), "--timeout", timeout)
	return !strings.Contains(out, "timeout") && !isCommandConnectError(out)
}

func (h *cmdHarness) waitLayoutFor(afterGen uint64, waitFor time.Duration) bool {
	return h.waitLayoutOrTimeout(afterGen, waitFor.String())
}

// mustWait runs `amux wait <args...>` and fails the test when the wait times
// out or its target does not exist. label names the wait in the failure.
func (h *cmdHarness) mustWait(label string, args ...string) {
	h.tb.Helper()
	defer h.track("amux wait " + strings.Join(args, " "))()
	out := h.run(append([]string{"wait"}, args...)...)
	if strings.Contains(out, "timeout") || strings.Contains(out, "not found") {
		h.tb.Fatalf("%s: %s\n%s", label, strings.TrimSpace(out), h.onFail(label+" failure"))
	}
}

// waitIdle blocks until the named pane has emitted an idle transition and no
// foreground child process is still running. In a fresh harness that means the
// pane's shell is at its prompt: call it before typing a command that a short
// wait then times, since under load the shell can take seconds to start and
// keys typed before its prompt make the wait time shell startup too.
func (h *cmdHarness) waitIdle(pane string) {
	h.tb.Helper()
	h.mustWait("wait-idle "+pane, "idle", pane, "--timeout", "20s")
}

// shellReadyCommand prints shellReadyMarker. printf builds the marker at run
// time, so the echoed command line cannot match it. The marker stays on
// screen, so it must not contain text a caller waits for next: a marker
// containing "READY" would satisfy the mouse pass-through tests' wait for
// their script's READY before the script runs.
const (
	shellReadyCommand = `printf 'SH-%s\n' STARTED`
	shellReadyMarker  = "SH-STARTED"
)

// waitShellReady blocks until the named pane's shell has started and run a
// command: it types shellReadyCommand and waits for its output. A shell
// finishes its startup output before it reads its first command, so this
// gives the same guarantee as waitIdle for a fresh pane (keys typed next are
// read at a prompt, so a short wait after them times the command, not shell
// startup) without paying the vt-idle settle. The marker line stays on screen.
func (h *cmdHarness) waitShellReady(pane string) {
	h.tb.Helper()
	h.run("send-keys", pane, shellReadyCommand, "Enter")
	h.mustWait("wait-shell-ready "+pane, "content", pane, shellReadyMarker, "--timeout", "20s")
}

// waitForFunc polls the compositor capture until fn returns true or timeout.
// It waits on layout generation bumps between capture checks, avoiding
// sleep-based polling. Prefer waitLayout for layout changes.
func (h *cmdHarness) waitForFunc(fn func(string) bool, timeout time.Duration) bool {
	h.tb.Helper()
	defer h.track(fmt.Sprintf("waiting for plain capture predicate (timeout %v)", timeout))()
	_, ok := waitForValueWithLayout(
		func() (string, bool) {
			capture := h.capture()
			return capture, fn(capture)
		},
		h.generation,
		h.waitLayoutFor,
		timeout,
	)
	return ok
}

// waitForCaptureJSON polls JSON capture until fn returns true or timeout.
// It waits on layout generation bumps between capture checks instead of sleeping.
func (h *cmdHarness) waitForCaptureJSON(fn func(proto.CaptureJSON) bool, timeout time.Duration) (proto.CaptureJSON, bool) {
	h.tb.Helper()
	defer h.track(fmt.Sprintf("waiting for json capture predicate (timeout %v)", timeout))()
	return waitForCaptureJSONWithLayout(h.captureJSONFn, h.generation, h.waitLayoutFor, fn, timeout)
}

// ---------------------------------------------------------------------------
// Splits
// ---------------------------------------------------------------------------

func (h *cmdHarness) splitV()     { h.tb.Helper(); h.split(false, true) }
func (h *cmdHarness) splitH()     { h.tb.Helper(); h.split(false, false) }
func (h *cmdHarness) splitRootV() { h.tb.Helper(); h.split(true, true) }
func (h *cmdHarness) splitRootH() { h.tb.Helper(); h.split(true, false) }

func TestShellReadyCommandDoesNotEchoItsMarker(t *testing.T) {
	t.Parallel()

	if strings.Contains(shellReadyCommand, shellReadyMarker) {
		t.Fatalf("shellReadyCommand %q contains its marker %q, so its echo would satisfy waitShellReady", shellReadyCommand, shellReadyMarker)
	}
}
