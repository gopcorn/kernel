// kernel/workflows.go

package kernel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

// WithWorkflows gives the kernel a workflow engine (the Temporal adapter, for
// example). The kernel gives it every workflow that features declare, runs it
// as a runner (so it is restarted, stopped on drain and shown by
// /admin/runners), makes its connection part of /readyz, and lets features
// start and signal workflows through Host.Workflows.
func WithWorkflows(e sdk.WorkflowEngine) Option {
	return func(k *Kernel) { k.workflows = e }
}

// Workflows returns the workflow port that features use, for code outside a
// feature (a test, a socket server). It returns sdk.ErrNoWorkflowEngine from every call
// when the kernel has no engine.
func (k *Kernel) Workflows() sdk.Workflows { return kernelWorkflows{k} }

// HasWorkflows reports whether the kernel has a workflow engine.
func (k *Kernel) HasWorkflows() bool { return k.workflows != nil }

// WorkflowControl is what the admin API needs from a workflow engine: list,
// show, signal and end workflows. sdk.WorkflowEngine has all of it. A features
// process that runs an engine of its own gives the kernel one over the socket
// (SetRemoteWorkflows).
type WorkflowControl interface {
	List(ctx context.Context) ([]sdk.WorkflowInfo, error)
	Describe(ctx context.Context, id string) (sdk.WorkflowInfo, error)
	Signal(ctx context.Context, id, signal string, body []byte) error
	Terminate(ctx context.Context, id, reason string) error
}

// SetRemoteWorkflows records the engine of a features process, so that the admin
// API (GET /admin/workflows, show, signal, terminate) works when the kernel has
// no engine of its own. A second call for the same process replaces the first.
func (k *Kernel) SetRemoteWorkflows(process string, c WorkflowControl) {
	k.wfMu.Lock()
	defer k.wfMu.Unlock()
	if k.remoteWF == nil {
		k.remoteWF = map[string]WorkflowControl{}
	}
	if c == nil {
		delete(k.remoteWF, process)
		return
	}
	k.remoteWF[process] = c
}

// controls lists the engines that the admin API talks to: the kernel's own, then those of features processes.
func (k *Kernel) controls() []WorkflowControl {
	var out []WorkflowControl
	if k.workflows != nil {
		out = append(out, k.workflows)
	}
	k.wfMu.Lock()
	names := make([]string, 0, len(k.remoteWF))
	for n := range k.remoteWF {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		out = append(out, k.remoteWF[n])
	}
	k.wfMu.Unlock()
	return out
}

// adminDescribe asks each engine in turn, until one knows the workflow.
func (k *Kernel) adminDescribe(ctx context.Context, id string) (sdk.WorkflowInfo, error) {
	cs := k.controls()
	if len(cs) == 0 {
		return sdk.WorkflowInfo{}, sdk.ErrNoWorkflowEngine
	}
	var last error = sdk.ErrWorkflowNotFound
	for _, c := range cs {
		info, err := c.Describe(ctx, id)
		if err == nil {
			return info, nil
		}
		if !errors.Is(err, sdk.ErrWorkflowNotFound) {
			last = err
		}
	}
	return sdk.WorkflowInfo{}, last
}

// adminDo runs fn on each engine until one does not answer "not found".
func (k *Kernel) adminDo(fn func(WorkflowControl) error) error {
	cs := k.controls()
	if len(cs) == 0 {
		return sdk.ErrNoWorkflowEngine
	}
	var last error = sdk.ErrWorkflowNotFound
	for _, c := range cs {
		err := fn(c)
		if err == nil {
			return nil
		}
		if !errors.Is(err, sdk.ErrWorkflowNotFound) {
			last = err
		}
	}
	return last
}

type kernelWorkflows struct{ k *Kernel }

func (w kernelWorkflows) engine() (sdk.WorkflowEngine, error) {
	if w.k.workflows == nil {
		return nil, sdk.ErrNoWorkflowEngine
	}
	return w.k.workflows, nil
}

func (w kernelWorkflows) Start(ctx context.Context, name, id string, in []byte) (bool, error) {
	e, err := w.engine()
	if err != nil {
		return false, err
	}
	return e.Start(ctx, name, id, in)
}

func (w kernelWorkflows) Signal(ctx context.Context, id, signal string, body []byte) error {
	e, err := w.engine()
	if err != nil {
		return err
	}
	return e.Signal(ctx, id, signal, body)
}

func (w kernelWorkflows) Describe(ctx context.Context, id string) (sdk.WorkflowInfo, error) {
	e, err := w.engine()
	if err != nil {
		return sdk.WorkflowInfo{}, err
	}
	return e.Describe(ctx, id)
}

// Workflow records a workflow declared by the feature and subscribes its triggers.
func (h *scopedHost) Workflow(w sdk.Workflow) {
	if h.k.sealed {
		panic("Workflow must be called from Init, before the kernel starts")
	}
	if err := sdk.ValidateWorkflow(w); err != nil {
		panic(err.Error())
	}
	h.k.wfMu.Lock()
	for _, d := range h.k.wfDecls {
		if d.Name == w.Name {
			h.k.wfMu.Unlock()
			panic(fmt.Sprintf("workflow %s is declared by %s and by %s", w.Name, d.Feature, h.name))
		}
	}
	h.k.wfDecls = append(h.k.wfDecls, sdk.WorkflowDecl{Feature: h.name, Workflow: w})
	h.k.wfMu.Unlock()
	for _, t := range w.Triggers {
		h.bus.Subscribe(t.Topic, sdk.TriggerHandler(w, t, func() sdk.Workflows {
			if h.k.workflows == nil {
				return nil
			}
			return h.k.workflows
		}))
	}
}

// Workflows is the port a feature uses to start and signal workflows.
func (h *scopedHost) Workflows() sdk.Workflows { return h.k.Workflows() }

// forgetWorkflows drops the declarations of a feature that failed to load.
func (k *Kernel) forgetWorkflows(feature string) {
	k.wfMu.Lock()
	defer k.wfMu.Unlock()
	kept := k.wfDecls[:0]
	for _, d := range k.wfDecls {
		if d.Feature != feature {
			kept = append(kept, d)
		}
	}
	k.wfDecls = kept
}

// startWorkflows hands the declared workflows to the engine and adds the
// engine to the runners. Start calls it before the runners start.
func (k *Kernel) startWorkflows() error {
	k.wfMu.Lock()
	decls := append([]sdk.WorkflowDecl(nil), k.wfDecls...)
	k.wfMu.Unlock()
	if k.workflows == nil {
		if len(decls) > 0 {
			names := make([]string, len(decls))
			for i, d := range decls {
				names[i] = d.Feature + "/" + d.Name
			}
			sort.Strings(names)
			return fmt.Errorf("features declare workflows (%s) but this kernel has no workflow engine: enable temporal in the config, or pass WithWorkflows", strings.Join(names, ", "))
		}
		return nil
	}
	step := func(ctx context.Context, from, feature, op, key string, body []byte) sdk.Response {
		return k.Dispatch(ctx, sdk.Request{
			Feature: feature, Op: op, Key: key, Body: body,
			Caller: sdk.Caller{Kind: sdk.FromFeature, Feature: from},
		})
	}
	if err := k.workflows.Declare(decls, step); err != nil {
		return fmt.Errorf("workflow engine: %w", err)
	}
	k.runnerFeat = append(k.runnerFeat, k.workflows)
	k.runnerName = append(k.runnerName, "workflows")
	k.checks = append(k.checks, namedCheck{"workflows", k.workflows.Check})
	return nil
}

type wfJSON struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
	Result string `json:"result,omitempty"`
	Start  string `json:"start,omitempty"`
	End    string `json:"end,omitempty"`
}

func toJSON(i sdk.WorkflowInfo) wfJSON {
	out := wfJSON{ID: i.ID, Name: i.Name, Status: string(i.Status), Error: i.Error, Result: string(i.Result)}
	if !i.Start.IsZero() {
		out.Start = i.Start.UTC().Format(time.RFC3339)
	}
	if !i.End.IsZero() {
		out.End = i.End.UTC().Format(time.RFC3339)
	}
	return out
}

func (k *Kernel) wfError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, sdk.ErrWorkflowNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no such workflow"})
	case errors.Is(err, sdk.ErrNoWorkflowEngine):
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": err.Error()})
	default:
		k.log.Error("workflow engine", "err", err)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "the workflow engine failed"})
	}
}

// GET /admin/workflows lists workflows, newest first as the engine returns them.
func (k *Kernel) listWorkflows(w http.ResponseWriter, r *http.Request) {
	cs := k.controls()
	if len(cs) == 0 {
		k.wfError(w, sdk.ErrNoWorkflowEngine)
		return
	}
	var infos []sdk.WorkflowInfo
	for _, c := range cs {
		list, err := c.List(r.Context())
		if err != nil {
			k.wfError(w, err)
			return
		}
		infos = append(infos, list...)
	}
	out := make([]wfJSON, 0, len(infos))
	for _, i := range infos {
		out = append(out, toJSON(i))
	}
	writeJSON(w, http.StatusOK, out)
}

// GET /admin/workflows/{id}
func (k *Kernel) describeWorkflow(w http.ResponseWriter, r *http.Request) {
	info, err := k.adminDescribe(r.Context(), r.PathValue("id"))
	if err != nil {
		k.wfError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toJSON(info))
}

// POST /admin/workflows/{id}/signal/{name}   the body is the signal's body
func (k *Kernel) signalWorkflow(w http.ResponseWriter, r *http.Request) {
	id, name := r.PathValue("id"), r.PathValue("name")
	body, rerr := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if rerr != nil {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "the signal body is too large (1 MiB at most)"})
		return
	}
	err := k.adminDo(func(c WorkflowControl) error { return c.Signal(r.Context(), id, name, body) })
	outcome := "ok"
	if err != nil {
		outcome = "error"
	}
	k.audit(r.Context(), r, AuditEvent{Action: "workflow.signal", Outcome: outcome, Detail: map[string]string{"id": id, "signal": name}})
	if err != nil {
		k.wfError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "sent"})
}

// POST /admin/workflows/{id}/terminate   body: {"reason":"..."} (optional)
func (k *Kernel) terminateWorkflow(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Reason string `json:"reason"`
	}
	if r.ContentLength != 0 && !readJSON(w, r, &in) {
		return
	}
	if in.Reason == "" {
		in.Reason = "terminated through the admin API"
	}
	id := r.PathValue("id")
	err := k.adminDo(func(c WorkflowControl) error { return c.Terminate(r.Context(), id, in.Reason) })
	outcome := "ok"
	if err != nil {
		outcome = "error"
	}
	k.audit(r.Context(), r, AuditEvent{Action: "workflow.terminate", Outcome: outcome, Detail: map[string]string{"id": id, "reason": in.Reason}})
	if err != nil {
		k.wfError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "terminated"})
}
