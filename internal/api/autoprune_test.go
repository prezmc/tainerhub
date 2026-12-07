package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/prezmc/tainerhub/internal/store"
	"github.com/prezmc/tainerhub/internal/wire"
)

const autoHostC = "0c000000-0000-4000-8000-00000000000c"

// ---------------- settings and selection ----------------

func TestPruneSettingsDefaultsAndValidate(t *testing.T) {
	d := defaultPruneSettings()
	if d.Enabled || d.Volumes || d.StoppedContainers || !d.AllHosts {
		t.Fatalf("defaults must be off, all hosts, no volumes, no containers: %+v", d)
	}
	if got := strings.Join(d.resources(), ","); got != "images,networks,buildCache" {
		t.Fatalf("default resources: %s", got)
	}
	if err := d.validate(); err != nil {
		t.Fatalf("defaults don't validate: %v", err)
	}

	s := defaultPruneSettings()
	s.AllHosts, s.Hosts = false, []string{autoHostB, autoHostA, autoHostB}
	s.StoppedContainers, s.StoppedDays = true, 0
	if err := s.validate(); err != nil {
		t.Fatal(err)
	}
	if strings.Join(s.Hosts, ",") != autoHostA+","+autoHostB || s.StoppedDays != 30 {
		t.Fatalf("normalized: %+v", s)
	}
	all := defaultPruneSettings()
	all.Hosts = []string{autoHostA}
	if err := all.validate(); err != nil || all.Hosts != nil {
		t.Fatalf("all hosts keeps no list: %+v %v", all.Hosts, err)
	}

	for name, f := range map[string]func(*pruneSettings){
		"no hosts":   func(s *pruneSettings) { s.AllHosts, s.Hosts = false, nil },
		"bad host":   func(s *pruneSettings) { s.AllHosts, s.Hosts = false, []string{"../x"} },
		"nothing":    func(s *pruneSettings) { s.Images, s.BuildCache, s.Networks = "", false, false },
		"images":     func(s *pruneSettings) { s.Images = "everything" },
		"days":       func(s *pruneSettings) { s.StoppedContainers, s.StoppedDays = true, -1 },
		"many days":  func(s *pruneSettings) { s.StoppedContainers, s.StoppedDays = true, wire.MaxPruneDays+1 },
		"no weekday": func(s *pruneSettings) { s.Days = nil },
		"time":       func(s *pruneSettings) { s.Time = "4am" },
	} {
		s := defaultPruneSettings()
		f(&s)
		if err := s.validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if got := parsePruneSettings(`{"enabled":true,"images":"bogus"}`); got.Enabled || got.Images != "dangling" {
		t.Fatalf("broken settings should fall back to the defaults: %+v", got)
	}
	// Fields left out keep their defaults; the schedule is flattened in.
	got := parsePruneSettings(`{"enabled":true,"days":["sat"],"time":"05:15","maxMinutes":30,"volumes":true}`)
	if !got.Enabled || got.Time != "05:15" || !got.Volumes || !got.AllHosts || got.Images != "dangling" {
		t.Fatalf("parsed: %+v", got)
	}
}

func TestPruneOpsMatchThePruneMenu(t *testing.T) {
	s := defaultPruneSettings()
	s.Images, s.StoppedContainers, s.StoppedDays, s.Volumes = "unused", true, 14, true
	want := map[string]wire.Operation{
		pruneContainers: {Kind: wire.OpContainersPrune, Arg: "14"},
		pruneImages:     {Kind: wire.OpImagesPrune, Arg: "all"},
		pruneNetworks:   {Kind: wire.OpNetworksPrune},
		pruneBuildCache: {Kind: wire.OpBuildCachePrune},
		// anonymous volumes only: named volumes, and so network shares, stay
		pruneVolumes: {Kind: wire.OpVolumesPrune},
	}
	if got := strings.Join(s.resources(), ","); got != "containers,images,networks,buildCache,volumes" {
		t.Fatalf("order: %s", got)
	}
	for _, r := range s.resources() {
		op := s.pruneOp(r)
		if op.Kind != want[r].Kind || op.Arg != want[r].Arg {
			t.Errorf("%s: %+v, want %+v", r, op, want[r])
		}
		if err := wire.ValidOperation(op); err != nil {
			t.Errorf("%s: the agent would refuse %+v: %v", r, op, err)
		}
	}
	s.Images = "dangling"
	if op := s.pruneOp(pruneImages); op.Arg != "" {
		t.Fatalf("dangling images: %+v", op)
	}
}

func TestPruneTargets(t *testing.T) {
	hosts := []store.Host{{ID: autoHostC, Name: "gamma"}, {ID: autoHostA, Name: "alpha"}, {ID: autoHostB, Name: "beta"}}
	names := func(hs []store.Host) string {
		var out []string
		for _, h := range hs {
			out = append(out, h.Name)
		}
		return strings.Join(out, ",")
	}
	s := defaultPruneSettings()
	if got := names(pruneTargets(s, hosts)); got != "alpha,beta,gamma" {
		t.Fatalf("all hosts: %s", got)
	}
	s.AllHosts, s.Hosts = false, []string{autoHostC, autoHostA, "0d000000-0000-4000-8000-00000000000d"} // the last one was removed
	if got := names(pruneTargets(s, hosts)); got != "alpha,gamma" {
		t.Fatalf("picked hosts: %s", got)
	}
}

// ---------------- runs ----------------

// pruneRig is the automatic update rig with automatic prune turned on.
func pruneRig(t *testing.T, set pruneSettings) *autoRig {
	x := newAutoRig(t)
	b, _ := json.Marshal(set)
	x.db.settings[settingAutoPrune] = string(b)
	x.s.pruner.updatesPoll = time.Minute
	return x
}

func (x *autoRig) pruneNow() *pruneRun {
	x.t.Helper()
	set, err := x.s.loadPruneSettings(context.Background())
	if err != nil {
		x.t.Fatal(err)
	}
	if _, err := x.s.startPruneRun(set, "manual", "ann", x.clk.Now().Add(time.Hour)); err != nil {
		x.t.Fatal(err)
	}
	x.s.pruner.wg.Wait()
	return x.s.latestPruneRun(context.Background())
}

func hostOutcome(t *testing.T, run *pruneRun, name string) pruneOutcome {
	t.Helper()
	for _, o := range run.Hosts {
		if o.Host == name {
			return o
		}
	}
	t.Fatalf("no outcome for %s in %+v", name, run.Hosts)
	return pruneOutcome{}
}

func (h *fakeHost) opsWith(prefix string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []string
	for _, op := range h.ops {
		if strings.HasPrefix(op, prefix) {
			out = append(out, op)
		}
	}
	return out
}

// runJob puts a running job on a host (a deploy someone started).
func (x *autoRig) runJob(hostID string) {
	x.s.jobs.mu.Lock()
	defer x.s.jobs.mu.Unlock()
	if x.s.jobs.byID == nil {
		x.s.jobs.byID = map[string]*job{}
	}
	x.s.jobs.byID[randID()] = &job{HostID: hostID, StackID: "busy", changed: make(chan struct{})}
}

func TestPruneRunPrunesPickedResourcesOnEachHost(t *testing.T) {
	set := defaultPruneSettings()
	set.Enabled, set.StoppedContainers, set.StoppedDays = true, true, 7
	x := pruneRig(t, set)
	a := x.host(autoHostA, "alpha")
	a.opResults = map[string]any{
		wire.OpContainersPrune: wire.PruneResult{Deleted: 2, Reclaimed: 100},
		wire.OpImagesPrune:     wire.PruneResult{Deleted: 3, Reclaimed: 1 << 30},
		wire.OpNetworksPrune:   wire.PruneResult{Deleted: 1},
		wire.OpBuildCachePrune: wire.PruneResult{Deleted: 4, Reclaimed: 900},
	}
	x.host(autoHostB, "beta")
	x.runJob(autoHostB)                                              // busy: skipped
	x.db.hosts[autoHostC] = store.Host{ID: autoHostC, Name: "gamma"} // never connects

	run := x.pruneNow()
	if run.Running || run.FinishedAt == nil || len(run.Hosts) != 3 {
		t.Fatalf("run: %+v", run)
	}
	o := hostOutcome(t, run, "alpha")
	if o.Result != pruneOK || o.Deleted != 10 || o.Freed != 1<<30+1000 || len(o.Steps) != 4 {
		t.Fatalf("alpha: %+v", o)
	}
	want := "op containers.prune 7|op images.prune |op networks.prune |op buildcache.prune "
	if got := strings.Join(a.opsWith("op "), "|"); got != want {
		t.Fatalf("alpha's ops: %s, want %s", got, want)
	}
	if o := hostOutcome(t, run, "beta"); o.Result != pruneSkipped || !strings.Contains(o.Reason, "a job is running") {
		t.Errorf("beta: %+v", o)
	}
	if o := hostOutcome(t, run, "gamma"); o.Result != pruneSkipped || o.Reason != "host offline" {
		t.Errorf("gamma: %+v", o)
	}
	if run.Freed != 1<<30+1000 {
		t.Errorf("run freed %d", run.Freed)
	}

	// One audit entry, for the host that was pruned, by "automatic prune".
	x.mu.Lock()
	var got []store.AuditEntry
	for _, e := range x.audit {
		if e.Action == "prune.auto" {
			got = append(got, e)
		}
	}
	x.mu.Unlock()
	if len(got) != 1 || got[0].Actor != pruneActor || got[0].Target != "alpha" || got[0].UserID != nil || got[0].HostIDs[0] != autoHostA {
		t.Fatalf("audit: %+v", got)
	}
	var d map[string]any
	_ = json.Unmarshal(got[0].Detail, &d)
	if d["freed"].(float64) != float64(1<<30+1000) || d["error"] != nil {
		t.Errorf("audit detail: %v", d)
	}
	if title, _ := pruneAlert("alpha", d); title != "Automatic prune freed 1.0 GB on alpha" {
		t.Errorf("alert title: %q", title)
	}

	// The run is saved, so the last result outlives a restart.
	x.s.pruner.mu.Lock()
	x.s.pruner.run, x.s.pruner.loaded = nil, false
	x.s.pruner.mu.Unlock()
	if again := x.s.latestPruneRun(context.Background()); again == nil || again.ID != run.ID || again.Running || len(again.Hosts) != 3 {
		t.Fatalf("after a restart: %+v", again)
	}
}

func TestPruneRunReportsFailuresAndOldAgents(t *testing.T) {
	set := defaultPruneSettings()
	set.Enabled, set.StoppedContainers, set.Images, set.BuildCache = true, true, "", false
	x := pruneRig(t, set)
	a := x.host(autoHostA, "alpha")
	a.opErrors = map[string]string{wire.OpContainersPrune: "unknown operation"}
	a.opResults = map[string]any{wire.OpNetworksPrune: wire.PruneResult{Deleted: 2}}

	run := x.pruneNow()
	o := hostOutcome(t, run, "alpha")
	if o.Result != pruneFailed || !strings.Contains(o.Reason, "stopped containers: this host's agent is too old") {
		t.Fatalf("alpha: %+v", o)
	}
	// The other prunes still ran.
	if len(o.Steps) != 2 || o.Steps[1].Resource != pruneNetworks || o.Steps[1].Deleted != 2 {
		t.Fatalf("steps: %+v", o.Steps)
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	for _, e := range x.audit {
		if e.Action == "prune.auto" {
			var d map[string]any
			_ = json.Unmarshal(e.Detail, &d)
			if title, detail := pruneAlert("alpha", d); title != "Automatic prune on alpha failed" || !strings.Contains(detail, "too old") {
				t.Errorf("alert: %q %q", title, detail)
			}
			return
		}
	}
	t.Fatal("a failed prune wasn't audited")
}

func TestPruneRunStopsWhenAJobStarts(t *testing.T) {
	set := defaultPruneSettings()
	set.Enabled = true
	x := pruneRig(t, set)
	a := x.host(autoHostA, "alpha")
	a.onOp = func(op wire.Operation) {
		if op.Kind == wire.OpImagesPrune {
			x.runJob(autoHostA) // someone deploys meanwhile
		}
	}
	run := x.pruneNow()
	o := hostOutcome(t, run, "alpha")
	if o.Result != pruneOK || len(o.Steps) != 1 || !strings.Contains(o.Reason, "a job started") {
		t.Fatalf("alpha: %+v", o)
	}
	if ops := a.opsWith("op "); len(ops) != 1 {
		t.Fatalf("ops after the job started: %v", ops)
	}
}

func TestPruneRunWaitsForAutomaticUpdates(t *testing.T) {
	set := defaultPruneSettings()
	set.Enabled = true
	x := pruneRig(t, set)
	a := x.host(autoHostA, "alpha")

	// Updates still running when the window ends: nothing is pruned.
	x.s.autoUp.mu.Lock()
	x.s.autoUp.run = &autoRun{ID: "u", Running: true}
	x.s.autoUp.mu.Unlock()
	run := x.pruneNow()
	if o := hostOutcome(t, run, "alpha"); o.Result != pruneSkipped || !strings.Contains(o.Reason, "automatic updates were still running") {
		t.Fatalf("alpha: %+v", o)
	}
	if ops := a.opsWith("op "); len(ops) != 0 {
		t.Fatalf("pruned while updates ran: %v", ops)
	}

	// Updates that finish in time: the prune goes ahead after them.
	waits := 0
	sleep := x.s.autoUp.sleep
	x.s.autoUp.sleep = func(ctx context.Context, d time.Duration) error {
		if waits++; waits == 3 {
			x.s.autoUp.mu.Lock()
			x.s.autoUp.run.Running = false
			x.s.autoUp.mu.Unlock()
		}
		return sleep(ctx, d)
	}
	run = x.pruneNow()
	if o := hostOutcome(t, run, "alpha"); o.Result != pruneOK || waits != 3 {
		t.Fatalf("alpha: %+v after %d waits", o, waits)
	}
}

func TestPruneTickRunsInItsWindowOnlyWhenOn(t *testing.T) {
	set := defaultPruneSettings() // off, Sundays at 04:00
	set.TimeZone = "UTC"
	x := pruneRig(t, set)
	x.host(autoHostA, "alpha")
	ctx := context.Background()
	sunday := time.Date(2026, 11, 29, 4, 0, 10, 0, time.UTC)

	x.clk.Set(sunday.Add(-time.Hour))
	x.s.pruneTick(ctx) // plans Sunday 04:00
	x.clk.Set(sunday)
	x.s.pruneTick(ctx)
	x.s.pruner.wg.Wait()
	if x.s.latestPruneRun(ctx) != nil {
		t.Fatal("ran while off")
	}

	set.Enabled = true
	x.s.usePruneSettings(set)
	if next := x.s.nextPruneWindow(set); !next.Equal(time.Date(2026, 12, 6, 4, 0, 0, 0, time.UTC)) {
		t.Fatalf("next: %v", next)
	}
	next := time.Date(2026, 12, 6, 4, 0, 5, 0, time.UTC)
	x.clk.Set(next)
	x.s.pruneTick(ctx)
	x.s.pruner.wg.Wait()
	run := x.s.latestPruneRun(ctx)
	if run == nil || run.Trigger != "window" || !run.Deadline.Equal(time.Date(2026, 12, 6, 5, 0, 0, 0, time.UTC)) {
		t.Fatalf("run: %+v", run)
	}
	x.s.pruneTick(ctx)
	x.s.pruner.wg.Wait()
	if x.s.latestPruneRun(ctx).ID != run.ID {
		t.Fatal("ran twice in one window")
	}
	// A window long gone (the hub was stopped) isn't caught up.
	x.clk.Set(time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC))
	x.s.pruneTick(ctx)
	x.s.pruner.wg.Wait()
	if x.s.latestPruneRun(ctx).ID != run.ID {
		t.Fatal("caught up a missed window")
	}
}

// ---------------- API ----------------

func TestAutoPruneAPI(t *testing.T) {
	x := pruneRig(t, defaultPruneSettings())
	x.host(autoHostA, "alpha")

	w := x.do("GET", "/api/auto-prune", "")
	var got struct {
		Window pruneView `json:"window"`
		Run    *pruneRun `json:"run"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Window.Settings.Enabled || got.Run != nil {
		t.Fatalf("GET: %d %s", w.Code, w.Body)
	}

	body := `{"enabled":true,"days":["sun"],"time":"04:00","timeZone":"UTC","maxMinutes":60,"allHosts":false,"hosts":["` + autoHostA + `"],"images":"unused","volumes":true}`
	x.fresh = false
	if w := x.do("PUT", "/api/auto-prune/settings", body); w.Code != http.StatusUnauthorized && w.Code != http.StatusForbidden {
		t.Fatalf("without a fresh sign-in: %d %s", w.Code, w.Body)
	}
	x.fresh = true
	if w := x.do("PUT", "/api/auto-prune/settings", `{"enabled":true,"days":["sun"],"time":"04:00","maxMinutes":60,"allHosts":false,"hosts":[]}`); w.Code != http.StatusBadRequest {
		t.Fatalf("no hosts: %d %s", w.Code, w.Body)
	}
	if w := x.do("PUT", "/api/auto-prune/settings", body); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"nextText"`) {
		t.Fatalf("PUT: %d %s", w.Code, w.Body)
	}
	if set := parsePruneSettings(x.db.settings[settingAutoPrune]); !set.Enabled || set.AllHosts || !set.Volumes || set.Images != "unused" {
		t.Fatalf("saved: %+v", set)
	}

	// Run now, then a second Run now while it runs is refused.
	if w := x.do("POST", "/api/auto-prune/run", `{}`); w.Code != http.StatusAccepted {
		t.Fatalf("run: %d %s", w.Code, w.Body)
	}
	x.s.pruner.wg.Wait()
	x.s.pruner.mu.Lock()
	x.s.pruner.run.Running = true
	x.s.pruner.mu.Unlock()
	if w := x.do("POST", "/api/auto-prune/run", `{}`); w.Code != http.StatusConflict {
		t.Fatalf("second run: %d %s", w.Code, w.Body)
	}
	x.s.pruner.mu.Lock()
	x.s.pruner.run.Running = false
	x.s.pruner.mu.Unlock()

	// The Resources page's line for one host.
	w = x.do("GET", "/api/hosts/"+autoHostA+"/auto-prune", "")
	var hp struct {
		Enabled, Included bool
		Last              *pruneOutcome
		NextText          string
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &hp) != nil || !hp.Enabled || !hp.Included || hp.Last == nil || hp.Last.Result != pruneOK || hp.NextText == "" {
		t.Fatalf("host: %d %s", w.Code, w.Body)
	}
	w = x.do("GET", "/api/hosts/"+autoHostB+"/auto-prune", "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"included":false`) || !strings.Contains(w.Body.String(), `"last":null`) {
		t.Fatalf("other host: %d %s", w.Code, w.Body)
	}

	x.mu.Lock()
	var actions []string
	for _, e := range x.audit {
		actions = append(actions, e.Action)
	}
	x.mu.Unlock()
	if j := strings.Join(actions, ","); !strings.Contains(j, "prune.auto_settings") || !strings.Contains(j, "prune.auto_run") || !strings.Contains(j, "prune.auto,") && !strings.HasSuffix(j, "prune.auto") {
		t.Fatalf("audit: %s", j)
	}

	// Operators can read their host's line but not change the settings.
	x.user.Role = "operator"
	if w := x.do("PUT", "/api/auto-prune/settings", body); w.Code != http.StatusForbidden {
		t.Fatalf("operator PUT: %d", w.Code)
	}
	if w := x.do("GET", "/api/auto-prune", ""); w.Code != http.StatusForbidden {
		t.Fatalf("operator GET: %d", w.Code)
	}
	if w := x.do("GET", "/api/hosts/"+autoHostA+"/auto-prune", ""); w.Code != http.StatusOK {
		t.Fatalf("operator host line: %d", w.Code)
	}
}
