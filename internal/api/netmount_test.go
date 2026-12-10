package api

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/prezmc/tainerhub/internal/wire"
)

// "Add network mount" sends the agent OpSelfUpdate with the network mount,
// only when its host stats say it can't see the network, and records it.
func TestNetworkMount(t *testing.T) {
	const id = "0d000000-0000-4000-8000-00000000000d"
	path := "/api/hosts/" + id + "/network-mount"
	x := newRegHarness(t)

	if w := x.do("POST", path, ""); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("offline host: %d %s", w.Code, w.Body)
	}

	a := x.s.Reg.Attach(id, "nas-01", func() {})
	snap := func(hs wire.HostStats) {
		hs.At = time.Now().UnixNano() // a new sample each time
		a.HandleSnapshot(&wire.Snapshot{At: hs.At, Host: &hs}, [32]byte{})
	}
	// An agent from before network figures says nothing: update it first.
	snap(wire.HostStats{MemAvailable: 1})
	if w := x.do("POST", path, ""); w.Code != http.StatusConflict {
		t.Fatalf("agent that doesn't say: %d %s", w.Code, w.Body)
	}
	// One that already sees the network has nothing to add.
	rx := int64(10)
	snap(wire.HostStats{NetRx: &rx, NetTx: &rx})
	if w := x.do("POST", path, ""); w.Code != http.StatusConflict {
		t.Fatalf("agent that sees the network: %d %s", w.Code, w.Body)
	}

	snap(wire.HostStats{NoNet: true})
	got := make(chan wire.Operation, 1)
	go func() {
		for m := range a.Out() {
			if c := m.Command; c != nil && c.Op != nil {
				got <- *c.Op
				a.Handle(wire.AgentMessage{Result: &wire.CommandResult{CommandID: c.ID, OK: true,
					Data: []byte(`{"project":"tainerhub-agent","dir":"/opt/tainerhub-agent","helper":"tainerhub-updater-1"}`)}}, nil)
				return
			}
		}
	}()
	w := x.do("POST", path, "")
	if w.Code != http.StatusAccepted {
		t.Fatalf("add mount: %d %s", w.Code, w.Body)
	}
	if op := <-got; op.Kind != wire.OpSelfUpdate || op.Arg != wire.SelfUpdateAddNetMount || len(op.Auth) != 0 {
		t.Fatalf("sent %+v", op)
	}
	if len(x.audit) != 1 || x.audit[0].Action != "host.network_mount" || !strings.Contains(string(x.audit[0].Detail), "/opt/tainerhub-agent/compose.override.yml") {
		t.Fatalf("audit = %+v", x.audit)
	}

	// Admins only.
	x.user.Role = "operator"
	if w := x.do("POST", path, ""); w.Code != http.StatusForbidden {
		t.Fatalf("operator: %d %s", w.Code, w.Body)
	}
}

func TestSelfUpdateMountArgs(t *testing.T) {
	for arg, ok := range map[string]bool{"": true, wire.SelfUpdateAddCgroupMount: true, wire.SelfUpdateAddNetMount: true, "add-etc-mount": false} {
		err := wire.ValidOperation(wire.Operation{Kind: wire.OpSelfUpdate, Arg: arg})
		if (err == nil) != ok {
			t.Errorf("%q: %v", arg, err)
		}
	}
}
