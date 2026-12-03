// adapters/mariadb/helpers_integration_test.go

//go:build integration

package mariadb

import (
	"crypto/rand"
	"encoding/hex"
)

func sdkSuffix() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
