package commands

import (
	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
)

// Result is what a command produced: the reply for its caller, and the session
// changes the event loop applies and broadcasts.
type Result struct {
	Output          string
	Err             error
	Bell            bool
	BroadcastLayout bool
	PaneHistories   []PaneHistoryUpdate
	PaneRenders     []PaneRender
	StartPanes      []*mux.Pane
	ClosePanes      []*mux.Pane
	SendExit        bool
	ShutdownServer  bool // handled by caller goroutine, not event loop
	Message         *proto.Message
	Mutate          func() Result
	Stream          func(StreamSender) error
}

type PaneHistoryUpdate struct {
	PaneID         uint32
	History        []proto.StyledLine
	HistoryVersion uint64
	HistoryCache   *proto.PaneHistoryPayloadCache
}

type PaneRender struct {
	PaneID uint32
	Data   []byte
}

type StreamSender interface {
	Send(*proto.Message) error
	Flush() error
}
