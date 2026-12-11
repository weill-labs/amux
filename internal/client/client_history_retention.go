package client

import (
	"math"

	"github.com/weill-labs/amux/internal/proto"
)

func (cr *ClientRenderer) trimBaseHistoryAfterPaneOutputInfo(paneID uint32, info paneOutputRenderInfo) {
	cr.trimBaseHistoryAfterPaneOutputInfos(map[uint32]paneOutputRenderInfo{paneID: info})
}

func (cr *ClientRenderer) trimBaseHistoryAfterPaneOutputInfos(infos map[uint32]paneOutputRenderInfo) {
	if len(infos) == 0 {
		return
	}
	state := cr.loadState()
	liveScrollback := make(map[uint32]int)
	var cleared []uint32
	for paneID, info := range infos {
		if !info.hasScrollback {
			continue
		}
		// History from the server bootstrap sits outside the emulator, so an
		// erase of the emulator's scrollback must drop it as well.
		if info.scrollbackCleared {
			if _, ok := state.baseHistory[paneID]; ok {
				cleared = append(cleared, paneID)
			}
			continue
		}
		if !baseHistoryNeedsTrimForLiveScrollback(state.baseHistory[paneID], info.scrollbackLen, cr.scrollback) {
			continue
		}
		liveScrollback[paneID] = info.scrollbackLen
	}
	if len(liveScrollback) == 0 && len(cleared) == 0 {
		return
	}

	cr.updateState(func(next *clientSnapshot) clientUIResult {
		for _, paneID := range cleared {
			delete(next.baseHistory, paneID)
		}
		for paneID, scrollbackLen := range liveScrollback {
			setTrimmedBaseHistory(next.baseHistory, paneID, scrollbackLen, cr.scrollback)
		}
		return clientUIResult{}
	})
}

func baseHistoryNeedsTrimForLiveScrollback(history []proto.StyledLine, liveScrollbackLen int, scrollbackLimit proto.ScrollbackLimit) bool {
	keep := baseHistoryKeepForLiveScrollback(liveScrollbackLen, scrollbackLimit)
	return len(history) > keep
}

func setTrimmedBaseHistory(histories map[uint32][]proto.StyledLine, paneID uint32, liveScrollbackLen int, scrollbackLimit proto.ScrollbackLimit) {
	history := histories[paneID]
	keep := baseHistoryKeepForLiveScrollback(liveScrollbackLen, scrollbackLimit)
	if len(history) <= keep {
		return
	}
	if keep == 0 {
		delete(histories, paneID)
		return
	}
	histories[paneID] = append([]proto.StyledLine(nil), history[len(history)-keep:]...)
}

// baseHistoryKeepForLiveScrollback returns how many rows of attach history
// fit with the live scrollback under the line limit. Without a line limit
// all of it is kept.
func baseHistoryKeepForLiveScrollback(liveScrollbackLen int, scrollbackLimit proto.ScrollbackLimit) int {
	if scrollbackLimit.Off {
		return 0
	}
	lines := scrollbackLimit.LineLimit()
	if lines == 0 {
		return math.MaxInt
	}
	if liveScrollbackLen < 0 {
		liveScrollbackLen = 0
	}
	keep := lines - liveScrollbackLen
	if keep < 0 {
		return 0
	}
	return keep
}
