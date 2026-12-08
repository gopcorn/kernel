package sdk

import (
	"slices"
	"strings"
	"testing"
)

func TestValidScope(t *testing.T) {
	good := []string{"payments:refund", "a", "orders.read", "api://x/Orders.Read", "x_y-z", strings.Repeat("a", 128)}
	bad := []string{"", "has space", "quote\"", "back\\slash", "tab\t", "é", strings.Repeat("a", 129), "new\nline"}
	for _, s := range good {
		if !ValidScope(s) {
			t.Errorf("ValidScope(%q) = false, want true", s)
		}
	}
	for _, s := range bad {
		if ValidScope(s) {
			t.Errorf("ValidScope(%q) = true, want false", s)
		}
	}
}

func TestScopesSortsDropsRepeatsAndInvalidNames(t *testing.T) {
	got := Scopes("b:write", "a:read", "b:write", "", "bad name", "c")
	if got != "a:read b:write c" {
		t.Fatalf("Scopes = %q", got)
	}
	if Scopes() != "" || Scopes("", "x y") != "" {
		t.Fatal("no valid names must give the empty set")
	}
}

func TestParseScopes(t *testing.T) {
	if got := ParseScopes("  orders:read   payments:refund orders:read "); got != "orders:read payments:refund" {
		t.Fatalf("ParseScopes = %q", got)
	}
	if ParseScopes("") != "" {
		t.Fatal("empty claim must give the empty set")
	}
}

func TestHasMissingHasAll(t *testing.T) {
	s := Scopes("orders:read", "payments:refund")
	for _, n := range []string{"orders:read", "payments:refund"} {
		if !s.Has(n) {
			t.Errorf("Has(%q) = false", n)
		}
	}
	// Prefixes, suffixes, the joined string and the empty name never match.
	for _, n := range []string{"orders", "read", "orders:read payments:refund", "", " ", "payments:refun"} {
		if s.Has(n) {
			t.Errorf("Has(%q) = true", n)
		}
	}
	if !s.HasAll(nil) || !ScopeSet("").HasAll(nil) {
		t.Fatal("an empty requirement is always met")
	}
	if !s.HasAll([]string{"payments:refund", "orders:read"}) {
		t.Fatal("HasAll should hold both")
	}
	if n, missing := s.Missing([]string{"orders:read", "wallet:credit"}); !missing || n != "wallet:credit" {
		t.Fatalf("Missing = %q, %v", n, missing)
	}
	if ScopeSet("").Has("x") {
		t.Fatal("the empty set holds nothing")
	}
}

func TestListAndComparable(t *testing.T) {
	s := Scopes("b", "a")
	if !slices.Equal(s.List(), []string{"a", "b"}) || ScopeSet("").List() != nil {
		t.Fatalf("List = %v", s.List())
	}
	// A Caller holding scopes must stay comparable: tests and maps rely on it.
	a := Caller{Kind: EndUser, Subject: "u", Scopes: Scopes("x", "y")}
	b := Caller{Kind: EndUser, Subject: "u", Scopes: Scopes("y", "x")}
	if a != b {
		t.Fatal("callers with the same scopes in any order must be equal")
	}
}

func TestHasDoesNotAllocate(t *testing.T) {
	s := Scopes("a:1", "b:2", "c:3", "d:4")
	req := []string{"b:2", "d:4"}
	if n := testing.AllocsPerRun(100, func() { _ = s.HasAll(req) }); n != 0 {
		t.Fatalf("HasAll allocates %v times", n)
	}
}

func BenchmarkHasAll(b *testing.B) {
	s := Scopes("orders:read", "orders:place", "payments:refund", "wallet:credit", "catalog:read")
	req := []string{"payments:refund"}
	for b.Loop() {
		_ = s.HasAll(req)
	}
}
