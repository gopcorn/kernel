// cmd/kernelctl/admin.go

package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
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
	token := os.Getenv("KERNELCTL_TOKEN")
	if token == "" {
		return nil, errors.New("set KERNELCTL_TOKEN to an admin token")
	}
	base := strings.TrimRight(os.Getenv("KERNEL_URL"), "/")
	if base == "" {
		base = "http://127.0.0.1:8080"
	}
	hc, err := adminHTTPClient(os.Getenv)
	if err != nil {
		return nil, err
	}
	return &adminClient{base: base, token: token, http: hc}, nil
}

// adminHTTPClient builds the HTTP client. KERNEL_CACERT is a PEM file for a
// private CA that signed the kernel's certificate. KERNEL_CLIENT_CERT and
// KERNEL_CLIENT_KEY are the client certificate that the admin listener asks
// for when the kernel has KERNEL_TLS_CLIENT_CA.
func adminHTTPClient(getenv func(string) string) (*http.Client, error) {
	hc := &http.Client{Timeout: 10 * time.Second}
	ca, cert, key := getenv("KERNEL_CACERT"), getenv("KERNEL_CLIENT_CERT"), getenv("KERNEL_CLIENT_KEY")
	if ca == "" && cert == "" && key == "" {
		return hc, nil
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if ca != "" {
		pem, err := os.ReadFile(ca) // #nosec G304 -- the developer who runs kernelctl names this file
		if err != nil {
			return nil, fmt.Errorf("KERNEL_CACERT: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("KERNEL_CACERT %s has no certificate", ca)
		}
		cfg.RootCAs = pool
	}
	if (cert == "") != (key == "") {
		return nil, errors.New("set both KERNEL_CLIENT_CERT and KERNEL_CLIENT_KEY, or neither")
	}
	if cert != "" {
		pair, err := tls.LoadX509KeyPair(cert, key)
		if err != nil {
			return nil, fmt.Errorf("client certificate: %w", err)
		}
		cfg.Certificates = []tls.Certificate{pair}
	}
	hc.Transport = &http.Transport{TLSClientConfig: cfg}
	return hc, nil
}

type feature struct {
	Name    string          `json:"name"`
	Enabled bool            `json:"enabled"`
	Ops     int             `json:"ops"`
	Version string          `json:"version"`
	Percent *int            `json:"percent"`
	Tenants map[string]bool `json:"tenants"`
	Circuit string          `json:"circuit"`

	Process    string `json:"process"`
	Generation int    `json:"generation"`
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
	case res.StatusCode == http.StatusNotFound && strings.HasPrefix(path, "/admin/policy"):
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &e) == nil && e.Error != "" {
			return errors.New(e.Error)
		}
		return errors.New("the kernel has no policy API: it may be older than this kernelctl")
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
	// The process and the generation show only when a features process runs a feature.
	withProcess := false
	for _, f := range fs {
		withProcess = withProcess || f.Process != ""
	}
	if withProcess {
		fmt.Fprintln(w, "FEATURE\tVERSION\tSTATE\tOPS\tTENANTS\tPROCESS\tGEN")
	} else {
		fmt.Fprintln(w, "FEATURE\tVERSION\tSTATE\tOPS\tTENANTS")
	}
	for _, f := range fs {
		v := f.Version
		if v == "" {
			v = "-"
		}
		if withProcess {
			p := f.Process
			if p == "" {
				p = "kernel"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%s\t%s\t%d\n", f.Name, v, state(f), f.Ops, tenantList(f.Tenants), p, f.Generation)
			continue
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
		Name           string   `json:"name"`
		Enabled        *bool    `json:"enabled"` // nil from a kernel before 1.5.0: treated as on
		Access         string   `json:"access"`
		Requires       []string `json:"requires"`
		Guards         []string `json:"guards"`
		PolicyAccess   string   `json:"policy_access"`
		PolicyRequires []string `json:"policy_requires"`
	} `json:"ops"`
}

// ops prints every operation with who may call it: the access level, the
// scopes it requires, its guards, and what the policy file adds. With a feature name it prints only that feature.
func (c *adminClient) ops(out io.Writer, only string) error {
	var cat []catalogFeature
	if err := c.do("GET", "/admin/catalog", nil, &cat); err != nil {
		return err
	}
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "FEATURE\tOPERATION\tACCESS\tREQUIRES\tGUARDS\tPOLICY")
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
			var pol []string // what the policy file adds on top
			if op.PolicyAccess != "" {
				pol = append(pol, "access "+op.PolicyAccess)
			}
			if len(op.PolicyRequires) > 0 {
				pol = append(pol, "+"+strings.Join(op.PolicyRequires, ",+"))
			}
			policy := strings.Join(pol, " ")
			if policy == "" {
				policy = "-"
			}
			name := op.Name
			if op.Enabled != nil && !*op.Enabled {
				name += " (off)"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", f.Name, name, op.Access, req, guards, policy)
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

// setOp switches one operation on or off. target is "feature.op".
func (c *adminClient) setOp(out io.Writer, target string, on bool) error {
	feat, op, ok := strings.Cut(target, ".")
	if !ok || feat == "" || op == "" {
		return fmt.Errorf("%q is not feature.operation, for example orders.place", target)
	}
	var res struct {
		Enabled bool `json:"enabled"`
	}
	if err := c.do("PUT", "/admin/operations/"+url.PathEscape(feat)+"/"+url.PathEscape(op), map[string]any{"enabled": on}, &res); err != nil {
		return err
	}
	state := "on"
	if !res.Enabled {
		state = "off"
	}
	fmt.Fprintf(out, "%s.%s: %s\n", feat, op, state)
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

// policyShow prints the policy in force: GET /admin/policy.
func (c *adminClient) policyShow(out io.Writer) error {
	var p struct {
		File       string `json:"file"`
		LoadedAt   string `json:"loaded_at"`
		SHA256     string `json:"sha256"`
		Operations map[string]struct {
			Access   string   `json:"access"`
			Requires []string `json:"requires"`
		} `json:"operations"`
	}
	if err := c.do("GET", "/admin/policy", nil, &p); err != nil {
		return err
	}
	if p.File == "" {
		fmt.Fprintln(out, "no policy file is configured (KERNEL_POLICY_FILE)")
		return nil
	}
	fmt.Fprintf(out, "%s (sha256 %s, loaded %s)\n\n", p.File, p.SHA256, p.LoadedAt)
	if len(p.Operations) == 0 {
		fmt.Fprintln(out, "no rules")
		return nil
	}
	keys := make([]string, 0, len(p.Operations))
	for k := range p.Operations {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "OPERATION\tACCESS\tREQUIRES")
	for _, k := range keys {
		r := p.Operations[k]
		access, req := r.Access, strings.Join(r.Requires, ",")
		if access == "" {
			access = "-"
		}
		if req == "" {
			req = "-"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\n", k, access, req)
	}
	return w.Flush()
}

// policyReload asks the kernel to read its policy file again.
func (c *adminClient) policyReload(out io.Writer) error {
	var r struct {
		SHA256     string   `json:"sha256"`
		Operations []string `json:"operations"`
	}
	if err := c.do("POST", "/admin/policy/reload", nil, &r); err != nil {
		return err
	}
	fmt.Fprintf(out, "policy reloaded (sha256 %s): %d operation(s) %s\n", r.SHA256, len(r.Operations), strings.Join(r.Operations, ", "))
	return nil
}

type runnerInfo struct {
	Feature   string `json:"feature"`
	Name      string `json:"name"`
	State     string `json:"state"`
	Ready     bool   `json:"ready"`
	Restarts  int64  `json:"restarts"`
	LastError string `json:"last_error"`
	Off       bool   `json:"switched_off"`
}

// runners prints GET /admin/runners.
func (c *adminClient) runners(out io.Writer) error {
	var list []runnerInfo
	if err := c.do("GET", "/admin/runners", nil, &list); err != nil {
		return err
	}
	if len(list) == 0 {
		fmt.Fprintln(out, "no runners")
		return nil
	}
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "FEATURE\tRUNNER\tSTATE\tREADY\tRESTARTS\tLAST ERROR")
	for _, r := range list {
		state := r.State
		if r.Off {
			state += " (feature off)"
		}
		last := r.LastError
		if last == "" {
			last = "-"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%v\t%d\t%s\n", r.Feature, r.Name, state, r.Ready, r.Restarts, last)
	}
	return w.Flush()
}

type workflowRow struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Error  string `json:"error"`
	Result string `json:"result"`
	Start  string `json:"start"`
	End    string `json:"end"`
}

func (c *adminClient) workflowsList(out io.Writer) error {
	var list []workflowRow
	if err := c.do("GET", "/admin/workflows", nil, &list); err != nil {
		return err
	}
	if len(list) == 0 {
		fmt.Fprintln(out, "no workflows")
		return nil
	}
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tWORKFLOW\tSTATUS\tSTARTED\tENDED")
	for _, r := range list {
		end := r.End
		if end == "" {
			end = "-"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", r.ID, r.Name, r.Status, r.Start, end)
	}
	return w.Flush()
}

func (c *adminClient) workflowShow(out io.Writer, id string) error {
	var r workflowRow
	if err := c.do("GET", "/admin/workflows/"+url.PathEscape(id), nil, &r); err != nil {
		return err
	}
	fmt.Fprintf(out, "id:      %s\nname:    %s\nstatus:  %s\nstarted: %s\n", r.ID, r.Name, r.Status, r.Start)
	if r.End != "" {
		fmt.Fprintf(out, "ended:   %s\n", r.End)
	}
	if r.Error != "" {
		fmt.Fprintf(out, "error:   %s\n", r.Error)
	}
	if r.Result != "" {
		fmt.Fprintf(out, "result:  %s\n", r.Result)
	}
	return nil
}

func (c *adminClient) workflowSignal(out io.Writer, id, signal, body string) error {
	var raw any
	if body != "" {
		if !json.Valid([]byte(body)) {
			return errors.New("the signal body must be JSON")
		}
		raw = json.RawMessage(body)
	}
	if err := c.do("POST", "/admin/workflows/"+url.PathEscape(id)+"/signal/"+url.PathEscape(signal), raw, nil); err != nil {
		return err
	}
	fmt.Fprintf(out, "sent %s to %s\n", signal, id)
	return nil
}

func (c *adminClient) workflowTerminate(out io.Writer, id, reason string) error {
	var body any
	if reason != "" {
		body = map[string]string{"reason": reason}
	}
	if err := c.do("POST", "/admin/workflows/"+url.PathEscape(id)+"/terminate", body, nil); err != nil {
		return err
	}
	fmt.Fprintf(out, "terminated %s\n", id)
	return nil
}
