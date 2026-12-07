package agent

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/prezmc/tainerhub/internal/wire"
)

// TestContainersPruneRealDocker prunes stopped containers on a real,
// throwaway Docker daemon (docker:dind), never on a machine's own Docker:
// it removes every old stopped standalone container there. It refuses to
// run when the daemon already has any container. Run it inside the dind
// container (see docs/features.md → Prune), e.g.:
//
//	TAINERHUB_REAL_DOCKER=1 TAINERHUB_THROWAWAY_DOCKER=1 ./agent.test -test.run ContainersPruneReal -test.v
func TestContainersPruneRealDocker(t *testing.T) {
	if os.Getenv("TAINERHUB_REAL_DOCKER") != "1" || os.Getenv("TAINERHUB_THROWAWAY_DOCKER") != "1" {
		t.Skip("set TAINERHUB_REAL_DOCKER=1 and TAINERHUB_THROWAWAY_DOCKER=1, in a throwaway dind only")
	}
	socket := os.Getenv("DOCKER_SOCKET")
	if socket == "" {
		socket = "/var/run/docker.sock"
	}
	docker := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("docker", args...)
		cmd.Env = append(os.Environ(), "DOCKER_HOST=unix://"+socket)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if existing := docker("ps", "-aq"); existing != "" {
		t.Fatalf("this daemon already has containers: not a throwaway one, refusing to prune\n%s", existing)
	}
	docker("pull", "-q", "busybox:1.36")

	docker("run", "--name", "radarr-old", "-v", "/data", "busybox:1.36", "true") // exited, anonymous volume
	docker("create", "--name", "gluetun-never", "busybox:1.36", "true")          // created, never started
	docker("run", "-d", "--name", "web-running", "busybox:1.36", "sleep", "600") // running
	docker("run", "--name", "media-sonarr-1", "--label", "com.docker.compose.project=media", "busybox:1.36", "true")
	docker("run", "--name", "tainerhub-old", "busybox:1.36", "true")
	vol := docker("inspect", "-f", "{{range .Mounts}}{{.Name}}{{end}}", "radarr-old")

	d := NewSocketDocker(socket)
	// Stopped "now": a 1-hour minimum keeps them all.
	pr, err := d.pruneStoppedContainers(t.Context(), time.Hour, time.Now())
	if err != nil || pr.Deleted != 0 {
		t.Fatalf("recent: %+v %v", pr, err)
	}
	// From a day ahead they're all old enough.
	pr, err = d.pruneStoppedContainers(t.Context(), time.Hour, time.Now().Add(24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	left := strings.Fields(docker("ps", "-a", "--format", "{{.Names}}"))
	got := strings.Join(sortedCopy(left), ",")
	if got != "media-sonarr-1,tainerhub-old,web-running" || pr.Deleted != 2 {
		t.Fatalf("left %s (deleted %d), want the stack's, TainerHub's and the running one", got, pr.Deleted)
	}
	if docker("volume", "ls", "-q", "--filter", "name="+vol) != vol {
		t.Fatalf("the removed container's volume %s went too", vol)
	}
	// Through Operate, as the hub sends it.
	if _, err := d.Operate(t.Context(), wire.Operation{Kind: wire.OpContainersPrune, Arg: "1"}); err != nil {
		t.Fatal(err)
	}
	docker("rm", "-f", "web-running", "media-sonarr-1", "tainerhub-old")
	docker("volume", "rm", vol)
}

func sortedCopy(in []string) []string {
	out := append([]string{}, in...)
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}
