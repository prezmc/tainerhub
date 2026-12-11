package agent

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestContainerNetRealDocker measures real containers' traffic on a real,
// throwaway Docker daemon (docker:dind): run it inside the dind container,
// whose /proc is the one its containers' PIDs belong to, e.g.:
//
//	TAINERHUB_REAL_DOCKER=1 TAINERHUB_THROWAWAY_DOCKER=1 ./agent.test -test.run ContainerNetReal -test.v
//
// It only creates and removes containers and a network named th-cnet-*.
func TestContainerNetRealDocker(t *testing.T) {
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
	t.Cleanup(func() {
		for _, c := range []string{"th-cnet-srv", "th-cnet-cli", "th-cnet-side", "th-cnet-hostnet", "th-cnet-none"} {
			exec.Command("docker", "rm", "-f", c).Run()
		}
		exec.Command("docker", "network", "rm", "th-cnet").Run()
	})
	docker("pull", "-q", "busybox:1.36")
	docker("network", "create", "th-cnet")
	srv := docker("run", "-d", "--name", "th-cnet-srv", "--network", "th-cnet", "busybox:1.36", "sh", "-c",
		"mkdir /www && dd if=/dev/zero of=/www/f bs=1M count=4 2>/dev/null && httpd -f -p 80 -h /www")
	cli := docker("run", "-d", "--name", "th-cnet-cli", "--network", "th-cnet", "busybox:1.36", "sh", "-c",
		"sleep 1; while true; do wget -q -O /dev/null http://th-cnet-srv/f; done")
	side := docker("run", "-d", "--name", "th-cnet-side", "--network", "container:th-cnet-cli", "busybox:1.36", "sleep", "600")
	hostnet := docker("run", "-d", "--name", "th-cnet-hostnet", "--network", "host", "busybox:1.36", "sleep", "600")
	none := docker("run", "-d", "--name", "th-cnet-none", "--network", "none", "busybox:1.36", "sleep", "600")

	n := newContainerNet("/proc", NewSocketDocker(socket).containerPID, nil)
	if n == nil {
		t.Fatal("no containerNet: /proc/1/net/dev missing")
	}
	ids := map[string]string{"srv": srv, "cli": cli, "side": side, "hostnet": hostnet, "none": none}
	sample := func() map[string][2]int64 {
		got := map[string][2]int64{}
		for name, id := range ids {
			if rx, tx, ok := n.Rates(t.Context(), id); ok {
				got[name] = [2]int64{rx, tx}
			}
		}
		return got
	}
	time.Sleep(2 * time.Second)
	if first := sample(); len(first) != 0 {
		t.Fatalf("figures on the first reading: %v", first)
	}
	time.Sleep(3 * time.Second)
	got := sample()
	t.Logf("rates (rx, tx bytes/s): %v", got)
	const busy = 1_000_000 // the client downloads 4 MB over and over: far more than this
	if r := got["cli"]; r[0] < busy {
		t.Errorf("client received %d B/s, want over %d", r[0], busy)
	}
	if r := got["srv"]; r[1] < busy {
		t.Errorf("server sent %d B/s, want over %d", r[1], busy)
	}
	if r := got["side"]; r[0] < busy {
		t.Errorf("container in the client's network: %d B/s, want the network's totals", r[0])
	}
	for _, name := range []string{"hostnet", "none"} {
		if r, ok := got[name]; ok {
			t.Errorf("%s has figures %v, want none", name, r)
		}
	}

	// Restarted: a new PID; the first reading after starts afresh.
	docker("restart", "-t", "1", "th-cnet-cli")
	time.Sleep(2 * time.Second)
	if r, ok := sample()["cli"]; ok {
		t.Errorf("figures right after a restart: %v", r)
	}
	time.Sleep(3 * time.Second)
	if r := sample()["cli"]; r[0] < busy {
		t.Errorf("after restart the client received %d B/s, want over %d", r[0], busy)
	}

	// Stopped: no figures, and nothing breaks.
	docker("stop", "-t", "1", "th-cnet-srv")
	if r, ok := sample()["srv"]; ok {
		t.Errorf("stopped server has figures %v", r)
	}
}
