package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/prezmc/tainerhub/internal/registry"
	"github.com/prezmc/tainerhub/internal/store"
	"github.com/prezmc/tainerhub/internal/wire"
)

// Automatic prune (off until an admin turns it on). On a schedule, the same
// kind of window automatic updates use, the hub runs the prunes the
// Resources page offers on the hosts an admin picked: dangling or all
// unused images, build cache, unused networks, stopped containers older
// than some days and, only when asked for, unused anonymous volumes.
//
// It runs the very operations the Prune menu runs, so their guarantees
// hold: images kept for a stack's rollback (tainerhub-rollback/…) and
// network share volumes are never removed, nor anything a container uses.
// A host is skipped while a job (a deploy, a move…) runs there, and the
// run waits for automatic updates to finish first.

const (
	settingAutoPrune     = "auto_prune"
	settingAutoPruneLast = "auto_prune_last" // the last run, so it outlives a restart

	pruneActor     = "automatic prune" // audit log actor
	pruneActorName = "Automatic prune" // shown in the activity feed

	pruneHostParallel = 4
	// pruneUpdatesPoll is how often a run waiting for automatic updates checks again.
	pruneUpdatesPoll = 30 * time.Second
	// pruneKeptMax bounds the items Docker refused that a run keeps per step.
	pruneKeptMax = 20

	pruneOK      = "ok"
	pruneFailed  = "failed"
	pruneSkipped = "skipped"
)

// The resources a run can prune, in the order it prunes them: containers
// first, so the images only they used can go with the images.
const (
	pruneContainers = "containers"
	pruneImages     = "images"
	pruneNetworks   = "networks"
	pruneBuildCache = "buildCache"
	pruneVolumes    = "volumes"
)

// pruneSettings are kept in one settings row as JSON. The embedded
// autoSettings are the schedule: Enabled, Days, Time, TimeZone and
// MaxMinutes (hosts not reached by then are left for the next run).
type pruneSettings struct {
	autoSettings
	// AllHosts includes every host, also those added later; otherwise Hosts (IDs).
	AllHosts bool     `json:"allHosts"`
	Hosts    []string `json:"hosts"`
	// Images: "" (leave them), "dangling" (untagged only) or "unused"
	// (every image no container uses).
	Images     string `json:"images"`
	BuildCache bool   `json:"buildCache"`
	Networks   bool   `json:"networks"`
	// StoppedContainers removes standalone containers stopped for more
	// than StoppedDays days.
	StoppedContainers bool `json:"stoppedContainers"`
	StoppedDays       int  `json:"stoppedDays"`
	// Volumes removes unused anonymous volumes. They can hold data, so it's
	// off unless an admin turns it on.
	Volumes bool `json:"volumes"`
}

func defaultPruneSettings() pruneSettings {
	return pruneSettings{
		autoSettings: autoSettings{Enabled: false, Days: []string{"sun"}, Time: "04:00", MaxMinutes: 60},
		AllHosts:     true, Images: "dangling", BuildCache: true, Networks: true, StoppedDays: 30,
	}
}

// parsePruneSettings reads the saved row; empty or unreadable means defaults.
func parsePruneSettings(raw string) pruneSettings {
	s := defaultPruneSettings()
	if raw == "" {
		return s
	}
	in := defaultPruneSettings()
	if json.Unmarshal([]byte(raw), &in) != nil || in.validate() != nil {
		return s
	}
	return in
}

// validate checks and normalizes the settings.
func (s *pruneSettings) validate() error {
	if err := s.autoSettings.validate(); err != nil {
		return err
	}
	switch s.Images {
	case "", "dangling", "unused":
	default:
		return errors.New(`images: use "", "dangling" or "unused"`)
	}
	if s.StoppedDays == 0 {
		s.StoppedDays = 30
	}
	if s.StoppedDays < 1 || s.StoppedDays > wire.MaxPruneDays {
		return fmt.Errorf("stopped containers: give a number of days from 1 to %d", wire.MaxPruneDays)
	}
	if s.AllHosts {
		s.Hosts = nil
	} else {
		seen := map[string]bool{}
		hosts := []string{}
		for _, id := range s.Hosts {
			if !validUUID(id) {
				return fmt.Errorf("unknown host %q", id)
			}
			if !seen[id] {
				seen[id] = true
				hosts = append(hosts, id)
			}
		}
		sort.Strings(hosts)
		if len(hosts) == 0 {
			return errors.New("pick at least one host, or all hosts")
		}
		s.Hosts = hosts
	}
	if len(s.resources()) == 0 {
		return errors.New("pick at least one thing to prune")
	}
	return nil
}

// resources lists what a run prunes, in order.
func (s pruneSettings) resources() []string {
	var out []string
	if s.StoppedContainers {
		out = append(out, pruneContainers)
	}
	if s.Images != "" {
		out = append(out, pruneImages)
	}
	if s.Networks {
		out = append(out, pruneNetworks)
	}
	if s.BuildCache {
		out = append(out, pruneBuildCache)
	}
	if s.Volumes {
		out = append(out, pruneVolumes)
	}
	return out
}

// pruneOp is the Resources page's operation for one resource.
func (s pruneSettings) pruneOp(resource string) wire.Operation {
	switch resource {
	case pruneContainers:
		return wire.Operation{Kind: wire.OpContainersPrune, Arg: fmt.Sprint(s.StoppedDays)}
	case pruneImages:
		op := wire.Operation{Kind: wire.OpImagesPrune}
		if s.Images == "unused" {
			op.Arg = "all"
		}
		return op
	case pruneNetworks:
		return wire.Operation{Kind: wire.OpNetworksPrune}
	case pruneBuildCache:
		return wire.Operation{Kind: wire.OpBuildCachePrune}
	case pruneVolumes:
		// Anonymous volumes only, as the Prune menu's "unused anonymous
		// volumes": a named volume (and so every network share) stays.
		return wire.Operation{Kind: wire.OpVolumesPrune}
	}
	return wire.Operation{}
}

// pruneTargets picks the hosts a run covers from the hub's hosts, by name.
// A picked host that was removed since is left out.
func pruneTargets(set pruneSettings, hosts []store.Host) []store.Host {
	picked := map[string]bool{}
	for _, id := range set.Hosts {
		picked[id] = true
	}
	var out []store.Host
	for _, h := range hosts {
		if set.AllHosts || picked[h.ID] {
			out = append(out, h)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// autoPruner is the scheduler's state.
type autoPruner struct {
	mu       sync.Mutex
	settings *pruneSettings
	next     time.Time
	run      *pruneRun // the running or last run
	loaded   bool      // run was read from the store
	base     context.Context
	wg       sync.WaitGroup

	updatesPoll time.Duration // test hook
}

type pruneRun struct {
	ID         string         `json:"id"`
	Trigger    string         `json:"trigger"` // "window" or "manual"
	StartedBy  string         `json:"startedBy,omitempty"`
	StartedAt  time.Time      `json:"startedAt"`
	Deadline   time.Time      `json:"deadline"`
	FinishedAt *time.Time     `json:"finishedAt"`
	Running    bool           `json:"running"`
	Error      string         `json:"error,omitempty"`
	Resources  []string       `json:"resources"`
	Freed      int64          `json:"freed"` // bytes, all hosts
	Hosts      []pruneOutcome `json:"hosts"`
}

type pruneOutcome struct {
	HostID  string      `json:"hostId"`
	Host    string      `json:"host"`
	Result  string      `json:"result"` // ok, failed, skipped
	Reason  string      `json:"reason,omitempty"`
	Freed   int64       `json:"freed"`
	Deleted int         `json:"deleted"`
	Steps   []pruneStep `json:"steps,omitempty"`
	At      time.Time   `json:"at"`
}

type pruneStep struct {
	Resource  string          `json:"resource"`
	Deleted   int             `json:"deleted"`
	Reclaimed int64           `json:"reclaimed"`
	Error     string          `json:"error,omitempty"`
	Kept      []wire.KeptItem `json:"kept,omitempty"`
}

func (r *pruneRun) copy() *pruneRun {
	cp := *r
	cp.Hosts = append([]pruneOutcome{}, r.Hosts...)
	cp.Resources = append([]string{}, r.Resources...)
	return &cp
}

func (s *Server) loadPruneSettings(ctx context.Context) (pruneSettings, error) {
	s.pruner.mu.Lock()
	if c := s.pruner.settings; c != nil {
		s.pruner.mu.Unlock()
		return *c, nil
	}
	s.pruner.mu.Unlock()
	raw, err := s.aus().Setting(ctx, settingAutoPrune)
	if err != nil {
		return pruneSettings{}, err
	}
	set := parsePruneSettings(raw)
	s.pruner.mu.Lock()
	s.pruner.settings = &set
	s.pruner.mu.Unlock()
	return set, nil
}

func (s *Server) usePruneSettings(set pruneSettings) {
	s.pruner.mu.Lock()
	defer s.pruner.mu.Unlock()
	s.pruner.settings = &set
	s.pruner.next = nextWindow(s.autoNow(), set.autoSettings)
}

func (s *Server) nextPruneWindow(set pruneSettings) time.Time {
	s.pruner.mu.Lock()
	defer s.pruner.mu.Unlock()
	if s.pruner.next.IsZero() {
		return nextWindow(s.autoNow(), set.autoSettings)
	}
	return s.pruner.next
}

// RunAutoPrune starts a run at the start of every window until ctx ends.
func (s *Server) RunAutoPrune(ctx context.Context) {
	s.pruner.mu.Lock()
	s.pruner.base = ctx
	s.pruner.mu.Unlock()
	t := time.NewTicker(autoTick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			s.pruner.wg.Wait()
			return
		case <-t.C:
			s.pruneTick(ctx)
		}
	}
}

// pruneTick starts a run if a window has begun; one missed by more than
// its length (the hub was down) is skipped, not caught up.
func (s *Server) pruneTick(ctx context.Context) {
	set, err := s.loadPruneSettings(ctx)
	if err != nil {
		s.Log.Warn("automatic prune: load settings", "err", err)
		return
	}
	now := s.autoNow()
	s.pruner.mu.Lock()
	if s.pruner.next.IsZero() {
		s.pruner.next = nextWindow(now, set.autoSettings)
		s.pruner.mu.Unlock()
		return
	}
	start := s.pruner.next
	if now.Before(start) {
		s.pruner.mu.Unlock()
		return
	}
	s.pruner.next = nextWindow(now, set.autoSettings)
	s.pruner.mu.Unlock()
	end := start.Add(set.maxDuration())
	switch {
	case !set.Enabled:
		// Off: nothing to do (and nothing to log every week).
	case !now.Before(end):
		s.Log.Warn("automatic prune: missed a window (was the hub stopped?)", "window", start)
	default:
		if _, err := s.startPruneRun(set, "window", "", end); err != nil {
			s.Log.Warn("automatic prune: window skipped", "err", err)
		}
	}
}

var errPruneBusy = errors.New("automatic prune is already running")

// startPruneRun starts a run with set in the background unless one is running.
func (s *Server) startPruneRun(set pruneSettings, trigger, by string, deadline time.Time) (*pruneRun, error) {
	s.latestPruneRun(context.Background()) // a saved run mustn't later replace this one
	s.pruner.mu.Lock()
	defer s.pruner.mu.Unlock()
	if cur := s.pruner.run; cur != nil && cur.Running {
		return cur.copy(), errPruneBusy
	}
	ctx := s.pruner.base
	if ctx == nil {
		ctx = context.Background()
	}
	run := &pruneRun{ID: randID(), Trigger: trigger, StartedBy: by, StartedAt: s.autoNow(), Deadline: deadline, Running: true, Resources: set.resources(), Hosts: []pruneOutcome{}}
	s.pruner.run = run
	s.pruner.loaded = true
	s.pruner.wg.Add(1)
	go func() {
		defer s.pruner.wg.Done()
		s.executePruneRun(ctx, run, set)
	}()
	return run.copy(), nil
}

// latestPruneRun is a copy of the running or last run (nil: none yet). The
// last run is read from the store once, so it survives a restart.
func (s *Server) latestPruneRun(ctx context.Context) *pruneRun {
	s.pruner.mu.Lock()
	loaded := s.pruner.loaded
	s.pruner.mu.Unlock()
	if !loaded {
		var saved *pruneRun
		if raw, err := s.aus().Setting(ctx, settingAutoPruneLast); err == nil && raw != "" {
			var r pruneRun
			if json.Unmarshal([]byte(raw), &r) == nil && r.ID != "" {
				r.Running = false // the hub stopped during it
				saved = &r
			}
		} else if err != nil {
			return nil // try again next time
		}
		s.pruner.mu.Lock()
		if !s.pruner.loaded {
			s.pruner.run, s.pruner.loaded = saved, true
		}
		s.pruner.mu.Unlock()
	}
	s.pruner.mu.Lock()
	defer s.pruner.mu.Unlock()
	if s.pruner.run == nil {
		return nil
	}
	return s.pruner.run.copy()
}

func (s *Server) executePruneRun(ctx context.Context, run *pruneRun, set pruneSettings) {
	defer func() {
		s.pruner.mu.Lock()
		now := s.autoNow()
		run.Running, run.FinishedAt = false, &now
		b, _ := json.Marshal(run)
		s.pruner.mu.Unlock()
		if err := s.aus().SetSetting(context.WithoutCancel(ctx), settingAutoPruneLast, string(b)); err != nil {
			s.Log.Warn("automatic prune: save the run", "err", err)
		}
	}()
	hosts, err := s.aus().ListHosts(ctx)
	if err != nil {
		s.pruner.mu.Lock()
		run.Error = err.Error()
		s.pruner.mu.Unlock()
		s.Log.Error("automatic prune: list hosts", "err", err)
		return
	}
	targets := pruneTargets(set, hosts)
	// Automatic updates pull new images and roll back to old ones: let
	// them finish first (in the usual schedule they run just before).
	poll := s.pruner.updatesPoll
	if poll == 0 {
		poll = pruneUpdatesPoll
	}
	for s.autoUpdatesRunning() {
		if !s.autoNow().Before(run.Deadline) {
			for _, h := range targets {
				s.pruneRecord(ctx, run, h, pruneOutcome{Result: pruneSkipped, Reason: "automatic updates were still running; left for the next run"})
			}
			return
		}
		if s.autoSleep(ctx, poll) != nil {
			return
		}
	}
	sem := make(chan struct{}, pruneHostParallel)
	var wg sync.WaitGroup
	for _, h := range targets {
		wg.Add(1)
		go func(h store.Host) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			s.pruneRecord(ctx, run, h, s.pruneHost(ctx, run, h, set))
		}(h)
	}
	wg.Wait()
}

func (s *Server) autoUpdatesRunning() bool {
	s.autoUp.mu.Lock()
	defer s.autoUp.mu.Unlock()
	return s.autoUp.run != nil && s.autoUp.run.Running
}

// pruneHost runs the chosen prunes on one host, one after the other.
func (s *Server) pruneHost(ctx context.Context, run *pruneRun, h store.Host, set pruneSettings) pruneOutcome {
	a := s.Reg.Get(h.ID)
	switch {
	case a == nil:
		return pruneOutcome{Result: pruneSkipped, Reason: "host offline"}
	case !s.autoNow().Before(run.Deadline):
		return pruneOutcome{Result: pruneSkipped, Reason: "the window ended first; left for the next run"}
	case s.jobs.hostBusy(h.ID):
		return pruneOutcome{Result: pruneSkipped, Reason: "a job is running on this host; left for the next run"}
	}
	o := pruneOutcome{Result: pruneOK}
	for i, res := range run.Resources {
		if i > 0 && s.jobs.hostBusy(h.ID) {
			// Someone started a deploy meanwhile: leave the rest alone.
			o.Reason = "a job started on this host, so the rest was left for the next run"
			break
		}
		st := pruneStep{Resource: res}
		raw, err := a.Operate(ctx, set.pruneOp(res))
		var pr wire.PruneResult
		if err == nil && len(raw) > 0 {
			err = json.Unmarshal(raw, &pr)
		}
		if err != nil {
			st.Error = pruneErrText(res, err)
			o.Result = pruneFailed
		} else {
			st.Deleted, st.Reclaimed = pr.Deleted, pr.Reclaimed
			if len(pr.Kept) > pruneKeptMax {
				pr.Kept = pr.Kept[:pruneKeptMax]
			}
			st.Kept = pr.Kept
			o.Deleted += pr.Deleted
			o.Freed += pr.Reclaimed
		}
		o.Steps = append(o.Steps, st)
		if errors.Is(err, registry.ErrOffline) || ctx.Err() != nil {
			break
		}
	}
	if o.Result == pruneFailed {
		var bad []string
		for _, st := range o.Steps {
			if st.Error != "" {
				bad = append(bad, pruneLabel(st.Resource)+": "+st.Error)
			}
		}
		o.Reason = strings.Join(bad, "; ")
	}
	return o
}

// pruneErrText says what went wrong, and that an agent too old to prune
// stopped containers needs an update.
func pruneErrText(resource string, err error) string {
	if resource == pruneContainers && strings.Contains(err.Error(), "unknown operation") {
		return "this host's agent is too old to prune stopped containers: update it from Hosts → Updates"
	}
	return err.Error()
}

// pruneLabel names a resource for people.
func pruneLabel(resource string) string {
	return map[string]string{
		pruneContainers: "stopped containers", pruneImages: "images", pruneNetworks: "networks",
		pruneBuildCache: "build cache", pruneVolumes: "anonymous volumes",
	}[resource]
}

// pruneRecord saves a host's outcome on the run and, unless it was
// skipped, in the audit log (which also passes it to alerts) and the
// activity feed.
func (s *Server) pruneRecord(ctx context.Context, run *pruneRun, h store.Host, o pruneOutcome) {
	o.HostID, o.Host, o.At = h.ID, h.Name, s.autoNow()
	s.pruner.mu.Lock()
	run.Hosts = append(run.Hosts, o)
	run.Freed += o.Freed
	s.pruner.mu.Unlock()
	if o.Result == pruneSkipped {
		return
	}
	detail := map[string]any{"host": h.Name, "run": run.ID, "freed": o.Freed, "deleted": o.Deleted, "resources": run.Resources}
	if o.Result == pruneFailed {
		detail["error"] = o.Reason
	}
	e := store.AuditEntry{Actor: pruneActor, Action: "prune.auto", Target: h.Name, HostIDs: []string{h.ID}}
	e.Detail, _ = json.Marshal(detail)
	s.writeAudit(ctx, e)
	s.Reg.AddActivity(registry.Activity{Kind: "user", Action: "prune.auto", HostID: h.ID, Host: h.Name, Actor: pruneActorName})
}

// pruneAlert is the activity notice for an automatic prune's audit entry.
func pruneAlert(host string, d map[string]any) (title, detail string) {
	freed, _ := d["freed"].(float64)
	deleted, _ := d["deleted"].(float64)
	if errText, _ := d["error"].(string); errText != "" {
		return "Automatic prune on " + host + " failed", errText
	}
	title = "Automatic prune freed " + humanBytes(int64(freed)) + " on " + host
	if deleted == 1 {
		detail = "1 item removed."
	} else {
		detail = fmt.Sprintf("%d items removed.", int(deleted))
	}
	return title, detail
}
