package render

import (
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/weill-labs/amux/internal/proto"
)

// PaneData provides the data the compositor needs for rendering a pane.
// Server-side *mux.Pane and client-side emulator+metadata adapters both
// satisfy this interface.
type PaneData interface {
	// RenderScreen returns the pane's screen content as an ANSI string.
	// When active is false, app-rendered cursor blocks (isolated reverse-video
	// spaces) are stripped so unfocused panes don't show stray cursors.
	RenderScreen(active bool) string
	// CellAt returns the cell at (col, row) for cell-grid compositing.
	// For inactive panes, cursor block reverse-video is cleared.
	CellAt(col, row int, active bool) ScreenCell
	// CopyModeOverlay returns the current copy-mode overlay state for the pane,
	// or nil when the pane is not in copy mode.
	CopyModeOverlay() *proto.ViewportOverlay
	CursorPos() (col, row int)
	CursorHidden() bool
	// HasCursorBlock reports whether the screen contains an app-rendered
	// block cursor (isolated reverse-video space). When true, the compositor
	// hides the terminal cursor to avoid showing two cursors.
	HasCursorBlock() bool
	ID() uint32
	Name() string
	TrackedPRs() []proto.TrackedPR
	TrackedIssues() []proto.TrackedIssue
	Issue() string
	Host() string
	Task() string
	Color() string
	Idle() bool
	IsLead() bool
	// AgentKind returns the kind of coding agent running in the pane (an
	// agentsession.Kind constant), or "" for none.
	AgentKind() string
	InCopyMode() bool
	// CopyModeSearch returns the search prompt text (e.g., "/pattern")
	// when the user is actively typing a search in copy mode. Empty otherwise.
	CopyModeSearch() string
}

// PaneCellReader is an optional fast path for PaneData implementations that can
// expose a cell without returning the full ScreenCell struct by value.
type PaneCellReader interface {
	CellFieldsAt(col, row int, active bool) (char string, link uv.Link, style uv.Style, width int)
}

// ScrollbackPushCounter is an optional PaneData method: the cumulative count
// of rows the pane's terminal has scrolled off its top into scrollback. The
// compositor reads it as a hint for how far a pane scrolled between frames;
// every hint is verified against the grids before it is used.
type ScrollbackPushCounter interface {
	ScrollbackPushed() uint64
}

// PaneMeta implements PaneData's metadata methods (ID through AgentKind) from a
// pane snapshot. Embed it in a PaneData implementation.
type PaneMeta struct {
	Info proto.PaneSnapshot
}

func (m PaneMeta) ID() uint32   { return m.Info.ID }
func (m PaneMeta) Name() string { return m.Info.Name }
func (m PaneMeta) TrackedPRs() []proto.TrackedPR {
	return proto.CloneTrackedPRs(m.Info.TrackedPRs)
}
func (m PaneMeta) TrackedIssues() []proto.TrackedIssue {
	return proto.CloneTrackedIssues(m.Info.TrackedIssues)
}
func (m PaneMeta) Issue() string { return m.Info.KV["issue"] }
func (m PaneMeta) Host() string  { return m.Info.Host }
func (m PaneMeta) Task() string  { return m.Info.Task }
func (m PaneMeta) Color() string { return m.Info.Color }
func (m PaneMeta) Idle() bool    { return m.Info.Idle }
func (m PaneMeta) IsLead() bool  { return m.Info.Lead }

func (m PaneMeta) AgentKind() string { return m.Info.AgentKind }
