package agent

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

const netDevHeader = `Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
`

func netDevLine(name string, rx, tx int) string {
	return "  " + name + ": " + strconv.Itoa(rx) + " 10 0 0 0 0 0 0 " + strconv.Itoa(tx) + " 10 0 0 0 0 0 0\n"
}

func TestParseNetDevCountsOnlyPhysical(t *testing.T) {
	text := netDevHeader +
		netDevLine("lo", 999, 999) +
		netDevLine("eth0", 1000, 2000) +
		netDevLine("enp3s0", 10, 20) +
		netDevLine("docker0", 5, 5) +
		netDevLine("br-8a062f0e82e1", 5, 5) +
		netDevLine("veth4c5f6a4", 5, 5) +
		netDevLine("bond0", 5, 5) +
		netDevLine("vmbr0", 5, 5) +
		netDevLine("wg0", 5, 5) +
		netDevLine("tailscale0", 5, 5) +
		"eth1:300 1 0 0 0 0 0 0 400 1 0 0 0 0 0 0\n" // old kernels: no space after the colon
	ifs, docker, ok := parseNetDev(text)
	if !ok || !docker {
		t.Fatalf("ok %v, docker %v", ok, docker)
	}
	want := map[string]netCounters{"eth0": {1000, 2000}, "enp3s0": {10, 20}, "eth1": {300, 400}}
	if len(ifs) != len(want) {
		t.Fatalf("got %v, want %v", ifs, want)
	}
	for k, v := range want {
		if ifs[k] != v {
			t.Errorf("%s = %v, want %v", k, ifs[k], v)
		}
	}
}

func TestParseNetDevContainerNamespace(t *testing.T) {
	// What the agent sees in its own container: no Docker interfaces.
	_, docker, ok := parseNetDev(netDevHeader + netDevLine("lo", 0, 0) + netDevLine("eth0", 152, 42))
	if !ok || docker {
		t.Errorf("ok %v, docker %v; want ok and not the host's", ok, docker)
	}
	if _, _, ok := parseNetDev("garbage\n"); ok {
		t.Error("accepted garbage")
	}
}

func TestReadHostNet(t *testing.T) {
	dir := t.TempDir()
	mounted := filepath.Join(dir, "mounted")
	own := filepath.Join(dir, "own")
	// The agent's own namespace only: no figures.
	_ = os.WriteFile(own, []byte(netDevHeader+netDevLine("eth0", 1, 1)), 0o600)
	if _, ok := readHostNet(mounted, own); ok {
		t.Error("used the container's own interfaces")
	}
	// Host networking (or no container): its own file is the host's.
	_ = os.WriteFile(own, []byte(netDevHeader+netDevLine("eth0", 7, 8)+netDevLine("docker0", 1, 1)), 0o600)
	if ifs, ok := readHostNet(mounted, own); !ok || ifs["eth0"] != (netCounters{7, 8}) {
		t.Errorf("host network: %v %v", ifs, ok)
	}
	// The mounted host file wins.
	_ = os.WriteFile(mounted, []byte(netDevHeader+netDevLine("eno1", 50, 60)), 0o600)
	if ifs, ok := readHostNet(mounted, own); !ok || ifs["eno1"] != (netCounters{50, 60}) || len(ifs) != 1 {
		t.Errorf("mounted: %v %v", ifs, ok)
	}
}

func TestNetRates(t *testing.T) {
	t0 := time.Unix(1000, 0)
	s := func(at time.Time, ifs map[string]netCounters) netSample {
		return netSample{at: at, ifs: ifs, valid: true}
	}
	prev := s(t0, map[string]netCounters{"eth0": {1000, 500}, "eth1": {100, 100}})

	if _, _, ok := netRates(netSample{}, prev); ok {
		t.Error("rate from the first sample")
	}
	rx, tx, ok := netRates(prev, s(t0.Add(10*time.Second), map[string]netCounters{"eth0": {21000, 3500}, "eth1": {200, 200}}))
	if !ok || rx != 2010 || tx != 310 {
		t.Errorf("rx %d tx %d ok %v; want 2010 310", rx, tx, ok)
	}
	// eth1's counter went back (recreated): it adds nothing, eth0 still counts.
	// A new interface (wlan0) also adds nothing until the next sample.
	rx, tx, ok = netRates(prev, s(t0.Add(10*time.Second), map[string]netCounters{"eth0": {2000, 1500}, "eth1": {5, 5}, "wlan0": {1 << 40, 1 << 40}}))
	if !ok || rx != 100 || tx != 100 {
		t.Errorf("after a reset: rx %d tx %d ok %v; want 100 100", rx, tx, ok)
	}
	// Too soon after the previous sample: no rate rather than a noisy one.
	if _, _, ok := netRates(prev, s(t0.Add(100*time.Millisecond), prev.ifs)); ok {
		t.Error("rate over 100 ms")
	}
}

func TestHostSamplerNetwork(t *testing.T) {
	dir := t.TempDir()
	writeProc(t, dir, "cpu  100 0 100 700 100 0 0 0 0 0\n")
	dev := filepath.Join(dir, "hostnetdev")
	_ = os.WriteFile(dev, []byte(netDevHeader+netDevLine("eth0", 1000, 1000)), 0o600)
	h := &hostSampler{proc: dir, netDev: dev}
	first := h.Sample()
	if first.NetRx != nil || first.NoNet {
		t.Fatalf("first sample: rx %v, no net %v", first.NetRx, first.NoNet)
	}
	h.prevNet.at = h.prevNet.at.Add(-2 * time.Second) // as if taken 2 s ago
	_ = os.WriteFile(dev, []byte(netDevHeader+netDevLine("eth0", 3000, 1400)), 0o600)
	second := h.Sample()
	if second.NetRx == nil || second.NetTx == nil {
		t.Fatal("no rates on the second sample")
	}
	// ~2 s apart: about 1000 B/s in and 200 B/s out.
	if *second.NetRx < 900 || *second.NetRx > 1000 || *second.NetTx < 180 || *second.NetTx > 200 {
		t.Errorf("rx %d tx %d", *second.NetRx, *second.NetTx)
	}

	none := &hostSampler{proc: dir, netDev: filepath.Join(dir, "missing")}
	if s := none.Sample(); !s.NoNet || s.NetRx != nil {
		t.Errorf("without the mount: no net %v rx %v", s.NoNet, s.NetRx)
	}
}
