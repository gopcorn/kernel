// kernel/auth/config.go

package auth

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"go.yaml.in/yaml/v3"
)

// Config lists the sign-in providers, tried in order. Load one from YAML
// with LoadFile or Parse; the decoding is strict, so an unknown field or a
// field under the wrong provider type is an error.
//
//	providers:
//	  - name: idp
//	    jwt:
//	      algorithm: RS256
//	      jwks_url: https://login.example.com/.well-known/jwks.json
//	      issuer: https://login.example.com
//	  - name: partners
//	    api_key:
//	      keys_file: api-keys.yaml
type Config struct {
	Providers []ProviderConfig `yaml:"providers"`
}

// ProviderConfig is one provider. Name is required and shows in logs and
// metrics; exactly one of the type blocks must be set.
type ProviderConfig struct {
	Name          string               `yaml:"name"`
	JWT           *JWTConfig           `yaml:"jwt"`
	APIKey        *APIKeyConfig        `yaml:"api_key"`
	TrustedHeader *TrustedHeaderConfig `yaml:"trusted_header"`
	BearerToken   *BearerTokenConfig   `yaml:"bearer_token"`
}

// JWTConfig verifies JSON Web Tokens sent as "Authorization: Bearer <token>".
type JWTConfig struct {
	// Algorithm is the only one accepted: HS256, RS256 or ES256. A token
	// whose header names another is rejected.
	Algorithm string `yaml:"algorithm"`
	// SecretEnv names the environment variable holding the HS256 secret (at
	// least 32 bytes). The secret itself never goes in the file.
	SecretEnv string `yaml:"secret_env"`
	// Secret is the HS256 secret, set in code only. It wins over SecretEnv.
	Secret []byte `yaml:"-"`
	// JWKSURL is where RS256 and ES256 public keys are fetched. It must be
	// https, except on localhost.
	JWKSURL string `yaml:"jwks_url"`
	// JWKSRefresh is how often the keys are fetched again. Default 1h.
	JWKSRefresh time.Duration `yaml:"jwks_refresh"`
	// JWKSMinRefresh is the shortest gap between fetches triggered by a token
	// with an unknown key id. Default 5m.
	JWKSMinRefresh time.Duration `yaml:"jwks_min_refresh"`
	// Issuer, when set, must equal the token's "iss". With more than one jwt
	// provider every one needs a different issuer: it decides which provider
	// a token belongs to.
	Issuer string `yaml:"issuer"`
	// Audience, when set, must be in the token's "aud".
	Audience string `yaml:"audience"`
	// Claims names the claims to read. Each has a default.
	Claims ClaimNames `yaml:"claims"`
	// OperatorRole is the role that makes the caller an operator. The role
	// claim may be a string or a list. Default "operator".
	OperatorRole string `yaml:"operator_role"`
}

// ClaimNames says which token claims hold each part of the caller.
type ClaimNames struct {
	Subject string `yaml:"subject"` // default "sub"
	Tenant  string `yaml:"tenant"`  // default "tenant"
	Scopes  string `yaml:"scopes"`  // default "scope"; a space-separated string or a list
	Role    string `yaml:"role"`    // default "role"
}

// APIKeyConfig accepts keys sent in a header and looked up by their SHA-256
// hash in a keys file. The file is read again on Chain.Reload (SIGHUP).
type APIKeyConfig struct {
	Header   string `yaml:"header"`    // default X-Api-Key
	KeysFile string `yaml:"keys_file"` // relative to the config file
}

// TrustedHeaderConfig accepts an identity set by a gateway in front of the
// kernel. The headers are honoured only on requests from FromCIDRs and are
// removed from every other request. The caller is always an end user.
type TrustedHeaderConfig struct {
	Header       string   `yaml:"header"`        // the subject
	TenantHeader string   `yaml:"tenant_header"` // optional
	ScopesHeader string   `yaml:"scopes_header"` // optional, space-separated
	FromCIDRs    []string `yaml:"from_cidrs"`
}

// BearerTokenConfig accepts one shared token sent as "Authorization: Bearer
// <token>" that is not a JWT. It is the old KERNEL_USER_TOKEN; prefer API keys.
type BearerTokenConfig struct {
	TokenEnv string   `yaml:"token_env"` // at least 16 characters
	Token    string   `yaml:"-"`         // set in code only; wins over TokenEnv
	Subject  string   `yaml:"subject"`   // default "user"
	Scopes   []string `yaml:"scopes"`
}

// LoadFile reads and checks a config file. Relative paths inside it, such as
// keys_file, are taken from the file's directory.
func LoadFile(path string) (Config, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- the operator names this file
	if err != nil {
		return Config{}, fmt.Errorf("auth config: %w", err)
	}
	cfg, err := Parse(data, filepath.Dir(path))
	if err != nil {
		return Config{}, fmt.Errorf("auth config %s: %w", path, err)
	}
	return cfg, nil
}

// Parse decodes a config strictly and checks it. dir is where relative paths
// are taken from. A config from a file must list at least one provider.
func Parse(data []byte, dir string) (Config, error) {
	var cfg Config
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("decode: %w", err)
	}
	if len(cfg.Providers) == 0 {
		return Config{}, errors.New("no providers: list at least one")
	}
	for i := range cfg.Providers {
		if a := cfg.Providers[i].APIKey; a != nil && a.KeysFile != "" && !filepath.IsAbs(a.KeysFile) {
			a.KeysFile = filepath.Join(dir, a.KeysFile)
		}
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// Validate checks the config's shape without reading secrets or files. New
// calls it too.
func (c Config) Validate() error {
	names := map[string]bool{}
	issuers := map[string]bool{}
	headers := map[string]string{}
	jwts, bearers := 0, 0
	for i := range c.Providers {
		p := &c.Providers[i]
		if !nameRE.MatchString(p.Name) {
			return fmt.Errorf("provider %d: name %q must be 1-64 lowercase letters, digits, _ or -, starting with a letter or digit", i+1, p.Name)
		}
		if names[p.Name] {
			return fmt.Errorf("provider %s: name used twice", p.Name)
		}
		names[p.Name] = true
		set := 0
		for _, b := range []bool{p.JWT != nil, p.APIKey != nil, p.TrustedHeader != nil, p.BearerToken != nil} {
			if b {
				set++
			}
		}
		if set != 1 {
			return fmt.Errorf("provider %s: set exactly one of jwt, api_key, trusted_header, bearer_token", p.Name)
		}
		claim := func(h string) error { // a header may belong to one provider only
			ch := http.CanonicalHeaderKey(h)
			if other, ok := headers[ch]; ok && other != p.Name {
				return fmt.Errorf("provider %s: header %s is already used by provider %s", p.Name, ch, other)
			}
			headers[ch] = p.Name
			return nil
		}
		var err error
		switch {
		case p.JWT != nil:
			jwts++
			err = p.JWT.validate()
			if err == nil && p.JWT.Issuer != "" {
				if issuers[p.JWT.Issuer] {
					err = fmt.Errorf("issuer %q is used by another jwt provider", p.JWT.Issuer)
				}
				issuers[p.JWT.Issuer] = true
			}
		case p.APIKey != nil:
			if err = p.APIKey.validate(); err == nil {
				err = claim(p.APIKey.header())
			}
		case p.TrustedHeader != nil:
			if err = p.TrustedHeader.validate(); err == nil {
				for _, h := range p.TrustedHeader.headers() {
					if err = claim(h); err != nil {
						break
					}
				}
			}
		case p.BearerToken != nil:
			// The first bearer_token provider claims every bearer token that is
			// not a JWT, and its rejection is final: a second one is never reached.
			if bearers++; bearers > 1 {
				err = errors.New("bearer_token: only one bearer_token provider is allowed; a second one would never be tried")
			} else {
				err = p.BearerToken.validate()
			}
		}
		if err != nil {
			return fmt.Errorf("provider %s: %w", p.Name, err)
		}
	}
	if jwts > 1 && len(issuers) != jwts {
		return errors.New("with more than one jwt provider, each needs its own issuer: the issuer decides which provider checks a token")
	}
	return nil
}

func (j *JWTConfig) validate() error {
	switch j.Algorithm {
	case "HS256":
		if j.JWKSURL != "" {
			return errors.New("jwt: HS256 uses secret_env, not jwks_url")
		}
		if j.SecretEnv == "" && len(j.Secret) == 0 {
			return errors.New("jwt: HS256 needs secret_env")
		}
	case "RS256", "ES256":
		if j.SecretEnv != "" || len(j.Secret) > 0 {
			return fmt.Errorf("jwt: %s uses jwks_url, not a secret", j.Algorithm)
		}
		if err := checkJWKSURL(j.JWKSURL); err != nil {
			return err
		}
	case "":
		return errors.New("jwt: algorithm is required (HS256, RS256 or ES256)")
	default:
		return fmt.Errorf("jwt: algorithm %q is not supported (HS256, RS256 or ES256)", j.Algorithm)
	}
	if j.JWKSRefresh != 0 && j.JWKSRefresh < time.Minute {
		return errors.New("jwt: jwks_refresh must be at least 1m")
	}
	if j.JWKSMinRefresh < 0 {
		return errors.New("jwt: jwks_min_refresh must not be negative")
	}
	return nil
}

func checkJWKSURL(raw string) error {
	if raw == "" {
		return errors.New("jwt: jwks_url is required for RS256 and ES256")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("jwt: jwks_url %q is not a URL", raw)
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		switch u.Hostname() {
		case "localhost", "127.0.0.1", "::1":
			return nil
		}
	}
	return fmt.Errorf("jwt: jwks_url must use https (http is allowed only for localhost): %q", raw)
}

func (a *APIKeyConfig) header() string {
	if a.Header == "" {
		return "X-Api-Key"
	}
	return a.Header
}

func (a *APIKeyConfig) validate() error {
	if a.KeysFile == "" {
		return errors.New("api_key: keys_file is required")
	}
	return checkHeader("api_key: header", a.header())
}

func (t *TrustedHeaderConfig) headers() []string {
	var hs []string
	for _, h := range []string{t.Header, t.TenantHeader, t.ScopesHeader} {
		if h != "" {
			hs = append(hs, h)
		}
	}
	return hs
}

func (t *TrustedHeaderConfig) validate() error {
	if t.Header == "" {
		return errors.New("trusted_header: header is required")
	}
	for _, h := range t.headers() {
		if err := checkHeader("trusted_header", h); err != nil {
			return err
		}
	}
	if len(t.FromCIDRs) == 0 {
		return errors.New("trusted_header: from_cidrs is required: the networks the gateway connects from")
	}
	for _, c := range t.FromCIDRs {
		if _, err := netip.ParsePrefix(c); err != nil {
			return fmt.Errorf("trusted_header: from_cidrs: %q is not a CIDR such as 10.0.0.0/8", c)
		}
	}
	return nil
}

func (b *BearerTokenConfig) validate() error {
	if b.TokenEnv == "" && b.Token == "" {
		return errors.New("bearer_token: token_env is required")
	}
	return checkScopes("bearer_token: scopes", b.Scopes)
}

var headerRE = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]+$")

func checkHeader(what, h string) error {
	if !headerRE.MatchString(h) {
		return fmt.Errorf("%s %q is not a valid header name", what, h)
	}
	if http.CanonicalHeaderKey(h) == "Authorization" {
		return fmt.Errorf("%s cannot be Authorization: use a jwt or bearer_token provider for that", what)
	}
	return nil
}
