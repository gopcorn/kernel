package main

import (
	"testing"

	kernelv1 "github.com/gopcorn/kernel/proto/kernelv1"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

// TestHelloVersion decodes a hello that has field 7 on the wire, as a
// features process sends it, whichever proto version this command uses.
func TestHelloVersion(t *testing.T) {
	b, err := proto.Marshal(&kernelv1.HelloRequest{Feature: "orders"})
	if err != nil {
		t.Fatal(err)
	}
	b = protowire.AppendTag(b, helloVersionField, protowire.BytesType)
	b = protowire.AppendString(b, "1.2.3")
	var req kernelv1.HelloRequest
	if err := proto.Unmarshal(b, &req); err != nil {
		t.Fatal(err)
	}
	if got := helloVersion(&req); got != "1.2.3" {
		t.Fatalf("version %q, want 1.2.3", got)
	}
	if got := helloVersion(&kernelv1.HelloRequest{Feature: "orders"}); got != "" {
		t.Fatalf("no version: got %q", got)
	}
}
