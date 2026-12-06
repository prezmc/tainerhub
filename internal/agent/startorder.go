package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/prezmc/tainerhub/internal/wire"
)

// Start order after Docker starts.
//
// Compose starts a stack's services in depends_on order (waiting for a
// health check or a one-off job when asked), but when the host reboots or
// Docker restarts, Docker brings containers back by their restart policy
// all at once and ignores depends_on: radarr can come up before the VPN it
// goes through. So when the agent starts (it is restarted along with
// Docker), it goes through each managed stack in depends_on order, waits
// for what each container depends on to be ready, and restarts a container
// that started before that. Containers that have been up since before this
// boot are never touched, so updating or restarting the agent alone does
// nothing.

const (
	// StartOrderWindow: containers that started this long before the agent
	// count as started in the same boot.
	StartOrderWindow = 10 * time.Minute
	// StartOrderWait: how long to wait for a dependency to be ready.
	StartOrderWait = 5 * time.Minute

	composeDependsLabel = "com.docker.compose.depends_on"
	composeServiceLabel = "com.docker.compose.service"
	composeProjectLabel = "com.docker.compose.project"

	// NoteStartOrder is the Docker event type and action the agent uses to
	// tell the hub what it did (see wire.DockerEvent.Detail).
	NoteType       = "tainerhub"
	NoteStartOrder = "start_order"
)

// soDep is one depends_on entry: a service and the condition to wait for.
type soDep struct {
	Service   string
	Condition string // service_started, service_healthy or service_completed_successfully
}

// soContainer is what start ordering needs to know about a container.
type soContainer struct {
	ID, Name, Service string
	DependsOn         []soDep
	Running           bool
	Exited            bool
	ExitCode          int
	StartedAt         time.Time
	FinishedAt        time.Time
	Health            string    // "", starting, healthy, unhealthy
	HealthyAt         time.Time // first passing check since it started
}

type soDocker interface {
	projectContainers(ctx context.Context, project string) ([]soContainer, error)
	restartContainer(ctx context.Context, id string) error
}

// StartOrderResult is what happened to one stack.
type StartOrderResult struct {
	Stack     string   `json:"stack"`
	Restarted []string `json:"restarted,omitempty"` // services restarted after what they depend on
	Problems  []string `json:"problems,omitempty"`  // dependencies that never got ready
}

// parseDependsOn reads compose's depends_on label: "db:service_healthy:false,cache:service_started:true".
func parseDependsOn(label string) []soDep {
	var out []soDep
	for _, part := range strings.Split(label, ",") {
		f := strings.Split(strings.TrimSpace(part), ":")
		if len(f) == 0 || f[0] == "" {
			continue
		}
		d := soDep{Service: f[0], Condition: "service_started"}
		if len(f) > 1 && f[1] != "" {
			d.Condition = f[1]
		}
		out = append(out, d)
	}
	return out
}

// startOrder lists services so that each comes after what it depends on
// (a cycle, which compose refuses anyway, keeps the rest in name order).
func startOrder(cs []soContainer) []string {
	deps := map[string][]string{}
	for _, c := range cs {
		for _, d := range c.DependsOn {
			deps[c.Service] = append(deps[c.Service], d.Service)
		}
		if _, ok := deps[c.Service]; !ok {
			deps[c.Service] = nil
		}
	}
	names := make([]string, 0, len(deps))
	for n := range deps {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []string
	state := map[string]int{} // 1 visiting, 2 done
	var visit func(string)
	visit = func(n string) {
		if state[n] != 0 {
			return
		}
		state[n] = 1
		for _, d := range deps[n] {
			visit(d)
		}
		state[n] = 2
		out = append(out, n)
	}
	for _, n := range names {
		visit(n)
	}
	return out
}

// ready says whether dep's condition holds for container c, and since
// when. failed: it never will (a one-off job that failed).
func ready(c soContainer, condition string, now time.Time) (ok bool, at time.Time, failed string) {
	switch condition {
	case "service_completed_successfully":
		if c.Exited && c.ExitCode == 0 {
			return true, c.FinishedAt, ""
		}
		if c.Exited {
			return false, time.Time{}, fmt.Sprintf("%s exited with code %d", c.Service, c.ExitCode)
		}
		return false, time.Time{}, ""
	case "service_healthy":
		if c.Health == "" { // no health check: running is the best there is
			return c.Running, c.StartedAt, ""
		}
		if c.Running && c.Health == "healthy" {
			if c.HealthyAt.IsZero() {
				return true, now, ""
			}
			return true, c.HealthyAt, ""
		}
		return false, time.Time{}, ""
	default:
		return c.Running, c.StartedAt, ""
	}
}

// orderStack puts one stack's containers that started at or after since
// back in depends_on order. wait bounds how long it waits for each
// dependency; sleep waits between looks (a test hook).
func orderStack(ctx context.Context, d soDocker, project string, since time.Time, wait time.Duration, now func() time.Time, sleep func(context.Context) bool) StartOrderResult {
	res := StartOrderResult{Stack: project}
	cs, err := d.projectContainers(ctx, project)
	if err != nil {
		res.Problems = append(res.Problems, err.Error())
		return res
	}
	for _, svc := range startOrder(cs) {
		c, ok := findService(cs, svc)
		if !ok || !c.Running || len(c.DependsOn) == 0 || c.StartedAt.Before(since) {
			continue
		}
		var latest time.Time
		blocked := ""
		for _, dep := range c.DependsOn {
			deadline := now().Add(wait)
			for {
				dc, ok := findService(cs, dep.Service)
				if !ok {
					break // not part of this stack's containers (removed, or a profile)
				}
				ok, at, failed := ready(dc, dep.Condition, now())
				if ok {
					if at.After(latest) {
						latest = at
					}
					break
				}
				if failed != "" {
					blocked = fmt.Sprintf("%s: %s", svc, failed)
					break
				}
				if !now().Before(deadline) || !sleep(ctx) {
					what := "running"
					if dep.Condition == "service_healthy" {
						what = "healthy"
					} else if dep.Condition == "service_completed_successfully" {
						what = "finished"
					}
					blocked = fmt.Sprintf("%s: %s wasn't %s after %s", svc, dep.Service, what, wait.Round(time.Second))
					break
				}
				if cs, err = d.projectContainers(ctx, project); err != nil {
					blocked = err.Error()
					break
				}
			}
			if blocked != "" {
				break
			}
		}
		if blocked != "" {
			res.Problems = append(res.Problems, blocked)
			continue
		}
		if c, ok = findService(cs, svc); !ok || !c.StartedAt.Before(latest) {
			continue // already started after what it needs
		}
		if err := d.restartContainer(ctx, c.ID); err != nil {
			res.Problems = append(res.Problems, fmt.Sprintf("%s: restart: %v", svc, err))
			continue
		}
		res.Restarted = append(res.Restarted, svc)
		if cs, err = d.projectContainers(ctx, project); err != nil {
			res.Problems = append(res.Problems, err.Error())
			return res
		}
	}
	return res
}

func findService(cs []soContainer, svc string) (soContainer, bool) {
	for _, c := range cs {
		if c.Service == svc {
			return c, true
		}
	}
	return soContainer{}, false
}

// managedStacks lists the stacks deployed in dir.
func managedStacks(dir string) []string {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		if e.IsDir() && fileExists(filepath.Join(dir, e.Name(), composeFile)) {
			out = append(out, e.Name())
		}
	}
	return out
}

// runStartOrder orders every managed stack, one after another, and passes
// each stack where something happened to note.
func (a *Agent) runStartOrder(ctx context.Context, started time.Time) {
	d, ok := a.cfg.Docker.(soDocker)
	if !ok || a.cfg.Stacks == nil {
		return
	}
	since := started.Add(-StartOrderWindow)
	sleep := func(ctx context.Context) bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(3 * time.Second):
			return true
		}
	}
	for _, name := range managedStacks(a.cfg.Stacks.Dir) {
		if ctx.Err() != nil {
			return
		}
		if !a.cfg.Stacks.lock(name) {
			continue // a deploy or other operation is running on it: that starts it in order
		}
		res := orderStack(ctx, d, name, since, StartOrderWait, time.Now, sleep)
		a.cfg.Stacks.unlock(name)
		if len(res.Restarted) == 0 && len(res.Problems) == 0 {
			continue
		}
		a.log.Info("start order after Docker started", "stack", name, "restarted", res.Restarted, "problems", res.Problems)
		b, _ := json.Marshal(res)
		a.note(wire.DockerEvent{Type: NoteType, Action: NoteStartOrder, Name: name, Time: time.Now().Unix(), Detail: string(b)})
	}
}

// note queues a message for the hub, sent once connected. A full queue
// drops it: these are reports, never needed to work.
func (a *Agent) note(ev wire.DockerEvent) {
	select {
	case a.notes <- ev:
	default:
	}
}

// ---- Docker ----

func (d *SocketDocker) projectContainers(ctx context.Context, project string) ([]soContainer, error) {
	filters, _ := json.Marshal(map[string][]string{"label": {composeProjectLabel + "=" + project}})
	var list []struct{ ID string }
	if err := d.getJSON(ctx, "/containers/json", url.Values{"all": {"1"}, "filters": {string(filters)}}, &list); err != nil {
		return nil, err
	}
	out := make([]soContainer, 0, len(list))
	for _, l := range list {
		var in struct {
			Name   string
			Config struct{ Labels map[string]string }
			State  struct {
				Running    bool
				Status     string
				ExitCode   int
				StartedAt  time.Time
				FinishedAt time.Time
				Health     *struct {
					Status string
					Log    []struct {
						Start    time.Time
						End      time.Time
						ExitCode int
					}
				}
			}
		}
		if err := d.getJSON(ctx, "/containers/"+url.PathEscape(l.ID)+"/json", nil, &in); err != nil {
			continue // removed meanwhile
		}
		c := soContainer{
			ID: l.ID, Name: strings.TrimPrefix(in.Name, "/"), Service: in.Config.Labels[composeServiceLabel],
			DependsOn: parseDependsOn(in.Config.Labels[composeDependsLabel]),
			Running:   in.State.Running, Exited: in.State.Status == "exited", ExitCode: in.State.ExitCode,
			StartedAt: in.State.StartedAt, FinishedAt: in.State.FinishedAt,
		}
		if h := in.State.Health; h != nil {
			c.Health = h.Status
			for _, l := range h.Log {
				if l.ExitCode == 0 && !l.Start.Before(c.StartedAt) {
					c.HealthyAt = l.End
					break
				}
			}
		}
		if c.Service != "" {
			out = append(out, c)
		}
	}
	return out, nil
}

func (d *SocketDocker) restartContainer(ctx context.Context, id string) error {
	return d.Action(ctx, id, wire.ActionRestart)
}
