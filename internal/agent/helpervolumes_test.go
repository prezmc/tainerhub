package agent

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The agent's image declares VOLUME /data, so Docker makes an anonymous
// volume for every helper container. Removing a helper must take that
// volume too (v=1), or each folder measurement leaves one behind.
func TestHelpersTakeTheirVolumeWithThem(t *testing.T) {
	dir, err := os.MkdirTemp("", "thh") // short: unix socket paths are limited
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	removed := make(chan string, 4)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /containers/{id}/json", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"Image":"sha256:abc"}`))
	})
	mux.HandleFunc("POST /containers/create", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{"Id":"helper1"}`))
	})
	mux.HandleFunc("POST /containers/helper1/start", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("POST /containers/helper1/wait", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"StatusCode":0}`)) })
	mux.HandleFunc("DELETE /containers/{id}", func(w http.ResponseWriter, r *http.Request) {
		removed <- r.PathValue("id") + " " + r.URL.Query().Get("force") + " " + r.URL.Query().Get("v")
		w.WriteHeader(http.StatusNoContent)
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })

	if err := NewSocketDocker(sock).RunCleanup(context.Background(), "/srv/demo"); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-removed:
		if got != "helper1 1 1" {
			t.Errorf("helper removed with %q, want force=1 and v=1", got)
		}
	default:
		t.Error("the helper wasn't removed")
	}
}

// Swapping an app's container (an update, a rollback) must never take its
// volumes: the container that replaces it, or is put back, uses them.
func TestUpdatesNeverTakeVolumes(t *testing.T) {
	for _, f := range []string{"imageupdates.go", "containermove.go"} {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(src), `"?force=1"`) {
			t.Errorf("%s: no container removal found; update this test", f)
		}
		if regexp.MustCompile(`[?&]v=1`).Match(src) {
			t.Errorf("%s removes a container's volumes with it", f)
		}
	}
}
