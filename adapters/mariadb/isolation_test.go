// adapters/mariadb/isolation_test.go

package mariadb

import (
	"strings"
	"testing"
)

func TestDerivedPasswordsAreStableAndSeparate(t *testing.T) {
	k1 := []byte(strings.Repeat("a", 32))
	k2 := []byte(strings.Repeat("b", 32))
	p := derivedPassword(k1, "orders")
	if len(p) != 64 {
		t.Fatalf("length %d", len(p))
	}
	if p != derivedPassword(k1, "orders") {
		t.Fatal("the same secret and feature must give the same password on every kernel")
	}
	if p == derivedPassword(k1, "wallet") {
		t.Fatal("two features must not share a password")
	}
	if p == derivedPassword(k2, "orders") {
		t.Fatal("another secret must give another password")
	}
}

func TestUserHostIsChecked(t *testing.T) {
	s := &Storage{}
	if err := s.SetUserHost("10.0.0.%"); err == nil {
		t.Fatal("IsolateSQL has not been called")
	}
	if err := s.IsolateSQL("root:pw@tcp(127.0.0.1:3306)/"); err != nil {
		t.Fatal(err)
	}
	for _, ok := range []string{"%", "10.0.0.%", "kernel.example.com", "192.168.0.0/255.255.255.0", "::1"} {
		if err := s.SetUserHost(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "x'@'%'; DROP USER root; --", "a b", "host'", strings.Repeat("a", 61)} {
		if err := s.SetUserHost(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	if err := s.DerivePasswords([]byte("short")); err == nil {
		t.Error("a short secret was accepted")
	}
	if err := (&Storage{}).DerivePasswords([]byte(strings.Repeat("a", 32))); err == nil {
		t.Error("DerivePasswords works without IsolateSQL")
	}
}
