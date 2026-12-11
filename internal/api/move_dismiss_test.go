package api

import (
	"net/http"
	"testing"
	"time"

	"github.com/prezmc/tainerhub/internal/store"
)

// A finished move's note can be dismissed, unless data it left on a host
// still needs deleting.
func TestDismissMove(t *testing.T) {
	const (
		failed  = "1f000000-0000-4000-8000-0000000000f1"
		left    = "1f000000-0000-4000-8000-0000000000f2"
		running = "1f000000-0000-4000-8000-0000000000f3"
		cleaned = "1f000000-0000-4000-8000-0000000000f4"
	)
	x := newAutoRig(t)
	x.db.moves = []store.StackMove{
		{ID: failed, Kind: "container", FromHost: autoHostA, ToHost: autoHostB, State: "failed", Error: "no such device"},
		{ID: left, Kind: "container", FromHost: autoHostA, ToHost: autoHostB, State: "failed",
			Leftovers: &store.MoveLeftovers{HostID: autoHostB, Volumes: []string{"data"}}},
		{ID: running, Kind: "stack", FromHost: autoHostA, ToHost: autoHostB, State: "running"},
		{ID: cleaned, Kind: "stack", FromHost: autoHostA, ToHost: autoHostB, State: "interrupted",
			Leftovers: &store.MoveLeftovers{HostID: autoHostB, Dir: "/x"}, LeftoversRemovedAt: new(time.Now())},
	}
	wantCode(t, x, "POST", "/api/moves/"+failed+"/dismiss", "", http.StatusNoContent)
	wantCode(t, x, "POST", "/api/moves/"+cleaned+"/dismiss", "", http.StatusNoContent)
	wantCode(t, x, "POST", "/api/moves/"+left+"/dismiss", "", http.StatusConflict)
	wantCode(t, x, "POST", "/api/moves/"+running+"/dismiss", "", http.StatusConflict)
	wantCode(t, x, "POST", "/api/moves/1f000000-0000-4000-8000-0000000000ff/dismiss", "", http.StatusNotFound)
	for _, m := range x.db.moves {
		if want := m.ID == failed || m.ID == cleaned; (m.DismissedAt != nil) != want {
			t.Errorf("move %s dismissed %v, want %v", m.ID, m.DismissedAt != nil, want)
		}
	}
	var dismissed int
	for _, e := range x.audit {
		if e.Action == "stack.move_dismissed" {
			dismissed++
		}
	}
	if dismissed != 2 {
		t.Errorf("%d audit entries for dismissed moves, want 2: %+v", dismissed, x.audit)
	}
}
