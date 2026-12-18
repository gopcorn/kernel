// adapters/redis/metrics.go

package redis

import (
	"io"

	goredis "github.com/redis/go-redis/v9"

	"github.com/gopcorn/kernel/adapters/internal/promtext"
)

// Metrics is a kernel.MetricsSource for the Redis or Valkey connection pool.
type Metrics struct{ rdb *goredis.Client }

// NewMetrics returns the source.
func NewMetrics(rdb *goredis.Client) *Metrics { return &Metrics{rdb} }

func (m *Metrics) WritePrometheus(w io.Writer) {
	st := m.rdb.PoolStats()
	promtext.Family(w, "kernel_cache_pool_connections", "gauge", "Cache pool connections by state.")
	promtext.Sample(w, "kernel_cache_pool_connections", float64(st.TotalConns-st.IdleConns), "state", "acquired")
	promtext.Sample(w, "kernel_cache_pool_connections", float64(st.IdleConns), "state", "idle")
	promtext.Sample(w, "kernel_cache_pool_connections", float64(st.TotalConns), "state", "total")
	promtext.Family(w, "kernel_cache_pool_hits_total", "counter", "Times a free connection was found in the pool.")
	promtext.Sample(w, "kernel_cache_pool_hits_total", float64(st.Hits))
	promtext.Family(w, "kernel_cache_pool_misses_total", "counter", "Times no free connection was found in the pool.")
	promtext.Sample(w, "kernel_cache_pool_misses_total", float64(st.Misses))
	promtext.Family(w, "kernel_cache_pool_timeouts_total", "counter", "Times waiting for a connection timed out.")
	promtext.Sample(w, "kernel_cache_pool_timeouts_total", float64(st.Timeouts))
}
