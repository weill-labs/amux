package render

// OverlayState captures optional client-local overlays that sit on top of the
// normal pane layout rendering.
type OverlayState struct {
	PaneLabels          []PaneOverlayLabel
	DropIndicator       *DropIndicatorOverlay
	WindowDropIndicator *WindowDropIndicatorOverlay
	Chooser             *ChooserOverlay
	TextInput           *TextInputOverlay
	Message             string
	HelpBar             *HelpBarOverlay
	PressedPaneID       uint32
	Spinner             *SpinnerOverlay // nil shows static status icons
}

// IsPanePressed reports whether the pane with the given ID is currently
// in a pressed/drag state.
func (o OverlayState) IsPanePressed(paneID uint32) bool {
	return o.PressedPaneID != 0 && paneID == o.PressedPaneID
}

// ChooserOverlay is a client-local modal chooser rendered above the layout.
type ChooserOverlay struct {
	Title    string
	Query    string
	Rows     []ChooserOverlayRow
	Selected int
	Toggle   *ChooserToggle // optional Tree/Window mode selector in the title bar
}

// ChooserToggle is the title-bar mode selector (e.g. Tree / Window).
type ChooserToggle struct {
	Options  []string
	Selected int
}

// ChooserOverlayRow is one rendered row in the chooser modal.
type ChooserOverlayRow struct {
	Text       string
	Selectable bool
	Header     bool   // window grouping row in tree mode — rendered bold
	Icon       string // optional leading status glyph
	IconColor  string // hex for the icon (empty → inherit row color)
	TextColor  string // hex for the main text (empty → inherit row color)
	Desc       string // dim trailing metadata (branch, task)
	Rule       bool   // fill trailing width with a horizontal rule (section header)
}

// TextInputOverlay is a client-local modal prompt rendered above the layout.
type TextInputOverlay struct {
	Title string
	Input string
}

// HelpBarOverlay is the client-local keyboard-shortcuts panel rendered above
// the global session bar. Each line is a run of styled spans; blank lines are
// kept so the client controls the panel's spacing.
type HelpBarOverlay struct {
	Lines [][]HelpSpan
}

// HelpSpanStyle selects how a span of the help panel is colored.
type HelpSpanStyle uint8

const (
	HelpSpanText    HelpSpanStyle = iota // plain text
	HelpSpanTitle                        // panel title
	HelpSpanRule                         // horizontal rule beside the title
	HelpSpanSection                      // section heading ("Panes", "Windows")
	HelpSpanKey                          // a key or key sequence
	HelpSpanDesc                         // what a key does
)

// HelpSpan is one run of help-panel text in a single style.
type HelpSpan struct {
	Text  string
	Style HelpSpanStyle
}

// DropIndicatorOverlay draws a temporary gray placeholder rectangle while a
// pane is being dragged to a new drop target.
type DropIndicatorOverlay struct {
	X, Y int
	W, H int
}

// WindowDropIndicatorOverlay draws a temporary insertion marker in the global
// status bar while a window tab is being dragged.
type WindowDropIndicatorOverlay struct {
	Column int
}
