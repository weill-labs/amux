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

// Messages the bootstrap reads but does not own must reach the normal message
// loop instead of being dropped.
func TestReadAttachBootstrapHandsBackTerminatingMessage(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		messages []*proto.Message
	}{
		{
			name: "during pane replay",
			messages: []*proto.Message{
				{Type: proto.MsgTypeLayout, Layout: singlePane20x3()},
				{Type: proto.MsgTypeCmdResult, CmdErr: "boom"},
			},
		},
		{
			name: "during correction window",
			messages: []*proto.Message{
				{Type: proto.MsgTypeLayout, Layout: singlePane20x3()},
				{Type: proto.MsgTypePaneOutput, PaneID: 1, PaneData: []byte("hi")},
				{Type: proto.MsgTypeCmdResult, CmdErr: "boom"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			serverConn, clientConn := net.Pipe()
			t.Cleanup(func() {
				_ = serverConn.Close()
				_ = clientConn.Close()
			})
			go func() {
				_ = writeProtoMessages(serverConn, tt.messages...)
			}()

			source := newAttachMessageSource(proto.NewReader(clientConn))
			if err := readAttachBootstrapFromSource(source, NewClientRenderer(20, 4)); err != nil {
				t.Fatalf("readAttachBootstrapFromSource: %v", err)
			}

			msg, timedOut, err := source.ReadMsgWithTimeout(5 * time.Second)
			if err != nil || timedOut {
				t.Fatalf("ReadMsgWithTimeout() after bootstrap = (%v, %v, %v), want handed-back message", msg, timedOut, err)
			}
			if msg.Type != proto.MsgTypeCmdResult || msg.CmdErr != "boom" {
				t.Fatalf("message after bootstrap = %+v, want the command result", msg)
			}
		})
	}
}

func TestAttachMessageSourceUnreadMsgOrder(t *testing.T) {
	t.Parallel()

	serverConn, clientConn := net.Pipe()
	t.Cleanup(func() {
		_ = serverConn.Close()
		_ = clientConn.Close()
	})
	go func() {
		_ = writeProtoMessages(serverConn, &proto.Message{Type: proto.MsgTypeExit})
	}()

	source := newAttachMessageSource(proto.NewReader(clientConn))
	source.UnreadMsg(nil)
	source.UnreadMsg(&proto.Message{Type: proto.MsgTypeBell})

	first, err := source.ReadMsg()
	if err != nil || first.Type != proto.MsgTypeBell {
		t.Fatalf("first ReadMsg() = (%+v, %v), want handed-back bell", first, err)
	}
	second, err := source.ReadMsg()
	if err != nil || second.Type != proto.MsgTypeExit {
		t.Fatalf("second ReadMsg() = (%+v, %v), want exit from the stream", second, err)
	}
}
