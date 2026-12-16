module github.com/gopcorn/kernel/client

go 1.27.1

require (
	github.com/gopcorn/kernel/proto v1.1.0
	github.com/gopcorn/kernel/sdk v1.1.0
	google.golang.org/grpc v1.85.0
	google.golang.org/protobuf v1.36.12
)

require (
	golang.org/x/net v0.64.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
	golang.org/x/text v0.44.0 // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20260817212433-ac3dfec99bb1 // indirect
)

retract v1.1.0 // tagged while go.mod still required sdk v1.0.0, which lacks the callback API: it does not build. Use v1.1.1 or later.
