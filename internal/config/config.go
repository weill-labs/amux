package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/weill-labs/amux/internal/proto"
)

// catppuccinMocha is the accent palette in official order (catppuccin.com/palette).
// Unexported to prevent mutation; access via AccentColor/NumAccentColors.
var catppuccinMocha = [...]string{
	"f5e0dc", // Rosewater
	"f2cdcd", // Flamingo
	"f5c2e7", // Pink
	"cba6f7", // Mauve
	"f38ba8", // Red
	"eba0ac", // Maroon
	"fab387", // Peach
	"f9e2af", // Yellow
	"a6e3a1", // Green
	"94e2d5", // Teal
	"89dceb", // Sky
	"74c7ec", // Sapphire
	"89b4fa", // Blue
	"b4befe", // Lavender
}

// NumAccentColors is the number of colors in the Catppuccin Mocha accent palette.
const NumAccentColors = 14

// AccentColor returns the hex color at index i (mod palette size).
func AccentColor(i uint32) string {
	return catppuccinMocha[i%NumAccentColors]
}

// AccentColors returns a copy of the full palette.
func AccentColors() []string {
	out := make([]string, NumAccentColors)
	copy(out, catppuccinMocha[:])
	return out
}

// catppuccinLetters maps each hex color to a single-letter abbreviation
// for use in color map output (e.g., `amux capture --colors`).
var catppuccinLetters = map[string]byte{
	"f5e0dc": 'R', // Rosewater
	"f2cdcd": 'F', // Flamingo
	"f5c2e7": 'P', // Pink
	"cba6f7": 'M', // Mauve
	"f38ba8": 'E', // Red
	"eba0ac": 'A', // Maroon
	"fab387": 'H', // Peach
	"f9e2af": 'Y', // Yellow
	"a6e3a1": 'G', // Green
	"94e2d5": 'T', // Teal
	"89dceb": 'S', // Sky
	"74c7ec": 'B', // Sapphire
	"89b4fa": 'U', // Blue
	"b4befe": 'L', // Lavender
}

// AccentColorLetter returns the single-letter abbreviation for a hex color,
// or 0 if the color is not in the palette.
func AccentColorLetter(hex string) (byte, bool) {
	l, ok := catppuccinLetters[hex]
	return l, ok
}

// Named hex color constants from the Catppuccin Mocha palette.
const (
	DimColorHex  = "6c7086" // Overlay 0 — inactive/dim borders
	Subtext0Hex  = "a6adc8" // Subtext 0 — secondary text (help descriptions)
	TextColorHex = "cdd6f4" // Text foreground
	Surface0Hex  = "313244" // Surface 0 — status bar background
	Surface1Hex  = "45475a" // Surface 1 — pressed status bar background
	BlueHex      = "89b4fa" // Blue — active tab highlight
	MauveHex     = "cba6f7" // Mauve — modal accent (selection bar, borders)
	FooterKeyHex = "858392" // muted gray-mauve — modal footer key names (matches crush)
	GreenHex     = "a6e3a1" // Green — status indicator
	YellowHex    = "f9e2af" // Yellow — status indicator
	RedHex       = "f38ba8" // Red — status indicator
)

type DebugConfig struct {
	Pprof bool `toml:"pprof"`
}

const (
	StatusStyleCompact   = "compact"
	StatusStylePlain     = "plain"
	StatusStylePowerline = "powerline"

	ThemeIconsASCII   = "ascii"
	ThemeIconsUnicode = "unicode"
	ThemeIconsNerd    = "nerd"

	BusyIconSpinner = "spinner"
	BusyIconStatic  = "static"
)

// ThemeConfig controls client-side presentation.
//
// Example:
//
//	[theme]
//	icons = "unicode" # ascii | unicode | nerd
//	busy_icon = "spinner" # spinner | static
type ThemeConfig struct {
	StatusStyle string  `toml:"status_style"`
	Icons       *string `toml:"icons"`
	// BusyIcon says whether a busy pane's status icon is an animated spinner
	// or the static icon.
	BusyIcon string `toml:"busy_icon"`
}

// RenderConfig controls how the client draws to the terminal.
//
// Example:
//
//	[render]
//	scroll_regions = "auto" # auto | off
type RenderConfig struct {
	// ScrollRegions lets the client scroll full-width panes in the terminal
	// (DECSTBM + SU) instead of redrawing rows that only moved. "off"
	// redraws them, for terminals that mishandle scroll regions.
	ScrollRegions string `toml:"scroll_regions"`
}

// RestoreConfig controls what crash recovery brings back.
//
// Example:
//
//	[restore]
//	resume_agents = true
type RestoreConfig struct {
	// ResumeAgents restarts, after a crash or reboot, the Claude Code
	// session each pane was running, in its resume form.
	ResumeAgents bool `toml:"resume_agents"`
}

const (
	ScrollRegionsAuto = "auto"
	ScrollRegionsOff  = "off"
)

// Config is the top-level amux configuration.
type Config struct {
	ScrollbackLines *int `toml:"scrollback_lines"`
	// ScrollbackLimitBytes is Ghostty's scrollback-limit: the memory each
	// pane's history may hold.
	ScrollbackLimitBytes *ScrollbackBytes `toml:"scrollback_limit_bytes"`
	Debug                DebugConfig      `toml:"debug"`
	Theme                ThemeConfig      `toml:"theme"`
	Render               RenderConfig     `toml:"render"`
	Restore              RestoreConfig    `toml:"restore"`
	// removedSections records top-level sections, such as [hosts], whose
	// feature was removed. A config that still has one loads; see Warnings.
	removedSections []string
	// unknownKeys records keys amux does not recognize, such as a typo. While
	// unknownKeysAreErrors is false they load with a warning; see Warnings.
	unknownKeys []string
}

// unknownKeysAreErrors makes a config with an unknown key fail to load.
//
// It is false because a typo in a config must not stop amux from starting:
// unknown keys load with a warning instead. Whether and when to set it to true
// is undecided. Sections of removed features stay warnings either way.
const unknownKeysAreErrors = false

// UnknownKeyWarning is the warning reported for an unknown config key that
// does not stop the config from loading.
func UnknownKeyWarning(key string) string {
	return fmt.Sprintf("unknown config key %s in config.toml is ignored", key)
}

// removedSectionFeature reports what a removed top-level section, such as
// [hosts], configured. Older configs that still have one load with a warning
// instead of failing, so upgrading does not stop amux from starting.
func removedSectionFeature(section string) (string, bool) {
	switch section {
	case "hosts", "remote":
		return "remote hosts were removed", true
	case "client":
		return "local echo was removed", true
	default:
		return "", false
	}
}

// RemovedSectionWarning is the warning reported for a config that still has
// the removed top-level section.
func RemovedSectionWarning(section string) string {
	feature, _ := removedSectionFeature(section)
	return fmt.Sprintf("[%s] in config.toml is no longer used (%s); you can delete it", section, feature)
}

// Warnings lists, one line each, the removed sections the config still has
// and then its unknown keys, each group sorted by name.
func (c *Config) Warnings() []string {
	if c == nil || len(c.removedSections)+len(c.unknownKeys) == 0 {
		return nil
	}
	warnings := make([]string, 0, len(c.removedSections)+len(c.unknownKeys))
	for _, section := range c.removedSections {
		warnings = append(warnings, RemovedSectionWarning(section))
	}
	for _, key := range c.unknownKeys {
		warnings = append(warnings, UnknownKeyWarning(key))
	}
	return warnings
}

// DefaultPath returns the default config file path.
// Checks AMUX_CONFIG env var first, then ~/.config/amux/config.toml.
func DefaultPath() string {
	if p := os.Getenv("AMUX_CONFIG"); p != "" {
		return p
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "amux", "config.toml")
}

// Load reads the config from the given path. Returns an empty config if the file doesn't exist.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &Config{}, nil
		}
		return nil, fmt.Errorf("reading config: %w", err)
	}

	return parseConfig(data)
}

func parseConfig(data []byte) (*Config, error) {
	return parseConfigWithUnknownKeys(data, unknownKeysAreErrors)
}

// parseConfigWithUnknownKeys parses data, failing on unknown keys when
// rejectUnknown is set and otherwise recording them for Warnings.
func parseConfigWithUnknownKeys(data []byte, rejectUnknown bool) (*Config, error) {
	cfg := &Config{}

	md, err := toml.Decode(string(data), cfg)
	if err != nil {
		return nil, fmt.Errorf("parsing config: %w", err)
	}
	names := unknownKeyNames(withoutRemovedSections(cfg, md.Undecoded()))
	if len(names) > 0 && rejectUnknown {
		// A typo such as `[debug] prof = true` would otherwise load silently
		// and leave the intended setting at its default.
		return nil, fmt.Errorf("unknown config key(s): %s", strings.Join(names, ", "))
	}
	cfg.unknownKeys = names

	if _, err := ResolveScrollbackLines(cfg.ScrollbackLines); err != nil {
		return nil, err
	}
	if _, err := ResolveStatusStyle(cfg.Theme.StatusStyle); err != nil {
		return nil, err
	}
	if _, err := ResolveThemeIcons(cfg.Theme.Icons); err != nil {
		return nil, err
	}
	if _, err := ResolveBusyIcon(cfg.Theme.BusyIcon); err != nil {
		return nil, err
	}
	if _, err := ResolveScrollRegions(cfg.Render.ScrollRegions); err != nil {
		return nil, err
	}

	return cfg, nil
}

// withoutRemovedSections drops keys under removed sections and records each
// such section on cfg.
func withoutRemovedSections(cfg *Config, keys []toml.Key) []toml.Key {
	kept := make([]toml.Key, 0, len(keys))
	seen := map[string]bool{}
	for _, key := range keys {
		if _, removed := removedSectionFeature(key[0]); removed {
			if !seen[key[0]] {
				seen[key[0]] = true
				cfg.removedSections = append(cfg.removedSections, key[0])
			}
			continue
		}
		kept = append(kept, key)
	}
	sort.Strings(cfg.removedSections)
	return kept
}

// unknownKeyNames returns the sorted names of unknown keys, leaving out keys
// inside an unknown table that is itself listed: [foo] with a = 1 gives
// "foo", not "foo" and "foo.a".
func unknownKeyNames(keys []toml.Key) []string {
	all := make([]string, 0, len(keys))
	for _, key := range keys {
		all = append(all, key.String())
	}
	sort.Strings(all)
	var names []string
	for _, name := range all {
		if !hasListedParent(names, name) {
			names = append(names, name)
		}
	}
	return names
}

func hasListedParent(listed []string, name string) bool {
	for _, parent := range listed {
		if strings.HasPrefix(name, parent+".") {
			return true
		}
	}
	return false
}

// ResolveScrollbackLines validates a configured scrollback limit and returns
// the effective value. Zero means "use the built-in default".
func ResolveScrollbackLines(lines *int) (int, error) {
	return resolveScrollbackLinesField("scrollback_lines", lines)
}

func resolveScrollbackLinesField(field string, lines *int) (int, error) {
	switch {
	case lines == nil:
		return proto.DefaultScrollbackLines, nil
	case *lines < 1:
		return 0, fmt.Errorf("%s must be >= 1", field)
	default:
		return *lines, nil
	}
}

// ScrollbackBytes is the scrollback_limit_bytes setting: a number of bytes
// (0 keeps no history) or "unlimited".
type ScrollbackBytes struct {
	Bytes     uint64
	Unlimited bool
}

// UnmarshalTOML implements toml.Unmarshaler.
func (b *ScrollbackBytes) UnmarshalTOML(v any) error {
	switch v := v.(type) {
	case int64:
		if v < 0 {
			return fmt.Errorf("scrollback_limit_bytes must be >= 0 or \"unlimited\", got %d", v)
		}
		*b = ScrollbackBytes{Bytes: uint64(v)}
	case string:
		if v != "unlimited" {
			return fmt.Errorf("scrollback_limit_bytes must be a number of bytes or \"unlimited\", got %q", v)
		}
		*b = ScrollbackBytes{Unlimited: true}
	default:
		return fmt.Errorf("scrollback_limit_bytes must be a number of bytes or \"unlimited\", got %v", v)
	}
	return nil
}

// EffectiveScrollbackLimit returns how much history each pane keeps: the
// byte limit (20 MB unless scrollback_limit_bytes says otherwise), and
// scrollback_lines on top of it when set.
func (c *Config) EffectiveScrollbackLimit() proto.ScrollbackLimit {
	var limit proto.ScrollbackLimit
	if c == nil {
		return limit
	}
	if c.ScrollbackLines != nil && *c.ScrollbackLines >= 1 {
		limit.Lines = *c.ScrollbackLines
	}
	switch b := c.ScrollbackLimitBytes; {
	case b == nil:
	case b.Unlimited:
		limit.Bytes = proto.NoScrollbackByteLimit
	case b.Bytes == 0:
		limit.Off = true
	default:
		limit.Bytes = b.Bytes
	}
	return limit
}

func (c *Config) PprofEnabled() bool {
	return c != nil && c.Debug.Pprof
}

// ResumeAgentsEnabled reports whether crash recovery resumes the coding
// agents panes were running ([restore] resume_agents, default false).
func (c *Config) ResumeAgentsEnabled() bool {
	return c != nil && c.Restore.ResumeAgents
}

func ResolveStatusStyle(style string) (string, error) {
	switch style {
	case "", StatusStyleCompact:
		return StatusStyleCompact, nil
	case StatusStylePlain, StatusStylePowerline:
		return style, nil
	default:
		return "", fmt.Errorf(`status_style must be one of "compact", "plain", or "powerline"`)
	}
}

func (c *Config) EffectiveStatusStyle() string {
	if c == nil {
		return StatusStyleCompact
	}
	style, err := ResolveStatusStyle(c.Theme.StatusStyle)
	if err != nil {
		return StatusStyleCompact
	}
	return style
}

// ResolveScrollRegions reports whether a scroll_regions setting turns scroll
// regions on. Unset means "auto".
func ResolveScrollRegions(value string) (bool, error) {
	switch value {
	case "", ScrollRegionsAuto:
		return true, nil
	case ScrollRegionsOff:
		return false, nil
	default:
		return false, fmt.Errorf(`scroll_regions must be "auto" or "off"`)
	}
}

// ScrollRegionsEnabled reports whether the client may scroll full-width
// panes with terminal scroll regions.
func (c *Config) ScrollRegionsEnabled() bool {
	if c == nil {
		return true
	}
	enabled, err := ResolveScrollRegions(c.Render.ScrollRegions)
	return err != nil || enabled
}

func ResolveThemeIcons(icons *string) (string, error) {
	if icons == nil {
		return ThemeIconsUnicode, nil
	}
	switch *icons {
	case ThemeIconsASCII, ThemeIconsUnicode, ThemeIconsNerd:
		return *icons, nil
	default:
		return "", fmt.Errorf(`theme.icons must be one of "ascii", "unicode", or "nerd"`)
	}
}

func (c *Config) EffectiveThemeIcons() string {
	if c == nil {
		return ThemeIconsUnicode
	}
	icons, err := ResolveThemeIcons(c.Theme.Icons)
	if err != nil {
		return ThemeIconsUnicode
	}
	return icons
}

// ResolveBusyIcon reports whether a busy_icon setting animates busy panes'
// status icons. Unset means "spinner".
func ResolveBusyIcon(value string) (bool, error) {
	switch value {
	case "", BusyIconSpinner:
		return true, nil
	case BusyIconStatic:
		return false, nil
	default:
		return false, fmt.Errorf(`theme.busy_icon must be "spinner" or "static"`)
	}
}

// BusySpinnerEnabled reports whether busy panes' status icons are animated.
func (c *Config) BusySpinnerEnabled() bool {
	if c == nil {
		return true
	}
	enabled, err := ResolveBusyIcon(c.Theme.BusyIcon)
	return err != nil || enabled
}
