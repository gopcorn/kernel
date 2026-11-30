// sdk/keys.go

package sdk

import (
	"context"
	"fmt"
	"time"
)

// KeySpace declares one group of cache keys a feature uses.
type KeySpace struct {
	Name       string
	TTL        time.Duration // how long a value lives; required unless Persistent
	Persistent bool          // true only when the keys must never expire
}

// KeyHandle reads and writes the keys of one declared space.
type KeyHandle interface {
	Get(ctx context.Context, key string) (value []byte, ok bool, err error)
	Set(ctx context.Context, key string, value []byte) error
	Delete(ctx context.Context, key string) error
}

// Validate checks the rules every key space must follow: a name, and either a
// positive TTL or an explicit Persistent flag, never both and never neither.
func (s KeySpace) Validate() error {
	switch {
	case s.Name == "":
		return fmt.Errorf("a key space needs a name")
	case s.Persistent && s.TTL != 0:
		return fmt.Errorf("key space %q is Persistent, so its TTL must be zero", s.Name)
	case !s.Persistent && s.TTL <= 0:
		return fmt.Errorf("key space %q needs a TTL, or Persistent: true", s.Name)
	}
	return nil
}
