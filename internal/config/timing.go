package config

import "time"

// Shared default timing values. Tests can still override per-struct fields in
// the consuming packages; these constants are only the built-in defaults.
const (
	VTIdleSettle              = 2 * time.Second
	VTIdleTimeout             = 60 * time.Second
	UndoGracePeriod           = 30 * time.Second
	BootstrapPaneReplayWait   = 50 * time.Millisecond
	BootstrapCorrectionWindow = 50 * time.Millisecond
	RenderFrameInterval       = 16 * time.Millisecond
	RenderPriorityWindow      = 40 * time.Millisecond
	// RenderBackgroundFrameInterval caps frames for unfocused panes at 20fps
	// while the user is typing (local input within RenderTypingWindow), so a
	// streaming neighbour does not compete with typed characters. The
	// focused pane keeps RenderFrameInterval.
	RenderBackgroundFrameInterval = 50 * time.Millisecond
	RenderTypingWindow            = 500 * time.Millisecond
	// SpinnerInterval is how long a busy pane shows each spinner frame (8 a
	// second).
	SpinnerInterval = 125 * time.Millisecond
	// InputAnswerWindow is how long after the user's input to a pane its
	// output still counts as an answer to that input, which does not start
	// the busy spinner.
	InputAnswerWindow = time.Second
)
