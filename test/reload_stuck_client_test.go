package test

import (
	"net"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/proto"
	"github.com/weill-labs/amux/internal/server"
)

// A hot reload that has to drop a client which stopped reading must not cost
// the other clients their session: they reattach to the new server.
func TestHealthyClientsSurviveReloadThatDropsStuckClient(t *testing.T) {
	t.Parallel()

	h := newServerHarnessPersistent(t)
	healthy := []*ptyClientHarness{newPTYClientHarness(t, h), newPTYClientHarness(t, h)}

	stuck, err := net.Dial("unix", server.SocketPath(h.session))
	if err != nil {
		t.Fatalf("dial server: %v", err)
	}
	defer stuck.Close()
	attach := &proto.Message{Type: proto.MsgTypeAttach, Session: h.session, Cols: 80, Rows: 24}
	if err := proto.NewWriter(stuck).WriteMsg(attach); err != nil {
		t.Fatalf("attach stuck client: %v", err)
	}
	// More output than the socket buffers hold, so the server's write to the
	// stuck client is blocked by the time the last line is on screen.
	h.sendKeys("pane-1", "seq 1 200000; echo FLOOD-$((40+2))", "Enter")
	for _, client := range healthy {
		if !client.waitForScreenText("FLOOD-42", 20*time.Second) {
			t.Fatalf("client did not show the end of the flood:\n%s", client.screen(80, 24))
		}
	}

	h.runCmd("reload-server")
	waitForServerLog(t, h.logPath, `"msg":"dropped unresponsive client during hot reload"`, 10*time.Second)
	waitForServerLog(t, h.logPath, `"msg":"checkpoint restored"`, 10*time.Second)

	h.sendKeys("pane-1", "echo RELOADED-$((40+2))", "Enter")
	for i, client := range healthy {
		if !client.waitForScreenText("RELOADED-42", 10*time.Second) {
			t.Errorf("healthy client %d is not attached to the new server:\n%s", i+1, client.screen(80, 24))
		}
	}
}
