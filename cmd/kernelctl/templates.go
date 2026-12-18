// cmd/kernelctl/templates.go

package main

// Templates use << >> as delimiters, so Go's own braces need no escaping.

// projectFiles is the default project: the features run in their own process
// (cmd/features) next to the ready-made kernel. embeddedProjectFiles is the
// older layout, where the kernel is part of your program (cmd/server).
var projectFiles = map[string]string{
	"go.mod":                       goModTmpl,
	".gitignore":                   "go.work\ngo.work.sum\nkernel.env\nflags.json\nflags.json.settings.json\n*.db\n*.db-shm\n*.db-wal\n/features-bin\n",
	"README.md":                    readmeTmpl,
	"cmd/features/main.go":         featuresMainTmpl,
	"cmd/features/features.yaml":   featuresYAMLTmpl,
	"features/hello/hello.go":      featureGo,
	"features/hello/hello_test.go": featureTestGo,
	"auth.example.yaml":            authExampleYAML,
	"kernel.env.example":           kernelEnvExample,
}

var embeddedProjectFiles = map[string]string{
	"go.mod":                       goModTmpl,
	".gitignore":                   "go.work\ngo.work.sum\nflags.json\nflags.json.settings.json\n*.db\n*.db-shm\n*.db-wal\n",
	"README.md":                    embeddedReadmeTmpl,
	"cmd/server/main.go":           mainTmpl,
	"cmd/server/kernel.yaml":       featuresYAMLTmpl,
	"features/hello/hello.go":      featureGo,
	"features/hello/hello_test.go": featureTestGo,
	"auth.example.yaml":            authExampleYAML,
}

const goModTmpl = `module <<.Module>>

go <<.GoVersion>>
<<if .KernelPath>>
require (
	github.com/gopcorn/kernel/sdk v0.0.0
	github.com/gopcorn/kernel/kernel v0.0.0
<<- if not .Embedded>>
	github.com/gopcorn/kernel/client v0.0.0
<<- end>>
)

replace github.com/gopcorn/kernel/sdk => <<.KernelPath>>/sdk

replace github.com/gopcorn/kernel/kernel => <<.KernelPath>>/kernel
<<if not .Embedded>>
replace github.com/gopcorn/kernel/client => <<.KernelPath>>/client

replace github.com/gopcorn/kernel/proto => <<.KernelPath>>/proto
<<end>><<end>>`

const readmeTmpl = `# <<.Module>>

A project on the [gopcorn kernel](https://github.com/gopcorn/kernel).

Your features run in their own process (cmd/features). They talk to the
ready-made kernel over a Unix socket. The kernel keeps the database password,
the broker address and the sign-in settings. Your code does not.

## Run it

Install the ready-made kernel once:

    go install github.com/gopcorn/kernel/cmd/kernel@latest

Start the kernel and your features together:

    kernelctl dev

    curl -XPOST localhost:8080/v1/hello/say -d '{"name":"world"}'
    curl localhost:8080/readyz

The admin page is at http://localhost:8080/admin/ui. In development the admin
token is change-me-please-0123.

Settings of the kernel (database, cache, events, sign-in, limits) are
environment variables. Copy kernel.env.example to kernel.env and set what you
need. kernelctl dev reads it.

## Add a feature

    kernelctl new feature orders
    go test ./...

Each feature is a package under features/ that imports only
github.com/gopcorn/kernel/sdk. Only cmd/features imports the client.

## Run it without kernelctl

    kernel -socket /tmp/shop.sock &
    KERNEL_SOCKET=/tmp/shop.sock FEATURES_SOCKET=/tmp/shop-features.sock go run ./cmd/features

You can start the two programs in any order. If the kernel restarts, the features process joins it again by itself.
You can deploy a new version of the features process while the kernel runs.

## Control it while it runs

    export KERNEL_ADMIN_TOKEN=change-me-please-0123
    kernelctl features
    kernelctl features off hello
    kernelctl features percent hello 10
    kernelctl features tenant hello acme off

Set KERNEL_FLAGS_FILE=flags.json so switches survive a restart.

## Sign-in

Without KERNEL_AUTH_CONFIG everyone is anonymous and only Public operations
work. Copy auth.example.yaml, keep the providers you use, check it, and set
KERNEL_AUTH_CONFIG in kernel.env:

    cp auth.example.yaml auth.yaml
    kernelctl auth check auth.yaml

## What a features process cannot do

- Typed calls (sdk.Provide, sdk.Require) work only between features in the
  same process. Use h.Call or sdk.CallJSON between processes.
- SQL runs on the kernel, on the transaction's own connection. A query sends
  at most 10,000 rows.

Read the documentation at https://gopcorn.github.io for sign-in, storage, events and the settings.
`

const embeddedReadmeTmpl = `# <<.Module>>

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

## Sign-in

Without KERNEL_AUTH_CONFIG everyone is anonymous and only Public operations
work. Copy auth.example.yaml, keep the providers you use, check it, and point
the server at it:

    cp auth.example.yaml auth.yaml
    kernelctl auth check auth.yaml
    KERNEL_AUTH_CONFIG=auth.yaml go run ./cmd/server

Read the documentation at https://gopcorn.github.io for sign-in, storage, events and the stock binary.
`

const kernelEnvExample = `# Settings of the ready-made kernel. Copy this file to kernel.env.
# "kernelctl dev" reads kernel.env. Values already in the environment win.
# Never commit kernel.env.

# KERNEL_ADMIN_TOKEN=change-me-please-0123

# One storage (leave all out for in-memory storage):
# DATABASE_URL=postgres://user:pass@localhost:5432/app?sslmode=disable
# MARIADB_DSN=user:pass@tcp(127.0.0.1:3306)/
# SQLITE_DIR=./data

# A cache:
# REDIS_URL=redis://localhost:6379

# One broker for events:
# KAFKA_BROKERS=localhost:9092
# RABBITMQ_URL=amqp://user:pass@localhost:5672/
# NATS_URL=nats://localhost:4222
# KERNEL_EVENTS=at-most-once   # needed for a broker without Postgres: events can be lost

# Sign-in (see auth.example.yaml) and operation rules:
# KERNEL_AUTH_CONFIG=auth.yaml
# KERNEL_POLICY_FILE=policy.yaml

# Limits:
# KERNEL_RATE_LIMIT=50:100          # each caller, each operation: 50 a second, bursts of 100
# KERNEL_TIMEOUT=5s                 # the longest a handler runs
# KERNEL_MAX_IN_FLIGHT=500          # more requests at one time get 503
`

const authExampleYAML = `# Sign-in providers, tried in order. Each request goes to the first provider
# that recognises its credential, and that provider's answer is final.
# Keep the ones you use, then: kernelctl auth check auth.yaml
providers:
  # Tokens from your identity provider, checked with its public keys.
  - name: idp
    jwt:
      algorithm: RS256
      jwks_url: https://login.example.com/.well-known/jwks.json
      issuer: https://login.example.com
      audience: <<.Module>>
      # claims: {subject: sub, tenant: tenant, scopes: scope, role: role}
      # operator_role: operator

  # API keys for partners and machines, in a file of SHA-256 hashes:
  #   printf %s "$KEY" | shasum -a 256
  # Send kill -HUP to the server after editing it.
  # - name: partners
  #   api_key:
  #     header: X-Api-Key
  #     keys_file: api-keys.yaml

  # An identity set by a gateway in front of this server. The header is
  # ignored, and removed, on requests from anywhere else.
  # - name: gateway
  #   trusted_header:
  #     header: X-Authenticated-User
  #     from_cidrs: [10.0.0.0/8]
`

const featuresMainTmpl = `// cmd/features/main.go

// Command features runs this project's features in their own process and
// connects them to the ready-made kernel over a Unix socket.
package main

import (
	"context"
	_ "embed"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/gopcorn/kernel/client"
	"github.com/gopcorn/kernel/kernel/config"

	"<<.Module>>/features/hello"
	// kernelctl:imports
)

// features.yaml is compiled into the binary. It holds one section for each
// feature (read with h.Config). A file named by FEATURES_CONFIG and FEATURE_*
// environment variables are layers on top of it. Keep secrets out of it: use
// the _env or _file form of a key.
//
//go:embed features.yaml
var featuresYAML []byte

func loadConfig() *config.Config {
	sources := []config.Source{config.Embedded("features.yaml", featuresYAML)}
	if path := os.Getenv("FEATURES_CONFIG"); path != "" {
		s, err := config.File(path)
		if err != nil {
			log.Fatal(err)
		}
		sources = append(sources, s)
	}
	c, err := config.Load(append(sources, config.FromEnv(os.Environ()))...)
	if err != nil {
		log.Fatal(err)
	}
	if err := c.RefuseLiterals(); err != nil {
		log.Fatal(err)
	}
	return c
}

func main() {
	cfg := client.Config{
		FeatureConfig: loadConfig().Feature,
		KernelSocket: os.Getenv("KERNEL_SOCKET"),   // where the kernel listens
		OwnSocket:    os.Getenv("FEATURES_SOCKET"), // where the kernel reaches this process
		// A secret that the kernel asks for (KERNEL_SOCKET_TOKEN_FILE on the kernel). Empty means none.
		SocketSecretFile: os.Getenv("KERNEL_SOCKET_TOKEN_FILE"),
	}
	if cfg.KernelSocket == "" || cfg.OwnSocket == "" {
		log.Fatal("set KERNEL_SOCKET and FEATURES_SOCKET (kernelctl dev sets them for you)")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := client.Run(ctx, cfg,
		hello.Feature{},
		// kernelctl:features
	)
	if err != nil {
		log.Fatal(err)
	}
}
`

const mainTmpl = `// cmd/server/main.go

// Command server runs the kernel with this project's features.
package main

import (
	"context"
	_ "embed"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gopcorn/kernel/kernel"
	"github.com/gopcorn/kernel/kernel/auth"
	"github.com/gopcorn/kernel/kernel/config"

	"<<.Module>>/features/hello"
	// kernelctl:imports
)

// kernel.yaml is compiled into the binary. It holds one section for each
// feature (read with h.Config). A file named by KERNEL_CONFIG and FEATURE_*
// environment variables are layers on top of it. Keep secrets out of it: use
// the _env or _file form of a key.
//
//go:embed kernel.yaml
var kernelYAML []byte

func loadConfig() *config.Config {
	sources := []config.Source{config.Embedded("kernel.yaml", kernelYAML)}
	if path := os.Getenv("KERNEL_CONFIG"); path != "" {
		s, err := config.File(path)
		must(err)
		sources = append(sources, s)
	}
	c, err := config.Load(append(sources, config.FromEnv(os.Environ()))...)
	must(err)
	must(c.RefuseLiterals())
	return c
}

func main() {
	token := os.Getenv("KERNEL_ADMIN_TOKEN")
	if len(token) < 16 {
		log.Fatal("set KERNEL_ADMIN_TOKEN to a secret of at least 16 characters")
	}
	opts := []kernel.Option{
		kernel.WithConfig(loadConfig()),
		kernel.WithAdminTokens(kernel.AdminToken{Name: "admin", Token: token, Scopes: []string{"*"}}),
		kernel.WithTimeout(5 * time.Second),
		kernel.WithMaxInFlight(500),
		kernel.WithCircuitBreaker(kernel.CircuitBreaker{}),
	}
	// Sign-in comes from a config file (see auth.example.yaml), so adding an
	// identity provider, an API key or a gateway needs no code change here.
	if path := os.Getenv("KERNEL_AUTH_CONFIG"); path != "" {
		chain := loadSignIn(path)
		opts = append(opts, kernel.WithAuthenticate(chain.Authenticate), kernel.WithMetrics(chain),
			kernel.WithProtectedHeaders(chain.CredentialHeaders()...)) // no feature can read a key
	} else {
		log.Print("KERNEL_AUTH_CONFIG is not set: everyone is anonymous, so only Public operations work")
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

// loadSignIn builds the sign-in chain from a config file. A mistake in it
// stops the server rather than letting callers in. SIGHUP re-reads API keys.
func loadSignIn(path string) *auth.Chain {
	cfg, err := auth.LoadFile(path)
	must(err)
	chain, err := auth.New(cfg)
	must(err)
	chain.Start(context.Background()) // fetches JWKS keys, then keeps them fresh
	log.Printf("sign-in providers: %v", chain.Names())
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	go func() {
		for range hup {
			if err := chain.Reload(); err != nil {
				log.Printf("sign-in reload failed, old keys kept: %v", err)
			}
		}
	}()
	return chain
}
`

const featureGo = `// features/<<.Feature>>/<<.Feature>>.go

// Package <<.Feature>> is a feature of the kernel. It imports only the sdk.
package <<.Feature>>

import (
	"context"
	"errors"

	"github.com/gopcorn/kernel/sdk"
)

// Feature is what the kernel loads.
type Feature struct{}

// Config is this feature's section of the config file: features.<<.Feature>>.
// An unknown key there stops startup. For a secret use the type
// sdk.SecretString and write the key with _env or _file added.
type Config struct {
	Greeting string ` + "`yaml:\"greeting\"`" + ` // what say answers with; the default is "<<.Title>>"
}

func (Feature) Name() string    { return "<<.Feature>>" }
func (Feature) Version() string { return "0.1.0" }

type sayRequest struct {
	Name string ` + "`json:\"name\"`" + `
}

// Validate is called by sdk.JSON; an error becomes a 422 answer with the
// error text as its message.
func (r *sayRequest) Validate() error {
	if r.Name == "" {
		return errors.New("name is required")
	}
	return nil
}

type sayResponse struct {
	Message string ` + "`json:\"message\"`" + `
}

func (Feature) Init(h sdk.Host) error {
	cfg := Config{Greeting: "<<.Title>>"}
	if err := h.Config(&cfg); err != nil {
		return err
	}
	h.Handle(sdk.Op{
		Name:     "say",
		Access:   sdk.Public, // Public | User | Admin | Internal: always set it
		// Requires: []string{"<<.Feature>>:write"}, // with User or Admin: scopes the caller must also hold
		Request:  sayRequest{},
		Response: sayResponse{},
		Handle: sdk.JSON(func(ctx context.Context, r sdk.Request, in sayRequest) (sayResponse, error) {
			h.Log().InfoContext(ctx, "say", "name", in.Name)
			return sayResponse{Message: cfg.Greeting + ", " + in.Name}, nil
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

func TestSayUsesItsConfig(t *testing.T) {
	h := sdktest.New(t, Feature{}, sdktest.WithConfig(Config{Greeting: "Hi"}))
	res := h.Do(context.Background(), "say", sdk.Caller{}, []byte(` + "`{\"name\":\"Sam\"}`" + `))
	if !strings.HasPrefix(string(res.Body), ` + "`{\"message\":\"Hi, Sam\"`" + `) {
		t.Fatalf("body %s", res.Body)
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

const featuresYAMLTmpl = `# Config that is compiled into the binary: one section for each feature, read with
# h.Config(&cfg). Layers on top, lowest first: this file, a file named by
# FEATURES_CONFIG (KERNEL_CONFIG in the embedded layout), FEATURE_* environment
# variables (FEATURE_HELLO__GREETING=Hi). Never write a secret here: add _env or _file
# to the key (api_key_env: NAME) and use the type sdk.SecretString.
features:
  <<.Feature>>:
    # greeting: <<.Title>>
`
