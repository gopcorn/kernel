// client/runners.go

package client

import (
	"context"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	kernelv1 "github.com/gopcorn/kernel/proto/kernelv1"
	"github.com/gopcorn/kernel/sdk"
	"github.com/gopcorn/kernel/sdk/runner"
)

// startRunners runs the Runner of every feature in this process. A runner runs
// while its feature is switched on in the kernel. If the kernel cannot be
// asked, the last answer stands: a kernel that restarts must not stop the
// workers of its features process.
func startRunners(ctx context.Context, cfg Config, kernel kernelv1.KernelClient, features []sdk.Feature, workflows bool, kernelHasLocks bool) *runner.Supervisor {
	var sup *runner.Supervisor
	// An exclusive runner takes its lock from the Locker of the config; without one, from the kernel.
	locker := cfg.Locker
	if locker == nil && kernelHasLocks {
		locker = kernelLocks{kernel}
	}
	for _, f := range features {
		r, ok := f.(sdk.Runner)
		if !ok {
			continue
		}
		if sup == nil {
			sup = runner.New(cfg.Runners, cfg.Log)
			sup.SetLocker(locker)
		}
		sup.Add(f.Name(), r, enabledFunc(ctx, kernel, f.Name()))
	}
	if workflows {
		if sup == nil {
			sup = runner.New(cfg.Runners, cfg.Log)
			sup.SetLocker(locker)
		}
		sup.Add("workflows", cfg.Workflows, nil)
	}
	if sup == nil {
		return nil
	}
	sup.Start(ctx)
	go reportRunners(ctx, cfg, kernel, sup)
	return sup
}

// enabledFunc asks the kernel whether the feature is on, at most once a second.
func enabledFunc(ctx context.Context, kernel kernelv1.KernelClient, feature string) func() bool {
	var on atomic.Bool
	on.Store(true)
	var checked atomic.Int64
	return func() bool {
		now := time.Now().UnixNano()
		if last := checked.Load(); now-last < int64(time.Second) || !checked.CompareAndSwap(last, now) {
			return on.Load()
		}
		c, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if reply, err := kernel.FeatureEnabled(c, &kernelv1.FeatureRef{Feature: feature}); err == nil {
			on.Store(reply.GetEnabled())
		}
		return on.Load()
	}
}

// reportRunners sends the state of the runners to the kernel every 2 seconds. A
// kernel that does not have the method (Unimplemented) is not asked again.
func reportRunners(ctx context.Context, cfg Config, kernel kernelv1.KernelClient, sup *runner.Supervisor) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		report := &kernelv1.RunnersReport{Process: cfg.Name}
		for _, i := range sup.Infos() {
			rs := &kernelv1.RunnerState{Feature: i.Feature, Name: i.Name, State: string(i.State), Ready: i.Ready, RequireReady: i.Required, Exclusive: i.Exclusive,
				Restarts: i.Restarts, LastError: i.LastError, SwitchedOff: i.Off}
			if !i.LastStart.IsZero() {
				rs.LastStartUnixNanos = i.LastStart.UnixNano()
			}
			report.Runners = append(report.Runners, rs)
		}
		c, cancel := context.WithTimeout(ctx, 3*time.Second)
		_, err := kernel.ReportRunners(c, report, grpc.WaitForReady(false))
		cancel()
		if status.Code(err) == codes.Unimplemented {
			cfg.Log.Warn("this kernel cannot show the state of runners; upgrade it")
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
