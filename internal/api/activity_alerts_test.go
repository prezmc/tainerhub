package api

import (
	"context"
	"encoding/json"
	"sort"
	"testing"
	"time"

	"github.com/prezmc/tainerhub/internal/store"
	"github.com/prezmc/tainerhub/internal/wire"
)

// What people do reaches the monitor as notices, and failures stay open.
func TestActivityAlerts(t *testing.T) {
	x := newAutoRig(t)
	f := withAlerts(t, x)
	uid := "u1"
	ctx := context.Background()
	for _, e := range []store.AuditEntry{
		{Actor: "ann", UserID: &uid, Action: "stack.deploy", Target: "alpha/app", HostIDs: []string{autoHostA}},
		{Actor: "ann", UserID: &uid, Action: "stack.pull", Target: "alpha/db", HostIDs: []string{autoHostA}, Detail: json.RawMessage(`{"error":"pull access denied"}`)},
		{Actor: "ann", UserID: &uid, Action: "container.recreate", Target: "alpha/web", HostIDs: []string{autoHostA}, Detail: json.RawMessage(`{"error":"no space left"}`)},
		{Actor: "ann", UserID: &uid, Action: "user.role_changed", Target: "bob", Detail: json.RawMessage(`{"from":"viewer","to":"admin"}`)},
		{Actor: "TainerHub", Action: "stack.deploy", Target: "alpha/auto", HostIDs: []string{autoHostA}},      // an automatic update: its own alerts
		{Actor: "ann", UserID: &uid, Action: "stack.read", Target: "alpha/app", HostIDs: []string{autoHostA}}, // not an activity
	} {
		x.s.alertFromAudit(ctx, e)
	}
	var got []store.Incident
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		f.mu.Lock()
		got = nil
		for _, i := range f.incidents {
			got = append(got, i)
		}
		f.mu.Unlock()
		if len(got) >= 4 {
			break
		}
	}
	time.Sleep(50 * time.Millisecond)
	sort.Slice(got, func(i, j int) bool { return got[i].Title < got[j].Title })
	want := []struct {
		rule, level, title, detail string
		open                       bool
	}{
		{"deployFailed", "error", "Pulling and redeploying stack db on alpha failed", "pull access denied", true},
		{"manualUpdateFailed", "error", "Updating web on alpha failed", "no space left", true},
		{"securityChange", "warning", "ann changed the role of bob", "From viewer to admin.", false},
		{"stackActivity", "info", "ann deployed stack app on alpha", "", false},
	}
	if len(got) != len(want) {
		t.Fatalf("%+v", got)
	}
	for i, w := range want {
		g := got[i]
		if g.Rule != w.rule || g.Level != w.level || g.Title != w.title || g.Detail != w.detail || (g.ResolvedAt == nil) != w.open {
			t.Errorf("%d: %+v, want %+v", i, g, w)
		}
	}
}

// An agent's start-order note becomes an audit entry and a notice.
func TestStartOrderNote(t *testing.T) {
	x := newAutoRig(t)
	f := withAlerts(t, x)
	x.host(autoHostA, "alpha")
	x.s.AgentNote(autoHostA, wire.DockerEvent{Type: "tainerhub", Action: "start_order", Name: "media",
		Detail: `{"stack":"media","restarted":["radarr","sonarr"],"problems":["app: db wasn't healthy after 5m0s"]}`})
	var got []store.Incident
	for deadline := time.Now().Add(2 * time.Second); len(got) == 0 && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		f.mu.Lock()
		got = append([]store.Incident(nil), f.incidents...)
		f.mu.Unlock()
	}
	if len(got) != 1 || got[0].Rule != "stackActivity" || got[0].Host != "alpha" || got[0].Target != "media" ||
		got[0].Title != "After Docker started, TainerHub restarted radarr, sonarr in media on alpha so they start after what they depend on" ||
		got[0].Detail != "Not done: app: db wasn't healthy after 5m0s." {
		t.Fatalf("%+v", got)
	}
}
