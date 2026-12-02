// client/example/main.go

// Command example runs one tiny feature in its own process.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/gopcorn/kernel/client"
	"github.com/gopcorn/kernel/sdk"
)

// echo has one public operation that answers with the body it was sent.
type echo struct{}

func (echo) Name() string { return "echo" }

func (echo) Init(h sdk.Host) error {
	h.Handle(sdk.Op{
		Name:   "say",
		Access: sdk.Public,
		Handle: func(ctx context.Context, r sdk.Request) sdk.Response {
			return sdk.Response{Status: 200, Body: r.Body}
		},
	})
	return nil
}

func main() {
	kernelSock := flag.String("socket", "", "the kernel's socket")
	ownSock := flag.String("own", "", "this process's socket")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := client.Run(ctx, client.Config{KernelSocket: *kernelSock, OwnSocket: *ownSock}, echo{}); err != nil {
		fmt.Fprintln(os.Stderr, "example:", err)
		os.Exit(1)
	}
}
