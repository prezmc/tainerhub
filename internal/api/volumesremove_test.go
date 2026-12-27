package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/prezmc/tainerhub/internal/wire"
)

// Only the volumes named are deleted, and only while they're still the
// unused ones the admin was shown.
func TestRemoveVolumesOnlyTheOnesShown(t *testing.T) {
	x := newRollRig(t)
	h := x.host(autoHostA, "alpha")
	other := x.host(autoHostB, "beta")
	var mu sync.Mutex
	var removed []string
	h.opErrors = map[string]string{}
	h.opResults = map[string]any{wire.OpVolumesList: []wire.Volume{
		{Name: "old", Created: "t1", UsedBy: []string{}},
		{Name: "unlisted", Created: "t1", UsedBy: []string{}}, // its stack went down after the dialog opened
		{Name: "busy", Created: "t1", UsedBy: []string{"web"}},
		{Name: "again", Created: "t2", UsedBy: []string{}},
		{Name: "nas", Created: "t1", UsedBy: []string{}, Share: &wire.ShareInfo{}},
	}}
	h.onOp = func(op wire.Operation) {
		if op.Kind == wire.OpVolumeRemove {
			mu.Lock()
			removed = append(removed, op.Target)
			mu.Unlock()
		} else if op.Kind != wire.OpVolumesList {
			t.Errorf("unexpected operation %s", op.Kind)
		}
	}
	other.onOp = func(op wire.Operation) { t.Errorf("another host was asked: %s", op.Kind) }
	path := "/api/hosts/" + autoHostA + "/volumes/remove"
	w := x.do("POST", path, `{"volumes":[{"name":"old","created":"t1"},{"name":"old","created":"t1"},{"name":"busy","created":"t1"},{"name":"again","created":"t1"},{"name":"nas","created":"t1"},{"name":"gone","created":"t1"}]}`)
	var res wire.PruneResult
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	mu.Lock()
	if !slices.Equal(removed, []string{"old"}) || res.Deleted != 1 {
		t.Errorf("removed %v, result %+v", removed, res)
	}
	removed = nil
	mu.Unlock()
	why := map[string]string{}
	for _, k := range res.Kept {
		why[k.Name] = k.Reason
	}
	for name, want := range map[string]string{"busy": "in use by web", "again": "created again", "nas": "network share", "gone": "already gone"} {
		if !strings.Contains(why[name], want) {
			t.Errorf("%s kept because %q, want %q", name, why[name], want)
		}
	}

	// Nothing named, or a bad name: nothing is deleted.
	for _, body := range []string{`{}`, `{"volumes":[]}`, `{"volumes":[{"name":"old","created":"t1"},{"name":"../x"}]}`} {
		if w := x.do("POST", path, body); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", body, w.Code)
		}
	}
	// The volumes can't be read again: nothing is deleted.
	h.mu.Lock()
	h.opErrors[wire.OpVolumesList] = "docker is busy"
	h.mu.Unlock()
	if w := x.do("POST", path, `{"volumes":[{"name":"old","created":"t1"}]}`); w.Code != http.StatusBadGateway {
		t.Errorf("unreadable: %d %s", w.Code, w.Body)
	}
	// Docker refuses one that came into use after the look: kept, with its reason.
	h.mu.Lock()
	delete(h.opErrors, wire.OpVolumesList)
	h.opErrors[wire.OpVolumeRemove] = "docker: volume is in use"
	h.mu.Unlock()
	mu.Lock()
	if len(removed) != 0 {
		t.Errorf("removed %v", removed)
	}
	mu.Unlock()
	if w := x.do("POST", path, `{"volumes":[{"name":"old","created":"t1"}]}`); !strings.Contains(w.Body.String(), "volume is in use") || !strings.Contains(w.Body.String(), `"deleted":0`) {
		t.Errorf("refused: %s", w.Body)
	}
}
