package server

import (
	caputil "github.com/weill-labs/amux/internal/capture"
	"github.com/weill-labs/amux/internal/proto"
	commandpkg "github.com/weill-labs/amux/internal/server/commands"
	capturecmd "github.com/weill-labs/amux/internal/server/commands/capture"
)

type captureCommandContext struct {
	*CommandContext
}

func (ctx captureCommandContext) CaptureHistory(args []string) *proto.Message {
	return ctx.Sess.captureHistory(ctx.ActorPaneID, args)
}

func (ctx captureCommandContext) CapturePaneWithFallback(args []string) *proto.Message {
	return ctx.Sess.capturePaneWithFallback(ctx.ActorPaneID, args)
}

func (ctx captureCommandContext) ForwardCapture(args []string) *proto.Message {
	return ctx.Sess.forwardCaptureForActor(ctx.ActorPaneID, args)
}

func captureLocally(ctx *CommandContext, args []string) *proto.Message {
	req := caputil.ParseArgs(args)
	if req.PaneRef == "" {
		return captureFullSessionLocally(ctx, args)
	}
	return captureSinglePaneLocally(ctx, req)
}

func captureSinglePaneLocally(ctx *CommandContext, req caputil.Request) *proto.Message {
	if err := caputil.ValidateScreenRequest(req); err != nil {
		return &proto.Message{Type: proto.MsgTypeCmdResult, CmdErr: err.Error()}
	}
	if req.ColorMap {
		return &proto.Message{Type: proto.MsgTypeCmdResult, CmdErr: "--colors is only supported for full screen capture"}
	}

	target, err := ctx.Sess.resolveCapturePaneTargetForActor(ctx.ActorPaneID, req.PaneRef)
	if err != nil {
		return &proto.Message{Type: proto.MsgTypeCmdResult, CmdErr: err.Error()}
	}
	return ctx.Sess.capturePaneDirect(caputil.ArgsForRequest(req), target)
}

func shouldCaptureLocally(req caputil.Request) bool {
	if req.ClientMode || req.DisplayMode {
		return false
	}
	if req.PaneRef == "" {
		return !req.HistoryMode || req.FormatJSON
	}
	return !req.HistoryMode
}

func cmdCapture(ctx *CommandContext) {
	req := caputil.ParseArgs(ctx.Args)
	if shouldCaptureLocally(req) {
		ctx.applyCommandResult(commandpkg.Result{Message: captureLocally(ctx, ctx.Args)})
		return
	}
	ctx.applyCommandResult(capturecmd.Capture(captureCommandContext{ctx}, ctx.Args))
}
