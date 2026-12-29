package server

import (
	"fmt"
	"net"

	commandpkg "github.com/weill-labs/amux/internal/server/commands"

	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
)

// Helpers used only by tests; production code does not call them.

type clientWriterBootstrappingQuery struct {
	reply chan bool
}

func (c clientWriterBootstrappingQuery) handle(state *clientWriterState, _ net.Conn, _ *proto.Writer) bool {
	c.reply <- state.bootstrapping
	return state.closed
}

func (w *clientWriter) isBootstrapping() bool {
	if w == nil {
		return false
	}
	reply := make(chan bool, 1)
	if !w.enqueue(clientWriterBootstrappingQuery{reply: reply}) {
		return false
	}
	return waitClientWriterBool(w.done, reply, false)
}

func waitClientWriterBool(done <-chan struct{}, reply <-chan bool, fallback bool) bool {
	select {
	case value := <-reply:
		return value
	default:
	}
	select {
	case value := <-reply:
		return value
	case <-done:
		select {
		case value := <-reply:
			return value
		default:
			return fallback
		}
	}
}

type captureForwarderState struct {
	currentID  uint64
	queuedIDs  []uint64
	hasCurrent bool
	queueLen   int
}

func (f *captureForwarder) snapshot() captureForwarderState {
	state := captureForwarderState{hasCurrent: f.current != nil, queueLen: len(f.queue)}
	if f.current != nil {
		state.currentID = f.current.id
	}
	if len(f.queue) > 0 {
		state.queuedIDs = make([]uint64, 0, len(f.queue))
		for _, req := range f.queue {
			state.queuedIDs = append(state.queuedIDs, req.id)
		}
	}
	return state
}

func (s *Session) notifyClipboardWaiters(gen uint64, payload string) {
	s.ensureWaiters().clipboardWaiters.notify(gen, payload)
}

func chunkPaneHistoryMessages(paneID uint32, history []proto.StyledLine, maxChunkSize int, binaryPaneHistory bool) ([]*proto.Message, error) {
	if len(history) == 0 {
		return nil, nil
	}
	if maxChunkSize <= 0 {
		return nil, fmt.Errorf("invalid pane history chunk size: %d", maxChunkSize)
	}

	messages := make([]*proto.Message, 0, 1)
	for start := 0; start < len(history); {
		end, err := findPaneHistoryChunkEnd(paneID, history, start, maxChunkSize, proto.MaxPaneHistoryCells, binaryPaneHistory)
		if err != nil {
			return nil, err
		}
		messages = append(messages, newPaneHistoryMessage(paneID, history[start:end]))
		start = end
	}
	return messages, nil
}

func (r *inputRouter) activeInputPaneForWrite(sess *Session, cc *clientConn) *mux.Pane {
	pane := r.targetPane()
	if pane == nil {
		return nil
	}
	sizeClient := sess.currentSizeClient()
	if sizeClient == nil || sizeClient == cc {
		return pane
	}

	pane, err := enqueueSessionQueryOnState(sess.context(), sess, func(sess *Session) (*mux.Pane, error) {
		return sess.ensureInputRouter().activeInputPaneForWriteOnActor(sess, cc), nil
	})
	if err != nil {
		return nil
	}
	return pane
}

func (s *Session) activeInputPaneForWrite(cc *clientConn) *mux.Pane {
	return s.ensureInputRouter().activeInputPaneForWrite(s, cc)
}

func (cc *clientConn) activeInputPaneForWrite(sess *Session) *mux.Pane {
	return sess.activeInputPaneForWrite(cc)
}

// insertPreparedPaneIntoActiveWindow registers a pre-created pane in the
// session and inserts it into the active window layout.
func (s *Session) insertPreparedPaneIntoActiveWindow(pane *mux.Pane, dir mux.SplitDir, rootLevel, keepFocus bool) error {
	w := s.activeWindow()
	if w == nil {
		return fmt.Errorf("no window")
	}

	s.Panes = append(s.Panes, pane)
	s.logPaneCreate(pane, "remote")
	opts := mux.SplitOptions{KeepFocus: keepFocus || w.ZoomedPaneID != 0}
	var err error
	if rootLevel {
		_, err = w.SplitRootWithOptions(dir, pane, opts)
	} else {
		_, err = w.SplitWithOptions(dir, pane, opts)
	}
	if err != nil {
		s.removePane(pane.ID)
		return err
	}
	return nil
}

func (m *clientManager) clientCount() int {
	return len(m.clients)
}

func (m *clientManager) firstClient() *clientConn {
	if len(m.clients) == 0 {
		return nil
	}
	return m.clients[0]
}

func (ctx *MutationContext) ensureInitialWindowLocked(srv *Server, cols, rows int, preferred *clientConn) (ensureInitialWindowResult, error) {
	return mutationContextCall(ctx, func(sess *Session) (ensureInitialWindowResult, error) {
		return sess.ensureInitialWindowLocked(srv, cols, rows, preferred)
	})
}

func (ctx *MutationContext) insertPreparedPaneIntoActiveWindow(pane *mux.Pane, dir mux.SplitDir, rootLevel, keepFocus bool) error {
	return mutationContextDo(ctx, func(sess *Session) error {
		return sess.insertPreparedPaneIntoActiveWindow(pane, dir, rootLevel, keepFocus)
	})
}

func (ctx *MutationContext) finalizePaneRemoval(paneID uint32) paneRemovalResult {
	result, _ := mutationContextCall(ctx, func(sess *Session) (paneRemovalResult, error) {
		return sess.finalizePaneRemoval(paneID), nil
	})
	return result
}

func (ctx *MutationContext) notifyLayoutWaiters(gen uint64) {
	_ = mutationContextDo(ctx, func(sess *Session) error {
		sess.notifyLayoutWaiters(gen)
		return nil
	})
}

func (ctx *MutationContext) notifyPaneOutputSubs(paneID uint32) {
	_ = mutationContextDo(ctx, func(sess *Session) error {
		sess.notifyPaneOutputSubs(paneID)
		return nil
	})
}

func (ctx *MutationContext) ensureClientManager() *clientManager {
	manager, _ := mutationContextCall(ctx, func(sess *Session) (*clientManager, error) {
		return sess.ensureClientManager(), nil
	})
	return manager
}

func (s *Session) enqueueCommandMutation(fn func(*MutationContext) commandpkg.Result) commandpkg.Result {
	return s.enqueueCommandMutationContext(s.context(), fn)
}
