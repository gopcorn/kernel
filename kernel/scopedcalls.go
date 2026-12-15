// kernel/scopedcalls.go

package kernel

import (
	"fmt"
	"sort"
	"strings"
	"sync"
)

// A call from one feature to another skips the scopes that the operation
// requires: the calling feature has checked its own caller already. That is
// safe only when the calling feature really did check. scopedCalls makes such
// calls visible: each is counted, and the first one of each kind is logged, so
// that an operator or a reviewer can find the places where a feature acts for
// a user without a scope check of its own.
type scopedCalls struct {
	mu    sync.Mutex
	calls map[scopedCall]int64
}

type scopedCall struct{ from, feature, op string }

// noteScopedCall counts a call from feature from to the operation feature.op,
// which requires scopes. The first call of each kind is logged.
func (k *Kernel) noteScopedCall(from, feature, op string, requires []string) {
	c := scopedCall{from, feature, op}
	k.scoped.mu.Lock()
	if k.scoped.calls == nil {
		k.scoped.calls = map[scopedCall]int64{}
	}
	k.scoped.calls[c]++
	first := k.scoped.calls[c] == 1
	k.scoped.mu.Unlock()
	if first {
		k.log.Warn("a feature called an operation that requires scopes; calls between features skip them, so the calling feature must check them itself",
			"from", from, "feature", feature, "op", op, "requires", strings.Join(requires, " "))
	}
}

// writePrometheus writes kernel_feature_calls_to_scoped_ops_total.
func (s *scopedCalls) writePrometheus(b *strings.Builder) {
	s.mu.Lock()
	keys := make([]scopedCall, 0, len(s.calls))
	counts := make(map[scopedCall]int64, len(s.calls))
	for c, n := range s.calls {
		keys = append(keys, c)
		counts[c] = n
	}
	s.mu.Unlock()
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.from != b.from {
			return a.from < b.from
		}
		if a.feature != b.feature {
			return a.feature < b.feature
		}
		return a.op < b.op
	})
	b.WriteString("# HELP kernel_feature_calls_to_scoped_ops_total Calls between features to an operation that requires scopes. The scope check is skipped for them.\n# TYPE kernel_feature_calls_to_scoped_ops_total counter\n")
	for _, c := range keys {
		fmt.Fprintf(b, "kernel_feature_calls_to_scoped_ops_total{from=%q,feature=%q,op=%q} %d\n", escape(c.from), escape(c.feature), escape(c.op), counts[c])
	}
}
