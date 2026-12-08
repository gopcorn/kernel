// cmd/kernelctl/templates.go

package main

// Templates use << >> as delimiters, so Go's own braces need no escaping.

var projectFiles = map[string]string{
	"go.mod":                       goModTmpl,
	".gitignore":                   "go.work\ngo.work.sum\nflags.json\nflags.json.settings.json\n*.db\n*.db-shm\n*.db-wal\n",
	"README.md":                    readmeTmpl,
	"cmd/server/main.go":           mainTmpl,
	"features/hello/hello.go":      featureGo,
	"features/hello/hello_test.go": featureTestGo,
}

const goModTmpl = `module <<.Module>>

go <<.GoVersion>>
<<if .KernelPath>>
require (
	github.com/gopcorn/kernel/kernel v0.0.0
	github.com/gopcorn/kernel/sdk v0.0.0
)

replace github.com/gopcorn/kernel/sdk => <<.KernelPath>>/sdk

replace github.com/gopcorn/kernel/kernel => <<.KernelPath>>/kernel
<<end>>`

const readmeTmpl = `# <<.Module>>

A project on the [gopcorn kernel](https://github.com/gopcorn/kernel).

## Run it

    KERNEL_ADMIN_TOKEN=change-me-please-0123 go run ./cmd/server

    curl -XPOST localhost:8080/v1/hello/say -d '{"name":"world"}'
    curl localhost:8080/readyz

The admin page is at http://localhost:8080/admin/ui (paste the admin token).

## Add a feature

    kernelctl new feature orders
    go test ./...

Each feature is a package under features/ that imports only
github.com/gopcorn/kernel/sdk. Only cmd/server imports the kernel.

## Control it while it runs

    export KERNEL_ADMIN_TOKEN=change-me-please-0123
    kernelctl features
    kernelctl features off hello
    kernelctl features percent hello 10
    kernelctl features tenant hello acme off

Set KERNEL_FLAGS_FILE=flags.json so switches survive a restart.

Before production, replace authenticate in cmd/server/main.go with real sign-in,
and read the kernel's Docs.md for storage, events and the stock binary.
`

const mainTmpl = `// cmd/server/main.go

// Command server runs the kernel with this project's features.
package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gopcorn/kernel/kernel"
	"github.com/gopcorn/kernel/sdk"

	"<<.Module>>/features/hello"
	// kernelctl:imports
)

func main() {
	token := os.Getenv("KERNEL_ADMIN_TOKEN")
	if len(token) < 16 {
		log.Fatal("set KERNEL_ADMIN_TOKEN to a secret of at least 16 characters")
	}
	opts := []kernel.Option{
		kernel.WithAdminToken(token),
		kernel.WithAuthenticate(authenticate),
		kernel.WithTimeout(5 * time.Second),
		kernel.WithMaxInFlight(500),
		kernel.WithCircuitBreaker(kernel.CircuitBreaker{}),
	}
	if path := os.Getenv("KERNEL_FLAGS_FILE"); path != "" {
		opts = append(opts, kernel.WithFlagStore(kernel.NewFileFlags(path)))
	}
	k := kernel.New(opts...)

	must(k.Use(hello.Feature{}))
	// kernelctl:features
	must(k.Start())

	addr := os.Getenv("ADDR")
	if addr == "" {
		addr = ":8080"
	}
	srv := k.Server(addr)
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()
	log.Printf("listening on %s", addr)

	stop, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	<-stop.Done()
	k.Drain() // /readyz now says "not ready"; let running requests finish
	ctx, done := context.WithTimeout(context.Background(), 15*time.Second)
	defer done()
	_ = srv.Shutdown(ctx)
}

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

// authenticate maps an HTTP request to a Caller. This one treats everybody as
// anonymous, so only Public operations work. Replace it with your sign-in:
// verify the credential, then return sdk.Caller{Kind: sdk.EndUser,
// Subject: userID, Tenant: tenantID}.
func authenticate(r *http.Request) sdk.Caller {
	return sdk.Caller{}
}
`

const featureGo = `// features/<<.Feature>>/<<.Feature>>.go

// Package <<.Feature>> is a feature of the kernel. It imports only the sdk.
package <<.Feature>>

import (
	"context"

	"github.com/gopcorn/kernel/sdk"
)

// Feature is what the kernel loads.
type Feature struct{}

func (Feature) Name() string    { return "<<.Feature>>" }
func (Feature) Version() string { return "0.1.0" }

type sayRequest struct {
	Name string ` + "`json:\"name\"`" + `
}

// Validate is called by sdk.JSON; an error becomes a 422 answer.
func (r *sayRequest) Validate() error {
	if r.Name == "" {
		return sdk.Err(422, "invalid_request", "name is required")
	}
	return nil
}

type sayResponse struct {
	Message string ` + "`json:\"message\"`" + `
}

func (Feature) Init(h sdk.Host) error {
	h.Handle(sdk.Op{
		Name:     "say",
		Access:   sdk.Public, // Public | User | Admin | Internal: always set it
		// Requires: []string{"<<.Feature>>:write"}, // with User or Admin: scopes the caller must also hold
		Request:  sayRequest{},
		Response: sayResponse{},
		Handle: sdk.JSON(func(ctx context.Context, r sdk.Request, in sayRequest) (sayResponse, error) {
			h.Log().InfoContext(ctx, "say", "name", in.Name)
			return sayResponse{Message: "<<.Title>>, " + in.Name}, nil
		}),
	})
	return nil
}
`

const featureTestGo = `// features/<<.Feature>>/<<.Feature>>_test.go

package <<.Feature>>

import (
	"context"
	"strings"
	"testing"

	"github.com/gopcorn/kernel/sdk"
	"github.com/gopcorn/kernel/sdk/sdktest"
)

func TestSay(t *testing.T) {
	h := sdktest.New(t, Feature{})
	res := h.Do(context.Background(), "say", sdk.Caller{}, []byte(` + "`{\"name\":\"Sam\"}`" + `))
	if res.Status != 200 || !strings.Contains(string(res.Body), "Sam") {
		t.Fatalf("status %d, body %s", res.Status, res.Body)
	}
}

func TestSayNeedsAName(t *testing.T) {
	h := sdktest.New(t, Feature{})
	res := h.Do(context.Background(), "say", sdk.Caller{}, []byte(` + "`{}`" + `))
	if res.Status != 422 {
		t.Fatalf("status %d, want 422", res.Status)
	}
}
`
