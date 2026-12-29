package server

import (
	"fmt"

	"github.com/weill-labs/amux/internal/proto"
	commandpkg "github.com/weill-labs/amux/internal/server/commands"
)

// StopServerForceFlag lets `amux kill-server` stop a session that still has
// clients attached.
const StopServerForceFlag = "--force"

// parseStopServerArgs reads `kill-server [--force]`.
func parseStopServerArgs(args []string) (force bool, err error) {
	for _, arg := range args {
		if arg != StopServerForceFlag {
			return false, fmt.Errorf("kill-server: unknown argument %q (usage: kill-server [%s])", arg, StopServerForceFlag)
		}
		force = true
	}
	return force, nil
}

// stopServerSummary is what `amux kill-server` prints once it has stopped
// a session.
func stopServerSummary(session string, panes, clients int) string {
	out := fmt.Sprintf("Stopped session %q: closed %d %s", session, panes, plural(panes, "pane", "panes"))
	if clients > 0 {
		out += fmt.Sprintf(", detached %d %s", clients, plural(clients, "client", "clients"))
	}
	return out + "\n"
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// cmdStopServer stops the server for good, as `amux kill-server` asks. It
// refuses while clients are attached unless given --force, replies with
// what it stops, tells attached clients the session is gone, and then shuts
// down through Stop, which leaves no crash checkpoint: the next start is a
// fresh session, not a recovery.
func cmdStopServer(ctx *CommandContext) {
	force, err := parseStopServerArgs(ctx.Args)
	if err != nil {
		ctx.applyCommandResult(commandpkg.Result{Err: err})
		return
	}
	status, err := ctx.Sess.querySessionStatusContext(ctx.context())
	if err != nil {
		ctx.applyCommandResult(commandpkg.Result{Err: err})
		return
	}
	clients, err := ctx.Sess.queryClientListContext(ctx.context())
	if err != nil {
		ctx.applyCommandResult(commandpkg.Result{Err: err})
		return
	}
	if len(clients) > 0 && !force {
		ctx.applyCommandResult(commandpkg.Result{Err: fmt.Errorf(
			"%d %s attached to session %q; detach %s or use kill-server %s",
			len(clients), plural(len(clients), "client is", "clients are"), ctx.Sess.Name,
			plural(len(clients), "it", "them"), StopServerForceFlag,
		)})
		return
	}
	summary := stopServerSummary(ctx.Sess.Name, status.total, len(clients))
	ctx.applyCommandResult(commandpkg.Result{
		Stream: func(sender commandpkg.StreamSender) error {
			if err := sender.Send(&proto.Message{Type: proto.MsgTypeCmdResult, CmdOutput: summary}); err != nil {
				return err
			}
			if err := sender.Flush(); err != nil {
				return err
			}
			ctx.Sess.broadcast(&proto.Message{Type: proto.MsgTypeExit, Text: "server stopped by amux kill-server"})
			go ctx.Srv.Stop()
			return nil
		},
	})
}
