package server

import (
	"sync/atomic"
	"time"
)

type crashCheckpointRecord struct {
	generation uint64
	path       string
}

type paneOutputWaitStart struct {
	ch      chan struct{}
	matched bool
	exists  bool
}

type waiterManager struct {
	waiterCounter atomic.Uint64

	layoutWaiters generationWaiters[struct{}]

	paneOutputSubs map[uint32][]chan struct{}

	clipboardGen     atomic.Uint64
	lastClipboardB64 string
	clipboardWaiters generationWaiters[string]

	crashCheckpointGen  uint64
	lastCrashCheckpoint string
	checkpointWaiters   generationWaiters[string]
}

func newWaiterManager() *waiterManager {
	m := &waiterManager{
		paneOutputSubs: make(map[uint32][]chan struct{}),
	}
	m.layoutWaiters = newGenerationWaiters(func(s *Session) generationValue[struct{}] {
		return generationValue[struct{}]{gen: s.generation.Load()}
	})
	m.clipboardWaiters = newGenerationWaiters(func(*Session) generationValue[string] {
		return generationValue[string]{gen: m.clipboardGen.Load(), value: m.lastClipboardB64}
	})
	m.checkpointWaiters = newGenerationWaiters(func(*Session) generationValue[string] {
		return generationValue[string]{gen: m.crashCheckpointGen, value: m.lastCrashCheckpoint}
	})
	return m
}

func (s *Session) ensureWaiters() *waiterManager {
	if s.waiters == nil {
		s.waiters = newWaiterManager()
	}
	return s.waiters
}

func (m *waiterManager) clipboardGeneration() uint64 {
	if m == nil {
		return 0
	}
	return m.clipboardGen.Load()
}

func (s *Session) clipboardGeneration() uint64 {
	if s == nil {
		return 0
	}
	return s.ensureWaiters().clipboardGeneration()
}

func (m *waiterManager) removePane(paneID uint32) {
	if m == nil {
		return
	}
	delete(m.paneOutputSubs, paneID)
}

func (m *waiterManager) addPaneOutputSubscriber(paneID uint32) chan struct{} {
	ch := make(chan struct{}, 1)
	m.paneOutputSubs[paneID] = append(m.paneOutputSubs[paneID], ch)
	return ch
}

func (m *waiterManager) removePaneOutputSubscriber(paneID uint32, ch chan struct{}) {
	subs := m.paneOutputSubs[paneID]
	for i, sub := range subs {
		if sub == ch {
			m.paneOutputSubs[paneID] = append(subs[:i], subs[i+1:]...)
			break
		}
	}
}

func (m *waiterManager) notifyPaneOutputSubs(paneID uint32) {
	for _, ch := range m.paneOutputSubs[paneID] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (m *waiterManager) beginPaneOutputWait(sess *Session, paneID uint32, substr string) (paneOutputWaitStart, error) {
	return enqueueSessionQueryOnState(sess.context(), sess, func(s *Session) (paneOutputWaitStart, error) {
		pane := s.findPaneByID(paneID)
		if pane == nil {
			return paneOutputWaitStart{}, nil
		}
		ch := m.addPaneOutputSubscriber(paneID)
		return paneOutputWaitStart{
			ch:      ch,
			matched: pane.ScreenContains(substr),
			exists:  true,
		}, nil
	})
}

func (m *waiterManager) recordClipboard(data []byte) (uint64, string) {
	m.lastClipboardB64 = string(data)
	gen := m.clipboardGen.Add(1)
	m.clipboardWaiters.notify(gen, m.lastClipboardB64)
	return gen, m.lastClipboardB64
}

func (m *waiterManager) recordCrashCheckpoint(path string) crashCheckpointRecord {
	m.crashCheckpointGen++
	record := crashCheckpointRecord{
		generation: m.crashCheckpointGen,
		path:       path,
	}
	m.lastCrashCheckpoint = path
	m.checkpointWaiters.notify(record.generation, path)
	return record
}

// waitGeneration blocks until the layout generation exceeds afterGen or
// timeout expires. Returns the current generation and whether it matched.
func (s *Session) waitGeneration(afterGen uint64, timeout time.Duration) (uint64, bool) {
	m := s.ensureWaiters()
	got, ok := waitForGeneration(s, &m.waiterCounter, &m.layoutWaiters, afterGen, timeout)
	return got.gen, ok
}

func (s *Session) waitGenerationAfterCurrent(timeout time.Duration) (uint64, bool) {
	m := s.ensureWaiters()
	got, ok := waitForNextGeneration(s, &m.waiterCounter, &m.layoutWaiters, timeout)
	return got.gen, ok
}

// waitClipboard blocks until the clipboard generation exceeds afterGen or
// timeout expires. Returns the last clipboard payload and whether it matched.
func (s *Session) waitClipboard(afterGen uint64, timeout time.Duration) (string, bool) {
	m := s.ensureWaiters()
	return clipboardWaitResult(waitForGeneration(s, &m.waiterCounter, &m.clipboardWaiters, afterGen, timeout))
}

func (s *Session) waitClipboardAfterCurrent(timeout time.Duration) (string, bool) {
	m := s.ensureWaiters()
	return clipboardWaitResult(waitForNextGeneration(s, &m.waiterCounter, &m.clipboardWaiters, timeout))
}

func (s *Session) waitCrashCheckpoint(afterGen uint64, timeout time.Duration) (crashCheckpointRecord, bool) {
	m := s.ensureWaiters()
	return crashCheckpointWaitResult(waitForGeneration(s, &m.waiterCounter, &m.checkpointWaiters, afterGen, timeout))
}

func (s *Session) waitCrashCheckpointAfterCurrent(timeout time.Duration) (crashCheckpointRecord, bool) {
	m := s.ensureWaiters()
	return crashCheckpointWaitResult(waitForNextGeneration(s, &m.waiterCounter, &m.checkpointWaiters, timeout))
}

func clipboardWaitResult(got generationValue[string], ok bool) (string, bool) {
	if !ok {
		return "", false
	}
	return got.value, true
}

func crashCheckpointWaitResult(got generationValue[string], ok bool) (crashCheckpointRecord, bool) {
	if !ok {
		return crashCheckpointRecord{}, false
	}
	return crashCheckpointRecord{generation: got.gen, path: got.value}, true
}
