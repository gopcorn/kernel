// adapters/kafka/lag_test.go

package kafka

import "testing"

// With no subscription there is nothing to be behind on.
func TestLagIsZeroWithoutSubscriptions(t *testing.T) {
	b := &Broker{}
	if got := b.Lag(); got != 0 {
		t.Fatalf("got %d", got)
	}
}
