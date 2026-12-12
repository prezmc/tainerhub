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

	"github.com/prezmc/tainerhub/internal/registry"
	"github.com/prezmc/tainerhub/internal/store"
	"github.com/prezmc/tainerhub/internal/wire"
)

// Updating several servers one at a time: Docker Engine, or the OS
// packages.
//
// A Docker upgrade restarts every container on a server, and so do OS
// updates that include Docker, so the hub does one server at a time and
// moves on only once it's back: Docker on the new version, or the install
// finished, and the containers that were running running again. The hub
// runs it, not the page, so it carries on when the page is closed (a phone
// locks). Only one run goes at a time, of either kind, so two installs never
// meet on one server.
//
// It stops by itself, leaving the remaining servers alone, when a server's
// update fails, when it doesn't come back, and (when asked) when containers
// that were running don't run again. An admin can also stop it after the
// server it's on. The hub's own server goes last: when its update restarts
// Docker, the hub restarts with it, which ends the run there.

const (
	settingRollLast = "rollout_last" // the last run, so it outlives a restart

	rollDocker = "docker"
	rollOS     = "os"

	rollWaiting   = "waiting"     // not reached yet
	rollChecking  = "checking"    // asking the server what it would install
	rollUpdating  = "updating"    // installing (Docker may be restarting)
	rollRebooting = "rebooting"   // OS: rebooting after its updates (when asked)
	rollSettling  = "settling"    // back; waiting for the containers
	rollDone      = "done"        // updated
	rollCurrent   = "current"     // nothing to install
	rollSkipped   = "skipped"     // offline, or TainerHub can't update it (Reason)
	rollFailed    = "failed"      // the update failed or the server didn't come back
	rollNotRun    = "not started" // the run stopped before it

	rollMaxHosts = 100
)

var errRollBusy = errors.New("servers are already being updated one at a time; wait for that to finish or stop it")

type roller struct {
	mu     sync.Mutex
	run    *rollRun
	loaded bool
	wg     sync.WaitGroup
	asking map[string]bool // servers being asked about their OS updates (askOSOnce)

	// Test hooks: zero means the defaults.
	sleep          func(ctx context.Context, d time.Duration) error
	poll           time.Duration // between looks at a server (5s)
	upWait, settle time.Duration // for Docker to come back (10m), then its containers (3m)
	quiet          time.Duration // containers unchanged this long: the rest won't come back (30s)
	osWait         time.Duration // for an OS install to finish (45m)
	rebootWait     time.Duration // for a server to be back after a reboot (15m)
}

type rollRun struct {
	ID         string     `json:"id"`
	Kind       string     `json:"kind"` // docker or os
	StartedBy  string     `json:"startedBy"`
	StartedAt  time.Time  `json:"startedAt"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
	Running    bool       `json:"running"`
	// StopOnStopped: stop the run when containers that were running on a
	// server don't run again after its update.
	StopOnStopped bool `json:"stopOnStopped"`
	// Reboot (OS runs): reboot each server that asks for it after its
	// updates, and wait for it to be back before moving on. Not the hub's
	// own server: it's marked for you to reboot.
	Reboot    bool   `json:"reboot,omitempty"`
	Stopping  bool   `json:"stopping"` // an admin asked to stop after the current server
	StoppedBy string `json:"stoppedBy,omitempty"`
	// Halted says why the run stopped by itself.
	Halted string     `json:"halted,omitempty"`
	Hosts  []rollHost `json:"hosts"`
}

type rollHost struct {
	HostID  string `json:"hostId"`
	Name    string `json:"name"`
	HubHost bool   `json:"hubHost,omitempty"`
	State   string `json:"state"`
	// Docker: its version before, what its repository offered, after.
	From    string `json:"from,omitempty"`
	To      string `json:"to,omitempty"`
	Version string `json:"version,omitempty"`
	// OS: how many packages, how many of them security updates, whether
	// they include Docker (every container restarts), and whether the
	// server asks for a reboot afterwards.
	Packages       int  `json:"packages,omitempty"`
	Security       int  `json:"security,omitempty"`
	RestartsDocker bool `json:"restartsDocker,omitempty"`
	Reboot         bool `json:"reboot,omitempty"`
	Rebooted       bool `json:"rebooted,omitempty"` // TainerHub rebooted it after its updates

	Reason string `json:"reason,omitempty"`
	// Stopped: containers that were running before and weren't running again
	// when the run moved on (restart: no, or one that failed to start).
	Stopped []string   `json:"stopped,omitempty"`
	At      *time.Time `json:"at,omitempty"` // when it finished
}

func (r *rollRun) copy() *rollRun {
	c := *r
	c.Hosts = make([]rollHost, len(r.Hosts))
	for i, h := range r.Hosts {
		h.Stopped = slices.Clone(h.Stopped)
		c.Hosts[i] = h
	}
	return &c
}

func (s *Server) rollSleep(ctx context.Context, d time.Duration) error {
	if s.roll.sleep != nil {
		return s.roll.sleep(ctx, d)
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

// latestRoll is a copy of the running or last run (nil: none yet). The last
// run is read from the store once, so it outlives a restart: the hub
// restarts when its own server's Docker does. A server still marked
// updating then counts as done once it reports a new Docker version (or,
// for OS updates, once it's back with the install finished).
func (s *Server) latestRoll(ctx context.Context) *rollRun {
	r := &s.roll
	r.mu.Lock()
	loaded := r.loaded
	r.mu.Unlock()
	if !loaded {
		var saved *rollRun
		if raw, err := s.aus().Setting(ctx, settingRollLast); err == nil && raw != "" {
			var run rollRun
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
	run := r.run
	if run == nil {
		r.mu.Unlock()
		return nil
	}
	var pending []int
	if !run.Running {
		for i, h := range run.Hosts {
			if h.State == rollUpdating || h.State == rollSettling || h.State == rollRebooting {
				pending = append(pending, i)
			}
		}
	}
	kind := run.Kind
	r.mu.Unlock()
	// Settle servers the hub restarted during. For OS updates this asks the
	// server (outside the lock), and only once it's connected.
	for _, i := range pending {
		r.mu.Lock()
		h := run.Hosts[i]
		r.mu.Unlock()
		done, version := false, ""
		if kind == rollOS {
			if st := s.osStatus.get(h.HostID); st != nil && st.CheckedAt.After(run.StartedAt) && !st.UpgradeRunning && st.LastUpgrade != nil && st.LastUpgrade.Exit == 0 {
				done = true
			} else if a := s.Reg.Get(h.HostID); a != nil {
				s.askOSOnce(a) // the answer settles it next time
			}
		} else if v := s.dockerVersionOf(h.HostID); v != "" && v != h.From {
			done, version = true, v
		}
		r.mu.Lock()
		if p := &run.Hosts[i]; p.State == h.State {
			if done {
				now := s.autoNow()
				p.State, p.Version, p.At, p.Reason = rollDone, version, &now, ""
			} else if p.Reason == "" {
				p.Reason = "TainerHub restarted while this server was updating; it shows as done once the server reports back"
			}
		}
		r.mu.Unlock()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return run.copy()
}

// askOSOnce asks a server about its OS updates in the background, once at
// a time, so its answer is in s.osStatus.
func (s *Server) askOSOnce(a *registry.Agent) {
	s.roll.mu.Lock()
	if s.roll.asking == nil {
		s.roll.asking = map[string]bool{}
	}
	if s.roll.asking[a.HostID] {
		s.roll.mu.Unlock()
		return
	}
	s.roll.asking[a.HostID] = true
	s.roll.mu.Unlock()
	go func() {
		_, _ = s.osStatusOf(context.Background(), a)
		s.roll.mu.Lock()
		delete(s.roll.asking, a.HostID)
		s.roll.mu.Unlock()
	}()
}

func (s *Server) dockerVersionOf(hostID string) string {
	if a := s.Reg.Get(hostID); a != nil {
		if h := a.Status().Hello; h != nil {
			return h.DockerVersion
		}
	}
	return ""
}

// startRoll starts a run over hosts, in this order but with the hub's own
// server last.
func (s *Server) startRoll(kind string, hosts []store.Host, by string, stopOnStopped, reboot bool) (*rollRun, error) {
	s.latestRoll(context.Background()) // a saved run mustn't later replace this one
	r := &s.roll
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.run != nil && r.run.Running {
		return r.run.copy(), errRollBusy
	}
	local := s.localHostID()
	run := &rollRun{ID: randID(), Kind: kind, StartedBy: by, StartedAt: s.autoNow(), Running: true, StopOnStopped: stopOnStopped, Reboot: reboot && kind == rollOS}
	var hub *rollHost
	for _, h := range hosts {
		e := rollHost{HostID: h.ID, Name: h.Name, HubHost: h.ID == local && local != "", State: rollWaiting}
		if kind == rollDocker {
			e.From = s.dockerVersionOf(h.ID)
		}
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
		s.executeRoll(context.Background(), run)
	}()
	return run.copy(), nil
}

func (s *Server) rollRunning() bool {
	r := &s.roll
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.run != nil && r.run.Running
}

// rollUpdate changes the run under the lock.
func (s *Server) rollUpdate(f func()) {
	s.roll.mu.Lock()
	f()
	s.roll.mu.Unlock()
}

func (s *Server) saveRoll(ctx context.Context, run *rollRun) {
	s.roll.mu.Lock()
	b, _ := json.Marshal(run)
	s.roll.mu.Unlock()
	if err := s.aus().SetSetting(context.WithoutCancel(ctx), settingRollLast, string(b)); err != nil {
		s.Log.Warn("updates one at a time: save the run", "err", err)
	}
}

func (s *Server) executeRoll(ctx context.Context, run *rollRun) {
	s.saveRoll(ctx, run)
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
		s.saveRoll(ctx, run)
	}()
	for i := range run.Hosts {
		var stop bool
		s.rollUpdate(func() { stop = run.Stopping })
		if stop {
			return
		}
		var halt string
		if run.Kind == rollOS {
			halt = s.rollOSHost(ctx, run, i)
		} else {
			halt = s.rollDockerHost(ctx, run, i)
		}
		if halt != "" {
			s.rollUpdate(func() { run.Halted = halt })
			return
		}
	}
}

// step is one server's part of a run.
type step struct {
	s   *Server
	run *rollRun
	i   int
	id  string
	hub bool
}

func (s *Server) step(run *rollRun, i int) step {
	st := step{s: s, run: run, i: i}
	s.rollUpdate(func() { st.id, st.hub = run.Hosts[i].HostID, run.Hosts[i].HubHost })
	return st
}

func (p step) set(f func(h *rollHost)) { p.s.rollUpdate(func() { f(&p.run.Hosts[p.i]) }) }

func (p step) name() (n string) {
	p.s.rollUpdate(func() { n = p.run.Hosts[p.i].Name })
	return n
}

func (p step) finish(state, reason string) {
	p.set(func(h *rollHost) {
		now := p.s.autoNow()
		h.State, h.Reason, h.At = state, reason, &now
	})
}

// failed marks the server failed; the run stops there.
func (p step) failed(reason string) string {
	p.finish(rollFailed, reason)
	return p.name() + ": " + reason
}

func (p step) audit(ctx context.Context, action string, detail map[string]string, err error) {
	var by string
	p.s.rollUpdate(func() { by = p.run.StartedBy })
	detail["host"], detail["rollout"] = p.name(), p.run.ID
	if err != nil {
		detail["error"] = err.Error()
	}
	e := store.AuditEntry{Action: action, Target: p.name(), Actor: by}
	e.Detail, _ = json.Marshal(detail)
	if validUUID(p.id) {
		e.HostIDs = []string{p.id}
	}
	p.s.writeAudit(ctx, e)
}

// settle waits for the containers that were running (wasRunning) to run
// again, as the agent reports them once back (back says a status is from
// after the update). Ones with restart: no never come back, so it moves on
// once nothing has changed for a while, or after settle at most. It
// returns the ones not running, and, when the run stops on those, why.
func (p step) settle(ctx context.Context, wasRunning []string, back func(*registry.Agent, registry.Status) bool) (missing []string, halt string) {
	s := p.s
	p.set(func(h *rollHost) { h.State = rollSettling })
	poll := orDefault(s.roll.poll, 5*time.Second)
	settleBy := time.Now().Add(orDefault(s.roll.settle, 3*time.Minute))
	quiet := orDefault(s.roll.quiet, 30*time.Second)
	var seen string
	var since time.Time
	for {
		missing = wasRunning
		if a := s.Reg.Get(p.id); a != nil {
			if st := a.Status(); back(a, st) && !st.SnapshotAt.IsZero() {
				missing = notRunning(wasRunning, st.Containers)
				if len(missing) == 0 {
					break
				}
				if key := strings.Join(missing, "\x00"); key != seen {
					seen, since = key, time.Now()
				} else if time.Since(since) >= quiet {
					break
				}
			}
		}
		if time.Now().After(settleBy) {
			break
		}
		if err := s.rollSleep(ctx, poll); err != nil {
			break
		}
	}
	p.set(func(h *rollHost) { h.Stopped = missing })
	var stopOn bool
	s.rollUpdate(func() { stopOn = p.run.StopOnStopped })
	if stopOn && len(missing) > 0 {
		halt = fmt.Sprintf("%s: %s not running again", p.name(), strings.Join(missing, ", "))
	}
	return missing, halt
}

// rollDockerHost upgrades Docker on one server. A non-empty answer stops
// the run, saying why.
func (s *Server) rollDockerHost(ctx context.Context, run *rollRun, i int) string {
	p := s.step(run, i)
	a := s.Reg.Get(p.id)
	if a == nil {
		p.finish(rollSkipped, "offline")
		return ""
	}
	p.set(func(h *rollHost) { h.State = rollChecking })
	st := a.Status()
	var before string
	if st.Hello != nil {
		before = st.Hello.DockerVersion
	}
	pctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	data, err := a.Operate(pctx, wire.Operation{Kind: wire.OpDockerPlan})
	cancel()
	if err != nil {
		p.finish(rollSkipped, "couldn't check its repository: "+err.Error())
		return ""
	}
	var plan wire.DockerPlan
	if err := json.Unmarshal(data, &plan); err != nil {
		p.finish(rollSkipped, "couldn't read its answer")
		return ""
	}
	if before != "" {
		s.dockerPlans.put(p.id, before, s.dockerLatest.get(ctx), plan, time.Now())
	}
	to := pkgVersion(plan.Candidate)
	p.set(func(h *rollHost) { h.From, h.To = before, to })
	switch {
	case !plan.Supported:
		reason := plan.Reason
		if reason == "" {
			reason = "TainerHub can't update Docker here"
		}
		p.finish(rollSkipped, reason)
		return ""
	case !plan.Available:
		reason := ""
		if plan.RefreshFailed {
			reason = "couldn't refresh its package lists"
		}
		p.finish(rollCurrent, reason)
		return ""
	}

	wasRunning := runningNames(st.Containers)
	p.set(func(h *rollHost) { h.State = rollUpdating })
	s.saveRoll(ctx, run) // the hub's own server: what the hub finds when it's back
	uctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	_, err = a.Operate(uctx, wire.Operation{Kind: wire.OpDockerUpgrade, Arg: "restart-all"})
	cancel()
	p.audit(ctx, "host.docker_upgrade", map[string]string{"from": before, "package_from": plan.Installed, "package_to": plan.Candidate, "manager": plan.Manager}, err)
	if err != nil {
		return p.failed(err.Error())
	}
	if p.hub {
		// Docker restarting restarts the hub too: the run ends here, and the
		// hub settles this server by its version when it's back.
		return ""
	}

	// Docker restarts: the agent drops off and comes back on the new version.
	poll := orDefault(s.roll.poll, 5*time.Second)
	upWait := orDefault(s.roll.upWait, 10*time.Minute)
	upBy := time.Now().Add(upWait)
	var now string
	for {
		if err := s.rollSleep(ctx, poll); err != nil {
			return p.failed("stopped: " + err.Error())
		}
		if v := s.dockerVersionOf(p.id); v != "" && v != before && (to == "" || v == to) {
			now = v
			break
		}
		if time.Now().After(upBy) {
			return p.failed(fmt.Sprintf("Docker didn't come back on a new version within %s. On the server, check: journalctl -u tainerhub-docker-upgrade, or /var/log/tainerhub-docker-upgrade.log", upWait))
		}
	}
	p.set(func(h *rollHost) { h.Version = now })
	// Only what the agent on the new Docker reports: a reconnected agent has
	// no containers until its first snapshot.
	_, halt := p.settle(ctx, wasRunning, func(_ *registry.Agent, st registry.Status) bool {
		return st.Hello != nil && st.Hello.DockerVersion == now
	})
	p.finish(rollDone, "")
	return halt
}

func (s *Server) osStatusOf(ctx context.Context, a *registry.Agent) (wire.HostOSStatus, error) {
	var st wire.HostOSStatus
	octx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	data, err := a.Operate(octx, wire.Operation{Kind: wire.OpHostOSStatus})
	if err != nil {
		if strings.Contains(err.Error(), "unknown operation") {
			err = errors.New("this server's agent is too old for OS updates; update it first")
		}
		return st, err
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return st, errors.New("couldn't read its answer")
	}
	if st.Packages == nil {
		st.Packages = []wire.OSPackage{}
	}
	s.osStatus.put(a.HostID, st, time.Now())
	return st, nil
}

// rollOSHost installs one server's OS updates. A non-empty answer stops
// the run, saying why.
func (s *Server) rollOSHost(ctx context.Context, run *rollRun, i int) string {
	p := s.step(run, i)
	a := s.Reg.Get(p.id)
	if a == nil {
		p.finish(rollSkipped, "offline")
		return ""
	}
	p.set(func(h *rollHost) { h.State = rollChecking })
	before := a.Status()
	st, err := s.osStatusOf(ctx, a)
	switch {
	case err != nil:
		p.finish(rollSkipped, "couldn't check it: "+err.Error())
		return ""
	case st.UpgradeRunning:
		p.finish(rollSkipped, "updates are already being installed there")
		return ""
	case !st.CanInstall:
		reason := "TainerHub can't tell how to install updates there (no apt, dnf or yum)"
		if !st.Systemd {
			reason = "it doesn't use systemd, so TainerHub can't install updates safely"
		}
		p.finish(rollSkipped, reason)
		return ""
	case st.RefreshFailed:
		p.finish(rollSkipped, "it couldn't refresh its package lists: "+st.RefreshError)
		return ""
	case len(st.Packages) == 0:
		p.set(func(h *rollHost) { h.Reboot = st.RebootRequired })
		p.finish(rollCurrent, "")
		return ""
	}
	p.set(func(h *rollHost) {
		h.Packages, h.Security, h.RestartsDocker = len(st.Packages), st.Security, st.RestartsDocker
	})
	var prevAt int64
	if st.LastUpgrade != nil {
		prevAt = st.LastUpgrade.At
	}

	wasRunning := runningNames(before.Containers)
	p.set(func(h *rollHost) { h.State = rollUpdating })
	s.saveRoll(ctx, run) // the hub's own server: what the hub finds when it's back
	arg := "install"
	if st.RestartsDocker {
		arg = wire.OSUpgradeRestartAll // the run's confirmation covers it
	}
	uctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	data, err := a.Operate(uctx, wire.Operation{Kind: wire.OpHostOSUpgrade, Arg: arg})
	cancel()
	var started wire.HostOSStatus
	_ = json.Unmarshal(data, &started)
	names := make([]string, 0, len(started.Packages))
	for _, pk := range started.Packages {
		names = append(names, pk.Name)
	}
	detail := map[string]string{"manager": started.Manager, "count": fmt.Sprint(len(started.Packages)), "packages": strings.Join(names, " ")}
	if started.RestartsDocker {
		detail["restarts_docker"] = "yes"
	}
	p.audit(ctx, "host.os_upgrade", detail, err)
	if err != nil {
		return p.failed(err.Error())
	}
	restarts := st.RestartsDocker || started.RestartsDocker
	if p.hub && restarts {
		return "" // the hub restarts with Docker; see latestRoll
	}

	// The install runs on the server; ask it how it's going. While Docker
	// restarts (updates that include it), the agent is away for a while.
	poll := orDefault(s.roll.poll, 5*time.Second)
	osWait := orDefault(s.roll.osWait, 45*time.Minute)
	by := time.Now().Add(osWait)
	var last *wire.OSUpgradeResult
	var needReboot bool
	for {
		if err := s.rollSleep(ctx, 2*poll); err != nil {
			return p.failed("stopped: " + err.Error())
		}
		if a := s.Reg.Get(p.id); a != nil {
			if now, err := s.osStatusOf(ctx, a); err == nil && !now.UpgradeRunning && now.LastUpgrade != nil && now.LastUpgrade.At != prevAt {
				last, needReboot = now.LastUpgrade, now.RebootRequired
				p.set(func(h *rollHost) { h.Reboot = now.RebootRequired })
				break
			}
		}
		if time.Now().After(by) {
			return p.failed(fmt.Sprintf("the install didn't finish within %s. On the server, check: journalctl -u tainerhub-os-upgrade, or /var/log/tainerhub-os-upgrade.log", osWait))
		}
	}
	if last.Exit != 0 {
		reason := fmt.Sprintf("the package manager exited with %d", last.Exit)
		if last.Error != "" {
			reason += ": " + last.Error
		}
		return p.failed(reason + " (see /var/log/tainerhub-os-upgrade.log on the server)")
	}
	var reboot bool
	s.rollUpdate(func() { reboot = run.Reboot })
	reason := ""
	if reboot && needReboot {
		if p.hub {
			reason = "runs TainerHub, so it isn't rebooted here: reboot it from its OS updates row"
		} else {
			return s.rollReboot(ctx, p, wasRunning)
		}
	}
	_, halt := p.settle(ctx, wasRunning, func(now *registry.Agent, _ registry.Status) bool {
		// After a Docker restart, only a reconnected agent's containers count.
		return !restarts || now != a
	})
	p.finish(rollDone, reason)
	return halt
}

// rollReboot reboots the server after its updates, waits for it to be
// back, then for the containers that were running before the updates.
func (s *Server) rollReboot(ctx context.Context, p step, wasRunning []string) string {
	a := s.Reg.Get(p.id)
	if a == nil {
		return p.failed("it went offline after its updates, before the reboot")
	}
	mark := s.bootMarkOf(a)
	p.set(func(h *rollHost) { h.State = rollRebooting })
	s.saveRoll(ctx, p.run)
	err := s.startReboot(ctx, a)
	p.audit(ctx, "host.reboot", map[string]string{}, err)
	if err != nil {
		return p.failed("the reboot didn't start: " + err.Error())
	}
	poll := orDefault(s.roll.poll, 5*time.Second)
	wait := orDefault(s.roll.rebootWait, rebootWait)
	by := time.Now().Add(wait)
	var back *registry.Agent
	for {
		if err := s.rollSleep(ctx, poll); err != nil {
			return p.failed("stopped: " + err.Error())
		}
		if b, ok := s.rebootedSince(p.id, mark); ok {
			back = b
			break
		}
		if time.Now().After(by) {
			return p.failed(fmt.Sprintf("it wasn't back within %s of the reboot", wait))
		}
	}
	p.set(func(h *rollHost) { h.Reboot, h.Rebooted = false, true })
	s.askOSOnce(back) // what it needs now
	_, halt := p.settle(ctx, wasRunning, func(now *registry.Agent, _ registry.Status) bool { return now != a })
	p.finish(rollDone, "")
	return halt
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
func visibleRoll(u store.User, run *rollRun) *rollRun {
	if run == nil || !u.Scoped {
		return run
	}
	run.Hosts = visible(u, run.Hosts, func(h rollHost) string { return h.HostID })
	if len(run.Hosts) == 0 {
		return nil
	}
	return run
}

// GET /api/rollout: the running or last run (null: none).
func (s *Server) getRoll(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, visibleRoll(userFrom(r), s.latestRoll(r.Context())))
}

// POST /api/rollout {"kind": "docker"|"os", "hosts": [ids], "confirm":
// <how many>, "stopOnStopped": bool}: update these servers one at a time.
// Updates can restart every container on each, so it must say how many
// servers it's for, on top of the UI's confirmation.
func (s *Server) startRollout(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Kind          string   `json:"kind"`
		Hosts         []string `json:"hosts"`
		Confirm       int      `json:"confirm"`
		StopOnStopped bool     `json:"stopOnStopped"`
		Reboot        bool     `json:"reboot"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if in.Kind != rollDocker && in.Kind != rollOS {
		jsonErr(w, http.StatusBadRequest, `kind must be "docker" or "os"`)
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
		jsonErr(w, http.StatusBadRequest, "confirm by giving how many servers: updates can restart every container on each")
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
	run, err := s.startRoll(in.Kind, hosts, u.Username, in.StopOnStopped, in.Reboot)
	if errors.Is(err, errRollBusy) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error(), "runId": run.ID})
		return
	}
	names := make([]string, len(run.Hosts))
	for i, h := range run.Hosts {
		names[i] = h.Name
	}
	action := "host.docker_upgrade_all"
	if in.Kind == rollOS {
		action = "host.os_upgrade_all"
	}
	s.record(r, &u, action, fmt.Sprintf("%d servers", len(names)), map[string]any{"rollout": run.ID, "hosts": names, "stopOnStopped": in.StopOnStopped, "reboot": run.Reboot})
	writeJSON(w, http.StatusAccepted, run)
}

// POST /api/rollout/stop: stop after the server being updated now.
func (s *Server) stopRollout(w http.ResponseWriter, r *http.Request) {
	run := s.latestRoll(r.Context())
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
		if s.roll.run != nil && s.roll.run.ID == run.ID {
			s.roll.run.Stopping, s.roll.run.StoppedBy = true, u.Username
		}
	})
	s.record(r, &u, "host.upgrade_all_stop", run.ID, map[string]any{"rollout": run.ID, "kind": run.Kind})
	writeJSON(w, http.StatusOK, s.latestRoll(r.Context()))
}
