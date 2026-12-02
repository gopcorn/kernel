// adapters/redis/delete.go

package redis

import (
	"context"

	goredis "github.com/redis/go-redis/v9"
)

// DeleteFeature removes every key a feature wrote. It is safe to run twice:
// the second run finds nothing.
func DeleteFeature(ctx context.Context, rdb *goredis.Client, feature string) (deleted int, err error) {
	var cursor uint64
	for {
		// SCAN walks a few keys at a time. KEYS would block Redis while it
		// looked at all of them.
		keys, next, err := rdb.Scan(ctx, cursor, feature+":*", 500).Result()
		if err != nil {
			return deleted, err
		}
		if len(keys) > 0 {
			// UNLINK frees the memory in the background; DEL would wait.
			n, err := rdb.Unlink(ctx, keys...).Result()
			if err != nil {
				return deleted, err
			}
			deleted += int(n)
		}
		if next == 0 {
			return deleted, nil
		}
		cursor = next
	}
}
