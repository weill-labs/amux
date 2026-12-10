package server

func (m *waiterManager) outputSubscriberCount(paneID uint32) int {
	if m == nil {
		return 0
	}
	return len(m.paneOutputSubs[paneID])
}

func (m *waiterManager) paneOutputWaiterRegistered(paneID uint32) bool {
	if m == nil {
		return false
	}
	return len(m.paneOutputSubs[paneID]) > 0
}

func (m *waiterManager) layoutWaiterRegistered(afterGen uint64) bool {
	for _, waiter := range m.layoutWaiters.waiters {
		if waiter.afterGen == afterGen {
			return true
		}
	}
	return false
}

func (m *waiterManager) clipboardWaiterRegistered(afterGen uint64) bool {
	for _, waiter := range m.clipboardWaiters.waiters {
		if waiter.afterGen == afterGen {
			return true
		}
	}
	return false
}

func (m *waiterManager) checkpointWaiterRegistered(afterGen uint64) bool {
	for _, waiter := range m.checkpointWaiters.waiters {
		if waiter.afterGen == afterGen {
			return true
		}
	}
	return false
}

func (m *waiterManager) setClipboardStateForTest(gen uint64, payload string) {
	m.clipboardGen.Store(gen)
	m.lastClipboardB64 = payload
}

func (m *waiterManager) setCrashCheckpointStateForTest(gen uint64, path string) {
	m.crashCheckpointGen = gen
	m.lastCrashCheckpoint = path
}
