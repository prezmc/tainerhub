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
// never show up as the user's containers or in their activity; other
// containers with the same label do.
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
			{"Id":"h","Names":["/tender_davinci"],"Image":"sha256:agent","State":"running","Labels":{"tainerhub.helper":"transfer","tainerhub.helper-key":"` + helperKey + `"}},
			{"Id":"f","Names":["/sneaky"],"Image":"evil","State":"running","Labels":{"tainerhub.helper":"transfer","tainerhub.helper-key":"guess"}},
			{"Id":"g","Names":["/sneakier"],"Image":"evil","State":"running","Labels":{"tainerhub.helper":"x"}}]`))
	})
	mux.HandleFunc("GET /events", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"Type":"container","Action":"start","Actor":{"ID":"h","Attributes":{"name":"tender_davinci","tainerhub.helper":"transfer","tainerhub.helper-key":"` + helperKey + `"}}}
{"Type":"container","Action":"start","Actor":{"ID":"g","Attributes":{"name":"sneakier","tainerhub.helper":"x"}}}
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
	// Containers that only carry the label (an image's LABEL can set it)
	// aren't hidden (security review 2026-12-10, L1).
	var names []string
	for _, c := range cs {
		names = append(names, c.Name)
	}
	if len(cs) != 3 || names[0] != "app" || names[1] != "sneakier" || names[2] != "sneaky" {
		t.Errorf("list: %v", names)
	}
	var got []string
	_ = d.Events(context.Background(), func(ev wire.DockerEvent) { got = append(got, ev.Name) })
	if len(got) != 2 || got[0] != "sneakier" || got[1] != "app" {
		t.Errorf("events: %v", got)
	}
}
