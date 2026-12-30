package server

import (
	"fmt"
	"slices"

	"github.com/weill-labs/amux/internal/mux"
	commandpkg "github.com/weill-labs/amux/internal/server/commands"
)

func cmdLastWindow(ctx *CommandContext) {
	ctx.replyCommandMutation(ctx.Sess.enqueueCommandMutationContext(ctx.context(), func(ctx *MutationContext) commandpkg.Result {
		if !ctx.lastWindow() {
			return commandpkg.Result{Bell: true}
		}
		return commandpkg.Result{
			Output:          "Last window\n",
			BroadcastLayout: true,
			PaneRenders:     activePaneRender(ctx.activeWindow()),
		}
	}))
}

func cmdMovePaneToWindow(ctx *CommandContext) {
	if len(ctx.Args) != 2 {
		ctx.applyCommandResult(commandpkg.Result{Err: fmt.Errorf("usage: move-pane-to-window <pane> <window>")})
		return
	}
	ctx.replyCommandMutation(ctx.Sess.enqueueCommandMutationContext(ctx.context(), func(mctx *MutationContext) commandpkg.Result {
		if err := movePaneToWindow(mctx, ctx.ActorPaneID, ctx.Args[0], ctx.Args[1]); err != nil {
			return commandpkg.Result{Err: err}
		}
		return commandpkg.Result{BroadcastLayout: true}
	}))
}

// movePaneToWindow handles a pane dragged onto a window tab. Dropping it on
// its own window's tab does nothing.
func movePaneToWindow(mctx *MutationContext, actorPaneID uint32, paneRef, windowRef string) error {
	pane, source, target, err := resolveWindowMove(mctx, actorPaneID, paneRef, windowRef)
	if err != nil || source.ID == target.ID {
		return err
	}
	return mutationContextDo(mctx, func(sess *Session) error {
		return sess.movePaneToWindow(pane.ID, target.ID, placeInNewColumn)
	})
}

func resolveWindowMove(mctx *MutationContext, actorPaneID uint32, paneRef, windowRef string) (pane *mux.Pane, source, target *mux.Window, err error) {
	pane, source, err = mctx.resolvePaneAcrossWindowsForActor(actorPaneID, paneRef)
	if err != nil {
		return nil, nil, nil, err
	}
	if source == nil {
		return nil, nil, nil, fmt.Errorf("%s is not in any window", pane.Meta.Name)
	}
	target = mctx.resolveWindow(windowRef)
	if target == nil {
		return nil, nil, nil, fmt.Errorf("window %q not found", windowRef)
	}
	return pane, source, target, nil
}

const moveToWindowUsage = "usage: move-to-window <pane> <window> [--auto]"

// cmdMoveToWindow is `amux move <pane> --to-window <window>`. Unlike the mouse
// drag it reports what it did, and fails if the pane is already there.
func cmdMoveToWindow(ctx *CommandContext) {
	auto := len(ctx.Args) == 3 && ctx.Args[2] == "--auto"
	if len(ctx.Args) != 2 && !auto {
		ctx.replyErr(moveToWindowUsage)
		return
	}
	place := placeInNewColumn
	if auto {
		place = placeColumnFill
	}
	ctx.replyCommandMutation(ctx.Sess.enqueueCommandMutationContext(ctx.context(), func(mctx *MutationContext) commandpkg.Result {
		pane, source, target, err := resolveWindowMove(mctx, ctx.ActorPaneID, ctx.Args[0], ctx.Args[1])
		if err != nil {
			return commandpkg.Result{Err: err}
		}
		if source.ID == target.ID {
			return commandpkg.Result{Err: fmt.Errorf("%s is already in %s", pane.Meta.Name, describeWindow(mctx.Windows, target))}
		}
		if err := mutationContextDo(mctx, func(sess *Session) error {
			return sess.movePaneToWindow(pane.ID, target.ID, place)
		}); err != nil {
			return commandpkg.Result{Err: fmt.Errorf("cannot move %s to %s: %w", pane.Meta.Name, describeWindow(mctx.Windows, target), err)}
		}
		// Closing the emptied source window renumbers the ones after it, so
		// report the target's index as it is now, and why it may have changed.
		output := fmt.Sprintf("Moved %s to %s", pane.Meta.Name, describeWindow(mctx.Windows, target))
		if !slices.Contains(mctx.Windows, source) {
			output += fmt.Sprintf(" and closed empty window %s", source.Name)
		}
		return commandpkg.Result{Output: output + "\n", BroadcastLayout: true}
	}))
}

// describeWindow names a window by its current 1-based index and its name.
func describeWindow(windows []*mux.Window, w *mux.Window) string {
	return fmt.Sprintf("window %d (%s)", slices.Index(windows, w)+1, w.Name)
}
