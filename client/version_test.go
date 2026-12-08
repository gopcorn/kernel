// client/version_test.go

package client

import (
	"testing"

	kernelv1 "github.com/gopcorn/kernel/proto/kernelv1"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

// TestHelloCarriesTheVersion checks the bytes on the wire: field 7 holds the
// version, whichever proto version this module was built with.
func TestHelloCarriesTheVersion(t *testing.T) {
	req := &kernelv1.HelloRequest{Feature: "orders"}
	setHelloVersion(req, "1.2.3")
	b, err := proto.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	got := ""
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			t.Fatal("bad tag")
		}
		b = b[n:]
		if num == helloVersionField && typ == protowire.BytesType {
			v, m := protowire.ConsumeString(b)
			if m < 0 {
				t.Fatal("bad string")
			}
			got = v
		}
		m := protowire.ConsumeFieldValue(num, typ, b)
		if m < 0 {
			t.Fatal("bad value")
		}
		b = b[m:]
	}
	if got != "1.2.3" {
		t.Fatalf("version on the wire: %q, want 1.2.3", got)
	}
}

func TestNoVersionSendsNothing(t *testing.T) {
	req := &kernelv1.HelloRequest{Feature: "orders"}
	setHelloVersion(req, "")
	if len(req.ProtoReflect().GetUnknown()) != 0 {
		t.Fatal("an empty version must send nothing")
	}
}
