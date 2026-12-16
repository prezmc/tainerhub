package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/prezmc/tainerhub/internal/store"
	"github.com/prezmc/tainerhub/internal/wire"
)

// renameRig: host alpha runs stack shop (deployed, a volume shop_data
// holding data and an external one), with an agent that can rename. The
// fake agent's folder is called whatever the last rename it ran (without
// failing) named it.
func renameRig(t *testing.T) (*autoRig, *fakeHost, string) {
	t.Helper()
	x := newAutoRig(t)
	h := x.host(autoHostA, "alpha",
		wire.Container{ID: "c-db", Name: "shop-db-1", Image: "postgres:17", Project: "shop", State: "running"},
		wire.Container{ID: "c-other", Name: "other-web-1", Image: "nginx:1", Project: "other", State: "running"})
	h.a.Handle(wire.AgentMessage{Hello: &wire.Hello{OwnProject: "tainerhub", Stacks: &wire.StackSupport{Dir: "/stacks", Rollback: true, Rename: true}}}, nil)
	h.anyStack = true
	h.answer = func(op wire.Operation) (any, string, bool) {
		h.mu.Lock()
		folder := "shop"
		for _, c := range h.stackCmds {
			if c.Action == wire.StackRename && h.failWith == "" {
				folder = c.NewName
			}
		}
		h.mu.Unlock()
		switch op.Kind {
		case wire.OpStackInspect:
			if op.Target != folder {
				return wire.StackInspect{Dir: "/stacks/" + op.Target}, "", true
			}
			return wire.StackInspect{Dir: "/stacks/" + op.Target, Deployed: true,
				Services: []wire.StackService{{Name: "db", Image: "postgres:17"}},
				Volumes: []wire.StackVolume{
					{Key: "data", Name: op.Target + "_data", Exists: true, Size: 5 << 20},
					{Key: "ext", Name: "outside", External: true, Exists: true, Size: -1},
				}}, "", true
		case wire.OpVolumesList:
			return []wire.Volume{{Name: "shop_data"}, {Name: "outside"}, {Name: "taken_data"}}, "", true
		}
		return nil, "", false
	}
	st := deployedStack("shop", "services:\n  db:\n    image: postgres:17\n")
	st.ID, st.HostID = stackX, autoHostA
	x.db.stacks[st.ID] = st
	return x, h, "/api/stacks/" + stackX + "/rename"
}

func TestRenameStack(t *testing.T) {
	x, h, path := renameRig(t)

	w := x.do("GET", path+"?name=store", "")
	if w.Code != http.StatusOK {
		t.Fatalf("check: %d %s", w.Code, w.Body)
	}
	var rep renameReport
	_ = json.Unmarshal(w.Body.Bytes(), &rep)
	if len(rep.Blockers) != 0 || len(rep.Copy) != 1 || rep.Copy[0].Name != "shop_data" || rep.TotalBytes != 5<<20 ||
		len(rep.Kept) != 1 || rep.Kept[0] != "outside" || rep.Host != "alpha" {
		t.Fatalf("report: %+v", rep)
	}
	if !strings.Contains(strings.Join(rep.Warnings, " "), "shop-db-1 becomes store-db-1") {
		t.Fatalf("warnings: %v", rep.Warnings)
	}

	w = x.do("POST", path, `{"name":" store "}`)
	if w.Code != http.StatusAccepted {
		t.Fatalf("rename: %d %s", w.Code, w.Body)
	}
	waitJob(t, x, w.Body.Bytes())
	if n := x.db.stacks[stackX].Name; n != "store" {
		t.Fatalf("name = %q", n)
	}
	h.mu.Lock()
	cmd := h.stackCmds[len(h.stackCmds)-1]
	h.mu.Unlock()
	if cmd.Action != wire.StackRename || cmd.Name != "shop" || cmd.NewName != "store" || cmd.StackID != stackX {
		t.Fatalf("command: %+v", cmd)
	}
	e := lastAudit(t, x, "stack.rename")
	if e.Target != "alpha/shop" || !strings.Contains(string(e.Detail), `"to":"store"`) || !strings.Contains(string(e.Detail), "shop_data") || strings.Contains(string(e.Detail), "error") {
		t.Fatalf("audit: %+v %s", e, e.Detail)
	}
}

func TestRenameStackFailureKeepsOldName(t *testing.T) {
	x, h, path := renameRig(t)
	h.failWith = "start store: docker compose exited with code 1; it runs under its old name shop again"
	w := x.do("POST", path, `{"name":"store"}`)
	if w.Code != http.StatusAccepted {
		t.Fatalf("rename: %d %s", w.Code, w.Body)
	}
	var res struct{ JobID string }
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	j := x.s.jobs.get(res.JobID)
	errText := ""
	for i := 0; i < 500; i++ {
		if _, _, done, e, _ := j.read(0); done {
			errText = e
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(errText, "old name shop") {
		t.Fatalf("job error = %q", errText)
	}
	if n := x.db.stacks[stackX].Name; n != "shop" {
		t.Fatalf("name = %q, want shop back", n)
	}
	if e := lastAudit(t, x, "stack.rename"); !strings.Contains(string(e.Detail), "error") {
		t.Fatalf("audit: %s", e.Detail)
	}
}

func TestRenameStackRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, newName, want string
		setup               func(x *autoRig, h *fakeHost)
	}{
		{"invalid", "Bad Name", "lowercase letters", nil},
		{"same", "shop", "called shop already", nil},
		{"own project", "tainerhub", "TainerHub's own", nil},
		{"running project", "other", "already running", nil},
		{"stack name taken", "taken", "already has a stack called taken", func(x *autoRig, _ *fakeHost) {
			st := deployedStack("taken", "services: {}\n")
			st.ID, st.HostID = stackMine, autoHostA
			x.db.stacks[st.ID] = st
		}},
		{"volume taken", "taken", "volume called taken_data", nil},
		{"rolled back", "store", "rolled back", func(x *autoRig, _ *fakeHost) {
			st := x.db.stacks[stackX]
			at := time.Now()
			st.RolledBackTo = &at
			x.db.stacks[stackX] = st
		}},
		{"never deployed", "store", "hasn't been deployed", func(x *autoRig, _ *fakeHost) {
			st := x.db.stacks[stackX]
			st.DeployedAt = nil
			x.db.stacks[stackX] = st
		}},
		{"absolute path", "store", "full path (/stacks/shop)", func(x *autoRig, _ *fakeHost) {
			st := x.db.stacks[stackX]
			st.Compose += "    volumes:\n      - /stacks/shop/data:/data\n"
			x.db.stacks[stackX] = st
		}},
		{"old agent", "store", "too old to rename", func(_ *autoRig, h *fakeHost) {
			h.a.Handle(wire.AgentMessage{Hello: &wire.Hello{Stacks: &wire.StackSupport{Dir: "/stacks"}}}, nil)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x, h, path := renameRig(t)
			if tc.setup != nil {
				tc.setup(x, h)
			}
			body, _ := json.Marshal(map[string]string{"name": tc.newName})
			w := x.do("POST", path, string(body))
			if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), tc.want) {
				t.Fatalf("%d %s, want 409 with %q", w.Code, w.Body, tc.want)
			}
			if x.db.stacks[stackX].Name != "shop" {
				t.Fatal("renamed anyway")
			}
			h.mu.Lock()
			defer h.mu.Unlock()
			if len(h.stackCmds) > 0 {
				t.Fatalf("sent %+v", h.stackCmds)
			}
		})
	}
}

func TestRenameStackPowerUser(t *testing.T) {
	x, h := newOwnerRig(t)
	h.a.Handle(wire.AgentMessage{Hello: &wire.Hello{OwnProject: "tainerhub", Stacks: &wire.StackSupport{Dir: "/stacks", Rename: true}}}, nil)
	if w := x.do("POST", "/api/stacks/"+stackTheirs+"/rename", `{"name":"x"}`); w.Code != http.StatusForbidden {
		t.Fatalf("someone else's stack: %d %s", w.Code, w.Body)
	}
	// Their own: past the ownership check (the fake agent's checks follow).
	if w := x.do("GET", "/api/stacks/"+stackMine+"/rename?name=mine2", ""); w.Code != http.StatusOK {
		t.Fatalf("own stack: %d %s", w.Code, w.Body)
	}
}

func lastAudit(t *testing.T, x *autoRig, action string) (e store.AuditEntry) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		x.mu.Lock()
		for i := len(x.audit) - 1; i >= 0; i-- {
			if x.audit[i].Action == action {
				e = x.audit[i]
				x.mu.Unlock()
				return e
			}
		}
		x.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no %s audit entry", action)
	return e
}

func TestFixedVolumes(t *testing.T) {
	got := fixedVolumes("volumes:\n  a:\n    name: root_a\n  b:\n  c: {driver: local}\n  d:\n    name: ${COMPOSE_PROJECT_NAME}_d\n")
	if len(got) != 1 || !got["a"] {
		t.Fatalf("fixed: %v", got)
	}
	if len(fixedVolumes(": not yaml")) != 0 {
		t.Fatal("unreadable file")
	}
}
