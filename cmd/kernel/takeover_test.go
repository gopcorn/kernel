// cmd/kernel/takeover_test.go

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

// After the kernel has started, a hello for a running feature is the way a
// redeployed process takes it over, so the socket secret is what keeps a
// stranger out. A hello with no secret or a wrong one, for the same feature on
// the same features socket as the owner, is refused and the owner keeps it.
func TestHelloWithoutTheSecretCannotTakeARunningFeature(t *testing.T) {
	dir := shortDir(t)
	kSock := filepath.Join(dir, "k.sock")
	ownerSock := filepath.Join(dir, "owner.sock")
	secretFile := filepath.Join(dir, "secret")
	const secretValue = "a-socket-secret-0123456789"
	if err := os.WriteFile(secretFile, []byte(secretValue+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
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

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		client.Run(ctx, client.Config{KernelSocket: kSock, OwnSocket: ownerSock, SocketSecretFile: secretFile, Log: quietLog()}, labelled{"svc", "owner"})
		close(done)
	}()
	t.Cleanup(func() { cancel(); <-done })
	if err := awaitFeatures(context.Background(), k, s, 1, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}

	conn, err := grpc.NewClient("unix://"+kSock, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	kc := kernelv1.NewKernelClient(conn)
	hctx, hcancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer hcancel()

	for name, c := range map[string]context.Context{
		"no secret":    hctx,
		"wrong secret": metadata.AppendToOutgoingContext(hctx, socketSecretKey, "wrong-secret-0123456789"),
	} {
		// The same features socket as the owner: the "same place, redeployed" case.
		_, err := kc.Hello(c, &kernelv1.HelloRequest{Feature: "svc", FeaturesSocket: ownerSock})
		if status.Code(err) != codes.Unauthenticated {
			t.Errorf("%s: want Unauthenticated, got %v", name, err)
		}
	}
	if r := who(k, "svc"); string(r.Body) != "owner" {
		t.Fatalf("the owner must keep its feature: %q", r.Body)
	}
}
