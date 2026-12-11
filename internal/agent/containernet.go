package agent

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Per-container network throughput.
//
// The kernel counts every network namespace's bytes per interface, and
// /proc/<pid>/net/dev shows the namespace of process <pid>. With the host's
// /proc mounted read-only at /host/proc (the same mount host network figures
// use, see netstats.go), the agent reads a container's file through its main
// process's host PID. That costs one small file read per container per
// sample: nothing goes through Docker, and the container's traffic isn't
// touched.
//
// Without the mount there are no container figures, the same as for the host.
// Everything here fails quietly: a container without figures shows none.
//
// What is counted: the container's own interfaces, the same way as the host's
// (parseNetDev's rules): loopback and tunnels (a VPN container's tun0/wg0)
// are left out, so a VPN container counts the wrapped bytes on its eth0 once.
// A container on the host's network (network_mode: host) has no figures of
// its own. Containers that share one network namespace (network_mode:
// service:x) all see that namespace's totals; the UI says so (NetworkOf).

// containerProc is where the host's /proc is mounted.
const containerProc = "/host/proc"

// cnetRetry: after a failed PID lookup, how long before asking Docker again.
const cnetRetry = time.Minute

// cnetEntry is what the agent remembers about one container.
type cnetEntry struct {
	pid      int       // host PID of its main process; 0 = no figures
	failedAt time.Time // when looking it up last failed
	prev     netSample
	seen     time.Time
}

// pidInfo is what Docker says about a container's process and network.
type pidInfo struct {
	pid  int
	mode string // HostConfig.NetworkMode
}

type containerNet struct {
	proc   string
	lookup func(ctx context.Context, id string) (pidInfo, error)
	// selfID is the agent's own container's full ID, or "" (see pidIsContainer).
	selfID func() string
	now    func() time.Time

	mu sync.Mutex
	m  map[string]*cnetEntry
}

// newContainerNet returns nil when the host's /proc isn't mounted, so the
// agent never asks Docker for PIDs it can't use.
func newContainerNet(proc string, lookup func(context.Context, string) (pidInfo, error), selfID func() string) *containerNet {
	if lookup == nil {
		return nil
	}
	if _, err := os.Stat(filepath.Join(proc, "1", "net", "dev")); err != nil {
		return nil
	}
	return &containerNet{proc: proc, lookup: lookup, selfID: selfID, now: time.Now, m: map[string]*cnetEntry{}}
}

// Rates returns a container's bytes per second received and sent since its
// previous reading. ok is false on the first reading, and whenever there
// are no figures (see the top of the file).
func (c *containerNet) Rates(ctx context.Context, id string) (rx, tx int64, ok bool) {
	if c == nil || len(id) != 64 { // full IDs only: the PID check matches on it
		return 0, 0, false
	}
	now := c.now()
	c.mu.Lock()
	e := c.m[id]
	if e == nil {
		e = &cnetEntry{}
		c.m[id] = e
	}
	e.seen = now
	pid, failedAt := e.pid, e.failedAt
	c.mu.Unlock()

	// A restarted container keeps its ID but gets a new PID, and an old PID
	// can be reused by anything: check it still belongs to this container.
	if pid > 0 && !c.pidIsContainer(pid, id) {
		pid = 0
		failedAt = time.Time{}
	}
	if pid == 0 {
		if !failedAt.IsZero() && now.Sub(failedAt) < cnetRetry {
			return 0, 0, false
		}
		pid = c.find(ctx, id)
		c.mu.Lock()
		e.pid, e.prev = pid, netSample{}
		if pid == 0 {
			e.failedAt = now
		} else {
			e.failedAt = time.Time{}
		}
		c.mu.Unlock()
		if pid == 0 {
			return 0, 0, false
		}
	}
	b, err := os.ReadFile(filepath.Join(c.proc, strconv.Itoa(pid), "net", "dev"))
	if err != nil {
		c.mu.Lock()
		e.pid, e.prev = 0, netSample{}
		c.mu.Unlock()
		return 0, 0, false
	}
	ifs, _, parsed := parseNetDev(string(b))
	if !parsed {
		return 0, 0, false
	}
	cur := netSample{at: now, ifs: ifs, valid: true}
	c.mu.Lock()
	prev := e.prev
	e.prev = cur
	c.mu.Unlock()
	return netRates(prev, cur)
}

// find asks Docker for the container's PID. 0 when it has none of its own
// network to count: not running, on the host's network, or without one.
func (c *containerNet) find(ctx context.Context, id string) int {
	info, err := c.lookup(ctx, id)
	if err != nil || info.pid <= 0 {
		return 0
	}
	if info.mode == "host" || info.mode == "none" {
		return 0
	}
	if !c.pidIsContainer(info.pid, id) {
		return 0
	}
	return info.pid
}

// pidIsContainer reports whether host PID pid is in container id's cgroup.
// /proc/<pid>/cgroup names the container's ID in every layout Docker uses
// (system.slice/docker-<id>.scope, docker/<id>, and relative paths under a
// cgroup namespace).
//
// The one exception is the agent's own container: the file shows cgroups
// relative to the reader's cgroup namespace, and the agent's container's
// namespace is rooted at its own cgroup, so its own processes read "0::/".
// That is trusted only for the agent's own ID.
func (c *containerNet) pidIsContainer(pid int, id string) bool {
	b, err := os.ReadFile(filepath.Join(c.proc, strconv.Itoa(pid), "cgroup"))
	if err != nil {
		return false
	}
	if strings.Contains(string(b), id) {
		return true
	}
	return strings.TrimSpace(string(b)) == "0::/" && c.selfID != nil && c.selfID() == id
}

// Forget drops containers not asked about since before, so removed
// containers don't pile up.
func (c *containerNet) Forget(before time.Time) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, e := range c.m {
		if e.seen.Before(before) {
			delete(c.m, id)
		}
	}
}

// selfContainerID is the agent's own container's full ID, or "" when unsure.
func (d *SocketDocker) selfContainerID() string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if id := d.self(ctx).id; len(id) == 64 {
		return id
	}
	return ""
}

// containerPID is the lookup containerNet uses with a real Docker.
func (d *SocketDocker) containerPID(ctx context.Context, id string) (pidInfo, error) {
	var v struct {
		State struct {
			Pid int `json:"Pid"`
		} `json:"State"`
		HostConfig struct {
			NetworkMode string `json:"NetworkMode"`
		} `json:"HostConfig"`
	}
	if err := d.getJSON(ctx, "/containers/"+url.PathEscape(id)+"/json", nil, &v); err != nil {
		return pidInfo{}, err
	}
	return pidInfo{pid: v.State.Pid, mode: v.HostConfig.NetworkMode}, nil
}
