package server

import (
	"net"
	"testing"

	"github.com/weill-labs/amux/internal/auditlog"
	"github.com/weill-labs/amux/internal/proto"
)

func TestCommandContextSendNilClientIsNoOp(t *testing.T) {
	t.Parallel()

	ctx := &CommandContext{CommandName: "status"}
	ctx.send(&proto.Message{Type: proto.MsgTypeCmdResult, CmdOutput: "ok\n"})
}

func TestCommandContextSendLogsWhenWriteFails(t *testing.T) {
	t.Parallel()

	serverConn, peerConn := net.Pipe()
	defer func() { _ = peerConn.Close() }()
	defer func() { _ = serverConn.Close() }()

	cc := newClientConn(serverConn)
	cc.logger = auditlog.Discard()
	cc.Close()

	ctx := &CommandContext{
		CC:          cc,
		CommandName: "status",
	}
	ctx.send(&proto.Message{Type: proto.MsgTypeCmdResult, CmdOutput: "ok\n"})
}
