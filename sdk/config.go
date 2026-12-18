// sdk/config.go: configuration that belongs to one feature.
package sdk

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

// Validator can be implemented by a feature's config type. Host.Config calls
// Validate after decoding, and a non-nil error stops startup.
type Validator interface{ Validate() error }

// SecretString is a config field that holds a secret. In the config file it is
// never written as a literal. Name an environment variable or a file instead,
// by adding _env or _file to the key:
//
//	features:
//	  payments:
//	    consumer_key_env: MPESA_KEY          # or consumer_key_file: /run/secrets/key
//
// The value is read once, when the config is decoded. It prints as ***, so a
// log line or an error that shows the config cannot leak it.
type SecretString struct{ v string }

// NewSecretString returns a SecretString holding v. It is for tests and for
// code that builds a config by hand.
func NewSecretString(v string) SecretString { return SecretString{v} }

// Value returns the secret itself.
func (s SecretString) Value() string { return s.v }

// IsSet reports whether the secret is not empty.
func (s SecretString) IsSet() bool { return s.v != "" }

// String masks the secret.
func (s SecretString) String() string {
	if s.v == "" {
		return ""
	}
	return "***"
}

// GoString masks the secret for %#v.
func (s SecretString) GoString() string { return `sdk.SecretString("` + s.String() + `")` }

// MarshalText masks the secret, so encoding a config to JSON or YAML hides it.
func (s SecretString) MarshalText() ([]byte, error) { return []byte(s.String()), nil }

// UnmarshalYAML reads {env: NAME} or {file: PATH}. The config loader rewrites
// a key such as consumer_key_env into that form. A plain value is refused, so a
// secret cannot sit in a file that is compiled into a binary or kept in git.
// (It uses the older yaml.v3 hook so that the sdk needs no yaml import.)
func (s *SecretString) UnmarshalYAML(unmarshal func(any) error) error {
	var ref struct {
		Env  string `yaml:"env"`
		File string `yaml:"file"`
	}
	if err := unmarshal(&ref); err != nil {
		return errors.New("a secret cannot be written as a value: use the key with _env (an environment variable) or _file (a file) added to its name")
	}
	switch {
	case ref.Env != "" && ref.File != "":
		return errors.New("set only one of the _env and _file forms of a secret")
	case ref.Env != "":
		v, ok := os.LookupEnv(ref.Env)
		if !ok || v == "" {
			return fmt.Errorf("environment variable %s is not set", ref.Env)
		}
		s.v = v
	case ref.File != "":
		b, err := os.ReadFile(ref.File)
		if err != nil {
			return err
		}
		s.v = strings.TrimSpace(string(b))
		if s.v == "" {
			return fmt.Errorf("%s is empty", ref.File)
		}
	}
	return nil
}
