// kernel/settings.go

package kernel

import (
	"context"
	"errors"
	"hash/fnv"
	"math/rand/v2"
	"regexp"
	"strconv"
	"strings"

	"github.com/gopcorn/kernel/sdk"
)

// SettingStore is an optional extra for a FlagStore: small named string
// settings that survive a restart. The kernel keeps per-tenant feature
// switches and rollout percentages in it. A FlagStore without it still works;
// the admin API then answers 501 for those two features.
//
// Every flag store in this repository implements it.
type SettingStore interface {
	LoadSettings(ctx context.Context) (map[string]string, error)
	// SaveSetting stores one setting. An empty value removes it.
	SaveSetting(ctx context.Context, key, value string) error
}

// Setting keys the kernel writes:
//
//	rollout/<feature>          "0".."99": the share of callers who get the feature
//	tenant/<feature>/<tenant>  "on" or "off": that tenant's own switch
//	op/<feature>/<op>          "off": that operation is switched off for everyone
func rolloutKey(feature string) string        { return "rollout/" + feature }
func tenantKey(feature, tenant string) string { return "tenant/" + feature + "/" + tenant }
func opKey(feature, op string) string         { return "op/" + feature + "/" + op }
func parseTenantKey(k string) (feature, tenant string, ok bool) {
	rest, found := strings.CutPrefix(k, "tenant/")
	if !found {
		return "", "", false
	}
	i := strings.LastIndex(rest, "/")
	if i <= 0 || i == len(rest)-1 {
		return "", "", false
	}
	return rest[:i], rest[i+1:], true
}

var errNoSettings = errors.New("this flag store cannot keep tenant switches or rollouts (it does not implement SettingStore)")

// tenantRE is what a tenant name may look like. It keeps names safe to use in
// URLs, keys and log lines.
var tenantRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

// ValidTenant reports whether name is an acceptable tenant name.
func ValidTenant(name string) bool { return tenantRE.MatchString(name) }

// loadSettings reads saved settings into memory. Start calls it with LoadFlags.
func (k *Kernel) loadSettings(ctx context.Context) error {
	ss, ok := k.flags.(SettingStore)
	if !ok {
		return nil
	}
	saved, err := ss.LoadSettings(ctx)
	if err != nil {
		return err
	}
	k.flagMu.Lock()
	defer k.flagMu.Unlock()
	for key, v := range saved {
		if f, ok := strings.CutPrefix(key, "rollout/"); ok {
			if n, err := strconv.Atoi(v); err == nil && n >= 0 && n <= 100 {
				k.rollout[f] = n
			}
			continue
		}
		if rest, ok := strings.CutPrefix(key, "op/"); ok {
			if i := strings.Index(rest, "/"); i > 0 && i < len(rest)-1 && v == "off" {
				k.opsOff[rest[:i]+"."+rest[i+1:]] = true
			}
			continue
		}
		if f, t, ok := parseTenantKey(key); ok {
			if k.tenantFlags[f] == nil {
				k.tenantFlags[f] = map[string]bool{}
			}
			k.tenantFlags[f][t] = v == "on"
		}
	}
	return nil
}

// enabledFor decides whether this caller may use the feature right now.
//
//  1. A tenant's own switch (on or off) wins over everything else.
//  2. Otherwise the feature must be on globally.
//  3. If a rollout percentage is set, the caller must fall inside it. The same
//     user always lands on the same side. Calls between features are not
//     subject to the rollout, only the first call from outside is.
func (k *Kernel) enabledFor(feature string, r sdk.Request) bool {
	k.flagMu.RLock()
	tenantOn, tenantSet := k.tenantFlags[feature][r.Caller.Tenant]
	pct, hasRollout := k.rollout[feature]
	k.flagMu.RUnlock()

	if r.Caller.Tenant != "" && tenantSet {
		return tenantOn
	}
	if !k.enabled(feature) {
		return false
	}
	if !hasRollout || pct >= 100 || r.Caller.Kind == sdk.FromFeature {
		return true
	}
	return rolloutBucket(feature, r) < pct
}

// rolloutBucket places a caller in 0..99, the same place every time for the same
// identity. A caller with no identity (anonymous, no idempotency key) is
// placed at random, which gives the right share of traffic.
func rolloutBucket(feature string, r sdk.Request) int {
	id := r.Caller.Subject
	if id == "" {
		id = r.Caller.Tenant
	}
	if id == "" {
		id = r.Key
	}
	if id == "" {
		return rand.IntN(100) // #nosec G404 -- picks a share of traffic, not a secret
	}
	h := fnv.New32a()
	h.Write([]byte(feature))
	h.Write([]byte{0})
	h.Write([]byte(id))
	return int(h.Sum32() % 100)
}

// setRollout saves and applies a rollout percentage. 100 or more removes it.
func (k *Kernel) setRollout(ctx context.Context, feature string, pct int) error {
	ss, ok := k.flags.(SettingStore)
	if !ok {
		return errNoSettings
	}
	val := strconv.Itoa(pct)
	if pct >= 100 {
		val = ""
	}
	if err := ss.SaveSetting(ctx, rolloutKey(feature), val); err != nil {
		return err
	}
	k.flagMu.Lock()
	defer k.flagMu.Unlock()
	if pct >= 100 {
		delete(k.rollout, feature)
	} else {
		k.rollout[feature] = pct
	}
	return nil
}

// setTenant saves and applies one tenant's switch. nil removes it.
func (k *Kernel) setTenant(ctx context.Context, feature, tenant string, on *bool) error {
	ss, ok := k.flags.(SettingStore)
	if !ok {
		return errNoSettings
	}
	val := ""
	if on != nil {
		val = "off"
		if *on {
			val = "on"
		}
	}
	if err := ss.SaveSetting(ctx, tenantKey(feature, tenant), val); err != nil {
		return err
	}
	k.flagMu.Lock()
	defer k.flagMu.Unlock()
	if on == nil {
		delete(k.tenantFlags[feature], tenant)
		return nil
	}
	if k.tenantFlags[feature] == nil {
		k.tenantFlags[feature] = map[string]bool{}
	}
	k.tenantFlags[feature][tenant] = *on
	return nil
}

// rolloutOf and tenantsOf are read by the admin API.
func (k *Kernel) rolloutOf(feature string) (int, bool) {
	k.flagMu.RLock()
	defer k.flagMu.RUnlock()
	p, ok := k.rollout[feature]
	return p, ok
}

func (k *Kernel) tenantsOf(feature string) map[string]bool {
	k.flagMu.RLock()
	defer k.flagMu.RUnlock()
	if len(k.tenantFlags[feature]) == 0 {
		return nil
	}
	out := make(map[string]bool, len(k.tenantFlags[feature]))
	for t, v := range k.tenantFlags[feature] {
		out[t] = v
	}
	return out
}

// Enabled says whether a feature is switched on globally. A features process
// asks it (through the socket) before it makes a typed call to a feature that
// lives in the same process.
func (k *Kernel) Enabled(feature string) bool { return k.enabled(feature) }

// opEnabled reports whether one operation is switched on. A feature that is off
// is a separate check; this one is only the operation's own switch.
func (k *Kernel) opEnabled(feature, op string) bool {
	k.flagMu.RLock()
	defer k.flagMu.RUnlock()
	return !k.opsOff[feature+"."+op]
}

// setOp saves and applies one operation's switch. Only "off" is stored: turning
// an operation back on removes the setting.
func (k *Kernel) setOp(ctx context.Context, feature, op string, on bool) error {
	ss, ok := k.flags.(SettingStore)
	if !ok {
		return errNoSettings
	}
	val := "off"
	if on {
		val = ""
	}
	if err := ss.SaveSetting(ctx, opKey(feature, op), val); err != nil {
		return err
	}
	k.flagMu.Lock()
	defer k.flagMu.Unlock()
	if on {
		delete(k.opsOff, feature+"."+op)
	} else {
		k.opsOff[feature+"."+op] = true
	}
	return nil
}
