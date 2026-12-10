package test

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func writeTimingSensitiveScript(t *testing.T, minGap time.Duration) string {
	t.Helper()
	script := fmt.Sprintf(`#!/bin/bash
orig=$(stty -g)
trap 'stty "$orig"' EXIT
stty raw -echo
python3 -c "$(cat <<'PY'
import os
import time

os.write(1, b"READY\n")
buf = bytearray()
last = None

while True:
    ch = os.read(0, 1)
    if not ch:
        break
    now = time.monotonic()
    if ch == b"\r":
        if last is not None and now - last >= %0.3f and buf:
            os.write(1, b"SUBMIT=" + bytes(buf) + b"\n")
        else:
            os.write(1, b"EARLY_ENTER\n")
        buf.clear()
        last = now
        continue
    buf.extend(ch)
    last = now
PY
)"
`, minGap.Seconds())
	return writeTestScript(t, "amux-key-pacing.sh", script)
}

func TestSendKeysPacesEnterAfterText(t *testing.T) {
	t.Parallel()
	h := newServerHarness(t)

	scriptPath := writeTimingSensitiveScript(t, 20*time.Millisecond)
	h.sendKeys("pane-1", scriptPath, "Enter")
	h.waitFor("pane-1", "READY")

	out := h.runCmd("send-keys", "pane-1", "HELLO", "Enter")
	if strings.Contains(out, "invalid") {
		t.Fatalf("send-keys failed: %s", out)
	}
	h.waitFor("pane-1", "SUBMIT=HELLO")

	paneOut := h.runCmd("capture", "pane-1")
	if strings.Contains(paneOut, "EARLY_ENTER") {
		t.Fatalf("send-keys should not batch Enter with preceding text\npane:\n%s", paneOut)
	}
}

func TestTypeKeysPacesEnterAfterText(t *testing.T) {
	t.Parallel()
	h := newAmuxHarness(t)

	scriptPath := writeTimingSensitiveScript(t, 20*time.Millisecond)
	h.sendKeys(scriptPath, "Enter")
	if !h.waitFor("READY", 10*time.Second) {
		t.Fatalf("expected timing-sensitive reader to arm\nscreen:\n%s", h.captureOuter())
	}

	h.sendClientKeys("HELLO", "Enter")
	if !h.waitFor("SUBMIT=HELLO", 10*time.Second) {
		t.Fatalf("expected HELLO submit after paced type-keys\nscreen:\n%s", h.captureOuter())
	}
	if strings.Contains(h.captureOuter(), "EARLY_ENTER") {
		t.Fatalf("type-keys should not batch Enter with preceding text\nscreen:\n%s", h.captureOuter())
	}
}

func TestSendKeysDelayFinalAllowsLongerSettleTime(t *testing.T) {
	t.Parallel()
	h := newServerHarness(t)

	scriptPath := writeTimingSensitiveScript(t, 100*time.Millisecond)
	h.sendKeys("pane-1", scriptPath, "Enter")
	h.waitFor("pane-1", "READY")

	out := h.runCmd("send-keys", "pane-1", "--delay-final", "250ms", "HELLO", "Enter")
	if strings.Contains(out, "invalid") {
		t.Fatalf("send-keys --delay-final failed: %s", out)
	}
	h.waitFor("pane-1", "SUBMIT=HELLO")

	paneOut := h.runCmd("capture", "pane-1")
	if strings.Contains(paneOut, "EARLY_ENTER") {
		t.Fatalf("send-keys --delay-final should wait before Enter\npane:\n%s", paneOut)
	}
}
