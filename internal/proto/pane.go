package proto

import "image/color"

// DefaultScrollbackLines was the retained history limit before the byte
// limit. It still caps the plain-text history written to checkpoints for
// older builds, and the line limit of emulators made with a line count.
const DefaultScrollbackLines = 5000

// DefaultScrollbackBytes is the memory each pane's scrollback may hold, on
// the server and on each client: 20 MB (Ghostty's default is 10 MB per
// surface).
const DefaultScrollbackBytes = 20_000_000

// NoScrollbackByteLimit as ScrollbackLimit.Bytes means history is not
// capped by memory.
const NoScrollbackByteLimit = ^uint64(0)

// ScrollbackLimit is how much history a pane keeps. The zero value is the
// default: DefaultScrollbackBytes and no line limit.
type ScrollbackLimit struct {
	// Bytes caps the memory history holds. 0 means DefaultScrollbackBytes;
	// NoScrollbackByteLimit means no cap.
	Bytes uint64
	// Lines caps the number of rows on top of Bytes. 0 means no line limit.
	Lines int
	// Off keeps no history at all.
	Off bool
}

// ByteLimit returns the byte cap: 0 when there is none.
func (l ScrollbackLimit) ByteLimit() uint64 {
	switch l.Bytes {
	case 0:
		return DefaultScrollbackBytes
	case NoScrollbackByteLimit:
		return 0
	default:
		return l.Bytes
	}
}

// LineLimit returns the line cap: 0 when there is none.
func (l ScrollbackLimit) LineLimit() int {
	return max(l.Lines, 0)
}

// RetainsLines reports how many of n rows the line limit keeps.
func (l ScrollbackLimit) RetainsLines(n int) int {
	if l.Off {
		return 0
	}
	if lines := l.LineLimit(); lines > 0 {
		return min(n, lines)
	}
	return n
}

// ScrollbackLinesLimit is the limit of an emulator made with a line count:
// that many lines (DefaultScrollbackLines when lines <= 0) under the default
// byte limit.
func ScrollbackLinesLimit(lines int) ScrollbackLimit {
	if lines <= 0 {
		lines = DefaultScrollbackLines
	}
	return ScrollbackLimit{Lines: lines}
}

// MouseTrackingMode is the pane's current application mouse-tracking mode.
type MouseTrackingMode int

const (
	MouseTrackingNone MouseTrackingMode = iota
	MouseTrackingStandard
	MouseTrackingButton
	MouseTrackingAny
)

// MouseProtocol describes how a pane wants mouse events encoded.
type MouseProtocol struct {
	Tracking MouseTrackingMode
	SGR      bool
}

// Enabled reports whether the pane currently accepts mouse events.
func (p MouseProtocol) Enabled() bool {
	return p.Tracking != MouseTrackingNone
}

// TrackingName returns a stable string form for JSON capture and events.
func (p MouseProtocol) TrackingName() string {
	switch p.Tracking {
	case MouseTrackingStandard:
		return "standard"
	case MouseTrackingButton:
		return "button"
	case MouseTrackingAny:
		return "any"
	default:
		return "none"
	}
}

// TerminalState is the pane's non-text terminal metadata at a point in time.
type TerminalState struct {
	AltScreen       bool
	Mouse           MouseProtocol
	ForegroundColor color.Color
	BackgroundColor color.Color
	CursorColor     color.Color
	CursorStyle     string
	CursorBlinking  bool
	HyperlinkURL    string
	HyperlinkParams string
	Palette         []color.Color
}

// PaneMeta holds amux metadata for a pane.
type PaneMeta struct {
	Name          string            `json:"name"`
	Host          string            `json:"host"`
	Task          string            `json:"task,omitempty"`
	KV            map[string]string `json:"kv,omitempty"`
	Color         string            `json:"color"`
	Dormant       bool              `json:"dormant,omitempty"`    // pane is in Session.Panes but not in any window layout (e.g., SSH takeover host)
	Dir           string            `json:"dir,omitempty"`        // working directory override for new shell
	GitBranch     string            `json:"git_branch,omitempty"` // cached git branch (auto-detected or manually set)
	PR            string            `json:"pr,omitempty"`         // PR number (set via escape sequence or CLI)
	TrackedPRs    []TrackedPR       `json:"tracked_prs,omitempty"`
	TrackedIssues []TrackedIssue    `json:"tracked_issues,omitempty"`
}

// CaptureHistoryLine is one retained scrollback or screen row, its trailing
// blanks trimmed. Wrapped reports a soft wrap: the row's text continues on
// the next row. Scrollback rewraps with the screen, so every row is wrapped
// at the pane's current width.
type CaptureHistoryLine struct {
	Text    string
	Wrapped bool
}

// StyledLine is one frozen line of text plus optional per-cell styling.
// Cells may be nil when only plain text is available.
type StyledLine struct {
	Text  string
	Cells []Cell
	// Wrapped reports a soft wrap: the line's text continues on the next.
	Wrapped bool
}

// CloneStyledLines deep-copies styled lines and their cell slices.
func CloneStyledLines(src []StyledLine) []StyledLine {
	if len(src) == 0 {
		return nil
	}
	dst := make([]StyledLine, len(src))
	for i, line := range src {
		dst[i].Text = line.Text
		if len(line.Cells) != 0 {
			dst[i].Cells = append([]Cell(nil), line.Cells...)
		}
	}
	return dst
}

// StyledLineText returns the text content for each styled line.
func StyledLineText(lines []StyledLine) []string {
	if len(lines) == 0 {
		return nil
	}
	text := make([]string, len(lines))
	for i, line := range lines {
		text[i] = line.Text
	}
	return text
}

// CaptureSnapshot is a consistent plain-text snapshot of a pane's retained
// history, visible screen, and cursor state.
type CaptureSnapshot struct {
	BaseHistory    []string
	LiveHistory    []CaptureHistoryLine
	History        []string
	ContentRows    []CaptureHistoryLine
	Content        []string
	Terminal       TerminalState
	Width          int
	CursorCol      int
	CursorRow      int
	CursorHidden   bool
	CursorBlockCol int
	CursorBlockRow int
	HasCursorBlock bool
	// StyledContent and StyledHistory hold the cells of Content and History
	// when the snapshot was asked for them.
	StyledContent []StyledLine
	StyledHistory []StyledLine
}
