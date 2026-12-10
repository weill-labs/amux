package test

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Test scripts and fake tools live here, written into the test's own temp
// dir.
//
// macOS scans every newly written executable on its first launch. The scan
// takes 1-5s under suite load (a second launch takes ~0.03s), which outruns
// the short waits tests put after starting a script. So scripts a test types
// into a pane are never executed as fresh files: writeTestScript returns a
// command that runs them through their #! interpreter, which launches only
// that already-scanned binary. Launching each script once up front instead
// would run its body, and many of these block on input or never exit.

// writeTestScript writes body to name in the test's temp dir and returns the
// command line that runs it, for the test to type into a pane.
func writeTestScript(tb testing.TB, name, body string) string {
	tb.Helper()
	path := filepath.Join(tb.TempDir(), name)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		tb.Fatalf("write test script %s: %v", path, err)
	}
	return scriptInterpreter(body) + " " + path
}

// scriptInterpreter returns the interpreter named on body's #! line, or
// /bin/sh when there is none, matching how execve would run the file.
func scriptInterpreter(body string) string {
	first, _, _ := strings.Cut(body, "\n")
	if interp, ok := strings.CutPrefix(first, "#!"); ok {
		if interp = strings.TrimSpace(interp); interp != "" {
			return interp
		}
	}
	return "/bin/sh"
}

// writeTestExecutable writes an executable fake tool at path, creating its
// directory. Use it only for programs found and run by other code (a fake
// git or amux on PATH); scripts the test starts itself use writeTestScript.
func writeTestExecutable(tb testing.TB, path, body string) {
	tb.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		tb.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		tb.Fatalf("write test executable %s: %v", path, err)
	}
}

// scrollbackFillScript prints n numbered lines, linePrefix followed by a
// zero-padded number (HISTORY-01 ... HISTORY-50), to fill a pane's scrollback.
func scrollbackFillScript(linePrefix string, n int) string {
	return fmt.Sprintf("#!/bin/bash\nfor i in $(seq -w 1 %d); do echo \"%s$i\"; done\n", n, linePrefix)
}

// pasteProbeScript reads raw pane input until sentinel, then prints the byte
// count and SHA-256 of what came before it. It prints readyMarker once the
// terminal is in raw mode.
func pasteProbeScript(sentinel, readyMarker string) string {
	return `#!/usr/bin/env python3
import hashlib
import os
import sys
import termios
import tty

sentinel = ` + strconv.Quote(sentinel) + `.encode()
fd = sys.stdin.fileno()
orig = termios.tcgetattr(fd)
try:
    tty.setraw(fd)
    os.write(1, ` + strconv.Quote(readyMarker+"\n") + `.encode())
    buf = bytearray()
    while True:
        ch = os.read(fd, 1)
        if not ch:
            break
        buf += ch
        if buf.endswith(sentinel):
            del buf[-len(sentinel):]
            break
    digest = hashlib.sha256(bytes(buf)).hexdigest().encode()
    os.write(1, b"__BYTES=%d__\n" % len(buf))
    os.write(1, b"__SHA=" + digest + b"__\n")
finally:
    termios.tcsetattr(fd, termios.TCSADRAIN, orig)
`
}

func TestWriteTestScriptRunsThroughShebangInterpreter(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		body string
		want string
	}{
		{name: "bash", body: "#!/bin/bash\necho hi\n", want: "/bin/bash"},
		{name: "env python", body: "#!/usr/bin/env python3\nprint(1)\n", want: "/usr/bin/env python3"},
		{name: "sh with space", body: "#! /bin/sh\necho hi\n", want: "/bin/sh"},
		{name: "no shebang", body: "echo hi\n", want: "/bin/sh"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cmd := writeTestScript(t, "script", tt.body)
			path, ok := strings.CutPrefix(cmd, tt.want+" ")
			if !ok {
				t.Fatalf("command = %q, want it to start with %q", cmd, tt.want+" ")
			}
			info, err := os.Stat(path)
			if err != nil {
				t.Fatalf("stat script: %v", err)
			}
			if info.Mode().Perm()&0o111 != 0 {
				t.Fatalf("script mode = %v, want it not executable", info.Mode().Perm())
			}
		})
	}
}

func TestScrollbackFillScriptPrintsNumberedLines(t *testing.T) {
	t.Parallel()

	got := scrollbackFillScript("HISTORY-", 50)
	want := "#!/bin/bash\nfor i in $(seq -w 1 50); do echo \"HISTORY-$i\"; done\n"
	if got != want {
		t.Fatalf("scrollbackFillScript = %q, want %q", got, want)
	}
}
