package client

import (
	"maps"
	"sync/atomic"
	"time"

	"github.com/weill-labs/amux/internal/config"
	"github.com/weill-labs/amux/internal/proto"
)

// inputAnswers tells which busy panes are only answering this client's user:
// redrawing for their clicks, pointer moves and typing. The server calls such
// a pane busy, but it is not working, so it is drawn as idle and does not
// spin.
//
// A pane that wakes up within config.InputAnswerWindow of the user's last
// input to it is answering. It stops answering for good, until it has been
// idle again, with the first output that comes later than that after the last
// input. So input never stops the spinner of a pane that is already working.
//
// The input goroutine reports input while the render loop does the rest, so
// the panes live in an immutable map that each change replaces.
type inputAnswers struct {
	panes atomic.Pointer[map[uint32]paneAnswer]
}

type paneAnswer struct {
	lastInput time.Time
	busy      bool // as of the last layout
	answering bool // what the output since the pane was last idle has been
}

// input records that the user's input was sent to a pane.
func (a *inputAnswers) input(paneID uint32, now time.Time) {
	a.update(paneID, func(p paneAnswer) paneAnswer {
		p.lastInput = now
		return p
	})
}

// output records output of a pane. It reports whether a busy pane just turned
// out to be working, so that its icon must be drawn anew.
func (a *inputAnswers) output(paneID uint32, now time.Time) (startedWorking bool) {
	prev, next := a.update(paneID, func(p paneAnswer) paneAnswer {
		// The output that wakes a pane comes before the layout that calls it
		// busy, so the pane may still be idle here.
		answers := !p.lastInput.IsZero() && now.Sub(p.lastInput) < config.InputAnswerWindow
		p.answering = answers && (p.answering || !p.busy)
		return p
	})
	return prev.busy && prev.answering && !next.answering
}

// layout takes over which panes exist and which of them are busy.
func (a *inputAnswers) layout(snap *proto.LayoutSnapshot) {
	a.replace(func(prev map[uint32]paneAnswer) map[uint32]paneAnswer {
		next := make(map[uint32]paneAnswer, len(snap.Panes))
		add := func(list []proto.PaneSnapshot) {
			for _, ps := range list {
				p := prev[ps.ID]
				p.busy = !ps.Idle
				next[ps.ID] = p
			}
		}
		add(snap.Panes)
		for _, ws := range snap.Windows {
			add(ws.Panes)
		}
		return next
	})
}

// answering reports whether all a pane has done since it was last idle is
// answer the user's input.
func (a *inputAnswers) answering(paneID uint32) bool {
	return a.load()[paneID].answering
}

func (a *inputAnswers) load() map[uint32]paneAnswer {
	if panes := a.panes.Load(); panes != nil {
		return *panes
	}
	return nil
}

// update changes one pane and returns it from before and after. Most output
// changes nothing, and then the map stays as it is.
func (a *inputAnswers) update(paneID uint32, change func(paneAnswer) paneAnswer) (prev, next paneAnswer) {
	a.replace(func(panes map[uint32]paneAnswer) map[uint32]paneAnswer {
		prev = panes[paneID]
		next = change(prev)
		if next == prev {
			return panes
		}
		changed := make(map[uint32]paneAnswer, len(panes)+1)
		maps.Copy(changed, panes)
		changed[paneID] = next
		return changed
	})
	return prev, next
}

func (a *inputAnswers) replace(change func(map[uint32]paneAnswer) map[uint32]paneAnswer) {
	for {
		prev := a.panes.Load()
		var panes map[uint32]paneAnswer
		if prev != nil {
			panes = *prev
		}
		next := change(panes)
		if a.panes.CompareAndSwap(prev, &next) {
			return
		}
	}
}

// notePaneInput records input sent to a pane, or to the active pane if paneID
// is 0. It draws nothing.
func (cr *ClientRenderer) notePaneInput(paneID uint32) {
	if paneID == 0 {
		paneID = cr.ActivePaneID()
	}
	cr.inputAnswers.input(paneID, cr.clock().Now())
}

// notePaneOutputs records a batch of pane output and marks the panes dirty
// whose spinner it starts. It reports whether there are any: they need a
// frame even if the output changed nothing on the screen.
func (cr *ClientRenderer) notePaneOutputs(batch []*RenderMsg) (spinnerStarts bool) {
	now := cr.clock().Now()
	for _, msg := range batch {
		if cr.inputAnswers.output(msg.PaneID, now) && cr.busySpinner {
			cr.markPaneDirty(msg.PaneID)
			spinnerStarts = true
		}
	}
	return spinnerStarts
}
