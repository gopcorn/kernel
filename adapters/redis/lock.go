// adapters/redis/lock.go: sdk.Locker on Redis or Valkey.

package redis

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"

	"github.com/gopcorn/kernel/sdk"
	goredis "github.com/redis/go-redis/v9"
)

// Locker is an sdk.Locker. A lock is the key kernel:lock:<name> with a random
// value, set with NX and an expiry. The holder renews the expiry every ttl/3. A
// renewal that is refused, or that cannot succeed before the expiry, makes the
// lease Lost. Unlock deletes the key only if the value is still the holder's.
type Locker struct{ rdb *goredis.Client }

// NewLocker returns a Locker on rdb.
func NewLocker(rdb *goredis.Client) *Locker { return &Locker{rdb} }

var renewScript = goredis.NewScript(`if redis.call("get", KEYS[1]) == ARGV[1] then return redis.call("pexpire", KEYS[1], ARGV[2]) else return 0 end`)
var unlockScript = goredis.NewScript(`if redis.call("get", KEYS[1]) == ARGV[1] then return redis.call("del", KEYS[1]) else return 0 end`)

// TryLock implements sdk.Locker.
func (l *Locker) TryLock(ctx context.Context, name string, ttl time.Duration) (sdk.Lease, bool, error) {
	if ttl < 300*time.Millisecond {
		ttl = 300 * time.Millisecond
	}
	var b [16]byte
	_, _ = rand.Read(b[:])
	token := hex.EncodeToString(b[:])
	key := "kernel:lock:" + name
	ok, err := l.rdb.SetNX(ctx, key, token, ttl).Result()
	if err != nil || !ok {
		return nil, false, err
	}
	ls := &lease{rdb: l.rdb, key: key, token: token, ttl: ttl, lost: make(chan struct{}), stop: make(chan struct{}), done: make(chan struct{})}
	go ls.renew()
	return ls, true, nil
}

type lease struct {
	rdb        *goredis.Client
	key, token string
	ttl        time.Duration
	lost       chan struct{}
	stop, done chan struct{}
	once       sync.Once
}

func (s *lease) Lost() <-chan struct{} { return s.lost }

func (s *lease) renew() {
	defer close(s.done)
	last := time.Now() // the last time the expiry was known to be extended
	t := time.NewTicker(s.ttl / 3)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
		}
		ctx, cancel := context.WithTimeout(context.Background(), s.ttl/3)
		n, err := renewScript.Run(ctx, s.rdb, []string{s.key}, s.token, s.ttl.Milliseconds()).Int()
		cancel()
		switch {
		case err == nil && n == 1:
			last = time.Now()
		case err == nil: // the key is gone or belongs to another holder
			close(s.lost)
			return
		case time.Since(last) >= s.ttl*2/3: // cannot be sure to renew before it expires
			close(s.lost)
			return
		}
	}
}

func (s *lease) Unlock(ctx context.Context) error {
	var err error
	s.once.Do(func() {
		close(s.stop)
		<-s.done
		err = unlockScript.Run(ctx, s.rdb, []string{s.key}, s.token).Err()
		if err == goredis.Nil {
			err = nil
		}
	})
	return err
}
