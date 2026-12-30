package test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/procsignal"
	"github.com/weill-labs/amux/internal/proto"
	"github.com/weill-labs/amux/internal/server"
	"github.com/weill-labs/amux/internal/testenv"
)

// AmuxHarness embeds a ServerHarness as the "outer" amux and launches an
// "inner" amux inside the outer pane. Keybinding simulation flows through
// the outer send-keys → inner client key handler → inner server.
//
// Synchronization:
//   - Layout changes: layoutKeys() or changeLayout() (zero polling)
//   - Client UI overlays: uiGen() + sendKeys() + waitUIAfter()
//   - Shell output: waitFor(substr, timeout) via outer wait-for (blocking)
//   - No time.Sleep for synchronization
type AmuxHarness struct {
	cmdHarness
	outer              *ServerHarness
	inner              string // inner session name
	innerBin           string
	innerSocketDir     string
	session            string // alias for inner, used by extractFrame
	initialLeadHandled bool
}

// Nested harnesses that launch the shared package-level test binary serialize
// startup. The launch path runs an interactive client inside an outer PTY;
// under high parallelism, overlapping shared-binary startups can corrupt the
// initial client protocol stream before the harness has a stable inner client.
var nestedHarnessStartupMu sync.Mutex

func prepareInnerAmuxEnv(envVars []string) []string {
	out := append([]string(nil), envVars...)
	if _, ok := testenv.LookupEnv(out, "AMUX_NO_WATCH"); !ok {
		out = append(out, "AMUX_NO_WATCH=1")
	}
	return out
}

func needsNestedHarnessStartupLock(binPath string, _ []string) bool {
	return binPath == amuxBin
}

func buildInnerAmuxLaunchCommand(binPath, session, launchDir string, envVars []string) string {
	parts := make([]string, 0, 3)
	if launchDir != "" {
		parts = append(parts, fmt.Sprintf("cd %q &&", launchDir))
	}
	for _, kv := range envVars {
		parts = append(parts, shellQuoteEnvAssignment(kv))
	}
	parts = append(parts, fmt.Sprintf("%q -s %s", binPath, session))
	return strings.Join(parts, " ")
}

// shellQuoteEnvAssignment single-quotes the value of a KEY=value assignment
// when it holds characters the shell would split or expand (a PATH entry like
// "Application Support" would otherwise break the launch line).
func shellQuoteEnvAssignment(kv string) string {
	key, value, ok := strings.Cut(kv, "=")
	if !ok || value == "" || strings.Trim(value, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_@%+=:,./-") == "" {
		return kv
	}
	return key + "='" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

// launchInnerAmux types a command into the outer pane that starts the inner
// amux. The full launch line (env assignments included) goes in a script that
// the outer shell sources: typed directly, a long PATH can push it past the
// tty's canonical line limit (MAX_CANON is 1024 bytes on macOS), which cuts
// the line and the inner amux never starts.
func launchInnerAmux(tb testing.TB, outer *ServerHarness, scriptDir, command string) {
	tb.Helper()
	script := filepath.Join(scriptDir, "launch.sh")
	if err := os.WriteFile(script, []byte(command+"\n"), 0o600); err != nil {
		tb.Fatalf("writing inner amux launch script: %v", err)
	}
	outer.sendKeys("pane-1", innerAmuxLaunchKeys(script), "Enter")
}

func innerAmuxLaunchKeys(script string) string {
	return fmt.Sprintf(". %q", script)
}

// newAmuxHarness starts an outer amux server, launches an inner amux inside
// the outer pane, and waits for the inner amux to render its first pane.
func newAmuxHarness(tb testing.TB, envVars ...string) *AmuxHarness {
	tb.Helper()
	return newAmuxHarnessWithBin(tb, amuxBin, envVars...)
}

// newAmuxHarnessWithBin launches the inner amux from binPath instead of the
// default test binary. The outer harness still uses the standard test binary.
func newAmuxHarnessWithBin(tb testing.TB, binPath string, envVars ...string) *AmuxHarness {
	tb.Helper()
	return newAmuxHarnessWithBinInDir(tb, binPath, "", envVars...)
}

// newAmuxHarnessWithBinInDir launches the inner amux from binPath and, when
// launchDir is non-empty, starts it from that working directory.
func newAmuxHarnessWithBinInDir(tb testing.TB, binPath, launchDir string, envVars ...string) *AmuxHarness {
	tb.Helper()
	envVars = prepareInnerAmuxEnv(envVars)

	// The outer harness is just the container for the inner amux session.
	// Only hot-reload tests that launch a custom binary need the secondary
	// keepalive client to survive brief reconnect gaps while the inner client
	// re-execs.
	outer := newServerHarnessPersistent(tb)
	if binPath != amuxBin {
		outer = newServerHarnessPersistentKeepalive(tb)
	}
	if needsNestedHarnessStartupLock(binPath, envVars) {
		nestedHarnessStartupMu.Lock()
		defer nestedHarnessStartupMu.Unlock()
	}

	var b [8]byte
	mustRandRead(tb, b[:])
	inner := fmt.Sprintf("t-%x", b)
	h := newAmuxHarnessHandle(tb, outer, inner, binPath)
	envVars = upsertEnv(envVars, proto.SocketDirEnv, h.innerSocketDir)

	// Launch inner amux inside the outer pane.
	launchInnerAmux(tb, outer, h.innerSocketDir, buildInnerAmuxLaunchCommand(binPath, inner, launchDir, envVars))

	// Wait for the inner amux client to render (status bar appears in outer
	// pane). Once the client has rendered, the inner server is guaranteed to
	// be accepting connections.
	outer.waitForTimeout("pane-1", "[pane-", "30s")

	return h
}

func newAmuxHarnessHandle(tb testing.TB, outer *ServerHarness, inner, binPath string) *AmuxHarness {
	tb.Helper()
	h := &AmuxHarness{
		outer:          outer,
		inner:          inner,
		innerBin:       binPath,
		innerSocketDir: newInnerSocketDir(tb),
		session:        inner,
	}
	h.bind(tb)
	tb.Cleanup(h.cleanup)
	return h
}

func newInnerSocketDir(tb testing.TB) string {
	tb.Helper()
	dir, err := os.MkdirTemp(testSocketDir(), "inner-")
	if err != nil {
		tb.Fatalf("creating inner socket dir: %v", err)
	}
	tb.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// cleanup detaches the inner client, then SIGTERMs the inner server.
// The outer harness cleanup runs via its own t.Cleanup.
func (h *AmuxHarness) cleanup() {
	shutdownAmuxHarness(h.tb, h)
}

func shutdownAmuxHarness(tb testing.TB, h *AmuxHarness) {
	tb.Helper()

	if h == nil || h.inner == "" {
		return
	}
	// Pin the inner server's identity before detaching: the socket's peer
	// credentials name it, and the exit watch reports its exit without
	// polling pgrep.
	watch := h.watchInnerServerExit()
	if h.outer != nil {
		_, _ = h.outer.runCmdWithTimeout(2*time.Second, false, "send-keys", "pane-1", "C-a", "d")
	}
	if watch != nil {
		defer watch.close()
		stopInnerServer(tb, watch)
	} else {
		h.stopInnerServerByName(tb)
	}

	socketDir := h.innerSocketDirOrDefault()
	if tb != nil && tb.Failed() {
		logPath := fmt.Sprintf("%s/%s.log", socketDir, h.inner)
		if data, err := os.ReadFile(logPath); err == nil {
			tb.Logf("inner server log tail (%s):\n%s", logPath, tailDiagnostic(string(data), diagnosticLogTailBytes))
		} else {
			tb.Logf("inner server log unavailable at %s: %v", logPath, err)
		}
		h.inner = ""
		h.session = ""
		return
	}
	for _, suffix := range []string{"", ".log"} {
		_ = os.Remove(filepath.Join(socketDir, h.inner+suffix))
	}
	h.inner = ""
	h.session = ""
}

// watchInnerServerExit returns an exit watch on the inner server, or nil when
// its socket cannot name it (the server is already gone or never listened).
func (h *AmuxHarness) watchInnerServerExit() processExitWatch {
	pid, err := unixSocketPeerPID(h.innerSocketPath())
	if err != nil || pid <= 0 {
		return nil
	}
	watch, err := watchProcessExit(pid)
	if err != nil {
		return nil
	}
	return watch
}

// stopInnerServer sends SIGTERM and waits for the exit, escalating to SIGKILL.
func stopInnerServer(tb testing.TB, watch processExitWatch) {
	tb.Helper()
	_ = watch.signal(syscall.SIGTERM)
	if watch.waitExit(5 * time.Second) {
		return
	}
	_ = watch.signal(syscall.SIGKILL)
	if !watch.waitExit(2 * time.Second) {
		tb.Fatalf("inner server still running after cleanup")
	}
}

// stopInnerServerByName is the fallback when the socket cannot name the inner
// server: find it by command line with pgrep.
func (h *AmuxHarness) stopInnerServerByName(tb testing.TB) {
	tb.Helper()
	signalAll := func(pids []string, sig syscall.Signal) {
		for _, pidStr := range pids {
			if pid, err := strconv.Atoi(pidStr); err == nil {
				_ = procsignal.Process(pid, sig, syscall.Kill)
			}
		}
	}
	signalAll(h.innerServerPIDs(), syscall.SIGTERM)
	h.waitInnerServerGone(5 * time.Second)
	if pids := h.innerServerPIDs(); len(pids) > 0 {
		signalAll(pids, syscall.SIGKILL)
		h.waitInnerServerGone(2 * time.Second)
		if remaining := h.innerServerPIDs(); len(remaining) > 0 {
			tb.Fatalf("inner server still running after cleanup: %v", remaining)
		}
	}
}

func (h *AmuxHarness) innerServerPIDs() []string {
	out, _ := exec.Command("pgrep", "-f", fmt.Sprintf("amux _server %s$", h.inner)).Output()
	var pids []string
	for _, pid := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if pid != "" {
			pids = append(pids, pid)
		}
	}
	return pids
}

func (h *AmuxHarness) waitInnerServerGone(timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	socketPath := h.innerSocketPath()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for time.Now().Before(deadline) {
		if len(h.innerServerPIDs()) == 0 {
			if _, err := os.Stat(socketPath); os.IsNotExist(err) {
				return
			}
		}
		<-ticker.C
	}
}

func (h *AmuxHarness) innerSocketPath() string {
	return filepath.Join(h.innerSocketDirOrDefault(), h.inner)
}

func (h *AmuxHarness) innerSocketDirOrDefault() string {
	if h.innerSocketDir != "" {
		return h.innerSocketDir
	}
	return server.SocketDir()
}

// ---------------------------------------------------------------------------
// Keybinding simulation — keys flow through the outer PTY to inner client
// ---------------------------------------------------------------------------

// sendKeys sends keystrokes to the inner amux client via the outer pane.
func (h *AmuxHarness) sendKeys(keys ...string) {
	h.tb.Helper()
	args := append([]string{"send-keys", "pane-1"}, keys...)
	h.outer.runCmd(args...)
}

func (h *AmuxHarness) sendClientKeys(keys ...string) string {
	h.tb.Helper()
	pane := h.activePaneName()
	args := append([]string{"send-keys", pane, "--via", "client"}, keys...)
	return h.runCmd(args...)
}

func (h *AmuxHarness) sendKeysHex(data []byte) {
	h.tb.Helper()
	var hexParts []string
	for _, b := range data {
		hexParts = append(hexParts, fmt.Sprintf("%02x", b))
	}
	h.outer.runCmd("send-keys", "pane-1", "--hex", strings.Join(hexParts, ""))
}

// ---------------------------------------------------------------------------
// Synchronization — zero-polling primitives on the inner server
// ---------------------------------------------------------------------------

// waitFor blocks until substr appears in the outer pane's rendered content
// (which shows the inner client's full rendering including status lines).
func (h *AmuxHarness) waitFor(substr string, timeout time.Duration) bool {
	h.tb.Helper()
	out := h.outer.runCmd("wait", "content", "pane-1", substr, "--timeout", timeout.String())
	return !strings.Contains(out, "timeout") && !strings.Contains(out, "not found")
}

// arrangement is the session's windows, panes, sizes, focus, zoom and lead. It
// leaves out the panes' metadata, which the server also updates in the
// background: idle state, and the git branch with its copy in KV.
func (h *AmuxHarness) arrangement() (string, bool) {
	h.tb.Helper()
	var layout proto.LayoutSnapshot
	if err := json.Unmarshal([]byte(h.runCmd("_layout-json")), &layout); err != nil {
		return "", false
	}
	dropPaneMetadata(layout.Panes)
	for _, window := range layout.Windows {
		dropPaneMetadata(window.Panes)
	}
	data, err := json.Marshal(layout)
	if err != nil {
		h.tb.Fatalf("encoding layout: %v", err)
	}
	return string(data), true
}

func dropPaneMetadata(panes []proto.PaneSnapshot) {
	for i, p := range panes {
		panes[i] = proto.PaneSnapshot{ID: p.ID, Name: p.Name, ColumnIndex: p.ColumnIndex, Lead: p.Lead}
	}
}

// layoutChangesWithin runs act and reports whether the arrangement changed
// before the timeout.
//
// The layout generation alone cannot tell: it also grows when the inner server
// detects a new pane's git branch, which in a checkout on a named branch
// happens at any moment after a split. A wait for the next generation can
// return for that update, before act has had any effect.
func (h *AmuxHarness) layoutChangesWithin(timeout time.Duration, act func()) bool {
	h.tb.Helper()
	before, ok := h.arrangement()
	if !ok {
		h.tb.Fatalf("inner layout unavailable\nouter:\n%s", h.captureOuter())
	}
	act()
	_, changed := waitForValueWithLayout(
		func() (string, bool) {
			after, ok := h.arrangement()
			return after, ok && after != before
		},
		h.generation,
		h.waitLayoutFor,
		timeout,
	)
	return changed
}

// changeLayout runs act and waits until the arrangement has changed.
func (h *AmuxHarness) changeLayout(act func()) {
	h.tb.Helper()
	if !h.layoutChangesWithin(5*time.Second, act) {
		h.tb.Fatalf("inner layout did not change\nouter:\n%s", h.captureOuter())
	}
}

// layoutKeys sends keys that change the layout and waits for the change.
func (h *AmuxHarness) layoutKeys(keys ...string) {
	h.tb.Helper()
	h.changeLayout(func() { h.sendKeys(keys...) })
}

// layoutClientKeys is layoutKeys through the client input pipeline.
func (h *AmuxHarness) layoutClientKeys(keys ...string) {
	h.tb.Helper()
	h.changeLayout(func() { h.sendClientKeys(keys...) })
}

func (h *AmuxHarness) uiGen() uint64 {
	h.tb.Helper()
	return h.cursor("ui", "ui-gen")
}

// waitDuration pauses for tests that intentionally verify real-time expiry.
func (h *AmuxHarness) waitDuration(d time.Duration) {
	<-time.After(d)
}

func (h *AmuxHarness) waitUI(event string, timeout time.Duration) {
	h.tb.Helper()
	out := h.runCmd("wait", "ui", event, "--timeout", timeout.String())
	if strings.Contains(out, "timeout") {
		h.tb.Fatalf("wait-ui %s timed out\nouter:\n%s", event, h.captureOuter())
	}
	if !strings.Contains(out, event) {
		h.tb.Fatalf("wait-ui %s output = %q", event, out)
	}
}

func (h *AmuxHarness) waitUIAfter(event string, afterGen uint64, timeout time.Duration) {
	h.tb.Helper()
	out := h.runCmd(
		"wait", "ui",
		event,
		"--after", strconv.FormatUint(afterGen, 10),
		"--timeout", timeout.String(),
	)
	if strings.Contains(out, "timeout") {
		h.tb.Fatalf("wait-ui %s --after %d timed out\nouter:\n%s", event, afterGen, h.captureOuter())
	}
	if !strings.Contains(out, event) {
		h.tb.Fatalf("wait-ui %s --after %d output = %q", event, afterGen, out)
	}
}

// waitForOuterFunc polls the outer emulator capture until fn returns true or timeout.
// Outer overlay updates do not have a dedicated server-side wait primitive, so this
// uses a short ticker rather than sleep loops scattered across tests.
func (h *AmuxHarness) waitForOuterFunc(fn func(string) bool, timeout time.Duration) bool {
	h.tb.Helper()
	if fn(h.captureOuter()) {
		return true
	}
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case <-timer.C:
			return fn(h.captureOuter())
		case <-ticker.C:
			if fn(h.captureOuter()) {
				return true
			}
		}
	}
}

// waitForActive polls JSON capture until the named pane is active or timeout.
func (h *AmuxHarness) waitForActive(name string, timeout time.Duration) bool {
	h.tb.Helper()
	deadline := time.Now().Add(timeout)
	gen := h.generation()
	for time.Now().Before(deadline) {
		if h.activePaneName() == name {
			return true
		}
		waitFor := time.Until(deadline)
		if waitFor > 250*time.Millisecond {
			waitFor = 250 * time.Millisecond
		}
		if !h.waitLayoutOrTimeout(gen, waitFor.String()) {
			return h.activePaneName() == name
		}
		gen = h.generation()
	}
	return false
}

func (h *AmuxHarness) waitForPaneCaptureJSON(pane string, timeout time.Duration) (proto.CapturePane, bool) {
	h.tb.Helper()
	return waitForPaneCaptureJSONWithLayout(
		func() (proto.CapturePane, bool) {
			return capturePaneJSONOrUnavailable(h.runCmd, pane)
		},
		h.generation,
		func(afterGen uint64, waitFor time.Duration) bool {
			return h.waitLayoutOrTimeout(afterGen, waitFor.String())
		},
		timeout,
	)
}

// ---------------------------------------------------------------------------
// Capture — inner compositor and outer rendered content
// ---------------------------------------------------------------------------

// captureOuter returns the outer pane's plain-text output — what the inner
// client actually wrote to its PTY, as seen by the outer emulator.
func (h *AmuxHarness) captureOuter() string {
	h.tb.Helper()
	return h.outer.runCmd("capture", "pane-1")
}

// captureOuterHistory returns the outer pane's history buffer, including lines
// that may have scrolled out of the visible viewport.
func (h *AmuxHarness) captureOuterHistory() string {
	h.tb.Helper()
	return h.outer.runCmd("capture", "--history", "pane-1")
}

// captureOuterANSI returns the outer pane's ANSI-formatted output.
// Used for border color tests that need to inspect escape sequences.
func (h *AmuxHarness) captureOuterANSI() string {
	h.tb.Helper()
	return h.outer.runCmd("capture", "--ansi", "pane-1")
}

// ---------------------------------------------------------------------------
// Layout-aware screen helpers (same API as TmuxHarness for easy migration)
// ---------------------------------------------------------------------------

// lines returns inner capture rows, trimming trailing empty lines.
func (h *AmuxHarness) lines() []string {
	h.tb.Helper()
	raw := strings.Split(h.capture(), "\n")
	for len(raw) > 0 && strings.TrimSpace(raw[len(raw)-1]) == "" {
		raw = raw[:len(raw)-1]
	}
	return raw
}

// contentLines returns inner capture rows excluding the global bar.
func (h *AmuxHarness) contentLines() []string {
	h.tb.Helper()
	var out []string
	for _, line := range h.lines() {
		if !isGlobalBar(line) {
			out = append(out, line)
		}
	}
	return out
}

// verticalBorderCol finds a consistent vertical border column in contentLines.
func (h *AmuxHarness) verticalBorderCol() int {
	h.tb.Helper()
	return findVerticalBorderCol(h.contentLines())
}

// captureJSON returns the full-screen JSON capture as a parsed struct.
func (h *AmuxHarness) captureJSON() proto.CaptureJSON {
	h.tb.Helper()
	return captureJSONFor(h.tb, h.runCmd)
}

// waitForCaptureJSONReady blocks until the inner session can serve a JSON
// capture without returning an error object.
func (h *AmuxHarness) waitForCaptureJSONReady(timeout time.Duration) proto.CaptureJSON {
	h.tb.Helper()

	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()

	var last string
	for time.Now().Before(deadline) {
		last = h.runCmd("capture", "--format", "json")
		if isCaptureUnavailable(last) {
			<-ticker.C
			continue
		}

		var capture proto.CaptureJSON
		if err := json.Unmarshal([]byte(last), &capture); err == nil && capture.Error == nil && len(capture.Panes) > 0 {
			return capture
		}

		<-ticker.C
	}

	h.tb.Fatalf("inner JSON capture did not become ready within %v\nlast output:\n%s\nouter:\n%s", timeout, last, h.captureOuter())
	return proto.CaptureJSON{}
}

func (h *AmuxHarness) waitForClientDisplayCaptureReady(timeout time.Duration) string {
	h.tb.Helper()

	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()

	var last string
	for time.Now().Before(deadline) {
		last = strings.TrimSpace(h.runCmd("cursor", "ui"))
		if _, err := strconv.ParseUint(last, 10, 64); err != nil {
			<-ticker.C
			continue
		}

		last = h.runCmd("capture", "--client")
		if !isCaptureUnavailable(last) &&
			!isTransientSessionQueryFailure(last) &&
			!strings.Contains(last, "capture timed out") &&
			strings.Contains(last, "[pane-") {
			return last
		}

		<-ticker.C
	}

	h.tb.Fatalf("inner client display capture did not become ready within %v\nlast output:\n%s\nouter:\n%s", timeout, last, h.captureOuter())
	return ""
}

// lastClientAttach returns the time of the newest client attach in the inner
// server's connection log, or "" while the server cannot be asked.
func (h *AmuxHarness) lastClientAttach() string {
	h.tb.Helper()
	return lastAttachTime(h.runCmd("log", "clients"))
}

func lastAttachTime(connectionLog string) string {
	last := ""
	for _, line := range strings.Split(connectionLog, "\n") {
		if fields := strings.Fields(line); len(fields) > 2 && fields[1] == "attach" {
			last = fields[0]
		}
	}
	return last
}

// waitForReloadedClient blocks until a client has attached since previous, a
// lastClientAttach from before the reload, and has rendered a frame.
// Server-side JSON capture can succeed without a client, so this uses the
// explicit client display snapshot path to prove the frame.
func (h *AmuxHarness) waitForReloadedClient(previous string, timeout time.Duration) proto.CaptureJSON {
	h.tb.Helper()

	deadline := time.Now().Add(timeout)
	attached := waitForOutput(h.tb, timeout, h.lastClientAttach, func(last string) bool {
		return last != "" && last != previous
	})
	if attached == "" || attached == previous {
		h.tb.Fatalf("no client attached after the reload\nouter:\n%s", h.captureOuter())
	}

	h.waitForClientDisplayCaptureReady(max(time.Until(deadline), time.Millisecond))
	return h.captureJSON()
}

// activePaneName returns the name of the active pane from JSON capture.
func (h *AmuxHarness) activePaneName() string {
	h.tb.Helper()
	return activePaneNameFor(h.tb, h.captureJSON())
}

// ---------------------------------------------------------------------------
// CLI commands — executed against the inner server
// ---------------------------------------------------------------------------

// bind wires the shared cmdHarness helpers to this harness.
func (h *AmuxHarness) bind(tb testing.TB) {
	h.cmdHarness = cmdHarness{
		tb:            tb,
		label:         "inner ",
		run:           h.runCmd,
		captureJSONFn: h.captureJSON,
		onFail:        func(string) string { return "capture:\n" + h.capture() },
		split:         h.splitActive,
	}
}

// runCmd runs an amux CLI command targeting the inner session.
func (h *AmuxHarness) runCmd(args ...string) string {
	h.tb.Helper()
	args = rewriteLegacyHarnessArgs(args)
	ctx, cancel := context.WithTimeout(context.Background(), runCmdTimeout)
	defer cancel()
	cmdArgs := append([]string{"-s", h.inner}, args...)
	cmd := newHermeticAmuxCommandWithBinContext(h.tb, ctx, h.innerBin, cmdArgs...)
	cmd.Env = h.innerCommandEnv(cmd.Env)
	out, _ := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		h.tb.Fatalf("runCmd timed out after %v: amux %s\noutput so far:\n%s",
			runCmdTimeout, strings.Join(args, " "), string(out))
	}
	return string(out)
}

// innerCommandEnv points a hermetic CLI env at the inner server: its HOME,
// its socket dir and the outer harness's coverage dir.
func (h *AmuxHarness) innerCommandEnv(env []string) []string {
	env = upsertEnv(env, "HOME", h.outer.home)
	if h.innerSocketDir != "" {
		env = upsertEnv(env, proto.SocketDirEnv, h.innerSocketDir)
	}
	if h.outer.coverDir != "" {
		env = upsertEnv(env, "GOCOVERDIR", h.outer.coverDir)
	}
	return env
}

// ---------------------------------------------------------------------------
// Split helpers — keybinding splits with deterministic synchronization
// ---------------------------------------------------------------------------

func (h *AmuxHarness) doSplit(key string) {
	h.tb.Helper()
	if !h.initialLeadHandled {
		h.unsetLead()
	}
	h.layoutKeys("C-a", key)
}

// splitActive splits the active pane with the split keybinding.
func (h *AmuxHarness) splitActive(root, vertical bool) {
	h.tb.Helper()
	switch {
	case root && vertical:
		h.doSplit("|")
	case root:
		h.doSplit("_")
	case vertical:
		h.doSplit("\\")
	default:
		h.doSplit("-")
	}
}

func (h *AmuxHarness) unsetLead() {
	h.tb.Helper()
	h.layoutKeys("C-a", "P")
	for _, pane := range h.captureJSON().Panes {
		if pane.Lead {
			h.tb.Fatalf("toggle-lead keybinding should clear the initial lead, but %s is still lead", pane.Name)
		}
	}
	h.initialLeadHandled = true
}

// ---------------------------------------------------------------------------
// Mouse helpers — raw SGR sequences via outer send-keys --hex
// ---------------------------------------------------------------------------

// sendMouseSGR sends a raw SGR mouse escape sequence to the inner client.
func (h *AmuxHarness) sendMouseSGR(button, x, y int, press bool) {
	h.tb.Helper()
	term := byte('M')
	if !press {
		term = byte('m')
	}
	seq := fmt.Sprintf("\x1b[<%d;%d;%d%c", button, x, y, term)
	var hexParts []string
	for _, b := range []byte(seq) {
		hexParts = append(hexParts, fmt.Sprintf("%02x", b))
	}
	hexStr := strings.Join(hexParts, "")
	h.outer.runCmd("send-keys", "pane-1", "--hex", hexStr)
}

// clickAt sends a left-click press+release at (x, y) using 1-based coordinates.
func (h *AmuxHarness) clickAt(x, y int) {
	h.tb.Helper()
	h.sendMouseSGR(0, x, y, true)
	h.sendMouseSGR(0, x, y, false)
}

// dragBorder sends press → motion → release for a border drag.
func (h *AmuxHarness) dragBorder(startX, startY, endX, endY int) {
	h.tb.Helper()
	h.sendMouseSGR(0, startX, startY, true)
	h.sendMouseSGR(32, endX, endY, true) // motion = button + 32
	h.sendMouseSGR(0, endX, endY, false)
}

// scrollAt sends a scroll wheel event at (x, y).
func (h *AmuxHarness) scrollAt(x, y int, up bool) {
	h.tb.Helper()
	btn := 65
	if up {
		btn = 64
	}
	h.sendMouseSGR(btn, x, y, true)
}

// ---------------------------------------------------------------------------
// ANSI helpers (same API as TmuxHarness for border/color test migration)
// ---------------------------------------------------------------------------

// captureANSI returns the outer pane's ANSI-formatted capture.
func (h *AmuxHarness) captureANSI() string {
	h.tb.Helper()
	return h.captureOuterANSI()
}
