package client

import (
	"bytes"
	"net"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/proto"
)

// A timed read that expires while a frame is only partially on the wire must
// not consume and drop that partial frame: the next read has to return the
// whole message.
func TestAttachMessageSourceTimedReadKeepsPartialFrame(t *testing.T) {
	t.Parallel()

	serverConn, clientConn := net.Pipe()
	t.Cleanup(func() {
		_ = serverConn.Close()
		_ = clientConn.Close()
	})

	var frame bytes.Buffer
	if err := proto.NewWriter(&frame).WriteMsg(&proto.Message{
		Type:     proto.MsgTypePaneOutput,
		PaneID:   7,
		PaneData: []byte("split across the bootstrap deadline"),
	}); err != nil {
		t.Fatalf("encode frame: %v", err)
	}
	encoded := frame.Bytes()
	half := len(encoded) / 2

	source := newAttachMessageSource(proto.NewReader(clientConn))

	firstHalfWritten := make(chan error, 1)
	go func() {
		_, err := serverConn.Write(encoded[:half])
		firstHalfWritten <- err
	}()

	msg, timedOut, err := source.ReadMsgWithTimeout(50 * time.Millisecond)
	if err != nil || !timedOut || msg != nil {
		t.Fatalf("ReadMsgWithTimeout() = (%v, %v, %v), want timeout", msg, timedOut, err)
	}
	if err := <-firstHalfWritten; err != nil {
		t.Fatalf("write first half: %v", err)
	}

	go func() {
		_, _ = serverConn.Write(encoded[half:])
	}()

	msg, err = source.ReadMsg()
	if err != nil {
		t.Fatalf("ReadMsg() after mid-frame timeout: %v", err)
	}
	if msg.Type != proto.MsgTypePaneOutput || msg.PaneID != 7 || string(msg.PaneData) != "split across the bootstrap deadline" {
		t.Fatalf("ReadMsg() after mid-frame timeout = %+v, want the split pane-output message", msg)
	}
}
