// cmd/kernelctl/admin.go

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"text/tabwriter"
	"time"
)

type adminClient struct {
	base  string
	token string
	http  *http.Client
}

func newAdminClient() (*adminClient, error) {
	token := os.Getenv("KERNEL_ADMIN_TOKEN")
	if token == "" {
		return nil, errors.New("set KERNEL_ADMIN_TOKEN to an admin token")
	}
	base := strings.TrimRight(os.Getenv("KERNEL_URL"), "/")
	if base == "" {
		base = "http://127.0.0.1:8080"
	}
	return &adminClient{base: base, token: token, http: &http.Client{Timeout: 10 * time.Second}}, nil
}

type feature struct {
	Name    string          `json:"name"`
	Enabled bool            `json:"enabled"`
	Ops     int             `json:"ops"`
	Version string          `json:"version"`
	Percent *int            `json:"percent"`
	Tenants map[string]bool `json:"tenants"`
	Circuit string          `json:"circuit"`
}

// do sends a request and decodes the answer. It turns the admin API's error
// bodies into plain sentences.
func (c *adminClient) do(method, path string, body any, into any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.base+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("cannot reach the kernel at %s: %w", c.base, err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	switch {
	case res.StatusCode == http.StatusUnauthorized:
		return errors.New("the kernel did not accept the admin token")
	case res.StatusCode == http.StatusForbidden:
		return errors.New("the token does not have the scope for this (see KERNEL_ADMIN_TOKENS_FILE)")
	case res.StatusCode == http.StatusNotImplemented:
		return errors.New("the kernel's flag store cannot keep tenant switches or rollouts")
	case res.StatusCode >= 400:
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &e) == nil && e.Error != "" {
			return errors.New(e.Error)
		}
		return fmt.Errorf("the kernel answered %d", res.StatusCode)
	}
	if into != nil {
		return json.Unmarshal(data, into)
	}
	return nil
}

func state(f feature) string {
	switch {
	case f.Circuit == "open" || f.Circuit == "half-open":
		return "circuit " + f.Circuit
	case !f.Enabled:
		return "off"
	case f.Percent != nil:
		return fmt.Sprintf("%d%% rollout", *f.Percent)
	}
	return "on"
}

func tenantList(m map[string]bool) string {
	if len(m) == 0 {
		return "-"
	}
	names := make([]string, 0, len(m))
	for t := range m {
		names = append(names, t)
	}
	sort.Strings(names)
	for i, t := range names {
		v := "off"
		if m[t] {
			v = "on"
		}
		names[i] = t + "=" + v
	}
	return strings.Join(names, ",")
}

func (c *adminClient) list(out io.Writer) error {
	var fs []feature
	if err := c.do("GET", "/admin/features", nil, &fs); err != nil {
		return err
	}
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "FEATURE\tVERSION\tSTATE\tOPS\tTENANTS")
	for _, f := range fs {
		v := f.Version
		if v == "" {
			v = "-"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%s\n", f.Name, v, state(f), f.Ops, tenantList(f.Tenants))
	}
	return w.Flush()
}

func (c *adminClient) report(out io.Writer, f feature) {
	fmt.Fprintf(out, "%s: %s\n", f.Name, state(f))
}

// catalogFeature is the part of GET /admin/catalog that "ops" prints.
type catalogFeature struct {
	Name string `json:"name"`
	Ops  []struct {
		Name     string   `json:"name"`
		Access   string   `json:"access"`
		Requires []string `json:"requires"`
		Guards   []string `json:"guards"`
	} `json:"ops"`
}

// ops prints every operation with who may call it: the access level, the
// scopes it requires and its guards. With a feature name it prints only that feature.
func (c *adminClient) ops(out io.Writer, only string) error {
	var cat []catalogFeature
	if err := c.do("GET", "/admin/catalog", nil, &cat); err != nil {
		return err
	}
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "FEATURE\tOPERATION\tACCESS\tREQUIRES\tGUARDS")
	found := false
	for _, f := range cat {
		if only != "" && f.Name != only {
			continue
		}
		found = true
		for _, op := range f.Ops {
			req := strings.Join(op.Requires, ",")
			if req == "" {
				req = "-"
			}
			guards := strings.Join(op.Guards, ",")
			if guards == "" {
				guards = "-"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", f.Name, op.Name, op.Access, req, guards)
		}
	}
	if only != "" && !found {
		return fmt.Errorf("no feature named %q", only)
	}
	return w.Flush()
}

func (c *adminClient) setEnabled(out io.Writer, name string, on bool) error {
	var f feature
	if err := c.do("PUT", "/admin/features/"+url.PathEscape(name), map[string]any{"enabled": on}, &f); err != nil {
		return err
	}
	c.report(out, f)
	return nil
}

func (c *adminClient) setPercent(out io.Writer, name string, n int) error {
	var f feature
	if err := c.do("PUT", "/admin/features/"+url.PathEscape(name), map[string]any{"percent": n}, &f); err != nil {
		return err
	}
	c.report(out, f)
	return nil
}

func (c *adminClient) setTenant(out io.Writer, name, tenant, mode string) error {
	var enabled any
	switch mode {
	case "on":
		enabled = true
	case "off":
		enabled = false
	case "clear":
		enabled = nil
	default:
		return fmt.Errorf("%q is not on, off or clear", mode)
	}
	var f feature
	if err := c.do("PUT", "/admin/features/"+url.PathEscape(name)+"/tenants/"+url.PathEscape(tenant), map[string]any{"enabled": enabled}, &f); err != nil {
		return err
	}
	fmt.Fprintf(out, "%s: %s; tenants %s\n", f.Name, state(f), tenantList(f.Tenants))
	return nil
}
