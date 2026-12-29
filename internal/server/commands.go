package server

import (
	"context"

	"github.com/weill-labs/amux/internal/proto"
	commandpkg "github.com/weill-labs/amux/internal/server/commands"
)

// CommandHandler processes a single CLI command.
type CommandHandler func(ctx *CommandContext)

// CommandContext provides all state a command handler needs.
type CommandContext struct {
	Context     context.Context
	CommandName string
	CC          *clientConn
	Srv         *Server
	Sess        *Session
	Args        []string
	ActorPaneID uint32
	auditErr    string
}

func (ctx *CommandContext) context() context.Context {
	if ctx != nil && ctx.Context != nil {
		return ctx.Context
	}
	if ctx != nil && ctx.CC != nil {
		return ctx.CC.context()
	}
	if ctx != nil && ctx.Sess != nil {
		return ctx.Sess.context()
	}
	return serverInternalContext()
}

func (ctx *CommandContext) send(msg *proto.Message) {
	if ctx.CC == nil || msg == nil {
		return
	}
	if err := ctx.CC.Send(msg); err != nil && ctx.CC.logger != nil {
		ctx.CC.logger.Warn("sending command response failed", "event", "command_response", "command", ctx.CommandName, "message_type", msg.Type, "error", err)
	}
}

func (ctx *CommandContext) reply(output string) {
	ctx.send(&proto.Message{Type: proto.MsgTypeCmdResult, CmdOutput: output})
}

func (ctx *CommandContext) replyErr(errMsg string) {
	ctx.auditErr = errMsg
	ctx.send(&proto.Message{Type: proto.MsgTypeCmdResult, CmdErr: errMsg})
}

func (ctx *CommandContext) replyCommandMutation(res commandpkg.Result) {
	for _, pane := range res.ClosePanes {
		ctx.Sess.closePaneAsync(pane)
	}
	if res.Err != nil {
		ctx.replyErr(res.Err.Error())
		return
	}
	for _, pane := range res.StartPanes {
		pane.Start()
	}
	if res.Bell {
		ctx.send(&proto.Message{Type: proto.MsgTypeBell})
	}
	if res.Output != "" {
		ctx.reply(res.Output)
	} else {
		ctx.send(&proto.Message{Type: proto.MsgTypeCmdResult})
	}
	if ctx.CC != nil && (res.SendExit || res.ShutdownServer) {
		// Flush the command reply before exiting or shutting down so one-shot
		// CLI callers do not observe EOF in place of the final CmdResult.
		_ = ctx.CC.Flush()
	}
	if res.SendExit {
		ctx.Sess.broadcast(&proto.Message{Type: proto.MsgTypeExit, Text: "session exited"})
	}
	if res.ShutdownServer {
		go ctx.Srv.Shutdown()
	}
}

type commandStreamSender struct {
	cc *clientConn
}

func (s commandStreamSender) Send(msg *proto.Message) error {
	return s.cc.Send(msg)
}

func (s commandStreamSender) Flush() error {
	if s.cc == nil {
		return nil
	}
	return s.cc.Flush()
}

func (ctx *CommandContext) applyCommandResult(res commandpkg.Result) {
	switch {
	case res.Mutate != nil:
		ctx.replyCommandMutation(ctx.Sess.enqueueCommandMutationContext(ctx.context(), func(mctx *MutationContext) commandpkg.Result {
			result := res.Mutate()
			mctx.syncFromSession()
			return result
		}))
	case res.Stream != nil:
		if err := res.Stream(commandStreamSender{cc: ctx.CC}); err != nil {
			ctx.replyErr(err.Error())
		}
	case res.Message != nil:
		ctx.send(res.Message)
	default:
		ctx.replyCommandMutation(res)
	}
}

// commandRegistry maps command names to their handlers, following
// tmux's pattern of one entry per command.
var commandRegistry = map[string]CommandHandler{
	"list":                cmdList,
	"split":               cmdSplit,
	"focus":               cmdFocus,
	"rename":              cmdRename,
	"capture":             cmdCapture,
	"debug-frames":        cmdDebugFrames,
	"debug-scrollback":    cmdDebugScrollback,
	"spawn":               cmdSpawn,
	"zoom":                cmdZoom,
	"reset":               cmdReset,
	"respawn":             cmdRespawn,
	"kill":                cmdKill,
	"undo":                cmdUndo,
	"send-keys":           cmdSendKeys,
	"broadcast":           cmdBroadcast,
	"status":              cmdStatus,
	"new-window":          cmdNewWindow,
	"close-window":        cmdCloseWindow,
	"list-windows":        cmdListWindows,
	"list-clients":        cmdListClients,
	"connection-log":      cmdConnectionLog,
	"pane-log":            cmdPaneLog,
	"select-window":       cmdSelectWindow,
	"move-pane-to-window": cmdMovePaneToWindow,
	"next-window":         cmdNextWindow,
	"prev-window":         cmdPrevWindow,
	"last-window":         cmdLastWindow,
	"rename-window":       cmdRenameWindow,
	"reorder-window":      cmdReorderWindow,
	"resize-border":       cmdResizeBorder,
	"resize-active":       cmdResizeActive,
	"resize-pane":         cmdResizePane,
	"equalize":            cmdEqualize,
	"resize-window":       cmdResizeWindow,
	"swap":                cmdSwap,
	"swap-tree":           cmdSwapTree,
	"move":                cmdMove,
	"move-up":             cmdMoveUp,
	"move-down":           cmdMoveDown,
	"move-to":             cmdMoveTo,
	"drop-pane":           cmdDropPane,
	"rotate":              cmdRotate,
	"copy-mode":           cmdCopyMode,
	"cursor":              cmdCursor,
	"meta":                cmdMeta,
	"wait":                cmdWait,
	"_layout-json":        cmdLayoutJSON,
	"events":              cmdEvents,
	"reload-server":       cmdReloadServer,
	"kill-server":         cmdStopServer,
	"set-lead":            cmdSetLead,
	"unset-lead":          cmdUnsetLead,
	"toggle-lead":         cmdToggleLead,
}
