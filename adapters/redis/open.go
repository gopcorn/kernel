// adapters/redis/open.go

package redis

import (
	"fmt"
	"net/url"

	goredis "github.com/redis/go-redis/v9"
)

// Open connects to Redis or to Valkey, which speaks the same protocol. The URL
// scheme may be redis://, rediss:// (TLS), valkey:// or valkeys:// (TLS); the
// two valkey schemes are the same connection with a friendlier name.
func Open(rawURL string) (*goredis.Client, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("cache url: %w", err)
	}
	switch u.Scheme {
	case "valkey":
		u.Scheme = "redis"
	case "valkeys":
		u.Scheme = "rediss"
	}
	opt, err := goredis.ParseURL(u.String())
	if err != nil {
		return nil, fmt.Errorf("cache url: %w", err)
	}
	return goredis.NewClient(opt), nil
}
