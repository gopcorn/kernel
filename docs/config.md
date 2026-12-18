# Config

The kernel can read its settings from a YAML file, and the file can be compiled
into the binary. Environment variables still work exactly as before. With no
file and no new variables the kernel behaves as it always did.

## Layers

Lowest first. A higher layer wins, key by key.

1. Built-in defaults of each part (what the code does without any setting).
2. The file compiled into the binary (`cmd/kernel/kernel.default.yaml`, replaced at build time).
3. A file named by `-config` or `KERNEL_CONFIG`.
4. Environment variables, and `FEATURE_*` variables for feature sections.
5. Flags.

## File format

```yaml
settings:                  # any variable the kernel binary reads from the environment
  KERNEL_ADDR: ":8080"
  KERNEL_RATE_LIMIT: "100:200"
  DATABASE_URL_FILE: /run/secrets/database-url

log:      {}               # see docs/logging.md
metrics:  {}               # see docs/metrics.md
runners:  {}               # see docs/runners.md
temporal: {}               # see docs/temporal.md

features:                  # one section for each feature
  payments:
    base_url: https://api.example.com
    timeout: 10s
    consumer_key_env: MPESA_KEY
```

A section the kernel does not know stops startup, and so does an unknown key in
a known section. A name in `settings:` is an environment variable name; the
file is a layer under the environment, so a variable that is set wins. `NAME`
and `NAME_FILE` count as one setting.

## No secrets in the file

A file is compiled into a binary and copied around, so it never holds a secret.
A key whose name ends in `secret`, `password`, `token`, `api_key`, `private_key`
or `credential`, or a secret setting such as `DATABASE_URL`, is refused when
given as a value. Name where the secret comes from: add `_env` (an environment
variable) or `_file` (a file) to the key, or use the `NAME_FILE` setting.

## Config for a feature

```go
type Config struct {
	BaseURL string           `yaml:"base_url"`
	Timeout time.Duration    `yaml:"timeout"`
	Key     sdk.SecretString `yaml:"consumer_key"` // from consumer_key_env or consumer_key_file in the file
}

func (c *Config) Validate() error { ... } // optional

func (f Feature) Init(h sdk.Host) error {
	cfg := Config{Timeout: 10 * time.Second} // defaults
	if err := h.Config(&cfg); err != nil {
		return err
	}
	...
}
```

A feature sees only `features.<its name>`. Unknown keys are errors. A missing
section leaves your defaults alone. `sdk.SecretString` prints as `***`; read it
with `.Value()`. One key can be set from the environment as
`FEATURE_PAYMENTS__TIMEOUT=5s` (a double underscore for each level). Values are
read at startup; change one by restarting.

In a features process, pass the same loader to `client.Config.FeatureConfig`.
`kernelctl new project` writes `cmd/features/features.yaml` and the code for it.
In tests, use `sdktest.New(t, Feature{}, sdktest.WithConfig(Config{...}))`.

## Compile the file into the binary

```sh
kernelctl config check prod.yaml            # the checks the kernel makes at startup
kernelctl build --config prod.yaml -o bin/kernel
./bin/kernel -version                       # v1.4.0 (config 3f9a1c0b77d2)
./bin/kernel -print-config                  # each value and the layer it came from; secrets hidden
```

`kernelctl build` uses `go build -overlay` to swap the embedded file for this
one build, so no source is changed. It then runs the new binary with
`-check-config` and removes it if the config is not valid. `--seal` makes the
file's values win over the environment and ignores `-config` and `FEATURE_*`;
secrets and addresses still come from the environment.

In the embedded layout (`kernelctl new project --embedded`) the program has
`//go:embed kernel.yaml` and passes the result to `kernel.WithConfig`.

## Leave batteries out of the binary

The ready-made kernel links every battery. If you use one database and one
broker, leave the rest out: the binary is smaller, and it has less code to
patch.

```sh
kernelctl build --config kernel.yaml --without mongodb,sqlite,kafka,rabbitmq,nats,streams,temporal,otel -o kernel
./kernel -version     # dev (config 87efc351a67d) without: kafka, mongodb, nats, ...
```

You can leave out `kafka`, `mongodb`, `nats`, `otel`, `rabbitmq`, `sqlite`,
`streams` and `temporal` (they are Go build tags `without_<name>`; plain
`go build -tags without_kafka ./cmd/kernel` works too). Postgres, MariaDB and
Redis cannot be left out: the kernel's own storage, events and cache use them.

A setting for a battery that is not in the binary stops startup with a message
that says so (`MONGODB_URI is set, but this kernel was built without mongodb`).
`kernelctl build` also refuses a config with `temporal.enabled: true` and
`--without temporal`.

Size of `cmd/kernel` on macOS arm64 (Go 1.27, no other flags):

| Build | Size |
| --- | --- |
| everything | 72.5 MB |
| without `temporal` | 59.4 MB (-13.1) |
| without `sqlite` | 66.7 MB (-5.8) |
| without `mongodb` | 68.4 MB (-4.1) |
| without `kafka` | 70.9 MB (-1.6) |
| without `otel` | 71.5 MB (-1.0) |
| all eight left out | 41.9 MB |

`make lean` builds and vets the smallest binary, so that the tags keep working.

