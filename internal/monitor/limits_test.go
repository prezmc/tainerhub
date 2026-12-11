package monitor

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/prezmc/tainerhub/internal/wire"
)

// An agent can't make the hub keep a trend for endless containers, or for
// names that aren't container names.
func TestTrendsCapContainersPerHost(t *testing.T) {
	x := newRig(t)
	x.connect(hostA)
	var cs []wire.Container
	for i := MaxContainerSeries + 50; i > 0; i-- { // out of order on purpose
		cs = append(cs, wire.Container{Name: fmt.Sprintf("c%05d", i), State: "running", CPU: 1})
	}
	cs = append(cs,
		wire.Container{Name: "", State: "running"},                             // would be the host's own series
		wire.Container{Name: "../x", State: "running"},                         // not a container name
		wire.Container{Name: "a" + strings.Repeat("b", 300), State: "running"}) // too long
	x.m.Snapshot(hostA, &wire.Snapshot{At: x.now.Unix(), Containers: cs})
	// New names in a later snapshot of the same period don't get past it.
	x.m.Snapshot(hostA, &wire.Snapshot{At: x.now.Unix(), Containers: []wire.Container{{Name: "a0", State: "running"}}})
	x.now = x.now.Add(Bucket)
	x.m.flush(context.Background(), false)
	got := map[string]bool{}
	for _, p := range x.db.points {
		if p.Container == "" || len(p.Container) > maxTrendName || !wire.ValidContainerRef(p.Container) {
			t.Errorf("stored a point for %q", p.Container)
		}
		got[p.Container] = true
	}
	if len(got) != MaxContainerSeries {
		t.Fatalf("%d series, want %d", len(got), MaxContainerSeries)
	}
	// The first by name are kept, whatever order the agent sent.
	if !got["c00001"] || !got[fmt.Sprintf("c%05d", MaxContainerSeries)] || got[fmt.Sprintf("c%05d", MaxContainerSeries+1)] || got["a0"] {
		t.Errorf("wrong subset kept")
	}
	// The next period starts afresh: a container that dropped out of the
	// set can come back.
	x.m.Snapshot(hostA, &wire.Snapshot{At: x.now.Unix(), Containers: []wire.Container{{Name: "a0", State: "running"}}})
	x.now = x.now.Add(Bucket)
	x.db.points = nil
	x.m.flush(context.Background(), false)
	if len(x.db.points) != 1 || x.db.points[0].Container != "a0" {
		t.Errorf("next period %+v", x.db.points)
	}
}

// Health events for containers a host's snapshot doesn't list are
// forgotten, and there's a cap per host whatever happens.
func TestSickIsPrunedAndCapped(t *testing.T) {
	x := newRig(t)
	x.connect(hostA)
	unhealthy := func(name string) {
		x.m.Event(hostA, wire.DockerEvent{Type: "container", Action: "health_status: unhealthy", Name: name})
	}
	unhealthy("web") // a real one, heard first
	for i := 0; i < MaxSickPerHost+500; i++ {
		unhealthy(fmt.Sprintf("ghost%d", i))
	}
	if n := x.m.sickCount(hostA); n != MaxSickPerHost {
		t.Fatalf("%d remembered, want the cap %d", n, MaxSickPerHost)
	}
	// Another host has its own cap.
	const hostB = "10000000-0000-4000-8000-000000000002"
	x.m.Event(hostB, wire.DockerEvent{Type: "container", Action: "health_status: unhealthy", Name: "web"})
	if x.m.sickCount(hostB) != 1 {
		t.Fatal("another host's event was refused")
	}

	x.now = x.now.Add(time.Minute)
	x.m.mu.Lock()
	x.m.sick[hostA+"/later"] = x.now.Add(time.Hour) // heard after the snapshot below was taken
	x.m.mu.Unlock()
	x.m.Snapshot(hostA, &wire.Snapshot{At: x.now.Unix(), Containers: []wire.Container{{Name: "web", State: "running", Status: "Up (unhealthy)"}}})
	x.m.mu.Lock()
	_, web := x.m.sick[hostA+"/web"]
	_, later := x.m.sick[hostA+"/later"]
	_, other := x.m.sick[hostB+"/web"]
	n := x.m.sickCount(hostA)
	x.m.mu.Unlock()
	if !web || !later || !other || n != 2 {
		t.Errorf("after snapshot: web %v, later %v, other host %v, %d left for the host", web, later, other, n)
	}
}
