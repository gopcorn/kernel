package kernel

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gopcorn/kernel/kernel/config"
	"github.com/gopcorn/kernel/sdk"
)

type cfgFeature struct {
	name string
	got  *struct {
		URL     string        `yaml:"url"`
		Timeout time.Duration `yaml:"timeout"`
	}
}

func (f cfgFeature) Name() string          { return f.name }
func (f cfgFeature) Init(h sdk.Host) error { return h.Config(f.got) }

func TestHostConfigIsPerFeature(t *testing.T) {
	c, err := config.Load(config.Source{Name: "t", Data: []byte("features:\n  a:\n    url: A\n    timeout: 2s\n  b:\n    url: B\n")})
	if err != nil {
		t.Fatal(err)
	}
	k := New(WithConfig(c))
	type T = struct {
		URL     string        `yaml:"url"`
		Timeout time.Duration `yaml:"timeout"`
	}
	a, b, none := &T{}, &T{}, &T{}
	for _, f := range []cfgFeature{{"a", a}, {"b", b}, {"none", none}} {
		if err := k.Use(f); err != nil {
			t.Fatal(err)
		}
	}
	if a.URL != "A" || a.Timeout != 2*time.Second || b.URL != "B" || b.Timeout != 0 || *none != (T{}) {
		t.Fatalf("a=%+v b=%+v none=%+v", a, b, none)
	}
}

func TestHostConfigStrictStopsStartup(t *testing.T) {
	c, _ := config.Load(config.Source{Name: "t", Data: []byte("features:\n  a:\n    urll: A\n")})
	k := New(WithConfig(c))
	err := k.Use(strictFeature{})
	if err == nil {
		t.Fatal("an unknown key must stop startup")
	}
}

type strictFeature struct{}

func (strictFeature) Name() string { return "a" }
func (strictFeature) Init(h sdk.Host) error {
	var c struct {
		URL string `yaml:"url"`
	}
	return h.Config(&c)
}

func TestHostConfigWithoutConfigIsZero(t *testing.T) {
	k := New()
	if err := k.Use(strictFeature{}); err != nil {
		t.Fatal(err)
	}
}

func TestAdminInfoAndCatalogShowTheEffectiveConfigWithoutSecrets(t *testing.T) {
	c, err := config.Load(config.Source{Name: "t", Data: []byte("features:\n  a:\n    url: A\n    timeout: 2s\n    api_key: leaked-value\n")})
	if err != nil {
		t.Fatal(err)
	}
	k := New(WithLogger(quiet), WithConfig(c), WithBuildInfo("v9", c.Hash()),
		WithAdminTokens(AdminToken{Name: "a", Token: "s3cret", Scopes: []string{"read"}}))
	k.add("a", sdk.Op{Name: "x", Access: sdk.Public, Handle: ok}) // no Config call: the section is only shown
	get := func(path string) string {
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("Authorization", "Bearer s3cret")
		rec := httptest.NewRecorder()
		k.Handler().ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	info := get("/admin/info")
	if !strings.Contains(info, `"version":"v9"`) || !strings.Contains(info, `"config_hash":"`+c.Hash()+`"`) {
		t.Fatalf("%s", info)
	}
	cat := get("/admin/catalog")
	if strings.Contains(cat, "leaked-value") || !strings.Contains(cat, `"api_key":"***"`) {
		t.Fatalf("a secret must be shown as ***: %s", cat)
	}
	if !strings.Contains(cat, `"url":"A"`) || !strings.Contains(cat, `"timeout":"2s"`) {
		t.Fatalf("the catalog must show the feature's config: %s", cat)
	}
}
