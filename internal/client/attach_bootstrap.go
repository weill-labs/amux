package client

import (
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/weill-labs/amux/internal/config"
	"github.com/weill-labs/amux/internal/proto"
)

var errAttachProtocol = errors.New("attach protocol error")

type attachTimedReader interface {
	ReadMsg() (*proto.Message, error)
	ReadMsgWithTimeout(time.Duration) (*proto.Message, bool, error)
	// UnreadMsg hands a message back so the next read returns it again.
	UnreadMsg(*proto.Message)
}

type attachReadResult struct {
	msg *proto.Message
	err error
}

// attachMessageSource reads server messages for the attach bootstrap and the
// message loop that follows it. Untimed reads go straight to the proto reader
// until the first timed read; from then on a single-reader pump owns the
// stream. Timed reads never use conn read deadlines: a deadline that fires
// mid-frame discards the bytes already consumed and leaves the stream
// positioned inside a frame, which desyncs every later read.
type attachMessageSource struct {
	reader  *proto.Reader
	pump    *attachMessagePump
	pending []*proto.Message
}

type attachMessagePump struct {
	results chan attachReadResult
}

func newAttachMessageSource(reader *proto.Reader) *attachMessageSource {
	return &attachMessageSource{reader: reader}
}

func (s *attachMessageSource) pumpReader() *attachMessagePump {
	if s.pump == nil {
		s.pump = newAttachMessagePump(s.reader)
	}
	return s.pump
}

func newAttachMessagePump(reader *proto.Reader) *attachMessagePump {
	pump := &attachMessagePump{
		// Every attach reads through the pump, so keep read-ahead to a single
		// decoded message: bootstrap pane-history messages are large and the
		// render loop already buffers downstream.
		results: make(chan attachReadResult, 1),
	}
	go func() {
		defer close(pump.results)
		for {
			msg, err := reader.ReadMsg()
			pump.results <- attachReadResult{msg: msg, err: err}
			if err != nil {
				return
			}
		}
	}()
	return pump
}

func (p *attachMessagePump) ReadMsg() (*proto.Message, error) {
	result, ok := <-p.results
	if !ok {
		return nil, io.EOF
	}
	return result.msg, result.err
}

func (p *attachMessagePump) ReadMsgWithTimeout(timeout time.Duration) (*proto.Message, bool, error) {
	if timeout <= 0 {
		return nil, true, nil
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case result, ok := <-p.results:
		if !ok {
			return nil, false, io.EOF
		}
		return result.msg, false, result.err
	case <-timer.C:
		return nil, true, nil
	}
}

// UnreadMsg queues a message the bootstrap read but does not own (anything
// other than layout and pane replay) so the normal message loop still sees it.
func (s *attachMessageSource) UnreadMsg(msg *proto.Message) {
	if msg == nil {
		return
	}
	s.pending = append(s.pending, msg)
}

func (s *attachMessageSource) takePending() *proto.Message {
	if len(s.pending) == 0 {
		return nil
	}
	msg := s.pending[0]
	s.pending = s.pending[1:]
	return msg
}

func (s *attachMessageSource) ReadMsg() (*proto.Message, error) {
	if msg := s.takePending(); msg != nil {
		return msg, nil
	}
	if s.pump != nil {
		return s.pump.ReadMsg()
	}
	return s.reader.ReadMsg()
}

func (s *attachMessageSource) ReadMsgWithTimeout(timeout time.Duration) (*proto.Message, bool, error) {
	if msg := s.takePending(); msg != nil {
		return msg, false, nil
	}
	return s.pumpReader().ReadMsgWithTimeout(timeout)
}

func readMsgWithTimeout(reader attachTimedReader, timeout time.Duration) (*proto.Message, bool, error) {
	return reader.ReadMsgWithTimeout(timeout)
}

func readMsgBeforeDeadline(reader attachTimedReader, deadline time.Time) (*proto.Message, bool, error) {
	return readMsgWithTimeout(reader, time.Until(deadline))
}

type attachBootstrapMessage struct {
	msg *proto.Message
}

func newAttachBootstrapMessage(msg *proto.Message) (attachBootstrapMessage, bool) {
	switch msg.Type {
	case proto.MsgTypePaneHistory:
		return attachBootstrapMessage{msg: msg}, true
	case proto.MsgTypePaneOutput:
		return attachBootstrapMessage{msg: msg}, true
	default:
		return attachBootstrapMessage{}, false
	}
}

func attachBootstrapPaneCount(layout *proto.LayoutSnapshot) int {
	if layout == nil {
		return 0
	}
	if len(layout.Windows) == 0 {
		return len(layout.Panes)
	}
	count := 0
	for _, ws := range layout.Windows {
		count += len(ws.Panes)
	}
	return count
}

func releaseAttachBootstrapMessage(msg *proto.Message) {
	if msg == nil {
		return
	}
	msg.History = nil
	msg.StyledHistory = nil
	msg.PaneData = nil
	msg.Layout = nil
}

func applyAttachBootstrapReplayMessage(cr *ClientRenderer, msg attachBootstrapMessage) int {
	defer releaseAttachBootstrapMessage(msg.msg)
	switch msg.msg.Type {
	case proto.MsgTypePaneHistory:
		cr.AppendPaneHistoryMessage(msg.msg.PaneID, msg.msg.History, msg.msg.StyledHistory)
		return 0
	case proto.MsgTypePaneOutput:
		cr.HandlePaneOutput(msg.msg.PaneID, msg.msg.PaneData)
		return 1
	default:
		return 0
	}
}

func readImmediateAttachCorrectionFromSource(reader attachTimedReader, cr *ClientRenderer, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		msg, timedOut, err := readMsgBeforeDeadline(reader, deadline)
		if timedOut {
			return nil
		}
		if err != nil {
			return err
		}
		if msg.Type == proto.MsgTypeLayout {
			cr.HandleLayout(msg.Layout)
			deadline = time.Now().Add(timeout)
			continue
		}
		bufferedMsg, ok := newAttachBootstrapMessage(msg)
		if !ok {
			// Other message types (bell, copy-mode, command results, capture
			// requests, etc.) end the correction window without failing
			// attach. Hand the message back so the normal message loop
			// handles it instead of dropping it.
			reader.UnreadMsg(msg)
			return nil
		}
		applyAttachBootstrapMessage(cr, bufferedMsg)
	}
}

func applyAttachBootstrapMessage(cr *ClientRenderer, msg attachBootstrapMessage) int {
	defer releaseAttachBootstrapMessage(msg.msg)
	switch msg.msg.Type {
	case proto.MsgTypePaneHistory:
		cr.HandlePaneHistoryMessage(msg.msg.PaneID, msg.msg.History, msg.msg.StyledHistory)
		return 0
	case proto.MsgTypePaneOutput:
		cr.HandlePaneOutput(msg.msg.PaneID, msg.msg.PaneData)
		return 1
	default:
		return 0
	}
}

func readAttachBootstrapPaneReplays(reader *proto.Reader, cr *ClientRenderer, remainingOutputs int, timeout time.Duration) (int, error) {
	return readAttachBootstrapPaneReplaysFromSource(newAttachMessageSource(reader), cr, remainingOutputs, timeout)
}

func readAttachBootstrapPaneReplaysFromSource(reader attachTimedReader, cr *ClientRenderer, remainingOutputs int, timeout time.Duration) (int, error) {
	if remainingOutputs <= 0 {
		return 0, nil
	}
	deadline := time.Now().Add(timeout)
	for remainingOutputs > 0 {
		msg, timedOut, err := readMsgBeforeDeadline(reader, deadline)
		if timedOut {
			return remainingOutputs, nil
		}
		if err != nil {
			return remainingOutputs, err
		}
		if msg.Type == proto.MsgTypeLayout {
			cr.HandleLayout(msg.Layout)
			continue
		}
		bufferedMsg, ok := newAttachBootstrapMessage(msg)
		if !ok {
			// Other message types during pane replay should not fail attach.
			// Exit bootstrap early and hand the message back so the normal
			// loop handles it along with any later state.
			reader.UnreadMsg(msg)
			return remainingOutputs, nil
		}
		remainingOutputs -= applyAttachBootstrapReplayMessage(cr, bufferedMsg)
	}
	return 0, nil
}

func readAttachBootstrap(reader *proto.Reader, cr *ClientRenderer) error {
	return readAttachBootstrapFromSource(newAttachMessageSource(reader), cr)
}

func readAttachBootstrapFromSource(reader attachTimedReader, cr *ClientRenderer) error {
	var layout *proto.LayoutSnapshot
	var buffered []attachBootstrapMessage

	for layout == nil {
		msg, err := reader.ReadMsg()
		if err != nil {
			return err
		}
		switch msg.Type {
		case proto.MsgTypeLayout:
			layout = msg.Layout
		default:
			bufferedMsg, ok := newAttachBootstrapMessage(msg)
			if !ok {
				return fmt.Errorf("%w: unexpected attach bootstrap message type %d before layout", errAttachProtocol, msg.Type)
			}
			buffered = append(buffered, bufferedMsg)
		}
	}

	cr.HandleLayout(layout)

	remainingOutputs := attachBootstrapPaneCount(layout)
	for _, msg := range buffered {
		remainingOutputs -= applyAttachBootstrapReplayMessage(cr, msg)
	}

	remainingOutputs, err := readAttachBootstrapPaneReplaysFromSource(reader, cr, remainingOutputs, config.BootstrapPaneReplayWait)
	if err != nil {
		return err
	}
	if remainingOutputs > 0 {
		// A stuck pane replay should not keep the whole terminal black forever.
		// Any late pane-output or layout messages are still applied by the
		// normal message loop after the initial frame is rendered.
		return nil
	}

	return readImmediateAttachCorrectionFromSource(reader, cr, config.BootstrapCorrectionWindow)
}
