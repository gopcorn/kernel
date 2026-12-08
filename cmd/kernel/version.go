package main

import (
	kernelv1 "github.com/gopcorn/kernel/proto/kernelv1"
	"google.golang.org/protobuf/encoding/protowire"
)

// helloVersionField is the number of HelloRequest.version in kernel.proto.
//
// The version is read by its field number, not with the generated getter, so
// that this command also builds against proto v0.1.1, which does not have the
// field. There the value arrives as an unknown field.
const helloVersionField = 7

// helloVersion returns the version that a features process sent for one
// feature, or "" when it sent none.
func helloVersion(req *kernelv1.HelloRequest) string {
	m := req.ProtoReflect()
	if fd := m.Descriptor().Fields().ByNumber(helloVersionField); fd != nil {
		return m.Get(fd).String()
	}
	b := m.GetUnknown()
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return ""
		}
		b = b[n:]
		if num == helloVersionField && typ == protowire.BytesType {
			v, n := protowire.ConsumeString(b)
			if n < 0 {
				return ""
			}
			return v
		}
		n = protowire.ConsumeFieldValue(num, typ, b)
		if n < 0 {
			return ""
		}
		b = b[n:]
	}
	return ""
}
