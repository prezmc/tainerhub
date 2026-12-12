package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/prezmc/tainerhub/internal/store"
	"github.com/prezmc/tainerhub/internal/wire"
)

// Updating Docker Engine on several servers, one at a time.
//
// Upgrading Docker restarts every container on a server, so the hub does one
// server at a time and moves on only once that server's Docker is back on
// the new version and the containers that were running are running again.
// The hub runs it, not the page, so it carries on when the page is closed
// (a phone locks). A server whose upgrade fails, or that doesn't come back,
// stops the rest. The hub's own server goes last: upgrading it restarts the
// hub, which ends the run there.

const (
	settingDockerRollLast = "docker_rollout_last" // the last run, so it outlives a restart

	rollWaiting  = "waiting"     // not reached yet
	rollChecking = "checking"    // asking the server what its repository offers
	rollUpdating = "updating"    // Docker is upgrading and restarting
	rollSettling = "settling"    // Docker is back; waiting for the containers
	rollDone     = "done"        // upgraded
	rollCurrent  = "current"     // its repository has nothing newer
	rollSkipped  = "skipped"     // offline, or TainerHub can't upgrade it (Reason)
	rollFailed   = "failed"      // the upgrade failed or the server didn't come back
	rollNotRun   = "not started" // the run stopped before it

	rollMaxHosts = 100
)

var errRollBusy = errors.New("Docker is already being updated on several servers; wait for that to finish or stop it")

type dockerRoller struct {
	mu     sync.Mutex
	run    *dockerRollRun
	loaded bool
	wg     sync.WaitGroup

	// Test hooks: zero means the defaults below.
	sleep          func(ctx context.Context, d time.Duration) error
	poll           time.Duration // between looks at a restarting server (5s)
	upWait, settle time.Duration // for Docker to come back (10m), then its containers (3m)
	quiet          time.Duration // containers unchanged this long: the rest won't come back (30s)
}

type dockerRollRun struct {
	ID         string           `json:"id"`
	StartedBy  string           `json:"startedBy"`
	StartedAt  time.Time        `json:"startedAt"`
	FinishedAt *time.Time       `json:"finishedAt,omitempty"`
	Running    bool             `json:"running"`
	Stopping   bool             `json:"stopping"` // asked to stop after the current server
	StoppedBy  string           `json:"stoppedBy,omitempty"`
	Hosts      []dockerRollHost `json:"hosts"`
}

type dockerRollHost struct {
	HostID  string `json:"hostId"`
	Name    string `json:"name"`
	HubHost bool   `json:"hubHost,omitempty"`
	State   string `json:"state"`
	From    string `json:"from,omitempty"`    // Docker version before
	To      string `json:"to,omitempty"`      // what its repository offered
	Version string `json:"version,omitempty"` // Docker version after
	Reason  string `json:"reason,omitempty"`
	// Stopped: containers that were running before and weren't running again
	// when the run moved on (restart: no, or one that failed to start).
	Stopped []string   `json:"stopped,omitempty"`
	At      *time.Time `json:"at,omitempty"` // when it finished
}

func (r *dockerRollRun) copy() *dockerRollRun {
	c := *r
	c.Hosts = make([]dockerRollHost, len(r.Hosts))
	for i, h := range r.Hosts {
		h.Stopped = slices.Clone(h.Stopped)
		c.Hosts[i] = h
	}
	return &c
}

func (s *Server) rollSleep(ctx context.Context, d time.Duration) error {
	if s.dockerRoll.sleep != nil {
		return s.dockerRoll.sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func orDefault(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

// latestDockerRoll is a copy of the running or last run (nil: none yet).
// The last run is read from the store once, so it outlives a restart: the
// hub restarts when its own server's Docker does. A server still marked
// updating then counts as done once its Docker reports another version.
func (s *Server) latestDockerRoll(ctx context.Context) *dockerRollRun {
	r := &s.dockerRoll
	r.mu.Lock()
	loaded := r.loaded
	r.mu.Unlock()
	if !loaded {
		var saved *dockerRollRun
		if raw, err := s.aus().Setting(ctx, settingDockerRollLast); err == nil && raw != "" {
			var run dockerRollRun
			if json.Unmarshal([]byte(raw), &run) == nil && run.ID != "" {
				if run.Running { // the hub stopped during it
					run.Running = false
					now := s.autoNow()
					run.FinishedAt = &now
					for i := range run.Hosts {
						if h := &run.Hosts[i]; h.State == rollWaiting || h.State == rollChecking {
							h.State = rollNotRun
						}
					}
				}
				saved = &run
			}
		} else if err != nil {
			return nil
		}
		r.mu.Lock()
		if !r.loaded {
			r.run, r.loaded = saved, true
		}
		r.mu.Unlock()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.run == nil {
		return nil
	}
	if !r.run.Running {
		for i := range r.run.Hosts {
			h := &r.run.Hosts[i]
			if h.State != rollUpdating && h.State != rollSettling {
				continue
			}
			if v := s.dockerVersionOf(h.HostID); v != "" && v != h.From {
				now := s.autoNow()
				h.State, h.Version, h.At, h.Reason = rollDone, v, &now, ""
			} else if h.Reason == "" {
				h.Reason = "TainerHub restarted while this server was updating; it shows as done once the server reports its new Docker version"
			}
		}
	}
	return r.run.copy()
}

func (s *Server) dockerVersionOf(hostID string) string {
	if a := s.Reg.Get(hostID); a != nil {
		if h := a.Status().Hello; h != nil {
			return h.DockerVersion
		}
	}
	return ""
}

// startDockerRoll starts a run over hosts, in this order but with the
// hub's own server last.
func (s *Server) startDockerRoll(hosts []store.Host, by string) (*dockerRollRun, error) {
	s.latestDockerRoll(context.Background()) // a saved run mustn't later replace this one
	r := &s.dockerRoll
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.run != nil && r.run.Running {
		return r.run.copy(), errRollBusy
	}
	local := s.localHostID()
	run := &dockerRollRun{ID: randID(), StartedBy: by, StartedAt: s.autoNow(), Running: true}
	var hub *dockerRollHost
	for _, h := range hosts {
		e := dockerRollHost{HostID: h.ID, Name: h.Name, HubHost: h.ID == local && local != "", State: rollWaiting, From: s.dockerVersionOf(h.ID)}
		if e.HubHost {
			hub = &e
			continue
		}
		run.Hosts = append(run.Hosts, e)
	}
	if hub != nil {
		run.Hosts = append(run.Hosts, *hub)
	}
	r.run, r.loaded = run, true
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		s.executeDockerRoll(context.Background(), run)
	}()
	return run.copy(), nil
}

func (s *Server) dockerRollRunning() bool {
	r := &s.dockerRoll
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.run != nil && r.run.Running
}

// update changes the run under the lock.
func (s *Server) rollUpdate(f func()) {
	s.dockerRoll.mu.Lock()
	f()
	s.dockerRoll.mu.Unlock()
}

func (s *Server) saveDockerRoll(ctx context.Context, run *dockerRollRun) {
	s.dockerRoll.mu.Lock()
	b, _ := json.Marshal(run)
	s.dockerRoll.mu.Unlock()
	if err := s.aus().SetSetting(context.WithoutCancel(ctx), settingDockerRollLast, string(b)); err != nil {
		s.Log.Warn("docker updates: save the run", "err", err)
	}
}

func (s *Server) executeDockerRoll(ctx context.Context, run *dockerRollRun) {
	s.saveDockerRoll(ctx, run)
	defer func() {
		s.rollUpdate(func() {
			now := s.autoNow()
			run.Running, run.FinishedAt = false, &now
			for i := range run.Hosts {
				if h := &run.Hosts[i]; h.State == rollWaiting {
					h.State = rollNotRun
				}
			}
		})
		s.saveDockerRoll(ctx, run)
	}()
	for i := range run.Hosts {
		var stop bool
		s.rollUpdate(func() { stop = run.Stopping })
		if stop {
			return
		}
		if !s.dockerRollHost(ctx, run, i) {
			return
		}
	}
}

// dockerRollHost updates one server. False stops the run.
func (s *Server) dockerRollHost(ctx context.Context, run *dockerRollRun, i int) bool {
	set := func(f func(h *dockerRollHost)) { s.rollUpdate(func() { f(&run.Hosts[i]) }) }
	finish := func(state, reason string) {
		set(func(h *dockerRollHost) {
			now := s.autoNow()
			h.State, h.Reason, h.At = state, reason, &now
		})
	}
	var id, name string
	var hub bool
	s.rollUpdate(func() { id, name, hub = run.Hosts[i].HostID, run.Hosts[i].Name, run.Hosts[i].HubHost })

	a := s.Reg.Get(id)
	if a == nil {
		finish(rollSkipped, "offline")
		return true
	}
	set(func(h *dockerRollHost) { h.State = rollChecking })
	st := a.Status()
	var before string
	if st.Hello != nil {
		before = st.Hello.DockerVersion
	}
	pctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	data, err := a.Operate(pctx, wire.Operation{Kind: wire.OpDockerPlan})
	cancel()
	if err != nil {
		finish(rollSkipped, "couldn't check its repository: "+err.Error())
		return true
	}
	var plan wire.DockerPlan
	if err := json.Unmarshal(data, &plan); err != nil {
		finish(rollSkipped, "couldn't read its answer")
		return true
	}
	if before != "" {
		s.dockerPlans.put(id, before, s.dockerLatest.get(ctx), plan, time.Now())
	}
	to := pkgVersion(plan.Candidate)
	set(func(h *dockerRollHost) { h.From, h.To = before, to })
	switch {
	case !plan.Supported:
		reason := plan.Reason
		if reason == "" {
			reason = "TainerHub can't update Docker here"
		}
		finish(rollSkipped, reason)
		return true
	case !plan.Available:
		reason := ""
		if plan.RefreshFailed {
			reason = "couldn't refresh its package lists"
		}
		finish(rollCurrent, reason)
		return true
	}

	wasRunning := runningNames(st.Containers)
	set(func(h *dockerRollHost) { h.State = rollUpdating })
	s.saveDockerRoll(ctx, run) // the hub's own server: what the hub finds when it's back
	uctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	_, err = a.Operate(uctx, wire.Operation{Kind: wire.OpDockerUpgrade, Arg: "restart-all"})
	cancel()
	var startedBy string
	s.rollUpdate(func() { startedBy = run.StartedBy })
	detail := map[string]string{"host": name, "from": before, "package_from": plan.Installed, "package_to": plan.Candidate, "manager": plan.Manager, "rollout": run.ID}
	if err != nil {
		detail["error"] = err.Error()
	}
	e := store.AuditEntry{Action: "host.docker_upgrade", Target: name, Actor: startedBy}
	e.Detail, _ = json.Marshal(detail)
	if validUUID(id) {
		e.HostIDs = []string{id}
	}
	s.writeAudit(ctx, e)
	if err != nil {
		finish(rollFailed, err.Error())
		return false
	}
	if hub {
		// Docker restarting restarts the hub too: the run ends here, and the
		// hub settles this server by its version when it's back.
		return true
	}

	// Docker restarts: the agent drops off and comes back on the new version.
	poll := orDefault(s.dockerRoll.poll, 5*time.Second)
	upBy := time.Now().Add(orDefault(s.dockerRoll.upWait, 10*time.Minute))
	var now string
	for {
		if err := s.rollSleep(ctx, poll); err != nil {
			finish(rollFailed, "stopped: "+err.Error())
			return false
		}
		if v := s.dockerVersionOf(id); v != "" && v != before && (to == "" || v == to) {
			now = v
			break
		}
		if time.Now().After(upBy) {
			finish(rollFailed, fmt.Sprintf("Docker didn't come back on a new version within %s. On the server, check: journalctl -u tainerhub-docker-upgrade, or /var/log/tainerhub-docker-upgrade.log", orDefault(s.dockerRoll.upWait, 10*time.Minute)))
			return false
		}
	}
	set(func(h *dockerRollHost) { h.State, h.Version = rollSettling, now })

	// Its containers come back as Docker starts them (restart policies).
	// Ones with restart: no never do, so it moves on once nothing has come
	// back for a while, or after settle at most.
	var missing []string
	settleBy := time.Now().Add(orDefault(s.dockerRoll.settle, 3*time.Minute))
	quiet := orDefault(s.dockerRoll.quiet, 30*time.Second)
	var seen string
	var since time.Time
	for {
		// Only what the agent on the new Docker reports: a reconnected agent
		// has no containers until its first snapshot.
		if a := s.Reg.Get(id); a != nil {
			if st := a.Status(); st.Hello != nil && st.Hello.DockerVersion == now && !st.SnapshotAt.IsZero() {
				missing = notRunning(wasRunning, st.Containers)
				if len(missing) == 0 {
					break
				}
				if key := strings.Join(missing, "\x00"); key != seen {
					seen, since = key, time.Now()
				} else if time.Since(since) >= quiet {
					break
				}
			} else {
				missing = wasRunning
			}
		}
		if time.Now().After(settleBy) {
			break
		}
		if err := s.rollSleep(ctx, poll); err != nil {
			break
		}
	}
	set(func(h *dockerRollHost) { h.Stopped = missing })
	finish(rollDone, "")
	return true
}

func runningNames(cs []wire.Container) []string {
	var out []string
	for _, c := range cs {
		if c.State == "running" {
			out = append(out, c.Name)
		}
	}
	return out
}

// notRunning is which of names aren't running in cs.
func notRunning(names []string, cs []wire.Container) []string {
	up := map[string]bool{}
	for _, c := range cs {
		if c.State == "running" {
			up[c.Name] = true
		}
	}
	var out []string
	for _, n := range names {
		if !up[n] {
			out = append(out, n)
		}
	}
	return out
}

// ---------------- HTTP ----------------

// visibleRoll is the run as u may see it: only their hosts.
func visibleRoll(u store.User, run *dockerRollRun) *dockerRollRun {
	if run == nil || !u.Scoped {
		return run
	}
	run.Hosts = visible(u, run.Hosts, func(h dockerRollHost) string { return h.HostID })
	if len(run.Hosts) == 0 {
		return nil
	}
	return run
}

// GET /api/docker/rollout: the running or last run (null: none).
func (s *Server) getDockerRoll(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, visibleRoll(userFrom(r), s.latestDockerRoll(r.Context())))
}

// POST /api/docker/rollout {"hosts": [ids], "confirm": <how many>}: update
// Docker on these servers, one at a time. Restarting every container on
// each, it must say how many servers it's for, on top of the UI's
// confirmation.
func (s *Server) startDockerRollout(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Hosts   []string `json:"hosts"`
		Confirm int      `json:"confirm"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if len(in.Hosts) == 0 || len(in.Hosts) > rollMaxHosts {
		jsonErr(w, http.StatusBadRequest, fmt.Sprintf("choose 1 to %d servers", rollMaxHosts))
		return
	}
	seen := map[string]bool{}
	for _, id := range in.Hosts {
		if seen[id] {
			jsonErr(w, http.StatusBadRequest, "a server is listed twice")
			return
		}
		seen[id] = true
	}
	if in.Confirm != len(in.Hosts) {
		jsonErr(w, http.StatusBadRequest, "confirm by giving how many servers: updating Docker restarts every container on each")
		return
	}
	if !s.allowHosts(w, r, in.Hosts...) {
		return
	}
	all, err := s.aus().ListHosts(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	byID := map[string]store.Host{}
	for _, h := range all {
		byID[h.ID] = h
	}
	hosts := make([]store.Host, 0, len(in.Hosts))
	for _, id := range in.Hosts {
		h, ok := byID[id]
		if !ok {
			jsonErr(w, http.StatusNotFound, "host not found")
			return
		}
		hosts = append(hosts, h)
	}
	u := userFrom(r)
	run, err := s.startDockerRoll(hosts, u.Username)
	if errors.Is(err, errRollBusy) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error(), "runId": run.ID})
		return
	}
	names := make([]string, len(run.Hosts))
	for i, h := range run.Hosts {
		names[i] = h.Name
	}
	s.record(r, &u, "host.docker_upgrade_all", fmt.Sprintf("%d servers", len(names)), map[string]any{"rollout": run.ID, "hosts": names})
	writeJSON(w, http.StatusAccepted, run)
}

// POST /api/docker/rollout/stop: stop after the server being updated now.
func (s *Server) stopDockerRollout(w http.ResponseWriter, r *http.Request) {
	run := s.latestDockerRoll(r.Context())
	if run == nil || !run.Running {
		jsonErr(w, http.StatusConflict, "nothing is running")
		return
	}
	ids := make([]string, len(run.Hosts))
	for i, h := range run.Hosts {
		ids[i] = h.HostID
	}
	if !s.allowHosts(w, r, ids...) {
		return
	}
	u := userFrom(r)
	s.rollUpdate(func() {
		if s.dockerRoll.run != nil && s.dockerRoll.run.ID == run.ID {
			s.dockerRoll.run.Stopping, s.dockerRoll.run.StoppedBy = true, u.Username
		}
	})
	s.record(r, &u, "host.docker_upgrade_all_stop", run.ID, map[string]any{"rollout": run.ID})
	writeJSON(w, http.StatusOK, s.latestDockerRoll(r.Context()))
}
