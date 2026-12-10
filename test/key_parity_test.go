package test

import (
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
	"time"
)

const rawReadArmSettle = 10 * time.Millisecond
const rawReadProbeTimeout = 2 * time.Second

type rawReadMarkers struct {
	ready string
	hex   string
	done  string
	exit  string
}

func newRawReadMarkers(id int) rawReadMarkers {
	return rawReadMarkers{
		ready: fmt.Sprintf("__RAW_READY_%02d__", id),
		hex:   fmt.Sprintf("__RAW_HEX_%02d__=", id),
		done:  fmt.Sprintf("__RAW_DONE_%02d__", id),
		exit:  fmt.Sprintf("__RAW_EXIT_%02d__", id),
	}
}

func rawReadCommandWithDeadline(byteCount int, timeout time.Duration, markers rawReadMarkers) string {
	readyPrefix, readySuffix, _ := strings.Cut(markers.ready, "_READY_")
	hexPrefix, hexSuffix, _ := strings.Cut(markers.hex, "_HEX_")
	donePrefix, doneSuffix, _ := strings.Cut(markers.done, "_DONE_")
	exitPrefix, exitSuffix, _ := strings.Cut(markers.exit, "_EXIT_")
	return fmt.Sprintf(`python3 -u -c 'import os,select,sys,termios,time,tty
fd=sys.stdin.fileno()
old=termios.tcgetattr(fd)
ready=%q+"_READY_"+%q
hex_marker=%q+"_HEX_"+%q
done=%q+"_DONE_"+%q
tty.setraw(fd)
try:
    while True:
        r, _, _ = select.select([fd], [], [], %0.3f)
        if not r:
            break
        if not os.read(fd, 4096):
            break
    print(ready, flush=True)
    deadline=time.monotonic()+%0.3f
    data=bytearray()
    while len(data) < %d and time.monotonic() < deadline:
        wait=max(0, deadline-time.monotonic())
        r, _, _ = select.select([fd], [], [], wait)
        if not r:
            break
        chunk=os.read(fd, %d-len(data))
        if not chunk:
            break
        data.extend(chunk)
    print(hex_marker+data.hex(), flush=True)
    print(done, flush=True)
finally:
    termios.tcsetattr(fd, termios.TCSADRAIN, old)'; printf '%%s\n' %q"_EXIT_"%q`, readyPrefix, readySuffix, hexPrefix, hexSuffix, donePrefix, doneSuffix, rawReadArmSettle.Seconds(), timeout.Seconds(), byteCount, byteCount, exitPrefix, exitSuffix)
}

func TestRawReadCommandWithDeadlineSplitsRuntimeMarkers(t *testing.T) {
	t.Parallel()

	markers := newRawReadMarkers(7)
	cmd := rawReadCommandWithDeadline(1, time.Second, markers)

	for _, marker := range []string{markers.ready, markers.hex, markers.done, markers.exit} {
		if strings.Contains(cmd, marker) {
			t.Fatalf("raw read command should not embed runtime marker %q:\n%s", marker, cmd)
		}
	}
}

// TestSendKeysEncodesNamedKeysIntoPaneInput checks that send-keys delivers
// encoded key bytes to the pane end to end: one token from each encoding
// class (control, meta, named, function, keypad, alias) in a single call,
// read back raw from the pane. The token-to-bytes table itself is the unit
// test TestParseKeyMatrix in internal/server/commands/input/keys.
func TestSendKeysEncodesNamedKeysIntoPaneInput(t *testing.T) {
	t.Parallel()

	tokens := []string{"C-a", "C-Space", "M-Up", "BSpace", "PgUp", "F5", "KP0", "KPPeriod"}
	want := []byte{
		0x01,                 // C-a
		0x00,                 // C-Space
		0x1b, 0x1b, '[', 'A', // M-Up
		0x7f,                // BSpace
		0x1b, '[', '5', '~', // PgUp
		0x1b, '[', '1', '5', '~', // F5
		0x1b, 'O', 'p', // KP0
		0x1b, 'O', 'n', // KPPeriod
	}

	h := newServerHarness(t)
	markers := newRawReadMarkers(0)
	h.sendKeys("pane-1", rawReadCommandWithDeadline(len(want), rawReadProbeTimeout, markers), "Enter")
	h.waitFor("pane-1", markers.ready)

	out := h.runCmd(append([]string{"send-keys", "pane-1"}, tokens...)...)
	if strings.Contains(out, "invalid") {
		t.Fatalf("send-keys %q failed: %s", tokens, out)
	}

	h.waitFor("pane-1", markers.done)
	h.waitFor("pane-1", markers.exit)

	wantHex := hex.EncodeToString(want)
	pane := h.runCmd("capture", "--history", "pane-1")
	if !strings.Contains(pane, markers.hex+wantHex) {
		t.Fatalf("send-keys %q hex output missing %q\nPane:\n%s", tokens, markers.hex+wantHex, pane)
	}
}
