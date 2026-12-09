// cmd/kernel/socketsecret_test.go

package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/gopcorn/kernel/client"
	"github.com/gopcorn/kernel/kernel"
	kernelv1 "github.com/gopcorn/kernel/proto/kernelv1"
)

func TestSocketSecretIsRequiredInHello(t *testing.T) {
	dir := shortDir(t)
	kSock := filepath.Join(dir, "k.sock")
	secretFile := filepath.Join(dir, "secret")
	os.WriteFile(secretFile, []byte("a-socket-secret-0123456789\n"), 0o600)
	secret, err := loadSocketSecret(secretFile)
	if err != nil {
		t.Fatal(err)
	}
	k := kernel.New(kernel.WithLogger(quietLog()))
	s := &socketServer{k: k, hellos: make(chan remoteFeature, 4), secret: secret}
	gs, err := listenSocket(kSock, s, quietLog())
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
	hello := func(secret string) error {
		c := ctx
		if secret != "" {
			c = metadata.AppendToOutgoingContext(ctx, socketSecretKey, secret)
		}
		_, err := kc.Hello(c, &kernelv1.HelloRequest{Feature: "x" + secret[:min(len(secret), 3)], FeaturesSocket: filepath.Join(dir, "f.sock")})
		return err
	}
	if err := hello(""); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("no secret: %v", err)
	}
	if err := hello("wrong-secret-0123456789"); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("a wrong secret: %v", err)
	}
	if err := hello("a-socket-secret-0123456789"); err != nil {
		t.Fatalf("the right secret: %v", err)
	}
	// A client with the secret file joins; a client without it is refused.
	k2 := kernel.New(kernel.WithLogger(quietLog()))
	s2 := &socketServer{k: k2, hellos: make(chan remoteFeature, 4), secret: secret}
	kSock2 := filepath.Join(dir, "k2.sock")
	gs2, err := listenSocket(kSock2, s2, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gs2.GracefulStop)
	good, bad := make(chan error, 1), make(chan error, 1)
	cctx, ccancel := context.WithCancel(context.Background())
	defer ccancel()
	go func() {
		good <- client.Run(cctx, client.Config{KernelSocket: kSock2, OwnSocket: filepath.Join(dir, "g.sock"), SocketSecretFile: secretFile, Log: quietLog()}, labelled{"svc", "ok"})
	}()
	if err := awaitFeatures(ctx, k2, s2, 1, 5*time.Second); err != nil {
		t.Fatalf("a client with the secret must join: %v", err)
	}
	go func() {
		bad <- client.Run(cctx, client.Config{KernelSocket: kSock2, OwnSocket: filepath.Join(dir, "b.sock"), Log: quietLog()}, labelled{"other", "no"})
	}()
	select {
	case err := <-bad:
		if err == nil {
			t.Fatal("a client without the secret must fail")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a client without the secret must fail at once")
	}
	if _, err := loadSocketSecret(filepath.Join(dir, "nope")); err == nil {
		t.Fatal("a missing file must be refused")
	}
	os.WriteFile(secretFile, []byte("short"), 0o600)
	if _, err := loadSocketSecret(secretFile); err == nil {
		t.Fatal("a short secret must be refused")
	}
	if u, err := parseUIDs("1001, 1002"); err != nil || len(u) != 2 || u[1] != 1002 {
		t.Fatalf("%v %v", u, err)
	}
	if _, err := parseUIDs("root"); err == nil {
		t.Fatal("a name is not a user ID")
	}
}
