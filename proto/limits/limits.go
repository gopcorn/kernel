// Package limits holds the size limits of the socket between the kernel and a
// features process. Both sides use them, so a message that one side may send is
// one that the other side may receive. The values are stable from version 1.0.0.
package limits

const (
	// MaxMessageBytes is the largest gRPC message in either direction. The gRPC
	// default is 4 MiB, which a query of 10,000 rows can pass.
	MaxMessageBytes = 16 << 20

	// MaxQueryBytes is the most that one Query sends back. It is lower than
	// MaxMessageBytes, so a result that is too large gets a clear error from the
	// kernel and not a transport error.
	MaxQueryBytes = 8 << 20
)
