package server

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/flanksource/clicky/entity"
	"github.com/flanksource/telltale/internal/livestream"
)

// followEvery is the interval a follow request asks for (everyMs=), at least
// minimum.
func followEvery(r *http.Request, minimum time.Duration) (time.Duration, error) {
	requested := r.URL.Query().Get("everyMs")
	if requested == "" {
		return minimum, nil
	}
	value, err := strconv.ParseInt(requested, 10, 64)
	if err != nil || value <= 0 || value > 60000 {
		return 0, fmt.Errorf("everyMs must be between 1 and 60000")
	}
	return max(minimum, time.Duration(value)*time.Millisecond), nil
}

func (h *TopHandler) follow(w http.ResponseWriter, r *http.Request, choice topChoice, project topRead) {
	every, err := followEvery(r, time.Second)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	livestream.Serve(w, r, func(ctx context.Context, send entity.StreamSend) error {
		var next time.Time
		var last int64
		return h.updates.Follow(ctx, choice, func(ctx context.Context) (TopFrame, time.Duration, error) {
			value, err := h.latest(ctx, choice, func(live *liveTop, polling TopPolling) (any, error) {
				return TopFrame{Frame: live.frame, Polling: polling}, nil
			})
			if err != nil {
				return TopFrame{}, 0, err
			}
			frame := value.(TopFrame)
			return frame, time.Duration(frame.Polling.MinimumIntervalMS) * time.Millisecond, nil
		}, func(frame TopFrame) error {
			if frame.Tick == last || time.Now().Before(next) {
				return nil
			}
			value, tick, err := h.projectTop(ctx, choice, project, frame.Polling)
			if err != nil {
				return err
			}
			last, next = tick, time.Now().Add(every)
			return send(entity.StreamEvent{Data: value})
		})
	})
}

func (h *TopHandler) projectTop(ctx context.Context, choice topChoice, read topRead, polling TopPolling) (any, int64, error) {
	select {
	case <-ctx.Done():
		return nil, 0, ctx.Err()
	case h.gate <- struct{}{}:
	}
	defer func() { <-h.gate }()
	live := h.tops[choice]
	if live == nil {
		return nil, 0, fmt.Errorf("host Top scope has no sample")
	}
	value, err := read(live, polling)
	return value, live.frame.Tick, err
}
