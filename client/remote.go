// client/remote.go

package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"sync/atomic"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	kernelv1 "github.com/gopcorn/kernel/proto/kernelv1"
	"github.com/gopcorn/kernel/proto/sqlvalue"
	"github.com/gopcorn/kernel/sdk"
)

// fromStatus turns a gRPC error back into the error a feature expects.
func fromStatus(err error) error {
	if status.Code(err) == codes.NotFound {
		return sdk.ErrNotFound
	}
	if status.Code(err) == codes.Unavailable {
		return sdk.Err(503, "kernel_unavailable", "the kernel is not reachable; this process joins it again when it is back")
	}
	if s, ok := status.FromError(err); ok && s.Code() == codes.Unknown {
		return errors.New(s.Message())
	}
	return err
}

// remoteStore is an sdk.Store that asks the kernel to do the work. Each call
// is its own transaction on the kernel; group several with InTx.
type remoteStore struct {
	feature string
	kernel  kernelv1.KernelClient
	pipe    *atomic.Bool // true when the kernel poisons a transaction after a failed write, so writes can go without waiting
}

func (s remoteStore) Get(ctx context.Context, key string) ([]byte, error) {
	r, err := s.kernel.StoreGet(ctx, &kernelv1.StoreKey{Feature: s.feature, Key: key})
	if err != nil {
		return nil, fromStatus(err)
	}
	return r.GetValue(), nil
}

func (s remoteStore) Put(ctx context.Context, key string, value []byte) error {
	_, err := s.kernel.StorePut(ctx, &kernelv1.StorePutRequest{Feature: s.feature, Key: key, Value: value})
	return fromStatus(err)
}

func (s remoteStore) Delete(ctx context.Context, key string) error {
	_, err := s.kernel.StoreDelete(ctx, &kernelv1.StoreKey{Feature: s.feature, Key: key})
	return fromStatus(err)
}

// InTx opens one transaction on the kernel and runs fn against it. If fn
// returns an error, or panics, the transaction is rolled back.
func (s remoteStore) InTx(ctx context.Context, fn func(sdk.Tx) error) (err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel() // closing the stream also rolls back on the kernel
	stream, err := s.kernel.StoreTx(ctx)
	if err != nil {
		return fromStatus(err)
	}
	if err := stream.Send(&kernelv1.TxRequest{Step: &kernelv1.TxRequest_Begin{Begin: s.feature}}); err != nil {
		return fromStatus(err)
	}
	tx := &remoteTx{stream: stream, pipe: s.pipe != nil && s.pipe.Load()}
	committed := false
	defer func() {
		if p := recover(); p != nil {
			_ = stream.Send(&kernelv1.TxRequest{Step: &kernelv1.TxRequest_Rollback{Rollback: true}})
			panic(p)
		}
		if !committed && err != nil {
			_ = stream.Send(&kernelv1.TxRequest{Step: &kernelv1.TxRequest_Rollback{Rollback: true}})
		}
	}()
	if err := fn(tx); err != nil {
		return err
	}
	if tx.failed != nil {
		return tx.failed
	}
	// The commit goes out at once, behind any writes that have not been answered.
	if err := stream.Send(&kernelv1.TxRequest{Step: &kernelv1.TxRequest_Commit{Commit: true}}); err != nil {
		return fromStatus(err)
	}
	writeErr := tx.drainWrites() // the answers of those writes come first
	final, err := stream.Recv()
	if err != nil {
		return fromStatus(err)
	}
	if !final.GetDone() {
		return fmt.Errorf("unexpected reply while committing")
	}
	if writeErr != nil {
		return writeErr
	}
	if final.GetDoneError() != "" {
		return errors.New(final.GetDoneError())
	}
	committed = true
	_ = stream.CloseSend()
	return nil
}

type remoteTx struct {
	stream  kernelv1.Kernel_StoreTxClient
	pipe    bool  // writes go without waiting for their answer
	pending int   // writes sent whose answers have not been read
	failed  error // the first write that failed: the transaction cannot commit
}

// drainWrites reads the answers of the writes that went without waiting. It
// reads all of them, so the next answer on the stream is the one that the next
// step expects. It returns the first error.
func (t *remoteTx) drainWrites() error {
	var first error
	for t.pending > 0 {
		t.pending--
		r, err := t.stream.Recv()
		if err != nil {
			return fromStatus(err)
		}
		switch {
		case r.GetDone():
			if first == nil {
				first = errors.New(r.GetDoneError())
			}
			t.pending = 0
		case r.GetError() != "" && first == nil:
			first = errors.New(r.GetError())
		}
	}
	if first != nil && t.failed == nil {
		t.failed = first
	}
	return first
}

// write sends a step that has no result besides an error. With a kernel that
// supports it, it does not wait: the error comes with the next step that waits,
// or with the commit, and the transaction cannot commit after it.
func (t *remoteTx) write(req *kernelv1.TxRequest) error {
	if t.failed != nil {
		return t.failed
	}
	if !t.pipe {
		_, err := t.step(req)
		return err
	}
	if err := t.stream.Send(req); err != nil {
		if errors.Is(err, io.EOF) {
			if final, rerr := t.stream.Recv(); rerr == nil && final.GetDoneError() != "" {
				return errors.New(final.GetDoneError())
			}
		}
		return fromStatus(err)
	}
	t.pending++
	return nil
}

func (t *remoteTx) step(req *kernelv1.TxRequest) (*kernelv1.TxReply, error) {
	if t.failed != nil {
		return nil, t.failed
	}
	if err := t.stream.Send(req); err != nil {
		if errors.Is(err, io.EOF) { // the kernel ended the transaction
			if final, rerr := t.stream.Recv(); rerr == nil && final.GetDoneError() != "" {
				return nil, errors.New(final.GetDoneError())
			}
		}
		return nil, fromStatus(err)
	}
	if err := t.drainWrites(); err != nil { // the answers of earlier writes come first
		_, _ = t.stream.Recv() // this step's own answer
		return nil, err
	}
	r, err := t.stream.Recv()
	if err != nil {
		return nil, fromStatus(err)
	}
	if r.GetDone() {
		return nil, errors.New(r.GetDoneError())
	}
	if r.GetError() != "" {
		return nil, errors.New(r.GetError())
	}
	return r, nil
}

func (t *remoteTx) Get(_ context.Context, key string) ([]byte, error) {
	r, err := t.step(&kernelv1.TxRequest{Step: &kernelv1.TxRequest_Get{Get: key}})
	if err != nil {
		return nil, err
	}
	if r.GetNotFound() {
		return nil, sdk.ErrNotFound
	}
	return r.GetValue(), nil
}

func (t *remoteTx) Put(_ context.Context, key string, value []byte) error {
	return t.write(&kernelv1.TxRequest{Step: &kernelv1.TxRequest_Put{Put: &kernelv1.TxPut{Key: key, Value: value}}})
}

func (t *remoteTx) Delete(_ context.Context, key string) error {
	return t.write(&kernelv1.TxRequest{Step: &kernelv1.TxRequest_Delete{Delete: key}})
}

// remoteKeys is the sdk.KeyHandle for one declared space.
type remoteKeys struct {
	feature, space string
	kernel         kernelv1.KernelClient
}

func (k remoteKeys) Get(ctx context.Context, key string) ([]byte, bool, error) {
	r, err := k.kernel.CacheGet(ctx, &kernelv1.CacheKey{Feature: k.feature, Space: k.space, Key: key})
	if err != nil {
		return nil, false, fromStatus(err)
	}
	return r.GetValue(), r.GetOk(), nil
}

func (k remoteKeys) Set(ctx context.Context, key string, value []byte) error {
	_, err := k.kernel.CacheSet(ctx, &kernelv1.CacheSetRequest{Feature: k.feature, Space: k.space, Key: key, Value: value})
	return fromStatus(err)
}

func (k remoteKeys) Delete(ctx context.Context, key string) error {
	_, err := k.kernel.CacheDelete(ctx, &kernelv1.CacheKey{Feature: k.feature, Space: k.space, Key: key})
	return fromStatus(err)
}

// remoteCache is the raw sdk.Cache. A feature normally uses Keys/Key instead.
type remoteCache struct {
	feature string
	kernel  kernelv1.KernelClient
}

func (c remoteCache) Get(ctx context.Context, space, key string) ([]byte, bool, error) {
	return remoteKeys{c.feature, space, c.kernel}.Get(ctx, key)
}
func (c remoteCache) Set(ctx context.Context, space, key string, v []byte) error {
	return remoteKeys{c.feature, space, c.kernel}.Set(ctx, key, v)
}
func (c remoteCache) Delete(ctx context.Context, space, key string) error {
	return remoteKeys{c.feature, space, c.kernel}.Delete(ctx, key)
}

// remoteBus publishes through the kernel. Subscribe records the topic and the
// handler; the topics go to the kernel in Hello and events come back as Event.
type remoteBus struct {
	h *host
}

func (b remoteBus) Publish(ctx context.Context, e sdk.Event) error {
	_, err := b.h.kernel.Publish(ctx, &kernelv1.PublishRequest{Feature: b.h.name, Topic: e.Topic, Payload: e.Payload})
	return fromStatus(err)
}

func (b remoteBus) Subscribe(topic string, fn sdk.EventHandler) {
	b.h.subs[topic] = append(b.h.subs[topic], fn)
}

// readMigrations copies a feature's migration files so Hello can carry them.
func readMigrations(fsys fs.FS) ([]*kernelv1.MigrationFile, error) {
	var out []*kernelv1.MigrationFile
	err := fs.WalkDir(fsys, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(fsys, path)
		if err != nil {
			return err
		}
		out = append(out, &kernelv1.MigrationFile{Name: path, Content: data})
		return nil
	})
	return out, err
}

func keySpaceInfo(s sdk.KeySpace) *kernelv1.KeySpaceInfo {
	return &kernelv1.KeySpaceInfo{Name: s.Name, TtlNanos: int64(s.TTL / time.Nanosecond), Persistent: s.Persistent}
}

// remoteTx is also an sdk.SQL: the statements run on the kernel, on the
// transaction's own connection.
var _ sdk.SQL = (*remoteTx)(nil)

func sqlStatement(query string, args []any) (*kernelv1.SqlStatement, error) {
	st := &kernelv1.SqlStatement{Query: query}
	for _, a := range args {
		v, err := sqlvalue.Encode(a)
		if err != nil {
			return nil, err
		}
		st.Args = append(st.Args, v)
	}
	return st, nil
}

func (t *remoteTx) Exec(_ context.Context, query string, args ...any) (int64, error) {
	st, err := sqlStatement(query, args)
	if err != nil {
		return 0, err
	}
	r, err := t.step(&kernelv1.TxRequest{Step: &kernelv1.TxRequest_Exec{Exec: st}})
	if err != nil {
		return 0, err
	}
	return r.GetRowsAffected(), nil
}

func (t *remoteTx) Query(_ context.Context, query string, args ...any) (sdk.Rows, error) {
	st, err := sqlStatement(query, args)
	if err != nil {
		return nil, err
	}
	r, err := t.step(&kernelv1.TxRequest{Step: &kernelv1.TxRequest_Query{Query: st}})
	if err != nil {
		return nil, err
	}
	return &remoteRows{cols: r.GetColumns(), rows: r.GetRows(), at: -1}, nil
}

func (t *remoteTx) QueryRow(ctx context.Context, query string, args ...any) sdk.Row {
	rows, err := t.Query(ctx, query, args...)
	if err != nil {
		return errRow{err}
	}
	return &remoteRow{rows: rows.(*remoteRows)}
}

// remoteRows holds all rows of one query. The kernel read them already, so
// Close has nothing to free.
type remoteRows struct {
	cols []string
	rows []*kernelv1.SqlRow
	at   int
}

func (r *remoteRows) Next() bool { r.at++; return r.at < len(r.rows) }
func (r *remoteRows) Err() error { return nil }
func (r *remoteRows) Close()     {}

// Columns names the columns, like sql.Rows.Columns.
func (r *remoteRows) Columns() ([]string, error) { return r.cols, nil }

func (r *remoteRows) Scan(dest ...any) error {
	if r.at < 0 || r.at >= len(r.rows) {
		return errors.New("sql: Scan called without Next")
	}
	vals := r.rows[r.at].GetValues()
	if len(dest) != len(vals) {
		return fmt.Errorf("sql: expected %d destination arguments in Scan, not %d", len(vals), len(dest))
	}
	for i, d := range dest {
		if err := sqlvalue.Assign(d, sqlvalue.Decode(vals[i])); err != nil {
			return fmt.Errorf("sql: column %d: %w", i, err)
		}
	}
	return nil
}

// remoteRow is the Row of QueryRow: the first row, or sdk.ErrNotFound.
type remoteRow struct{ rows *remoteRows }

func (r *remoteRow) Scan(dest ...any) error {
	if !r.rows.Next() {
		return sdk.ErrNotFound
	}
	return r.rows.Scan(dest...)
}

type errRow struct{ err error }

func (r errRow) Scan(...any) error { return r.err }
