// cmd/kernel/main_test.go

package main

import (
	"net/http"
	"testing"

	"github.com/gopcorn/kernel/sdk"
)

func TestAuthenticate(t *testing.T) {
	a := authenticate("tok")
	req := func(h string) *http.Request {
		r, _ := http.NewRequest("POST", "/", nil)
		if h != "" {
			r.Header.Set("Authorization", h)
		}
		return r
	}
	if c := a(req("Bearer tok")); c.Kind != sdk.EndUser {
		t.Fatalf("good token: %+v", c)
	}
	for _, h := range []string{"", "Bearer nope", "tok"} {
		if c := a(req(h)); c != (sdk.Caller{}) {
			t.Fatalf("%q should be anonymous, got %+v", h, c)
		}
	}
	if c := authenticate("")(req("Bearer ")); c != (sdk.Caller{}) {
		t.Fatal("an unset token must never match")
	}
}
