// kernel/http_test.go

package kernel

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

// headerAuth is a test Authenticate: the X-Test-Caller header names the caller.
func headerAuth(r *http.Request) sdk.Caller {
	switch r.Header.Get("X-Test-Caller") {
	case "user":
		return sdk.Caller{Kind: sdk.EndUser, Subject: "u1"}
	case "operator":
		return sdk.Caller{Kind: sdk.Operator, Subject: "o1"}
	}
	return sdk.Caller{}
}

func post(t *testing.T, url string, caller string, body []byte, hdr ...string) (int, []byte) {
	t.Helper()
	req, _ := http.NewRequest("POST", url, bytes.NewReader(body))
	if caller != "" {
		req.Header.Set("X-Test-Caller", caller)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, b
}

func TestHTTPEndToEnd(t *testing.T) {
	k := New(WithLogger(quiet), WithAuthenticate(headerAuth), WithMaxBody(16), WithTimeout(50*time.Millisecond))
	var gotKey string
	k.add("f",
		sdk.Op{Name: "echo", Access: sdk.Public, Handle: func(_ context.Context, r sdk.Request) sdk.Response {
			gotKey = r.Key
			return sdk.Response{Status: 200, Body: r.Body}
		}},
		sdk.Op{Name: "mine", Access: sdk.User, Handle: ok},
		sdk.Op{Name: "secret", Access: sdk.Internal, Handle: ok},
		sdk.Op{Name: "teapot", Access: sdk.Public, Handle: func(context.Context, sdk.Request) sdk.Response {
			return sdk.Response{Status: 418, Body: []byte(`{"tea":true}`)}
		}},
		sdk.Op{Name: "slow", Access: sdk.Public, Handle: func(ctx context.Context, _ sdk.Request) sdk.Response {
			<-ctx.Done()
			return sdk.Response{}
		}},
	)
	srv := httptest.NewServer(k.Handler())
	defer srv.Close()
	u := func(feature, op string) string { return srv.URL + "/v1/" + feature + "/" + op }

	t.Run("body and key pass through unchanged", func(t *testing.T) {
		status, body := post(t, u("f", "echo"), "", []byte("not json \x00\xff"), "Idempotency-Key", "k-1")
		if status != 200 || string(body) != "not json \x00\xff" || gotKey != "k-1" {
			t.Fatalf("got %d %q key=%q", status, body, gotKey)
		}
	})
	t.Run("the feature's status is written as it is", func(t *testing.T) {
		if status, body := post(t, u("f", "teapot"), "", nil); status != 418 || string(body) != `{"tea":true}` {
			t.Fatalf("got %d %s", status, body)
		}
	})
	cases := []struct {
		name   string
		url    string
		caller string
		body   []byte
		want   int
	}{
		{"unknown feature", u("nope", "x"), "", nil, 404},
		{"unknown op", u("f", "nope"), "", nil, 404},
		{"internal op from outside", u("f", "secret"), "operator", nil, 404},
		{"not signed in", u("f", "mine"), "", nil, 401},
		{"signed in", u("f", "mine"), "user", nil, 200},
		{"body too large", u("f", "echo"), "", make([]byte, 17), 413},
		{"body at the limit", u("f", "echo"), "", make([]byte, 16), 200},
		{"unauthorised beats too large", u("f", "mine"), "", make([]byte, 17), 401},
		{"timeout", u("f", "slow"), "", nil, 504},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if status, body := post(t, tc.url, tc.caller, tc.body); status != tc.want {
				t.Fatalf("status = %d, want %d (%s)", status, tc.want, body)
			}
		})
	}
	t.Run("switched off", func(t *testing.T) {
		k.setEnabled("f", false)
		defer k.setEnabled("f", true)
		if status, _ := post(t, u("f", "echo"), "", nil); status != 503 {
			t.Fatalf("status = %d, want 503", status)
		}
	})
	t.Run("only POST is routed", func(t *testing.T) {
		res, err := http.Get(u("f", "echo"))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("GET status = %d, want 405", res.StatusCode)
		}
	})
}
