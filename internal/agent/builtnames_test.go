package agent

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prezmc/tainerhub/internal/wire"
)

const buildCompose = "services:\n  web:\n    build: .\n"

// A power user's stack that builds without naming its image gets a name in
// its own space, so it can't replace an image another stack runs (a stack
// called mongo with a service express would otherwise build mongo-express).
func TestPowerUserBuildsNamed(t *testing.T) {
	r, logs := fakeCompose(t)
	restrictedAgent(r)
	dir := filepath.Join(r.Dir, "app")
	ctx := context.Background()
	deploy := func(compose string, restricted bool) error {
		return r.Run(ctx, wire.StackCommand{Action: wire.StackDeploy, Name: "app", Compose: compose, Restricted: restricted, StackID: "s1"}, &bytes.Buffer{})
	}
	if err := deploy(buildCompose, true); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, builtFile))
	if err != nil || strings.TrimSpace(string(b)) != `{"services":{"web":{"image":"tainerhub.local/app/web"}}}` {
		t.Fatalf("%s = %q, %v", builtFile, b, err)
	}
	// The check and every later compose command read it.
	var checked, up, restart bool
	for _, c := range calls(t, logs) {
		withBuilt := strings.Contains(c, "--file "+filepath.Join(dir, builtFile))
		switch {
		case strings.Contains(c, "--no-env-resolution"):
			checked = withBuilt
		case strings.Contains(c, " up "):
			up = withBuilt
		}
	}
	if err := r.Run(ctx, wire.StackCommand{Action: wire.StackRestart, Name: "app"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	cs := calls(t, logs)
	restart = strings.Contains(cs[len(cs)-1], "--file "+filepath.Join(dir, builtFile))
	if !checked || !up || !restart {
		t.Fatalf("builtFile read by check %v, up %v, restart %v:\n%s", checked, up, restart, strings.Join(cs, "\n"))
	}

	// A refused deploy puts it back; one without builds takes it out.
	if err := deploy("INVALID", true); err == nil {
		t.Fatal("invalid compose deployed")
	}
	if !fileExists(filepath.Join(dir, builtFile)) {
		t.Fatal("a refused deploy lost the image names")
	}
	if err := deploy(goodCompose, true); err != nil {
		t.Fatal(err)
	}
	if fileExists(filepath.Join(dir, builtFile)) {
		t.Fatal("names kept for a stack that no longer builds")
	}
	// An admin's stack names its images itself.
	if err := deploy(buildCompose, false); err != nil {
		t.Fatal(err)
	}
	if fileExists(filepath.Join(dir, builtFile)) {
		t.Fatal("named an admin's built images")
	}
}

func TestWriteBuiltNames(t *testing.T) {
	dir := t.TempDir()
	resolved := `{"services":{
	  "Web.Front": {"build":{"context":"."}},
	  "named": {"build":{"context":"."},"image":"tainerhub.local/demo/x"},
	  "pulled": {"image":"nginx"},
	  "__": {"build":{"context":"."}}
	}}`
	if err := writeBuiltNames(dir, "demo", []byte(resolved)); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, builtFile))
	want := `{"services":{"Web.Front":{"image":"tainerhub.local/demo/web-front"},"__":{"image":"tainerhub.local/demo/service"}}}`
	if strings.TrimSpace(string(b)) != want {
		t.Fatalf("got %s\nwant %s", b, want)
	}
	// Every name it gives passes the restricted check.
	for _, img := range []string{"tainerhub.local/demo/web-front", "tainerhub.local/demo/service"} {
		js := `{"services":{"a":{"image":"` + img + `","build":{"context":"` + dir + `"}}}}`
		if p := wire.CheckRestricted([]byte(js), "demo", dir, wire.RestrictedOptions{}); len(p) != 0 {
			t.Errorf("%s refused: %v", img, p)
		}
	}
}

// A power user's build stack against a real Docker: compose builds the
// image under the TainerHub name (it never tries to pull it), runs it, and
// rebuilds it on a plain redeploy and on pull & redeploy. Opt-in, like
// TestStackRealDocker.
func TestBuiltNamesRealDocker(t *testing.T) {
	if os.Getenv("TAINERHUB_REAL_DOCKER") != "1" {
		t.Skip("set TAINERHUB_REAL_DOCKER=1 to run against a real Docker daemon")
	}
	bin := os.Getenv("TAINERHUB_COMPOSE_BIN")
	if bin == "" {
		if bin = realComposeBin(); bin == "" {
			t.Skip("docker compose not found")
		}
	}
	socket := os.Getenv("DOCKER_SOCKET")
	if socket == "" {
		socket = "/var/run/docker.sock"
	}
	tmp, err := os.MkdirTemp("", "th-built-")
	if err != nil {
		t.Fatal(err)
	}
	tmp, _ = filepath.EvalSymlinks(tmp)
	defer os.RemoveAll(tmp)
	r := &StackRunner{Dir: tmp + "/stacks", Bin: bin, Socket: socket, WorkDir: tmp + "/work"}
	restrictedAgent(r)
	d := NewSocketDocker(socket)
	r.Resources, r.Writable, r.ProjectVolumes = d.ResourceProject, d.WritableBinds, d.ProjectVolumes
	ctx := context.Background()
	const name = "tainerhub-builttest"
	image := wire.BuiltImagePrefix(name) + "web"
	defer func() {
		_ = r.Run(context.Background(), wire.StackCommand{Action: wire.StackRemove, Name: name, Volumes: true}, &bytes.Buffer{})
		if resp, err := d.do(context.Background(), "DELETE", "/images/"+image+"?force=1", nil); err == nil {
			resp.Body.Close()
		}
	}()
	files := []wire.StackFile{{Path: "Dockerfile", Content: []byte("FROM alpine:3\nCMD [\"sleep\", \"3600\"]\n")}}
	for _, pull := range []bool{false, false, true} {
		var out bytes.Buffer
		c := wire.StackCommand{Action: wire.StackDeploy, Name: name, Compose: buildCompose, Files: files, Restricted: true, StackID: "built-test", Pull: pull}
		if err := r.Run(ctx, c, &out); err != nil {
			t.Fatalf("deploy (pull %v): %v\n%s", pull, err, out.String())
		}
	}
	cs, err := d.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cs {
		if c.Project == name {
			if c.Image != image || c.State != "running" {
				t.Fatalf("container %s runs %s (%s), want %s running", c.Name, c.Image, c.State, image)
			}
			return
		}
	}
	t.Fatal("the stack's container isn't there")
}
