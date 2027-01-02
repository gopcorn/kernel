// cmd/kernel/battery_off.go: what a binary says when it was built without a battery.

package main

import "fmt"

// errWithout is the error for a setting whose battery was left out of this binary
// (kernelctl build --without NAME).
//
//nolint:unused // used by the battery_*_off.go files, behind build tags (make lean)
func errWithout(battery, setting string) error {
	return fmt.Errorf("%s is set, but this kernel was built without %s (go build -tags without_%s): use a binary that has it", setting, battery, battery)
}
