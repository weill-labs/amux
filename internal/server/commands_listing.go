package server

import (
	"os"

	listingcmd "github.com/weill-labs/amux/internal/server/commands/listing"
)

func (ctx *CommandContext) HomeDir() string {
	home, _ := os.UserHomeDir()
	return home
}

func (ctx *CommandContext) BuildVersion() string {
	return BuildVersion
}

func (ctx *CommandContext) QueryPaneList() ([]listingcmd.PaneEntry, error) {
	return ctx.Sess.queryPaneListContext(ctx.context())
}

func (ctx *CommandContext) QuerySessionStatus() (listingcmd.SessionStatus, error) {
	return ctx.Sess.querySessionStatusContext(ctx.context())
}

func (ctx *CommandContext) QueryWindowList() ([]listingcmd.WindowEntry, error) {
	return ctx.Sess.queryWindowListContext(ctx.context())
}

func (ctx *CommandContext) QueryClientList() ([]listingcmd.ClientEntry, error) {
	return ctx.Sess.queryClientListContext(ctx.context())
}

func (ctx *CommandContext) QueryConnectionLog() ([]listingcmd.ConnectionLogEntry, error) {
	return ctx.Sess.queryConnectionLogContext(ctx.context())
}

func (ctx *CommandContext) QueryPaneLog() ([]listingcmd.PaneLogEntry, error) {
	return ctx.Sess.queryPaneLogContext(ctx.context())
}
