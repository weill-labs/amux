package render

import (
	"github.com/weill-labs/amux/internal/agentsession"
	"github.com/weill-labs/amux/internal/config"
)

// brailleSpinner also serves the Nerd Font set: Nerd Font spinner glyphs are
// wider than a cell in the non-Mono font variants, and braille is not.
const brailleSpinner = "⣾⣽⣻⢿⡿⣟⣯⣷"

// IconSet centralizes human-facing renderer glyphs. Structured capture and
// event APIs remain semantic and should not consume this type.
type IconSet struct {
	PaneIdle    string
	PaneActive  string
	PaneBusy    string
	PaneLead    string
	PaneSpinner string // busy animation: each rune is one single-cell frame
	// The program icons say what runs in a pane: Claude Code, Codex,
	// Antigravity, or a shell or any other program. One that is set replaces
	// PaneIdle, PaneActive, PaneBusy and PaneLead in the status line; one that
	// is empty leaves them in use.
	ProgramClaude      string
	ProgramCodex       string
	ProgramAntigravity string
	ProgramShell       string
	PaneEscalated      string
	PaneStuck          string
	PaneNameOpen       string
	PaneNameClose      string
	PR                 string
	Issue              string
	Task               string
	CopyMode           string
	ToggleOn           string // modal title-bar radio, selected
	ToggleOff          string // modal title-bar radio, unselected
}

// IconSetPreset pairs a validated config name with its renderer glyphs.
type IconSetPreset struct {
	Name string
	Set  IconSet
}

// DefaultIconSet returns the renderer's backward-compatible icon set.
func DefaultIconSet() IconSet {
	return UnicodeIconSet()
}

// IconSetPresets returns the renderer's named icon presets in config order.
func IconSetPresets() []IconSetPreset {
	return []IconSetPreset{
		{Name: config.ThemeIconsASCII, Set: ASCIIIconSet()},
		{Name: config.ThemeIconsUnicode, Set: UnicodeIconSet()},
		{Name: config.ThemeIconsNerd, Set: NerdFontIconSet()},
	}
}

// IconSetForName returns the preset icon set for a validated config name.
func IconSetForName(name string) (IconSet, bool) {
	for _, preset := range IconSetPresets() {
		if preset.Name == name {
			return preset.Set, true
		}
	}
	return IconSet{}, false
}

// UnicodeIconSet returns the current default compact Unicode glyphs.
func UnicodeIconSet() IconSet {
	return IconSet{
		PaneIdle:      "◇",
		PaneActive:    "●",
		PaneBusy:      "○",
		PaneLead:      "▶",
		PaneSpinner:   brailleSpinner,
		PaneEscalated: "◆",
		PaneStuck:     "◈",
		PaneNameOpen:  "[",
		PaneNameClose: "]",
		PR:            "#",
		Issue:         "",
		Task:          "",
		CopyMode:      "[copy]",
		ToggleOn:      "◉",
		ToggleOff:     "○",
	}
}

// ASCIIIconSet returns single-cell fallbacks for terminals with limited glyph support.
func ASCIIIconSet() IconSet {
	return IconSet{
		PaneIdle:      ".",
		PaneActive:    "*",
		PaneBusy:      "o",
		PaneLead:      ">",
		PaneSpinner:   `|/-\`,
		PaneEscalated: "!",
		PaneStuck:     "x",
		PaneNameOpen:  "[",
		PaneNameClose: "]",
		PR:            "#",
		Issue:         "I",
		Task:          "T",
		CopyMode:      "C",
		ToggleOn:      "(*)",
		ToggleOff:     "( )",
	}
}

// NerdFontIconSet returns Private Use Area glyphs for opt-in Nerd Font rendering.
func NerdFontIconSet() IconSet {
	return IconSet{
		PaneIdle:           "\uebb5",
		PaneActive:         "\uebb4",
		PaneBusy:           "\ueb31",
		PaneLead:           "\ueb59",
		PaneSpinner:        brailleSpinner,
		ProgramClaude:      "\U000f06c4", // nf-md-asterisk
		ProgramCodex:       "\U000f0768", // nf-md-atom
		ProgramAntigravity: "\U000f0463", // nf-md-rocket
		ProgramShell:       "\U000f07b7", // nf-md-console_line
		PaneEscalated:      "\uea6c",
		PaneStuck:          "\ueaaf",
		PaneNameOpen:       "[",
		PaneNameClose:      "]",
		PR:                 "\uf407",
		Issue:              "\uf41b",
		Task:               "\ueb67",
		CopyMode:           "\ueac0",
		ToggleOn:           "\uf192", // nf-fa-dot_circle_o
		ToggleOff:          "\uf10c", // nf-fa-circle_o
	}
}

// programIcon returns the icon for a pane in which the given kind of agent
// runs, or "" if the set has none and the pane's state picks the icon.
func (icons IconSet) programIcon(agentKind string) string {
	switch agentKind {
	case agentsession.KindClaude:
		return icons.ProgramClaude
	case agentsession.KindCodex:
		return icons.ProgramCodex
	case agentsession.KindAntigravity:
		return icons.ProgramAntigravity
	default:
		return icons.ProgramShell
	}
}

func normalizeIconSet(icons IconSet) IconSet {
	if icons == (IconSet{}) {
		return DefaultIconSet()
	}
	return icons
}
