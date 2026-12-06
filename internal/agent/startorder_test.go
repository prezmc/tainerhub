package agent

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParseDependsOn(t *testing.T) {
	got := parseDependsOn("vpn:service_healthy:false, db:service_started:true,migrate:service_completed_successfully:false")
	want := []soDep{{"vpn", "service_healthy"}, {"db", "service_started"}, {"migrate", "service_completed_successfully"}}
	if !slices.Equal(got, want) || parseDependsOn("") != nil {
		t.Fatalf("%+v", got)
	}
	o := startOrder([]soContainer{
		{Service: "radarr", DependsOn: []soDep{{"vpn", ""}}},
		{Service: "app", DependsOn: []soDep{{"radarr", ""}, {"db", ""}}},
		{Service: "vpn"}, {Service: "db"},
	})
	at := func(s string) int { return slices.Index(o, s) }
	if len(o) != 4 || at("vpn") > at("radarr") || at("radarr") > at("app") || at("db") > at("app") {
		t.Fatalf("order %v", o)
	}
}

// fakeSO plays Docker: containers become ready over time, and restarting
// one gives it a new start time.
type fakeSO struct {
	now       time.Time
	cs        []soContainer
	restarted []string
	tick      func(f *fakeSO) // runs on every look
}

func (f *fakeSO) projectContainers(context.Context, string) ([]soContainer, error) {
	if f.tick != nil {
		f.tick(f)
	}
	return slices.Clone(f.cs), nil
}

func (f *fakeSO) restartContainer(_ context.Context, id string) error {
	for i := range f.cs {
		if f.cs[i].ID == id {
			f.cs[i].StartedAt = f.now
			f.restarted = append(f.restarted, f.cs[i].Service)
		}
	}
	return nil
}

func TestOrderStack(t *testing.T) {
	boot := time.Date(2026, 1, 1, 8, 0, 0, 0, time.UTC)
	f := &fakeSO{now: boot.Add(5 * time.Second)}
	f.cs = []soContainer{
		{ID: "1", Service: "vpn", Running: true, StartedAt: boot.Add(2 * time.Second), Health: "starting"},
		{ID: "2", Service: "radarr", Running: true, StartedAt: boot, DependsOn: []soDep{{"vpn", "service_healthy"}}},
		{ID: "3", Service: "web", Running: true, StartedAt: boot.Add(-48 * time.Hour), DependsOn: []soDep{{"vpn", "service_started"}}}, // up since before this boot
		{ID: "4", Service: "late", Running: true, StartedAt: boot.Add(time.Minute), DependsOn: []soDep{{"vpn", "service_started"}}},    // already after vpn
	}
	looks := 0
	f.tick = func(f *fakeSO) {
		looks++
		if looks == 3 { // vpn turns healthy at 8:00:30
			f.cs[0].Health, f.cs[0].HealthyAt = "healthy", boot.Add(30*time.Second)
		}
	}
	sleep := func(context.Context) bool { f.now = f.now.Add(3 * time.Second); return true }
	res := orderStack(context.Background(), f, "media", boot.Add(-StartOrderWindow), time.Minute, func() time.Time { return f.now }, sleep)
	if !slices.Equal(res.Restarted, []string{"radarr"}) || len(res.Problems) != 0 || !slices.Equal(f.restarted, []string{"radarr"}) {
		t.Fatalf("%+v %v", res, f.restarted)
	}

	// A dependency that never gets healthy: say so, restart nothing.
	f = &fakeSO{now: boot}
	f.cs = []soContainer{
		{ID: "1", Service: "vpn", Running: true, StartedAt: boot, Health: "unhealthy"},
		{ID: "2", Service: "radarr", Running: true, StartedAt: boot, DependsOn: []soDep{{"vpn", "service_healthy"}}},
	}
	res = orderStack(context.Background(), f, "media", boot.Add(-StartOrderWindow), time.Minute, func() time.Time { return f.now }, sleep)
	if len(res.Restarted) != 0 || !slices.Equal(res.Problems, []string{"radarr: vpn wasn't healthy after 1m0s"}) {
		t.Fatalf("%+v", res)
	}

	// A one-off job that failed: no waiting.
	f = &fakeSO{now: boot}
	f.cs = []soContainer{
		{ID: "1", Service: "migrate", Exited: true, ExitCode: 2, StartedAt: boot},
		{ID: "2", Service: "app", Running: true, StartedAt: boot, DependsOn: []soDep{{"migrate", "service_completed_successfully"}}},
	}
	res = orderStack(context.Background(), f, "app", boot.Add(-StartOrderWindow), time.Minute, func() time.Time { return f.now }, func(context.Context) bool { t.Fatal("waited"); return false })
	if !slices.Equal(res.Problems, []string{"app: migrate exited with code 2"}) {
		t.Fatalf("%+v", res)
	}
}

// After Docker starts a stack's containers out of order, the dependent is
// restarted once its dependency is healthy.
func TestStartOrderRealDocker(t *testing.T) {
	if os.Getenv("TAINERHUB_REAL_REGISTRY") != "1" {
		t.Skip("set TAINERHUB_REAL_REGISTRY=1")
	}
	socket := os.Getenv("DOCKER_SOCKET")
	if socket == "" {
		socket = "/var/run/docker.sock"
	}
	const project = "thorder"
	dir := t.TempDir()
	compose := filepath.Join(dir, "compose.yaml")
	if err := os.WriteFile(compose, []byte(`services:
  vpn:
    image: alpine:3
    command: ["sh", "-c", "sleep 4; touch /tmp/up; sleep 3600"]
    healthcheck:
      test: ["CMD", "test", "-f", "/tmp/up"]
      interval: 1s
      start_period: 30s
  app:
    image: alpine:3
    command: ["sleep", "3600"]
    depends_on:
      vpn:
        condition: service_healthy
`), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("docker", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("docker %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	down := func() { _ = exec.Command("docker", "compose", "-p", project, "-f", compose, "down", "-t", "0").Run() }
	down()
	defer down()
	run("compose", "-p", project, "-f", compose, "up", "-d", "--wait")
	// Like a reboot: the app comes back first, then its VPN, not yet healthy.
	since := time.Now().Add(-time.Second)
	run("compose", "-p", project, "-f", compose, "stop", "-t", "0")
	app := run("ps", "-aq", "--filter", "label=com.docker.compose.project="+project, "--filter", "label=com.docker.compose.service=app")
	vpn := run("ps", "-aq", "--filter", "label=com.docker.compose.project="+project, "--filter", "label=com.docker.compose.service=vpn")
	run("start", app)
	run("start", vpn)
	d := NewSocketDocker(socket)
	sleep := func(ctx context.Context) bool { time.Sleep(time.Second); return true }
	res := orderStack(context.Background(), d, project, since, time.Minute, time.Now, sleep)
	if !slices.Equal(res.Restarted, []string{"app"}) || len(res.Problems) != 0 {
		t.Fatalf("%+v", res)
	}
	// The VPN only turns healthy 4 seconds after it starts.
	a, _ := time.Parse(time.RFC3339Nano, run("inspect", "-f", "{{.State.StartedAt}}", app))
	v, _ := time.Parse(time.RFC3339Nano, run("inspect", "-f", "{{.State.StartedAt}}", vpn))
	if v.IsZero() || a.Before(v.Add(4*time.Second)) {
		t.Fatalf("app started %s, vpn %s", a, v)
	}
	// Run again: everything is in order now, nothing to do.
	if res := orderStack(context.Background(), d, project, since, time.Minute, time.Now, sleep); len(res.Restarted)+len(res.Problems) != 0 {
		t.Fatalf("second run: %+v", res)
	}
}
