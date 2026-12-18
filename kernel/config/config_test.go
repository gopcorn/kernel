package config

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

type payCfg struct {
	BaseURL string           `yaml:"base_url"`
	Timeout time.Duration    `yaml:"timeout"`
	Key     sdk.SecretString `yaml:"key"`
	Retries int              `yaml:"retries"`
}

func (c *payCfg) Validate() error {
	if c.Retries < 0 {
		return sdk.Err(400, "bad", "retries must not be negative")
	}
	return nil
}

func TestLayersLaterWins(t *testing.T) {
	c, err := Load(
		Source{"embedded", []byte("features:\n  pay:\n    base_url: a\n    timeout: 5s\n")},
		Source{"file", []byte("features:\n  pay:\n    timeout: 9s\n")},
	)
	if err != nil {
		t.Fatal(err)
	}
	var got payCfg
	if err := c.Feature("pay")(&got); err != nil {
		t.Fatal(err)
	}
	if got.BaseURL != "a" || got.Timeout != 9*time.Second {
		t.Fatalf("got %+v", got)
	}
	var buf bytes.Buffer
	c.Print(&buf)
	if !strings.Contains(buf.String(), "features.pay.timeout = 9s\t# file") || !strings.Contains(buf.String(), "base_url = a\t# embedded") {
		t.Fatalf("print:\n%s", buf.String())
	}
}

func TestStrictUnknownKey(t *testing.T) {
	c, _ := Load(Source{"f", []byte("features:\n  pay:\n    base_urll: x\n")})
	var got payCfg
	err := c.Feature("pay")(&got)
	if err == nil || !strings.Contains(err.Error(), "base_urll") || !strings.Contains(err.Error(), "line") {
		t.Fatalf("want an error naming the key and the line, got %v", err)
	}
}

func TestMissingSectionIsZeroAndValidates(t *testing.T) {
	c, _ := Load()
	got := payCfg{Retries: -1}
	if err := c.Feature("none")(&got); err == nil {
		t.Fatal("Validate should run even with no section")
	}
	got = payCfg{}
	if err := c.Feature("none")(&got); err != nil || got != (payCfg{}) {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestSecretFromEnvAndFile(t *testing.T) {
	t.Setenv("PAY_KEY", "s3cr3t-value")
	c, _ := Load(Source{"f", []byte("features:\n  pay:\n    key_env: PAY_KEY\n")})
	var got payCfg
	if err := c.Feature("pay")(&got); err != nil {
		t.Fatal(err)
	}
	if got.Key.Value() != "s3cr3t-value" || got.Key.String() != "***" {
		t.Fatalf("got %v", got.Key)
	}
	if strings.Contains(strings.TrimSpace(sdk.SecretString(got.Key).GoString()), "s3cr3t") {
		t.Fatal("GoString leaks")
	}
}

func TestSecretLiteralRefusedInDecode(t *testing.T) {
	c, _ := Load(Source{"f", []byte("features:\n  pay:\n    key: plain\n")})
	var got payCfg
	if err := c.Feature("pay")(&got); err == nil {
		t.Fatal("a literal secret must be refused")
	}
}

func TestSecretMissingEnv(t *testing.T) {
	c, _ := Load(Source{"f", []byte("features:\n  pay:\n    key_env: NOPE_NOT_SET\n")})
	var got payCfg
	if err := c.Feature("pay")(&got); err == nil || !strings.Contains(err.Error(), "NOPE_NOT_SET") {
		t.Fatalf("got %v", err)
	}
}

func TestRefuseLiterals(t *testing.T) {
	c, _ := Load(Source{"embedded x", []byte("features:\n  pay:\n    api_key: abc\n    token_ttl: 5m\n    key_env: OK\nsettings:\n  DATABASE_URL: postgres://u:p@h/db\n  KERNEL_ADDR: \":80\"\n")})
	err := c.RefuseLiterals("DATABASE_URL")
	if err == nil {
		t.Fatal("want an error")
	}
	for _, want := range []string{"features.pay.api_key", "settings.DATABASE_URL"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("missing %s in %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "token_ttl") || strings.Contains(err.Error(), "KERNEL_ADDR") || strings.Contains(err.Error(), "key_env") {
		t.Fatalf("false positive: %v", err)
	}
}

func TestFromEnv(t *testing.T) {
	src := FromEnv([]string{"FEATURE_PAYMENTS__TIMEOUT=5s", "FEATURE_PAYMENTS__RETRIES=3", "FEATURE_PAYMENTS__MPESA__SHORTCODE=174379", "HOME=/x", "FEATURE_=bad"})
	base := Source{"file", []byte("features:\n  payments:\n    timeout: 1s\n")}
	c, err := Load(base, src)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Timeout time.Duration `yaml:"timeout"`
		Retries int           `yaml:"retries"`
		Mpesa   struct {
			Shortcode int `yaml:"shortcode"`
		} `yaml:"mpesa"`
	}
	if err := c.Feature("payments")(&got); err != nil {
		t.Fatal(err)
	}
	if got.Timeout != 5*time.Second || got.Retries != 3 || got.Mpesa.Shortcode != 174379 {
		t.Fatalf("got %+v", got)
	}
}

func TestFeatureCannotReachOtherSections(t *testing.T) {
	c, _ := Load(Source{"f", []byte("features:\n  a:\n    base_url: secretA\n  b:\n    base_url: B\nlog:\n  level: debug\n")})
	var got payCfg
	if err := c.Feature("b")(&got); err != nil || got.BaseURL != "B" {
		t.Fatalf("got %+v %v", got, err)
	}
}

func TestHashChangesWithContent(t *testing.T) {
	a, _ := Load(Source{"f", []byte("log:\n  level: info\n")})
	b, _ := Load(Source{"f", []byte("log:\n  level: debug\n")})
	a2, _ := Load(Source{"g", []byte("log:\n  level: info\n")})
	if a.Hash() == b.Hash() || a.Hash() != a2.Hash() {
		t.Fatal("hash should depend on content only")
	}
}

func TestUnknownSections(t *testing.T) {
	c, _ := Load(Source{"f", []byte("log: {}\nlogg: {}\n")})
	if u := c.Unknown("log", "metrics"); len(u) != 1 || u[0] != "logg" {
		t.Fatalf("got %v", u)
	}
}

func TestBadTopLevel(t *testing.T) {
	if _, err := Load(Source{"f", []byte("- a\n- b\n")}); err == nil {
		t.Fatal("a list at the top is an error")
	}
}

func TestFileKeysThatAreNotSecretsKeepTheirName(t *testing.T) {
	type tlsCfg struct {
		CAFile string           `yaml:"ca_file"`
		Key    sdk.SecretString `yaml:"key"`
	}
	type cfg struct {
		AuditFile string `yaml:"audit_file"`
		TLS       tlsCfg `yaml:"tls"`
	}
	t.Setenv("TLS_KEY", "k3y-value")
	c, _ := Load(Source{"f", []byte("x:\n  audit_file: /a.log\n  tls:\n    ca_file: /ca.pem\n    key_env: TLS_KEY\n")})
	var got cfg
	if err := c.Section("x", &got); err != nil {
		t.Fatal(err)
	}
	if got.AuditFile != "/a.log" || got.TLS.CAFile != "/ca.pem" || got.TLS.Key.Value() != "k3y-value" {
		t.Fatalf("%+v", got)
	}
}

func TestSecretFromFileInAList(t *testing.T) {
	type item struct {
		Name  string           `yaml:"name"`
		Token sdk.SecretString `yaml:"token"`
	}
	type cfg struct {
		Items []item `yaml:"items"`
	}
	p := t.TempDir() + "/tok"
	os.WriteFile(p, []byte("from-file\n"), 0o600)
	c, _ := Load(Source{"f", []byte("x:\n  items:\n    - name: a\n      token_file: " + p + "\n")})
	var got cfg
	if err := c.Section("x", &got); err != nil || got.Items[0].Token.Value() != "from-file" {
		t.Fatalf("%+v %v", got, err)
	}
}
