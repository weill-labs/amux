package agentsession

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const claudeFile = `{"pid":4242,"sessionId":"e30397f9-656d-4f79-b56d-69e92f6672b7","name":"amux-dev","status":"idle","startedAt":1796932263879}`

// startedAt in claudeFile.
var claudeStartedAt = time.UnixMilli(1796932263879)

func fakeFiles(files map[string]string) func(string) ([]byte, error) {
	return func(name string) ([]byte, error) {
		data, ok := files[name]
		if !ok {
			return nil, fs.ErrNotExist
		}
		return []byte(data), nil
	}
}

func TestDetect(t *testing.T) {
	t.Parallel()

	claudeInfo := Info{
		Kind:        KindClaude,
		SessionID:   "e30397f9-656d-4f79-b56d-69e92f6672b7",
		SessionName: "amux-dev",
		State:       "idle",
	}
	tests := []struct {
		name        string
		sessionsDir string
		files       map[string]string
		proc        Process
		want        Info
	}{
		{
			name:        "claude session file",
			sessionsDir: "/c/sessions",
			files:       map[string]string{"/c/sessions/4242.json": claudeFile},
			proc:        Process{PID: 4242, Name: "claude", Start: claudeStartedAt.Add(-300 * time.Millisecond)},
			want:        claudeInfo,
		},
		{
			name:        "claude session file with unknown process start",
			sessionsDir: "/c/sessions",
			files:       map[string]string{"/c/sessions/4242.json": claudeFile},
			proc:        Process{PID: 4242, Name: "node"},
			want:        claudeInfo,
		},
		{
			name:        "stale claude file from a reused pid",
			sessionsDir: "/c/sessions",
			files:       map[string]string{"/c/sessions/4242.json": claudeFile},
			proc:        Process{PID: 4242, Name: "vim", Start: claudeStartedAt.Add(time.Hour)},
			want:        Info{},
		},
		{
			name:        "claude file for another pid",
			sessionsDir: "/c/sessions",
			files:       map[string]string{"/c/sessions/7.json": claudeFile},
			proc:        Process{PID: 7, Name: "claude"},
			want:        Info{},
		},
		{
			name:        "claude file without session id",
			sessionsDir: "/c/sessions",
			files:       map[string]string{"/c/sessions/4242.json": `{"pid":4242}`},
			proc:        Process{PID: 4242, Name: "claude"},
			want:        Info{},
		},
		{
			name:        "malformed claude file",
			sessionsDir: "/c/sessions",
			files:       map[string]string{"/c/sessions/4242.json": `{`},
			proc:        Process{PID: 4242, Name: "claude"},
			want:        Info{},
		},
		{
			name:        "no sessions dir",
			sessionsDir: "",
			files:       map[string]string{"4242.json": claudeFile},
			proc:        Process{PID: 4242, Name: "claude"},
			want:        Info{},
		},
		{
			name:        "codex by process name",
			sessionsDir: "/c/sessions",
			proc:        Process{PID: 99, Name: "codex"},
			want:        Info{Kind: KindCodex},
		},
		{
			name:        "antigravity by process name",
			sessionsDir: "/c/sessions",
			proc:        Process{PID: 99, Name: "antigravity"},
			want:        Info{Kind: KindAntigravity},
		},
		{
			name:        "antigravity by its command name",
			sessionsDir: "/c/sessions",
			proc:        Process{PID: 99, Name: "agy"},
			want:        Info{Kind: KindAntigravity},
		},
		{
			name:        "other process",
			sessionsDir: "/c/sessions",
			proc:        Process{PID: 99, Name: "vim"},
			want:        Info{},
		},
		{
			name:        "invalid pid",
			sessionsDir: "/c/sessions",
			files:       map[string]string{"/c/sessions/0.json": claudeFile},
			proc:        Process{PID: 0, Name: "codex"},
			want:        Info{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			d := Detector{ClaudeSessionsDir: tt.sessionsDir, ReadFile: fakeFiles(tt.files)}
			if got := d.Detect(tt.proc); got != tt.want {
				t.Fatalf("Detect() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestDetectPID(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		pid  int
		want Info
	}{
		{name: "codex process", pid: 99, want: Info{Kind: KindCodex}},
		{name: "process gone", pid: 100, want: Info{}},
		{name: "invalid pid", pid: -1, want: Info{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			d := Detector{
				ReadFile: fakeFiles(nil),
				Lookup: func(pid int) (Process, bool) {
					if pid == 99 {
						return Process{PID: 99, Name: "codex"}, true
					}
					return Process{}, false
				},
			}
			if got := d.DetectPID(tt.pid); got != tt.want {
				t.Fatalf("DetectPID(%d) = %+v, want %+v", tt.pid, got, tt.want)
			}
		})
	}
}

func TestNewDetector(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		configDir string
		codexHome string
		home      string
		want      string
		wantCodex string
	}{
		{name: "config dirs", configDir: "/cfg", codexHome: "/cx", home: "/home/u", want: "/cfg/sessions", wantCodex: "/cx/sessions"},
		{name: "home default", home: "/home/u", want: "/home/u/.claude/sessions", wantCodex: "/home/u/.codex/sessions"},
		{name: "no home", want: "", wantCodex: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			getenv := func(key string) string {
				switch key {
				case "CLAUDE_CONFIG_DIR":
					return tt.configDir
				case "CODEX_HOME":
					return tt.codexHome
				}
				return ""
			}
			d := NewDetector(getenv, tt.home)
			if d.ClaudeSessionsDir != tt.want {
				t.Fatalf("ClaudeSessionsDir = %q, want %q", d.ClaudeSessionsDir, tt.want)
			}
			if d.CodexSessionsDir != tt.wantCodex {
				t.Fatalf("CodexSessionsDir = %q, want %q", d.CodexSessionsDir, tt.wantCodex)
			}
			if d.ReadFile == nil || d.Lookup == nil {
				t.Fatal("NewDetector left ReadFile or Lookup nil")
			}
		})
	}
}

func TestNewDetectorReadsClaudeSessionFile(t *testing.T) {
	t.Parallel()

	configDir := t.TempDir()
	sessionsDir := filepath.Join(configDir, "sessions")
	if err := os.Mkdir(sessionsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sessionsDir, "4242.json"), []byte(claudeFile), 0o644); err != nil {
		t.Fatal(err)
	}
	d := NewDetector(func(string) string { return configDir }, "")
	got := d.Detect(Process{PID: 4242, Name: "claude"})
	if got.SessionID != "e30397f9-656d-4f79-b56d-69e92f6672b7" {
		t.Fatalf("Detect() = %+v, want the session from the file", got)
	}
}

func TestInfoShortAndIsZero(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		info      Info
		wantShort string
		wantZero  bool
	}{
		{name: "claude", info: Info{Kind: KindClaude, SessionID: "e30397f9-656d-4f79"}, wantShort: "claude:e30397f9"},
		{name: "short session id", info: Info{Kind: KindClaude, SessionID: "abc"}, wantShort: "claude:abc"},
		{name: "codex without id", info: Info{Kind: KindCodex}, wantShort: "codex"},
		{name: "antigravity", info: Info{Kind: KindAntigravity}, wantShort: "antigravity"},
		{name: "none", info: Info{}, wantShort: "", wantZero: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.info.Short(); got != tt.wantShort {
				t.Errorf("Short() = %q, want %q", got, tt.wantShort)
			}
			if got := tt.info.IsZero(); got != tt.wantZero {
				t.Errorf("IsZero() = %v, want %v", got, tt.wantZero)
			}
		})
	}
}

func TestLookupProcess(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		pid    int
		wantOK bool
	}{
		{name: "this process", pid: os.Getpid(), wantOK: true},
		{name: "invalid pid", pid: 0, wantOK: false},
		{name: "no such process", pid: 1 << 30, wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, ok := LookupProcess(tt.pid)
			if ok != tt.wantOK {
				t.Fatalf("LookupProcess(%d) ok = %v, want %v", tt.pid, ok, tt.wantOK)
			}
			if ok && (got.PID != tt.pid || got.Name == "") {
				t.Fatalf("LookupProcess(%d) = %+v, want the pid and a name", tt.pid, got)
			}
			if ok && got.Start.After(time.Now()) {
				t.Fatalf("LookupProcess(%d) start %v is in the future", tt.pid, got.Start)
			}
		})
	}
}
