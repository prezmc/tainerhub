package agent

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prezmc/tainerhub/internal/wire"
)

// helperFrom is SocketDocker with a fixed helper image: outside a
// container the agent can't find its own image.
type helperFrom struct {
	*SocketDocker
	image string
}

func (h helperFrom) HelperImage(context.Context) (string, error) { return h.image, nil }

// TestStackRenameRealDocker renames a real stack whose named volume holds
// data: the data must be there under the new name, the old volume kept,
// and compose must take the copy as the stack's own (no "recreate" prompt,
// no warning about another project's volume). Opt-in like TestStackRealDocker.
func TestStackRenameRealDocker(t *testing.T) {
	if os.Getenv("TAINERHUB_REAL_DOCKER") != "1" {
		t.Skip("set TAINERHUB_REAL_DOCKER=1 to run against a real Docker daemon")
	}
	bin := os.Getenv("TAINERHUB_COMPOSE_BIN")
	if bin == "" {
		var err error
		if bin, err = exec.LookPath("docker-compose"); err != nil {
			t.Skip("docker-compose not found")
		}
	}
	socket := os.Getenv("DOCKER_SOCKET")
	if socket == "" {
		socket = "/var/run/docker.sock"
	}
	tmp, err := os.MkdirTemp("", "th-rename-")
	if err != nil {
		t.Fatal(err)
	}
	tmp, _ = filepath.EvalSymlinks(tmp)
	defer os.RemoveAll(tmp)
	d := NewSocketDocker(socket)
	r := &StackRunner{Dir: tmp + "/stacks", Bin: bin, Socket: socket, WorkDir: tmp + "/work",
		Transfer: helperFrom{d, "alpine:3"}, Containers: d.List, ProjectVolumes: d.ProjectVolumes, Images: d}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	const from, to = "th-demo-web", "th-demo-site"
	compose := `services:
  app:
    image: alpine:3
    command: ["sh", "-c", "[ -f /data/hello ] || echo first-run > /data/hello; echo started >> /data/log; sleep 3600"]
    volumes:
      - data:/data
      - ./conf:/conf
volumes:
  data: {}
`
	run := func(c wire.StackCommand) string {
		t.Helper()
		var out bytes.Buffer
		if err := r.Run(ctx, c, &out); err != nil {
			t.Fatalf("%s: %v\n%s", c.Action, err, out.String())
		}
		return out.String()
	}
	defer func() {
		for _, n := range []string{from, to} {
			_ = r.Run(context.Background(), wire.StackCommand{Action: wire.StackRemove, Name: n, Volumes: true}, &bytes.Buffer{})
		}
		_ = d.RemoveVolume(context.Background(), from+"_data")
	}()

	run(wire.StackCommand{Action: wire.StackDeploy, Name: from, Compose: compose, StackID: "st-demo"})
	if err := os.WriteFile(filepath.Join(r.Dir, from, "conf", "app.ini"), []byte("x=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	read := func(project, file string) string {
		t.Helper()
		var s string
		for i := 0; i < 50; i++ {
			b, _ := exec.Command("docker", "exec", project+"-app-1", "cat", file).Output()
			if s = string(b); s != "" {
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
		return s
	}
	if s := read(from, "/data/hello"); s != "first-run\n" {
		t.Fatalf("before: %q", s)
	}
	// Mark the data, so a fresh volume can't pass for the old one.
	if err := exec.Command("docker", "exec", from+"-app-1", "sh", "-c", "echo kept > /data/marker && chown 1234:5678 /data/marker").Run(); err != nil {
		t.Fatal(err)
	}

	out := run(wire.StackCommand{Action: wire.StackRename, Name: from, NewName: to, StackID: "st-demo"})
	t.Log(out)
	for _, bad := range []string{"already exists but was", "doesn't match configuration", "Recreate"} {
		if strings.Contains(out, bad) {
			t.Fatalf("compose complained (%q):\n%s", bad, out)
		}
	}
	if s := read(to, "/data/marker"); s != "kept\n" {
		t.Fatalf("data under the new name: %q", s)
	}
	if s := read(to, "/conf/app.ini"); s != "x=1\n" {
		t.Fatalf("folder data under the new name: %q", s)
	}
	if b, _ := exec.Command("docker", "exec", to+"-app-1", "stat", "-c", "%u:%g", "/data/marker").Output(); strings.TrimSpace(string(b)) != "1234:5678" {
		t.Fatalf("owner = %q", b)
	}
	if s := read(to, "/data/log"); strings.Count(s, "started") != 2 {
		t.Fatalf("log = %q (want the old run's line and the new one)", s)
	}
	cs, _ := d.List(ctx)
	for _, c := range cs {
		if c.Project == from {
			t.Fatalf("old container left: %s", c.Name)
		}
	}
	if _, ok, _ := d.VolumeInfo(ctx, from+"_data"); !ok {
		t.Fatal("the old volume (the backup) is gone")
	}
	if b, _ := exec.Command("docker", "network", "ls", "-q", "--filter", "name=^"+from+"_default$").Output(); strings.TrimSpace(string(b)) != "" {
		t.Fatal("the old network is still there")
	}
	// Later commands under the new name work as usual.
	run(wire.StackCommand{Action: wire.StackRestart, Name: to})
	if s := read(to, "/data/marker"); s != "kept\n" {
		t.Fatalf("after restart: %q", s)
	}
}
