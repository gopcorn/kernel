// cmd/kernel/auth.go

package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/gopcorn/kernel/kernel/auth"
)

// authConfig is the older way to set up sign-in, from KERNEL_JWT_SECRET,
// KERNEL_JWT_ISSUER and KERNEL_USER_TOKEN. It becomes a one- or
// two-provider auth.Config, so it behaves like a config file would.
type authConfig struct {
	// JWTSecret verifies HS256 tokens. Empty turns JWT sign-in off.
	JWTSecret []byte
	// Issuer, when set, must match the token's "iss".
	Issuer string
	// UserToken is the older single shared token ("an end user"). Empty = off.
	UserToken string
}

func (c authConfig) set() bool { return len(c.JWTSecret) > 0 || c.Issuer != "" || c.UserToken != "" }

// config maps the variables to providers named "jwt" and "user-token".
func (c authConfig) config() auth.Config {
	var cfg auth.Config
	if len(c.JWTSecret) > 0 {
		cfg.Providers = append(cfg.Providers, auth.ProviderConfig{Name: "jwt",
			JWT: &auth.JWTConfig{Algorithm: "HS256", Secret: c.JWTSecret, Issuer: c.Issuer}})
	}
	if c.UserToken != "" {
		cfg.Providers = append(cfg.Providers, auth.ProviderConfig{Name: "user-token",
			BearerToken: &auth.BearerTokenConfig{Token: c.UserToken}})
	}
	return cfg
}

// setupAuth builds the sign-in chain from KERNEL_AUTH_CONFIG, or from the
// older variables when that is not set. Setting both is a mistake: it would
// be unclear which wins. Any problem stops the kernel from starting.
func setupAuth(ctx context.Context, log *slog.Logger, getenv func(string) string) (*auth.Chain, error) {
	legacy := authConfig{
		JWTSecret: []byte(getenv("KERNEL_JWT_SECRET")),
		Issuer:    getenv("KERNEL_JWT_ISSUER"),
		UserToken: getenv("KERNEL_USER_TOKEN"),
	}
	path := getenv("KERNEL_AUTH_CONFIG")
	var cfg auth.Config
	switch {
	case path != "" && legacy.set():
		return nil, errors.New("set KERNEL_AUTH_CONFIG or the older KERNEL_JWT_SECRET, KERNEL_JWT_ISSUER and KERNEL_USER_TOKEN, not both")
	case path != "":
		var err error
		if cfg, err = auth.LoadFile(path); err != nil {
			return nil, err
		}
	default:
		if len(legacy.JWTSecret) > 0 && len(legacy.JWTSecret) < 32 {
			return nil, errors.New("KERNEL_JWT_SECRET must be at least 32 bytes")
		}
		cfg = legacy.config()
	}
	lookup := func(k string) (string, bool) { v := getenv(k); return v, v != "" }
	chain, err := auth.New(cfg, auth.WithLogger(log), auth.WithEnv(lookup))
	if err != nil {
		return nil, err
	}
	chain.Start(ctx)
	if names := chain.Names(); len(names) == 0 {
		log.Warn("no sign-in is configured (KERNEL_AUTH_CONFIG); every caller is anonymous")
	} else {
		log.Info("sign-in providers", "providers", names) // names only, never secrets
	}
	go reloadOnHangup(ctx, chain, log)
	return chain, nil
}

// reloadOnHangup re-reads keys files on SIGHUP, so an API key can be added
// or revoked without a restart. A file that fails to load keeps its old keys.
func reloadOnHangup(ctx context.Context, chain *auth.Chain, log *slog.Logger) {
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	defer signal.Stop(hup)
	for {
		select {
		case <-ctx.Done():
			return
		case <-hup:
			if err := chain.Reload(); err != nil {
				log.Error("sign-in reload failed; the old keys stay in use", "error", err)
			} else {
				log.Info("sign-in keys reloaded")
			}
		}
	}
}
