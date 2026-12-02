package agent

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prezmc/tainerhub/internal/wire"
)

func TestMarkSolo(t *testing.T) {
	cs := []wire.Container{
		{Name: "plain"},
		{Name: "radarr", Project: "radarr"},
		{Name: "vpn", Project: "media"},
		{Name: "sonarr", Project: "media"},
	}
	markSolo(cs)
	got := map[string]bool{}
	for _, c := range cs {
		got[c.Name] = c.Solo
	}
	if got["plain"] || !got["radarr"] || got["vpn"] || got["sonarr"] {
		t.Fatalf("solo %v; want only radarr", got)
	}
	// Automatic updates on their own: anything but a managed stack's containers.
	if !wire.AutoUpdatesAlone(cs[0], true) || !wire.AutoUpdatesAlone(cs[1], false) || wire.AutoUpdatesAlone(cs[1], true) || !wire.AutoUpdatesAlone(cs[2], false) {
		t.Fatal("AutoUpdatesAlone: want all but a managed project's")
	}
}

// The containers in a replaced container's network are recreated to run
// in the new one's: by ID when they named the old one by ID (compose's
// service:<x>), by name when they named it.
func TestRejoinFollowsNewContainer(t *testing.T) {
	dir, err := os.MkdirTemp("", "rj")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	var calls []string
	var mode string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /containers/json", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"Id":"aaaaaaaaaaaaaaaa","Names":["/vpn"],"State":"running","HostConfig":{"NetworkMode":"bridge"}},
			{"Id":"s1","Names":["/sonarr"],"State":"running","HostConfig":{"NetworkMode":"container:aaaaaaaaaaaaaaaa"}},
			{"Id":"r1","Names":["/radarr"],"State":"exited","HostConfig":{"NetworkMode":"container:vpn"}},
			{"Id":"o1","Names":["/other"],"State":"running","HostConfig":{"NetworkMode":"bridge"}}]`))
	})
	mux.HandleFunc("GET /containers/s1/json", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"Id":"s1","Name":"/sonarr","Image":"sha256:s","State":{"Running":true},"Config":{"Image":"sonarr:4","Hostname":"aaaaaaaaaaaa","Env":["A=1"]},"HostConfig":{"NetworkMode":"container:aaaaaaaaaaaaaaaa","Binds":["/x:/y"]}}`))
	})
	mux.HandleFunc("GET /images/", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	mux.HandleFunc("POST /containers/", func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.URL.Path+"?"+r.URL.RawQuery)
		if r.URL.Path == "/containers/create" {
			var body struct {
				Hostname   string
				HostConfig struct {
					NetworkMode string
					Binds       []string
				}
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.Hostname != "" || len(body.HostConfig.Binds) != 1 {
				t.Errorf("create body: %+v", body)
			}
			mode = body.HostConfig.NetworkMode
			w.Write([]byte(`{"Id":"s2"}`))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("DELETE /containers/", func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, "DELETE "+r.URL.Path)
		w.WriteHeader(http.StatusNoContent)
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })

	d := NewSocketDocker(sock)
	deps, err := d.networkDependents(context.Background(), "aaaaaaaaaaaaaaaa", "vpn")
	if err != nil || len(deps) != 2 || deps[0].Name != "radarr" || deps[0].Running || deps[0].Target != "vpn" || deps[1].Name != "sonarr" || !deps[1].Running {
		t.Fatalf("dependents: %+v %v", deps, err)
	}
	if err := d.rejoin(context.Background(), deps[1], "bbbbbbbbbbbbbbbb", "vpn"); err != nil {
		t.Fatal(err)
	}
	if mode != "container:bbbbbbbbbbbbbbbb" {
		t.Fatalf("network mode %q, want the new container's ID", mode)
	}
	want := []string{"/containers/s1/stop", "/containers/s1/rename", "/containers/create", "/containers/s2/start", "DELETE /containers/s1"}
	if len(calls) != len(want) {
		t.Fatalf("calls %v", calls)
	}
	for i, c := range calls {
		if !strings.HasPrefix(c, want[i]) {
			t.Fatalf("call %d: %s, want %s (all: %v)", i, c, want[i], calls)
		}
	}
}

// TestRecreateSoloComposeRealDocker: the only container of a compose
// project started by hand updates on its own, and compose still treats it
// as the service's container afterwards (`up -d` leaves it alone). Needs a
// registry at localhost:5001, like TestRecreateRealDocker.
//
//	TAINERHUB_REAL_REGISTRY=1 go test ./internal/agent -run SoloComposeReal -v
func TestRecreateSoloComposeRealDocker(t *testing.T) {
	if os.Getenv("TAINERHUB_REAL_REGISTRY") != "1" {
		t.Skip("set TAINERHUB_REAL_REGISTRY=1 (and run a registry on localhost:5001)")
	}
	socket := os.Getenv("DOCKER_SOCKET")
	if socket == "" {
		socket = "/var/run/docker.sock"
	}
	const img, project = "localhost:5001/thsolo:latest", "thsolo"
	dir := t.TempDir()
	compose := filepath.Join(dir, "compose.yml")
	if err := os.WriteFile(compose, []byte("services:\n  app:\n    image: "+img+"\n    command: [\"sleep\", \"3600\"]\n    environment: [MINE=kept]\n"), 0o600); err != nil {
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
	build := func(v string) {
		cmd := exec.Command("docker", "build", "-q", "-t", img, "-")
		cmd.Stdin = strings.NewReader("FROM alpine:3\nRUN echo " + v + " > /version\n")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v %s", v, err, out)
		}
		run("push", "-q", img)
	}
	cleanup := func() {
		_ = exec.Command("docker", "compose", "-p", project, "-f", compose, "down").Run()
		_ = exec.Command("docker", "rmi", img, "thsolo-v1:keep").Run()
	}
	cleanup()
	defer cleanup()
	build("v1")
	run("compose", "-p", project, "-f", compose, "up", "-d")
	name := run("ps", "-q", "--filter", "label=com.docker.compose.project="+project)
	run("tag", img, "thsolo-v1:keep")
	build("v2")
	run("tag", "thsolo-v1:keep", img) // the registry has v2, this host's tag still v1

	d := NewSocketDocker(socket)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cs, err := d.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cs {
		if c.Project == project && !c.Solo {
			t.Fatalf("%s should be solo", c.Name)
		}
	}
	res, err := d.recreate(ctx, name, nil)
	if err != nil || res.Status != "updated" {
		t.Fatalf("recreate: %+v %v", res, err)
	}
	after := run("ps", "-q", "--no-trunc", "--filter", "label=com.docker.compose.project="+project)
	if v := run("exec", after[:12], "cat", "/version"); v != "v2" {
		t.Fatalf("runs %s, want v2", v)
	}
	if env := run("inspect", "-f", "{{json .Config.Env}}", after); !strings.Contains(env, "MINE=kept") {
		t.Fatalf("env lost: %s", env)
	}
	run("compose", "-p", project, "-f", compose, "up", "-d")
	if again := run("ps", "-q", "--no-trunc", "--filter", "label=com.docker.compose.project="+project); again != after {
		t.Fatalf("compose up replaced the updated container (%s → %s)", after[:12], again[:12])
	}
}

// TestRecreateServiceOfSeveralRealDocker: one service of a compose project
// with several containers updates on its own. Its sibling stays as it is,
// the sidecar in its network (network_mode: service:app) is recreated to
// join the new container and keeps running, and `docker compose up -d`
// afterwards keeps the new image. Needs a registry at localhost:5001.
//
//	TAINERHUB_REAL_REGISTRY=1 go test ./internal/agent -run ServiceOfSeveralReal -v
func TestRecreateServiceOfSeveralRealDocker(t *testing.T) {
	if os.Getenv("TAINERHUB_REAL_REGISTRY") != "1" {
		t.Skip("set TAINERHUB_REAL_REGISTRY=1 (and run a registry on localhost:5001)")
	}
	socket := os.Getenv("DOCKER_SOCKET")
	if socket == "" {
		socket = "/var/run/docker.sock"
	}
	const img, project = "localhost:5001/thmulti:latest", "thmulti"
	dir := t.TempDir()
	compose := filepath.Join(dir, "compose.yml")
	if err := os.WriteFile(compose, []byte(`services:
  app:
    image: `+img+`
    command: ["sleep", "3600"]
  sidecar:
    image: `+img+`
    command: ["sleep", "3600"]
    network_mode: "service:app"
    depends_on: [app]
  other:
    image: alpine:3
    command: ["sleep", "3600"]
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
	build := func(v string) {
		cmd := exec.Command("docker", "build", "-q", "-t", img, "-")
		cmd.Stdin = strings.NewReader("FROM alpine:3\nRUN echo " + v + " > /version\n")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v %s", v, err, out)
		}
		run("push", "-q", img)
	}
	idOf := func(svc string) string {
		return run("ps", "-aq", "--no-trunc", "--filter", "label=com.docker.compose.project="+project, "--filter", "label=com.docker.compose.service="+svc)
	}
	cleanup := func() {
		_ = exec.Command("docker", "compose", "-p", project, "-f", compose, "down").Run()
		_ = exec.Command("docker", "rmi", img, "thmulti-v1:keep").Run()
	}
	cleanup()
	defer cleanup()
	build("v1")
	run("compose", "-p", project, "-f", compose, "up", "-d")
	app, sidecar, other := idOf("app"), idOf("sidecar"), idOf("other")
	run("tag", img, "thmulti-v1:keep")
	build("v2")
	run("tag", "thmulti-v1:keep", img) // the registry has v2, this host's tag still v1

	d := NewSocketDocker(socket)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	res, err := d.recreate(ctx, app, nil)
	if err != nil || res.Status != "updated" {
		t.Fatalf("recreate: %+v %v", res, err)
	}
	if len(res.Rejoined) != 1 || res.Rejoined[0] != project+"-sidecar-1" || len(res.Warnings) != 0 {
		t.Fatalf("rejoined %v, warnings %v", res.Rejoined, res.Warnings)
	}
	newApp, newSidecar := idOf("app"), idOf("sidecar")
	if newApp == app || newSidecar == sidecar || idOf("other") != other {
		t.Fatalf("app %s→%s, sidecar %s→%s, other %s→%s", app[:12], newApp[:12], sidecar[:12], newSidecar[:12], other[:12], idOf("other"))
	}
	if v := run("exec", newApp[:12], "cat", "/version"); v != "v2" {
		t.Fatalf("app runs %s, want v2", v)
	}
	if mode := run("inspect", "-f", "{{.HostConfig.NetworkMode}} {{.State.Running}}", newSidecar); mode != "container:"+newApp+" true" {
		t.Fatalf("sidecar: %s, want it running in the new app's network", mode)
	}
	// Same network namespace: the sidecar sees the app's interfaces.
	if a, b := run("exec", newApp[:12], "cat", "/sys/class/net/eth0/address"), run("exec", newSidecar[:12], "cat", "/sys/class/net/eth0/address"); a != b {
		t.Fatalf("app eth0 %s, sidecar eth0 %s", a, b)
	}
	if left := run("ps", "-aq", "--filter", "name=tainerhub-old"); left != "" {
		t.Fatalf("old containers left behind: %s", left)
	}
	// compose up leaves the updated app (and the sibling) alone: nothing
	// goes back to the old image. It does recreate the sidecar once, as it
	// would after any change to app: compose hashes service:app as the
	// app container's ID, which changed. The sidecar stays in app's network.
	up := run("compose", "-p", project, "-f", compose, "up", "-d")
	if idOf("app") != newApp || idOf("other") != other {
		t.Fatalf("compose up replaced the app or its sibling after the update:\n%s", up)
	}
	if v := run("exec", newApp[:12], "cat", "/version"); v != "v2" {
		t.Fatalf("after compose up the app runs %s, want v2", v)
	}
	if mode := run("inspect", "-f", "{{.HostConfig.NetworkMode}} {{.State.Running}}", idOf("sidecar")); mode != "container:"+newApp+" true" {
		t.Fatalf("sidecar after compose up: %s", mode)
	}
}
