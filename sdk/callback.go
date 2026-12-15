// sdk/callback.go: authenticating callbacks from senders that cannot sign.
package sdk

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Some senders (a payment provider, for example) call back to a URL that you
// gave them, and sign nothing. An address allow-list is then all that checks
// the call, and it does nothing behind a proxy. A signed callback URL closes
// that gap. When you start a payment, make a URL for it with SignCallbackURL and
// give that URL to the sender. The URL carries an ID, an expiry and an HMAC of
// the path, the ID and the expiry. The SignedURL guard checks them in the
// kernel, with a secret that never reaches the handler. A person who only knows
// the address of the operation cannot make a URL that passes.
//
// The URL works once: when the handler has answered with a status below 400,
// the kernel refuses the same ID again with 409 already_handled, and it does
// not run the handler. A call that fails (400 or above) leaves the ID free, so
// the sender's retry is handled. The kernel keeps these records in memory, or in
// Redis when you share them (KERNEL_CALLBACK_REPLAY=shared).
//
// A signed URL authenticates the call, not the payment. Before you give value,
// still confirm the payment with the sender's own API.

const (
	callbackIDParam  = "cb_id"
	callbackExpParam = "cb_exp"
	callbackSigParam = "cb_sig"
	callbackContext  = "kernel-callback/v1"

	// maxCallbackLife is the longest a callback URL may live.
	maxCallbackLife = 7 * 24 * time.Hour
	maxCallbackID   = 128
)

// SignedURL is a guard that accepts a request only when its URL carries a valid,
// unexpired signature made with SignCallbackURL and the secret named by
// secret. The check covers the path of the request, so a URL made for one
// operation fails on another. To rotate the secret without downtime, set
// NAME_PREVIOUS (see Secret). The guard reads the query of the request, which a
// custom guard in a features process does not receive.
func SignedURL(secret Secret) Guard {
	g := Guard{spec: GuardSpec{Kind: "signed_url", Secret: secret}}
	g.err = g.spec.check()
	return g
}

// Key reads the current value of the secret with getenv. Use it with
// SignCallbackURL in the process that makes callback URLs: that process needs
// the secret as well as the kernel. A missing or short secret is an error.
func (s Secret) Key(getenv func(string) (string, bool)) ([]byte, error) {
	keys, err := s.values(getenv)
	if err != nil {
		return nil, err
	}
	return keys[0], nil
}

// SignCallbackURL makes a callback URL for one operation. base is the public
// address, such as "https://api.example.com" (it may have a path prefix that a
// proxy removes). path is the path that the kernel sees, "/v1/{feature}/{op}":
// only the path is signed. id names this callback, for example the payment ID:
// 1 to 128 letters, digits, dots, dashes and underscores. The URL stops working
// at expires, which must be in the future and within 7 days. key comes from
// Secret.Key.
func SignCallbackURL(key []byte, base, path, id string, expires time.Time) (string, error) {
	if len(key) < minSecret {
		return "", fmt.Errorf("callback secret must be at least %d characters", minSecret)
	}
	if !validCallbackPath(path) {
		return "", fmt.Errorf("callback path %q must start with / and hold only letters, digits and - _ . / characters", path)
	}
	if !validCallbackID(id) {
		return "", fmt.Errorf("callback ID %q must be 1 to %d letters, digits, dots, dashes or underscores", id, maxCallbackID)
	}
	if life := time.Until(expires); life <= 0 || life > maxCallbackLife {
		return "", errors.New("callback expiry must be in the future and within 7 days")
	}
	exp := expires.Unix()
	q := url.Values{}
	q.Set(callbackIDParam, id)
	q.Set(callbackExpParam, strconv.FormatInt(exp, 10))
	q.Set(callbackSigParam, hex.EncodeToString(callbackMAC(key, path, id, exp)))
	return strings.TrimRight(base, "/") + path + "?" + q.Encode(), nil
}

// ParseCallbackQuery reads the ID and the expiry from the query of a callback
// URL. It does not check the signature; the SignedURL guard does. The kernel
// uses it to make the URL work once.
func ParseCallbackQuery(rawQuery string) (id string, expires time.Time, err error) {
	p, err := parseCallbackQuery(rawQuery)
	if err != nil {
		return "", time.Time{}, err
	}
	return p.id, time.Unix(p.exp, 0), nil
}

type callbackParts struct {
	id  string
	exp int64
	sig []byte
}

func parseCallbackQuery(rawQuery string) (callbackParts, error) {
	vals, err := url.ParseQuery(rawQuery)
	if err != nil {
		return callbackParts{}, errors.New("malformed query")
	}
	one := func(name string) (string, error) {
		v := vals[name]
		if len(v) != 1 || v[0] == "" {
			return "", fmt.Errorf("the URL needs exactly one %s", name)
		}
		return v[0], nil
	}
	id, err := one(callbackIDParam)
	if err != nil {
		return callbackParts{}, err
	}
	if !validCallbackID(id) {
		return callbackParts{}, errors.New("malformed callback ID")
	}
	expStr, err := one(callbackExpParam)
	if err != nil {
		return callbackParts{}, err
	}
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || exp <= 0 {
		return callbackParts{}, errors.New("malformed expiry")
	}
	sigStr, err := one(callbackSigParam)
	if err != nil {
		return callbackParts{}, err
	}
	sig, err := hex.DecodeString(sigStr)
	if err != nil || len(sig) != sha256.Size {
		return callbackParts{}, errors.New("malformed signature")
	}
	return callbackParts{id: id, exp: exp, sig: sig}, nil
}

func callbackMAC(key []byte, path, id string, exp int64) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(callbackContext + "\n" + path + "\n" + id + "\n" + strconv.FormatInt(exp, 10)))
	return m.Sum(nil)
}

func validCallbackID(id string) bool {
	if id == "" || len(id) > maxCallbackID {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func validCallbackPath(p string) bool {
	if !strings.HasPrefix(p, "/") || len(p) > 256 {
		return false
	}
	for i := 0; i < len(p); i++ {
		c := p[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == '_' || c == '/') {
			return false
		}
	}
	return true
}

// verifyCallback is the check of the signed_url guard.
func (s GuardSpec) verifyCallback(r GuardRequest, keys [][]byte) error {
	p, err := parseCallbackQuery(r.Query)
	if err != nil {
		return err
	}
	ok := false
	for _, k := range keys { // every key, so timing says nothing
		if hmac.Equal(p.sig, callbackMAC(k, r.Path, p.id, p.exp)) {
			ok = true
		}
	}
	if !ok {
		return errors.New("bad callback signature")
	}
	if !r.Time.Before(time.Unix(p.exp, 0)) {
		return errors.New("callback URL expired")
	}
	return nil
}
