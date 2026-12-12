package api

import (
	"context"
	"fmt"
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
	x.s.roll.poll, x.s.roll.upWait, x.s.roll.settle, x.s.roll.quiet = 5*time.Millisecond, 2*time.Second, 10*time.Second, 150*time.Millisecond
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
	w := x.do("POST", "/api/rollout", body)
	return rollResp{w.Code, w.Body.String()}
}

func (x *rollRig) finish() *rollRun {
	x.t.Helper()
	x.s.roll.wg.Wait()
	return x.s.latestRoll(context.Background())
}

func hostIn(t *testing.T, run *rollRun, name string) rollHost {
	t.Helper()
	for _, h := range run.Hosts {
		if h.Name == name {
			return h
		}
	}
	t.Fatalf("no %s in %+v", name, run.Hosts)
	return rollHost{}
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

func TestRollDockerOneServerAtATime(t *testing.T) {
	x := newRollRig(t)
	x.server(autoHostA, "alpha", true,
		wire.Container{ID: "a1", Name: "web", State: "running"},
		wire.Container{ID: "a2", Name: "once", State: "running", Labels: map[string]string{"restart": "no"}},
		wire.Container{ID: "a3", Name: "old", State: "exited"})
	x.server(autoHostB, "beta", true, wire.Container{ID: "b1", Name: "db", State: "running"})
	x.server(scopeHostC, "gamma", false)                             // nothing newer in its repository
	x.db.hosts[rollHostD] = store.Host{ID: rollHostD, Name: "delta"} // offline

	ids := `["` + autoHostA + `","` + scopeHostC + `","` + rollHostD + `","` + autoHostB + `"]`
	if r := x.start(`{"kind":"docker","hosts":` + ids + `,"confirm":4}`); r.code != http.StatusAccepted {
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
	if h := hostIn(t, run, "alpha"); h.State != rollDone || h.From != "29.10.1" || h.To != "29.10.2" || h.Version != "29.10.2" || strings.Join(h.Stopped, ",") != "once" {
		t.Errorf("alpha: %+v", h)
	}
	if h := hostIn(t, run, "beta"); h.State != rollDone || len(h.Stopped) != 0 {
		t.Errorf("beta: %+v", h)
	}
	if h := hostIn(t, run, "gamma"); h.State != rollCurrent {
		t.Errorf("gamma: %+v", h)
	}
	if h := hostIn(t, run, "delta"); h.State != rollSkipped || h.Reason != "offline" {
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
	if !strings.Contains(x.db.settings[settingRollLast], `"state":"done"`) {
		t.Errorf("saved: %s", x.db.settings[settingRollLast])
	}
}

func TestRollDockerStopsWhenAnUpgradeFails(t *testing.T) {
	x := newRollRig(t)
	a := x.server(autoHostA, "alpha", true)
	a.opErrors[wire.OpDockerUpgrade] = "apt-get: held broken packages"
	x.server(autoHostB, "beta", true)
	x.start(`{"kind":"docker","hosts":["` + autoHostA + `","` + autoHostB + `"],"confirm":2}`)
	run := x.finish()
	if h := hostIn(t, run, "alpha"); h.State != rollFailed || !strings.Contains(h.Reason, "held broken") {
		t.Errorf("alpha: %+v", h)
	}
	if h := hostIn(t, run, "beta"); h.State != rollNotRun {
		t.Errorf("beta: %+v", h)
	}
	if got := strings.Join(x.events, ", "); got != "start alpha" {
		t.Errorf("events: %s", got)
	}
}

func TestRollDockerStopsWhenAServerDoesntComeBack(t *testing.T) {
	x := newRollRig(t)
	x.s.roll.upWait = 200 * time.Millisecond
	x.server(autoHostA, "alpha", true)
	x.server(autoHostB, "beta", true)
	x.never["alpha"] = true
	x.start(`{"kind":"docker","hosts":["` + autoHostA + `","` + autoHostB + `"],"confirm":2}`)
	run := x.finish()
	if h := hostIn(t, run, "alpha"); h.State != rollFailed || !strings.Contains(h.Reason, "didn't come back") {
		t.Errorf("alpha: %+v", h)
	}
	if h := hostIn(t, run, "beta"); h.State != rollNotRun {
		t.Errorf("beta: %+v", h)
	}
}

func TestRollDockerStopAfterTheCurrentServer(t *testing.T) {
	x := newRollRig(t)
	a := x.server(autoHostA, "alpha", true)
	x.server(autoHostB, "beta", true)
	inner := a.onOp
	a.onOp = func(op wire.Operation) {
		inner(op)
		if op.Kind == wire.OpDockerUpgrade {
			if w := x.do("POST", "/api/rollout/stop", ""); w.Code != http.StatusOK {
				t.Errorf("stop: %d %s", w.Code, w.Body)
			}
		}
	}
	x.start(`{"kind":"docker","hosts":["` + autoHostA + `","` + autoHostB + `"],"confirm":2}`)
	run := x.finish()
	if h := hostIn(t, run, "alpha"); h.State != rollDone {
		t.Errorf("alpha (finished, not cut off): %+v", h)
	}
	if h := hostIn(t, run, "beta"); h.State != rollNotRun {
		t.Errorf("beta: %+v", h)
	}
	if !run.Stopping || run.StoppedBy != "ann" {
		t.Errorf("run: %+v", run)
	}
}

func TestRollDockerHubServerLastAndAfterItsRestart(t *testing.T) {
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
	x.start(`{"kind":"docker","hosts":["` + autoHostA + `","` + autoHostB + `"],"confirm":2}`)
	run := x.finish()
	if got := strings.Join(x.events, ", "); got != "start beta, back beta, start alpha" {
		t.Errorf("order: %s", got)
	}
	if h := hostIn(t, run, "alpha"); !h.HubHost || h.State != rollUpdating {
		t.Errorf("alpha: %+v", h)
	}

	// The hub restarts: it reads the run back, still marked running then.
	saved := x.db.settings[settingRollLast]
	saved = strings.Replace(saved, `"running":false`, `"running":true`, 1)
	x.db.settings[settingRollLast] = saved
	x.s.roll.run, x.s.roll.loaded = nil, false
	got := getJSON[rollRun](t, x.autoRig, "/api/rollout")
	if h := hostIn(t, &got, "alpha"); h.State != rollUpdating || h.Reason == "" || got.Running {
		t.Errorf("before alpha reports its new version: %+v", got)
	}
	a.a.Handle(wire.AgentMessage{Hello: &wire.Hello{DockerVersion: "29.10.2"}}, nil)
	got = getJSON[rollRun](t, x.autoRig, "/api/rollout")
	if h := hostIn(t, &got, "alpha"); h.State != rollDone || h.Version != "29.10.2" || h.Reason != "" {
		t.Errorf("after: %+v", h)
	}
	if h := hostIn(t, &got, "beta"); h.State != rollDone {
		t.Errorf("beta: %+v", h)
	}
}

func TestRollDockerRequests(t *testing.T) {
	x := newRollRig(t)
	x.server(autoHostA, "alpha", true)
	x.server(autoHostB, "beta", true)
	both := `["` + autoHostA + `","` + autoHostB + `"]`
	for body, want := range map[string]int{
		`{"kind":"docker","hosts":` + both + `,"confirm":1}`:                              http.StatusBadRequest, // says the wrong number
		`{"kind":"docker","hosts":` + both + `}`:                                          http.StatusBadRequest,
		`{"kind":"docker","hosts":[],"confirm":0}`:                                        http.StatusBadRequest,
		`{"kind":"docker","hosts":["` + autoHostA + `","` + autoHostA + `"],"confirm":2}`: http.StatusBadRequest,
		`{"kind":"docker","hosts":["` + someUUID + `"],"confirm":1}`:                      http.StatusNotFound,
	} {
		if r := x.start(body); r.code != want {
			t.Errorf("%s: %d %s, want %d", body, r.code, r.body, want)
		}
	}
	if x.s.rollRunning() || len(x.events) > 0 {
		t.Fatal("a refused request started something")
	}

	// While one runs: no second run, and no single upgrade either.
	x.s.roll.upWait = time.Second
	x.never["alpha"] = true
	if r := x.start(`{"kind":"docker","hosts":` + both + `,"confirm":2}`); r.code != http.StatusAccepted {
		t.Fatalf("start: %d %s", r.code, r.body)
	}
	if r := x.start(`{"kind":"docker","hosts":["` + autoHostB + `"],"confirm":1}`); r.code != http.StatusConflict {
		t.Errorf("second run: %d %s", r.code, r.body)
	}
	if w := x.do("POST", "/api/hosts/"+autoHostB+"/docker/upgrade", `{"confirm":"beta"}`); w.Code != http.StatusConflict {
		t.Errorf("single upgrade during a run: %d %s", w.Code, w.Body)
	}
	x.do("POST", "/api/rollout/stop", "")
	x.s.roll.wg.Wait()
	if w := x.do("POST", "/api/rollout/stop", ""); w.Code != http.StatusConflict {
		t.Errorf("stop with nothing running: %d", w.Code)
	}
}

// osServer adds a server with OS updates waiting (pkgs packages; docker:
// they include Docker). Installing takes a moment, then the server says
// how it went (exit); with docker, its containers stop and come back
// (except restart: no) and the agent reconnects, as when Docker restarts.
func (x *rollRig) osServer(id, name string, pkgs int, docker bool, exit int, cs ...wire.Container) *fakeHost {
	h := x.host(id, name, cs...)
	h.opErrors = map[string]string{}
	var list []wire.OSPackage
	for i := range pkgs {
		list = append(list, wire.OSPackage{Name: fmt.Sprintf("pkg%d", i), From: "1", To: "2"})
	}
	waiting := wire.HostOSStatus{Manager: "apt", Packages: list, Security: 1, Systemd: true, CanInstall: true, RestartsDocker: docker,
		LastUpgrade: &wire.OSUpgradeResult{At: 100, Exit: 0}}
	h.opResults = map[string]any{wire.OpHostOSStatus: waiting}
	h.onOp = func(op wire.Operation) {
		if op.Kind != wire.OpHostOSUpgrade {
			return
		}
		x.mu.Lock()
		if x.busy != "" {
			x.t.Errorf("%s installs while %s still is", name, x.busy)
		}
		x.busy = name
		x.events = append(x.events, "start "+name+" "+op.Arg)
		x.mu.Unlock()
		running := waiting
		running.UpgradeRunning = true
		h.mu.Lock()
		h.opResults[wire.OpHostOSUpgrade] = running
		h.opResults[wire.OpHostOSStatus] = running
		h.mu.Unlock()
		go func() {
			time.Sleep(30 * time.Millisecond)
			if docker {
				h.mu.Lock()
				for i := range h.containers {
					h.containers[i].State = "exited"
				}
				h.mu.Unlock()
				h.snapshot()
			}
			done := wire.HostOSStatus{Manager: "apt", Packages: []wire.OSPackage{}, Systemd: true, CanInstall: true, RebootRequired: true,
				LastUpgrade: &wire.OSUpgradeResult{At: 200, Exit: exit}}
			h.mu.Lock()
			h.opResults[wire.OpHostOSStatus] = done
			h.mu.Unlock()
			if docker {
				// The agent reconnects once Docker is back.
				time.Sleep(20 * time.Millisecond)
				// A new connection: a new fake agent with the server's state.
				h.mu.Lock()
				back := &fakeHost{rig: x.autoRig, containers: append([]wire.Container(nil), h.containers...), updates: map[string]bool{},
					opResults: map[string]any{wire.OpHostOSStatus: done}, opErrors: map[string]string{}}
				h.mu.Unlock()
				for i := range back.containers {
					if back.containers[i].Labels["restart"] != "no" {
						back.containers[i].State = "running"
					}
				}
				back.a = x.s.Reg.Attach(id, name, func() {})
				back.a.Handle(wire.AgentMessage{Hello: &wire.Hello{DockerVersion: "29.10.2"}}, nil)
				go back.serve()
				x.t.Cleanup(func() { x.s.Reg.Detach(back.a) })
				back.snapshot()
			}
			x.mu.Lock()
			x.busy = ""
			x.events = append(x.events, "back "+name)
			x.mu.Unlock()
		}()
	}
	return h
}

func TestRollOSOneServerAtATime(t *testing.T) {
	x := newRollRig(t)
	x.osServer(autoHostA, "alpha", 3, false, 0, wire.Container{ID: "a1", Name: "web", State: "running"})
	x.osServer(autoHostB, "beta", 2, true, 0,
		wire.Container{ID: "b1", Name: "db", State: "running"},
		wire.Container{ID: "b2", Name: "once", State: "running", Labels: map[string]string{"restart": "no"}})
	x.osServer(scopeHostC, "gamma", 0, false, 0) // up to date
	ids := `["` + autoHostA + `","` + autoHostB + `","` + scopeHostC + `"]`
	if r := x.start(`{"kind":"os","hosts":` + ids + `,"confirm":3}`); r.code != http.StatusAccepted {
		t.Fatalf("start: %d %s", r.code, r.body)
	}
	run := x.finish()
	if run.Kind != "os" || run.Running || run.Halted != "" {
		t.Fatalf("run: %+v", run)
	}
	// Only the server whose updates include Docker is told every container restarts.
	if got := strings.Join(x.settledEvents(), ", "); got != "start alpha install, back alpha, start beta restart-all, back beta" {
		t.Errorf("order: %s", got)
	}
	if h := hostIn(t, run, "alpha"); h.State != rollDone || h.Packages != 3 || h.Security != 1 || h.RestartsDocker || !h.Reboot || len(h.Stopped) != 0 {
		t.Errorf("alpha: %+v", h)
	}
	if h := hostIn(t, run, "beta"); h.State != rollDone || !h.RestartsDocker || strings.Join(h.Stopped, ",") != "once" {
		t.Errorf("beta: %+v", h)
	}
	if h := hostIn(t, run, "gamma"); h.State != rollCurrent {
		t.Errorf("gamma: %+v", h)
	}
	var installs []string
	for _, e := range x.audit {
		if e.Action == "host.os_upgrade" {
			installs = append(installs, e.Target)
		}
	}
	if strings.Join(installs, ",") != "alpha,beta" {
		t.Errorf("audited installs: %v", installs)
	}
}

func TestRollOSStopsWhenAnInstallFails(t *testing.T) {
	x := newRollRig(t)
	x.osServer(autoHostA, "alpha", 3, false, 100) // apt exits 100
	x.osServer(autoHostB, "beta", 2, false, 0)
	x.start(`{"kind":"os","hosts":["` + autoHostA + `","` + autoHostB + `"],"confirm":2}`)
	run := x.finish()
	if h := hostIn(t, run, "alpha"); h.State != rollFailed || !strings.Contains(h.Reason, "exited with 100") {
		t.Errorf("alpha: %+v", h)
	}
	if h := hostIn(t, run, "beta"); h.State != rollNotRun {
		t.Errorf("beta: %+v", h)
	}
	if !strings.HasPrefix(run.Halted, "alpha: ") {
		t.Errorf("halted: %q", run.Halted)
	}
}

func TestRollOSStopsWhenTheInstallDoesntFinish(t *testing.T) {
	x := newRollRig(t)
	x.s.roll.osWait = 200 * time.Millisecond
	a := x.osServer(autoHostA, "alpha", 3, false, 0)
	inner := a.onOp
	a.onOp = func(op wire.Operation) { // starts, never finishes
		if op.Kind == wire.OpHostOSUpgrade {
			running := wire.HostOSStatus{Manager: "apt", Systemd: true, CanInstall: true, UpgradeRunning: true}
			a.mu.Lock()
			a.opResults[wire.OpHostOSStatus] = running
			a.mu.Unlock()
			return
		}
		inner(op)
	}
	x.osServer(autoHostB, "beta", 2, false, 0)
	x.start(`{"kind":"os","hosts":["` + autoHostA + `","` + autoHostB + `"],"confirm":2}`)
	run := x.finish()
	if h := hostIn(t, run, "alpha"); h.State != rollFailed || !strings.Contains(h.Reason, "didn't finish") {
		t.Errorf("alpha: %+v", h)
	}
	if h := hostIn(t, run, "beta"); h.State != rollNotRun {
		t.Errorf("beta: %+v", h)
	}
}

// Asked to, a run stops when containers don't come back; otherwise it
// lists them and carries on.
func TestRollStopsWhenContainersDontComeBack(t *testing.T) {
	for _, stop := range []bool{true, false} {
		t.Run(fmt.Sprint(stop), func(t *testing.T) {
			x := newRollRig(t)
			x.server(autoHostA, "alpha", true,
				wire.Container{ID: "a1", Name: "web", State: "running"},
				wire.Container{ID: "a2", Name: "once", State: "running", Labels: map[string]string{"restart": "no"}})
			x.server(autoHostB, "beta", true, wire.Container{ID: "b1", Name: "db", State: "running"})
			x.start(fmt.Sprintf(`{"kind":"docker","hosts":["%s","%s"],"confirm":2,"stopOnStopped":%v}`, autoHostA, autoHostB, stop))
			run := x.finish()
			if h := hostIn(t, run, "alpha"); h.State != rollDone || strings.Join(h.Stopped, ",") != "once" {
				t.Errorf("alpha: %+v", h)
			}
			beta := hostIn(t, run, "beta")
			if stop {
				if beta.State != rollNotRun || run.Halted != "alpha: once not running again" {
					t.Errorf("beta %+v, halted %q", beta, run.Halted)
				}
			} else if beta.State != rollDone || run.Halted != "" {
				t.Errorf("beta %+v, halted %q", beta, run.Halted)
			}
		})
	}
}

func TestRollKindAndOneAtATimeAcrossKinds(t *testing.T) {
	x := newRollRig(t)
	x.server(autoHostA, "alpha", true)
	if r := x.start(`{"kind":"apps","hosts":["` + autoHostA + `"],"confirm":1}`); r.code != http.StatusBadRequest {
		t.Errorf("unknown kind: %d", r.code)
	}
	x.s.roll.upWait = time.Second
	x.never["alpha"] = true
	if r := x.start(`{"kind":"docker","hosts":["` + autoHostA + `"],"confirm":1}`); r.code != http.StatusAccepted {
		t.Fatalf("start: %d %s", r.code, r.body)
	}
	// An OS run, or one server's OS install, waits for it.
	if r := x.start(`{"kind":"os","hosts":["` + autoHostA + `"],"confirm":1}`); r.code != http.StatusConflict {
		t.Errorf("OS run during a Docker run: %d %s", r.code, r.body)
	}
	if w := x.do("POST", "/api/hosts/"+autoHostA+"/os/upgrade", `{"confirm":"alpha"}`); w.Code != http.StatusConflict {
		t.Errorf("one OS install during a run: %d %s", w.Code, w.Body)
	}
	x.s.roll.wg.Wait()
}

// settledEvents waits for the fake servers to finish, then lists what
// happened.
func (x *rollRig) settledEvents() []string {
	for range 200 {
		x.mu.Lock()
		busy := x.busy
		x.mu.Unlock()
		if busy == "" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	return append([]string(nil), x.events...)
}
