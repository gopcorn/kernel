// kernel/runners.go

package kernel

import (
	"context"
	"io"
	"net/http"
	"sort"
	"time"

	"github.com/gopcorn/kernel/sdk"
	"github.com/gopcorn/kernel/sdk/runner"
)

// startRunners starts the Runner of every feature that has one. Start calls it
// after every Init has finished and before /readyz says ready.
func (k *Kernel) startRunners() {
	if len(k.runnerFeat) == 0 {
		return
	}
	k.runners = runner.New(k.runnerCfg, k.log)
	k.runners.SetLocker(k.locker)
	for i, r := range k.runnerFeat {
		name := k.runnerName[i]
		if sp, ok := r.(sdk.Specer); ok && sp.RunnerSpec().Exclusive && k.localLock {
			k.log.Warn("an exclusive runner uses a lock in this process only: with several kernel instances it runs on each (set DATABASE_URL, REDIS_URL or VALKEY_URL)", "feature", name)
		}
		k.runners.Add(name, r, func() bool { return k.flagEnabled(name) })
	}
	k.runners.Start(context.Background())
}

// StopRunners cancels every runner and waits for them to return, each for at
// most its stop timeout. Call it after the servers have stopped. It returns an
// error that names the runners that did not stop.
func (k *Kernel) StopRunners(ctx context.Context) error {
	k.stopSampler()
	if k.runners == nil {
		return nil
	}
	return k.runners.Stop(ctx)
}

// remoteRunnersTTL is how long a report from a features process stays fresh. The
// client sends one every 2 seconds.
const remoteRunnersTTL = 15 * time.Second

type remoteReport struct {
	at    time.Time
	infos []runner.Info
}

// SetRemoteRunners records the runners that a features process reports. It
// replaces the earlier report of the same process.
func (k *Kernel) SetRemoteRunners(process string, infos []runner.Info) {
	k.remoteMu.Lock()
	defer k.remoteMu.Unlock()
	if k.remote == nil {
		k.remote = map[string]remoteReport{}
	}
	k.remote[process] = remoteReport{at: time.Now(), infos: infos}
}

// RunnerInfos reports the state of every runner: those of this process and
// those that features processes reported. A report that stopped coming shows
// its runners as "unknown".
func (k *Kernel) RunnerInfos() []runner.Info {
	var out []runner.Info
	if k.runners != nil {
		out = append(out, k.runners.Infos()...)
	}
	k.remoteMu.Lock()
	for process, rep := range k.remote {
		stale := time.Since(rep.at) > remoteRunnersTTL
		for _, i := range rep.infos {
			i.Process = process
			if stale {
				i.State, i.Ready = "unknown", false
			}
			out = append(out, i)
		}
	}
	k.remoteMu.Unlock()
	sort.Slice(out, func(a, b int) bool {
		if out[a].Feature != out[b].Feature {
			return out[a].Feature < out[b].Feature
		}
		return out[a].Name < out[b].Name
	})
	return out
}

// runnerProblems is what keeps /readyz from saying ready because of runners. A
// report that went stale is not a problem: the features process may be
// restarting, and the kernel cannot tell.
func (k *Kernel) runnerProblems() []string {
	var out []string
	if k.runners != nil {
		out = append(out, k.runners.Problems()...)
	}
	k.remoteMu.Lock()
	for _, rep := range k.remote {
		if time.Since(rep.at) <= remoteRunnersTTL {
			out = append(out, runner.ProblemsOf(rep.infos)...)
		}
	}
	k.remoteMu.Unlock()
	return out
}

// runnerMetrics is the one metrics source for local and remote runners.
type runnerMetrics struct{ k *Kernel }

func (m runnerMetrics) WritePrometheus(w io.Writer) { runner.WriteMetrics(w, m.k.RunnerInfos()) }

// GET /admin/runners
func (k *Kernel) listRunners(w http.ResponseWriter, r *http.Request) {
	out := k.RunnerInfos()
	if out == nil {
		out = []runner.Info{}
	}
	writeJSON(w, http.StatusOK, out)
}

// Locker is the lock that exclusive runners use: the one from WithLocker, or a
// lock in this process. The socket server uses it for the exclusive runners of
// features processes.
func (k *Kernel) Locker() sdk.Locker { return k.locker }
