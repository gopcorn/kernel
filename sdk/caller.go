package sdk

// CallerKind says what kind of caller made the request.
type CallerKind int

const (
	// Anonymous: no sign-in at all.
	Anonymous CallerKind = iota // Anonymous is 0 on purpose.
	// EndUser: a signed-in customer
	EndUser
	// Operator: a signed in staff member
	Operator
	// FromFeature: another feature calling through the host.
	FromFeature
)

// Caller identifies who is making a request.
// the kernel does not prove the identity.
// the authentication function does this and fills in.
type Caller struct {
	Kind    CallerKind
	Subject string // the user/ operator ID. empty when anonymous.
	Feature string // the name of the calling feature. Only set when Kind is FromFeature.
	// Tenant is the customer organisation the caller belongs to, filled in by
	// the authentication function. Empty means "no tenant". The kernel uses it
	// for per-tenant feature switches and quotas; a feature uses it to keep each
	// tenant's data apart (for example by prefixing storage keys with it).
	Tenant string
	// Scopes are the named permissions the caller holds, such as
	// "payments:refund", filled in by the authentication function. An
	// operation that lists Requires is refused unless every one is here.
	// ScopeSet is a string, so a Caller can still be compared with ==.
	Scopes ScopeSet
}
