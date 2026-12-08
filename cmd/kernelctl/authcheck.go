// cmd/kernelctl/authcheck.go

package main

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"text/tabwriter"

	"github.com/gopcorn/kernel/kernel/auth"
)

// runAuth handles "kernelctl auth check [--no-env] <file>". It runs the same
// checks the kernel runs at startup, so a config that passes here will not
// stop the kernel (as long as the environment matches).
func runAuth(args []string, out io.Writer) error {
	if len(args) == 0 || args[0] != "check" {
		return errors.New("usage: kernelctl auth check [--no-env] <file>")
	}
	var noEnv bool
	pos, err := parseFlags(args[1:], nil, map[string]*bool{"no-env": &noEnv})
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New("usage: kernelctl auth check [--no-env] <file>")
	}
	cfg, err := auth.LoadFile(pos[0])
	if err != nil {
		return err
	}
	opts := []auth.Option{auth.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))}
	if noEnv {
		opts = append(opts, auth.WithoutSecrets())
	}
	if _, err := auth.New(cfg, opts...); err != nil { // reads secrets and keys files, fetches nothing
		return err
	}
	fmt.Fprintf(out, "%s is valid: %d provider(s), tried in this order\n\n", pos[0], len(cfg.Providers))
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tTYPE\tDETAIL")
	for _, p := range cfg.Providers {
		typ, detail := describeProvider(p)
		fmt.Fprintf(w, "%s\t%s\t%s\n", p.Name, typ, detail)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if noEnv {
		fmt.Fprintln(out, "\nSecrets in the environment were not checked (--no-env).")
	}
	fmt.Fprintln(out, "JWKS URLs were not fetched; the kernel fetches them when it starts.")
	return nil
}

func describeProvider(p auth.ProviderConfig) (string, string) {
	switch {
	case p.JWT != nil:
		d := p.JWT.Algorithm
		if p.JWT.Issuer != "" {
			d += ", issuer " + p.JWT.Issuer
		}
		if p.JWT.Audience != "" {
			d += ", audience " + p.JWT.Audience
		}
		if p.JWT.SecretEnv != "" {
			d += ", secret from $" + p.JWT.SecretEnv
		}
		if p.JWT.JWKSURL != "" {
			d += ", keys from " + p.JWT.JWKSURL
		}
		return "jwt", d
	case p.APIKey != nil:
		h := p.APIKey.Header
		if h == "" {
			h = "X-Api-Key"
		}
		return "api_key", "header " + h + ", keys in " + p.APIKey.KeysFile
	case p.TrustedHeader != nil:
		return "trusted_header", "header " + p.TrustedHeader.Header + " from " + strings.Join(p.TrustedHeader.FromCIDRs, ", ")
	case p.BearerToken != nil:
		return "bearer_token", "token from $" + p.BearerToken.TokenEnv
	}
	return "?", ""
}
