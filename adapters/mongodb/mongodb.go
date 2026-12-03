// adapters/mongodb/mongodb.go

// Package mongodb is the kernel's key-value storage on MongoDB.
//
// Each feature gets its own database ("kernel_<feature>") with one collection,
// "kv", whose documents are {_id: key, v: value}. InTx uses a multi-document
// transaction, which MongoDB only offers on a replica set or sharded cluster
// (a single-node replica set is enough for development).
//
// Differences from the SQL adapters: there are no SQL migrations and no
// sdk.SQL (a feature that needs MongoDB queries should use the MongoDB driver
// itself, in its own process), and there is no per-request transaction across
// features. InTx may run its function more than once when MongoDB reports a
// transient error, so keep it free of side effects other than the Tx calls.
package mongodb

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"regexp"

	"github.com/gopcorn/kernel/sdk"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// Storage implements the kernel's Storage interface.
type Storage struct{ client *mongo.Client }

// Open connects to MongoDB, for example "mongodb://localhost:27017/?replicaSet=rs0".
func Open(ctx context.Context, uri string) (*mongo.Client, error) {
	client, err := mongo.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		return nil, fmt.Errorf("mongodb: %w", err)
	}
	if err := client.Ping(ctx, nil); err != nil {
		client.Disconnect(context.Background())
		return nil, fmt.Errorf("mongodb ping: %w", err)
	}
	return client, nil
}

func New(client *mongo.Client) *Storage { return &Storage{client: client} }

var nameRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,40}$`)

func checkName(feature string) error {
	if !nameRE.MatchString(feature) {
		return fmt.Errorf("feature name %q must be lowercase letters, digits and _, and start with a letter", feature)
	}
	return nil
}

func (s *Storage) coll(feature string) *mongo.Collection {
	return s.client.Database("kernel_" + feature).Collection("kv")
}

// StoreFor returns the store one feature uses.
func (s *Storage) StoreFor(feature string) sdk.Store { return &Store{s: s, feature: feature} }

// Prepare creates the feature's collection up front (a transaction cannot
// always create one on the fly). SQL migrations are not supported.
func (s *Storage) Prepare(ctx context.Context, feature string, migrations fs.FS) error {
	if err := checkName(feature); err != nil {
		return err
	}
	if migrations != nil {
		return fmt.Errorf("feature %s: the MongoDB adapter does not run SQL migrations", feature)
	}
	err := s.client.Database("kernel_"+feature).CreateCollection(ctx, "kv")
	var cmdErr mongo.CommandError
	if errors.As(err, &cmdErr) && cmdErr.Code == 48 { // NamespaceExists: already there
		return nil
	}
	return err
}

type doc struct {
	ID string `bson:"_id"`
	V  []byte `bson:"v"`
}

// Store is the sdk.Store one feature gets.
type Store struct {
	s       *Storage
	feature string
}

func (st *Store) Get(ctx context.Context, key string) ([]byte, error) {
	return get(ctx, st.s.coll(st.feature), key)
}

func (st *Store) Put(ctx context.Context, key string, value []byte) error {
	return put(ctx, st.s.coll(st.feature), key, value)
}

func (st *Store) Delete(ctx context.Context, key string) error {
	return del(ctx, st.s.coll(st.feature), key)
}

// InTx runs fn in a multi-document transaction.
func (st *Store) InTx(ctx context.Context, fn func(sdk.Tx) error) error {
	sess, err := st.s.client.StartSession()
	if err != nil {
		return err
	}
	defer sess.EndSession(ctx)
	coll := st.s.coll(st.feature)
	_, err = sess.WithTransaction(ctx, func(sc context.Context) (any, error) {
		return nil, fn(tx{ctx: sc, coll: coll})
	})
	return err
}

func get(ctx context.Context, c *mongo.Collection, key string) ([]byte, error) {
	var d doc
	err := c.FindOne(ctx, bson.D{{Key: "_id", Value: key}}).Decode(&d)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, sdk.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if d.V == nil {
		d.V = []byte{}
	}
	return d.V, nil
}

func put(ctx context.Context, c *mongo.Collection, key string, value []byte) error {
	if value == nil {
		value = []byte{}
	}
	_, err := c.ReplaceOne(ctx, bson.D{{Key: "_id", Value: key}}, doc{ID: key, V: value}, options.Replace().SetUpsert(true))
	return err
}

func del(ctx context.Context, c *mongo.Collection, key string) error {
	_, err := c.DeleteOne(ctx, bson.D{{Key: "_id", Value: key}})
	return err
}

// tx is the sdk.Tx a feature receives inside InTx. Its ctx carries the session.
type tx struct {
	ctx  context.Context
	coll *mongo.Collection
}

func (t tx) Get(_ context.Context, key string) ([]byte, error) { return get(t.ctx, t.coll, key) }
func (t tx) Put(_ context.Context, key string, v []byte) error { return put(t.ctx, t.coll, key, v) }
func (t tx) Delete(_ context.Context, key string) error        { return del(t.ctx, t.coll, key) }
