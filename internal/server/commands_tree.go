package server

import (
	"errors"
	"fmt"

	"github.com/weill-labs/amux/internal/mux"
	commandpkg "github.com/weill-labs/amux/internal/server/commands"
)

const dropPaneUsage = "usage: drop-pane <pane> <target|root> <left|right|top|bottom>"

func parseDropPaneArgs(args []string) (paneRef, targetRef, edge string, err error) {
	if len(args) != 3 {
		return "", "", "", errors.New(dropPaneUsage)
	}
	paneRef = args[0]
	targetRef = args[1]
	edge = args[2]
	switch edge {
	case "left", "right", "top", "bottom":
		return paneRef, targetRef, edge, nil
	default:
		return "", "", "", errors.New(dropPaneUsage)
	}
}

func dropPanePlacement(edge string) (mux.SplitDir, bool) {
	switch edge {
	case "left":
		return mux.SplitVertical, true
	case "right":
		return mux.SplitVertical, false
	case "top":
		return mux.SplitHorizontal, true
	default:
		return mux.SplitHorizontal, false
	}
}

func runActorWindowMutation(ctx *CommandContext, actorPaneID uint32, mutate func(*mux.Window) commandpkg.Result) commandpkg.Result {
	return ctx.Sess.enqueueCommandMutationContext(ctx.context(), func(mctx *MutationContext) commandpkg.Result {
		w := mctx.windowForActor(actorPaneID)
		if w == nil {
			return commandpkg.Result{Err: fmt.Errorf("no session")}
		}
		return mutate(w)
	})
}

func resolvePanePair(w *mux.Window, firstRef, secondRef string) (*mux.Pane, *mux.Pane, error) {
	first, err := w.ResolvePane(firstRef)
	if err != nil {
		return nil, nil, err
	}
	second, err := w.ResolvePane(secondRef)
	if err != nil {
		return nil, nil, err
	}
	return first, second, nil
}

func (ctx *CommandContext) SwapForward(actorPaneID uint32) commandpkg.Result {
	return runActorWindowMutation(ctx, actorPaneID, func(w *mux.Window) commandpkg.Result {
		if err := w.SwapPaneForward(); err != nil {
			return commandpkg.Result{Err: err}
		}
		return commandpkg.Result{Output: "Swapped\n", BroadcastLayout: true}
	})
}

func (ctx *CommandContext) SwapBackward(actorPaneID uint32) commandpkg.Result {
	return runActorWindowMutation(ctx, actorPaneID, func(w *mux.Window) commandpkg.Result {
		if err := w.SwapPaneBackward(); err != nil {
			return commandpkg.Result{Err: err}
		}
		return commandpkg.Result{Output: "Swapped\n", BroadcastLayout: true}
	})
}

func (ctx *CommandContext) Swap(actorPaneID uint32, paneRef, targetRef string) commandpkg.Result {
	return runActorWindowMutation(ctx, actorPaneID, func(w *mux.Window) commandpkg.Result {
		pane1, pane2, err := resolvePanePair(w, paneRef, targetRef)
		if err != nil {
			return commandpkg.Result{Err: err}
		}
		if err := w.SwapPanes(pane1.ID, pane2.ID); err != nil {
			return commandpkg.Result{Err: err}
		}
		return commandpkg.Result{Output: "Swapped\n", BroadcastLayout: true}
	})
}

func (ctx *CommandContext) SwapTree(actorPaneID uint32, paneRef, targetRef string) commandpkg.Result {
	return runActorWindowMutation(ctx, actorPaneID, func(w *mux.Window) commandpkg.Result {
		pane1, pane2, err := resolvePanePair(w, paneRef, targetRef)
		if err != nil {
			return commandpkg.Result{Err: err}
		}
		if err := w.SwapTree(pane1.ID, pane2.ID); err != nil {
			return commandpkg.Result{Err: err}
		}
		return commandpkg.Result{Output: "Swapped tree\n", BroadcastLayout: true}
	})
}

func (ctx *CommandContext) Move(actorPaneID uint32, paneRef, targetRef string, before bool) commandpkg.Result {
	return runActorWindowMutation(ctx, actorPaneID, func(w *mux.Window) commandpkg.Result {
		pane, target, err := resolvePanePair(w, paneRef, targetRef)
		if err != nil {
			return commandpkg.Result{Err: err}
		}
		if err := w.MovePane(pane.ID, target.ID, before); err != nil {
			return commandpkg.Result{Err: err}
		}

		pos := "after"
		if before {
			pos = "before"
		}
		return commandpkg.Result{
			Output:          fmt.Sprintf("Moved %s %s %s\n", pane.Meta.Name, pos, target.Meta.Name),
			BroadcastLayout: true,
		}
	})
}

func (ctx *CommandContext) MoveTo(actorPaneID uint32, paneRef, targetRef string) commandpkg.Result {
	return runActorWindowMutation(ctx, actorPaneID, func(w *mux.Window) commandpkg.Result {
		pane, target, err := resolvePanePair(w, paneRef, targetRef)
		if err != nil {
			return commandpkg.Result{Err: err}
		}
		if err := w.MovePaneToColumn(pane.ID, target.ID); err != nil {
			return commandpkg.Result{Err: err}
		}

		return commandpkg.Result{
			Output:          fmt.Sprintf("Moved %s to %s's column\n", pane.Meta.Name, target.Meta.Name),
			BroadcastLayout: true,
		}
	})
}

func runDropPane(ctx *CommandContext, actorPaneID uint32, paneRef, targetRef, edge string) commandpkg.Result {
	return ctx.Sess.enqueueCommandMutationContext(ctx.context(), func(mctx *MutationContext) commandpkg.Result {
		pane, sourceWindow, err := mctx.resolvePaneAcrossWindowsForActor(actorPaneID, paneRef)
		if err != nil {
			return commandpkg.Result{Err: err}
		}

		dir, insertFirst := dropPanePlacement(edge)
		if targetRef == "root" {
			targetWindow := mctx.windowForActor(actorPaneID)
			if targetWindow == nil {
				return commandpkg.Result{Err: fmt.Errorf("no session")}
			}
			if sourceWindow != nil && sourceWindow.ID != targetWindow.ID {
				err = dropPaneInWindow(mctx, pane.ID, targetWindow.ID, func(w *mux.Window, pane *mux.Pane) error {
					return w.InsertPaneAtRootEdge(pane, dir, insertFirst)
				})
			} else {
				err = targetWindow.MovePaneToRootEdge(pane.ID, dir, insertFirst)
			}
			if err != nil {
				return commandpkg.Result{Err: err}
			}
			return commandpkg.Result{
				Output:          fmt.Sprintf("Moved %s to root %s\n", pane.Meta.Name, edge),
				BroadcastLayout: true,
			}
		}

		target, targetWindow, err := mctx.resolvePaneAcrossWindowsForActor(actorPaneID, targetRef)
		if err != nil {
			return commandpkg.Result{Err: err}
		}
		if targetWindow == nil {
			return commandpkg.Result{Err: fmt.Errorf("no session")}
		}
		if sourceWindow != nil && sourceWindow.ID != targetWindow.ID {
			err = dropPaneInWindow(mctx, pane.ID, targetWindow.ID, func(w *mux.Window, pane *mux.Pane) error {
				return w.InsertPaneBeside(pane, target.ID, dir, insertFirst)
			})
		} else {
			err = targetWindow.MovePaneIntoSplit(pane.ID, target.ID, dir, insertFirst)
		}
		if err != nil {
			return commandpkg.Result{Err: err}
		}
		return commandpkg.Result{
			Output:          fmt.Sprintf("Moved %s to %s %s\n", pane.Meta.Name, edge, target.Meta.Name),
			BroadcastLayout: true,
		}
	})
}

// dropPaneInWindow moves a pane from another window straight to where it was
// dropped, so a drop that is refused leaves it in its own window.
func dropPaneInWindow(mctx *MutationContext, paneID, targetWindowID uint32, place func(*mux.Window, *mux.Pane) error) error {
	return mutationContextDo(mctx, func(sess *Session) error {
		return sess.movePaneToWindow(paneID, targetWindowID, place)
	})
}

func cmdDropPane(ctx *CommandContext) {
	paneRef, targetRef, edge, err := parseDropPaneArgs(ctx.Args)
	if err != nil {
		ctx.replyErr(err.Error())
		return
	}
	ctx.applyCommandResult(runDropPane(ctx, ctx.ActorPaneID, paneRef, targetRef, edge))
}

func (ctx *CommandContext) MoveSibling(actorPaneID uint32, paneRef, direction string) commandpkg.Result {
	return runActorWindowMutation(ctx, actorPaneID, func(w *mux.Window) commandpkg.Result {
		pane, err := w.ResolvePane(paneRef)
		if err != nil {
			return commandpkg.Result{Err: err}
		}
		var moveErr error
		switch direction {
		case "up":
			moveErr = w.MovePaneUp(pane.ID)
		case "down":
			moveErr = w.MovePaneDown(pane.ID)
		default:
			moveErr = fmt.Errorf("unknown move direction: %s", direction)
		}
		if moveErr != nil {
			return commandpkg.Result{Err: moveErr}
		}

		return commandpkg.Result{
			Output:          fmt.Sprintf("Moved %s %s\n", pane.Meta.Name, direction),
			BroadcastLayout: true,
		}
	})
}

func (ctx *CommandContext) Rotate(forward bool) commandpkg.Result {
	return ctx.Sess.enqueueCommandMutationContext(ctx.context(), func(mctx *MutationContext) commandpkg.Result {
		w := mctx.activeWindow()
		if w == nil {
			return commandpkg.Result{Err: fmt.Errorf("no session")}
		}
		if err := w.RotatePanes(forward); err != nil {
			return commandpkg.Result{Err: err}
		}
		return commandpkg.Result{Output: "Rotated\n", BroadcastLayout: true}
	})
}
