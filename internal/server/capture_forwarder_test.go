package server

import (
	"testing"

	"github.com/weill-labs/amux/internal/proto"
)

func TestCaptureForwarderRoutesOnlyMatchingResponses(t *testing.T) {
	t.Parallel()

	sentTo := &clientConn{}
	otherClient := &clientConn{}

	tests := []struct {
		name string
		// cancelStale enqueues and cancels request 1 before the live request 2,
		// modelling a request that timed out on the server.
		cancelStale bool
		from        *clientConn
		response    *proto.Message
		wantRoute   bool
	}{
		{
			name:        "late reply to cancelled request is dropped",
			cancelStale: true,
			from:        sentTo,
			response:    &proto.Message{Type: proto.MsgTypeCaptureResponse, CmdOutput: "stale", CaptureRequestID: 1},
		},
		{
			name:     "reply from another client is dropped",
			from:     otherClient,
			response: &proto.Message{Type: proto.MsgTypeCaptureResponse, CmdOutput: "other", CaptureRequestID: 2},
		},
		{
			name:     "legacy reply without id from another client is dropped",
			from:     otherClient,
			response: &proto.Message{Type: proto.MsgTypeCaptureResponse, CmdOutput: "other"},
		},
		{
			name:        "reply echoing current id is delivered",
			cancelStale: true,
			from:        sentTo,
			response:    &proto.Message{Type: proto.MsgTypeCaptureResponse, CmdOutput: "fresh", CaptureRequestID: 2},
			wantRoute:   true,
		},
		{
			name:      "legacy reply without id from same client is delivered",
			from:      sentTo,
			response:  &proto.Message{Type: proto.MsgTypeCaptureResponse, CmdOutput: "legacy"},
			wantRoute: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			f := newCaptureForwarder()
			send := func(*captureRequest) {}

			if tt.cancelStale {
				stale := &captureRequest{id: 1, client: sentTo, reply: make(chan *proto.Message, 1)}
				f.enqueue(stale, send)
				f.cancel(stale.id, send)
			}
			live := &captureRequest{id: 2, client: sentTo, reply: make(chan *proto.Message, 1)}
			queued := &captureRequest{id: 3, client: sentTo, reply: make(chan *proto.Message, 1)}
			f.enqueue(live, send)
			f.enqueue(queued, send)

			f.routeResponse(tt.from, tt.response, send)

			var got *proto.Message
			select {
			case got = <-live.reply:
			default:
			}
			wantReply, wantCurrent := (*proto.Message)(nil), live.id
			if tt.wantRoute {
				wantReply, wantCurrent = tt.response, queued.id
			}
			if got != wantReply {
				t.Fatalf("live request reply = %#v, want %#v", got, wantReply)
			}
			if state := f.snapshot(); state.currentID != wantCurrent {
				t.Fatalf("current request = %d, want %d", state.currentID, wantCurrent)
			}
		})
	}
}

func TestCaptureRequestMessageCarriesRequestID(t *testing.T) {
	t.Parallel()

	req := &captureRequest{id: 7, args: []string{"--format", "json"}}
	msg := (&Session{}).captureRequestMessage(req)
	if msg.CaptureRequestID != 7 {
		t.Fatalf("CaptureRequestID = %d, want 7", msg.CaptureRequestID)
	}
}
