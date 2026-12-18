// adapters/postgres/lock.go: sdk.Locker on Postgres advisory locks.

package postgres

import (
	"context"
	"hash/fnv"
	"sync"
	"time"

	"github.com/gopcorn/kernel/sdk"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Locker is an sdk.Locker. A lock is a session-level advisory lock, so it lives
// as long as the connection that took it: if the process dies, Postgres frees
// the lock when it sees the connection close. Each lease holds one connection
// of the pool, and checks it every ttl/3; a failed check makes the lease Lost.
type Locker struct{ pool *pgxpool.Pool }

// NewLocker returns a Locker on pool. Leave room in the pool: each held lock
// uses one connection.
func NewLocker(pool *pgxpool.Pool) *Locker { return &Locker{pool} }

func lockKey(name string) int64 {
	h := fnv.New64a()
	h.Write([]byte("kernel:lock:" + name))
	return int64(h.Sum64())
}

// TryLock implements sdk.Locker.
func (l *Locker) TryLock(ctx context.Context, name string, ttl time.Duration) (sdk.Lease, bool, error) {
	if ttl < 300*time.Millisecond {
		ttl = 300 * time.Millisecond
	}
	conn, err := l.pool.Acquire(ctx)
	if err != nil {
		return nil, false, err
	}
	key := lockKey(name)
	var got bool
	if err := conn.QueryRow(ctx, "select pg_try_advisory_lock($1)", key).Scan(&got); err != nil {
		conn.Conn().Close(context.Background())
		conn.Release()
		return nil, false, err
	}
	if !got {
		conn.Release()
		return nil, false, nil
	}
	ls := &lease{conn: conn, key: key, ttl: ttl, lost: make(chan struct{}), stop: make(chan struct{}), done: make(chan struct{})}
	go ls.watch()
	return ls, true, nil
}

type lease struct {
	conn       *pgxpool.Conn
	key        int64
	ttl        time.Duration
	lost       chan struct{}
	stop, done chan struct{}
	broken     bool
	once       sync.Once
}

func (s *lease) Lost() <-chan struct{} { return s.lost }

func (s *lease) watch() {
	defer close(s.done)
	t := time.NewTicker(s.ttl / 3)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
		}
		ctx, cancel := context.WithTimeout(context.Background(), s.ttl/3)
		var one int
		err := s.conn.QueryRow(ctx, "select 1").Scan(&one)
		cancel()
		if err != nil {
			s.broken = true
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
		if s.broken {
			s.conn.Conn().Close(context.Background()) // the server frees the lock with the session
			s.conn.Release()
			return
		}
		var ok bool
		if err = s.conn.QueryRow(ctx, "select pg_advisory_unlock($1)", s.key).Scan(&ok); err != nil || !ok {
			s.conn.Conn().Close(context.Background())
		}
		s.conn.Release()
	})
	return err
}
