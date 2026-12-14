package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prezmc/tainerhub/internal/store"
	"github.com/prezmc/tainerhub/internal/wire"
)

// Power users (see owner.go): they manage the stacks they created and those
// stacks' containers, nothing else.

const (
	stackMine   = "5d7c8f0e-0000-4000-8000-0000000000c1"
	stackTheirs = "5d7c8f0e-0000-4000-8000-0000000000c2"
	stackMineB  = "5d7c8f0e-0000-4000-8000-0000000000c3"
	stackOld    = "5d7c8f0e-0000-4000-8000-0000000000c4" // from before owners were recorded
	powerID     = "a0000000-0000-4000-8000-000000000001"
	otherID     = "a0000000-0000-4000-8000-000000000002"
)

// ownedRoutes are the routes power users may use, on what they own. A
// route added here is a decision: say why in owner.go.
var ownedRoutes = map[string]ownRule{
	"POST /api/hosts/{id}/containers/{cid}/{action}": mineContainer,
	"GET /api/hosts/{id}/containers/{cid}/recreate":  mineContainer,
	"POST /api/hosts/{id}/containers/{cid}/recreate": mineContainer,
	"POST /api/stacks/{sid}/{action}":                mineStack,
	"POST /api/stacks/{sid}/rollback":                mineStack,
	"PUT /api/stacks/{sid}":                          mineStack,
	"DELETE /api/stacks/{sid}":                       mineStack,
	"GET /api/stacks/{sid}/rename":                   mineStack,
	"POST /api/stacks/{sid}/rename":                  mineStack,
	"POST /api/stacks":                               mineCreate,
	"POST /api/stacks/preflight":                     mineCreate,
	"GET /api/dockerhub/search":                      mineCreate,
	"GET /api/dockerhub/tags":                        mineCreate,
}

func labelled(c wire.Container) wire.Container {
	c.Labels = map[string]string{"com.docker.compose.project.working_dir": "/stacks/" + c.Project}
	return c
}

// newOwnerRig: host alpha with a power user's stack "mine", someone else's
// "theirs", an old stack without an owner and a plain container; host beta
// with another stack of the power user's. The caller is the power user,
// limited to alpha.
func newOwnerRig(t *testing.T) (*autoRig, *fakeHost) {
	t.Helper()
	x := newAutoRig(t)
	h := x.host(autoHostA, "alpha",
		labelled(wire.Container{ID: "c-mine", Name: "mine-web-1", Image: "nginx:1", Project: "mine", State: "running"}),
		labelled(wire.Container{ID: "c-theirs", Name: "theirs-web-1", Image: "nginx:1", Project: "theirs", State: "running"}),
		labelled(wire.Container{ID: "c-old", Name: "old-web-1", Image: "nginx:1", Project: "old", State: "running"}),
		wire.Container{ID: "c-plain", Name: "plain", Image: "nginx:1", State: "running"},
		// Labelled with the power user's project, but not deployed from its folder.
		wire.Container{ID: "c-spoof", Name: "spoof", Image: "nginx:1", Project: "mine", State: "running",
			Labels: map[string]string{"com.docker.compose.project.working_dir": "/home/someone/mine"}},
		// Named like another container's ID.
		labelled(wire.Container{ID: "c-mine2", Name: "c-theirs", Image: "nginx:1", Project: "mine", State: "running"}),
	)
	h.anyStack = true
	x.host(autoHostB, "beta", labelled(wire.Container{ID: "c-far", Name: "far-web-1", Image: "nginx:1", Project: "far", State: "running"}))
	add := func(id, host, name, owner string) {
		st := deployedStack(name, "services: {}\n")
		st.ID, st.HostID, st.OwnerID = id, host, owner
		x.db.stacks[id] = st
	}
	add(stackMine, autoHostA, "mine", powerID)
	add(stackTheirs, autoHostA, "theirs", otherID)
	add(stackOld, autoHostA, "old", "")
	add(stackMineB, autoHostB, "far", powerID)
	x.user = store.User{ID: powerID, Username: "pat", Role: "power", Scoped: true, Hosts: []string{autoHostA}}
	return x, h
}

func TestOwnedRoutesAreTheListedOnes(t *testing.T) {
	seen := map[string]bool{}
	for _, rt := range (&Server{}).routes() {
		if rt.own == mineNone {
			continue
		}
		seen[rt.pattern] = true
		if want, ok := ownedRoutes[rt.pattern]; !ok || want != rt.own {
			t.Errorf("%s has ownership rule %d: list it in ownedRoutes", rt.pattern, rt.own)
		}
		if rt.own == mineCreate && strings.Contains(rt.pattern, "{") && !strings.Contains(rt.pattern, "/api/dockerhub") {
			t.Errorf("%s names something in its path but only checks the caller may create", rt.pattern)
		}
	}
	for p := range ownedRoutes {
		if !seen[p] {
			t.Errorf("ownedRoutes lists %s, which has no ownership rule", p)
		}
	}
}

// Every other route above viewer refuses power users outright, even on
// their own stack and container.
func TestPowerUserRefusedElsewhere(t *testing.T) {
	x, h := newOwnerRig(t)
	for _, rt := range x.s.routes() {
		if rt.own != mineNone || roleRank[rt.role] <= roleRank["power"] {
			continue
		}
		method, path := pathFor(rt.pattern, autoHostA, stackMine)
		path = strings.Replace(path, "/containers/c1", "/containers/c-mine", 1)
		w := httptest.NewRecorder()
		x.h.ServeHTTP(w, x.req(method, path, "{}"))
		if w.Code != http.StatusForbidden {
			t.Errorf("%s %s: %d %s, want 403", method, path, w.Code, strings.TrimSpace(w.Body.String()))
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.actions) != 0 || len(h.stackCmds) != 0 || len(h.ops) != 0 {
		t.Fatalf("refused requests reached the agent: %v %v %v", h.actions, h.stackCmds, h.ops)
	}
}

func TestPowerUserManagesOwnContainers(t *testing.T) {
	x, h := newOwnerRig(t)
	for _, tc := range []struct {
		path string
		want int
		sent string // the container the agent was asked to act on
	}{
		{"/api/hosts/" + autoHostA + "/containers/c-mine/restart", http.StatusNoContent, "c-mine"},
		{"/api/hosts/" + autoHostA + "/containers/mine-web-1/stop", http.StatusNoContent, "c-mine"}, // by name
		{"/api/hosts/" + autoHostA + "/containers/c-mine/remove", http.StatusNoContent, "c-mine"},
		{"/api/hosts/" + autoHostA + "/containers/c-theirs/stop", http.StatusForbidden, ""},     // ID of theirs, name of mine
		{"/api/hosts/" + autoHostA + "/containers/theirs-web-1/stop", http.StatusForbidden, ""}, // someone else's
		{"/api/hosts/" + autoHostA + "/containers/c-old/stop", http.StatusForbidden, ""},        // nobody's
		{"/api/hosts/" + autoHostA + "/containers/c-plain/stop", http.StatusForbidden, ""},      // not a stack's
		{"/api/hosts/" + autoHostA + "/containers/c-spoof/stop", http.StatusForbidden, ""},      // labelled, not deployed by TainerHub
		{"/api/hosts/" + autoHostA + "/containers/c-nothere/stop", http.StatusForbidden, ""},    // unknown
		{"/api/hosts/" + autoHostB + "/containers/c-far/stop", http.StatusNotFound, ""},         // theirs, on a host out of reach
		{"/api/hosts/" + autoHostA + "/containers/c-theirs/recreate", http.StatusForbidden, ""}, // GET preview below
		{"/api/hosts/" + autoHostA + "/containers/c-mine/exec", http.StatusForbidden, ""},       // terminals: admins
		{"/api/hosts/" + autoHostA + "/containers/c-mine/remove-with-volumes", http.StatusForbidden, ""},
		{"/api/hosts/" + autoHostA + "/containers/c-mine/move", http.StatusForbidden, ""},
	} {
		h.mu.Lock()
		h.actions = nil
		h.mu.Unlock()
		w := x.do("POST", tc.path, "{}")
		if w.Code != tc.want {
			t.Errorf("POST %s: %d %s, want %d", tc.path, w.Code, strings.TrimSpace(w.Body.String()), tc.want)
			continue
		}
		h.mu.Lock()
		got := ""
		if len(h.actions) == 1 {
			got = h.actions[0].ContainerID
		}
		h.mu.Unlock()
		if got != tc.sent {
			t.Errorf("POST %s: agent asked about %q, want %q", tc.path, got, tc.sent)
		}
	}
	if w := x.do("GET", "/api/hosts/"+autoHostA+"/containers/c-mine/recreate", ""); w.Code != http.StatusOK {
		t.Errorf("recreate preview of own container: %d %s", w.Code, w.Body)
	}
	if w := x.do("GET", "/api/hosts/"+autoHostA+"/containers/c-theirs/recreate", ""); w.Code != http.StatusForbidden {
		t.Errorf("recreate preview of theirs: %d %s", w.Code, w.Body)
	}
	// Seeing stays as for viewers: logs and details of anything in reach.
	if w := x.do("GET", "/api/hosts/"+autoHostA+"/containers/c-theirs/trends", ""); w.Code == http.StatusForbidden {
		t.Errorf("trends of another's container: %d", w.Code)
	}
}

func TestPowerUserManagesOwnStacks(t *testing.T) {
	x, h := newOwnerRig(t)
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{"POST", "/api/stacks/" + stackMine + "/restart", http.StatusAccepted},
		{"POST", "/api/stacks/" + stackTheirs + "/restart", http.StatusForbidden},
		{"POST", "/api/stacks/" + stackOld + "/stop", http.StatusForbidden},
		{"POST", "/api/stacks/" + stackMineB + "/stop", http.StatusNotFound}, // their own, on a host out of reach
		{"PUT", "/api/stacks/" + stackTheirs, http.StatusForbidden},
		{"DELETE", "/api/stacks/" + stackTheirs, http.StatusForbidden},
		{"DELETE", "/api/stacks/" + stackMine + "?forget=1", http.StatusForbidden},
		{"POST", "/api/stacks/" + stackMine + "/move", http.StatusForbidden},
		{"PUT", "/api/stacks/" + stackMine + "/auto-update", http.StatusForbidden},
	} {
		w := x.do(tc.method, tc.path, "{}")
		if w.Code != tc.want {
			t.Errorf("%s %s: %d %s, want %d", tc.method, tc.path, w.Code, strings.TrimSpace(w.Body.String()), tc.want)
		}
	}
	waitFor(t, func() bool { h.mu.Lock(); defer h.mu.Unlock(); return len(h.stackCmds) == 1 })
	h.mu.Lock()
	if c := h.stackCmds[0]; c.Name != "mine" || c.Action != wire.StackRestart {
		t.Errorf("agent got %+v", c)
	}
	h.mu.Unlock()

	// Files: their own stack's are visible, others' stay hidden.
	me := x.user
	if !filesVisible(me, x.db.stacks[stackMine]) || filesVisible(me, x.db.stacks[stackTheirs]) || filesVisible(me, x.db.stacks[stackOld]) {
		t.Error("files visibility")
	}
	if filesVisible(store.User{ID: powerID, Role: "viewer"}, x.db.stacks[stackMine]) {
		t.Error("a viewer sees files")
	}
	// The stack list says whose each stack is, for the "Only mine" filter.
	var list []stackSummary
	_ = json.Unmarshal(x.do("GET", "/api/stacks", "").Body.Bytes(), &list)
	for _, s := range list {
		if s.Name == "mine" && s.OwnerID != powerID {
			t.Errorf("stack list: %+v", s)
		}
	}
}

func TestPowerUserCantAdoptOrTakeOver(t *testing.T) {
	x, _ := newOwnerRig(t)
	body := `{"hostId":"` + autoHostA + `","name":"plainproj","compose":"services: {}","adopt":true}`
	if w := x.do("POST", "/api/stacks", body); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "take over") {
		t.Errorf("adopt: %d %s", w.Code, w.Body)
	}
	// A new stack on a host out of reach.
	body = `{"hostId":"` + autoHostB + `","name":"x","compose":"services: {}"}`
	if w := x.do("POST", "/api/stacks", body); w.Code != http.StatusNotFound {
		t.Errorf("create on beta: %d %s", w.Code, w.Body)
	}
	for _, p := range []string{"/api/stacks/takeover-check", "/api/stacks/takeover-source"} {
		method := "POST"
		if strings.HasSuffix(p, "source") {
			method = "GET"
		}
		if w := x.do(method, p, "{}"); w.Code != http.StatusForbidden {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
}

// A stack a power user saved deploys restricted: the hub says so to the
// agent, and won't deploy it with an agent that can't check it.
func TestRestrictedDeploys(t *testing.T) {
	x, h := newOwnerRig(t)
	st := x.db.stacks[stackMine]
	st.Restricted = true
	x.db.stacks[stackMine] = st
	w := x.do("POST", "/api/stacks/"+stackMine+"/deploy", "")
	if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "too old") {
		t.Fatalf("deploy with an old agent: %d %s", w.Code, w.Body)
	}
	// An agent that checks compose files but not who owns a removed
	// stack's leftovers (security review 2026-12-10, H2) is too old too.
	h.a.Handle(wire.AgentMessage{Hello: &wire.Hello{OwnProject: "tainerhub", Stacks: &wire.StackSupport{Dir: "/stacks", Rollback: true, Restricted: true}}}, nil)
	if w := x.do("POST", "/api/stacks/"+stackMine+"/deploy", ""); w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "too old") {
		t.Fatalf("deploy with an agent that doesn't record owners: %d %s", w.Code, w.Body)
	}
	h.a.Handle(wire.AgentMessage{Hello: &wire.Hello{OwnProject: "tainerhub", Stacks: &wire.StackSupport{Dir: "/stacks", Rollback: true, Restricted: true, Owners: true}}}, nil)
	if w := x.do("POST", "/api/stacks/"+stackMine+"/deploy", ""); w.Code != http.StatusAccepted {
		t.Fatalf("deploy: %d %s", w.Code, w.Body)
	}
	waitFor(t, func() bool { h.mu.Lock(); defer h.mu.Unlock(); return len(h.stackCmds) == 1 })
	h.mu.Lock()
	defer h.mu.Unlock()
	if c := h.stackCmds[0]; !c.Restricted || c.Action != wire.StackDeploy || c.StackID != stackMine || c.Moved {
		t.Fatalf("agent got %+v, want a restricted deploy of stack %s", c, stackMine)
	}
}

// Operators outrank power users: they run any stack, but change only the
// ones they created (and those deploy restricted too).
func TestOperatorEditsOnlyOwnStacks(t *testing.T) {
	x, _ := newOwnerRig(t)
	x.user = store.User{ID: otherID, Username: "olly", Role: "operator"}
	if w := x.do("POST", "/api/stacks/"+stackMine+"/restart", ""); w.Code != http.StatusAccepted {
		t.Errorf("operator restarts another's stack: %d %s", w.Code, w.Body)
	}
	for _, p := range []string{stackMine, stackOld} {
		if w := x.do("PUT", "/api/stacks/"+p, `{"compose":"services: {}"}`); w.Code != http.StatusForbidden {
			t.Errorf("operator edits %s: %d %s", p, w.Code, w.Body)
		}
	}
	if w := x.do("DELETE", "/api/stacks/"+stackMine, ""); w.Code != http.StatusForbidden {
		t.Errorf("operator deletes another's stack: %d", w.Code)
	}
}

// Viewers still can't do any of it, not even on a stack recorded as theirs
// (say, from before they were made a viewer).
func TestViewerCantUseOwnedRoutes(t *testing.T) {
	x, h := newOwnerRig(t)
	x.user.Role = "viewer"
	for p := range ownedRoutes {
		if strings.HasPrefix(p, "GET /api/dockerhub") {
			continue
		}
		method, path := pathFor(p, autoHostA, stackMine)
		path = strings.Replace(path, "/containers/c1", "/containers/c-mine", 1)
		if w := x.do(method, path, "{}"); w.Code != http.StatusForbidden {
			t.Errorf("viewer %s %s: %d", method, path, w.Code)
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.actions)+len(h.stackCmds) != 0 {
		t.Fatal("a viewer's request reached the agent")
	}
}

func TestOwnsProject(t *testing.T) {
	u := store.User{ID: powerID}
	hello := &wire.Hello{Stacks: &wire.StackSupport{Dir: "/stacks"}}
	stacks := []store.Stack{{HostID: "h", Name: "mine", OwnerID: powerID}, {HostID: "h", Name: "nobody"}}
	c := labelled(wire.Container{Project: "mine"})
	if !ownsProject(u, c, stacks, "h", hello) {
		t.Error("own container refused")
	}
	if ownsProject(u, c, stacks, "other-host", hello) {
		t.Error("same project name on another host counted")
	}
	if ownsProject(u, labelled(wire.Container{Project: "nobody"}), stacks, "h", hello) {
		t.Error("ownerless stack counted")
	}
	if ownsProject(store.User{}, labelled(wire.Container{Project: "nobody"}), stacks, "h", hello) {
		t.Error("empty owner matched empty user")
	}
	if ownsProject(u, c, stacks, "h", &wire.Hello{}) {
		t.Error("counted without knowing the stacks folder")
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out")
}
