// cmd/kernel/dbconns.go

package main

import (
	"fmt"
	"strconv"
)

// defaultDBMaxConns is the size of the Postgres pool when KERNEL_DB_MAX_CONNS is empty.
const defaultDBMaxConns = 10

// dbMaxConns reads KERNEL_DB_MAX_CONNS, the most connections to Postgres that
// the kernel opens. A request can hold more than one, for example when a
// feature calls another one inside a transaction. When every connection is
// held by a request that waits for one more, all of them wait until they time
// out. So the pool should be larger than KERNEL_MAX_IN_FLIGHT.
func dbMaxConns(getenv func(string) string) (int32, error) {
	v := getenv("KERNEL_DB_MAX_CONNS")
	if v == "" {
		return defaultDBMaxConns, nil
	}
	n, err := strconv.ParseInt(v, 10, 32)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("KERNEL_DB_MAX_CONNS %q must be a whole number of 1 or more", v)
	}
	return int32(n), nil
}
