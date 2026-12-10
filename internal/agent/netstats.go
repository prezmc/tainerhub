package agent

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// Host network throughput, from the kernel's per-interface byte counters
// in /proc/net/dev.
//
// /proc/net/dev describes the network namespace of whoever reads it, and the
// agent's container has its own: reading its own file would only show the
// agent's traffic. So the agent can be given the host's /proc read-only,
// and reads /proc/1/net/dev there (PID 1 on the host is in the host's
// namespace):
//
//	/proc:/host/proc:ro
//
// Binding just the one file (/proc/1/net/dev:/host/proc/net/dev:ro) is
// still read where it was set up, but current runc refuses that bind on
// most Linux servers, and the agent then never starts. Without either the
// agent's own /proc/net/dev is used only when it is plainly the host's:
// when it lists Docker's own interfaces (an agent run outside a container,
// or with network_mode: host). Otherwise there are no network figures.

// hostNetDevs are where the agent finds the host's /proc/1/net/dev: in the
// host's /proc mounted at /host/proc, or the file bound on its own (older
// TainerHub added that).
var hostNetDevs = []string{"/host/proc/1/net/dev", "/host/proc/net/dev"}

// hostNetDev is the first of hostNetDevs that's there.
func hostNetDev() string {
	for _, p := range hostNetDevs {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return hostNetDevs[0]
}

// netCounters is one interface's total bytes received and sent.
type netCounters struct{ rx, tx uint64 }

// netSample is the counters of the interfaces counted, and when they were read.
type netSample struct {
	at    time.Time
	ifs   map[string]netCounters
	valid bool
}

// skipIface says whether an interface is left out of the host's figures,
// so each byte that crosses the wire counts once:
//   - lo: traffic that never leaves the host.
//   - Container and VM ends (veth, tap, vnet), and Docker's, libvirt's and
//     Kubernetes CNI bridges: container traffic to the outside also crosses
//     the physical interface, and traffic between containers never leaves.
//   - Bridge and bond masters (br*, vmbr*, bond*, team*): their member
//     interfaces carry the same bytes and are counted instead.
//   - Tunnels and VPNs (wg, tailscale, ZeroTier, tun, gre, vxlan, ...):
//     their traffic is carried, wrapped, by a physical interface.
func skipIface(name string) bool {
	if name == "lo" {
		return true
	}
	for _, p := range []string{
		"veth", "docker", "br", "vmbr", "virbr", "bond", "team", "vnet", "tap", "tun", "wg", "tailscale", "zt",
		"cni", "flannel", "cali", "cilium", "kube-", "weave", "vxlan", "genev", "dummy", "teql", "gre", "erspan",
		"ip_vti", "ip6_vti", "ip6tnl", "ip6gre", "sit", "ifb", "nlmon",
	} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// parseNetDev reads /proc/net/dev's text: the byte counters of every
// interface counted (see skipIface), and whether Docker's own interfaces
// (docker0, a compose network's br-…, a container's veth…) are in it, which
// shows the file is the host's namespace.
func parseNetDev(text string) (ifs map[string]netCounters, dockerSeen bool, ok bool) {
	ifs = map[string]netCounters{}
	for _, line := range strings.Split(text, "\n") {
		name, rest, found := strings.Cut(line, ":")
		if !found {
			continue // the two header lines
		}
		name = strings.TrimSpace(name)
		f := strings.Fields(rest)
		if name == "" || len(f) < 9 {
			continue
		}
		ok = true
		if name == "docker0" || strings.HasPrefix(name, "br-") || strings.HasPrefix(name, "veth") {
			dockerSeen = true
		}
		if skipIface(name) {
			continue
		}
		rx, err1 := strconv.ParseUint(f[0], 10, 64)
		tx, err2 := strconv.ParseUint(f[8], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		ifs[name] = netCounters{rx, tx}
	}
	return ifs, dockerSeen, ok
}

// readHostNet returns the host's interface counters, or ok false when the
// agent can't see the host's network (see the comment at the top).
func readHostNet(mounted, own string) (map[string]netCounters, bool) {
	if b, err := os.ReadFile(mounted); err == nil {
		if ifs, _, ok := parseNetDev(string(b)); ok {
			return ifs, true
		}
	}
	if b, err := os.ReadFile(own); err == nil {
		if ifs, docker, ok := parseNetDev(string(b)); ok && docker {
			return ifs, true
		}
	}
	return nil, false
}

// netRates turns two readings into bytes per second received and sent.
// Each interface adds what it moved since the previous reading; one that
// is new, or whose counter went back (the interface was recreated, or a
// 32-bit counter wrapped), adds nothing this time instead of a bogus spike.
func netRates(prev, cur netSample) (rx, tx int64, ok bool) {
	if !prev.valid || !cur.valid {
		return 0, 0, false
	}
	secs := cur.at.Sub(prev.at).Seconds()
	if secs < 0.5 {
		return 0, 0, false
	}
	var drx, dtx uint64
	for name, c := range cur.ifs {
		p, seen := prev.ifs[name]
		if !seen {
			continue
		}
		if c.rx >= p.rx {
			drx += c.rx - p.rx
		}
		if c.tx >= p.tx {
			dtx += c.tx - p.tx
		}
	}
	return int64(float64(drx)/secs + 0.5), int64(float64(dtx)/secs + 0.5), true
}
