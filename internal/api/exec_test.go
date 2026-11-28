package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/prezmc/tainerhub/internal/registry"
	"github.com/prezmc/tainerhub/internal/store"
)

// A terminal's input and resize stop at once when its host goes out of the
// caller's reach, rather than at the output stream's next re-check.
func TestExecInputNeedsHostInReach(t *testing.T) {
	const h1, h2 = "11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222"
	for _, path := range []string{"/input", "/resize"} {
		s := &Server{}
		stopped := false
		s.execs.add(&execSession{id: "e1", userID: "u1", agent: &registry.Agent{HostID: h2}, stop: func() { stopped = true }})
		// The admin opened the terminal on h2, then was limited to h1.
		me := store.User{ID: "u1", Role: "admin", Scoped: true, Hosts: []string{h1}}
		r := httptest.NewRequest(http.MethodPost, "/api/exec/e1"+path, strings.NewReader(`{"data":"bHMK","cols":80,"rows":24}`))
		r.SetPathValue("eid", "e1")
		r = r.WithContext(context.WithValue(r.Context(), ctxKey{}, me))
		w := httptest.NewRecorder()
		if path == "/input" {
			s.execInput(w, r)
		} else {
			s.execResize(w, r)
		}
		if w.Code != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404", path, w.Code)
		}
		if !stopped || s.execs.get("e1", "u1") != nil {
			t.Errorf("%s: terminal left open", path)
		}
	}
}
