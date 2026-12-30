package server

import (
	"context"

	"github.com/weill-labs/amux/internal/proto"
	commandpkg "github.com/weill-labs/amux/internal/server/commands"
	capturecmd "github.com/weill-labs/amux/internal/server/commands/capture"
	eventscmd "github.com/weill-labs/amux/internal/server/commands/events"
	inputcmd "github.com/weill-labs/amux/internal/server/commands/input"
	layoutcmd "github.com/weill-labs/amux/internal/server/commands/layout"
	treecmd "github.com/weill-labs/amux/internal/server/commands/layout/tree"
	listingcmd "github.com/weill-labs/amux/internal/server/commands/listing"
	metacmd "github.com/weill-labs/amux/internal/server/commands/meta"
	waitcmd "github.com/weill-labs/amux/internal/server/commands/wait"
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

// command and actorCommand adapt a parsed command from the commands/* packages,
// whose Context interfaces *CommandContext implements, to a CommandHandler.
func command[C any](run func(C, []string) commandpkg.Result) CommandHandler {
	return func(ctx *CommandContext) { ctx.applyCommandResult(run(any(ctx).(C), ctx.Args)) }
}

func actorCommand[C any](run func(C, uint32, []string) commandpkg.Result) CommandHandler {
	return func(ctx *CommandContext) { ctx.applyCommandResult(run(any(ctx).(C), ctx.ActorPaneID, ctx.Args)) }
}

// Checks at compile time what the adapters assert at run time.
var _ interface {
	capturecmd.Context
	eventscmd.Context
	inputcmd.Context
	layoutcmd.Context
	listingcmd.Context
	metacmd.Context
	treecmd.Context
	waitcmd.Context
} = (*CommandContext)(nil)

// commandRegistry maps command names to their handlers, following
// tmux's pattern of one entry per command.
var commandRegistry = map[string]CommandHandler{
	"list":                command(listingcmd.List),
	"split":               actorCommand(layoutcmd.Split),
	"focus":               actorCommand(layoutcmd.Focus),
	"rename":              actorCommand(layoutcmd.Rename),
	"capture":             cmdCapture,
	"debug-frames":        cmdDebugFrames,
	"debug-scrollback":    cmdDebugScrollback,
	"spawn":               actorCommand(layoutcmd.Spawn),
	"zoom":                actorCommand(layoutcmd.Zoom),
	"reset":               actorCommand(layoutcmd.Reset),
	"respawn":             cmdRespawn,
	"kill":                actorCommand(layoutcmd.Kill),
	"undo":                command(layoutcmd.Undo),
	"send-keys":           actorCommand(inputcmd.SendKeys),
	"broadcast":           actorCommand(inputcmd.Broadcast),
	"status":              command(listingcmd.Status),
	"new-window":          command(layoutcmd.NewWindow),
	"close-window":        command(layoutcmd.CloseWindow),
	"list-windows":        command(listingcmd.ListWindows),
	"list-clients":        command(listingcmd.ListClients),
	"connection-log":      command(listingcmd.ConnectionLog),
	"pane-log":            command(listingcmd.PaneLog),
	"select-window":       command(layoutcmd.SelectWindow),
	"move-pane-to-window": cmdMovePaneToWindow,
	"next-window":         command(layoutcmd.NextWindow),
	"prev-window":         command(layoutcmd.PrevWindow),
	"last-window":         cmdLastWindow,
	"rename-window":       command(layoutcmd.RenameWindow),
	"reorder-window":      command(layoutcmd.ReorderWindow),
	"resize-border":       command(layoutcmd.ResizeBorder),
	"resize-active":       command(layoutcmd.ResizeActive),
	"resize-pane":         actorCommand(layoutcmd.ResizePane),
	"equalize":            command(layoutcmd.Equalize),
	"resize-window":       command(layoutcmd.ResizeWindow),
	"swap":                actorCommand(treecmd.Swap),
	"swap-tree":           actorCommand(treecmd.SwapTree),
	"move":                actorCommand(treecmd.Move),
	"move-up":             actorCommand(treecmd.MoveUp),
	"move-down":           actorCommand(treecmd.MoveDown),
	"move-to":             actorCommand(treecmd.MoveTo),
	"move-to-window":      cmdMoveToWindow,
	"drop-pane":           cmdDropPane,
	"rotate":              command(treecmd.Rotate),
	"copy-mode":           actorCommand(layoutcmd.CopyMode),
	"cursor":              command(waitcmd.Cursor),
	"meta":                command(metacmd.Meta),
	"wait":                actorCommand(waitcmd.Wait),
	"_layout-json":        command(waitcmd.LayoutJSON),
	"events":              command(eventscmd.Events),
	"reload-server":       cmdReloadServer,
	"kill-server":         cmdStopServer,
	"set-lead":            actorCommand(layoutcmd.SetLead),
	"unset-lead":          actorCommand(layoutcmd.UnsetLead),
	"toggle-lead":         actorCommand(layoutcmd.ToggleLead),
}
