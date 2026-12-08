// client/version.go

package client

import (
	kernelv1 "github.com/gopcorn/kernel/proto/kernelv1"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// helloVersionField is the number of HelloRequest.version in kernel.proto.
//
// The version is set by its field number, not with the generated field, so
// that this module also builds against proto v0.1.1, which does not have it.
// There the value goes as an unknown field; a kernel that knows the field
// reads it, and an older kernel ignores it.
const helloVersionField = 7

// setHelloVersion puts the version of a feature in its hello. An empty
// version sends nothing.
func setHelloVersion(req *kernelv1.HelloRequest, version string) {
	if version == "" {
		return
	}
	m := req.ProtoReflect()
	if fd := m.Descriptor().Fields().ByNumber(helloVersionField); fd != nil {
		m.Set(fd, protoreflect.ValueOfString(version))
		return
	}
	b := protowire.AppendTag(nil, helloVersionField, protowire.BytesType)
	b = protowire.AppendString(b, version)
	m.SetUnknown(append(m.GetUnknown(), b...))
}
