// kernel/add_test.go

package kernel

import (
	"github.com/gopcorn/kernel/sdk"
)

// fakeFeature is a feature made of plain functions, for tests.
type fakeFeature struct {
	name string
	init func(h sdk.Host) error
}

func (f fakeFeature) Name() string          { return f.name }
func (f fakeFeature) Init(h sdk.Host) error { return f.init(h) }

// add loads a feature that declares ops, through the real Use.
// dispatch_test.go keeps calling add, so it needs no change.
func (k *Kernel) add(feature string, ops ...sdk.Op) {
	err := k.Use(fakeFeature{feature, func(h sdk.Host) error {
		for _, op := range ops {
			h.Handle(op)
		}
		return nil
	}})
	if err != nil {
		panic(err) // a test setup mistake
	}
}
