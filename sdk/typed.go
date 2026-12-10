// sdk/typed.go

package sdk

import (
	"fmt"
	"reflect"
)

// Gate says whether a provider may be called right now. It returns nil when
// the provider is on, and a clear error when it is switched off.
type Gate func() error

// Provides is optional. A feature that offers a typed service implements it.
// The kernel calls Provide on every feature before it calls any Init.
type Provides interface {
	Provide(h Host) error
}

// typedHost is what the kernel's host adds to Host. It is unexported, so
// features cannot name it; Provide and Require are the only way in.
type typedHost interface {
	ProvideTyped(t reflect.Type, impl any, guard func(get func() any, gate Gate) any)
	RequireTyped(t reflect.Type) (guarded any)
}

func asTyped(h Host) typedHost {
	th, ok := h.(typedHost)
	if !ok {
		panic(fmt.Sprintf("sdk: this Host (%T) does not support typed calls", h))
	}
	return th
}

// Provide offers impl to other features under the interface type T. guard is
// the provider's own wrapper: it must call gate() before every call and run
// the real implementation only if that returned nil. Call Provide from your
// feature's Provide method. Gated0 to Gated3 and GatedErr0 to GatedErr3 make
// each method of the wrapper one line.
func Provide[T any](h Host, impl T, guard func(get func() T, gate Gate) T) {
	asTyped(h).ProvideTyped(reflect.TypeFor[T](), impl, func(get func() any, gate Gate) any {
		return guard(func() T { return get().(T) }, gate)
	})
}

// Require returns the service another feature provides under T. Call it from
// Init. The value it returns checks the provider's flag on every call.
func Require[T any](h Host) T {
	return asTyped(h).RequireTyped(reflect.TypeFor[T]()).(T)
}
