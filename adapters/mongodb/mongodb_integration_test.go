// adapters/mongodb/mongodb_integration_test.go

//go:build integration

package mongodb

import (
	"context"
	"os"
	"testing"
	"testing/fstest"

	"github.com/gopcorn/kernel/conformance/adaptertest"
	"github.com/gopcorn/kernel/sdk"
)

func testStorage(t *testing.T) *Storage {
	t.Helper()
	uri := os.Getenv("TEST_MONGODB_URI") // a replica set, for example mongodb://127.0.0.1:27017/?replicaSet=rs0&directConnection=true
	if uri == "" {
		t.Skip("set TEST_MONGODB_URI to run the MongoDB tests")
	}
	client, err := Open(context.Background(), uri)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Disconnect(context.Background()) })
	return New(client)
}

func TestStoreContract(t *testing.T) {
	s := testStorage(t)
	adaptertest.Store(t, func(t *testing.T, feature string) sdk.Store {
		if err := s.Prepare(context.Background(), feature, nil); err != nil {
			t.Fatal(err)
		}
		return s.StoreFor(feature)
	})
}

func TestSQLMigrationsAreRefused(t *testing.T) {
	s := testStorage(t)
	files := fstest.MapFS{"0001.sql": {Data: []byte("SELECT 1")}}
	if err := s.Prepare(context.Background(), "sqlfeature", files); err == nil {
		t.Fatal("a feature that ships SQL migrations must get a clear error, not silently run without its tables")
	}
}

func TestBadFeatureNameIsRefused(t *testing.T) {
	s := testStorage(t)
	for _, name := range []string{"", "A", "a.b", "a$b", "a b"} {
		if err := s.Prepare(context.Background(), name, nil); err == nil {
			t.Errorf("%q should be refused (it becomes a database name)", name)
		}
	}
}
