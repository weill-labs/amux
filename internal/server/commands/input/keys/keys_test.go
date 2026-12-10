package keys

import (
	"bytes"
	"testing"
)

func TestParseKeyMatrix(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		key  string
		want []byte
	}{
		{name: "return alias", key: "Return", want: []byte{'\r'}},
		{name: "escape alias", key: "Esc", want: []byte{0x1b}},
		{name: "backspace alias", key: "Backspace", want: []byte{0x7f}},
		{name: "page up alias", key: "PgUp", want: []byte{0x1b, '[', '5', '~'}},
		{name: "page down alias", key: "PgDn", want: []byte{0x1b, '[', '6', '~'}},
		{name: "keypad period alias", key: "KPPeriod", want: []byte{0x1b, 'O', 'n'}},

		{name: "ctrl enter", key: "C-Enter", want: []byte{'\r'}},
		{name: "ctrl tab", key: "C-Tab", want: []byte{'\t'}},
		{name: "ctrl escape alias", key: "C-Esc", want: []byte{0x1b}},
		{name: "ctrl backspace alias", key: "C-Backspace", want: []byte{0x08}},
		{name: "ctrl digit alias", key: "C-4", want: []byte{0x1c}},
		{name: "ctrl punctuation alias", key: "C-?", want: []byte{0x7f}},
		{name: "ctrl range punctuation", key: "C-[", want: []byte{0x1b}},
		{name: "ctrl range underscore", key: "C-_", want: []byte{0x1f}},
		{name: "ctrl shifted punctuation", key: "C-+", want: []byte{'='}},

		{name: "meta shifted printable", key: "M-S-a", want: []byte{0x1b, 'A'}},
		{name: "meta shifted named key", key: "M-S-Tab", want: []byte{0x1b, '\t'}},
		{name: "ctrl meta printable", key: "C-M-a", want: []byte{0x1b, 0x01}},

		{name: "invalid modifier falls back to literal", key: "Q-a", want: []byte("Q-a")},
		{name: "empty base falls back to literal", key: "C-", want: []byte("C-")},
		{name: "ctrl multi rune falls back to literal", key: "C-ab", want: []byte("C-ab")},
		{name: "meta multi rune falls back to literal", key: "M-ab", want: []byte("M-ab")},
		{name: "ctrl non ascii falls back to literal", key: "C-é", want: []byte("C-é")},

		// Named keys, aliases and modifiers formerly checked end to end, one
		// pane round trip each, by test/TestSendKeysEncodeParityMatrix.
		{name: "ctrl a", key: "C-a", want: []byte{0x01}},
		{name: "ctrl z", key: "C-z", want: []byte{0x1a}},
		{name: "ctrl space alias", key: "C-Space", want: []byte{0x00}},
		{name: "ctrl 2 alias", key: "C-2", want: []byte{0x00}},
		{name: "ctrl digit alias (C-3)", key: "C-3", want: []byte{0x1b}},
		{name: "ctrl 5 alias", key: "C-5", want: []byte{0x1d}},
		{name: "ctrl 6 alias", key: "C-6", want: []byte{0x1e}},
		{name: "ctrl 7 alias", key: "C-7", want: []byte{0x1f}},
		{name: "ctrl 8 alias", key: "C-8", want: []byte{0x7f}},
		{name: "ctrl 9 alias", key: "C-9", want: []byte{'9'}},
		{name: "ctrl slash alias", key: "C-/", want: []byte{0x1f}},
		{name: "meta printable", key: "M-a", want: []byte{0x1b, 'a'}},
		{name: "meta shifted printable (M-A)", key: "M-A", want: []byte{0x1b, 'A'}},
		{name: "meta arrow", key: "M-Up", want: []byte{0x1b, 0x1b, '[', 'A'}},
		{name: "meta enter", key: "M-Enter", want: []byte{0x1b, '\r'}},
		{name: "meta backspace", key: "M-BSpace", want: []byte{0x1b, 0x7f}},
		{name: "enter canonical", key: "Enter", want: []byte{'\r'}},
		{name: "tab canonical", key: "Tab", want: []byte{'\t'}},
		{name: "backtab alias", key: "BTab", want: []byte{0x1b, '[', 'Z'}},
		{name: "escape canonical", key: "Escape", want: []byte{0x1b}},
		{name: "backspace canonical", key: "BSpace", want: []byte{0x7f}},
		{name: "up arrow", key: "Up", want: []byte{0x1b, '[', 'A'}},
		{name: "down arrow", key: "Down", want: []byte{0x1b, '[', 'B'}},
		{name: "right arrow", key: "Right", want: []byte{0x1b, '[', 'C'}},
		{name: "left arrow", key: "Left", want: []byte{0x1b, '[', 'D'}},
		{name: "home key", key: "Home", want: []byte{0x1b, '[', 'H'}},
		{name: "end key", key: "End", want: []byte{0x1b, '[', 'F'}},
		{name: "page up canonical", key: "PageUp", want: []byte{0x1b, '[', '5', '~'}},
		{name: "page down canonical", key: "PageDown", want: []byte{0x1b, '[', '6', '~'}},
		{name: "insert key", key: "Insert", want: []byte{0x1b, '[', '2', '~'}},
		{name: "delete key", key: "Delete", want: []byte{0x1b, '[', '3', '~'}},
		{name: "function key f1", key: "F1", want: []byte{0x1b, 'O', 'P'}},
		{name: "function key f2", key: "F2", want: []byte{0x1b, 'O', 'Q'}},
		{name: "function key f3", key: "F3", want: []byte{0x1b, 'O', 'R'}},
		{name: "function key f4", key: "F4", want: []byte{0x1b, 'O', 'S'}},
		{name: "function key f5", key: "F5", want: []byte{0x1b, '[', '1', '5', '~'}},
		{name: "function key f6", key: "F6", want: []byte{0x1b, '[', '1', '7', '~'}},
		{name: "function key f7", key: "F7", want: []byte{0x1b, '[', '1', '8', '~'}},
		{name: "function key f8", key: "F8", want: []byte{0x1b, '[', '1', '9', '~'}},
		{name: "function key f9", key: "F9", want: []byte{0x1b, '[', '2', '0', '~'}},
		{name: "function key f10", key: "F10", want: []byte{0x1b, '[', '2', '1', '~'}},
		{name: "function key f11", key: "F11", want: []byte{0x1b, '[', '2', '3', '~'}},
		{name: "function key f12", key: "F12", want: []byte{0x1b, '[', '2', '4', '~'}},
		{name: "keypad digit 0", key: "KP0", want: []byte{0x1b, 'O', 'p'}},
		{name: "keypad digit 1", key: "KP1", want: []byte{0x1b, 'O', 'q'}},
		{name: "keypad digit 2", key: "KP2", want: []byte{0x1b, 'O', 'r'}},
		{name: "keypad digit 3", key: "KP3", want: []byte{0x1b, 'O', 's'}},
		{name: "keypad digit 4", key: "KP4", want: []byte{0x1b, 'O', 't'}},
		{name: "keypad digit 5", key: "KP5", want: []byte{0x1b, 'O', 'u'}},
		{name: "keypad digit 6", key: "KP6", want: []byte{0x1b, 'O', 'v'}},
		{name: "keypad digit 7", key: "KP7", want: []byte{0x1b, 'O', 'w'}},
		{name: "keypad digit 8", key: "KP8", want: []byte{0x1b, 'O', 'x'}},
		{name: "keypad digit 9", key: "KP9", want: []byte{0x1b, 'O', 'y'}},
		{name: "keypad enter", key: "KPEnter", want: []byte{0x1b, 'O', 'M'}},
		{name: "keypad equal", key: "KPEqual", want: []byte{0x1b, 'O', 'X'}},
		{name: "keypad multiply", key: "KPMultiply", want: []byte{0x1b, 'O', 'j'}},
		{name: "keypad plus", key: "KPPlus", want: []byte{0x1b, 'O', 'k'}},
		{name: "keypad comma", key: "KPComma", want: []byte{0x1b, 'O', 'l'}},
		{name: "keypad minus", key: "KPMinus", want: []byte{0x1b, 'O', 'm'}},
		{name: "keypad decimal", key: "KPDecimal", want: []byte{0x1b, 'O', 'n'}},
		{name: "keypad divide", key: "KPDivide", want: []byte{0x1b, 'O', 'o'}},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := ParseKey(tt.key); !bytes.Equal(got, tt.want) {
				t.Fatalf("ParseKey(%q) = %v, want %v", tt.key, got, tt.want)
			}
		})
	}
}

func TestPacedKeyTokenMatrix(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		key  string
		want bool
	}{
		{name: "enter alias", key: "Return", want: true},
		{name: "ctrl meta printable", key: "C-M-a", want: true},
		{name: "meta enter", key: "M-Enter", want: false},
		{name: "invalid modifier", key: "Q-a", want: false},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := PacedKeyToken(tt.key); got != tt.want {
				t.Fatalf("PacedKeyToken(%q) = %v, want %v", tt.key, got, tt.want)
			}
		})
	}
}

func TestParseKeyToken(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		key       string
		wantBase  string
		wantMods  keyModifier
		wantShift bool
		wantOK    bool
	}{
		{name: "ctrl meta shift", key: "C-M-S-F1", wantBase: "F1", wantMods: keyModCtrl | keyModMeta, wantShift: true, wantOK: true},
		{name: "lowercase modifiers", key: "c-m-s-a", wantBase: "a", wantMods: keyModCtrl | keyModMeta, wantShift: true, wantOK: true},
		{name: "invalid modifier", key: "Q-a", wantOK: false},
		{name: "missing hyphen", key: "Enter", wantOK: false},
		{name: "empty base", key: "C-", wantOK: false},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			gotBase, gotMods, gotShift, gotOK := parseKeyToken(tt.key)
			if gotBase != tt.wantBase || gotMods != tt.wantMods || gotShift != tt.wantShift || gotOK != tt.wantOK {
				t.Fatalf("parseKeyToken(%q) = (%q, %v, %v, %v), want (%q, %v, %v, %v)", tt.key, gotBase, gotMods, gotShift, gotOK, tt.wantBase, tt.wantMods, tt.wantShift, tt.wantOK)
			}
		})
	}
}

func TestNamedKeyBytesCopiesData(t *testing.T) {
	t.Parallel()

	got, ok := namedKeyBytes("Esc")
	if !ok {
		t.Fatal("namedKeyBytes(Esc) = not found, want found")
	}
	got[0] = 'x'

	again, ok := namedKeyBytes("Escape")
	if !ok {
		t.Fatal("namedKeyBytes(Escape) = not found, want found")
	}
	if !bytes.Equal(again, []byte{0x1b}) {
		t.Fatalf("namedKeyBytes copy was mutated: got %v, want %v", again, []byte{0x1b})
	}
}
