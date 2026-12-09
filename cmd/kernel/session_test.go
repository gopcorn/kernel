// cmd/kernel/session_test.go

package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/gopcorn/kernel/kernel"
	kernelv1 "github.com/gopcorn/kernel/proto/kernelv1"
)

// Two features processes each say hello for one feature. Neither can use the
// store, the cache, the bus or the identity of the other, and a stranger with
// no session can use nothing.
func TestSessionsKeepFeaturesProcessesApart(t *testing.T) {
	dir, err := os.MkdirTemp("", "ks")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	kSock := filepath.Join(dir, "k.sock")
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	k := kernel.New(kernel.WithLogger(quiet))
	s := &socketServer{k: k, hellos: make(chan remoteFeature, 4)}
	gs, err := listenSocket(kSock, s, quiet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gs.GracefulStop)
	conn, err := grpc.NewClient("unix://"+kSock, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	kc := kernelv1.NewKernelClient(conn)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	hello := func(feature, session string) string {
		c := ctx
		if session != "" {
			c = metadata.AppendToOutgoingContext(ctx, sessionKey, session)
		}
		r, err := kc.Hello(c, &kernelv1.HelloRequest{Feature: feature, FeaturesSocket: filepath.Join(dir, feature+".sock")})
		if err != nil {
			t.Fatalf("hello %s: %v", feature, err)
		}
		return r.GetSession()
	}
	sessA := hello("alpha", "")
	sessA2 := hello("alpha2", sessA) // a second feature of the same process joins its session
	sessB := hello("beta", "")
	if sessA == "" || sessB == "" || sessA == sessB || sessA2 != sessA {
		t.Fatalf("sessions: A=%q A2=%q B=%q", sessA, sessA2, sessB)
	}
	// Two processes cannot claim one feature name.
	if _, err := kc.Hello(metadata.AppendToOutgoingContext(ctx, sessionKey, sessB), &kernelv1.HelloRequest{Feature: "alpha", FeaturesSocket: filepath.Join(dir, "x.sock")}); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("a second claim of alpha: %v", err)
	}
	if err := awaitFeatures(ctx, k, s, 3, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}

	as := func(session string) context.Context {
		if session == "" {
			return ctx
		}
		return metadata.AppendToOutgoingContext(ctx, sessionKey, session)
	}
	want := func(what string, err error, code codes.Code) {
		t.Helper()
		if got := status.Code(err); got != code {
			t.Errorf("%s: code %v (%v), want %v", what, got, err, code)
		}
	}

	// The owner can use its own feature.
	_, err = kc.StorePut(as(sessA), &kernelv1.StorePutRequest{Feature: "alpha", Key: "k", Value: []byte("v")})
	want("owner put", err, codes.OK)
	v, err := kc.StoreGet(as(sessA), &kernelv1.StoreKey{Feature: "alpha", Key: "k"})
	want("owner get", err, codes.OK)
	if string(v.GetValue()) != "v" {
		t.Errorf("owner read %q", v.GetValue())
	}
	// A feature of the same process is also its own.
	_, err = kc.StorePut(as(sessA), &kernelv1.StorePutRequest{Feature: "alpha2", Key: "k", Value: []byte("v")})
	want("same process, other feature", err, codes.OK)

	// The other process cannot touch it in any way.
	_, err = kc.StoreGet(as(sessB), &kernelv1.StoreKey{Feature: "alpha", Key: "k"})
	want("get of another's store", err, codes.PermissionDenied)
	_, err = kc.StorePut(as(sessB), &kernelv1.StorePutRequest{Feature: "alpha", Key: "k", Value: []byte("x")})
	want("put to another's store", err, codes.PermissionDenied)
	_, err = kc.StoreDelete(as(sessB), &kernelv1.StoreKey{Feature: "alpha", Key: "k"})
	want("delete from another's store", err, codes.PermissionDenied)
	_, err = kc.CacheGet(as(sessB), &kernelv1.CacheKey{Feature: "alpha", Space: "s", Key: "k"})
	want("cache get", err, codes.PermissionDenied)
	_, err = kc.CacheSet(as(sessB), &kernelv1.CacheSetRequest{Feature: "alpha", Space: "s", Key: "k", Value: []byte("x")})
	want("cache set", err, codes.PermissionDenied)
	_, err = kc.CacheDelete(as(sessB), &kernelv1.CacheKey{Feature: "alpha", Space: "s", Key: "k"})
	want("cache delete", err, codes.PermissionDenied)
	_, err = kc.Publish(as(sessB), &kernelv1.PublishRequest{Feature: "alpha", Topic: "t", Payload: []byte("x")})
	want("publish as another feature", err, codes.PermissionDenied)
	_, err = kc.Call(as(sessB), &kernelv1.CallRequest{FromFeature: "alpha", Feature: "beta", Op: "x"})
	want("call as another feature", err, codes.PermissionDenied)
	tx, err := kc.StoreTx(as(sessB))
	if err == nil {
		err = tx.Send(&kernelv1.TxRequest{Step: &kernelv1.TxRequest_Begin{Begin: "alpha"}})
		if err == nil {
			_, err = tx.Recv()
		}
	}
	want("transaction in another's store", err, codes.PermissionDenied)

	// A stranger with no session, or a made-up one, can do nothing.
	_, err = kc.StoreGet(as(""), &kernelv1.StoreKey{Feature: "alpha", Key: "k"})
	want("no session", err, codes.FailedPrecondition)
	_, err = kc.StoreGet(as("0123456789abcdef"), &kernelv1.StoreKey{Feature: "alpha", Key: "k"})
	want("made-up session", err, codes.Unauthenticated)
	_, err = kc.FeatureEnabled(as(""), &kernelv1.FeatureRef{Feature: "alpha"})
	want("feature state without a session", err, codes.FailedPrecondition)
	_, err = kc.FeatureEnabled(as(sessB), &kernelv1.FeatureRef{Feature: "alpha"})
	want("feature state with a session", err, codes.OK)
	// The first process still sees its own data after all the attempts.
	v, err = kc.StoreGet(as(sessA), &kernelv1.StoreKey{Feature: "alpha", Key: "k"})
	if err != nil || string(v.GetValue()) != "v" {
		t.Errorf("owner's data changed: %q %v", v.GetValue(), err)
	}
}
