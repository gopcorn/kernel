// adapters/kafka/kafka_test.go

package kafka

import (
	"errors"
	"fmt"
	"testing"

	kafkago "github.com/segmentio/kafka-go"
)

// Only errors Kafka marks as temporary are retried by Publish.
func TestTemporary(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"unknown topic", kafkago.UnknownTopicOrPartition, true},
		{"no leader yet", kafkago.LeaderNotAvailable, true},
		{"wrapped unknown topic", fmt.Errorf("write: %w", kafkago.UnknownTopicOrPartition), true},
		{"batch of temporary errors", kafkago.WriteErrors{kafkago.LeaderNotAvailable, nil}, true},
		{"batch with a permanent error", kafkago.WriteErrors{kafkago.LeaderNotAvailable, kafkago.MessageSizeTooLarge}, false},
		{"empty batch", kafkago.WriteErrors{nil}, false},
		{"message too large", kafkago.MessageSizeTooLarge, false},
		{"not a kafka error", errors.New("connection refused"), false},
	}
	for _, tc := range cases {
		if got := temporary(tc.err); got != tc.want {
			t.Errorf("%s: temporary = %v, want %v", tc.name, got, tc.want)
		}
	}
}
