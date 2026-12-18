package sdktest

import (
	"strings"
	"testing"

	"github.com/gopcorn/kernel/sdk"
)

type cfgFeature struct{ got *cfgT }
type cfgT struct {
	URL string `yaml:"url"`
	N   int    `yaml:"n"`
}

func (c *cfgT) Validate() error {
	if c.N < 0 {
		return sdk.Err(400, "bad", "n < 0")
	}
	return nil
}
func (f cfgFeature) Name() string { return "cfg" }
func (f cfgFeature) Init(h sdk.Host) error {
	return h.Config(f.got)
}

func TestWithConfig(t *testing.T) {
	got := &cfgT{}
	New(t, cfgFeature{got}, WithConfig(cfgT{URL: "x", N: 2}))
	if got.URL != "x" || got.N != 2 {
		t.Fatalf("got %+v", got)
	}
}

func TestConfigZeroWithoutOption(t *testing.T) {
	got := &cfgT{}
	New(t, cfgFeature{got})
	if *got != (cfgT{}) {
		t.Fatalf("got %+v", got)
	}
}


func TestConfigValidateRuns(t *testing.T) {
	h := &Host{config: &cfgT{N: -1}}
	err := h.Config(&cfgT{})
	if err == nil || !strings.Contains(err.Error(), "n < 0") {
		t.Fatalf("got %v", err)
	}
}

func TestConfigTypeMismatch(t *testing.T) {
	h := &Host{config: "nope"}
	if err := h.Config(&cfgT{}); err == nil {
		t.Fatal("want a type error")
	}
}
