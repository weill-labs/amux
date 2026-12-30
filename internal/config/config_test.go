package config

import (
	"os"
	"path/filepath"
	"reflect"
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

func TestLoadIgnoresRemovedSectionsWithWarning(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		content      string
		wantWarnings []string
	}{
		{
			name: "v0.5.0 README remote hosts example",
			content: `
scrollback_lines = 5000

[debug]
pprof = true

[hosts.lambda-a100]
type = "remote"
user = "ubuntu"
address = "150.136.64.231"
identity_file = "~/.ssh/id_ed25519"
project_dir = "~/Project"
gpu = "A100"
color = "f38ba8"            # Catppuccin Red — optional, auto-assigned if omitted

[hosts.macbook]
type = "local"
color = "a6e3a1"            # Catppuccin Green
`,
			wantWarnings: []string{
				"[hosts] in config.toml is no longer used (remote hosts were removed); you can delete it",
			},
		},
		{
			name: "remote and client sections from a pre-release build",
			content: `
[remote.hosts.hetzner-1]
ssh = "user@host"
session = "main"
[client]
local_echo = "always"
`,
			wantWarnings: []string{
				"[client] in config.toml is no longer used (local echo was removed); you can delete it",
				"[remote] in config.toml is no longer used (remote hosts were removed); you can delete it",
			},
		},
		{
			name:         "no removed sections",
			content:      "scrollback_lines = 100\n",
			wantWarnings: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(path, []byte(tt.content), 0644); err != nil {
				t.Fatalf("WriteFile: %v", err)
			}
			cfg, err := Load(path)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if got := cfg.Warnings(); !reflect.DeepEqual(got, tt.wantWarnings) {
				t.Fatalf("Warnings() = %q, want %q", got, tt.wantWarnings)
			}
		})
	}
}

func TestNilConfigHasNoWarnings(t *testing.T) {
	t.Parallel()

	var cfg *Config
	if got := cfg.Warnings(); got != nil {
		t.Fatalf("nil Warnings() = %q, want nil", got)
	}
}

func TestLoadScrollbackLimit(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		content string
		want    proto.ScrollbackLimit
	}{
		{name: "unset is the 20 MB default with no line limit", content: "", want: proto.ScrollbackLimit{}},
		{name: "scrollback_lines caps lines on top of the default bytes", content: "scrollback_lines = 2048\n", want: proto.ScrollbackLimit{Lines: 2048}},
		{name: "a byte limit", content: "scrollback_limit_bytes = 50000000\n", want: proto.ScrollbackLimit{Bytes: 50_000_000}},
		{name: "both", content: "scrollback_limit_bytes = 1000000\nscrollback_lines = 100\n", want: proto.ScrollbackLimit{Bytes: 1_000_000, Lines: 100}},
		{name: "unlimited", content: "scrollback_limit_bytes = \"unlimited\"\n", want: proto.ScrollbackLimit{Bytes: proto.NoScrollbackByteLimit}},
		{name: "zero keeps no history", content: "scrollback_limit_bytes = 0\n", want: proto.ScrollbackLimit{Off: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg, err := parseConfig([]byte(tt.content))
			if err != nil {
				t.Fatalf("parseConfig: %v", err)
			}
			if got := cfg.EffectiveScrollbackLimit(); got != tt.want {
				t.Fatalf("EffectiveScrollbackLimit() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestLoadRejectsBadScrollbackLimitBytes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		content string
		wantErr string
	}{
		{name: "negative", content: "scrollback_limit_bytes = -1\n", wantErr: "scrollback_limit_bytes must be >= 0 or \"unlimited\", got -1"},
		{name: "unknown word", content: "scrollback_limit_bytes = \"lots\"\n", wantErr: "scrollback_limit_bytes must be a number of bytes or \"unlimited\", got \"lots\""},
		{name: "wrong type", content: "scrollback_limit_bytes = 1.5\n", wantErr: "scrollback_limit_bytes must be a number of bytes or \"unlimited\", got 1.5"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := parseConfig([]byte(tt.content))
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("parseConfig() error = %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestEffectiveScrollbackLimitOfNilConfigIsTheDefault(t *testing.T) {
	t.Parallel()

	var cfg *Config
	if got := cfg.EffectiveScrollbackLimit(); got != (proto.ScrollbackLimit{}) {
		t.Fatalf("EffectiveScrollbackLimit() = %+v, want the zero (default) limit", got)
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

func TestResumeAgentsEnabled(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		content string
		want    bool
	}{
		{name: "default off", content: "", want: false},
		{name: "on", content: "[restore]\nresume_agents = true\n", want: true},
		{name: "off", content: "[restore]\nresume_agents = false\n", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg, err := parseConfig([]byte(tt.content))
			if err != nil {
				t.Fatalf("parseConfig: %v", err)
			}
			if got := cfg.ResumeAgentsEnabled(); got != tt.want {
				t.Fatalf("ResumeAgentsEnabled() = %v, want %v", got, tt.want)
			}
		})
	}

	var nilConfig *Config
	if nilConfig.ResumeAgentsEnabled() {
		t.Fatal("nil config ResumeAgentsEnabled() = true, want false")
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

func TestRenderScrollRegions(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		content string
		want    bool
		wantErr string
	}{
		{name: "unset", content: "", want: true},
		{name: "auto", content: "[render]\nscroll_regions = \"auto\"\n", want: true},
		{name: "off", content: "[render]\nscroll_regions = \"off\"\n", want: false},
		{name: "invalid", content: "[render]\nscroll_regions = \"sometimes\"\n", wantErr: `scroll_regions must be "auto" or "off"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg, err := parseConfig([]byte(tt.content))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("parseConfig() error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseConfig: %v", err)
			}
			if got := cfg.ScrollRegionsEnabled(); got != tt.want {
				t.Fatalf("ScrollRegionsEnabled() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestScrollRegionsEnabledWithoutAValidConfig(t *testing.T) {
	t.Parallel()

	var nilCfg *Config
	if !nilCfg.ScrollRegionsEnabled() {
		t.Fatal("nil config ScrollRegionsEnabled() = false, want the auto default")
	}
	// Load rejects bad values, so this only arises for a hand-built Config.
	bad := &Config{Render: RenderConfig{ScrollRegions: "sometimes"}}
	if !bad.ScrollRegionsEnabled() {
		t.Fatal("ScrollRegionsEnabled() with an invalid value = false, want the auto default")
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

func TestLoadWarnsOnUnknownKeys(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		content      string
		wantWarnings []string
	}{
		{
			name: "misspelled key in known section",
			content: `
[debug]
prof = true
`,
			wantWarnings: []string{
				"unknown config key debug.prof in config.toml is ignored",
			},
		},
		{
			name:    "unknown top-level key",
			content: "scrollback_line = 100\n",
			wantWarnings: []string{
				"unknown config key scrollback_line in config.toml is ignored",
			},
		},
		{
			name: "unknown section is one warning, not one per key",
			content: `
[keys]
prefix = "C-b"
[keys.bind]
s = "split"
`,
			wantWarnings: []string{
				"unknown config key keys in config.toml is ignored",
			},
		},
		{
			name: "typo next to a removed section",
			content: `
[hosts.macbook]
type = "local"
[theme]
status_stlye = "plain"
[debug]
prof = true
`,
			wantWarnings: []string{
				"[hosts] in config.toml is no longer used (remote hosts were removed); you can delete it",
				"unknown config key debug.prof in config.toml is ignored",
				"unknown config key theme.status_stlye in config.toml is ignored",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(path, []byte(tt.content), 0644); err != nil {
				t.Fatalf("WriteFile: %v", err)
			}
			cfg, err := Load(path)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if got := cfg.Warnings(); !reflect.DeepEqual(got, tt.wantWarnings) {
				t.Fatalf("Warnings() = %q, want %q", got, tt.wantWarnings)
			}
		})
	}
}

// TestParseConfigRejectsUnknownKeysWhenStrict pins the behaviour amux
// would have if unknownKeysAreErrors were true. No release has it set.
func TestParseConfigRejectsUnknownKeysWhenStrict(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		content string
		wantErr string
	}{
		{
			name: "unknown sections",
			content: `
[keys]
prefix = "C-b"
[keys.bind]
s = "split"
`,
			wantErr: "unknown config key(s): keys",
		},
		{
			name: "typo next to a removed section",
			content: `
[hosts.macbook]
type = "local"
[debug]
prof = true
`,
			wantErr: "unknown config key(s): debug.prof",
		},
		{
			name: "unknown keys are reported sorted",
			content: `
[theme]
status_stlye = "plain"
[debug]
prof = true
`,
			wantErr: "unknown config key(s): debug.prof, theme.status_stlye",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := parseConfigWithUnknownKeys([]byte(tt.content), true)
			if err == nil {
				t.Fatal("parseConfigWithUnknownKeys should reject unknown keys")
			}
			if got, want := err.Error(), tt.wantErr; got != want {
				t.Fatalf("error = %q, want %q", got, want)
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

func TestThemeBusyIcon(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		content string
		want    bool
		wantErr string
	}{
		{name: "unset", content: "", want: true},
		{name: "spinner", content: "[theme]\nbusy_icon = \"spinner\"\n", want: true},
		{name: "static", content: "[theme]\nbusy_icon = \"static\"\n", want: false},
		{name: "invalid", content: "[theme]\nbusy_icon = \"dance\"\n", wantErr: `theme.busy_icon must be "spinner" or "static"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg, err := parseConfig([]byte(tt.content))
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr {
					t.Fatalf("parseConfig error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseConfig: %v", err)
			}
			if got := cfg.BusySpinnerEnabled(); got != tt.want {
				t.Fatalf("BusySpinnerEnabled() = %v, want %v", got, tt.want)
			}
		})
	}

	var nilCfg *Config
	if !nilCfg.BusySpinnerEnabled() {
		t.Fatal("nil config: BusySpinnerEnabled() = false, want true")
	}
	if invalid := (&Config{Theme: ThemeConfig{BusyIcon: "dance"}}); !invalid.BusySpinnerEnabled() {
		t.Fatal("unvalidated bad value: BusySpinnerEnabled() = false, want the default")
	}
}
