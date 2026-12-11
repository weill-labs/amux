package test

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/testenv"
)

// waitForServerLog waits until the session's server log contains want.
func waitForServerLog(t *testing.T, logPath, want string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		data, _ := os.ReadFile(logPath)
		if strings.Contains(string(data), want) {
			return
		}
		if time.Now().After(deadline) {
			entries, _ := os.ReadDir(filepath.Dir(logPath))
			var names []string
			for _, e := range entries {
				names = append(names, e.Name())
			}
			t.Fatalf("server log %s never contained %q (log dir holds %v):\n%s", logPath, want, names, tailDiagnostic(string(data), diagnosticLogTailBytes))
		}
		<-ticker.C
	}
}

// A hot-reloaded server must keep logging to its own session's log. Before,
// the exec'd server ran as the default session "main" for its log file, so
// everything it logged after the reload went to main.log.
func TestServerLogContinuesAfterHotReload(t *testing.T) {
	t.Parallel()

	gate := filepath.Join(testenv.ShortTempDir(t), "gate")
	if err := syscall.Mkfifo(gate, 0o600); err != nil {
		t.Fatalf("Mkfifo(%s): %v", gate, err)
	}
	h := newServerHarnessWithOptions(t, 80, 24, "", false, false, "AMUX_TEST_RELOAD_GATE="+gate)

	reloadThroughGate(t, h, gate)
	waitForServerLog(t, h.logPath, `"msg":"checkpoint restored"`, 10*time.Second)

	if _, err := os.Stat(filepath.Join(filepath.Dir(h.logPath), "main.log")); !os.IsNotExist(err) {
		t.Errorf("the reloaded server wrote main.log (stat err %v); its lines belong in %s", err, filepath.Base(h.logPath))
	}
}

// A server restarted after a crash logs its recovery to its own log too.
func TestServerLogRecordsCrashRecovery(t *testing.T) {
	t.Parallel()

	h := newServerHarnessPersistent(t)
	waitForCrashCheckpoint(t, h, 0, crashCheckpointTestTimeout)
	if h.client != nil {
		h.client.close()
		h.client = nil
	}
	if err := h.signalServer(syscall.SIGKILL); err != nil {
		t.Fatalf("SIGKILL server: %v", err)
	}
	if !h.waitForSignaledServerExit(5 * time.Second) {
		t.Fatal("server did not exit after SIGKILL")
	}

	startServerForSession(t, h.session, h.home)
	waitForServerLog(t, h.logPath, `"msg":"checkpoint restored"`, 10*time.Second)
}
