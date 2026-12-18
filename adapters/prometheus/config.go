package prometheus

import (
	"fmt"
	"strconv"
	"strings"
)

// Config is the metrics: section of the config file.
type Config struct {
	// Enabled turns /metrics on (default) or off.
	Enabled *bool `yaml:"enabled"`
	// Path is where /metrics is served; default /metrics.
	Path string `yaml:"path"`
	// Address serves the metrics, and only them, on their own listener as well, so that a
	// scraper need not reach the admin API. The scope check (admin token with
	// scope metrics) is the same. Empty means only on the admin address.
	Address string `yaml:"address"`
	// Runtime adds the go_* and process_* metrics. Default true.
	Runtime *bool `yaml:"runtime"`
	// Buckets are the upper bounds, in seconds, of the request latency histogram.
	Buckets []float64 `yaml:"buckets"`
}

// On reports whether metrics are enabled.
func (c Config) On() bool { return c.Enabled == nil || *c.Enabled }

// RuntimeOn reports whether the runtime and process metrics are on.
func (c Config) RuntimeOn() bool { return c.Runtime == nil || *c.Runtime }

// Validate checks the values; the config loader calls it.
func (c *Config) Validate() error {
	if c.Path != "" && !strings.HasPrefix(c.Path, "/") {
		return fmt.Errorf("path %q must start with /", c.Path)
	}
	prev := 0.0
	for _, b := range c.Buckets {
		if b <= prev {
			return fmt.Errorf("buckets must be positive and ascending, got %g after %g", b, prev)
		}
		prev = b
	}
	return nil
}

// ApplyEnv lets environment variables win over the file: KERNEL_METRICS (on or
// off), KERNEL_METRICS_PATH, KERNEL_METRICS_ADDR, KERNEL_METRICS_RUNTIME
// (true or false), KERNEL_METRICS_BUCKETS (comma separated seconds).
func (c *Config) ApplyEnv(getenv func(string) string) error {
	boolean := func(name string, dst **bool, on string) error {
		v := getenv(name)
		if v == "" {
			return nil
		}
		var b bool
		switch strings.ToLower(v) {
		case on, "true", "1":
			b = true
		case "false", "0", "off", "no":
		default:
			return fmt.Errorf("%s %q must be true or false", name, v)
		}
		*dst = &b
		return nil
	}
	if err := boolean("KERNEL_METRICS", &c.Enabled, "on"); err != nil {
		return err
	}
	if err := boolean("KERNEL_METRICS_RUNTIME", &c.Runtime, "on"); err != nil {
		return err
	}
	if v := getenv("KERNEL_METRICS_PATH"); v != "" {
		c.Path = v
	}
	if v := getenv("KERNEL_METRICS_ADDR"); v != "" {
		c.Address = v
	}
	if v := getenv("KERNEL_METRICS_BUCKETS"); v != "" {
		c.Buckets = nil
		for _, f := range strings.Split(v, ",") {
			n, err := strconv.ParseFloat(strings.TrimSpace(f), 64)
			if err != nil {
				return fmt.Errorf("KERNEL_METRICS_BUCKETS %q: %q is not a number", v, f)
			}
			c.Buckets = append(c.Buckets, n)
		}
	}
	return c.Validate()
}
