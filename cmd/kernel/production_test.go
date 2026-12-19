// cmd/kernel/production_test.go

package main

import (
	"maps"
	"strings"
	"testing"
)

func envOf(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

// A fully safe production setup: TLS, a separate admin address, tokens in a
// file, and a socket with a secret.
var safe = facts{tls: true, adminSeparate: true, socket: "/run/kernel/k.sock"}
var safeEnv = map[string]string{"KERNEL_ENV": "production", "KERNEL_SOCKET_TOKEN_FILE": "/etc/kernel/socket.secret", "KERNEL_ADMIN_TOKENS_FILE": "/etc/kernel/tokens.json", "DATABASE_URL": "postgres://db/x"}

func copyEnv(m map[string]string, extra map[string]string) map[string]string {
	out := map[string]string{}
	maps.Copy(out, m)
	maps.Copy(out, extra)
	return out
}

func TestProductionAcceptsASafeSetup(t *testing.T) {
	prod, err := checkEnvironment(envOf(safeEnv), safe)
	if err != nil || !prod {
		t.Fatalf("production=%v err=%v", prod, err)
	}
	// No socket: no socket secret is needed.
	f := safe
	f.socket = ""
	if _, err := checkEnvironment(envOf(copyEnv(safeEnv, map[string]string{"KERNEL_SOCKET_TOKEN_FILE": ""})), f); err != nil {
		t.Fatalf("no socket: %v", err)
	}
}

// Each unsafe setting alone stops startup, and the message names the fix.
func TestProductionRefusesEachUnsafeSetting(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		f    facts
		want string
	}{
		{"plain HTTP", nil, facts{tls: false, adminSeparate: true, socket: safe.socket}, "KERNEL_TLS_CERT"},
		{"admin on the public listener", nil, facts{tls: true, adminSeparate: false, socket: safe.socket}, "KERNEL_ADMIN_ADDR"},
		{"the single admin token", map[string]string{"KERNEL_ADMIN_TOKEN": "a-long-admin-token-0123456789"}, safe, "KERNEL_ADMIN_TOKENS_FILE"},
		{"a socket with no secret", map[string]string{"KERNEL_SOCKET_TOKEN_FILE": ""}, safe, "KERNEL_SOCKET_TOKEN_FILE"},
		{"shared MariaDB SQL", map[string]string{"KERNEL_MARIADB_SQL": "shared"}, safe, "KERNEL_MARIADB_SQL"},
		{"MariaDB with no outbox", map[string]string{"MARIADB_DSN": "root:pw@tcp(db)/", "KERNEL_MARIADB_SECRET": "x"}, safe, "KERNEL_MARIADB_OUTBOX"},
		{"MariaDB with stored passwords", map[string]string{"MARIADB_DSN": "root:pw@tcp(db)/", "KERNEL_MARIADB_OUTBOX": "on"}, safe, "KERNEL_MARIADB_SECRET"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := checkEnvironment(envOf(copyEnv(safeEnv, c.env)), c.f)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want an error naming %s, got %v", c.want, err)
			}
		})
	}
}

// Every problem is listed at once.
func TestProductionListsAllProblems(t *testing.T) {
	env := map[string]string{"KERNEL_ENV": "production", "KERNEL_ADMIN_TOKEN": "a-long-admin-token-0123456789", "KERNEL_MARIADB_SQL": "shared"}
	_, err := checkEnvironment(envOf(env), facts{socket: "/run/k.sock"})
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, want := range []string{"KERNEL_TLS_CERT", "KERNEL_ADMIN_ADDR", "KERNEL_ADMIN_TOKENS_FILE", "KERNEL_SOCKET_TOKEN_FILE", "KERNEL_MARIADB_SQL"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not mention %s:\n%v", want, err)
		}
	}
}

// Outside production nothing is checked, so nothing changes for existing users.
func TestOutsideProductionNothingIsChecked(t *testing.T) {
	for _, v := range []string{"", "development"} {
		env := map[string]string{"KERNEL_ENV": v, "KERNEL_ADMIN_TOKEN": "a-long-admin-token-0123456789", "KERNEL_MARIADB_SQL": "shared"}
		prod, err := checkEnvironment(envOf(env), facts{socket: "/run/k.sock"})
		if prod || err != nil {
			t.Errorf("KERNEL_ENV=%q: production=%v err=%v", v, prod, err)
		}
	}
}

// A typo must not switch the checks off.
func TestUnknownEnvironmentIsRefused(t *testing.T) {
	for _, v := range []string{"prod", "Production", "staging"} {
		if _, err := checkEnvironment(envOf(map[string]string{"KERNEL_ENV": v}), safe); err == nil {
			t.Errorf("KERNEL_ENV=%q was accepted", v)
		}
	}
}

func TestAdminTokenLength(t *testing.T) {
	if err := checkAdminToken(""); err != nil {
		t.Fatalf("an unset token is allowed: %v", err)
	}
	if err := checkAdminToken("short-token-15ch"); err != nil { // 16 characters
		t.Fatalf("16 characters: %v", err)
	}
	err := checkAdminToken("short-token-15c") // 15 characters
	if err == nil || !strings.Contains(err.Error(), "16 characters") || !strings.Contains(err.Error(), "KERNEL_ADMIN_TOKENS_FILE") {
		t.Fatalf("15 characters: %v", err)
	}
}

func TestProductionDefaultsFillOnlyEmptyLimits(t *testing.T) {
	env := map[string]string{"KERNEL_MAX_IN_FLIGHT": "50"}
	set := applyProductionDefaults(func(k string) string { return env[k] }, func(k, v string) error { env[k] = v; return nil })
	if env["KERNEL_RATE_LIMIT"] != "100:200" || env["KERNEL_MAX_IN_FLIGHT"] != "50" {
		t.Fatalf("env: %v", env)
	}
	if len(set) != 1 || set[0] != "KERNEL_RATE_LIMIT=100:200" {
		t.Fatalf("reported: %v", set)
	}
	// "off" is a value the operator chose: it is left alone.
	env = map[string]string{"KERNEL_RATE_LIMIT": "off", "KERNEL_MAX_IN_FLIGHT": "off"}
	if set := applyProductionDefaults(func(k string) string { return env[k] }, func(k, v string) error { env[k] = v; return nil }); len(set) != 0 {
		t.Fatalf("off must stay off: %v", set)
	}
}

func TestRateLimitOffMeansNoDefaultRule(t *testing.T) {
	rl, err := parseRateLimits("off", "")
	if err != nil || rl != nil {
		t.Fatalf("off: %v %v", rl, err)
	}
	rl, err = parseRateLimits("off", "echo.say=5:10")
	if err != nil || rl == nil || rl.Default.PerSecond != 0 || rl.Ops["echo.say"].PerSecond != 5 {
		t.Fatalf("off with an operation rule: %+v %v", rl, err)
	}
}

// MariaDB in production needs a durable outbox, or an operator who accepts lost events.
func TestProductionMariaDBEvents(t *testing.T) {
	base := map[string]string{"MARIADB_DSN": "root:pw@tcp(db)/", "KERNEL_MARIADB_SECRET": "x"}
	for name, extra := range map[string]map[string]string{
		"outbox on":     {"KERNEL_MARIADB_OUTBOX": "on"},
		"at-most-once":  {"KERNEL_EVENTS": "at-most-once"},
		"another store": {"MARIADB_DSN": "", "KERNEL_MARIADB_SECRET": ""}, // DATABASE_URL of safeEnv stays
	} {
		if _, err := checkEnvironment(envOf(copyEnv(copyEnv(safeEnv, base), extra)), safe); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestProductionChecksTheConfigSections(t *testing.T) {
	cases := map[string]struct {
		file string
		env  map[string]string
		want string // "" means no problem
	}{
		"fine":                 {"log: {file: {mode: '0640'}}\nmetrics: {address: '10.0.0.5:9100'}\n", nil, ""},
		"log readable by all":  {"log: {file: {mode: '0644'}}\n", nil, "log.file.mode 0644"},
		"log mode from env":    {"", map[string]string{"KERNEL_LOG_FILE_MODE": "0666"}, "log.file.mode 0666"},
		"metrics on every nic": {"metrics: {address: ':9100'}\n", nil, "metrics.address"},
		"metrics 0.0.0.0":      {"metrics: {address: '0.0.0.0:9100'}\n", nil, "metrics.address"},
		"metrics loopback":     {"metrics: {address: '127.0.0.1:9100'}\n", nil, ""},
		"stop timeout":         {"runners: {stop_timeout: 45s}\n", nil, "runners.stop_timeout"},
		"stop timeout env":     {"", map[string]string{"KERNEL_RUNNERS_STOP_TIMEOUT": "1m"}, "runners.stop_timeout"},
		"per feature timeout":  {"runners: {per_feature: {orders: {stop_timeout: 2m}}}\n", nil, "per_feature.orders"},
		"temporal without tls": {"temporal: {enabled: true}\n", nil, "temporal.tls.enabled"},
		"temporal with tls":    {"temporal: {enabled: true, tls: {enabled: true}}\n", nil, ""},
		"temporal off":         {"temporal: {enabled: false}\n", nil, ""},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			got := configProblems(load(t, c.file), envOf(c.env))
			joined := strings.Join(got, "\n")
			if (c.want == "") != (len(got) == 0) || (c.want != "" && !strings.Contains(joined, c.want)) {
				t.Fatalf("problems = %q, want %q", joined, c.want)
			}
		})
	}
	// They reach the production refusal and are listed with the other problems.
	_, err := checkEnvironment(envOf(safeEnv), facts{tls: true, adminSeparate: true, socket: safe.socket, config: []string{"metrics.address \":9100\" listens on every interface"}})
	if err == nil || !strings.Contains(err.Error(), "metrics.address") {
		t.Fatalf("got %v", err)
	}
}

// Memory storage in production: the data is lost at a restart, and with a second
// instance each one has its own copy.
func TestProductionRefusesMemoryStorage(t *testing.T) {
	noStore := copyEnv(safeEnv, map[string]string{"DATABASE_URL": ""})
	if _, err := checkEnvironment(envOf(noStore), safe); err == nil || !strings.Contains(err.Error(), "keeps data in memory") {
		t.Fatalf("no storage: err = %v", err)
	}
	for _, name := range []string{"DATABASE_URL", "MARIADB_DSN", "SQLITE_DIR", "MONGODB_URI"} {
		env := copyEnv(noStore, map[string]string{name: "x", "KERNEL_MARIADB_SECRET": "x", "KERNEL_MARIADB_OUTBOX": "on"})
		if _, err := checkEnvironment(envOf(env), safe); err != nil {
			t.Errorf("%s set: %v", name, err)
		}
	}
	if _, err := checkEnvironment(envOf(copyEnv(noStore, map[string]string{"KERNEL_STORAGE": "memory"})), safe); err != nil {
		t.Errorf("KERNEL_STORAGE=memory: %v", err)
	}
	if _, err := checkEnvironment(envOf(map[string]string{}), facts{}); err != nil {
		t.Errorf("development mode must not check: %v", err)
	}
}

func TestRateScopeWarning(t *testing.T) {
	env := func(m map[string]string) func(string) string { return envOf(m) }
	if w := rateScopeWarning(env(map[string]string{"KERNEL_RATE_LIMIT": "100:200"}), true); !strings.Contains(w, "KERNEL_RATE_LIMIT_SCOPE=shared") {
		t.Errorf("production, local scope: %q", w)
	}
	for name, c := range map[string]struct {
		m    map[string]string
		prod bool
	}{
		"development":  {map[string]string{"KERNEL_RATE_LIMIT": "100:200"}, false},
		"no limit":     {map[string]string{}, true},
		"limit off":    {map[string]string{"KERNEL_RATE_LIMIT": "off"}, true},
		"shared scope": {map[string]string{"KERNEL_RATE_LIMIT": "100:200", "KERNEL_RATE_LIMIT_SCOPE": "shared"}, true},
	} {
		if w := rateScopeWarning(env(c.m), c.prod); w != "" {
			t.Errorf("%s: %q", name, w)
		}
	}
}
