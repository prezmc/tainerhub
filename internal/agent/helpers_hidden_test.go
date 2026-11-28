package agent

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/prezmc/tainerhub/internal/wire"
)

// The agent's own helper containers (measuring folders, copying data)
// never show up as the user's containers or in their activity.
func TestHelpersHidden(t *testing.T) {
	dir, err := os.MkdirTemp("", "hh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /containers/json", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"Id":"a","Names":["/app"],"Image":"nginx:1","State":"running"},
			{"Id":"h","Names":["/tender_davinci"],"Image":"sha256:agent","State":"running","Labels":{"tainerhub.helper":"transfer"}}]`))
	})
	mux.HandleFunc("GET /events", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"Type":"container","Action":"start","Actor":{"ID":"h","Attributes":{"name":"tender_davinci","tainerhub.helper":"transfer"}}}
{"Type":"container","Action":"start","Actor":{"ID":"a","Attributes":{"name":"app"}}}
`))
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })

	d := NewSocketDocker(sock)
	cs, err := d.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 1 || cs[0].Name != "app" {
		t.Errorf("list: %+v", cs)
	}
	var got []string
	_ = d.Events(context.Background(), func(ev wire.DockerEvent) { got = append(got, ev.Name) })
	if len(got) != 1 || got[0] != "app" {
		t.Errorf("events: %v", got)
	}
}
