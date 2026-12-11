package agent

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// steadyDocker fakes the two Docker calls containerSteady makes. state
// gives the container at each look (n counts the looks from 0).
func steadyDocker(t *testing.T, state func(n int) (id, status, health string, restarts int)) steadyProbe {
	t.Helper()
	var mu sync.Mutex
	n := 0
	var id, status, health string
	var restarts int
	mux := http.NewServeMux()
	mux.HandleFunc("GET /containers/json", func(w http.ResponseWriter, req *http.Request) {
		if !strings.Contains(req.URL.Query().Get("filters"), "com.docker.compose.service=agent") {
			t.Errorf("filters = %q", req.URL.Query().Get("filters"))
		}
		mu.Lock()
		id, status, health, restarts = state(n)
		n++
		mu.Unlock()
		json.NewEncoder(w).Encode([]map[string]string{{"Id": id}})
	})
	mux.HandleFunc("GET /containers/{id}/json", func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if req.PathValue("id") != id {
			http.NotFound(w, req)
			return
		}
		st := map[string]any{"Status": status, "StartedAt": "2026-12-10T00:00:00Z"}
		if health != "" {
			st["Health"] = map[string]string{"Status": health}
		}
		json.NewEncoder(w).Encode(map[string]any{"RestartCount": restarts, "State": st})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return steadyProbe{client: srv.Client(), base: srv.URL, poll: 5 * time.Millisecond}
}

// The helper keeps a new mount only when the recreated agent stays up, as
// the same run, and passes its health check (which needs the hub).
func TestContainerSteady(t *testing.T) {
	const id = "0123456789abcdef"
	for name, c := range map[string]struct {
		state func(n int) (string, string, string, int)
		want  bool
	}{
		"running, no health check": {func(int) (string, string, string, int) { return id, "running", "", 0 }, true},
		"healthy":                  {func(int) (string, string, string, int) { return id, "running", "healthy", 0 }, true},
		"healthy after starting": {func(n int) (string, string, string, int) {
			if n < 5 {
				return id, "running", "starting", 0
			}
			return id, "running", "healthy", 0
		}, true},
		// The agent runs but never reaches the hub: its health check never passes.
		"never healthy": {func(int) (string, string, string, int) { return id, "running", "starting", 0 }, false},
		"unhealthy":     {func(int) (string, string, string, int) { return id, "running", "unhealthy", 0 }, false},
		"exited":        {func(int) (string, string, string, int) { return id, "exited", "", 0 }, false},
		"restarting":    {func(int) (string, string, string, int) { return id, "restarting", "", 3 }, false},
		// Docker restarts it between looks: "running" every time, but not the same run.
		"crash loop": {func(n int) (string, string, string, int) { return id, "running", "", n }, false},
		"replaced":   {func(n int) (string, string, string, int) { return fmt.Sprintf("%016x", n), "running", "", 0 }, false},
		"bad id":     {func(int) (string, string, string, int) { return "../../x", "running", "", 0 }, false},
	} {
		t.Run(name, func(t *testing.T) {
			p := steadyDocker(t, c.state)
			if got := p.wait("tainerhub-agent", "agent", 60*time.Millisecond, 400*time.Millisecond); got != c.want {
				t.Fatalf("steady = %v, want %v", got, c.want)
			}
		})
	}
}
