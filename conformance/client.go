// conformance/client.go

package conformance

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// client is a small HTTP client for one test kernel.
type client struct {
	t   *testing.T
	srv *httptest.Server
}

func newClient(t *testing.T, h http.Handler) *client {
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &client{t: t, srv: srv}
}

// do sends a request and returns the status and body.
func (c *client) do(method, path, caller, token string, body []byte) (int, string) {
	c.t.Helper()
	req, err := http.NewRequest(method, c.srv.URL+path, bytes.NewReader(body))
	if err != nil {
		c.t.Fatal(err)
	}
	if caller != "" {
		req.Header.Set("X-Test-Caller", caller)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

// opWith calls POST /v1/{feature}/{op} with extra headers.
func (c *client) opWith(feature, op, caller string, headers map[string]string) (int, string) {
	c.t.Helper()
	req, err := http.NewRequest("POST", c.srv.URL+"/v1/"+feature+"/"+op, nil)
	if err != nil {
		c.t.Fatal(err)
	}
	if caller != "" {
		req.Header.Set("X-Test-Caller", caller)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

// op calls POST /v1/{feature}/{op}.
func (c *client) op(feature, op, caller string, body []byte) (int, string) {
	c.t.Helper()
	return c.do("POST", "/v1/"+feature+"/"+op, caller, "", body)
}

// admin calls the admin API with the right token.
func (c *client) admin(method, path string, body []byte) (int, string) {
	c.t.Helper()
	return c.do(method, path, "", AdminToken, body)
}

// want fails the test unless the status is the one expected.
func (c *client) want(status int, got int, body string) {
	c.t.Helper()
	if got != status {
		c.t.Fatalf("status = %d, want %d (body %s)", got, status, body)
	}
}
