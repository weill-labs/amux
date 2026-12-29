package server

import (
	"errors"
	"fmt"

	"github.com/weill-labs/amux/internal/mux"
	commandpkg "github.com/weill-labs/amux/internal/server/commands"
	treecmd "github.com/weill-labs/amux/internal/server/commands/layout/tree"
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

type treeCommandContext struct {
	*CommandContext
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

func (ctx treeCommandContext) SwapForward(actorPaneID uint32) commandpkg.Result {
	return runSwapForward(ctx.CommandContext, actorPaneID)
}

func (ctx treeCommandContext) SwapBackward(actorPaneID uint32) commandpkg.Result {
	return runSwapBackward(ctx.CommandContext, actorPaneID)
}

func (ctx treeCommandContext) Swap(actorPaneID uint32, paneRef, targetRef string) commandpkg.Result {
	return runSwap(ctx.CommandContext, actorPaneID, paneRef, targetRef)
}

func (ctx treeCommandContext) SwapTree(actorPaneID uint32, paneRef, targetRef string) commandpkg.Result {
	return runSwapTree(ctx.CommandContext, actorPaneID, paneRef, targetRef)
}

func (ctx treeCommandContext) Move(actorPaneID uint32, paneRef, targetRef string, before bool) commandpkg.Result {
	return runMove(ctx.CommandContext, actorPaneID, paneRef, targetRef, before)
}

func (ctx treeCommandContext) MoveTo(actorPaneID uint32, paneRef, targetRef string) commandpkg.Result {
	return runMoveTo(ctx.CommandContext, actorPaneID, paneRef, targetRef)
}

func (ctx treeCommandContext) MoveSibling(actorPaneID uint32, paneRef, direction string) commandpkg.Result {
	return runMoveSibling(ctx.CommandContext, actorPaneID, paneRef, direction)
}

func (ctx treeCommandContext) Rotate(forward bool) commandpkg.Result {
	return runRotate(ctx.CommandContext, forward)
}

func runSwapForward(ctx *CommandContext, actorPaneID uint32) commandpkg.Result {
	return runActorWindowMutation(ctx, actorPaneID, func(w *mux.Window) commandpkg.Result {
		if err := w.SwapPaneForward(); err != nil {
			return commandpkg.Result{Err: err}
		}
		return commandpkg.Result{Output: "Swapped\n", BroadcastLayout: true}
	})
}

func runSwapBackward(ctx *CommandContext, actorPaneID uint32) commandpkg.Result {
	return runActorWindowMutation(ctx, actorPaneID, func(w *mux.Window) commandpkg.Result {
		if err := w.SwapPaneBackward(); err != nil {
			return commandpkg.Result{Err: err}
		}
		return commandpkg.Result{Output: "Swapped\n", BroadcastLayout: true}
	})
}

func runSwap(ctx *CommandContext, actorPaneID uint32, paneRef, targetRef string) commandpkg.Result {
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

func cmdSwap(ctx *CommandContext) {
	ctx.applyCommandResult(treecmd.Swap(treeCommandContext{ctx}, ctx.ActorPaneID, ctx.Args))
}

func runSwapTree(ctx *CommandContext, actorPaneID uint32, paneRef, targetRef string) commandpkg.Result {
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

func cmdSwapTree(ctx *CommandContext) {
	ctx.applyCommandResult(treecmd.SwapTree(treeCommandContext{ctx}, ctx.ActorPaneID, ctx.Args))
}

func runMove(ctx *CommandContext, actorPaneID uint32, paneRef, targetRef string, before bool) commandpkg.Result {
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

func cmdMove(ctx *CommandContext) {
	ctx.applyCommandResult(treecmd.Move(treeCommandContext{ctx}, ctx.ActorPaneID, ctx.Args))
}

func runMoveTo(ctx *CommandContext, actorPaneID uint32, paneRef, targetRef string) commandpkg.Result {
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

func cmdMoveTo(ctx *CommandContext) {
	ctx.applyCommandResult(treecmd.MoveTo(treeCommandContext{ctx}, ctx.ActorPaneID, ctx.Args))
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
			if err := ensurePaneInWindow(mctx, pane.ID, sourceWindow, targetWindow); err != nil {
				return commandpkg.Result{Err: err}
			}
			if err := targetWindow.MovePaneToRootEdge(pane.ID, dir, insertFirst); err != nil {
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
		if err := ensurePaneInWindow(mctx, pane.ID, sourceWindow, targetWindow); err != nil {
			return commandpkg.Result{Err: err}
		}
		if err := targetWindow.MovePaneIntoSplit(pane.ID, target.ID, dir, insertFirst); err != nil {
			return commandpkg.Result{Err: err}
		}
		return commandpkg.Result{
			Output:          fmt.Sprintf("Moved %s to %s %s\n", pane.Meta.Name, edge, target.Meta.Name),
			BroadcastLayout: true,
		}
	})
}

func ensurePaneInWindow(mctx *MutationContext, paneID uint32, sourceWindow, targetWindow *mux.Window) error {
	if sourceWindow == nil || targetWindow == nil || sourceWindow.ID == targetWindow.ID {
		return nil
	}
	return mutationContextDo(mctx, func(sess *Session) error {
		return sess.movePaneToWindow(paneID, targetWindow.ID)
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

func runMoveSibling(ctx *CommandContext, actorPaneID uint32, paneRef, direction string) commandpkg.Result {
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

func cmdMoveUp(ctx *CommandContext) {
	ctx.applyCommandResult(treecmd.MoveUp(treeCommandContext{ctx}, ctx.ActorPaneID, ctx.Args))
}

func cmdMoveDown(ctx *CommandContext) {
	ctx.applyCommandResult(treecmd.MoveDown(treeCommandContext{ctx}, ctx.ActorPaneID, ctx.Args))
}

func runRotate(ctx *CommandContext, forward bool) commandpkg.Result {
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

func cmdRotate(ctx *CommandContext) {
	ctx.applyCommandResult(treecmd.Rotate(treeCommandContext{ctx}, ctx.Args))
}
