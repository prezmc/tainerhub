package api

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prezmc/tainerhub/internal/store"
	"github.com/prezmc/tainerhub/internal/wire"
)

// rebootable makes h's agent one that can reboot its server, started at
// started. When asked to, the server drops off, and a new agent process
// connects with the containers started again (not restart: no); then
// rebooted is called with it. never: it doesn't come back.
func (x *autoRig) rebootable(h *fakeHost, id, name string, started int64, never bool, rebooted func(*fakeHost)) {
	h.a.Handle(wire.AgentMessage{Hello: &wire.Hello{Reboot: true, Started: started}}, nil)
	inner := h.onOp
	h.onOp = func(op wire.Operation) {
		if op.Kind != wire.OpHostReboot {
			if inner != nil {
				inner(op)
			}
			return
		}
		if op.Arg != "reboot" {
			x.t.Errorf("reboot arg %q", op.Arg)
		}
		go func() {
			time.Sleep(60 * time.Millisecond) // the agent answers first
			h.mu.Lock()
			back := &fakeHost{rig: x, containers: append([]wire.Container(nil), h.containers...), updates: map[string]bool{},
				opResults: map[string]any{}, opErrors: map[string]string{}}
			for k, v := range h.opResults {
				back.opResults[k] = v
			}
			h.mu.Unlock()
			x.s.Reg.Detach(h.a)
			if never {
				return
			}
			time.Sleep(20 * time.Millisecond)
			for i := range back.containers {
				if back.containers[i].Labels["restart"] != "no" {
					back.containers[i].State = "running"
				} else {
					back.containers[i].State = "exited"
				}
			}
			back.a = x.s.Reg.Attach(id, name, func() {})
			back.a.Handle(wire.AgentMessage{Hello: &wire.Hello{Reboot: true, Started: started + 1}}, nil)
			go back.serve()
			x.t.Cleanup(func() { x.s.Reg.Detach(back.a) })
			back.snapshot()
			if rebooted != nil {
				rebooted(back)
			}
		}()
	}
}

func TestRebootHost(t *testing.T) {
	x := newRollRig(t)
	h := x.host(autoHostA, "alpha", wire.Container{ID: "a1", Name: "web", State: "running"})
	done := make(chan *fakeHost, 1)
	x.rebootable(h, autoHostA, "alpha", 100, false, func(b *fakeHost) { done <- b })

	if w := x.do("POST", "/api/hosts/"+autoHostA+"/reboot", `{"confirm":"beta"}`); w.Code != http.StatusBadRequest {
		t.Errorf("wrong name: %d", w.Code)
	}
	if len(h.ops) != 0 {
		t.Fatalf("asked the server before the OK: %v", h.ops)
	}
	w := x.do("POST", "/api/hosts/"+autoHostA+"/reboot", `{"confirm":"alpha"}`)
	if w.Code != http.StatusAccepted || !strings.Contains(w.Body.String(), `"state":"rebooting"`) {
		t.Fatalf("reboot: %d %s", w.Code, w.Body)
	}
	if w := x.do("POST", "/api/hosts/"+autoHostA+"/reboot", `{"confirm":"alpha"}`); w.Code != http.StatusConflict && w.Code != http.StatusServiceUnavailable {
		t.Errorf("a second reboot meanwhile: %d", w.Code)
	}
	var reboots []store.AuditEntry
	for _, e := range x.audit {
		if e.Action == "host.reboot" {
			reboots = append(reboots, e)
		}
	}
	if len(reboots) != 1 || reboots[0].Target != "alpha" {
		t.Errorf("audit: %+v", reboots)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("no reboot")
	}
	if e := x.s.rebootOf(autoHostA); e == nil || e.State != "back" || e.BackAt == nil {
		t.Errorf("after: %+v", e)
	}
}

// A reconnection of the same agent process is a network blip, not the
// server back from its reboot.
func TestRebootNotBackOnABlip(t *testing.T) {
	x := newRollRig(t)
	h := x.host(autoHostA, "alpha")
	h.a.Handle(wire.AgentMessage{Hello: &wire.Hello{Reboot: true, Started: 100}}, nil)
	if w := x.do("POST", "/api/hosts/"+autoHostA+"/reboot", `{"confirm":"alpha"}`); w.Code != http.StatusAccepted {
		t.Fatalf("reboot: %d %s", w.Code, w.Body)
	}
	cur := h.a
	reconnect := func(started int64) {
		x.s.Reg.Detach(cur)
		cur = x.s.Reg.Attach(autoHostA, "alpha", func() {})
		cur.Handle(wire.AgentMessage{Hello: &wire.Hello{Reboot: true, Started: started}}, nil)
	}
	t.Cleanup(func() { x.s.Reg.Detach(cur) })
	reconnect(100)
	if e := x.s.rebootOf(autoHostA); e.State != "rebooting" {
		t.Errorf("after a blip: %s", e.State)
	}
	reconnect(200)
	if e := x.s.rebootOf(autoHostA); e.State != "back" {
		t.Errorf("after a new agent process: %s", e.State)
	}
}

func TestRebootRefused(t *testing.T) {
	x := newRollRig(t)
	x.host(autoHostA, "alpha") // an agent from before reboots
	w := x.do("POST", "/api/hosts/"+autoHostA+"/reboot", `{"confirm":"alpha"}`)
	if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "too old") {
		t.Errorf("old agent: %d %s", w.Code, w.Body)
	}
	if x.s.rebootOf(autoHostA) != nil {
		t.Error("followed a reboot that didn't start")
	}
	// The server says no (an install running there).
	b := x.host(autoHostB, "beta")
	b.a.Handle(wire.AgentMessage{Hello: &wire.Hello{Reboot: true, Started: 1}}, nil)
	b.opErrors = map[string]string{wire.OpHostReboot: "updates are being installed on this server; reboot once they've finished"}
	if w := x.do("POST", "/api/hosts/"+autoHostB+"/reboot", `{"confirm":"beta"}`); w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "being installed") {
		t.Errorf("busy: %d %s", w.Code, w.Body)
	}
}

func TestRollOSRebootsWhenAsked(t *testing.T) {
	x := newRollRig(t)
	reboot := func(h *fakeHost, id, name string, never bool) {
		x.rebootable(h, id, name, 100, never, func(*fakeHost) {
			x.mu.Lock()
			x.events = append(x.events, "rebooted "+name)
			x.mu.Unlock()
		})
	}
	a := x.osServer(autoHostA, "alpha", 3, false, 0, wire.Container{ID: "a1", Name: "web", State: "running"})
	reboot(a, autoHostA, "alpha", false)
	b := x.osServer(autoHostB, "beta", 2, false, 0)
	reboot(b, autoHostB, "beta", false)
	if r := x.start(`{"kind":"os","hosts":["` + autoHostA + `","` + autoHostB + `"],"confirm":2,"stopOnStopped":true,"reboot":true}`); r.code != http.StatusAccepted {
		t.Fatalf("start: %d %s", r.code, r.body)
	}
	run := x.finish()
	if !run.Reboot || run.Halted != "" {
		t.Fatalf("run: %+v", run)
	}
	if got := strings.Join(x.settledEvents(), ", "); got != "start alpha install, back alpha, rebooted alpha, start beta install, back beta, rebooted beta" {
		t.Errorf("order: %s", got)
	}
	for _, n := range []string{"alpha", "beta"} {
		if h := hostIn(t, run, n); h.State != rollDone || h.Reboot || !h.Rebooted || len(h.Stopped) != 0 {
			t.Errorf("%s: %+v", n, h)
		}
	}
}

func TestRollOSStopsWhenAServerIsntBackFromItsReboot(t *testing.T) {
	x := newRollRig(t)
	x.s.roll.rebootWait = 300 * time.Millisecond
	a := x.osServer(autoHostA, "alpha", 3, false, 0)
	x.rebootable(a, autoHostA, "alpha", 100, true, nil)
	x.osServer(autoHostB, "beta", 2, false, 0)
	x.start(`{"kind":"os","hosts":["` + autoHostA + `","` + autoHostB + `"],"confirm":2,"reboot":true}`)
	run := x.finish()
	if h := hostIn(t, run, "alpha"); h.State != rollFailed || !strings.Contains(h.Reason, "wasn't back") {
		t.Errorf("alpha: %+v", h)
	}
	if h := hostIn(t, run, "beta"); h.State != rollNotRun {
		t.Errorf("beta: %+v", h)
	}
}

// Without reboot, or on the hub's own server, nothing reboots.
func TestRollOSRebootOnlyWhenAskedAndNotTheHub(t *testing.T) {
	for _, tc := range []struct {
		name   string
		reboot bool
		hub    bool
	}{{"not asked", false, false}, {"hub", true, true}} {
		t.Run(tc.name, func(t *testing.T) {
			x := newRollRig(t)
			if tc.hub {
				dir := t.TempDir()
				if err := os.WriteFile(filepath.Join(dir, "local_host_id"), []byte(autoHostA), 0o600); err != nil {
					t.Fatal(err)
				}
				x.s.DataDir = dir
			}
			a := x.osServer(autoHostA, "alpha", 3, false, 0)
			x.rebootable(a, autoHostA, "alpha", 100, false, func(*fakeHost) { t.Error("rebooted") })
			x.start(`{"kind":"os","hosts":["` + autoHostA + `"],"confirm":1,"reboot":` + map[bool]string{true: "true", false: "false"}[tc.reboot] + `}`)
			run := x.finish()
			h := hostIn(t, run, "alpha")
			if h.State != rollDone || !h.Reboot {
				t.Errorf("alpha: %+v", h)
			}
			if tc.hub != strings.Contains(h.Reason, "runs TainerHub") {
				t.Errorf("reason: %q", h.Reason)
			}
			time.Sleep(100 * time.Millisecond) // a reboot would have come back by now
		})
	}
}
