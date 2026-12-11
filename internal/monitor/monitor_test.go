package monitor

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prezmc/tainerhub/internal/registry"
	"github.com/prezmc/tainerhub/internal/store"
	"github.com/prezmc/tainerhub/internal/wire"
)

// ---- an in-memory store ----

type memStore struct {
	mu        sync.Mutex
	points    []store.TrendPoint
	incidents []*store.Incident
	hosts     []store.Host
	settings  map[string]string
	lows      map[string]map[string]int64
	hourly    []store.TrendPoint
	saves     int
}

func newMemStore() *memStore { return &memStore{settings: map[string]string{}} }

func (s *memStore) AddTrendPoints(_ context.Context, ps []store.TrendPoint) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.points = append(s.points, ps...)
	return nil
}
func (s *memStore) RollupTrends(context.Context, time.Time) error { return nil }
func (s *memStore) TrendPoints(_ context.Context, host, c string, level int, since time.Time) ([]store.TrendPoint, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []store.TrendPoint
	for _, p := range s.points {
		if p.HostID == host && p.Container == c && p.Level == level && !p.At.Before(since) {
			out = append(out, p)
		}
	}
	return out, nil
}
func (s *memStore) HostTrendPoints(_ context.Context, level int, since time.Time) ([]store.TrendPoint, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	src := s.points
	if level == store.TrendHour {
		src = s.hourly
	}
	var out []store.TrendPoint
	for _, p := range src {
		if p.Container == "" && p.Level == level && !p.At.Before(since) {
			out = append(out, p)
		}
	}
	return out, nil
}
func (s *memStore) StorageLows(context.Context, time.Time) (map[string]map[string]int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lows == nil {
		return map[string]map[string]int64{}, nil
	}
	return s.lows, nil
}
func (s *memStore) OpenIncidents(_ context.Context, since time.Time) ([]store.Incident, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []store.Incident
	for _, i := range s.incidents {
		if i.Severity == "problem" && (i.ResolvedAt == nil || !i.ResolvedAt.Before(since)) {
			out = append(out, *i)
		}
	}
	return out, nil
}
func (s *memStore) SaveIncident(_ context.Context, i *store.Incident) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saves++
	cp := *i
	if i.ID == 0 {
		i.ID = int64(len(s.incidents) + 1)
		cp.ID = i.ID
		s.incidents = append(s.incidents, &cp)
		return nil
	}
	*s.incidents[i.ID-1] = cp
	return nil
}
func (s *memStore) PurgeIncidents(context.Context, time.Time) (int64, error) { return 0, nil }
func (s *memStore) ListHosts(context.Context) ([]store.Host, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]store.Host(nil), s.hosts...), nil
}
func (s *memStore) ListChannels(context.Context) ([]store.NotifyChannel, error) { return nil, nil }
func (s *memStore) ChannelSent(context.Context, string, time.Time, string) error {
	return nil
}
func (s *memStore) AddDelivery(context.Context, store.Delivery) error { return nil }
func (s *memStore) Setting(_ context.Context, k string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settings[k], nil
}

// ---- a rig: a monitor, a registry and a clock ----

type rig struct {
	t   *testing.T
	m   *Monitor
	db  *memStore
	reg *registry.Registry
	now time.Time
	ag  map[string]*registry.Agent
}

const hostA = "10000000-0000-4000-8000-000000000001"

func newRig(t *testing.T) *rig {
	x := &rig{t: t, db: newMemStore(), reg: registry.New(), now: time.Now().Truncate(time.Hour).Add(time.Hour), ag: map[string]*registry.Agent{}}
	seen := x.now.Add(-time.Minute)
	x.db.hosts = []store.Host{{ID: hostA, Name: "nas", EnrolledAt: &seen, LastSeenAt: &seen}}
	x.m = &Monitor{DB: x.db, Reg: x.reg, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), now: func() time.Time { return x.now }}
	x.m.queue = make(chan Message, 100)
	x.m.heard = func(*registry.Agent) time.Time { return x.now } // agents keep pinging
	return x
}

func (x *rig) connect(id string) *registry.Agent {
	a := x.reg.Attach(id, "nas", func() {})
	a.Handle(wire.AgentMessage{Hello: &wire.Hello{MemTotal: 8 << 30}}, nil)
	x.ag[id] = a
	return a
}

func (x *rig) snap(id string, cs ...wire.Container) {
	s := &wire.Snapshot{At: x.now.Unix(), Containers: cs}
	x.ag[id].HandleSnapshot(s, [32]byte{})
	x.m.Snapshot(id, s)
}

// advance moves the clock on, checking every TickEvery like Run does.
func (x *rig) advance(d time.Duration) {
	for end := x.now.Add(d); x.now.Before(end); {
		x.now = x.now.Add(TickEvery)
		x.m.Check(context.Background())
	}
}

func (x *rig) messages() []Message {
	var out []Message
	for {
		select {
		case m := <-x.m.queue:
			out = append(out, m)
		default:
			return out
		}
	}
}

func (x *rig) incidents() []store.Incident {
	x.db.mu.Lock()
	defer x.db.mu.Unlock()
	var out []store.Incident
	for _, i := range x.db.incidents {
		out = append(out, *i)
	}
	return out
}

func running(name, status string) wire.Container {
	return wire.Container{ID: name, Name: name, State: "running", Status: status}
}

// ---- trends ----

func TestSnapshotsMakeFiveMinutePoints(t *testing.T) {
	x := newRig(t)
	x.connect(hostA)
	x.m.Check(context.Background()) // learns the host's memory
	cpu := 40.0
	sz := &wire.ContainerSize{RW: 100, Volumes: 900, At: 1}
	for i, c := range []float64{10, 30} {
		x.now = x.now.Add(time.Minute)
		rx, tx := int64(1000+i*2000), int64(100)
		h := &wire.HostStats{At: x.now.Unix(), CPU: &cpu, MemAvailable: 6 << 30, DiskFree: 30 << 30, DiskTotal: 100 << 30, NetRx: &rx, NetTx: &tx}
		s := &wire.Snapshot{At: x.now.Unix(), Host: h, Containers: []wire.Container{
			{Name: "web", State: "running", CPU: c, Mem: int64(i+1) << 20, MemLimit: 8 << 30, Size: sz},
			{Name: "old", State: "exited"},             // no storage measured yet: no point
			{Name: "data", State: "exited", Size: sz}}} // stopped, but uses disk
		x.m.Snapshot(hostA, s)
		x.m.Snapshot(hostA, &wire.Snapshot{At: x.now.Unix(), Host: h}) // the same host sample again
	}
	x.now = x.now.Add(Bucket)
	x.m.flush(context.Background(), false)
	byName := map[string]store.TrendPoint{}
	for _, p := range x.db.points {
		byName[p.Container] = p
	}
	if len(byName) != 3 {
		t.Fatalf("points %+v", x.db.points)
	}
	h := byName[""]
	if *h.CPU != 40 || *h.Mem != 2<<30 || *h.MemTotal != 8<<30 || *h.Disk != 70<<30 || *h.DiskTotal != 100<<30 || h.Samples != 2 {
		t.Errorf("host point %+v", h)
	}
	if h.NetRx == nil || *h.NetRx != 2000 || *h.NetRxMax != 3000 || *h.NetTx != 100 || *h.NetTxMax != 100 {
		t.Errorf("host network %+v", h)
	}
	w := byName["web"]
	if w.NetRx != nil {
		t.Errorf("a container has the host's network: %+v", w)
	}
	if *w.CPU != 20 || *w.CPUMax != 30 || *w.Mem != 3<<19 || *w.MemMax != 2<<20 || *w.Disk != 1000 || w.MemTotal != nil {
		t.Errorf("web point %+v (a limit equal to the host's memory isn't a limit)", w)
	}
	if d := byName["data"]; d.CPU != nil || *d.Disk != 1000 {
		t.Errorf("stopped container %+v", d)
	}
}

func TestDownsample(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	i := func(v int64) *int64 { return &v }
	var ps []Point
	for k := int64(0); k < 10; k++ {
		ps = append(ps, Point{T: 1000 + k*300, CPU: f(float64(k)), CPUMax: f(float64(k * 2)), Mem: i(k * 10), Disk: i(k), NetRx: i(k * 100), NetRxMax: i(k * 150), NetTx: i(7), NetTxMax: i(9), n: 1})
	}
	ps[3].NetRx, ps[3].NetTx = nil, nil // an older agent's period: left out of the average
	out, step := Downsample(ps, 300, 5)
	if len(out) > 5 || len(out) < 3 || step%300 != 0 {
		t.Fatalf("%d points, step %d", len(out), step)
	}
	if *out[0].CPUMax < *out[0].CPU || *out[len(out)-1].Disk != 9 {
		t.Errorf("merged %+v", out)
	}
	last := out[len(out)-1]
	if last.NetRx == nil || *last.NetRxMax != 9*150 || *last.NetTx != 7 || *last.NetTxMax != 9 || *last.NetRx > 900 || *last.NetRx < 100 {
		t.Errorf("merged network %+v", last)
	}
	if same, _ := Downsample(ps, 300, 50); len(same) != 10 {
		t.Error("fewer points than the limit must stay as they are")
	}
}

// ---- incidents ----

func TestUnhealthyOpensOnceThenClearsAndReopens(t *testing.T) {
	x := newRig(t)
	x.connect(hostA)
	x.snap(hostA, running("web", "Up 1 hour (unhealthy)"))
	x.advance(4 * time.Minute)
	if len(x.incidents()) != 0 {
		t.Fatal("opened before lasting 5 minutes")
	}
	x.advance(2 * time.Minute)
	x.snap(hostA, running("web", "Up 1 hour (unhealthy)"))
	x.advance(10 * time.Minute)
	is, ms := x.incidents(), x.messages()
	if len(is) != 1 || is[0].Rule != "unhealthy" || is[0].ResolvedAt != nil || is[0].Target != "web" {
		t.Fatalf("incidents %+v", is)
	}
	if len(ms) != 1 || ms[0].Event != EventProblem || ms[0].Title != "web on nas is unhealthy" || ms[0].IncidentID != is[0].ID {
		t.Fatalf("messages %+v", ms)
	}
	x.snap(hostA, running("web", "Up 1 hour (healthy)"))
	x.advance(2 * time.Minute)
	is, ms = x.incidents(), x.messages()
	if is[0].ResolvedAt == nil || len(ms) != 1 || ms[0].Event != EventRecovery || !strings.HasPrefix(ms[0].Title, "Resolved: ") {
		t.Fatalf("after recovery: %+v %+v", is, ms)
	}
	// Back within 30 minutes: the same incident, and, having said it was
	// over, a message that it's back.
	x.snap(hostA, running("web", "Up 1 hour (unhealthy)"))
	x.advance(6 * time.Minute)
	is, ms = x.incidents(), x.messages()
	if len(is) != 1 || is[0].ResolvedAt != nil || is[0].Reopened != 1 || len(ms) != 1 || ms[0].Event != EventProblem {
		t.Fatalf("reopen: %+v %+v", is, ms)
	}
	x.advance(Cooldown)
	if ms = x.messages(); len(ms) != 0 {
		t.Fatalf("repeated while open: %+v", ms)
	}
}

// A host switched off without closing its connection stays connected
// until the hub gives up on it 90 s later: the wait counts from the last
// time it was heard from.
func TestOfflineCountsFromLastMessage(t *testing.T) {
	x := newRig(t)
	a := x.connect(hostA)
	x.advance(StartGrace + time.Minute)
	off := x.now
	x.m.heard = func(*registry.Agent) time.Time { return off }
	x.messages()
	x.advance(90 * time.Second)
	x.reg.Detach(a)
	x.advance(3*time.Minute + 30*time.Second) // 5 minutes after it went quiet
	is, ms := x.incidents(), x.messages()
	if len(is) != 1 || !is[0].OpenedAt.Equal(off) || len(ms) != 1 {
		t.Fatalf("%+v %+v", is, ms)
	}
	// Back: cleared at once; off again soon after: a new message, since it
	// was said to be back.
	a = x.connect(hostA)
	back := x.now
	x.m.heard = func(*registry.Agent) time.Time { return x.now }
	x.advance(TickEvery)
	if is = x.incidents(); is[0].ResolvedAt == nil || is[0].ResolvedAt.Sub(back) > TickEvery {
		t.Fatalf("not cleared, or wrong end: %+v", is[0])
	}
	x.reg.Detach(a)
	x.advance(6 * time.Minute)
	ms = x.messages()
	if len(ms) != 2 || ms[0].Event != EventRecovery || ms[1].Event != EventProblem {
		t.Fatalf("%+v", ms)
	}
}

func TestOfflineWaitsForGraceAndClears(t *testing.T) {
	x := newRig(t)
	x.m.Check(context.Background()) // starts the monitor at x.now
	x.advance(9 * time.Minute)
	if len(x.incidents()) != 0 {
		t.Fatal("offline alert during the start grace")
	}
	x.advance(2 * time.Minute)
	is := x.incidents()
	if len(is) != 1 || is[0].Rule != "offline" || is[0].Title != "nas is offline" {
		t.Fatalf("incidents %+v", is)
	}
	x.connect(hostA)
	x.advance(TickEvery)
	if is = x.incidents(); is[0].ResolvedAt == nil {
		t.Fatal("reconnecting didn't clear it")
	}
	if ms := x.messages(); len(ms) != 2 || ms[1].Event != EventRecovery {
		t.Fatalf("messages %+v", ms)
	}
}

// The hosts table's last-seen time is from when the agent connected,
// hours ago: going offline must still wait the rule's minutes, and say
// how long it's really been.
func TestOfflineCountsFromLastSeenConnected(t *testing.T) {
	x := newRig(t)
	tenHours := x.now.Add(-10 * time.Hour)
	x.db.hosts[0].LastSeenAt = &tenHours
	a := x.connect(hostA)
	x.advance(StartGrace + time.Minute)
	lastSeen := x.now
	x.reg.Detach(a)
	x.messages()
	x.advance(4 * time.Minute)
	if len(x.incidents()) != 0 {
		t.Fatal("offline alert before 5 minutes")
	}
	x.advance(2 * time.Minute)
	is, ms := x.incidents(), x.messages()
	if len(is) != 1 || !is[0].OpenedAt.Equal(lastSeen) {
		t.Fatalf("began %v, want %v (the last check that saw it connected)", is[0].OpenedAt, lastSeen)
	}
	if len(ms) != 1 || !strings.HasSuffix(ms[0].Body, "It began 5 minutes ago.") || !ms[0].At.Equal(lastSeen) {
		t.Fatalf("%+v", ms)
	}
}

// An incident starts when the problem began and ends when it went away,
// not when the rule's wait ran out.
func TestIncidentTimesAreWhenThingsHappened(t *testing.T) {
	x := newRig(t)
	x.connect(hostA)
	x.snap(hostA, running("web", "Up (healthy)"))
	x.advance(time.Minute)
	sick := x.now
	x.m.Event(hostA, wire.DockerEvent{Type: "container", Action: "health_status: unhealthy", Name: "web"})
	x.advance(2 * time.Minute) // the next snapshot comes later
	x.snap(hostA, running("web", "Up (unhealthy)"))
	x.advance(4 * time.Minute)
	is := x.incidents()
	if len(is) != 1 || !is[0].OpenedAt.Equal(sick) {
		t.Fatalf("began %v, want %v (the health event)", is[0].OpenedAt, sick)
	}
	x.messages()
	x.snap(hostA, running("web", "Up (healthy)"))
	well := x.now
	x.advance(3 * time.Minute) // clears after a minute's wait
	is, ms := x.incidents(), x.messages()
	if is[0].ResolvedAt == nil || is[0].ResolvedAt.Sub(well) > TickEvery {
		t.Fatalf("ended %v, want about %v", is[0].ResolvedAt, well)
	}
	if len(ms) != 1 || !ms[0].At.Equal(*is[0].ResolvedAt) || !strings.HasPrefix(ms[0].Body, "It lasted "+human(is[0].ResolvedAt.Sub(sick))) {
		t.Fatalf("%+v", ms)
	}
}

func TestStoppedBeganWhenItExited(t *testing.T) {
	x := newRig(t)
	x.connect(hostA)
	x.snap(hostA, running("a", "Up"))
	x.advance(TickEvery)
	died := x.now
	x.m.Event(hostA, wire.DockerEvent{Type: "container", Action: "die", Name: "a"})
	x.advance(3 * time.Minute)
	x.snap(hostA, wire.Container{Name: "a", State: "exited", Status: "Exited (2) 3 minutes ago"})
	x.advance(TickEvery)
	if is := x.incidents(); len(is) != 1 || !is[0].OpenedAt.Equal(died) {
		t.Fatalf("%+v, want began %v", is, died)
	}
}

func TestNeverConnectedHostIsNotOffline(t *testing.T) {
	x := newRig(t)
	x.db.hosts[0].EnrolledAt, x.db.hosts[0].LastSeenAt = nil, nil
	x.advance(30 * time.Minute)
	if len(x.incidents()) != 0 {
		t.Fatal("a host that never joined was reported offline")
	}
}

func TestRestartLoopFromEvents(t *testing.T) {
	x := newRig(t)
	x.connect(hostA)
	x.snap(hostA, running("app", "Up 2 seconds"))
	for range 3 {
		x.m.Event(hostA, wire.DockerEvent{Type: "container", Action: "die", Name: "app"})
		x.advance(time.Minute)
	}
	is := x.incidents()
	if len(is) != 1 || is[0].Rule != "restartLoop" || !strings.Contains(is[0].Detail, "3 times") {
		t.Fatalf("incidents %+v", is)
	}
	x.snap(hostA, running("app", "Up 20 minutes"))
	x.advance(16 * time.Minute)
	if is = x.incidents(); is[0].ResolvedAt == nil {
		t.Fatal("quiet for 15 minutes but still open")
	}
}

func TestStoppedUnexpectedly(t *testing.T) {
	x := newRig(t)
	x.connect(hostA)
	x.snap(hostA, running("a", "Up"), running("b", "Up"), running("c", "Up"))
	x.m.Check(context.Background())
	x.reg.AddActivity(registry.Activity{At: x.now, Kind: "user", Action: "stop", HostID: hostA, Container: "c"})
	x.snap(hostA,
		wire.Container{Name: "a", State: "exited", Status: "Exited (1) 5 seconds ago"},
		wire.Container{Name: "b", State: "exited", Status: "Exited (0) 5 seconds ago"},
		wire.Container{Name: "c", State: "exited", Status: "Exited (137) 5 seconds ago"})
	x.advance(TickEvery)
	is := x.incidents()
	if len(is) != 1 || is[0].Target != "a" || !strings.Contains(is[0].Detail, "code 1") {
		t.Fatalf("incidents %+v (b exited cleanly, someone stopped c)", is)
	}
	x.advance(10 * time.Minute)
	if x.incidents()[0].ResolvedAt != nil {
		t.Fatal("cleared while still stopped")
	}
	x.snap(hostA, running("a", "Up"), wire.Container{Name: "b", State: "exited"}, wire.Container{Name: "c", State: "exited"})
	x.advance(TickEvery)
	if x.incidents()[0].ResolvedAt == nil {
		t.Fatal("running again but still open")
	}
}

func TestRemovedContainerClears(t *testing.T) {
	x := newRig(t)
	x.connect(hostA)
	x.snap(hostA, running("web", "Up (unhealthy)"))
	x.advance(6 * time.Minute)
	x.snap(hostA)
	x.advance(TickEvery)
	if is := x.incidents(); len(is) != 1 || is[0].ResolvedAt == nil {
		t.Fatalf("removed container's incident: %+v", is)
	}
}

func TestOfflineHostKeepsContainerIncidents(t *testing.T) {
	x := newRig(t)
	a := x.connect(hostA)
	x.snap(hostA, running("web", "Up (unhealthy)"))
	x.advance(6 * time.Minute)
	x.reg.Detach(a)
	x.advance(5 * time.Minute)
	for _, i := range x.incidents() {
		if i.Rule == "unhealthy" && i.ResolvedAt != nil {
			t.Fatal("a host going offline cleared what's wrong on it")
		}
	}
}

func TestDiskLowHysteresis(t *testing.T) {
	x := newRig(t)
	x.connect(hostA)
	var free int64
	x.m.loadOf = func(string) *registry.HostLoad {
		return &registry.HostLoad{DiskFree: free << 30, DiskTotal: 100 << 30, At: x.now, Since: x.now.Add(-registry.LoadWindow)}
	}
	free = 8
	x.advance(11 * time.Minute)
	is := x.incidents()
	if len(is) != 1 || is[0].Rule != "diskLow" || !strings.Contains(is[0].Detail, "92% used") {
		t.Fatalf("incidents %+v", is)
	}
	free = 11 // above 10% but within the 2-point band: stays open
	x.advance(3 * time.Minute)
	if x.incidents()[0].ResolvedAt != nil {
		t.Fatal("cleared inside the band")
	}
	free = 13
	x.advance(TickEvery)
	if x.incidents()[0].ResolvedAt == nil {
		t.Fatal("didn't clear")
	}
}

func TestHostStrain(t *testing.T) {
	x := newRig(t)
	x.connect(hostA)
	x.m.Check(context.Background())
	cpu := 95.0
	x.m.loadOf = func(string) *registry.HostLoad {
		return &registry.HostLoad{CPU: &cpu, MemAvailable: 400 << 20, At: x.now, Since: x.now.Add(-registry.LoadWindow)}
	}
	x.advance(TickEvery)
	titles := map[string]bool{}
	for _, i := range x.incidents() {
		titles[i.Title] = true
	}
	if !titles["nas is very busy"] || !titles["nas is low on memory"] {
		t.Fatalf("%v", titles)
	}
}

func TestTurningARuleOffClosesQuietly(t *testing.T) {
	x := newRig(t)
	x.connect(hostA)
	x.snap(hostA, running("web", "Up (unhealthy)"))
	x.advance(6 * time.Minute)
	x.messages()
	r := DefaultRules()
	r.Unhealthy.On = false
	x.m.SetRules(r)
	x.advance(TickEvery)
	is := x.incidents()
	if is[0].ResolvedAt == nil || is[0].ResolvedBy != "alert turned off" || len(x.messages()) != 0 {
		t.Fatalf("%+v", is)
	}
}

func TestUpdateResults(t *testing.T) {
	x := newRig(t)
	x.connect(hostA)
	ctx := context.Background()
	x.m.UpdateResult(ctx, hostA, "nas", "plex", "auto", "pull failed: manifest unknown", "")
	is := x.incidents()
	if len(is) != 1 || is[0].Title != "Automatic update of plex on nas failed" || is[0].Detail != "pull failed: manifest unknown" {
		t.Fatalf("%+v", is)
	}
	x.advance(time.Hour) // a check never clears it
	if x.incidents()[0].ResolvedAt != nil {
		t.Fatal("cleared by a check")
	}
	x.m.UpdateResult(ctx, hostA, "nas", "plex", "auto", "", "plex:1 → plex:2")
	if x.incidents()[0].ResolvedAt == nil {
		t.Fatal("a working update didn't clear the failure")
	}
	if len(x.incidents()) != 1 {
		t.Fatal("a notice was made with the rule off")
	}
	r := DefaultRules()
	r.UpdateApplied.On = true
	x.m.SetRules(r)
	x.messages()
	x.m.UpdateResult(ctx, hostA, "nas", "plex", "auto", "", "plex:2 → plex:3")
	is, ms := x.incidents(), x.messages()
	if len(is) != 2 || is[1].Severity != "info" || is[1].ResolvedAt == nil || len(ms) != 1 || ms[0].Event != EventInfo {
		t.Fatalf("notice: %+v %+v", is, ms)
	}
}

func TestDismissUpdateFailure(t *testing.T) {
	x := newRig(t)
	x.m.UpdateResult(context.Background(), hostA, "nas", "", "docker", "apt failed", "")
	inc, ok := x.m.Dismiss(context.Background(), 1, "ann")
	if !ok || inc.ResolvedBy != "ann" || len(x.m.Open()) != 0 {
		t.Fatalf("%+v %v", inc, ok)
	}
}

func TestStorageGrowth(t *testing.T) {
	x := newRig(t)
	x.connect(hostA)
	x.db.lows = map[string]map[string]int64{hostA: {"cache": 12 * gb, "db": 2 * gb}}
	x.snap(hostA,
		wire.Container{Name: "cache", State: "running", Size: &wire.ContainerSize{RW: 38 * gb, At: 1}},
		wire.Container{Name: "db", State: "running", Size: &wire.ContainerSize{Volumes: 3 * gb, At: 1}}) // grew 50%, under 5 GB
	x.advance(TickEvery)
	is := x.incidents()
	if len(is) != 1 || is[0].Target != "cache" || is[0].Title != "cache on nas grew by 26 GB in a day" {
		t.Fatalf("%+v", is)
	}
}

func TestForecastFit(t *testing.T) {
	var ps []store.TrendPoint
	start := time.Now().Add(-72 * time.Hour)
	total := int64(100 * gib)
	for h := 0; h < 72; h++ {
		used := int64(50*gib) + int64(h)*int64(gib)/2 // 12 GB a day
		ps = append(ps, store.TrendPoint{At: start.Add(time.Duration(h) * time.Hour), Disk: &used, DiskTotal: &total})
	}
	f := fitFree(ps)
	if f == nil || math.Abs(f.perDay+12*gib) > gib/100 {
		t.Fatalf("%+v", f)
	}
	if fitFree(ps[:10]) != nil {
		t.Error("a forecast from under a day of points")
	}
}

func TestSizes(t *testing.T) {
	for n, want := range map[int64]string{0: "0 B", 999: "999 B", 12_345: "12 KB", 1_234_000_000: "1.2 GB", 3_000_000_000_000: "3.0 TB"} {
		if got := Size(n); got != want {
			t.Errorf("Size(%d) = %s, want %s", n, got, want)
		}
	}
	if got := Bytes(8 << 30); got != "8.0 GB" {
		t.Errorf("Bytes = %s", got)
	}
}

func TestExitCode(t *testing.T) {
	for s, want := range map[string]int{"Exited (1) 3 minutes ago": 1, "Exited (137) 1 hour ago": 137, "Up 3 hours": -1, "": -1} {
		if got := ExitCode(s); got != want {
			t.Errorf("%q: %d, want %d", s, got, want)
		}
	}
}

func TestParseRules(t *testing.T) {
	r := ParseRules(`{"offline":{"on":false,"value":30},"cpuHigh":{"on":true,"value":5}}`)
	if r.Offline.On || r.Offline.Value != 30 {
		t.Errorf("offline %+v", r.Offline)
	}
	if r.CPUHigh.Value != 90 {
		t.Errorf("out of range value kept: %+v", r.CPUHigh)
	}
	if !r.DiskLow.On || r.DiskLow.Value != 10 || r.UpdateApplied.On {
		t.Error("missing rules didn't get their defaults")
	}
	bad := DefaultRules()
	bad.DiskLow.Value = 80
	if bad.Validate() == nil {
		t.Error("80% accepted for disk almost full")
	}
}

// ---- channels ----

func TestCheckChannel(t *testing.T) {
	cases := []struct {
		kind, url, token string
		ok               bool
	}{
		{"ntfy", "https://ntfy.sh/my-servers", "", true},
		{"ntfy", "https://ntfy.sh/", "", false}, // no topic
		{"gotify", "http://192.168.1.10:8080", "", false},
		{"gotify", "http://192.168.1.10:8080", "Axyz", true},
		{"discord", "ftp://x", "", false},
		{"slack", "https://hooks.slack.com/services/T/B/x", "", true},
		{"nope", "https://x", "", false},
		{"json", "https://x/ y", "", false},
	}
	for _, c := range cases {
		target, err := CheckChannel(c.kind, c.url, c.token)
		if (err == nil) != c.ok {
			t.Errorf("%s %s: %v", c.kind, c.url, err)
		}
		if err == nil && strings.Contains(target, "/my-servers") {
			t.Errorf("target shows the path: %s", target)
		}
	}
}

func TestBuildRequests(t *testing.T) {
	msg := Message{Event: EventProblem, Title: "nas is offline", Body: "Gone <5 minutes>", At: time.Unix(0, 0), Link: "https://hub.example"}
	body := func(ch Channel) (*http.Request, map[string]any) {
		r, err := BuildRequest(context.Background(), ch, msg)
		if err != nil {
			t.Fatal(err)
		}
		var v map[string]any
		_ = json.NewDecoder(r.Body).Decode(&v)
		return r, v
	}
	r, v := body(Channel{Kind: "ntfy", URL: "https://ntfy.sh/servers", Token: "tk_x"})
	if r.URL.String() != "https://ntfy.sh/" || v["topic"] != "servers" || v["priority"] != 4.0 || v["click"] != "https://hub.example" || r.Header.Get("Authorization") != "Bearer tk_x" {
		t.Errorf("ntfy %s %v %v", r.URL, v, r.Header)
	}
	r, _ = body(Channel{Kind: "ntfy", URL: "https://ntfy.sh/servers", Token: "me:pw"})
	if !strings.HasPrefix(r.Header.Get("Authorization"), "Basic ") {
		t.Error("ntfy user:password token isn't basic auth")
	}
	r, v = body(Channel{Kind: "gotify", URL: "http://192.168.1.10:8080/", Token: "Axyz"})
	if r.URL.Path != "/message" || r.Header.Get("X-Gotify-Key") != "Axyz" || v["priority"] != 8.0 {
		t.Errorf("gotify %s %v", r.URL, v)
	}
	_, v = body(Channel{Kind: "discord", URL: "https://discord.com/api/webhooks/1/x"})
	if e := v["embeds"].([]any)[0].(map[string]any); e["title"] != "nas is offline" || e["url"] != "https://hub.example" {
		t.Errorf("discord %v", v)
	}
	_, v = body(Channel{Kind: "slack", URL: "https://hooks.slack.com/services/x"})
	if s := v["text"].(string); !strings.Contains(s, "*nas is offline*") || !strings.Contains(s, "&lt;5 minutes&gt;") {
		t.Errorf("slack %v", v)
	}
	_, v = body(Channel{Kind: "apprise", URL: "http://apprise:8000/notify/home"})
	if v["type"] != "failure" || v["title"] != "nas is offline" {
		t.Errorf("apprise %v", v)
	}
	_, v = body(Channel{Kind: "json", URL: "https://example.com/hook"})
	if v["event"] != "problem" || v["message"] != "Gone <5 minutes>" {
		t.Errorf("json %v", v)
	}
}

func TestSendErrorsHideTheURL(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.URL.Path)
		switch r.URL.Path {
		case "/ok":
			w.WriteHeader(http.StatusOK)
		case "/moved":
			http.Redirect(w, r, "/ok", http.StatusMovedPermanently)
		default:
			http.Error(w, "secret-reply", http.StatusForbidden)
		}
	}))
	defer srv.Close()
	m := &Monitor{Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	ctx := context.Background()
	if err := m.Send(ctx, Channel{Kind: "json", URL: srv.URL + "/ok"}, Message{Title: "t"}); err != nil {
		t.Fatal(err)
	}
	err := m.Send(ctx, Channel{Kind: "json", URL: srv.URL + "/s3cret-path"}, Message{Title: "t"})
	if err == nil || strings.Contains(err.Error(), "s3cret") || strings.Contains(err.Error(), "secret-reply") || !strings.Contains(err.Error(), "403") {
		t.Errorf("error %v", err)
	}
	if err := m.Send(ctx, Channel{Kind: "json", URL: srv.URL + "/moved"}, Message{Title: "t"}); err == nil || !strings.Contains(err.Error(), "redirected") {
		t.Errorf("redirect: %v", err)
	}
	if err := m.Send(ctx, Channel{Kind: "json", URL: "http://127.0.0.1:1/s3cret"}, Message{Title: "t"}); err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("unreachable: %v", err)
	}
	sort.Strings(got)
	if strings.Join(got, ",") != "/moved,/ok,/s3cret-path" {
		t.Errorf("requests %v (redirects mustn't be followed)", got)
	}
}

// A host reconnecting clears its offline alert straight away, not at the
// next 30-second check.
func TestReconnectClearsAtOnce(t *testing.T) {
	db := newMemStore()
	seen := time.Now().Add(-time.Hour)
	db.hosts = []store.Host{{ID: hostA, Name: "nas", EnrolledAt: &seen, LastSeenAt: &seen}}
	opened := time.Now().Add(-10 * time.Minute)
	db.incidents = []*store.Incident{{ID: 1, Rule: "offline", Key: incidentKey("offline", hostA, ""), Severity: "problem", HostID: hostA, Host: "nas", Title: "nas is offline", OpenedAt: opened, UpdatedAt: opened}}
	reg := registry.New()
	m := &Monitor{DB: db, Reg: reg, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.Run(ctx)
	time.Sleep(50 * time.Millisecond)
	reg.Attach(hostA, "nas", func() {})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		db.mu.Lock()
		done := db.incidents[0].ResolvedAt != nil
		db.mu.Unlock()
		if done {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("still open 3 s after the agent reconnected")
}

func TestMoveResults(t *testing.T) {
	x := newRig(t)
	x.connect(hostA)
	ctx := context.Background()
	x.m.MoveResult(ctx, hostA, "nas", "kivo", "container", "create on box: no such device")
	is, ms := x.incidents(), x.messages()
	if len(is) != 1 || is[0].Rule != "moveFailed" || is[0].Title != "Moving container kivo from nas failed" || len(ms) != 1 || ms[0].Event != EventProblem {
		t.Fatalf("%+v %+v", is, ms)
	}
	x.advance(time.Hour) // a check never clears it
	if x.incidents()[0].ResolvedAt != nil {
		t.Fatal("cleared by a check")
	}
	x.m.MoveResult(ctx, hostA, "nas", "kivo", "container", "")
	if x.incidents()[0].ResolvedAt == nil {
		t.Fatal("a working move didn't clear the failure")
	}
	x.m.MoveResult(ctx, hostA, "nas", "app", "stack", "the hub restarted during the move")
	x.m.MoveDismissed(ctx, hostA, "app", "ann")
	if is := x.incidents(); len(is) != 2 || is[1].ResolvedBy != "ann" {
		t.Fatalf("dismissing the note: %+v", is)
	}
	r := DefaultRules()
	r.MoveFailed.On = false
	x.m.SetRules(r)
	x.m.MoveResult(ctx, hostA, "nas", "db", "container", "boom")
	if len(x.incidents()) != 2 {
		t.Fatal("alerted with the rule off")
	}
}

// deliveryStore is a memStore with channels, recording deliveries.
type deliveryStore struct {
	*memStore
	chans []store.NotifyChannel
	mu2   sync.Mutex
	got   []store.Delivery
}

func (s *deliveryStore) ListChannels(context.Context) ([]store.NotifyChannel, error) {
	return s.chans, nil
}
func (s *deliveryStore) AddDelivery(_ context.Context, d store.Delivery) error {
	s.mu2.Lock()
	defer s.mu2.Unlock()
	s.got = append(s.got, d)
	return nil
}

// Each channel's fate for an incident's message is recorded, including
// why a channel was skipped, so the alert's page can say whether it went
// to someone's phone.
func TestDeliveriesRecorded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	db := &deliveryStore{memStore: newMemStore(), chans: []store.NotifyChannel{
		{ID: "a", Name: "phone", Kind: "ntfy", Enabled: true, MinLevel: LevelWarning},
		{ID: "b", Name: "pager", Kind: "ntfy", Enabled: true, MinLevel: LevelError},
		{ID: "c", Name: "off", Kind: "json", Enabled: false},
	}}
	m := &Monitor{DB: db, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Unseal: func(b []byte, _ string) ([]byte, error) { return b, nil }}
	for i := range db.chans {
		db.chans[i].URL = []byte(srv.URL + "/topic")
	}
	m.deliverOne(context.Background(), Message{Event: EventProblem, Level: LevelWarning, Title: "kivo grew", IncidentID: 7})
	got := map[string]store.Delivery{}
	for _, d := range db.got {
		got[d.ChannelName] = d
		if d.IncidentID != 7 || d.Event != EventProblem {
			t.Errorf("%s: %+v", d.ChannelName, d)
		}
	}
	if got["phone"].Outcome != "sent" {
		t.Errorf("phone: %+v", got["phone"])
	}
	if d := got["pager"]; d.Outcome != "skipped" || !strings.Contains(d.Reason, "error and above") {
		t.Errorf("pager: %+v", d)
	}
	if d := got["off"]; d.Outcome != "skipped" || !strings.Contains(d.Reason, "switched off") {
		t.Errorf("off: %+v", d)
	}
	// A message about no incident (a test) records nothing.
	db.got = nil
	m.deliverOne(context.Background(), Message{Event: EventTest, Title: "test"})
	if len(db.got) != 0 {
		t.Errorf("a test was recorded: %+v", db.got)
	}
}

func TestAlertLink(t *testing.T) {
	for _, c := range []struct {
		base string
		id   int64
		want string
	}{
		{"", 7, ""},
		{"https://hub.example", 0, "https://hub.example"},
		{"https://hub.example", 7, "https://hub.example/alerts/7"},
		{"https://hub.example/", 12, "https://hub.example/alerts/12"},
	} {
		if got := alertLink(c.base, c.id); got != c.want {
			t.Errorf("alertLink(%q, %d) = %q, want %q", c.base, c.id, got, c.want)
		}
	}
}

// Containers' own network figures go into their trends; a container
// without figures (host network, older agent) has none, and the host's
// figures never leak into a container's.
func TestContainerNetworkTrends(t *testing.T) {
	x := newRig(t)
	x.connect(hostA)
	i64 := func(v int64) *int64 { return &v }
	for _, s := range []struct{ rx, tx int64 }{{1000, 10}, {3000, 30}} {
		x.now = x.now.Add(time.Minute)
		x.m.Snapshot(hostA, &wire.Snapshot{At: x.now.Unix(),
			Host: &wire.HostStats{At: x.now.Unix(), NetRx: i64(1 << 30), NetTx: i64(1 << 30)},
			Containers: []wire.Container{
				{Name: "app", State: "running", CPU: 1, NetRx: i64(s.rx), NetTx: i64(s.tx)},
				{Name: "hostnet", State: "running", CPU: 1},
				{Name: "bad", State: "running", CPU: 1, NetRx: i64(-5), NetTx: i64(-5)}, // a broken agent
				{Name: "halfway", State: "running", CPU: 1, NetRx: i64(7)},              // tx missing: not counted
			}})
	}
	x.now = x.now.Add(Bucket)
	x.m.flush(context.Background(), false)
	by := map[string]store.TrendPoint{}
	for _, p := range x.db.points {
		by[p.Container] = p
	}
	a := by["app"]
	if a.NetRx == nil || *a.NetRx != 2000 || *a.NetRxMax != 3000 || *a.NetTx != 20 || *a.NetTxMax != 30 {
		t.Errorf("app network %+v", a)
	}
	for _, n := range []string{"hostnet", "bad", "halfway"} {
		if p := by[n]; p.NetRx != nil || p.NetTx != nil {
			t.Errorf("%s has network figures: %+v", n, p)
		}
	}
}
