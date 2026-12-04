package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weill-labs/amux/internal/proto"
)

func TestLoadMissing(t *testing.T) {
	t.Parallel()
	cfg, err := Load("/nonexistent/path/config.toml")
	if err != nil {
		t.Fatalf("expected no error for missing file, got %v", err)
	}
	if cfg == nil {
		t.Fatal("Load returned nil config")
	}
}

func TestSaveCreatesParentDirectoryAndRoundTripsRemoteHosts(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "nested", "config.toml")
	cfg := &Config{
		Remote: RemoteConfig{
			Hosts: map[string]Host{
				"hetzner-1": {
					SSH:        "cweill@host",
					Session:    "main",
					SocketPath: "/tmp/amux-1000/main",
				},
			},
		},
	}
	if err := Save(path, cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}

	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load saved config: %v", err)
	}
	if got := loaded.Remote.Hosts["hetzner-1"]; got != cfg.Remote.Hosts["hetzner-1"] {
		t.Fatalf("saved remote host = %+v, want %+v", got, cfg.Remote.Hosts["hetzner-1"])
	}
}

func TestSaveNilConfigWritesEmptyConfig(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "config.toml")
	if err := Save(path, nil); err != nil {
		t.Fatalf("Save(nil): %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("saved config stat: %v", err)
	}
}

func TestLoadScrollbackLines(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte("scrollback_lines = 2048\n"), 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if cfg.ScrollbackLines == nil || *cfg.ScrollbackLines != 2048 {
		t.Fatalf("ScrollbackLines = %v, want 2048", cfg.ScrollbackLines)
	}
	if got := cfg.EffectiveScrollbackLines(); got != 2048 {
		t.Fatalf("EffectiveScrollbackLines() = %d, want 2048", got)
	}
}

func TestLoadDebugPprof(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte("[debug]\npprof = true\n"), 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if !cfg.PprofEnabled() {
		t.Fatal("PprofEnabled() = false, want true")
	}
}

func TestLoadClientLocalEcho(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	content := `
[client]
local_echo = "always"
local_echo_style = "underline"
`
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if got := cfg.EffectiveLocalEchoMode(); got != "always" {
		t.Fatalf("EffectiveLocalEchoMode() = %q, want always", got)
	}
	if got := cfg.EffectiveLocalEchoStyle(); got != "underline" {
		t.Fatalf("EffectiveLocalEchoStyle() = %q, want underline", got)
	}
}

func TestLoadThemeStatusStyle(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	content := `
[theme]
status_style = "powerline"
`
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if got := cfg.EffectiveStatusStyle(); got != "powerline" {
		t.Fatalf("EffectiveStatusStyle() = %q, want powerline", got)
	}
}

func TestLoadRemoteHosts(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	content := `
[remote.hosts.hetzner-1]
ssh = "cweill@100.115.94.1"
session = "main"
socket_path = "/tmp/amux-1000/main"
`
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	host, ok := cfg.Remote.Hosts["hetzner-1"]
	if !ok {
		t.Fatalf("Remote.Hosts missing hetzner-1: %+v", cfg.Remote.Hosts)
	}
	if host.SSH != "cweill@100.115.94.1" {
		t.Fatalf("host.SSH = %q, want configured target", host.SSH)
	}
	if host.Session != "main" {
		t.Fatalf("host.Session = %q, want main", host.Session)
	}
	if host.SocketPath != "/tmp/amux-1000/main" {
		t.Fatalf("host.SocketPath = %q, want configured socket path", host.SocketPath)
	}
}

func TestEffectiveStatusStyleDefaultsToCompact(t *testing.T) {
	t.Parallel()

	cfg := &Config{}
	if got := cfg.EffectiveStatusStyle(); got != "compact" {
		t.Fatalf("EffectiveStatusStyle() = %q, want compact", got)
	}

	var nilCfg *Config
	if got := nilCfg.EffectiveStatusStyle(); got != "compact" {
		t.Fatalf("nil EffectiveStatusStyle() = %q, want compact", got)
	}
}

func TestLoadRejectsInvalidThemeStatusStyle(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	content := `
[theme]
status_style = "fancy"
`
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), `status_style must be one of "compact", "plain", or "powerline"`) {
		t.Fatalf("Load() error = %v, want invalid status_style message", err)
	}
}

func TestLoadThemeIcons(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		content string
		want    string
	}{
		{
			name:    "empty config defaults to unicode",
			content: "",
			want:    ThemeIconsUnicode,
		},
		{
			name: "ascii",
			content: `
[theme]
icons = "ascii"
`,
			want: ThemeIconsASCII,
		},
		{
			name: "unicode",
			content: `
[theme]
icons = "unicode"
`,
			want: ThemeIconsUnicode,
		},
		{
			name: "nerd",
			content: `
[theme]
icons = "nerd"
`,
			want: ThemeIconsNerd,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			path := filepath.Join(dir, "config.toml")
			if err := os.WriteFile(path, []byte(tt.content), 0644); err != nil {
				t.Fatalf("WriteFile: %v", err)
			}

			cfg, err := Load(path)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if got := cfg.EffectiveThemeIcons(); got != tt.want {
				t.Fatalf("EffectiveThemeIcons() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestLoadRejectsInvalidThemeIcons(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		content string
	}{
		{
			name: "unknown value",
			content: `
[theme]
icons = "powerline"
`,
		},
		{
			name: "empty string",
			content: `
[theme]
icons = ""
`,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			path := filepath.Join(dir, "config.toml")
			if err := os.WriteFile(path, []byte(tt.content), 0644); err != nil {
				t.Fatalf("WriteFile: %v", err)
			}

			_, err := Load(path)
			if err == nil || !strings.Contains(err.Error(), `theme.icons must be one of "ascii", "unicode", or "nerd"`) {
				t.Fatalf("Load() error = %v, want theme.icons validation error", err)
			}
		})
	}
}

func TestLoadRejectsInvalidClientLocalEcho(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		content string
		want    string
	}{
		{
			name: "invalid mode",
			content: `
[client]
local_echo = "maybe"
`,
			want: "local_echo must be one of",
		},
		{
			name: "invalid style",
			content: `
[client]
local_echo_style = "flashy"
`,
			want: "local_echo_style must be one of",
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			path := filepath.Join(dir, "config.toml")
			if err := os.WriteFile(path, []byte(tt.content), 0644); err != nil {
				t.Fatalf("WriteFile: %v", err)
			}

			_, err := Load(path)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Load() error = %v, want substring %q", err, tt.want)
			}
		})
	}
}

func TestLoadRejectsZeroScrollbackLines(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		content string
		wantErr string
	}{
		{
			name:    "zero scrollback",
			content: "scrollback_lines = 0\n",
			wantErr: "scrollback_lines must be >= 1",
		},
		{
			name: "keys section",
			content: `
[keys]
prefix = "C-b"
`,
			wantErr: `unsupported config section "keys"`,
		},
		{
			name: "keys bind subsection",
			content: `
[keys.bind]
s = "split"
`,
			wantErr: `unsupported config section "keys"`,
		},
		{
			name: "misspelled key in known section",
			content: `
[debug]
prof = true
`,
			wantErr: "unknown config key(s): debug.prof",
		},
		{
			name: "unknown top-level key",
			content: `
scrollback_line = 100
`,
			wantErr: "unknown config key(s): scrollback_line",
		},
		{
			name: "unknown keys are reported sorted",
			content: `
[theme]
status_stlye = "plain"
[client]
echo = "always"
`,
			wantErr: "unknown config key(s): client.echo, theme.status_stlye",
		},
		{
			name: "unknown remote host field",
			content: `
[remote.hosts.dev]
ssh = "user@example.test"
port = 22
`,
			wantErr: "unknown config key(s): remote.hosts.dev.port",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			path := filepath.Join(dir, "config.toml")
			if err := os.WriteFile(path, []byte(tt.content), 0644); err != nil {
				t.Fatalf("WriteFile: %v", err)
			}

			_, err := Load(path)
			if err == nil {
				t.Fatal("Load should reject invalid config")
			}
			if got, want := err.Error(), tt.wantErr; got != want {
				t.Fatalf("Load() error = %q, want %q", got, want)
			}
		})
	}
}

func TestLoadRejectsInvalidRemoteHosts(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		content string
		wantErr string
	}{
		{
			name: "missing ssh target",
			content: `
[remote.hosts.hetzner-1]
session = "main"
socket_path = "/tmp/amux-1000/main"
`,
			wantErr: `remote.hosts.hetzner-1.ssh is required`,
		},
		{
			name: "missing session",
			content: `
[remote.hosts.hetzner-1]
ssh = "cweill@100.115.94.1"
socket_path = "/tmp/amux-1000/main"
`,
			wantErr: `remote.hosts.hetzner-1.session is required`,
		},
		{
			name: "ssh starts with dash",
			content: `
[remote.hosts.hetzner-1]
ssh = "-o ProxyCommand=malicious"
session = "main"
socket_path = "/tmp/amux-1000/main"
`,
			wantErr: `remote.hosts.hetzner-1.ssh must not start with '-'`,
		},
		{
			name: "missing socket path",
			content: `
[remote.hosts.hetzner-1]
ssh = "cweill@100.115.94.1"
session = "main"
`,
			wantErr: `remote.hosts.hetzner-1.socket_path is required`,
		},
		{
			name: "relative socket path",
			content: `
[remote.hosts.hetzner-1]
ssh = "cweill@100.115.94.1"
session = "main"
socket_path = "amux-main"
`,
			wantErr: `remote.hosts.hetzner-1.socket_path must be absolute`,
		},
		{
			name: "trimmed absolute socket path",
			content: `
[remote.hosts.hetzner-1]
ssh = "cweill@100.115.94.1"
session = "main"
socket_path = " /tmp/amux-1000/main "
`,
			wantErr: "",
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			path := filepath.Join(dir, "config.toml")
			if err := os.WriteFile(path, []byte(tt.content), 0644); err != nil {
				t.Fatalf("WriteFile: %v", err)
			}

			_, err := Load(path)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("Load() error = %v, want nil", err)
				}
				return
			}
			if err == nil || err.Error() != tt.wantErr {
				t.Fatalf("Load() error = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

func TestEffectiveScrollbackLinesDefaultsWhenUnset(t *testing.T) {
	t.Parallel()

	cfg := &Config{}
	if got := cfg.EffectiveScrollbackLines(); got != proto.DefaultScrollbackLines {
		t.Fatalf("EffectiveScrollbackLines() = %d, want %d", got, proto.DefaultScrollbackLines)
	}
}
