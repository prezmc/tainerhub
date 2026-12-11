package registry

import (
	"strings"
	"testing"
	"time"
)

type clonedReport struct {
	hostID, name string
	addrs        []string
	n            int
}

func newCloneRig() (*Registry, *fakeClock, chan clonedReport) {
	clk := &fakeClock{t: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	r := New()
	r.now = clk.Now
	got := make(chan clonedReport, 8)
	r.OnCloned = func(hostID, name string, addrs []string, n int) {
		got <- clonedReport{hostID, name, addrs, n}
	}
	return r, clk, got
}

func expectNoReport(t *testing.T, got chan clonedReport, why string) {
	t.Helper()
	select {
	case c := <-got:
		t.Fatalf("%s: reported %+v", why, c)
	case <-time.After(50 * time.Millisecond):
	}
}

// Two machines with one certificate take the connection from each other
// in turn: after a few times within the window, it's reported once.
func TestClonedAgentReported(t *testing.T) {
	r, clk, got := newCloneRig()
	ips := []string{"192.0.2.10", "198.51.100.20"}
	r.AttachFrom("h1", "alpha", ips[0], func() {})
	for i := 1; i <= CloneReplacements-1; i++ {
		clk.Set(clk.Now().Add(time.Minute))
		r.AttachFrom("h1", "alpha", ips[i%2], func() {})
	}
	expectNoReport(t, got, "below the threshold")

	clk.Set(clk.Now().Add(time.Minute))
	r.AttachFrom("h1", "alpha", ips[CloneReplacements%2], func() {})
	select {
	case c := <-got:
		if c.hostID != "h1" || c.name != "alpha" || c.n != CloneReplacements || strings.Join(c.addrs, ",") != "192.0.2.10,198.51.100.20" {
			t.Errorf("report %+v", c)
		}
	case <-time.After(time.Second):
		t.Fatal("not reported")
	}

	// More flip-flops within the window: not reported again.
	for i := 0; i < 4; i++ {
		clk.Set(clk.Now().Add(time.Minute))
		r.AttachFrom("h1", "alpha", ips[i%2], func() {})
	}
	expectNoReport(t, got, "within the window")

	// Still at it a window later: reported again.
	clk.Set(clk.Now().Add(CloneWindow))
	for i := 0; i < CloneReplacements; i++ {
		clk.Set(clk.Now().Add(time.Second))
		r.AttachFrom("h1", "alpha", ips[i%2], func() {})
	}
	select {
	case <-got:
	case <-time.After(time.Second):
		t.Fatal("not reported a window later")
	}
}

// Reconnecting from the same address, or now and then from a new one (a
// changed DHCP lease), is normal.
func TestReconnectsNotReportedAsClones(t *testing.T) {
	r, clk, got := newCloneRig()
	for i := 0; i < 10; i++ {
		clk.Set(clk.Now().Add(time.Minute))
		r.AttachFrom("h1", "alpha", "192.0.2.10", func() {})
	}
	// Address changes spread out beyond the window.
	ips := []string{"192.0.2.10", "192.0.2.11"}
	for i := 0; i < 6; i++ {
		clk.Set(clk.Now().Add(CloneWindow / 2))
		r.AttachFrom("h1", "alpha", ips[i%2], func() {})
	}
	// Separate hosts don't add up.
	for i, h := range []string{"h2", "h3", "h4", "h5"} {
		r.AttachFrom(h, h, ips[i%2], func() {})
		r.AttachFrom(h, h, ips[(i+1)%2], func() {})
	}
	// No address known (tests, Attach): nothing to compare.
	for i := 0; i < 5; i++ {
		r.Attach("h6", "six", func() {})
	}
	expectNoReport(t, got, "normal reconnects")
}
