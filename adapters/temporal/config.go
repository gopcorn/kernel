// Package temporal runs the workflows that features declare on Temporal.
//
// Engine implements sdk.WorkflowEngine: it is a Runner (the worker), and it
// starts, signals, describes, lists and terminates workflows. Each step of a
// workflow is an operation call that the kernel runs through Dispatch, so the
// timeout, limits, circuit breaker, metrics and tracing apply to it.
package temporal

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config is the temporal: section of the config file.
type Config struct {
	// Enabled turns the engine on. cmd/kernel starts the worker when it is true.
	Enabled bool `yaml:"enabled"`
	// Address of the Temporal frontend; default 127.0.0.1:7233.
	Address string `yaml:"address"`
	// Namespace; default "default".
	Namespace string `yaml:"namespace"`
	// TaskQueue the worker polls and workflows start on; default "kernel". Give
	// each environment its own, so that a staging kernel does not run production workflows.
	TaskQueue string `yaml:"task_queue"`
	// Identity names this worker in the Temporal UI; default host:pid.
	Identity string `yaml:"identity"`
	// TLS settings. Use them in production: workflow input and output cross this connection.
	TLS TLS `yaml:"tls"`
	// APIKeyFile holds a Temporal Cloud API key. It needs TLS. The file is read again
	// for each request, so a rotated key needs no restart.
	APIKeyFile string `yaml:"api_key_file"`
	// MaxConcurrentWorkflowTasks and MaxConcurrentActivities limit the worker. Zero uses the SDK default.
	MaxConcurrentWorkflowTasks int `yaml:"max_concurrent_workflow_tasks"`
	MaxConcurrentActivities    int `yaml:"max_concurrent_activities"`
	// StepTimeout is how long one attempt of a step may take; default 30s.
	StepTimeout time.Duration `yaml:"step_timeout"`
	// StepAttempts is how many times a step is tried when it fails in a way a retry can fix; default 10.
	StepAttempts int `yaml:"step_attempts"`
	// StepBackoffMax is the longest pause between attempts; default 1m.
	StepBackoffMax time.Duration `yaml:"step_backoff_max"`
}

// TLS says how to connect securely.
type TLS struct {
	Enabled    bool   `yaml:"enabled"`
	CAFile     string `yaml:"ca_file"`     // a private CA that signed the server certificate
	CertFile   string `yaml:"cert_file"`   // client certificate, for mutual TLS
	KeyFile    string `yaml:"key_file"`    // its key
	ServerName string `yaml:"server_name"` // when it differs from the address
}

// Defaults fills in what is empty.
func (c Config) Defaults() Config {
	if c.Address == "" {
		c.Address = "127.0.0.1:7233"
	}
	if c.Namespace == "" {
		c.Namespace = "default"
	}
	if c.TaskQueue == "" {
		c.TaskQueue = "kernel"
	}
	if c.StepTimeout <= 0 {
		c.StepTimeout = 30 * time.Second
	}
	if c.StepAttempts <= 0 {
		c.StepAttempts = 10
	}
	if c.StepBackoffMax <= 0 {
		c.StepBackoffMax = time.Minute
	}
	if c.Identity == "" {
		host, _ := os.Hostname()
		c.Identity = fmt.Sprintf("%s:%d", host, os.Getpid())
	}
	return c
}

// Validate checks the values; the config loader calls it.
func (c *Config) Validate() error {
	if c.TLS.CertFile != "" != (c.TLS.KeyFile != "") {
		return errors.New("tls.cert_file and tls.key_file go together")
	}
	if (c.TLS.CAFile != "" || c.TLS.CertFile != "" || c.TLS.ServerName != "") && !c.TLS.Enabled {
		return errors.New("tls files are set but tls.enabled is false")
	}
	if c.APIKeyFile != "" && !c.TLS.Enabled {
		return errors.New("api_key_file needs tls.enabled: an API key must not cross a plain connection")
	}
	if c.StepTimeout < 0 || c.StepBackoffMax < 0 || c.StepAttempts < 0 || c.MaxConcurrentActivities < 0 || c.MaxConcurrentWorkflowTasks < 0 {
		return errors.New("step and worker limits cannot be negative")
	}
	if strings.ContainsAny(c.TaskQueue, " \t\n") {
		return errors.New("task_queue cannot contain spaces")
	}
	return nil
}

// ApplyEnv lets the TEMPORAL_* variables win over the file: TEMPORAL_ENABLED,
// TEMPORAL_ADDRESS, TEMPORAL_NAMESPACE, TEMPORAL_TASK_QUEUE, TEMPORAL_IDENTITY,
// TEMPORAL_TLS (true/false), TEMPORAL_TLS_CA_FILE, TEMPORAL_TLS_CERT_FILE,
// TEMPORAL_TLS_KEY_FILE, TEMPORAL_TLS_SERVER_NAME and TEMPORAL_API_KEY_FILE.
func (c *Config) ApplyEnv(getenv func(string) string) error {
	for name, dst := range map[string]*bool{"TEMPORAL_ENABLED": &c.Enabled, "TEMPORAL_TLS": &c.TLS.Enabled} {
		if v := getenv(name); v != "" {
			b, err := strconv.ParseBool(v)
			if err != nil {
				return fmt.Errorf("%s %q must be true or false", name, v)
			}
			*dst = b
		}
	}
	for name, dst := range map[string]*string{
		"TEMPORAL_ADDRESS": &c.Address, "TEMPORAL_NAMESPACE": &c.Namespace, "TEMPORAL_TASK_QUEUE": &c.TaskQueue,
		"TEMPORAL_IDENTITY": &c.Identity, "TEMPORAL_TLS_CA_FILE": &c.TLS.CAFile, "TEMPORAL_TLS_CERT_FILE": &c.TLS.CertFile,
		"TEMPORAL_TLS_KEY_FILE": &c.TLS.KeyFile, "TEMPORAL_TLS_SERVER_NAME": &c.TLS.ServerName, "TEMPORAL_API_KEY_FILE": &c.APIKeyFile,
	} {
		if v := getenv(name); v != "" {
			*dst = v
		}
	}
	return c.Validate()
}

// tlsConfig builds the TLS settings, or nil when TLS is off.
func (c Config) tlsConfig() (*tls.Config, error) {
	if !c.TLS.Enabled {
		return nil, nil
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: c.TLS.ServerName}
	if c.TLS.CAFile != "" {
		pem, err := os.ReadFile(c.TLS.CAFile)
		if err != nil {
			return nil, fmt.Errorf("temporal tls.ca_file: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("temporal tls.ca_file %s has no certificate", c.TLS.CAFile)
		}
		cfg.RootCAs = pool
	}
	if c.TLS.CertFile != "" {
		pair, err := tls.LoadX509KeyPair(c.TLS.CertFile, c.TLS.KeyFile)
		if err != nil {
			return nil, fmt.Errorf("temporal client certificate: %w", err)
		}
		cfg.Certificates = []tls.Certificate{pair}
	}
	return cfg, nil
}

// apiKey reads the API key file, or returns "" when there is none.
func (c Config) apiKey() (string, error) {
	if c.APIKeyFile == "" {
		return "", nil
	}
	b, err := os.ReadFile(c.APIKeyFile)
	if err != nil {
		return "", fmt.Errorf("temporal api_key_file: %w", err)
	}
	return strings.TrimSpace(string(b)), nil
}
