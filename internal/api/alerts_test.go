package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prezmc/tainerhub/internal/auth"
	"github.com/prezmc/tainerhub/internal/monitor"
	"github.com/prezmc/tainerhub/internal/registry"
	"github.com/prezmc/tainerhub/internal/store"
)

// fakeAlerts is both the handlers' alertStore and the monitor's Store.
type fakeAlerts struct {
	mu         sync.Mutex
	incidents  []store.Incident
	channels   map[string]store.NotifyChannel
	settings   map[string]string
	points     []store.TrendPoint
	sent       map[string]string
	deliveries []store.Delivery
}

func newFakeAlerts() *fakeAlerts {
	return &fakeAlerts{channels: map[string]store.NotifyChannel{}, settings: map[string]string{}, sent: map[string]string{}}
}

func (f *fakeAlerts) ListIncidents(_ context.Context, limit int, _ bool, _ []string) ([]store.Incident, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]store.Incident(nil), f.incidents...), nil // the handler must filter too
}
func (f *fakeAlerts) GetIncident(_ context.Context, id int64) (store.Incident, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, i := range f.incidents {
		if i.ID == id {
			return i, nil
		}
	}
	return store.Incident{}, store.ErrNotFound
}
func (f *fakeAlerts) SaveIncident(_ context.Context, i *store.Incident) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if i.ID == 0 {
		i.ID = int64(len(f.incidents) + 1)
		f.incidents = append(f.incidents, *i)
		return nil
	}
	f.incidents[i.ID-1] = *i
	return nil
}
func (f *fakeAlerts) OpenIncidents(context.Context, time.Time) ([]store.Incident, error) {
	return nil, nil
}
func (f *fakeAlerts) PurgeIncidents(context.Context, time.Time) (int64, error) { return 0, nil }
func (f *fakeAlerts) ListChannels(context.Context) ([]store.NotifyChannel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []store.NotifyChannel
	for _, c := range f.channels {
		out = append(out, c)
	}
	return out, nil
}
func (f *fakeAlerts) GetChannel(_ context.Context, id string) (store.NotifyChannel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.channels[id]
	if !ok {
		return c, store.ErrNotFound
	}
	return c, nil
}
func (f *fakeAlerts) CreateChannel(_ context.Context, c store.NotifyChannel, _ string) (store.NotifyChannel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.channels[c.ID] = c
	return c, nil
}
func (f *fakeAlerts) UpdateChannel(_ context.Context, c store.NotifyChannel, clearToken bool) (store.NotifyChannel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cur, ok := f.channels[c.ID]
	if !ok {
		return c, store.ErrNotFound
	}
	if c.URL == nil {
		c.URL = cur.URL
	}
	if c.Token == nil {
		c.Token = cur.Token
	}
	if clearToken {
		c.Token = nil
	}
	f.channels[c.ID] = c
	return c, nil
}
func (f *fakeAlerts) DeleteChannel(_ context.Context, id string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.channels[id]
	if !ok {
		return "", store.ErrNotFound
	}
	delete(f.channels, id)
	return c.Name, nil
}
func (f *fakeAlerts) ChannelSent(_ context.Context, id string, _ time.Time, e string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent[id] = e
	return nil
}
func (f *fakeAlerts) AddDelivery(_ context.Context, d store.Delivery) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deliveries = append(f.deliveries, d)
	return nil
}
func (f *fakeAlerts) IncidentDeliveries(_ context.Context, id int64) ([]store.Delivery, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []store.Delivery{}
	for _, d := range f.deliveries {
		if d.IncidentID == id {
			out = append(out, d)
		}
	}
	return out, nil
}
func (f *fakeAlerts) SetSetting(_ context.Context, k, v string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.settings[k] = v
	return nil
}
func (f *fakeAlerts) Setting(_ context.Context, k string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.settings[k], nil
}
func (f *fakeAlerts) AddTrendPoints(context.Context, []store.TrendPoint) error { return nil }
func (f *fakeAlerts) RollupTrends(context.Context, time.Time) error            { return nil }
func (f *fakeAlerts) TrendPoints(context.Context, string, string, int, time.Time) ([]store.TrendPoint, error) {
	return nil, nil
}
func (f *fakeAlerts) HostTrendPoints(context.Context, int, time.Time) ([]store.TrendPoint, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]store.TrendPoint(nil), f.points...), nil
}
func (f *fakeAlerts) StorageLows(context.Context, time.Time) (map[string]map[string]int64, error) {
	return nil, nil
}
func (f *fakeAlerts) ListHosts(context.Context) ([]store.Host, error) { return nil, nil }

// withAlerts gives a rig a monitor and alert store.
func withAlerts(t *testing.T, x *autoRig) *fakeAlerts {
	f := newFakeAlerts()
	x.s.alertDB = f
	x.s.DataDir = t.TempDir() // the sealing key
	x.s.Mon = &monitor.Monitor{DB: f, Reg: x.s.Reg, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	return f
}

func init() {
	filteredChecks["GET /api/trends/hosts"] = func(t *testing.T, x *autoRig) {
		f := withAlerts(t, x)
		now := time.Now()
		for _, h := range []string{autoHostA, autoHostB} {
			f.points = append(f.points, store.TrendPoint{HostID: h, At: now.Add(-time.Hour), Samples: 1})
		}
		got := getJSON[map[string]monitor.Series](t, x, "/api/trends/hosts?range=2d")
		var ids []string
		for id := range got {
			ids = append(ids, id)
		}
		onlyHosts(t, "host trends", hostIDs(ids, func(s string) string { return s }), autoHostA)
	}
	filteredChecks["GET /api/incidents"] = func(t *testing.T, x *autoRig) {
		f := withAlerts(t, x)
		f.incidents = []store.Incident{{ID: 1, HostID: autoHostA}, {ID: 2, HostID: autoHostB}, {ID: 3}}
		got := getJSON[[]store.Incident](t, x, "/api/incidents")
		onlyHosts(t, "incidents", hostIDs(got, func(i store.Incident) string { return i.HostID }), autoHostA)
	}
	filteredChecks["GET /api/incidents/{iid}"] = func(t *testing.T, x *autoRig) {
		f := withAlerts(t, x)
		f.incidents = []store.Incident{{ID: 1, HostID: autoHostA}, {ID: 2, HostID: autoHostB}, {ID: 3}}
		if w := x.do("GET", "/api/incidents/1", ""); w.Code != http.StatusOK {
			t.Errorf("own host's incident: %d %s", w.Code, w.Body)
		}
		for _, id := range []string{"2", "3"} {
			if w := x.do("GET", "/api/incidents/"+id, ""); w.Code != http.StatusNotFound {
				t.Errorf("incident %s (another host's, or hub-wide): %d %s", id, w.Code, w.Body)
			}
		}
	}
	filteredChecks["POST /api/incidents/{iid}/dismiss"] = func(t *testing.T, x *autoRig) {
		withAlerts(t, x)
		ctx := context.Background()
		x.s.Mon.UpdateResult(ctx, autoHostA, "alpha", "web", "auto", "pull failed", "")
		x.s.Mon.UpdateResult(ctx, autoHostB, "beta", "db", "auto", "pull failed", "")
		if w := x.do("POST", "/api/incidents/2/dismiss", ""); w.Code != http.StatusNotFound {
			t.Errorf("another host's incident: %d %s", w.Code, w.Body)
		}
		if w := x.do("POST", "/api/incidents/1/dismiss", ""); w.Code != http.StatusOK {
			t.Errorf("own host's incident: %d %s", w.Code, w.Body)
		}
	}
}

func TestChannelsSealedAndTested(t *testing.T) {
	x := newAutoRig(t)
	f := withAlerts(t, x)
	allowLocalTestTargets = true // the fake channel listens on 127.0.0.1
	t.Cleanup(func() { allowLocalTestTargets = false })
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, r.URL.Path+" "+r.Header.Get("Authorization")+" "+string(b))
	}))
	defer srv.Close()

	// Before saving: needs a fresh sign-in too.
	x.fresh = false
	if w := x.do("POST", "/api/notifications/test", `{"kind":"json","url":"`+srv.URL+`/hook"}`); w.Code != http.StatusForbidden || len(got) != 0 {
		t.Fatalf("tested a new channel without a fresh sign-in: %d %v", w.Code, got)
	}
	x.fresh = true
	w := x.do("POST", "/api/notifications/test", `{"kind":"json","url":"`+srv.URL+`/hook","token":"t0k"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"ok":true`) || len(got) != 1 || !strings.Contains(got[0], "Bearer t0k") {
		t.Fatalf("test before saving: %d %s %v", w.Code, w.Body, got)
	}

	x.fresh = false
	if w := x.do("POST", "/api/notifications/channels", `{"name":"x","kind":"json","url":"`+srv.URL+`/hook"}`); w.Code == http.StatusCreated {
		t.Fatal("added a channel without a fresh sign-in")
	}
	x.fresh = true
	w = x.do("POST", "/api/notifications/channels", `{"name":"Phone","kind":"json","url":"`+srv.URL+`/s3cret","token":"t0k"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", w.Code, w.Body)
	}
	var c channelView
	_ = json.Unmarshal(w.Body.Bytes(), &c)
	if strings.Contains(w.Body.String(), "s3cret") || strings.Contains(w.Body.String(), "t0k") || !c.HasToken || c.Target != srv.URL {
		t.Fatalf("the reply shows a secret or misses the target: %s", w.Body)
	}
	saved := f.channels[c.ID]
	if strings.Contains(string(saved.URL), "s3cret") || len(saved.Token) == 0 {
		t.Fatal("URL saved in the clear")
	}

	// Rename it: the URL and token stay.
	if w := x.do("PUT", "/api/notifications/channels/"+c.ID, `{"name":"My phone"}`); w.Code != 200 {
		t.Fatalf("rename: %d %s", w.Code, w.Body)
	}
	got = nil
	w = x.do("POST", "/api/notifications/channels/"+c.ID+"/test", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"ok":true`) || len(got) != 1 || !strings.HasPrefix(got[0], "/s3cret Bearer t0k") {
		t.Fatalf("test saved: %d %s %v", w.Code, w.Body, got)
	}
	if !strings.Contains(got[0], `"event":"test"`) {
		t.Errorf("test message %s", got[0])
	}

	// A bad address is refused.
	if w := x.do("PUT", "/api/notifications/channels/"+c.ID, `{"url":"ftp://x"}`); w.Code != http.StatusBadRequest {
		t.Errorf("bad url: %d", w.Code)
	}
	x.fresh = false
	if w := x.do("DELETE", "/api/notifications/channels/"+c.ID, ""); w.Code != http.StatusForbidden || len(f.channels) != 1 {
		t.Errorf("deleted a channel without a fresh sign-in: %d", w.Code)
	}
	x.fresh = true
	if w := x.do("DELETE", "/api/notifications/channels/"+c.ID, ""); w.Code != http.StatusNoContent || len(f.channels) != 0 {
		t.Errorf("delete: %d", w.Code)
	}
	var acts []string
	for _, e := range x.audit {
		acts = append(acts, e.Action)
	}
	if strings.Join(acts, ",") != "alerts.channel_tested,alerts.channel_added,alerts.channel_changed,alerts.channel_tested,alerts.channel_removed" {
		t.Errorf("audit %v", acts)
	}
}

func TestAlertRulesSaved(t *testing.T) {
	x := newAutoRig(t)
	f := withAlerts(t, x)
	x.fresh = false
	if w := x.do("PUT", "/api/notifications/rules", `{}`); w.Code != http.StatusForbidden || f.settings[monitor.SettingKey] != "" {
		t.Fatalf("changed the rules without a fresh sign-in: %d %s", w.Code, w.Body)
	}
	x.fresh = true
	if w := x.do("PUT", "/api/notifications/rules", `{"diskLow":{"on":true,"value":90}}`); w.Code != http.StatusBadRequest {
		t.Fatalf("out of range: %d %s", w.Code, w.Body)
	}
	r := monitor.DefaultRules()
	r.Offline.Value = 15
	r.CPUHigh.On = false
	b, _ := json.Marshal(r)
	if w := x.do("PUT", "/api/notifications/rules", string(b)); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if got := monitor.ParseRules(f.settings[monitor.SettingKey]); got.Offline.Value != 15 || got.CPUHigh.On {
		t.Errorf("saved %+v", got)
	}
	if got := x.s.Mon.RulesNow(context.Background()); got.Offline.Value != 15 {
		t.Error("the monitor didn't pick up the new rules")
	}
	var v struct {
		Rules monitor.Rules `json:"rules"`
		Kinds []string      `json:"kinds"`
	}
	_ = json.Unmarshal(x.do("GET", "/api/notifications", "").Body.Bytes(), &v)
	if v.Rules.Offline.Value != 15 || len(v.Kinds) != len(monitor.Kinds) {
		t.Errorf("%+v", v)
	}
}

func TestUpdateFailuresReachTheMonitor(t *testing.T) {
	x := newAutoRig(t)
	f := withAlerts(t, x)
	e := store.AuditEntry{Action: "update.auto_failed", Target: "alpha/web", HostIDs: []string{autoHostA}, Detail: json.RawMessage(`{"error":"pull failed"}`)}
	x.s.writeAudit(context.Background(), e)
	deadline := time.Now().Add(2 * time.Second)
	for len(x.s.Mon.Open()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	open := x.s.Mon.Open()
	if len(open) != 1 || open[0].Title != "Automatic update of web on alpha failed" {
		t.Fatalf("%+v", open)
	}
	// Only update failures can be dismissed.
	f.incidents = append(f.incidents, store.Incident{ID: 99, Rule: "unhealthy", HostID: autoHostA})
	if w := x.do("POST", "/api/incidents/99/dismiss", ""); w.Code != http.StatusConflict {
		t.Errorf("dismiss unhealthy: %d", w.Code)
	}
	if w := x.do("POST", "/api/incidents/"+strconv.FormatInt(open[0].ID, 10)+"/dismiss", ""); w.Code != 200 {
		t.Errorf("dismiss: %d %s", w.Code, w.Body)
	}
}

// An API token can't turn alerts off, remove a channel or send a test to a
// new address: those need a fresh sign-in from a session. The Server has
// no Store, so reaching the database would panic.
func TestAlertSettingsRefuseTokens(t *testing.T) {
	s := &Server{freshCheck: func(*http.Request) error { return nil }}
	admin := store.User{ID: "u1", Role: "admin", Username: "ann"}
	for name, h := range map[string]http.HandlerFunc{
		"putAlertRules":  s.putAlertRules,
		"addChannel":     s.addChannel,
		"updateChannel":  s.updateChannel,
		"deleteChannel":  s.deleteChannel,
		"testNewChannel": s.testNewChannel,
	} {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"kind":"json","url":"http://192.0.2.10/hook"}`))
		r.SetPathValue("nid", "6f1c2f2e-6a8e-4a43-9a65-1d0f6ad7b0a1")
		r = withUser(r, admin, &auth.TokenInfo{ID: "t1", Name: "ci"})
		w := httptest.NewRecorder()
		h(w, r)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "API token") {
			t.Errorf("%s: status %d body %s, want 403 naming the API token", name, w.Code, w.Body)
		}
	}
}

func TestTestSendRefusesLocalTargets(t *testing.T) {
	old := lookupHost
	t.Cleanup(func() { lookupHost = old })
	lookupHost = func(_ context.Context, host string) ([]net.IPAddr, error) {
		switch host {
		case "hooks.example":
			return []net.IPAddr{{IP: net.ParseIP("192.0.2.10")}}, nil
		case "sneaky.example": // one public answer and one on this machine
			return []net.IPAddr{{IP: net.ParseIP("198.51.100.7")}, {IP: net.ParseIP("127.0.0.1")}}, nil
		case "meta.example":
			return []net.IPAddr{{IP: net.ParseIP("169.254.169.254")}}, nil
		}
		return nil, errors.New("no such host")
	}
	ctx := context.Background()
	for _, u := range []string{
		"http://127.0.0.1:5432/x", "http://127.9.9.9/x", "http://[::1]/x", "http://0.0.0.0/x", "http://0.1.2.3/x",
		"http://[::]/x", "http://169.254.169.254/latest", "http://[fe80::1]/x", "http://[::ffff:127.0.0.1]/x",
		"https://sneaky.example/x", "https://meta.example/x", "https://nowhere.example/x",
	} {
		if err := checkTestTarget(ctx, u); err == nil {
			t.Errorf("%s: allowed", u)
		}
	}
	for _, u := range []string{"https://hooks.example/x", "http://192.0.2.10:8080/x", "http://[2001:db8::1]/x", "http://198.51.100.7/x"} {
		if err := checkTestTarget(ctx, u); err != nil {
			t.Errorf("%s: %v", u, err)
		}
	}

	// Through the handler: refused before anything is sent.
	x := newAutoRig(t)
	withAlerts(t, x)
	if w := x.do("POST", "/api/notifications/test", `{"kind":"json","url":"http://127.0.0.1:1/hook"}`); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "this machine") {
		t.Errorf("loopback test send: %d %s", w.Code, w.Body)
	}
}

func TestDismissIncidentAudited(t *testing.T) {
	x := newAutoRig(t)
	withAlerts(t, x)
	x.s.Mon.UpdateResult(context.Background(), autoHostA, "alpha", "web", "auto", "pull failed", "")
	if w := x.do("POST", "/api/incidents/1/dismiss", ""); w.Code != http.StatusOK {
		t.Fatalf("dismiss: %d %s", w.Code, w.Body)
	}
	var found bool
	for _, e := range x.audit {
		if e.Action == "alerts.incident_dismissed" {
			found = true
			if e.Target != "alpha/web" || e.Actor != "ann" || !strings.Contains(string(e.Detail), `"rule":"updateFailed"`) {
				t.Errorf("audit entry %+v detail %s", e, e.Detail)
			}
		}
	}
	if !found {
		t.Errorf("no audit entry: %+v", x.audit)
	}
}

// Hub-wide alerts about sign-ins, accounts and security settings are for
// admins only: a failed sign-in notice names the accounts tried.
func TestAdminOnlyAlerts(t *testing.T) {
	x := newAutoRig(t)
	f := withAlerts(t, x)
	f.incidents = []store.Incident{
		{ID: 1, Rule: "signInFailures"}, {ID: 2, Rule: "securityChange"}, {ID: 3, Rule: "userActivity"},
		{ID: 4, Rule: "settingsActivity"}, {ID: 5, Rule: "unhealthy", HostID: autoHostA},
	}
	for _, tc := range []struct {
		who  store.User
		want []int64
	}{
		{store.User{ID: "a", Username: "ann", Role: "admin"}, []int64{1, 2, 3, 4, 5}},
		{store.User{ID: "o", Username: "olly", Role: "owner"}, []int64{1, 2, 3, 4, 5}},
		{store.User{ID: "v", Username: "val", Role: "viewer"}, []int64{5}},
		{store.User{ID: "p", Username: "pat", Role: "power"}, []int64{5}},
		{store.User{ID: "op", Username: "op", Role: "operator"}, []int64{5}},
	} {
		x.user = tc.who
		var ids []int64
		for _, i := range getJSON[[]store.Incident](t, x, "/api/incidents") {
			ids = append(ids, i.ID)
		}
		if !slices.Equal(ids, tc.want) {
			t.Errorf("%s sees %v, want %v", tc.who.Role, ids, tc.want)
		}
		for _, id := range []int64{1, 2, 3, 4} {
			want := http.StatusNotFound
			if slices.Contains(tc.want, id) {
				want = http.StatusOK
			}
			if w := x.do("GET", "/api/incidents/"+strconv.FormatInt(id, 10), ""); w.Code != want {
				t.Errorf("%s: incident %d: %d, want %d", tc.who.Role, id, w.Code, want)
			}
		}
	}

	// The fleet stream's bell: the shared frame for admins, one without
	// the admin-only alerts for everyone else.
	p := fleetPayload{Hosts: []hostView{}, Containers: []containerView{}, Activity: []registry.Activity{}, Alerts: f.incidents}
	shared := []byte("shared")
	if got := userFleetFrame(store.User{Role: "admin"}, shared, p); string(got) != "shared" {
		t.Errorf("admin frame %q", got)
	}
	got := string(userFleetFrame(store.User{Role: "viewer"}, shared, p))
	if !strings.Contains(got, `"id":5`) || strings.Contains(got, "signInFailures") || strings.Contains(got, "securityChange") ||
		strings.Contains(got, "userActivity") || strings.Contains(got, "settingsActivity") {
		t.Errorf("viewer frame %s", got)
	}
	p.Alerts = f.incidents[4:]
	if got := userFleetFrame(store.User{Role: "viewer"}, shared, p); string(got) != "shared" {
		t.Errorf("viewer frame with nothing to hide %q", got)
	}
}

// A failed sign-in tells the monitor the account's own name, or nothing
// when the name typed isn't an account.
func TestSignInFailuresNameOnlyAccounts(t *testing.T) {
	x := newAutoRig(t)
	withAlerts(t, x)
	x.s.userByName = func(_ context.Context, name string) (store.User, error) {
		if strings.EqualFold(name, "Admin") {
			return store.User{Username: "admin"}, nil
		}
		return store.User{}, store.ErrNotFound
	}
	for _, who := range []string{"ADMIN", "[Reset your password](https://evil.example)", "hunter2", "", "admin"} {
		x.s.writeAudit(context.Background(), store.AuditEntry{Action: "login.failed", Target: who})
	}
	// The notice is saved as an incident (notices are never open ones).
	deadline := time.Now().Add(2 * time.Second)
	var detail string
	for time.Now().Before(deadline) {
		is, _ := x.s.als().ListIncidents(context.Background(), 10, false, nil)
		if len(is) > 0 {
			detail = is[0].Detail
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if detail != "Accounts tried: admin. 3 tries used names that aren't accounts here. Someone may be guessing passwords." {
		t.Errorf("detail %q", detail)
	}
}
