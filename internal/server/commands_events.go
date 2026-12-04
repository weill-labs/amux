package server

import (
	"fmt"
	"sync"
	"time"

	eventscmd "github.com/weill-labs/amux/internal/server/commands/events"
)

func cmdEvents(ctx *CommandContext) {
	ctx.applyCommandResult(eventscmd.Events(eventsCommandContext{ctx}, ctx.Args))
}

type eventsCommandContext struct {
	*CommandContext
}

func (ctx eventsCommandContext) DefaultThrottle() time.Duration {
	return DefaultEventThrottle
}

func (ctx eventsCommandContext) Subscribe(filter eventscmd.Filter) (eventscmd.Subscription, error) {
	res := ctx.Sess.enqueueEventSubscribe(ctx.context(), eventFilter{
		Types:    append([]string(nil), filter.Types...),
		PaneName: filter.PaneName,
		ClientID: filter.ClientID,
	}, true)
	if res.sub == nil {
		return eventscmd.Subscription{}, fmt.Errorf("session shutting down")
	}
	events := make(chan []byte, 64)
	stop := make(chan struct{})
	writerDone := ctx.CC.ensureWriter().done
	var closeOnce sync.Once
	closeSub := func() {
		closeOnce.Do(func() {
			close(stop)
			ctx.Sess.enqueueEventUnsubscribe(res.sub)
		})
	}
	go func() {
		defer close(events)
		for {
			select {
			case <-stop:
				return
			case <-writerDone:
				closeSub()
				return
			case data := <-res.sub.Ch:
				select {
				case events <- data:
				case <-stop:
					return
				case <-writerDone:
					closeSub()
					return
				}
			}
		}
	}()
	return eventscmd.Subscription{
		InitialState: res.initialState,
		Events:       events,
		Close:        closeSub,
	}, nil
}
