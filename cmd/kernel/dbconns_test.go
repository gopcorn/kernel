package main

import (
	"strings"
	"testing"
)

func TestDBMaxConns(t *testing.T) {
	for v, want := range map[string]int32{"": 10, "1": 1, "60": 60, "2147483647": 2147483647} {
		got, err := dbMaxConns(func(string) string { return v })
		if err != nil || got != want {
			t.Errorf("%q: got %d, %v; want %d", v, got, err, want)
		}
	}
	// A wrong value stops the kernel. It must not fall back to the default without a word.
	for _, v := range []string{"0", "-5", "ten", "1.5", " 60", "off", "2147483648"} {
		_, err := dbMaxConns(func(string) string { return v })
		if err == nil || !strings.Contains(err.Error(), "KERNEL_DB_MAX_CONNS") {
			t.Errorf("%q: got %v, want an error that names the setting", v, err)
		}
	}
}

func TestDBMaxConnsReadsItsOwnVariable(t *testing.T) {
	env := map[string]string{"KERNEL_DB_MAX_CONNS": "42", "KERNEL_MAX_IN_FLIGHT": "7"}
	if got, err := dbMaxConns(func(k string) string { return env[k] }); err != nil || got != 42 {
		t.Fatalf("got %d, %v", got, err)
	}
}
