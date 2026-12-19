// kernel/timeseries.go

package kernel

import (
	"net/http"
	"sync"
	"time"
)

// The kernel keeps a short history of its own numbers, so that the dashboard
// has a graph the moment it opens and a restart of the page loses nothing.
// Two rings hold it, both in memory and both of a fixed size:
//
//	every 10 s for the last hour (360 samples), and
//	every minute for the last day (1,440 samples).
//
// A sample is the running totals for each feature at one moment. A rate is the
// difference between two samples, so a sample costs a few numbers for each
// feature and no history is kept for each operation.
const (
	fineStep   = 10 * time.Second
	fineKeep   = 360
	coarseStep = time.Minute
	coarseKeep = 1440
)

// tsFeature is the running totals of one feature at the time of a sample.
type tsFeature struct {
	Calls, C4, C5 int64
	Slots         []int64 // calls in each latency slot, then +Inf; not cumulative
}

type tsSample struct {
	At       time.Time
	InFlight int64
	Features map[string]tsFeature
}

// ring is a fixed-size list that drops its oldest entry when full.
type ring struct {
	buf  []tsSample
	next int
	full bool
}

func newRing(n int) ring { return ring{buf: make([]tsSample, n)} }

func (r *ring) add(s tsSample) {
	r.buf[r.next] = s
	r.next++
	if r.next == len(r.buf) {
		r.next, r.full = 0, true
	}
}

// all returns the samples, oldest first.
func (r *ring) all() []tsSample {
	if !r.full {
		return append([]tsSample(nil), r.buf[:r.next]...)
	}
	return append(append([]tsSample(nil), r.buf[r.next:]...), r.buf[:r.next]...)
}

type sampler struct {
	mu         sync.Mutex
	bounds     []float64
	fine       ring
	coarse     ring
	lastCoarse time.Time
}

func newSampler(bounds []float64) *sampler {
	return &sampler{bounds: bounds, fine: newRing(fineKeep), coarse: newRing(coarseKeep)}
}

// take records one sample from the kernel's counters.
func (s *sampler) take(now time.Time, snap map[string]opStats, inFlight int64) {
	smp := tsSample{At: now, InFlight: inFlight, Features: map[string]tsFeature{}}
	for _, st := range snap {
		if st.feature == "_unmatched" {
			continue
		}
		f := smp.Features[st.feature]
		if f.Slots == nil {
			f.Slots = make([]int64, len(s.bounds)+1)
		}
		f.Calls += st.Calls
		for status, n := range st.ByStatus {
			if status >= 500 {
				f.C5 += n
			} else if status >= 400 {
				f.C4 += n
			}
		}
		for i, n := range st.buckets {
			if i < len(f.Slots) {
				f.Slots[i] += n
			}
		}
		smp.Features[st.feature] = f
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fine.add(smp)
	// Half a step of slack, so a tick that comes a little early still counts.
	if s.lastCoarse.IsZero() || now.Sub(s.lastCoarse) >= coarseStep-fineStep/2 {
		s.coarse.add(smp)
		s.lastCoarse = now
	}
}

// tsPoint is one point of a series: rates for the time since the point before.
type tsPoint struct {
	T        int64    `json:"t"`                     // unix milliseconds
	Rate     float64  `json:"rate"`                  // calls per second
	Client   float64  `json:"client_errors"`         // 4xx per second
	Server   float64  `json:"server_errors"`         // 5xx per second
	P50      *float64 `json:"p50_seconds,omitempty"` // upper bound of the latency slot, capped at the largest bound
	P95      *float64 `json:"p95_seconds,omitempty"`
	P99      *float64 `json:"p99_seconds,omitempty"`
	InFlight int64    `json:"in_flight"`
}

// TimeSeries is the answer of GET /admin/timeseries.
type TimeSeries struct {
	Range       string    `json:"range"`
	Feature     string    `json:"feature,omitempty"`
	StepSeconds int       `json:"step_seconds"`
	Since       int64     `json:"since,omitempty"` // when the first sample was taken, unix milliseconds
	Points      []tsPoint `json:"points"`
}

var tsRanges = map[string]time.Duration{"15m": 15 * time.Minute, "1h": time.Hour, "6h": 6 * time.Hour, "24h": 24 * time.Hour}

// series builds the points for one range and, if feature is not empty, one feature.
func (s *sampler) series(now time.Time, rng string, feature string) TimeSeries {
	d := tsRanges[rng]
	s.mu.Lock()
	var samples []tsSample
	step := fineStep
	if d > time.Hour {
		samples, step = s.coarse.all(), coarseStep
	} else {
		samples = s.fine.all()
	}
	bounds := s.bounds
	s.mu.Unlock()

	out := TimeSeries{Range: rng, Feature: feature, StepSeconds: int(step / time.Second), Points: []tsPoint{}}
	if len(samples) > 0 {
		out.Since = samples[0].At.UnixMilli()
	}
	cut := now.Add(-d)
	for i := 1; i < len(samples); i++ {
		prev, cur := samples[i-1], samples[i]
		secs := cur.At.Sub(prev.At).Seconds()
		if cur.At.Before(cut) || secs <= 0 {
			continue
		}
		var calls, c4, c5 int64
		slots := make([]int64, len(bounds)+1)
		add := func(name string) {
			c, p := cur.Features[name], prev.Features[name]
			calls += delta(c.Calls, p.Calls)
			c4 += delta(c.C4, p.C4)
			c5 += delta(c.C5, p.C5)
			for j := range slots {
				var cv, pv int64
				if j < len(c.Slots) {
					cv = c.Slots[j]
				}
				if j < len(p.Slots) {
					pv = p.Slots[j]
				}
				slots[j] += delta(cv, pv)
			}
		}
		if feature != "" {
			add(feature)
		} else {
			for name := range cur.Features {
				add(name)
			}
		}
		pt := tsPoint{T: cur.At.UnixMilli(), Rate: float64(calls) / secs, Client: float64(c4) / secs, Server: float64(c5) / secs, InFlight: cur.InFlight}
		pt.P50, pt.P95, pt.P99 = slotQuantile(bounds, slots, 0.5), slotQuantile(bounds, slots, 0.95), slotQuantile(bounds, slots, 0.99)
		out.Points = append(out.Points, pt)
	}
	return out
}

// delta is how much a counter grew. A counter that fell has started again, so its new value is the growth.
func delta(cur, prev int64) int64 {
	if cur < prev {
		return cur
	}
	return cur - prev
}

// slotQuantile returns the upper bound, in seconds, of the slot that holds the
// q-th share of the calls. A call above the largest bound counts as the largest
// bound, so the number is a floor there. It is nil when there were no calls.
func slotQuantile(bounds []float64, slots []int64, q float64) *float64 {
	var total int64
	for _, n := range slots {
		total += n
	}
	if total == 0 || len(bounds) == 0 {
		return nil
	}
	need := q * float64(total)
	var cum int64
	for i, n := range slots {
		cum += n
		if float64(cum) >= need {
			if i >= len(bounds) {
				i = len(bounds) - 1
			}
			v := bounds[i]
			return &v
		}
	}
	v := bounds[len(bounds)-1]
	return &v
}

func (k *Kernel) sampler() *sampler {
	k.samplerOnce.Do(func() { k.samples = newSampler(k.metrics.bounds) })
	return k.samples
}

// sampleNow records one sample.
func (k *Kernel) sampleNow() {
	k.sampler().take(k.now(), k.metrics.snapshot(), k.inFlight.Load())
	k.checkAlerts()
}

// startSampler takes a sample at once, then one every ten seconds, until stopSampler.
func (k *Kernel) startSampler() {
	k.sampleStop = make(chan struct{})
	k.sampleNow()
	go func(stop <-chan struct{}) {
		t := time.NewTicker(fineStep)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				k.sampleNow()
			case <-stop:
				return
			}
		}
	}(k.sampleStop)
}

func (k *Kernel) stopSampler() {
	k.sampleStopOnce.Do(func() {
		if k.sampleStop != nil {
			close(k.sampleStop)
		}
	})
}

// GET /admin/timeseries?range=15m&feature=orders
//
// The numbers of the last 15 minutes, 1 hour, 6 hours or 24 hours, as rates
// for each step: calls, 4xx and 5xx per second, the latency slot that holds
// p50, p95 and p99, and the requests in flight. The history is kept in memory
// only. A restart of the kernel starts it again, and "since" says where it begins.
func (k *Kernel) showTimeSeries(w http.ResponseWriter, r *http.Request) {
	rng := r.URL.Query().Get("range")
	if rng == "" {
		rng = "15m"
	}
	if _, ok := tsRanges[rng]; !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "range must be 15m, 1h, 6h or 24h"})
		return
	}
	writeJSON(w, http.StatusOK, k.sampler().series(k.now(), rng, r.URL.Query().Get("feature")))
}
