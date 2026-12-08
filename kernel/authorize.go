// kernel/authorize.go

package kernel

import "github.com/gopcorn/kernel/sdk"

// authorize decides whether a caller may use an operation.
// It returns 0 when allowed, 401 when the caller is not signed in, and 403
// when the caller is signed in but not allowed.
func authorize(a sdk.Access, c sdk.Caller) int {
	// A call from another feature is trusted for every level: that feature
	// has already run its own checks on its own caller.
	if c.Kind == sdk.FromFeature {
		switch a {
		case sdk.Public, sdk.User, sdk.Admin, sdk.Internal:
			return 0
		}
		return 403 // a zero or unknown access level fails closed
	}

	switch a {
	case sdk.Public:
		return 0
	case sdk.User:
		if c.Kind == sdk.EndUser || c.Kind == sdk.Operator {
			return 0
		}
		return 401
	case sdk.Admin:
		if c.Kind == sdk.Operator {
			return 0
		}
		if c.Kind == sdk.EndUser {
			return 403
		}
		return 401
	}
	// Internal from outside is stopped earlier (check 2); a zero or unknown
	// level is refused here, so a forgotten access level fails closed.
	return 403
}

// missingScope returns the first scope in op.Requires that the caller does
// not hold. It runs after authorize, so the caller already passed Access.
//
// A call from another feature is not checked, for the same reason authorize
// trusts it: that feature has already checked its own caller. An operator is
// checked like anyone else; being staff does not grant every scope.
// op.Requires was sorted and copied when the operation was declared.
func missingScope(op sdk.Op, c sdk.Caller) (string, bool) {
	if len(op.Requires) == 0 || c.Kind == sdk.FromFeature {
		return "", false
	}
	return c.Scopes.Missing(op.Requires)
}
