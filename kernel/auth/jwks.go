// kernel/auth/jwks.go

package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// keySet holds the public keys from one JWKS URL, by key id. Keys are
// fetched in the background, never while a request waits: at start, every
// refresh period, and when a token names an unknown key id (at most once
// per minRefresh, so a flood of bad tokens cannot hammer the identity
// provider).
type keySet struct {
	url        string
	alg        string // RS256 or ES256: keys of any other kind are ignored
	client     *http.Client
	refresh    time.Duration
	minRefresh time.Duration
	log        *slog.Logger

	mu       sync.RWMutex
	keys     map[string]any // kid -> *rsa.PublicKey or *ecdsa.PublicKey
	lastTry  time.Time
	fetching atomic.Bool
}

const maxJWKS = 1 << 20 // bytes

// get returns the key for kid. A miss starts a refresh if one is allowed.
func (k *keySet) get(kid string) (any, bool) {
	k.mu.RLock()
	key, ok := k.keys[kid]
	k.mu.RUnlock()
	if !ok {
		k.kick()
	}
	return key, ok
}

// kick starts one background fetch unless one is running or the last try
// was less than minRefresh ago.
func (k *keySet) kick() {
	k.mu.RLock()
	recent := !k.lastTry.IsZero() && time.Since(k.lastTry) < k.minRefresh
	k.mu.RUnlock()
	if recent || !k.fetching.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer k.fetching.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := k.fetch(ctx); err != nil {
			k.log.Warn("jwks refresh failed", "url", k.url, "error", err)
		}
	}()
}

// start fetches once, then refreshes until ctx ends. After a failure it
// tries again after minRefresh instead of waiting a whole period.
func (k *keySet) start(ctx context.Context) {
	k.fetching.Store(true)
	first, cancel := context.WithTimeout(ctx, 10*time.Second)
	err := k.fetch(first)
	cancel()
	k.fetching.Store(false)
	if err != nil {
		k.log.Warn("jwks fetch failed; tokens for this provider are rejected until it succeeds", "url", k.url, "error", err)
	}
	go func() {
		for {
			wait := k.refresh
			if err != nil {
				wait = k.minRefresh
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			if !k.fetching.CompareAndSwap(false, true) {
				continue
			}
			c, cancel := context.WithTimeout(ctx, 10*time.Second)
			err = k.fetch(c)
			cancel()
			k.fetching.Store(false)
			if err != nil {
				k.log.Warn("jwks refresh failed", "url", k.url, "error", err)
			}
		}
	}()
}

// fetch downloads the key set and replaces the keys. A set with no usable
// key is an error and the old keys stay.
func (k *keySet) fetch(ctx context.Context) error {
	k.mu.Lock()
	k.lastTry = time.Now() // real time: the token clock may be fixed in tests
	k.mu.Unlock()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, k.url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	res, err := k.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxJWKS+1))
	if err != nil {
		return err
	}
	if len(body) > maxJWKS {
		return errors.New("key set larger than 1 MiB")
	}
	keys, err := parseJWKS(body, k.alg)
	if err != nil {
		return err
	}
	k.mu.Lock()
	k.keys = keys
	k.mu.Unlock()
	return nil
}

type jwk struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

// parseJWKS keeps the keys that suit alg: signing keys with a kid, of the
// right type, and strong enough. Anything else is skipped.
func parseJWKS(body []byte, alg string) (map[string]any, error) {
	var set struct {
		Keys []jwk `json:"keys"`
	}
	if err := json.Unmarshal(body, &set); err != nil {
		return nil, fmt.Errorf("not a JWKS document: %w", err)
	}
	out := map[string]any{}
	for _, j := range set.Keys {
		if j.Kid == "" || (j.Use != "" && j.Use != "sig") || (j.Alg != "" && j.Alg != alg) {
			continue
		}
		var key any
		var err error
		switch {
		case alg == "RS256" && j.Kty == "RSA":
			key, err = rsaKey(j)
		case alg == "ES256" && j.Kty == "EC" && j.Crv == "P-256":
			key, err = ecKey(j)
		default:
			continue
		}
		if err == nil {
			out[j.Kid] = key
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no usable %s signing key in the set", alg)
	}
	return out, nil
}

func rsaKey(j jwk) (*rsa.PublicKey, error) {
	n, err1 := base64.RawURLEncoding.DecodeString(j.N)
	e, err2 := base64.RawURLEncoding.DecodeString(j.E)
	if err1 != nil || err2 != nil || len(e) == 0 || len(e) > 4 {
		return nil, errors.New("bad RSA key")
	}
	key := &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	if key.N.BitLen() < 2048 || key.E < 3 || key.E%2 == 0 {
		return nil, errors.New("weak RSA key")
	}
	return key, nil
}

func ecKey(j jwk) (*ecdsa.PublicKey, error) {
	x, err1 := base64.RawURLEncoding.DecodeString(j.X)
	y, err2 := base64.RawURLEncoding.DecodeString(j.Y)
	if err1 != nil || err2 != nil || len(x) != 32 || len(y) != 32 {
		return nil, errors.New("bad EC key")
	}
	// ParseUncompressedPublicKey also checks that the point is on the curve.
	return ecdsa.ParseUncompressedPublicKey(elliptic.P256(), append(append([]byte{4}, x...), y...))
}
