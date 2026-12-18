// conformance/testfeatures/ticker.go

package testfeatures

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

type tickerState struct {
	Runs  int64 `json:"runs"`  // times Run was entered
	Ticks int64 `json:"ticks"` // ticks counted since the process started
	Live  bool  `json:"live"`  // Run is running now
}

type ticker struct {
	base
	runs, ticks atomic.Int64
	live        atomic.Bool
}

// Ticker is a feature with a Runner. Run counts a tick every 5 milliseconds
// until its context is cancelled. The first run fails after its first tick, to
// show that the kernel starts a runner again after an error. Its Public
// operation "state" returns {"runs", "ticks", "live"}.
func Ticker() sdk.Feature {
	t := &ticker{}
	t.base = base{"ticker", func(h sdk.Host) error {
		h.Handle(sdk.Op{Name: "state", Access: sdk.Public, Response: tickerState{},
			Handle: sdk.JSON(func(context.Context, sdk.Request, struct{}) (tickerState, error) {
				return tickerState{Runs: t.runs.Load(), Ticks: t.ticks.Load(), Live: t.live.Load()}, nil
			})})
		return nil
	}}
	return t
}

// Run implements sdk.Runner.
func (t *ticker) Run(ctx context.Context) error {
	first := t.runs.Add(1) == 1
	t.live.Store(true)
	defer t.live.Store(false)
	sdk.Ready(ctx)
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
			t.ticks.Add(1)
			if first {
				return errors.New("the first run fails on purpose")
			}
		}
	}
}
