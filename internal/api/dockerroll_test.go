package api

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prezmc/tainerhub/internal/store"
	"github.com/prezmc/tainerhub/internal/wire"
)

const rollHostD = "dddddddd-0000-4000-8000-000000000004"

// rollRig: fake servers that upgrade Docker like the real thing: the
// upgrade is answered, then Docker restarts (containers stop, the agent
// comes back on the new version) and the containers come back, except
// ones with restart: no.
type rollRig struct {
	*autoRig
	mu     sync.Mutex
	events []string // "start alpha", "back alpha" in the order they happened
	busy   string   // the server whose Docker is restarting
	// never: these servers never come back on a new version.
	never map[string]bool
}

func newRollRig(t *testing.T) *rollRig {
	x := &rollRig{autoRig: newAutoRig(t), never: map[string]bool{}}
	x.s.dockerLatest.at, x.s.dockerLatest.val = time.Now(), "29.10.2" // no GitHub
	x.s.dockerRoll.poll, x.s.dockerRoll.upWait, x.s.dockerRoll.settle, x.s.dockerRoll.quiet = 5*time.Millisecond, 2*time.Second, 10*time.Second, 150*time.Millisecond
	return x
}

// server adds a connected server on Docker 29.10.1 whose repository offers
// 29.10.2 (available false: nothing newer).
func (x *rollRig) server(id, name string, available bool, cs ...wire.Container) *fakeHost {
	h := x.host(id, name, cs...)
	h.a.Handle(wire.AgentMessage{Hello: &wire.Hello{DockerVersion: "29.10.1"}}, nil)
	h.opResults = map[string]any{wire.OpDockerPlan: wire.DockerPlan{Manager: "apt", Installed: "5:29.10.1-1~debian.12", Candidate: "5:29.10.2-1~debian.12", Systemd: true, Supported: true, Available: available}}
	h.opErrors = map[string]string{}
	h.onOp = func(op wire.Operation) {
		if op.Kind != wire.OpDockerUpgrade {
			return
		}
		x.mu.Lock()
		if x.busy != "" {
			x.t.Errorf("%s's Docker restarts while %s's still is", name, x.busy)
		}
		x.busy = name
		x.events = append(x.events, "start "+name)
		never := x.never[name]
		x.mu.Unlock()
		if never {
			return
		}
		go func() {
			time.Sleep(20 * time.Millisecond)
			h.mu.Lock()
			for i := range h.containers {
				h.containers[i].State = "exited"
			}
			h.mu.Unlock()
			// Its containers stop while Docker restarts; then the agent is
			// back on the new version.
			h.snapshot()
			h.a.Handle(wire.AgentMessage{Hello: &wire.Hello{DockerVersion: "29.10.2"}}, nil)
			time.Sleep(20 * time.Millisecond)
			h.mu.Lock()
			for i := range h.containers {
				if h.containers[i].Labels["restart"] != "no" {
					h.containers[i].State = "running"
				}
			}
			h.mu.Unlock()
			x.mu.Lock()
			x.busy = ""
			x.events = append(x.events, "back "+name)
			x.mu.Unlock()
			h.snapshot()
		}()
	}
	return h
}

type rollResp struct {
	code int
	body string
}

func (x *rollRig) start(body string) rollResp {
	w := x.do("POST", "/api/docker/rollout", body)
	return rollResp{w.Code, w.Body.String()}
}

func (x *rollRig) finish() *dockerRollRun {
	x.t.Helper()
	x.s.dockerRoll.wg.Wait()
	return x.s.latestDockerRoll(context.Background())
}

func rollHost(t *testing.T, run *dockerRollRun, name string) dockerRollHost {
	t.Helper()
	for _, h := range run.Hosts {
		if h.Name == name {
			return h
		}
	}
	t.Fatalf("no %s in %+v", name, run.Hosts)
	return dockerRollHost{}
}

func (x *rollRig) upgrades() []string {
	var out []string
	for _, e := range x.audit {
		if e.Action == "host.docker_upgrade" {
			out = append(out, e.Target)
		}
	}
	return out
}

func TestDockerRollOneServerAtATime(t *testing.T) {
	x := newRollRig(t)
	x.server(autoHostA, "alpha", true,
		wire.Container{ID: "a1", Name: "web", State: "running"},
		wire.Container{ID: "a2", Name: "once", State: "running", Labels: map[string]string{"restart": "no"}},
		wire.Container{ID: "a3", Name: "old", State: "exited"})
	x.server(autoHostB, "beta", true, wire.Container{ID: "b1", Name: "db", State: "running"})
	x.server(scopeHostC, "gamma", false)                             // nothing newer in its repository
	x.db.hosts[rollHostD] = store.Host{ID: rollHostD, Name: "delta"} // offline

	ids := `["` + autoHostA + `","` + scopeHostC + `","` + rollHostD + `","` + autoHostB + `"]`
	if r := x.start(`{"hosts":` + ids + `,"confirm":4}`); r.code != http.StatusAccepted {
		t.Fatalf("start: %d %s", r.code, r.body)
	}
	began := time.Now()
	run := x.finish()
	// "once" (restart: no) never comes back: it moves on once nothing changes
	// for a while, not after the longest wait (10s here).
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("took %s", took)
	}
	if run.Running || run.FinishedAt == nil || run.StartedBy != "ann" {
		t.Fatalf("run: %+v", run)
	}
	if got := strings.Join(x.events, ", "); got != "start alpha, back alpha, start beta, back beta" {
		t.Errorf("order: %s", got)
	}
	if h := rollHost(t, run, "alpha"); h.State != rollDone || h.From != "29.10.1" || h.To != "29.10.2" || h.Version != "29.10.2" || strings.Join(h.Stopped, ",") != "once" {
		t.Errorf("alpha: %+v", h)
	}
	if h := rollHost(t, run, "beta"); h.State != rollDone || len(h.Stopped) != 0 {
		t.Errorf("beta: %+v", h)
	}
	if h := rollHost(t, run, "gamma"); h.State != rollCurrent {
		t.Errorf("gamma: %+v", h)
	}
	if h := rollHost(t, run, "delta"); h.State != rollSkipped || h.Reason != "offline" {
		t.Errorf("delta: %+v", h)
	}
	if got := strings.Join(x.upgrades(), ","); got != "alpha,beta" {
		t.Errorf("audited upgrades: %s", got)
	}
	var all int
	for _, e := range x.audit {
		if e.Action == "host.docker_upgrade_all" {
			all++
		}
	}
	if all != 1 {
		t.Errorf("%d host.docker_upgrade_all entries", all)
	}
	// Saved, for after a restart.
	if !strings.Contains(x.db.settings[settingDockerRollLast], `"state":"done"`) {
		t.Errorf("saved: %s", x.db.settings[settingDockerRollLast])
	}
}

func TestDockerRollStopsWhenAnUpgradeFails(t *testing.T) {
	x := newRollRig(t)
	a := x.server(autoHostA, "alpha", true)
	a.opErrors[wire.OpDockerUpgrade] = "apt-get: held broken packages"
	x.server(autoHostB, "beta", true)
	x.start(`{"hosts":["` + autoHostA + `","` + autoHostB + `"],"confirm":2}`)
	run := x.finish()
	if h := rollHost(t, run, "alpha"); h.State != rollFailed || !strings.Contains(h.Reason, "held broken") {
		t.Errorf("alpha: %+v", h)
	}
	if h := rollHost(t, run, "beta"); h.State != rollNotRun {
		t.Errorf("beta: %+v", h)
	}
	if got := strings.Join(x.events, ", "); got != "start alpha" {
		t.Errorf("events: %s", got)
	}
}

func TestDockerRollStopsWhenAServerDoesntComeBack(t *testing.T) {
	x := newRollRig(t)
	x.s.dockerRoll.upWait = 200 * time.Millisecond
	x.server(autoHostA, "alpha", true)
	x.server(autoHostB, "beta", true)
	x.never["alpha"] = true
	x.start(`{"hosts":["` + autoHostA + `","` + autoHostB + `"],"confirm":2}`)
	run := x.finish()
	if h := rollHost(t, run, "alpha"); h.State != rollFailed || !strings.Contains(h.Reason, "didn't come back") {
		t.Errorf("alpha: %+v", h)
	}
	if h := rollHost(t, run, "beta"); h.State != rollNotRun {
		t.Errorf("beta: %+v", h)
	}
}

func TestDockerRollStopAfterTheCurrentServer(t *testing.T) {
	x := newRollRig(t)
	a := x.server(autoHostA, "alpha", true)
	x.server(autoHostB, "beta", true)
	inner := a.onOp
	a.onOp = func(op wire.Operation) {
		inner(op)
		if op.Kind == wire.OpDockerUpgrade {
			if w := x.do("POST", "/api/docker/rollout/stop", ""); w.Code != http.StatusOK {
				t.Errorf("stop: %d %s", w.Code, w.Body)
			}
		}
	}
	x.start(`{"hosts":["` + autoHostA + `","` + autoHostB + `"],"confirm":2}`)
	run := x.finish()
	if h := rollHost(t, run, "alpha"); h.State != rollDone {
		t.Errorf("alpha (finished, not cut off): %+v", h)
	}
	if h := rollHost(t, run, "beta"); h.State != rollNotRun {
		t.Errorf("beta: %+v", h)
	}
	if !run.Stopping || run.StoppedBy != "ann" {
		t.Errorf("run: %+v", run)
	}
}

func TestDockerRollHubServerLastAndAfterItsRestart(t *testing.T) {
	x := newRollRig(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "local_host_id"), []byte(autoHostA+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	x.s.DataDir = dir
	a := x.server(autoHostA, "alpha", true)
	x.server(autoHostB, "beta", true, wire.Container{ID: "b1", Name: "db", State: "running"})
	// The hub's own server, listed first, goes last; the hub restarts with it.
	inner := a.onOp
	a.onOp = func(op wire.Operation) {
		if op.Kind == wire.OpDockerUpgrade {
			x.mu.Lock()
			x.events = append(x.events, "start alpha")
			x.mu.Unlock()
			return // the hub goes down here
		}
		inner(op)
	}
	x.start(`{"hosts":["` + autoHostA + `","` + autoHostB + `"],"confirm":2}`)
	run := x.finish()
	if got := strings.Join(x.events, ", "); got != "start beta, back beta, start alpha" {
		t.Errorf("order: %s", got)
	}
	if h := rollHost(t, run, "alpha"); !h.HubHost || h.State != rollUpdating {
		t.Errorf("alpha: %+v", h)
	}

	// The hub restarts: it reads the run back, still marked running then.
	saved := x.db.settings[settingDockerRollLast]
	saved = strings.Replace(saved, `"running":false`, `"running":true`, 1)
	x.db.settings[settingDockerRollLast] = saved
	x.s.dockerRoll.run, x.s.dockerRoll.loaded = nil, false
	got := getJSON[dockerRollRun](t, x.autoRig, "/api/docker/rollout")
	if h := rollHost(t, &got, "alpha"); h.State != rollUpdating || h.Reason == "" || got.Running {
		t.Errorf("before alpha reports its new version: %+v", got)
	}
	a.a.Handle(wire.AgentMessage{Hello: &wire.Hello{DockerVersion: "29.10.2"}}, nil)
	got = getJSON[dockerRollRun](t, x.autoRig, "/api/docker/rollout")
	if h := rollHost(t, &got, "alpha"); h.State != rollDone || h.Version != "29.10.2" || h.Reason != "" {
		t.Errorf("after: %+v", h)
	}
	if h := rollHost(t, &got, "beta"); h.State != rollDone {
		t.Errorf("beta: %+v", h)
	}
}

func TestDockerRollRequests(t *testing.T) {
	x := newRollRig(t)
	x.server(autoHostA, "alpha", true)
	x.server(autoHostB, "beta", true)
	both := `["` + autoHostA + `","` + autoHostB + `"]`
	for body, want := range map[string]int{
		`{"hosts":` + both + `,"confirm":1}`:                              http.StatusBadRequest, // says the wrong number
		`{"hosts":` + both + `}`:                                          http.StatusBadRequest,
		`{"hosts":[],"confirm":0}`:                                        http.StatusBadRequest,
		`{"hosts":["` + autoHostA + `","` + autoHostA + `"],"confirm":2}`: http.StatusBadRequest,
		`{"hosts":["` + someUUID + `"],"confirm":1}`:                      http.StatusNotFound,
	} {
		if r := x.start(body); r.code != want {
			t.Errorf("%s: %d %s, want %d", body, r.code, r.body, want)
		}
	}
	if x.s.dockerRollRunning() || len(x.events) > 0 {
		t.Fatal("a refused request started something")
	}

	// While one runs: no second run, and no single upgrade either.
	x.s.dockerRoll.upWait = time.Second
	x.never["alpha"] = true
	if r := x.start(`{"hosts":` + both + `,"confirm":2}`); r.code != http.StatusAccepted {
		t.Fatalf("start: %d %s", r.code, r.body)
	}
	if r := x.start(`{"hosts":["` + autoHostB + `"],"confirm":1}`); r.code != http.StatusConflict {
		t.Errorf("second run: %d %s", r.code, r.body)
	}
	if w := x.do("POST", "/api/hosts/"+autoHostB+"/docker/upgrade", `{"confirm":"beta"}`); w.Code != http.StatusConflict {
		t.Errorf("single upgrade during a run: %d %s", w.Code, w.Body)
	}
	x.do("POST", "/api/docker/rollout/stop", "")
	x.s.dockerRoll.wg.Wait()
	if w := x.do("POST", "/api/docker/rollout/stop", ""); w.Code != http.StatusConflict {
		t.Errorf("stop with nothing running: %d", w.Code)
	}
}
