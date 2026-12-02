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
