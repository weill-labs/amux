package server

import (
	"fmt"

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

func movePaneToWindow(mctx *MutationContext, actorPaneID uint32, paneRef, windowRef string) error {
	pane, _, err := mctx.resolvePaneAcrossWindowsForActor(actorPaneID, paneRef)
	if err != nil {
		return err
	}
	target := mctx.resolveWindow(windowRef)
	if target == nil {
		return fmt.Errorf("window %q not found", windowRef)
	}
	return mutationContextDo(mctx, func(sess *Session) error {
		return sess.movePaneToWindow(pane.ID, target.ID, placeInNewColumn)
	})
}
