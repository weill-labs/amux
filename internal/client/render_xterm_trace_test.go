package client

// xtermScenario is what one oracle scenario wrote to the outer terminal,
// with the screen expected each time the loop settled. replay.mjs in
// scripts/xterm-oracle plays it into xterm.js, the emulator in VS Code's
// terminal, so frames are checked against a real terminal's parser and not
// only against internal/vt.
type xtermScenario struct {
	Name   string      `json:"name"`
	Width  int         `json:"width"`
	Height int         `json:"height"`
	Steps  []xtermStep `json:"steps"`
}

type xtermStep struct {
	Op     string `json:"op"` // write, resize, check or exit
	Data   string `json:"data,omitempty"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
	Label  string `json:"label,omitempty"`
	Want   string `json:"want,omitempty"` // full render of the expected screen
	Text   string `json:"text,omitempty"` // amux's model of the screen
}

func (s *xtermScenario) write(data string) {
	if s == nil || data == "" {
		return
	}
	s.Steps = append(s.Steps, xtermStep{Op: "write", Data: data})
}

func (s *xtermScenario) check(label, want, text string) {
	if s == nil {
		return
	}
	s.Steps = append(s.Steps, xtermStep{Op: "check", Label: label, Want: want, Text: text})
}
