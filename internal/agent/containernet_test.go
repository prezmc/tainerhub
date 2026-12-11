package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	cnetA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	cnetB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	// cnetSelf is the agent's own container in these tests.
	cnetSelf = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
)

// fakeProc is a host /proc with a PID 1 and processes added by tests.
type fakeProc struct {
	t   *testing.T
	dir string
}

func newFakeProc(t *testing.T) *fakeProc {
	p := &fakeProc{t, t.TempDir()}
	p.proc(1, "0::/init.scope\n", netDevHeader+netDevLine("eth0", 1, 1))
	return p
}

// proc writes /proc/<pid>/cgroup and /proc/<pid>/net/dev.
func (p *fakeProc) proc(pid int, cgroup, netDev string) {
	d := filepath.Join(p.dir, strconv.Itoa(pid))
	if err := os.MkdirAll(filepath.Join(d, "net"), 0o755); err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "cgroup"), []byte(cgroup), 0o644); err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "net", "dev"), []byte(netDev), 0o644); err != nil {
		p.t.Fatal(err)
	}
}

func (p *fakeProc) gone(pid int) { os.RemoveAll(filepath.Join(p.dir, strconv.Itoa(pid))) }

// container writes a process of container id with these eth0 counters, plus
// loopback and a VPN tunnel that mustn't count.
func (p *fakeProc) container(pid int, id string, rx, tx int) {
	p.proc(pid, "0::/system.slice/docker-"+id+".scope\n",
		netDevHeader+netDevLine("lo", 5000, 5000)+netDevLine("eth0", rx, tx)+netDevLine("tun0", 7000, 7000))
}

// fakeLookup answers like Docker's inspect and counts the calls.
type fakeLookup struct {
	mu    sync.Mutex
	info  map[string]pidInfo
	err   error
	calls atomic.Int32
}

func (f *fakeLookup) set(id string, i pidInfo) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.info == nil {
		f.info = map[string]pidInfo{}
	}
	f.info[id] = i
}

func (f *fakeLookup) lookup(_ context.Context, id string) (pidInfo, error) {
	f.calls.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return pidInfo{}, f.err
	}
	i, ok := f.info[id]
	if !ok {
		return pidInfo{}, errors.New("no such container")
	}
	return i, nil
}

// testClock moves only when told to.
type testClock struct{ t time.Time }

func (c *testClock) now() time.Time      { return c.t }
func (c *testClock) add(d time.Duration) { c.t = c.t.Add(d) }
func newClock() *testClock               { return &testClock{time.Unix(1_700_000_000, 0)} }
func cnetFor(p *fakeProc, f *fakeLookup, c *testClock) *containerNet {
	n := newContainerNet(p.dir, f.lookup, func() string { return cnetSelf })
	if n == nil {
		p.t.Fatal("no containerNet with a host /proc mounted")
	}
	n.now = c.now
	return n
}

func wantRates(t *testing.T, n *containerNet, id string, rx, tx int64) {
	t.Helper()
	gotRx, gotTx, ok := n.Rates(context.Background(), id)
	if !ok || gotRx != rx || gotTx != tx {
		t.Fatalf("Rates = %d, %d, %v; want %d, %d, true", gotRx, gotTx, ok, rx, tx)
	}
}

func wantNone(t *testing.T, n *containerNet, id string) {
	t.Helper()
	if rx, tx, ok := n.Rates(context.Background(), id); ok {
		t.Fatalf("Rates = %d, %d, true; want no figures", rx, tx)
	}
}

func TestContainerNetNeedsHostProc(t *testing.T) {
	f := &fakeLookup{}
	if n := newContainerNet(t.TempDir(), f.lookup, nil); n != nil {
		t.Fatal("containerNet without a host /proc mounted")
	}
	if n := newContainerNet(newFakeProc(t).dir, nil, nil); n != nil {
		t.Fatal("containerNet without a way to find PIDs")
	}
	// A nil containerNet (the usual case without the mount) is safe to use.
	var n *containerNet
	wantNone(t, n, cnetA)
	n.Forget(time.Now())
	if f.calls.Load() != 0 {
		t.Error("asked Docker without the mount")
	}
}

func TestContainerNetRates(t *testing.T) {
	p, f, c := newFakeProc(t), &fakeLookup{}, newClock()
	p.container(100, cnetA, 1000, 500)
	f.set(cnetA, pidInfo{pid: 100, mode: "bridge"})
	n := cnetFor(p, f, c)

	wantNone(t, n, cnetA) // first reading: nothing to compare with
	c.add(10 * time.Second)
	p.container(100, cnetA, 1000+20_000, 500+5_000)
	wantRates(t, n, cnetA, 2000, 500) // lo and tun0 left out
	c.add(10 * time.Second)
	wantRates(t, n, cnetA, 0, 0) // idle
	if got := f.calls.Load(); got != 1 {
		t.Errorf("asked Docker %d times, want once", got)
	}
}

func TestContainerNetNoFiguresOfItsOwn(t *testing.T) {
	for _, mode := range []string{"host", "none"} {
		t.Run(mode, func(t *testing.T) {
			p, f, c := newFakeProc(t), &fakeLookup{}, newClock()
			p.container(100, cnetA, 1, 1)
			f.set(cnetA, pidInfo{pid: 100, mode: mode})
			n := cnetFor(p, f, c)
			for range 5 {
				wantNone(t, n, cnetA)
				c.add(10 * time.Second)
			}
			if got := f.calls.Load(); got != 1 {
				t.Errorf("asked Docker %d times in under a minute, want once", got)
			}
			c.add(cnetRetry)
			wantNone(t, n, cnetA)
			if got := f.calls.Load(); got != 2 {
				t.Errorf("asked Docker %d times after a minute, want twice", got)
			}
		})
	}
}

func TestContainerNetSharedNetwork(t *testing.T) {
	// network_mode: service:vpn. Its own process sees the VPN container's
	// namespace, so it reports the same totals.
	p, f, c := newFakeProc(t), &fakeLookup{}, newClock()
	p.container(100, cnetA, 0, 0)
	p.container(200, cnetB, 0, 0)
	f.set(cnetA, pidInfo{pid: 100, mode: "bridge"})
	f.set(cnetB, pidInfo{pid: 200, mode: "container:" + cnetA})
	n := cnetFor(p, f, c)
	wantNone(t, n, cnetA)
	wantNone(t, n, cnetB)
	c.add(10 * time.Second)
	p.container(100, cnetA, 10_000, 10_000)
	p.container(200, cnetB, 10_000, 10_000)
	wantRates(t, n, cnetA, 1000, 1000)
	wantRates(t, n, cnetB, 1000, 1000)
}

func TestContainerNetRestart(t *testing.T) {
	p, f, c := newFakeProc(t), &fakeLookup{}, newClock()
	p.container(100, cnetA, 1_000_000, 1_000_000)
	f.set(cnetA, pidInfo{pid: 100, mode: "bridge"})
	n := cnetFor(p, f, c)
	wantNone(t, n, cnetA)
	c.add(10 * time.Second)
	wantRates(t, n, cnetA, 0, 0)

	// Restarted: same ID, new PID, counters back near 0.
	p.gone(100)
	p.container(300, cnetA, 100, 100)
	f.set(cnetA, pidInfo{pid: 300, mode: "bridge"})
	c.add(10 * time.Second)
	wantNone(t, n, cnetA) // a fresh start, not a huge negative or spike
	c.add(10 * time.Second)
	p.container(300, cnetA, 100+10_000, 100)
	wantRates(t, n, cnetA, 1000, 0)
}

func TestContainerNetPIDReused(t *testing.T) {
	// The container stopped and its PID went to some other process: never
	// count that process's network as the container's.
	p, f, c := newFakeProc(t), &fakeLookup{}, newClock()
	p.container(100, cnetA, 0, 0)
	f.set(cnetA, pidInfo{pid: 100, mode: "bridge"})
	n := cnetFor(p, f, c)
	wantNone(t, n, cnetA)
	p.proc(100, "0::/user.slice/session-1.scope\n", netDevHeader+netDevLine("eth0", 9e8, 9e8))
	f.set(cnetA, pidInfo{pid: 0}) // Docker: not running
	c.add(10 * time.Second)
	wantNone(t, n, cnetA)

	// Docker names a PID that isn't the container's (a race): not used.
	f.set(cnetA, pidInfo{pid: 100, mode: "bridge"})
	c.add(cnetRetry)
	wantNone(t, n, cnetA)
}

func TestContainerNetLookupFails(t *testing.T) {
	p, f, c := newFakeProc(t), &fakeLookup{err: errors.New("docker is down")}, newClock()
	p.container(100, cnetA, 0, 0)
	n := cnetFor(p, f, c)
	for range 6 {
		wantNone(t, n, cnetA)
		c.add(5 * time.Second)
	}
	if got := f.calls.Load(); got != 1 {
		t.Fatalf("asked a failing Docker %d times in 30s, want once", got)
	}
	f.mu.Lock()
	f.err = nil
	f.mu.Unlock()
	f.set(cnetA, pidInfo{pid: 100, mode: "bridge"})
	c.add(cnetRetry)
	wantNone(t, n, cnetA)
	c.add(10 * time.Second)
	wantRates(t, n, cnetA, 0, 0)
}

func TestContainerNetProcessGone(t *testing.T) {
	p, f, c := newFakeProc(t), &fakeLookup{}, newClock()
	p.container(100, cnetA, 0, 0)
	f.set(cnetA, pidInfo{pid: 100, mode: "bridge"})
	n := cnetFor(p, f, c)
	wantNone(t, n, cnetA)
	p.gone(100)
	c.add(10 * time.Second)
	wantNone(t, n, cnetA)
	// Garbage in the file: no figures, no panic.
	p.proc(100, "0::/docker/"+cnetA+"\n", "not a net/dev file")
	c.add(cnetRetry)
	wantNone(t, n, cnetA)
	wantNone(t, n, cnetA)
}

func TestContainerNetCounterGoesBack(t *testing.T) {
	p, f, c := newFakeProc(t), &fakeLookup{}, newClock()
	p.container(100, cnetA, 5000, 5000)
	f.set(cnetA, pidInfo{pid: 100, mode: "bridge"})
	n := cnetFor(p, f, c)
	wantNone(t, n, cnetA)
	c.add(10 * time.Second)
	p.container(100, cnetA, 10, 10) // interface recreated
	wantRates(t, n, cnetA, 0, 0)
}

func TestContainerNetShortIDs(t *testing.T) {
	p, f, c := newFakeProc(t), &fakeLookup{}, newClock()
	n := cnetFor(p, f, c)
	for _, id := range []string{"", "abc", "../../../etc", strings.Repeat("a", 65)} {
		wantNone(t, n, id)
	}
	if f.calls.Load() != 0 {
		t.Error("asked Docker about a short or bad ID")
	}
}

func TestContainerNetForget(t *testing.T) {
	p, f, c := newFakeProc(t), &fakeLookup{}, newClock()
	p.container(100, cnetA, 0, 0)
	p.container(200, cnetB, 0, 0)
	f.set(cnetA, pidInfo{pid: 100, mode: "bridge"})
	f.set(cnetB, pidInfo{pid: 200, mode: "bridge"})
	n := cnetFor(p, f, c)
	wantNone(t, n, cnetA)
	c.add(time.Hour)
	wantNone(t, n, cnetB)
	n.Forget(c.now().Add(-10 * time.Minute))
	n.mu.Lock()
	_, a := n.m[cnetA]
	_, b := n.m[cnetB]
	n.mu.Unlock()
	if a || !b {
		t.Errorf("after Forget: A kept %v, B kept %v; want only B", a, b)
	}
}

func TestContainerNetConcurrent(t *testing.T) {
	// The stats loop asks for 8 containers at once; run with -race.
	p, f := newFakeProc(t), &fakeLookup{}
	ids := []string{}
	for i := range 20 {
		id := strings.Repeat(strconv.Itoa(i%10), 64)
		if i >= 10 {
			id = strings.Repeat("f", 63) + strconv.Itoa(i%10)
		}
		ids = append(ids, id)
		p.container(1000+i, id, i*100, i*100)
		f.set(id, pidInfo{pid: 1000 + i, mode: "bridge"})
	}
	n := newContainerNet(p.dir, f.lookup, nil)
	var wg sync.WaitGroup
	for range 4 {
		for _, id := range ids {
			wg.Add(1)
			go func() {
				defer wg.Done()
				n.Rates(context.Background(), id)
			}()
		}
	}
	wg.Add(1)
	go func() { defer wg.Done(); n.Forget(time.Now().Add(-time.Hour)) }()
	wg.Wait()
}

func TestContainerNetAgentsOwnContainer(t *testing.T) {
	// The agent reading its own processes' cgroup file sees "0::/": its
	// cgroup namespace is rooted at its own container. Trusted only for its
	// own ID.
	p, f, c := newFakeProc(t), &fakeLookup{}, newClock()
	own := func(pid int, rx int) {
		p.proc(pid, "0::/\n", netDevHeader+netDevLine("lo", 1, 1)+netDevLine("eth0", rx, rx))
	}
	own(100, 0)
	own(200, 0)
	f.set(cnetSelf, pidInfo{pid: 100, mode: "bridge"})
	f.set(cnetA, pidInfo{pid: 200, mode: "bridge"}) // another container whose PID reads "0::/" (host-cgroupns process)
	n := cnetFor(p, f, c)
	wantNone(t, n, cnetSelf)
	wantNone(t, n, cnetA)
	c.add(10 * time.Second)
	own(100, 10_000)
	own(200, 10_000)
	wantRates(t, n, cnetSelf, 1000, 1000)
	wantNone(t, n, cnetA)

	// Not sure of its own ID: nothing is trusted on "0::/".
	n.selfID = func() string { return "" }
	c.add(cnetRetry)
	wantNone(t, n, cnetSelf)
	wantNone(t, n, cnetSelf)
}
